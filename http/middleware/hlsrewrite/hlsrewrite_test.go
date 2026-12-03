package hlsrewrite

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/datarhei/core/v16/mem"

	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/require"
)

func TestRewrite(t *testing.T) {
	data, err := os.ReadFile("./fixtures/data.txt")
	require.NoError(t, err)

	rewrittendata, err := os.ReadFile("./fixtures/data_rewritten.txt")
	require.NoError(t, err)

	r := &hlsRewriter{
		buffer: &mem.Buffer{},
	}

	r.Write(data)

	buffer := &mem.Buffer{}
	prefix := []byte("/path/to/foobar/")
	r.rewrite(prefix, buffer)

	require.Equal(t, rewrittendata, buffer.Bytes())
}

func BenchmarkRewrite(b *testing.B) {
	data, err := os.ReadFile("./fixtures/data.txt")
	require.NoError(b, err)

	r := &hlsRewriter{
		buffer: &mem.Buffer{},
	}

	buffer := &mem.Buffer{}
	prefix := []byte("/path/to/foobar/")

	for b.Loop() {
		r.buffer.Reset()
		r.Write(data)

		buffer.Reset()
		r.rewrite(prefix, buffer)
	}
}

// newPlaylistServer returns a server that serves the playlists like the file handler does: with
// the length of the file as Content-Length, and with the middleware in front.
func newPlaylistServer(t *testing.T, files map[string]string) *httptest.Server {
	router := echo.New()
	router.Use(NewHLSRewriteWithConfig(HLSRewriteConfig{
		PathPrefix: "/data",
	}))

	handler := func(c echo.Context) error {
		data, ok := files[c.Request().URL.Path]
		if !ok {
			return echo.NewHTTPError(http.StatusNotFound, "file not found")
		}

		c.Response().Header().Set(echo.HeaderContentLength, strconv.Itoa(len(data)))

		if c.Request().Method == "HEAD" {
			return c.Blob(http.StatusOK, "application/vnd.apple.mpegurl", nil)
		}

		if c.Request().Header.Get("Range") != "" {
			c.Response().Header().Set(echo.HeaderContentLength, "7")
			return c.Stream(http.StatusPartialContent, "application/vnd.apple.mpegurl", strings.NewReader(data[:7]))
		}

		return c.Stream(http.StatusOK, "application/vnd.apple.mpegurl", strings.NewReader(data))
	}

	router.GET("/*", handler)
	router.HEAD("/*", handler)

	server := httptest.NewServer(router)
	t.Cleanup(server.Close)

	return server
}

func getPlaylist(t *testing.T, method, url string, header http.Header) (*http.Response, string) {
	req, err := http.NewRequest(method, url, nil)
	require.NoError(t, err)

	for k, v := range header {
		req.Header[k] = v
	}

	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer res.Body.Close()

	// Fails if the body is shorter than the Content-Length
	data, err := io.ReadAll(res.Body)
	require.NoError(t, err)

	return res, string(data)
}

func TestRewriteContentLength(t *testing.T) {
	server := newPlaylistServer(t, map[string]string{
		"/live/nonewline.m3u8": "#EXTM3U\n#EXTINF:2.0,\nseg1.ts",
		"/live/absolute.m3u8":  "#EXTM3U\n#EXTINF:2.0,\n/data/live/seg1.ts\n#EXTINF:2.0,\n/data/live/seg2.ts\n",
	})

	// The rewritten playlist is longer than the file
	res, data := getPlaylist(t, "GET", server.URL+"/live/nonewline.m3u8", nil)
	require.Equal(t, http.StatusOK, res.StatusCode)
	require.Equal(t, "#EXTM3U\n#EXTINF:2.0,\nseg1.ts\n", data)
	require.Equal(t, int64(len(data)), res.ContentLength)
	require.Equal(t, "private", res.Header.Get("Cache-Control"))

	// The rewritten playlist is shorter than the file
	res, data = getPlaylist(t, "GET", server.URL+"/live/absolute.m3u8", nil)
	require.Equal(t, http.StatusOK, res.StatusCode)
	require.Equal(t, "#EXTM3U\n#EXTINF:2.0,\nlive/seg1.ts\n#EXTINF:2.0,\nlive/seg2.ts\n", data)
	require.Equal(t, int64(len(data)), res.ContentLength)

	// Errors keep their status and body
	res, data = getPlaylist(t, "GET", server.URL+"/live/missing.m3u8", nil)
	require.Equal(t, http.StatusNotFound, res.StatusCode)
	require.Contains(t, data, "file not found")
	require.Equal(t, int64(len(data)), res.ContentLength)

	// Partial content is not rewritten
	res, data = getPlaylist(t, "GET", server.URL+"/live/absolute.m3u8", http.Header{"Range": []string{"bytes=0-6"}})
	require.Equal(t, http.StatusPartialContent, res.StatusCode)
	require.Equal(t, "#EXTM3U", data)
	require.Equal(t, int64(7), res.ContentLength)

	// HEAD doesn't report the length of the file, which differs from the rewritten playlist
	res, _ = getPlaylist(t, "HEAD", server.URL+"/live/absolute.m3u8", nil)
	require.Equal(t, http.StatusOK, res.StatusCode)
	require.Equal(t, "", res.Header.Get("Content-Length"))
}
