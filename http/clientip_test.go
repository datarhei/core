package http

import (
	"io"
	gonet "net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"

	httpfs "github.com/datarhei/core/v16/http/fs"
	"github.com/datarhei/core/v16/http/router"
	"github.com/datarhei/core/v16/iam"
	iamidentity "github.com/datarhei/core/v16/iam/identity"
	"github.com/datarhei/core/v16/iam/policy"
	"github.com/datarhei/core/v16/io/fs"
	"github.com/datarhei/core/v16/net"
	"github.com/datarhei/core/v16/rtmp"
	"github.com/datarhei/core/v16/session"

	"github.com/stretchr/testify/require"
)

// spoofedHeaders are forwarding headers a client could send to choose its own address.
var spoofedHeaders = []struct {
	name   string
	header string
	value  string
}{
	{"xff localhost", "X-Forwarded-For", "127.0.0.1"},
	{"xff localhost ipv6", "X-Forwarded-For", "::1"},
	{"xff localhost ipv6 brackets", "X-Forwarded-For", "[::1]"},
	{"xff internal", "X-Forwarded-For", "10.0.10.5"},
	{"xff list", "X-Forwarded-For", "127.0.0.1, 203.0.113.7"},
	{"real-ip localhost", "X-Real-IP", "127.0.0.1"},
	{"real-ip localhost ipv6", "X-Real-IP", "::1"},
	{"real-ip internal", "X-Real-IP", "10.0.10.5"},
}

// remoteClients are peers outside of the allowlist used in the tests: a public address, the
// docker bridge gateway (a private address) and a public IPv6 address.
var remoteClients = []string{
	"192.0.2.1:1234",
	"172.17.0.1:40000",
	"[2001:db8::1]:1234",
}

type flvRTMP struct {
	rtmp.Server

	lock    sync.Mutex
	remotes []string
}

func (r *flvRTMP) PlayFLV(remote gonet.Addr, u *url.URL, user string) (io.ReadCloser, error) {
	r.lock.Lock()
	defer r.lock.Unlock()

	r.remotes = append(r.remotes, remote.String())

	return nil, &rtmp.PlayError{Message: "NOTFOUND"}
}

func (r *flvRTMP) Remotes() []string {
	r.lock.Lock()
	defer r.lock.Unlock()

	remotes := r.remotes
	r.remotes = nil

	return remotes
}

type skipperIPs struct {
	lock sync.Mutex
	ips  []string
	skip bool
}

func (s *skipperIPs) Skipper(ip string) bool {
	s.lock.Lock()
	defer s.lock.Unlock()

	s.ips = append(s.ips, ip)

	return s.skip
}

func (s *skipperIPs) IPs() []string {
	s.lock.Lock()
	defer s.lock.Unlock()

	ips := s.ips
	s.ips = nil

	return ips
}

func newClientIPTestServer(t *testing.T, ipl net.IPLimitValidator, skipper func(ip string) bool, r rtmp.Server) http.Handler {
	t.Helper()

	return newClientIPTestServerWithProxies(t, ipl, skipper, r, nil)
}

func newClientIPTestServerWithProxies(t *testing.T, ipl net.IPLimitValidator, skipper func(ip string) bool, r rtmp.Server, trustedProxies []string) http.Handler {
	t.Helper()

	return newClientIPTestServerWithHeader(t, ipl, skipper, r, trustedProxies, "")
}

