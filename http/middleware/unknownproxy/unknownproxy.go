// Package unknownproxy marks requests that probably come through a proxy on the same
// host that isn't a trusted proxy.
package unknownproxy

import (
	"net"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/datarhei/core/v16/http/clientip"
	"github.com/datarhei/core/v16/log"

	"github.com/labstack/echo/v4"
	"github.com/labstack/echo/v4/middleware"
)

const markKey = "unknownproxy.marked"

// warnInterval is the minimum time between two warnings about requests
// from an unknown proxy.
const warnInterval = time.Minute

type Config struct {
	// Skipper defines a function to skip middleware.
	Skipper middleware.Skipper

	// TrustedProxies are the address ranges of trusted proxies in CIDR notation.
	TrustedProxies []string

	// Header is the header from which the client address is taken for trusted proxies.
	// Requests with this header are checked as well, in addition to X-Forwarded-For and
	// X-Real-IP. Optional.
	Header string

	// Logger for the warnings, optional.
	Logger log.Logger
}

// NewWithConfig returns a middleware that marks requests that probably come
// from a proxy on the same host that isn't a trusted proxy: the request comes from a
// loopback address that isn't trusted, and it has a X-Forwarded-For or X-Real-IP header.
// The address of such a request is the address of the proxy, so it must not count as
// localhost. Use Marked to check for the mark. A warning is logged at most
// once per minute.
//
// Requests from other addresses aren't marked, because only localhost has a meaning,
// and the address of a proxy on another host isn't localhost.
func NewWithConfig(config Config) (echo.MiddlewareFunc, error) {
	if config.Skipper == nil {
		config.Skipper = middleware.DefaultSkipper
	}

	isTrusted, err := clientip.ParseRanges(config.TrustedProxies)
	if err != nil {
		return nil, err
	}

	forwardingHeaders := []string{echo.HeaderXForwardedFor, echo.HeaderXRealIP}
	if header := http.CanonicalHeaderKey(strings.TrimSpace(config.Header)); len(header) != 0 && !slices.Contains(forwardingHeaders, header) {
		forwardingHeaders = append(forwardingHeaders, header)
	}

	logger := config.Logger
	if logger == nil {
		logger = log.New("")
	}

	lastWarning := atomic.Int64{}

	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			if config.Skipper(c) {
				return next(c)
			}

			req := c.Request()

			headers := []string{}
			for _, header := range forwardingHeaders {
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

			c.Set(markKey, true)

			now := time.Now().UnixNano()
			last := lastWarning.Load()
			if now-last >= int64(warnInterval) && lastWarning.CompareAndSwap(last, now) {
				logger.Warn().WithFields(log.Fields{
					"client":  peer.String(),
					"headers": headers,
				}).Log("Request from localhost with forwarding headers, but localhost isn't a trusted proxy. The request doesn't count as localhost. If the core runs behind a proxy on this host, add 127.0.0.1/32 or ::1/128 to api.trusted_proxies.")
			}

			return next(c)
		}
	}, nil
}

// Marked returns whether the request has been marked by the middleware, i.e. whether
// it probably comes from a proxy on the same host that isn't trusted.
func Marked(c echo.Context) bool {
	marked, ok := c.Get(markKey).(bool)

	return ok && marked
}
