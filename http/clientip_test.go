package http

import (
	"net/http"
	"net/http/httptest"
	"testing"

	httpfs "github.com/datarhei/core/v16/http/fs"
	"github.com/datarhei/core/v16/http/jwt"
	"github.com/datarhei/core/v16/http/router"
	"github.com/datarhei/core/v16/io/fs"
	"github.com/datarhei/core/v16/net"

	"github.com/stretchr/testify/require"
)

func newClientIPTestServer(t *testing.T, ipl net.IPLimiter, j jwt.JWT) Server {
	t.Helper()

	return newClientIPTestServerWithProxies(t, ipl, j, nil)
}

func newClientIPTestServerWithProxies(t *testing.T, ipl net.IPLimiter, j jwt.JWT, trustedProxies []string) Server {
	t.Helper()

	return newClientIPTestServerWithHeader(t, ipl, j, trustedProxies, "")
}

func newClientIPTestServerWithHeader(t *testing.T, ipl net.IPLimiter, j jwt.JWT, trustedProxies []string, header string) Server {
	t.Helper()

	memfs, err := fs.NewMemFilesystem(fs.MemConfig{})
	require.NoError(t, err)

	s, err := NewServer(Config{
		Filesystems: []httpfs.FS{{
			Name:       "mem",
			Mountpoint: "/",
			Filesystem: memfs,
		}},
		IPLimiter:            ipl,
		JWT:                  j,
		Router:               router.NewDummyRouter(),
		TrustedProxies:       trustedProxies,
		TrustedProxiesHeader: header,
	})
	require.NoError(t, err)

	return s
}

// spoofedLocalhost are headers a client could send to pretend it connects from localhost.
var spoofedLocalhost = []struct {
	name   string
	header string
	value  string
}{
	{"xff ipv4", "X-Forwarded-For", "127.0.0.1"},
	{"xff ipv6", "X-Forwarded-For", "::1"},
	{"xff ipv6 brackets", "X-Forwarded-For", "[::1]"},
	{"xff list", "X-Forwarded-For", "127.0.0.1, 203.0.113.7"},
	{"real-ip ipv4", "X-Real-IP", "127.0.0.1"},
	{"real-ip ipv6", "X-Real-IP", "::1"},
}

// remoteClients are peers that are not localhost: a public address, the docker bridge
// gateway (a private address) and a public IPv6 address.
var remoteClients = []string{
	"192.0.2.1:1234",
	"172.17.0.1:40000",
	"[2001:db8::1]:1234",
}

func clientIPRequest(remoteAddr, header, value string) *http.Request {
	req := httptest.NewRequest(http.MethodGet, "/api/v3/session", nil)
	req.RemoteAddr = remoteAddr
	if header != "" {
		req.Header.Set(header, value)
	}

	return req
}

func TestDisableLocalhostIgnoresForwardingHeaders(t *testing.T) {
	j, err := jwt.New(jwt.Config{
		Realm:         "core",
		Secret:        "secret",
		SkipLocalhost: true,
	})
	require.NoError(t, err)

	s := newClientIPTestServer(t, nil, j)

	for _, remote := range remoteClients {
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, clientIPRequest(remote, "", ""))
		require.Equal(t, http.StatusUnauthorized, rec.Code, "%s without header", remote)

		for _, h := range spoofedLocalhost {
			rec := httptest.NewRecorder()
			s.ServeHTTP(rec, clientIPRequest(remote, h.header, h.value))
			require.Equal(t, http.StatusUnauthorized, rec.Code, "%s with %s", remote, h.name)
		}
	}

	// Connections from localhost are still let through. With forwarding headers they come
	// from a proxy on the same host that isn't trusted, so they don't count as localhost.
	for _, remote := range []string{"127.0.0.1:1234", "[::1]:1234"} {
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, clientIPRequest(remote, "", ""))
		require.Equal(t, http.StatusOK, rec.Code, "%s without header", remote)

		rec = httptest.NewRecorder()
		s.ServeHTTP(rec, clientIPRequest(remote, "X-Forwarded-For", "203.0.113.7"))
		require.Equal(t, http.StatusUnauthorized, rec.Code, "%s with foreign xff", remote)
	}
}

