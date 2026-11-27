package api

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/datarhei/core/v16/http/mock"
	"github.com/datarhei/core/v16/restream"
	"github.com/datarhei/core/v16/restream/app"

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

func TestPlayoutLoop(t *testing.T) {
	playout := &playoutServer{}

	server := httptest.NewServer(playout)
	defer server.Close()

	handler, err := getDummyRestreamHandler()
	require.NoError(t, err)

	handler.restream = &playoutRestreamer{
		Restreamer: handler.restream,
		addr:       strings.TrimPrefix(server.URL, "http://"),
	}

	router := mock.DummyEcho()
	router.PUT("/:id/playout/:inputid/loop", handler.PlayoutLoop)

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
