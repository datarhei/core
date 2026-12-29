package session

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/datarhei/core/v16/session"

	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/require"
)

type ipCollector struct {
	session.Collector

	lock sync.Mutex
	ips  []string
}

func (c *ipCollector) IsCollectableIP(ip string) bool {
	c.lock.Lock()
	defer c.lock.Unlock()

	c.ips = append(c.ips, ip)

	return true
}

func (c *ipCollector) RegisterAndActivate(id, reference, location, peer string) {}
func (c *ipCollector) Ingress(id string, size int64)                            {}
func (c *ipCollector) Egress(id string, size int64)                             {}

func (c *ipCollector) IPs() []string {
	c.lock.Lock()
	defer c.lock.Unlock()

	ips := c.ips
	c.ips = nil

	return ips
}

func TestHTTPSessionClientAddress(t *testing.T) {
	collector := &ipCollector{}

	router := echo.New()
	router.Use(NewHTTPWithConfig(HTTPConfig{
		Collector: collector,
	}))
	router.GET("/", func(c echo.Context) error {
		return c.String(http.StatusOK, "OK")
	})

	// Without an extractor, echo takes the address of the connection
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "127.0.0.1:1234"
	req.Header.Set("X-Forwarded-For", "203.0.113.7")

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, []string{"127.0.0.1", "127.0.0.1"}, collector.IPs())

	// The sessions use the address the extractor determines, e.g. the client behind a trusted proxy
	router.IPExtractor = func(r *http.Request) string {
		return r.Header.Get("X-Forwarded-For")
	}

	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, []string{"203.0.113.7", "203.0.113.7"}, collector.IPs())
}
