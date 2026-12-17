package session

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/datarhei/core/v16/http/handler/util"
	"github.com/datarhei/core/v16/http/mock"
	"github.com/datarhei/core/v16/io/fs"
	"github.com/datarhei/core/v16/mem"
	"github.com/datarhei/core/v16/net"
	"github.com/datarhei/core/v16/session"
	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/require"
)

// newLoggedCollector returns a collector that logs its closed sessions, and a function
// that stops the collector and returns the logged sessions.
func newLoggedCollector(t *testing.T, id string) (session.Collector, func() []session.Session) {
	memfs, err := fs.NewMemFilesystem(fs.MemConfig{})
	require.NoError(t, err)

	registry, err := session.New(session.Config{
		PersistFS:  memfs,
		LogPattern: "/sessions.log",
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		registry.Close()
	})

	collector, err := registry.Register(id, session.CollectorConfig{
		Limiter:         net.NewNullIPLimiter(),
		InactiveTimeout: time.Hour,
		SessionTimeout:  time.Hour,
	})
	require.NoError(t, err)

	return collector, func() []session.Session {
		require.NoError(t, registry.Unregister(id))
		registry.Close()

		data, err := memfs.ReadFile("/sessions.log")
		require.NoError(t, err)

		sessions := []session.Session{}

		scanner := bufio.NewScanner(bytes.NewReader(data))
		for scanner.Scan() {
			s := session.Session{}
			require.NoError(t, json.Unmarshal(scanner.Bytes(), &s))
			sessions = append(sessions, s)
		}

		return sessions
	}
}

func getFileRouter(t *testing.T, files map[string][]byte, mw echo.MiddlewareFunc) *echo.Echo {
	router := mock.DummyEcho()

	memfs, err := fs.NewMemFilesystem(fs.MemConfig{})
	require.NoError(t, err)

	for path, data := range files {
		memfs.WriteFile(path, data)
	}

	router.Add("GET", "/*", func(c echo.Context) error {
		file := memfs.Open(util.PathWildcardParam(c))
		if file == nil {
			return fmt.Errorf("file not found")
		}

		return c.Stream(http.StatusOK, "application/data", file)
	}, mw)

	return router
}

func responseSize(response *mock.Response) int64 {
	return headerSize(response.Header, &mem.Buffer{}) + int64(len(response.Raw))
}

func TestHTTPSessionTxBytes(t *testing.T) {
	collector, sessions := newLoggedCollector(t, "http")

	router := getFileRouter(t, map[string][]byte{
		"/a.bin": bytes.Repeat([]byte("a"), 1000),
		"/b.bin": bytes.Repeat([]byte("b"), 2000),
		"/c.bin": bytes.Repeat([]byte("c"), 3000),
	}, NewWithConfig(Config{
		HTTPCollector: collector,
	}))

	expected := map[string]uint64{}
	paths := []string{"/a.bin", "/b.bin", "/c.bin", "/a.bin", "/b.bin", "/c.bin"}

	for _, path := range paths {
		response := mock.Request(t, http.StatusOK, router, "GET", path, nil)
		expected[path] = uint64(responseSize(response))
	}

	logged := sessions()
	require.Len(t, logged, len(paths))

	// Every session counts only the bytes of its own request
	for _, s := range logged {
		require.Equal(t, expected[s.Location], s.TxBytes, s.Location)
	}
}
