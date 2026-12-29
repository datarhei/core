package unknownproxy

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/datarhei/core/v16/log"

	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/require"
)

func newUnknownProxyRouter(t *testing.T, trusted []string) (*echo.Echo, log.BufferWriter) {
	t.Helper()

	buffer := log.NewBufferWriter(log.Ldebug, 100)

	mw, err := NewWithConfig(Config{
		TrustedProxies: trusted,
		Logger:         log.New("HTTP").WithOutput(buffer),
	})
	require.NoError(t, err)

	router := echo.New()
	router.Use(mw)
	router.GET("/", func(c echo.Context) error {
		if Marked(c) {
			return c.String(http.StatusOK, "marked")
		}

		return c.String(http.StatusOK, "")
	})

	return router, buffer
}

func unknownProxyRequest(router *echo.Echo, remote string, headers map[string]string) bool {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = remote
	for name, value := range headers {
		req.Header.Set(name, value)
	}

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	return rec.Body.String() == "marked"
}

func warnings(buffer log.BufferWriter) []*log.Event {
	events := []*log.Event{}

	for _, e := range buffer.Events() {
		if e.Level == log.Lwarn {
			events = append(events, e)
		}
	}

	return events
}

func TestUnknownProxy(t *testing.T) {
	router, buffer := newUnknownProxyRouter(t, nil)

	tests := []struct {
		name    string
		remote  string
		headers map[string]string
		marked  bool
	}{
		{"xff from localhost", "127.0.0.1:1234", map[string]string{"X-Forwarded-For": "203.0.113.7"}, true},
		{"real-ip from localhost", "127.0.0.1:1234", map[string]string{"X-Real-IP": "203.0.113.7"}, true},
		{"xff from ipv6 localhost", "[::1]:1234", map[string]string{"X-Forwarded-For": "2001:db8::1"}, true},
		{"xff from loopback network", "127.0.0.2:1234", map[string]string{"X-Forwarded-For": "203.0.113.7"}, true},
		{"localhost without headers", "127.0.0.1:1234", nil, false},
		{"empty xff from localhost", "127.0.0.1:1234", map[string]string{"X-Forwarded-For": " "}, false},
		{"xff from remote", "192.0.2.1:1234", map[string]string{"X-Forwarded-For": "127.0.0.1"}, false},
		{"xff from private network", "172.17.0.1:1234", map[string]string{"X-Forwarded-For": "127.0.0.1"}, false},
	}

	for _, test := range tests {
		require.Equal(t, test.marked, unknownProxyRequest(router, test.remote, test.headers), test.name)
	}

	// Only one warning within a minute
	w := warnings(buffer)
	require.Equal(t, 1, len(w))
	require.Equal(t, "127.0.0.1", w[0].Data["client"])
	require.Equal(t, []string{"X-Forwarded-For"}, w[0].Data["headers"])
}

func TestUnknownProxyTrusted(t *testing.T) {
	router, buffer := newUnknownProxyRouter(t, []string{"127.0.0.1/32"})

	require.False(t, unknownProxyRequest(router, "127.0.0.1:1234", map[string]string{"X-Forwarded-For": "203.0.113.7"}))

	// ::1 isn't trusted
	require.True(t, unknownProxyRequest(router, "[::1]:1234", map[string]string{"X-Forwarded-For": "203.0.113.7"}))

	require.Equal(t, 1, len(warnings(buffer)))
}

func TestUnknownProxyInvalidRanges(t *testing.T) {
	_, err := NewWithConfig(Config{
		TrustedProxies: []string{"127.0.0.1"},
	})
	require.Error(t, err)
}

func TestUnknownProxyNotMarked(t *testing.T) {
	router := echo.New()
	router.GET("/", func(c echo.Context) error {
		require.False(t, Marked(c))
		return nil
	})

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	router.ServeHTTP(httptest.NewRecorder(), req)
}

func TestUnknownProxyCustomHeader(t *testing.T) {
	buffer := log.NewBufferWriter(log.Ldebug, 100)

	mw, err := NewWithConfig(Config{
		Header: "cf-connecting-ip",
		Logger: log.New("HTTP").WithOutput(buffer),
	})
	require.NoError(t, err)

	router := echo.New()
	router.Use(mw)
	router.GET("/", func(c echo.Context) error {
		if Marked(c) {
			return c.String(http.StatusOK, "marked")
		}

		return c.String(http.StatusOK, "")
	})

	require.True(t, unknownProxyRequest(router, "127.0.0.1:1234", map[string]string{"CF-Connecting-IP": "203.0.113.7"}))
	require.True(t, unknownProxyRequest(router, "127.0.0.1:1234", map[string]string{"X-Real-IP": "203.0.113.7"}))
	require.False(t, unknownProxyRequest(router, "127.0.0.1:1234", map[string]string{"True-Client-IP": "203.0.113.7"}))

	w := warnings(buffer)
	require.Equal(t, 1, len(w))
	require.Equal(t, []string{"Cf-Connecting-Ip"}, w[0].Data["headers"])
}

func TestUnknownProxySkipper(t *testing.T) {
	mw, err := NewWithConfig(Config{
		Skipper: func(c echo.Context) bool { return true },
	})
	require.NoError(t, err)

	router := echo.New()
	router.Use(mw)
	router.GET("/", func(c echo.Context) error {
		if Marked(c) {
			return c.String(http.StatusOK, "marked")
		}

		return c.String(http.StatusOK, "")
	})

	require.False(t, unknownProxyRequest(router, "127.0.0.1:1234", map[string]string{"X-Forwarded-For": "203.0.113.7"}))
}