func TestIPAllowlistIgnoresForwardingHeaders(t *testing.T) {
	ipl, err := net.NewIPLimiter(nil, []string{"127.0.0.1/32", "::1/128"})
	require.NoError(t, err)

	s := newClientIPTestServer(t, ipl, nil)

	for _, remote := range remoteClients {
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, clientIPRequest(remote, "", ""))
		require.Equal(t, http.StatusForbidden, rec.Code, "%s without header", remote)

		for _, h := range spoofedLocalhost {
			rec := httptest.NewRecorder()
			s.ServeHTTP(rec, clientIPRequest(remote, h.header, h.value))
			require.Equal(t, http.StatusForbidden, rec.Code, "%s with %s", remote, h.name)
		}
	}

	for _, remote := range []string{"127.0.0.1:1234", "[::1]:1234"} {
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, clientIPRequest(remote, "X-Forwarded-For", "203.0.113.7"))
		require.Equal(t, http.StatusOK, rec.Code, "%s with foreign xff", remote)
	}
}

func TestIPBlocklistIgnoresForwardingHeaders(t *testing.T) {
	ipl, err := net.NewIPLimiter([]string{"192.0.2.0/24"}, nil)
	require.NoError(t, err)

	s := newClientIPTestServer(t, ipl, nil)

	for _, value := range []string{"10.0.0.1", "203.0.113.7", "127.0.0.1"} {
		for _, header := range []string{"X-Forwarded-For", "X-Real-IP"} {
			rec := httptest.NewRecorder()
			s.ServeHTTP(rec, clientIPRequest("192.0.2.1:1234", header, value))
			require.Equal(t, http.StatusForbidden, rec.Code, "%s: %s", header, value)
		}
	}

	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, clientIPRequest("198.51.100.1:1234", "X-Forwarded-For", "192.0.2.1"))
	require.Equal(t, http.StatusOK, rec.Code)
}

func TestTrustedProxyClientAddress(t *testing.T) {
	// A proxy on the same host
	trusted := []string{"127.0.0.1/32", "::1/128"}

	j, err := jwt.New(jwt.Config{
		Realm:         "core",
		Secret:        "secret",
		SkipLocalhost: true,
	})
	require.NoError(t, err)

	ipl, err := net.NewIPLimiter(nil, []string{"10.0.0.0/16", "127.0.0.1/32", "::1/128"})
	require.NoError(t, err)

	auth := newClientIPTestServerWithProxies(t, nil, j, trusted)
	allow := newClientIPTestServerWithProxies(t, ipl, nil, trusted)

	tests := []struct {
		name   string
		remote string
		xff    string
		auth   int
		allow  int
	}{
		{"client behind proxy", "127.0.0.1:1234", "203.0.113.7", http.StatusUnauthorized, http.StatusForbidden},
		{"client spoofs localhost", "127.0.0.1:1234", "127.0.0.1, 203.0.113.7", http.StatusUnauthorized, http.StatusForbidden},
		{"client spoofs ipv6 localhost", "[::1]:1234", "::1, 2001:db8::1", http.StatusUnauthorized, http.StatusForbidden},
		{"client spoofs internal", "127.0.0.1:1234", "10.0.10.5, 203.0.113.7", http.StatusUnauthorized, http.StatusForbidden},
		{"internal client behind proxy", "127.0.0.1:1234", "10.0.10.5", http.StatusUnauthorized, http.StatusOK},
		{"local client of the proxy", "127.0.0.1:1234", "127.0.0.1", http.StatusOK, http.StatusOK},
		{"local request", "127.0.0.1:1234", "", http.StatusOK, http.StatusOK},
		{"direct client spoofs", "192.0.2.1:1234", "127.0.0.1", http.StatusUnauthorized, http.StatusForbidden},
		{"direct internal client", "10.0.10.5:1234", "203.0.113.7", http.StatusUnauthorized, http.StatusOK},
	}

	for _, test := range tests {
		header := ""
		if len(test.xff) != 0 {
			header = "X-Forwarded-For"
		}

		rec := httptest.NewRecorder()
		auth.ServeHTTP(rec, clientIPRequest(test.remote, header, test.xff))
		require.Equal(t, test.auth, rec.Code, "auth: %s", test.name)

		rec = httptest.NewRecorder()
		allow.ServeHTTP(rec, clientIPRequest(test.remote, header, test.xff))
		require.Equal(t, test.allow, rec.Code, "allowlist: %s", test.name)
	}
}