func newClientIPTestServerWithHeader(t *testing.T, ipl net.IPLimitValidator, skipper func(ip string) bool, r rtmp.Server, trustedProxies []string, header string) http.Handler {
	t.Helper()

	memfs, err := fs.NewMemFilesystem(fs.MemConfig{})
	require.NoError(t, err)

	iamfs, err := fs.NewMemFilesystem(fs.MemConfig{})
	require.NoError(t, err)

	policyAdapter, err := policy.NewJSONAdapter(iamfs, "./policy.json", nil)
	require.NoError(t, err)

	identityAdapter, err := iamidentity.NewJSONAdapter(iamfs, "./users.json", nil)
	require.NoError(t, err)

	i, err := iam.New(iam.Config{
		PolicyAdapter:   policyAdapter,
		IdentityAdapter: identityAdapter,
		Superuser:       iamidentity.User{Name: "admin"},
		JWTRealm:        "datarhei-core",
		JWTSecret:       "1234567890",
	})
	require.NoError(t, err)

	// Anonymous users may play the FLV streams, like with the default policies.
	err = i.AddPolicy("$anon", "$none", []string{"fs"}, "/rtmp/**", []string{"GET", "HEAD"})
	require.NoError(t, err)

	sessions, err := session.New(session.Config{})
	require.NoError(t, err)

	for _, id := range []string{"hls", "hlsingress", "http"} {
		_, err := sessions.Register(id, session.CollectorConfig{})
		require.NoError(t, err)
	}

	config := Config{
		Sessions: sessions,
		Filesystems: []httpfs.FS{{
			Name:       "mem",
			Mountpoint: "/",
			Filesystem: memfs,
		}},
		IPLimiter:            ipl,
		TrustedProxies:       trustedProxies,
		TrustedProxiesHeader: header,
		Router:               router.NewDummyRouter(),
		IAM:                  i,
		IAMSkipper:           skipper,
	}

	if r != nil {
		config.RTMP = r
		config.RTMPHTTPFLVMount = "/rtmp"
	}

	s, err := NewServer(config)
	require.NoError(t, err)

	return s
}

func clientIPRequest(path, remoteAddr, header, value string) *http.Request {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.RemoteAddr = remoteAddr
	if header != "" {
		req.Header.Set(header, value)
	}

	return req
}

func peerIP(remoteAddr string) string {
	host, _, _ := gonet.SplitHostPort(remoteAddr)
	return host
}

func TestIPAllowlistIgnoresForwardingHeaders(t *testing.T) {
	ipl, err := net.NewIPLimiter(nil, []string{"10.0.0.0/16", "127.0.0.1/32", "::1/128"})
	require.NoError(t, err)

	s := newClientIPTestServer(t, ipl, func(string) bool { return true }, nil)

	for _, path := range []string{"/api", "/api/v3/foobar"} {
		for _, remote := range remoteClients {
			rec := httptest.NewRecorder()
			s.ServeHTTP(rec, clientIPRequest(path, remote, "", ""))
			require.Equal(t, http.StatusForbidden, rec.Code, "%s from %s without header", path, remote)

			for _, h := range spoofedHeaders {
				rec := httptest.NewRecorder()
				s.ServeHTTP(rec, clientIPRequest(path, remote, h.header, h.value))
				require.Equal(t, http.StatusForbidden, rec.Code, "%s from %s with %s", path, remote, h.name)
			}
		}
	}

	// Clients in the allowlist get through, whatever header they send.
	for _, remote := range []string{"10.0.10.5:1234", "127.0.0.1:1234", "[::1]:1234"} {
		for _, h := range []struct{ header, value string }{{"", ""}, {"X-Forwarded-For", "203.0.113.7"}, {"X-Real-IP", "203.0.113.7"}} {
			rec := httptest.NewRecorder()
			s.ServeHTTP(rec, clientIPRequest("/api/v3/foobar", remote, h.header, h.value))
			require.Equal(t, http.StatusNotFound, rec.Code, "%s with %s: %s", remote, h.header, h.value)
		}
	}
}

func TestIPBlocklistIgnoresForwardingHeaders(t *testing.T) {
	ipl, err := net.NewIPLimiter([]string{"192.0.2.0/24"}, nil)
	require.NoError(t, err)

	s := newClientIPTestServer(t, ipl, func(string) bool { return true }, nil)

	for _, value := range []string{"10.0.10.5", "203.0.113.7", "127.0.0.1"} {
		for _, header := range []string{"X-Forwarded-For", "X-Real-IP"} {
			rec := httptest.NewRecorder()
			s.ServeHTTP(rec, clientIPRequest("/api/v3/foobar", "192.0.2.1:1234", header, value))
			require.Equal(t, http.StatusForbidden, rec.Code, "%s: %s", header, value)
		}
	}

	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, clientIPRequest("/api/v3/foobar", "198.51.100.1:1234", "X-Forwarded-For", "192.0.2.1"))
	require.Equal(t, http.StatusNotFound, rec.Code)
}

