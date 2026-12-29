package clientip

import (
	"net"
	"strings"
	"sync/atomic"
	"time"

	"github.com/datarhei/core/v16/log"

	"github.com/labstack/echo/v4"
)

const unknownProxyKey = "clientip.unknownproxy"

// unknownProxyWarnInterval is the minimum time between two warnings about requests
// from an unknown proxy.
const unknownProxyWarnInterval = time.Minute

type UnknownProxyConfig struct {
	// TrustedProxies are the address ranges of trusted proxies in CIDR notation.
	TrustedProxies []string

	// Logger for the warnings, optional.
	Logger log.Logger
}

// NewUnknownProxyMiddleware returns a middleware that marks requests that probably come
// from a proxy on the same host that isn't a trusted proxy: the request comes from a
// loopback address that isn't trusted, and it has a X-Forwarded-For or X-Real-IP header.
// The address of such a request is the address of the proxy, so it must not count as
// localhost. Use FromUnknownProxy to check for the mark. A warning is logged at most
// once per minute.
//
// Requests from other addresses aren't marked, because only localhost has a meaning,
// and the address of a proxy on another host isn't localhost.
func NewUnknownProxyMiddleware(config UnknownProxyConfig) (echo.MiddlewareFunc, error) {
	isTrusted, err := parseRanges(config.TrustedProxies)
	if err != nil {
		return nil, err
	}

	logger := config.Logger
	if logger == nil {
		logger = log.New("")
	}

	lastWarning := atomic.Int64{}

	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			req := c.Request()

			headers := []string{}
			for _, header := range []string{echo.HeaderXForwardedFor, echo.HeaderXRealIP} {
				if len(strings.TrimSpace(strings.Join(req.Header.Values(header), ""))) != 0 {
					headers = append(headers, header)
				}
			}

			if len(headers) == 0 {
				return next(c)
			}

			peer := net.ParseIP(echo.ExtractIPDirect()(req))
			if peer == nil || !peer.IsLoopback() || isTrusted(peer) {
				return next(c)
			}

			c.Set(unknownProxyKey, true)

			now := time.Now().UnixNano()
			last := lastWarning.Load()
			if now-last >= int64(unknownProxyWarnInterval) && lastWarning.CompareAndSwap(last, now) {
				logger.Warn().WithFields(log.Fields{
					"client":  peer.String(),
					"headers": headers,
				}).Log("Request from localhost with forwarding headers, but localhost isn't a trusted proxy. The request doesn't count as localhost. If the core runs behind a proxy on this host, add 127.0.0.1/32 or ::1/128 to api.trusted_proxies.")
			}

			return next(c)
		}
	}, nil
}

// FromUnknownProxy returns whether the request has been marked by the middleware from
// NewUnknownProxyMiddleware, i.e. whether it probably comes from a proxy on the same host
// that isn't trusted.
func FromUnknownProxy(c echo.Context) bool {
	marked, ok := c.Get(unknownProxyKey).(bool)

	return ok && marked
}