func TestDisableLocalhostBehindUnknownProxy(t *testing.T) {
	tests := []struct {
		name    string
		remote  string
		header  string
		value   string
		status  int
		trusted []string
	}{
		{"local request", "127.0.0.1:1234", "", "", http.StatusOK, nil},
		{"local ipv6 request", "[::1]:1234", "", "", http.StatusOK, nil},
		{"unknown proxy", "127.0.0.1:1234", "X-Forwarded-For", "203.0.113.7", http.StatusUnauthorized, nil},
		{"unknown proxy with localhost client", "127.0.0.1:1234", "X-Forwarded-For", "127.0.0.1", http.StatusUnauthorized, nil},
		{"unknown ipv6 proxy", "[::1]:1234", "X-Real-IP", "2001:db8::1", http.StatusUnauthorized, nil},
		{"trusted proxy", "127.0.0.1:1234", "X-Forwarded-For", "203.0.113.7", http.StatusUnauthorized, []string{"127.0.0.1/32"}},
		{"trusted proxy with localhost client", "127.0.0.1:1234", "X-Forwarded-For", "127.0.0.1", http.StatusOK, []string{"127.0.0.1/32"}},
		{"trusted proxy without header", "127.0.0.1:1234", "", "", http.StatusOK, []string{"127.0.0.1/32"}},
	}

	for _, test := range tests {
		j, err := jwt.New(jwt.Config{
			Realm:         "core",
			Secret:        "secret",
			SkipLocalhost: true,
		})
		require.NoError(t, err)

		s := newClientIPTestServerWithProxies(t, nil, j, test.trusted)

		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, clientIPRequest(test.remote, test.header, test.value))
		require.Equal(t, test.status, rec.Code, test.name)
	}
}

func TestTrustedProxyRealIPHeader(t *testing.T) {
	// A proxy on the same host that sets X-Real-IP and passes on X-Forwarded-For from the
	// client, like nginx with "proxy_set_header X-Real-IP $remote_addr;"
	trusted := []string{"127.0.0.1/32", "::1/128"}

	ipl, err := net.NewIPLimiter(nil, []string{"10.0.0.0/16", "127.0.0.1/32", "::1/128"})
	require.NoError(t, err)

	j, err := jwt.New(jwt.Config{
		Realm:         "core",
		Secret:        "secret",
		SkipLocalhost: true,
	})
	require.NoError(t, err)

	allow := newClientIPTestServerWithHeader(t, ipl, nil, trusted, "X-Real-IP")
	auth := newClientIPTestServerWithHeader(t, nil, j, trusted, "X-Real-IP")

	tests := []struct {
		name   string
		xff    string
		realIP string
		allow  int
		auth   int
	}{
		{"client", "", "203.0.113.7", http.StatusForbidden, http.StatusUnauthorized},
		{"client sends internal xff", "10.0.10.5", "203.0.113.7", http.StatusForbidden, http.StatusUnauthorized},
		{"client sends localhost xff", "127.0.0.1", "203.0.113.7", http.StatusForbidden, http.StatusUnauthorized},
		{"internal client", "", "10.0.10.5", http.StatusOK, http.StatusUnauthorized},
		{"local client of the proxy", "203.0.113.7", "127.0.0.1", http.StatusOK, http.StatusOK},
		{"proxy without header", "", "", http.StatusOK, http.StatusOK},
	}

	for _, test := range tests {
		req := clientIPRequest("127.0.0.1:1234", "", "")
		if len(test.xff) != 0 {
			req.Header.Set("X-Forwarded-For", test.xff)
		}
		if len(test.realIP) != 0 {
			req.Header.Set("X-Real-IP", test.realIP)
		}

		rec := httptest.NewRecorder()
		allow.ServeHTTP(rec, req)
		require.Equal(t, test.allow, rec.Code, "allowlist: %s", test.name)

		rec = httptest.NewRecorder()
		auth.ServeHTTP(rec, req)
		require.Equal(t, test.auth, rec.Code, "auth: %s", test.name)
	}
}
