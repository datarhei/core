package clientip

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestIPExtractorWithoutTrustedProxies(t *testing.T) {
	extractor, err := NewExtractor(nil, "")
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "127.0.0.1:1234"
	req.Header.Set("X-Forwarded-For", "203.0.113.7")
	req.Header.Set("X-Real-IP", "203.0.113.8")

	require.Equal(t, "127.0.0.1", extractor(req))
}

func TestIPExtractorInvalidRanges(t *testing.T) {
	for _, cidr := range []string{"127.0.0.1", "foobar", "10.0.0.0/33", ""} {
		_, err := NewExtractor([]string{cidr}, "")
		require.Error(t, err, cidr)
	}
}

func TestIPExtractorTrustedProxies(t *testing.T) {
	extractor, err := NewExtractor([]string{"127.0.0.1/32", "::1/128", "10.0.0.0/8"}, "")
	require.NoError(t, err)

	tests := []struct {
		name    string
		remote  string
		xff     []string
		realIP  string
		expects string
	}{
		{"untrusted peer", "192.0.2.1:1234", []string{"203.0.113.7"}, "203.0.113.8", "192.0.2.1"},
		{"untrusted private peer", "172.17.0.1:40000", []string{"127.0.0.1"}, "127.0.0.1", "172.17.0.1"},
		{"untrusted ipv6 peer", "[2001:db8::1]:1234", []string{"::1"}, "", "2001:db8::1"},
		{"trusted peer without headers", "127.0.0.1:1234", nil, "", "127.0.0.1"},
		{"client", "127.0.0.1:1234", []string{"203.0.113.7"}, "", "203.0.113.7"},
		{"client sends its own header", "127.0.0.1:1234", []string{"127.0.0.1, 203.0.113.7"}, "", "203.0.113.7"},
		{"client sends its own internal address", "127.0.0.1:1234", []string{"10.0.10.5, 203.0.113.7"}, "", "203.0.113.7"},
		{"several header lines", "127.0.0.1:1234", []string{"127.0.0.1", "203.0.113.7"}, "", "203.0.113.7"},
		{"chain of proxies", "127.0.0.1:1234", []string{"198.51.100.1, 203.0.113.7, 10.1.2.3"}, "", "203.0.113.7"},
		{"internal client", "127.0.0.1:1234", []string{"10.0.10.5"}, "", "10.0.10.5"},
		{"all hops trusted", "127.0.0.1:1234", []string{"10.0.10.5, 10.1.2.3"}, "", "10.0.10.5"},
		{"garbage behind trusted hop", "127.0.0.1:1234", []string{"foobar, 10.1.2.3"}, "", "10.1.2.3"},
		{"garbage", "127.0.0.1:1234", []string{"foobar"}, "", "127.0.0.1"},
		{"empty entry", "127.0.0.1:1234", []string{"203.0.113.7,,10.1.2.3"}, "", "10.1.2.3"},
		{"hostname", "127.0.0.1:1234", []string{"localhost"}, "", "127.0.0.1"},
		{"xff before real-ip", "127.0.0.1:1234", []string{"203.0.113.7"}, "203.0.113.8", "203.0.113.7"},
		{"real-ip", "127.0.0.1:1234", nil, "203.0.113.8", "127.0.0.1"},
		{"real-ip garbage", "127.0.0.1:1234", nil, "localhost", "127.0.0.1"},
		{"ipv6 proxy", "[::1]:1234", []string{"2001:db8::7"}, "", "2001:db8::7"},
		{"ipv6 brackets", "[::1]:1234", []string{"[2001:db8::7]"}, "", "2001:db8::7"},
		{"ipv6 with port", "[::1]:1234", []string{"[2001:db8::7]:4711"}, "", "2001:db8::7"},
		{"ipv4 with port", "[::1]:1234", []string{"203.0.113.7:4711"}, "", "203.0.113.7"},
		{"ipv6 real-ip", "[::1]:1234", nil, "[2001:db8::7]", "::1"},
	}

	for _, test := range tests {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.RemoteAddr = test.remote
		for _, xff := range test.xff {
			req.Header.Add("X-Forwarded-For", xff)
		}
		if len(test.realIP) != 0 {
			req.Header.Set("X-Real-IP", test.realIP)
		}

		require.Equal(t, test.expects, extractor(req), test.name)
	}
}

