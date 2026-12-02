package client

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/datarhei/core/v16/encoding/json"
	"github.com/datarhei/core/v16/http/api"

	"github.com/stretchr/testify/require"
)

func TestFilesystemAddFileClosesResponse(t *testing.T) {
	var lock sync.Mutex
	conns := 0

	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api" {
			json.NewEncoder(w).Encode(api.About{
				App:     "datarhei-core",
				ID:      "core",
				Version: api.AboutVersion{Number: "16.99.0"},
			})
			return
		}

		io.Copy(io.Discard, r.Body)

		w.WriteHeader(http.StatusCreated)
		w.Write([]byte("created"))
	}))
	server.Config.ConnState = func(c net.Conn, state http.ConnState) {
		if state == http.StateNew {
			lock.Lock()
			conns++
			lock.Unlock()
		}
	}
	server.Start()
	t.Cleanup(func() {
		server.CloseClientConnections()
		server.Close()
	})

	client, err := New(Config{
		Address: server.URL,
		Timeout: 5 * time.Second,
	})
	require.NoError(t, err)

	for i := 0; i < 3; i++ {
		err = client.FilesystemAddFile("mem", "/file.txt", strings.NewReader("data"))
		require.NoError(t, err)
	}

	// All requests use the same connection, which is only possible if the client has read and
	// closed the responses
	lock.Lock()
	defer lock.Unlock()

	require.Equal(t, 1, conns)
}
