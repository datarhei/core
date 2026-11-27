package api

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/datarhei/core/v16/encoding/json"
	"github.com/datarhei/core/v16/http/api"
	"github.com/datarhei/core/v16/http/mock"
	"github.com/datarhei/core/v16/restream"
	"github.com/datarhei/core/v16/restream/app"

	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/require"
)

// playoutRestreamer returns the address of a playout server for the input "in"
type playoutRestreamer struct {
	restream.Restreamer

	addr string
}

func (r *playoutRestreamer) GetPlayout(id app.ProcessID, inputid string) (string, error) {
	if inputid != "in" {
		return "", fmt.Errorf("no playout for input ID '%s' and process '%s'", inputid, id)
	}

	return r.addr, nil
}

// playoutServer records the requests to a playout server
type playoutServer struct {
	lock     sync.Mutex
	requests []string
}

func (p *playoutServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.lock.Lock()
	p.requests = append(p.requests, r.Method+" "+r.URL.RequestURI())
	p.lock.Unlock()

	if r.URL.Path == "/v1/status" {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"id":"test","looping":true,"loop_requested":true,"loop_end":1795789104,"input":{"state":"running"}}`))
		return
	}

	if r.URL.Query().Get("timeout") == "42" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func (p *playoutServer) Requests() []string {
	p.lock.Lock()
	defer p.lock.Unlock()

	requests := p.requests
	p.requests = nil

	return requests
}

func getDummyPlayoutRouter(t *testing.T) (*echo.Echo, *playoutServer) {
	playout := &playoutServer{}

	server := httptest.NewServer(playout)
	t.Cleanup(server.Close)

	handler, err := getDummyRestreamHandler()
	require.NoError(t, err)

	handler.restream = &playoutRestreamer{
		Restreamer: handler.restream,
		addr:       strings.TrimPrefix(server.URL, "http://"),
	}

	router := mock.DummyEcho()
	router.GET("/:id/playout/:inputid/status", handler.PlayoutStatus)
	router.GET("/:id/playout/:inputid/reopen", handler.PlayoutReopenInput)
	router.PUT("/:id/playout/:inputid/loop", handler.PlayoutLoop)

	return router, playout
}

func TestPlayoutLoop(t *testing.T) {
	router, playout := getDummyPlayoutRouter(t)

	loop := func(status int, inputid, body string) {
		t.Helper()
		mock.RequestEx(t, status, router, "PUT", "/test/playout/"+inputid+"/loop", nil, bytes.NewBufferString(body), false)
	}

	loop(http.StatusNoContent, "in", `{"command":"start"}`)
	require.Equal(t, []string{"GET /v1/loop/start"}, playout.Requests())

	loop(http.StatusNoContent, "in", `{"command":"start","timeout":60}`)
	require.Equal(t, []string{"GET /v1/loop/start?timeout=60"}, playout.Requests())

	loop(http.StatusNoContent, "in", `{"command":"stop","timeout":60}`)
	require.Equal(t, []string{"GET /v1/loop/stop"}, playout.Requests())

	// Invalid commands don't reach the playout server
	loop(http.StatusBadRequest, "in", `{"command":"foobar"}`)
	loop(http.StatusBadRequest, "in", `{"command":`)
	loop(http.StatusBadRequest, "in", `{"command":"start","timeout":-1}`)
	require.Empty(t, playout.Requests())

	loop(http.StatusNotFound, "foobar", `{"command":"start"}`)
	require.Empty(t, playout.Requests())

	// Errors of the playout server are passed on
	loop(http.StatusBadRequest, "in", `{"command":"start","timeout":42}`)
	require.Equal(t, []string{"GET /v1/loop/start?timeout=42"}, playout.Requests())
}

func TestPlayoutStatus(t *testing.T) {
	router, playout := getDummyPlayoutRouter(t)

	// The requests are from $anon, who has a policy for the type "process"
	response := mock.Request(t, http.StatusOK, router, "GET", "/test/playout/in/status", nil)
	require.Equal(t, []string{"GET /v1/status"}, playout.Requests())

	status := api.PlayoutStatus{}
	require.NoError(t, json.Unmarshal(response.Raw, &status))
	require.Equal(t, "test", status.ID)
	require.True(t, status.Looping)
	require.True(t, status.LoopRequested)
	require.Equal(t, int64(1795789104), status.LoopEnd)
	require.Equal(t, "running", status.Input.State)

	mock.RequestEx(t, http.StatusNoContent, router, "GET", "/test/playout/in/reopen", nil, nil, false)
	require.Equal(t, []string{"GET /v1/reopen"}, playout.Requests())
}
