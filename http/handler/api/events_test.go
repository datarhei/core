package api

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/datarhei/core/v16/encoding/json"
	"github.com/datarhei/core/v16/http/api"
	"github.com/datarhei/core/v16/io/fs"

	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/require"
)

func TestMediaEventsList(t *testing.T) {
	memfs, err := fs.NewMemFilesystem(fs.MemConfig{})
	require.NoError(t, err)

	_, _, err = memfs.WriteFile("/live/a.m3u8", []byte("a"))
	require.NoError(t, err)

	time.Sleep(10 * time.Millisecond)

	_, _, err = memfs.WriteFile("/live/b.ts", []byte("b"))
	require.NoError(t, err)

	_, _, err = memfs.WriteFile("/other/c.ts", []byte("c"))
	require.NoError(t, err)

	handler := NewEvents()
	handler.AddMediaSource("mem", memfs)

	router := echo.New()
	router.POST("/events/media/:type", handler.MediaEvents)

	server := httptest.NewServer(router)
	defer server.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, "POST", server.URL+"/events/media/mem?glob=/live/**", nil)
	require.NoError(t, err)

	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer res.Body.Close()

	require.Equal(t, http.StatusOK, res.StatusCode)

	// The first event is the list of the files
	scanner := bufio.NewScanner(res.Body)
	require.True(t, scanner.Scan())

	list := api.MediaEvent{}
	require.NoError(t, json.Unmarshal(scanner.Bytes(), &list))

	require.Equal(t, "list", list.Action)
	require.WithinDuration(t, time.Now(), time.UnixMilli(list.Timestamp), 5*time.Second)

	// The names are still there for older clients, both are filtered by the glob pattern
	require.ElementsMatch(t, []string{"/live/a.m3u8", "/live/b.ts"}, list.Names)

	// Each file has the time of its last modification
	expected := []api.MediaEventFile{}
	for _, name := range []string{"/live/a.m3u8", "/live/b.ts"} {
		info, err := memfs.Stat(name)
		require.NoError(t, err)

		expected = append(expected, api.MediaEventFile{Name: name, Timestamp: info.ModTime().UnixMilli()})
	}

	require.ElementsMatch(t, expected, list.Files)
}