func TestIAMSkipperGetsPeerAddress(t *testing.T) {
	skipper := &skipperIPs{}

	s := newClientIPTestServer(t, nil, skipper.Skipper, nil)

	for _, remote := range append(remoteClients, "127.0.0.1:1234", "[::1]:1234") {
		for _, h := range spoofedHeaders {
			rec := httptest.NewRecorder()
			s.ServeHTTP(rec, clientIPRequest("/api/v3/foobar", remote, h.header, h.value))
			require.Equal(t, http.StatusForbidden, rec.Code, "%s with %s", remote, h.name)

			ips := skipper.IPs()
			require.NotEmpty(t, ips, "%s with %s", remote, h.name)

			// A request from localhost with forwarding headers comes from an unknown proxy,
			// so its address isn't known
			expects := peerIP(remote)
			if expects == "127.0.0.1" || expects == "::1" {
				expects = ""
			}

			for _, ip := range ips {
				require.Equal(t, expects, ip, "%s with %s", remote, h.name)
			}
		}
	}
}

func TestFLVPlayGetsPeerAddress(t *testing.T) {
	r := &flvRTMP{}

	s := newClientIPTestServer(t, nil, func(string) bool { return true }, r)

	headers := append(spoofedHeaders, []struct {
		name   string
		header string
		value  string
	}{
		{"xff hostname", "X-Forwarded-For", "localhost"},
		{"real-ip hostname", "X-Real-IP", "localhost"},
	}...)

	for _, remote := range append(remoteClients, "127.0.0.1:1234") {
		for _, h := range headers {
			rec := httptest.NewRecorder()
			s.ServeHTTP(rec, clientIPRequest("/rtmp/live/stream", remote, h.header, h.value))
			require.Equal(t, http.StatusNotFound, rec.Code, "%s with %s", remote, h.name)

			remotes := r.Remotes()
			require.Equal(t, []string{peerIP(remote)}, remotes, "%s with %s", remote, h.name)
		}
	}
}

func TestTrustedProxyClientAddress(t *testing.T) {
	// A proxy on the same host, and an allowlist like in production
	trusted := []string{"127.0.0.1/32", "::1/128"}

	ipl, err := net.NewIPLimiter(nil, []string{"10.0.0.0/16", "127.0.0.1/32", "::1/128"})
	require.NoError(t, err)

	skipper := &skipperIPs{skip: true}
	r := &flvRTMP{}

	s := newClientIPTestServerWithProxies(t, ipl, skipper.Skipper, r, trusted)

	tests := []struct {
		name    string
		remote  string
		xff     string
		expects string
		status  int
	}{
		{"client behind proxy", "127.0.0.1:1234", "203.0.113.7", "203.0.113.7", http.StatusForbidden},
		{"client spoofs localhost", "127.0.0.1:1234", "127.0.0.1, 203.0.113.7", "203.0.113.7", http.StatusForbidden},
		{"client spoofs internal", "[::1]:1234", "10.0.10.5, 2001:db8::1", "2001:db8::1", http.StatusForbidden},
		{"internal client behind proxy", "127.0.0.1:1234", "10.0.10.5", "10.0.10.5", http.StatusNotFound},
		{"local request", "127.0.0.1:1234", "", "127.0.0.1", http.StatusNotFound},
		{"direct client spoofs", "192.0.2.1:1234", "10.0.10.5", "192.0.2.1", http.StatusForbidden},
		{"direct internal client", "10.0.10.5:1234", "203.0.113.7", "10.0.10.5", http.StatusNotFound},
	}

	for _, test := range tests {
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, clientIPRequest("/api/v3/foobar", test.remote, "X-Forwarded-For", test.xff))
		require.Equal(t, test.status, rec.Code, test.name)

		ips := skipper.IPs()
		require.NotEmpty(t, ips, test.name)
		for _, ip := range ips {
			require.Equal(t, test.expects, ip, test.name)
		}

		rec = httptest.NewRecorder()
		s.ServeHTTP(rec, clientIPRequest("/rtmp/live/stream", test.remote, "X-Forwarded-For", test.xff))
		require.Equal(t, http.StatusNotFound, rec.Code, test.name)
		require.Equal(t, []string{test.expects}, r.Remotes(), test.name)

		skipper.IPs()
	}
}

