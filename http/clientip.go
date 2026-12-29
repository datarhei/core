package http

import (
	"fmt"
	"net"
	"net/http"
	"strings"

	"github.com/labstack/echo/v4"
)

// newIPExtractor returns the function that determines the address of a client. Without trusted
// proxies it's the address of the connection, because any client can set forwarding headers.
//
// With trusted proxies, the forwarding headers are only used for connections from one of the
// trusted proxies. The X-Forwarded-For header is read from right to left, skipping the addresses
// of trusted proxies. The first address that isn't trusted is the client. Without an
// X-Forwarded-For header, the X-Real-IP header is used.
//
// Loopback, link-local or private addresses are not trusted by default, because clients
// can connect from such networks as well. A proxy on the same host needs 127.0.0.1/32 or ::1/128.
func newIPExtractor(trustedProxies []string) (echo.IPExtractor, error) {
	direct := echo.ExtractIPDirect()

	if len(trustedProxies) == 0 {
		return direct, nil
	}

	trusted := []*net.IPNet{}

	for _, cidr := range trustedProxies {
		_, ipnet, err := net.ParseCIDR(strings.TrimSpace(cidr))
		if err != nil {
			return nil, fmt.Errorf("invalid trusted proxy range '%s': %w", cidr, err)
		}

		trusted = append(trusted, ipnet)
	}

	isTrusted := func(ip net.IP) bool {
		for _, ipnet := range trusted {
			if ipnet.Contains(ip) {
				return true
			}
		}

		return false
	}

	return func(req *http.Request) string {
		peer := direct(req)

		peerIP := net.ParseIP(peer)
		if peerIP == nil || !isTrusted(peerIP) {
			return peer
		}

		if values := req.Header.Values(echo.HeaderXForwardedFor); len(values) != 0 {
			hops := strings.Split(strings.Join(values, ","), ",")

			// The address of the last hop that has been checked. It's returned if
			// all hops are trusted or the next hop can't be parsed.
			client := peerIP.String()

			for i := len(hops) - 1; i >= 0; i-- {
				ip := parseForwardedIP(hops[i])
				if ip == nil {
					return client
				}

				client = ip.String()

				if !isTrusted(ip) {
					return client
				}
			}

			return client
		}

		if value := req.Header.Get(echo.HeaderXRealIP); len(value) != 0 {
			if ip := parseForwardedIP(value); ip != nil {
				return ip.String()
			}
		}

		return peerIP.String()
	}, nil
}

// parseForwardedIP parses an address from a forwarding header. IPv6 addresses
// may be in brackets, and some proxies add the port.
func parseForwardedIP(value string) net.IP {
	value = strings.TrimSpace(value)

	if ip := net.ParseIP(strings.TrimSuffix(strings.TrimPrefix(value, "["), "]")); ip != nil {
		return ip
	}

	host, _, err := net.SplitHostPort(value)
	if err != nil {
		return nil
	}

	return net.ParseIP(host)
}
