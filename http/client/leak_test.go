package client

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/datarhei/core/v16/encoding/json"
	"github.com/datarhei/core/v16/http/api"
	"github.com/datarhei/core/v16/http/middleware/compress"

	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/require"
)

// leakCore is a fake core that counts the connections of its clients. A client that doesn't
// read and close a response can't reuse its connection, and opens a new one for the next request.
// Its responses go through the compress middleware of the core.
type leakCore struct {
	server *httptest.Server
	conns  atomic.Int64

	loginStatus   atomic.Int64 // Status of POST /api/login
	refreshStatus atomic.Int64 // Status of GET /api/login/refresh
	rejectTokens  atomic.Bool  // Whether GET /api with a token gets 401

	lock       sync.Mutex
	operations []api.FilesystemOperation
	encodings  map[string]encodings // Encodings of the last request and response per path
}

type encodings struct {
	accept  string // Accept-Encoding of the request
	content string // Content-Encoding of the response
}

// eventLines is the number of events in each event stream of the leakCore
const eventLines = 100

func newLeakCore(t *testing.T) *leakCore {
	core := &leakCore{
		encodings: map[string]encodings{},
	}
	core.loginStatus.Store(http.StatusOK)
	core.refreshStatus.Store(http.StatusOK)

	// An error body that is larger than what the transport reads ahead, such that it must be
	// read or closed by the client
	errorBody := `{"code":401,"message":"` + strings.Repeat("x", 64*1024) + `"}`

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)

		defer func() {
			core.lock.Lock()
			defer core.lock.Unlock()

			core.encodings[r.URL.Path] = encodings{
				accept:  r.Header.Get("Accept-Encoding"),
				content: w.Header().Get("Content-Encoding"),
			}
		}()

		switch r.URL.Path {
		case "/api":
			auth := r.Header.Get("Authorization")

			if len(auth) != 0 && core.rejectTokens.Load() {
				w.WriteHeader(http.StatusUnauthorized)
				w.Write([]byte(errorBody))
				return
			}

			about := api.About{
				App:     "datarhei-core",
				Auths:   []string{"localjwt"},
				Version: api.AboutVersion{Number: "16.99.0"},
			}

			// Without a valid token, the about doesn't have an ID
			if len(auth) != 0 {
				about.ID = "core"
			}

			json.NewEncoder(w).Encode(about)
		case "/api/login":
			if status := int(core.loginStatus.Load()); status != http.StatusOK {
				w.WriteHeader(status)
				w.Write([]byte(errorBody))
				return
			}

			json.NewEncoder(w).Encode(api.JWT{AccessToken: testToken(time.Hour), RefreshToken: testToken(24 * time.Hour)})
		case "/api/login/refresh":
			if status := int(core.refreshStatus.Load()); status != http.StatusOK {
				w.WriteHeader(status)
				w.Write([]byte(errorBody))
				return
			}

			json.NewEncoder(w).Encode(api.JWTRefresh{AccessToken: testToken(time.Hour)})
		case "/api/v3/fs":
			op := api.FilesystemOperation{}
			json.Unmarshal(body, &op)

			core.lock.Lock()
			core.operations = append(core.operations, op)
			core.lock.Unlock()

			// A response that is larger than what the transport reads ahead
			w.Write([]byte(strings.Repeat("x", 64*1024)))
		case "/api/v3/fs/mem/file.txt":
			w.Header().Set("Content-Type", "text/plain")
			w.Write([]byte(strings.Repeat("x", 64*1024)))
		case "/api/v3/events", "/api/v3/events/process", "/api/v3/events/media/mem":
			w.Header().Set("Content-Type", "application/x-json-stream")

			// Each event is flushed, like the event handlers of the core do
			for i := range eventLines {
				if r.URL.Path == "/api/v3/events/media/mem" {
					json.NewEncoder(w).Encode(api.MediaEvent{Action: "create", Name: fmt.Sprintf("/file%d", i)})
				} else {
					fmt.Fprintf(w, "{\"event\":%d}\n", i)
				}
				w.(http.Flusher).Flush()
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	router := echo.New()
	router.Use(compress.NewWithConfig(compress.Config{
		Level:        compress.BestSpeed,
		Schemes:      []string{"gzip"},
		ContentTypes: []string{"application/json", "application/x-json-stream", "text/plain"},
	}))
	router.Any("/*", echo.WrapHandler(handler))

	core.server = httptest.NewUnstartedServer(router)

	core.server.Config.ConnState = func(c net.Conn, state http.ConnState) {
		if state == http.StateNew {
			core.conns.Add(1)
		}
	}

	core.server.Start()

	t.Cleanup(func() {
		core.server.CloseClientConnections()
		core.server.Close()
	})

	return core
}

// testToken returns an unsigned JWT that expires after the given duration. The client only
// reads its expiry.
func testToken(validFor time.Duration) string {
	header := `{"alg":"none","typ":"JWT"}`
	claims, _ := json.Marshal(map[string]any{"exp": time.Now().Add(validFor).Unix()})

	return b64(header) + "." + b64(string(claims)) + "."
}

// sharedHTTPClient returns an HTTP client for several API clients, such that their connections
// are counted together.
func sharedHTTPClient() *http.Client {
	return &http.Client{
		Transport: http.DefaultTransport.(*http.Transport).Clone(),
		Timeout:   5 * time.Second,
	}
}

func TestFilesystemOperationClosesResponse(t *testing.T) {
	core := newLeakCore(t)

	client, err := New(Config{
		Address:  core.server.URL,
		Username: "admin",
		Password: "secret",
		Client:   sharedHTTPClient(),
	})
	require.NoError(t, err)

	for range 20 {
		require.NoError(t, client.FilesystemOperation("copy", "mem:/b", "disk:/a", 42))
	}

	// All requests use the same connection, which is only possible if the client has read and
	// closed the responses
	require.Equal(t, int64(1), core.conns.Load())

	core.lock.Lock()
	defer core.lock.Unlock()

	require.Len(t, core.operations, 20)
	require.Equal(t, api.FilesystemOperation{Operation: "copy", Source: "disk:/a", Target: "mem:/b", RateLimit: 42}, core.operations[19])
}

func TestLoginErrorClosesResponse(t *testing.T) {
	core := newLeakCore(t)
	core.loginStatus.Store(http.StatusUnauthorized)

	httpClient := sharedHTTPClient()

	for range 10 {
		_, err := New(Config{
			Address:  core.server.URL,
			Username: "admin",
			Password: "wrong",
			Client:   httpClient,
		})
		require.Error(t, err)
	}

	require.Equal(t, int64(1), core.conns.Load())
}

func TestInfoUnauthorizedClosesResponse(t *testing.T) {
	core := newLeakCore(t)

	httpClient := sharedHTTPClient()

	client, err := New(Config{
		Address:  core.server.URL,
		Username: "admin",
		Password: "secret",
		Client:   httpClient,
	})
	require.NoError(t, err)

	// The core rejects the tokens: the about is requested again without the token, the refresh
	// and the login fail
	core.rejectTokens.Store(true)
	core.refreshStatus.Store(http.StatusUnauthorized)

	for range 10 {
		_, err := client.About(false)
		require.Error(t, err)
	}

	require.Equal(t, int64(1), core.conns.Load())

	// The core accepts the tokens again
	core.rejectTokens.Store(false)

	about, err := client.About(false)
	require.NoError(t, err)
	require.Equal(t, "core", about.ID)
	require.Equal(t, int64(1), core.conns.Load())
}

func b64(s string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(s))
}