func TestIPExtractorDefaultHeader(t *testing.T) {
	for _, header := range []string{"", " ", "X-Forwarded-For", "x-forwarded-for"} {
		extractor, err := NewExtractor([]string{"127.0.0.1/32"}, header)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.RemoteAddr = "127.0.0.1:1234"
		req.Header.Set("X-Forwarded-For", "203.0.113.7")
		req.Header.Set("X-Real-IP", "203.0.113.8")

		require.Equal(t, "203.0.113.7", extractor(req), "'%s'", header)
	}
}

func TestIPExtractorRealIPHeader(t *testing.T) {
	for _, header := range []string{"X-Real-IP", "x-real-ip"} {
		extractor, err := NewExtractor([]string{"127.0.0.1/32", "::1/128", "10.0.0.0/8"}, header)
		require.NoError(t, err)

		tests := []struct {
			name    string
			remote  string
			xff     []string
			realIP  []string
			expects string
		}{
			{"untrusted peer", "192.0.2.1:1234", nil, []string{"203.0.113.8"}, "192.0.2.1"},
			{"untrusted private peer", "172.17.0.1:40000", nil, []string{"127.0.0.1"}, "172.17.0.1"},
			{"trusted peer without headers", "127.0.0.1:1234", nil, nil, "127.0.0.1"},
			{"real-ip", "127.0.0.1:1234", nil, []string{"203.0.113.8"}, "203.0.113.8"},
			{"client sends its own xff", "127.0.0.1:1234", []string{"10.0.10.5"}, []string{"203.0.113.8"}, "203.0.113.8"},
			{"only xff", "127.0.0.1:1234", []string{"203.0.113.7"}, nil, "127.0.0.1"},
			{"trusted address", "127.0.0.1:1234", nil, []string{"10.0.10.5"}, "10.0.10.5"},
			{"list", "127.0.0.1:1234", nil, []string{"10.0.10.5, 203.0.113.8"}, "127.0.0.1"},
			{"several header lines", "127.0.0.1:1234", nil, []string{"10.0.10.5", "203.0.113.8"}, "127.0.0.1"},
			{"garbage", "127.0.0.1:1234", nil, []string{"localhost"}, "127.0.0.1"},
			{"empty", "127.0.0.1:1234", nil, []string{""}, "127.0.0.1"},
			{"ipv4 with port", "127.0.0.1:1234", nil, []string{"203.0.113.8:4711"}, "203.0.113.8"},
			{"ipv6", "[::1]:1234", nil, []string{"2001:db8::7"}, "2001:db8::7"},
			{"ipv6 brackets", "[::1]:1234", nil, []string{"[2001:db8::7]"}, "2001:db8::7"},
			{"ipv6 with port", "[::1]:1234", nil, []string{"[2001:db8::7]:4711"}, "2001:db8::7"},
		}

		for _, test := range tests {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.RemoteAddr = test.remote
			for _, xff := range test.xff {
				req.Header.Add("X-Forwarded-For", xff)
			}
			for _, realIP := range test.realIP {
				req.Header.Add("X-Real-IP", realIP)
			}

			require.Equal(t, test.expects, extractor(req), "%s: %s", header, test.name)
		}
	}
}

func TestIPExtractorCustomHeader(t *testing.T) {
	extractor, err := NewExtractor([]string{"127.0.0.1/32"}, "CF-Connecting-IP")
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "127.0.0.1:1234"
	req.Header.Set("X-Forwarded-For", "203.0.113.7")
	req.Header.Set("X-Real-IP", "203.0.113.8")
	req.Header.Set("Cf-Connecting-Ip", "203.0.113.9")

	require.Equal(t, "203.0.113.9", extractor(req))

	// From an untrusted peer the header is ignored
	req.RemoteAddr = "192.0.2.1:1234"
	require.Equal(t, "192.0.2.1", extractor(req))

	// Without trusted proxies the header is ignored as well
	extractor, err = NewExtractor(nil, "CF-Connecting-IP")
	require.NoError(t, err)

	req.RemoteAddr = "127.0.0.1:1234"
	require.Equal(t, "127.0.0.1", extractor(req))
}
