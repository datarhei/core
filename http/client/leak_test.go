package client

import (
	"encoding/base64"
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

	"github.com/stretchr/testify/require"
)

// leakCore is a fake core that counts the connections of its clients. A client that doesn't
// read and close a response can't reuse its connection, and opens a new one for the next request.
type leakCore struct {
	server *httptest.Server
	conns  atomic.Int64

	loginStatus   atomic.Int64 // Status of POST /api/login
	refreshStatus atomic.Int64 // Status of GET /api/login/refresh
	rejectTokens  atomic.Bool  // Whether GET /api with a token gets 401

	lock       sync.Mutex
	operations []api.FilesystemOperation
}

func newLeakCore(t *testing.T) *leakCore {
	core := &leakCore{}
	core.loginStatus.Store(http.StatusOK)
	core.refreshStatus.Store(http.StatusOK)

	// An error body that is larger than what the transport reads ahead, such that it must be
	// read or closed by the client
	errorBody := `{"code":401,"message":"` + strings.Repeat("x", 64*1024) + `"}`

	core.server = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)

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
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))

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
