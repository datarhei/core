package client

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/datarhei/core/v16/encoding/json"
	"github.com/datarhei/core/v16/http/api"
	"github.com/datarhei/core/v16/http/errors"
	"github.com/datarhei/core/v16/restream/app"

	"github.com/stretchr/testify/require"
)

type playoutRequest struct {
	Method      string
	URI         string
	ContentType string
	Body        string
}

// playoutCore acts as the API of a core with a process "p" with a playout input "in"
type playoutCore struct {
	lock    sync.Mutex
	request playoutRequest
}

func (p *playoutCore) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/api" {
		json.NewEncoder(w).Encode(api.About{
			App:     "datarhei-core",
			ID:      "core",
			Version: api.AboutVersion{Number: "16.99.0"},
		})
		return
	}

	body, _ := io.ReadAll(r.Body)

	p.lock.Lock()
	p.request = playoutRequest{
		Method:      r.Method,
		URI:         r.URL.RequestURI(),
		ContentType: r.Header.Get("Content-Type"),
		Body:        string(body),
	}
	p.lock.Unlock()

	switch r.URL.Path {
	case "/api/v3/process/p/playout/in/status":
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"id":"p","loop_requested":true,"loop_end":42}`))
	case "/api/v3/process/p/playout/in/keyframe/last.png":
		w.Header().Set("Content-Type", "image/png")
		w.Write([]byte("png"))
	case "/api/v3/process/p/playout/in/errorframe/encode",
		"/api/v3/process/p/playout/in/errorframe/frame.jpg",
		"/api/v3/process/p/playout/in/reopen",
		"/api/v3/process/p/playout/in/loop":
		w.WriteHeader(http.StatusNoContent)
	default:
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		w.Write([]byte(`{"code":404,"message":"Not Found","details":["unknown process or input"]}`))
	}
}

func (p *playoutCore) Request() playoutRequest {
	p.lock.Lock()
	defer p.lock.Unlock()

	return p.request
}

func TestPlayout(t *testing.T) {
	core := &playoutCore{}

	server := httptest.NewServer(core)
	defer server.Close()

	client, err := New(Config{
		Address: server.URL,
		Timeout: 5 * time.Second,
	})
	require.NoError(t, err)

	id := app.NewProcessID("p", "dom")

	status, err := client.PlayoutStatus(id, "in")
	require.NoError(t, err)
	require.Equal(t, playoutRequest{Method: "GET", URI: "/api/v3/process/p/playout/in/status?domain=dom"}, core.Request())
	require.Equal(t, "p", status.ID)
	require.True(t, status.LoopRequested)
	require.Equal(t, int64(42), status.LoopEnd)

	data, err := client.PlayoutKeyframe(id, "in", "last.png")
	require.NoError(t, err)
	require.Equal(t, playoutRequest{Method: "GET", URI: "/api/v3/process/p/playout/in/keyframe/last.png?domain=dom"}, core.Request())
	require.Equal(t, []byte("png"), data)

	err = client.PlayoutErrorframeEncode(id, "in")
	require.NoError(t, err)
	require.Equal(t, playoutRequest{Method: "GET", URI: "/api/v3/process/p/playout/in/errorframe/encode?domain=dom"}, core.Request())

	err = client.PlayoutSetErrorframe(id, "in", "frame.jpg", bytes.NewBufferString("jpg"))
	require.NoError(t, err)
	require.Equal(t, playoutRequest{Method: "PUT", URI: "/api/v3/process/p/playout/in/errorframe/frame.jpg?domain=dom", ContentType: "application/octet-stream", Body: "jpg"}, core.Request())

	err = client.PlayoutReopenInput(id, "in")
	require.NoError(t, err)
	require.Equal(t, playoutRequest{Method: "GET", URI: "/api/v3/process/p/playout/in/reopen?domain=dom"}, core.Request())

	err = client.PlayoutLoop(id, "in", api.PlayoutLoopCommand{Command: "start", Timeout: 30})
	require.NoError(t, err)
	request := core.Request()
	require.Equal(t, "PUT", request.Method)
	require.Equal(t, "/api/v3/process/p/playout/in/loop?domain=dom", request.URI)
	require.Equal(t, "application/json", request.ContentType)
	require.JSONEq(t, `{"command":"start","timeout":30}`, request.Body)

	// Errors of the core are returned with their status code
	err = client.PlayoutLoop(id, "foobar", api.PlayoutLoopCommand{Command: "stop"})
	require.Error(t, err)

	cerr, ok := err.(errors.Error)
	require.True(t, ok)
	require.Equal(t, http.StatusNotFound, cerr.Code)
}