func TestEventStreamsAreNotCompressed(t *testing.T) {
	core := newLeakCore(t)

	client, err := New(Config{
		Address:  core.server.URL,
		Username: "admin",
		Password: "secret",
		Client:   sharedHTTPClient(),
	})
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	logs, err := client.LogEvents(ctx, api.LogEventFilters{})
	require.NoError(t, err)

	processes, err := client.ProcessEvents(ctx, api.ProcessEventFilters{})
	require.NoError(t, err)

	media, err := client.MediaEvents(ctx, "mem", "/**")
	require.NoError(t, err)

	i := 0
	for e := range logs {
		require.Equal(t, fmt.Sprintf("{\"event\":%d}", i), string(e))
		i++
	}
	require.Equal(t, eventLines, i)

	i = 0
	for e := range processes {
		require.Equal(t, fmt.Sprintf("{\"event\":%d}", i), string(e))
		i++
	}
	require.Equal(t, eventLines, i)

	i = 0
	for e := range media {
		require.Equal(t, api.MediaEvent{Action: "create", Name: fmt.Sprintf("/file%d", i)}, e)
		i++
	}
	require.Equal(t, eventLines, i)

	core.lock.Lock()
	defer core.lock.Unlock()

	for _, path := range []string{"/api/v3/events", "/api/v3/events/process", "/api/v3/events/media/mem"} {
		require.Equal(t, encodings{accept: "identity", content: ""}, core.encodings[path], path)
	}
}

func TestFilesAreCompressed(t *testing.T) {
	core := newLeakCore(t)

	client, err := New(Config{
		Address:  core.server.URL,
		Username: "admin",
		Password: "secret",
		Client:   sharedHTTPClient(),
	})
	require.NoError(t, err)

	file, err := client.FilesystemGetFile("mem", "/file.txt")
	require.NoError(t, err)

	data, err := io.ReadAll(file)
	require.NoError(t, err)
	require.NoError(t, file.Close())
	require.Equal(t, strings.Repeat("x", 64*1024), string(data))

	core.lock.Lock()
	defer core.lock.Unlock()

	require.Equal(t, encodings{accept: "zstd, gzip", content: "gzip"}, core.encodings["/api/v3/fs/mem/file.txt"])
}