// iamSkipper is the IAM skipper of the core (app/api).
func iamSkipper(authEnable, disableLocalhost bool) func(ip string) bool {
	return func(ip string) bool {
		if !authEnable {
			return true
		}

		return disableLocalhost && (ip == "127.0.0.1" || ip == "::1")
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
		{"local request", "127.0.0.1:1234", "", "", http.StatusNotFound, nil},
		{"local ipv6 request", "[::1]:1234", "", "", http.StatusNotFound, nil},
		{"unknown proxy", "127.0.0.1:1234", "X-Forwarded-For", "203.0.113.7", http.StatusForbidden, nil},
		{"unknown proxy with localhost client", "127.0.0.1:1234", "X-Forwarded-For", "127.0.0.1", http.StatusForbidden, nil},
		{"unknown ipv6 proxy", "[::1]:1234", "X-Real-IP", "2001:db8::1", http.StatusForbidden, nil},
		{"trusted proxy", "127.0.0.1:1234", "X-Forwarded-For", "203.0.113.7", http.StatusForbidden, []string{"127.0.0.1/32"}},
		{"trusted proxy with localhost client", "127.0.0.1:1234", "X-Forwarded-For", "127.0.0.1", http.StatusNotFound, []string{"127.0.0.1/32"}},
		{"trusted proxy without header", "127.0.0.1:1234", "", "", http.StatusNotFound, []string{"127.0.0.1/32"}},
	}

	for _, test := range tests {
		s := newClientIPTestServerWithProxies(t, nil, iamSkipper(true, true), nil, test.trusted)

		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, clientIPRequest("/api/v3/foobar", test.remote, test.header, test.value))
		require.Equal(t, test.status, rec.Code, test.name)
	}

	// Without authentication everything is let through
	s := newClientIPTestServer(t, nil, iamSkipper(false, true), nil)

	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, clientIPRequest("/api/v3/foobar", "127.0.0.1:1234", "X-Forwarded-For", "203.0.113.7"))
	require.Equal(t, http.StatusNotFound, rec.Code)
}

func TestTrustedProxyRealIPHeader(t *testing.T) {
	// A proxy on the same host that sets X-Real-IP and passes on X-Forwarded-For from the
	// client, like nginx with "proxy_set_header X-Real-IP $remote_addr;"
	trusted := []string{"127.0.0.1/32", "::1/128"}

	ipl, err := net.NewIPLimiter(nil, []string{"10.0.0.0/16", "127.0.0.1/32", "::1/128"})
	require.NoError(t, err)

	allow := newClientIPTestServerWithHeader(t, ipl, func(string) bool { return true }, nil, trusted, "X-Real-IP")
	auth := newClientIPTestServerWithHeader(t, nil, iamSkipper(true, true), nil, trusted, "X-Real-IP")

	tests := []struct {
		name   string
		xff    string
		realIP string
		allow  int
		auth   int
	}{
		{"client", "", "203.0.113.7", http.StatusForbidden, http.StatusForbidden},
		{"client sends internal xff", "10.0.10.5", "203.0.113.7", http.StatusForbidden, http.StatusForbidden},
		{"client sends localhost xff", "127.0.0.1", "203.0.113.7", http.StatusForbidden, http.StatusForbidden},
		{"internal client", "", "10.0.10.5", http.StatusNotFound, http.StatusForbidden},
		{"local client of the proxy", "203.0.113.7", "127.0.0.1", http.StatusNotFound, http.StatusNotFound},
		{"proxy without header", "", "", http.StatusNotFound, http.StatusNotFound},
	}

	for _, test := range tests {
		req := clientIPRequest("/api/v3/foobar", "127.0.0.1:1234", "X-Forwarded-For", test.xff)
		if len(test.xff) == 0 {
			req.Header.Del("X-Forwarded-For")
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
