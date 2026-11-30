package http

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/datarhei/core/v16/encoding/json"
	"github.com/datarhei/core/v16/http/errorhandler"
	"github.com/datarhei/core/v16/http/errors"
	"github.com/datarhei/core/v16/http/handler/api"
	"github.com/datarhei/core/v16/log"

	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/require"
)

func TestRecoverFromPanic(t *testing.T) {
	router := echo.New()
	router.HTTPErrorHandler = errorhandler.HTTPErrorHandler
	router.Use(newRecoverMiddleware(log.New("")))

	router.GET("/panic", func(c echo.Context) error {
		panic("foobar")
	})

	req := httptest.NewRequest(http.MethodGet, "/panic", nil)
	rec := httptest.NewRecorder()

	require.NotPanics(t, func() {
		router.ServeHTTP(rec, req)
	})

	require.Equal(t, http.StatusInternalServerError, rec.Code)
	require.NotContains(t, rec.Body.String(), "foobar")

	e := errors.Error{}
	err := json.Unmarshal(rec.Body.Bytes(), &e)
	require.NoError(t, err)
	require.Equal(t, http.StatusInternalServerError, e.Code)
}

func TestPlayoutRoutesReadOnly(t *testing.T) {
	routes := func(readOnly bool) map[string]bool {
		s := &server{
			router:   echo.New(),
			readOnly: readOnly,
		}

		s.v3handler.process = &api.ProcessHandler{}
		s.v3handler.cluster = &api.ClusterHandler{}

		s.setRoutesV3(s.router.Group("/api/v3"))

		r := map[string]bool{}
		for _, route := range s.router.Routes() {
			r[route.Method+" "+route.Path] = true
		}

		return r
	}

	reads := []string{
		"GET /api/v3/process/:id/playout/:inputid/status",
		"GET /api/v3/process/:id/playout/:inputid/keyframe/*",
		"GET /api/v3/cluster/process/:id/playout/:inputid/status",
		"GET /api/v3/cluster/process/:id/playout/:inputid/keyframe/*",
	}

	writes := []string{
		"GET /api/v3/process/:id/playout/:inputid/reopen",
		"GET /api/v3/process/:id/playout/:inputid/errorframe/encode",
		"PUT /api/v3/process/:id/playout/:inputid/errorframe/*",
		"POST /api/v3/process/:id/playout/:inputid/errorframe/*",
		"PUT /api/v3/process/:id/playout/:inputid/loop",
		"GET /api/v3/cluster/process/:id/playout/:inputid/reopen",
		"GET /api/v3/cluster/process/:id/playout/:inputid/errorframe/encode",
		"PUT /api/v3/cluster/process/:id/playout/:inputid/errorframe/*",
		"POST /api/v3/cluster/process/:id/playout/:inputid/errorframe/*",
		"PUT /api/v3/cluster/process/:id/playout/:inputid/loop",
	}

	r := routes(false)
	for _, route := range append(reads, writes...) {
		require.True(t, r[route], route)
	}

	r = routes(true)
	for _, route := range reads {
		require.True(t, r[route], route)
	}
	for _, route := range writes {
		require.False(t, r[route], route)
	}
}
