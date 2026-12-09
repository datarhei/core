package api

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/datarhei/core/v16/event"
	"github.com/datarhei/core/v16/http/validator"
	"github.com/datarhei/core/v16/io/fs"

	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/require"
)

// TestEventStreamsEndOnShutdown shuts the server down while all kinds of event streams are open:
// the streams end, and the shutdown doesn't wait for them.
func TestEventStreamsEndOnShutdown(t *testing.T) {
	// The sources stay open, as the ones of the core
	logs := event.NewPubSub()
	t.Cleanup(logs.Close)

	processes := event.NewPubSub()
	t.Cleanup(processes.Close)

	memfs, err := fs.NewMemFilesystem(fs.MemConfig{})
	require.NoError(t, err)

	events := NewEvents()
	events.SetLogSource(logs.EventSource())
	events.SetProcessSource(processes.EventSource())
	events.AddMediaSource("mem", memfs)

	cluster, err := NewCluster(newZoneCluster(t), newZoneIAM(t))
	require.NoError(t, err)

	router := echo.New()
	router.Validator = validator.New()
	router.POST("/events", events.LogEvents)
	router.POST("/events/process", events.ProcessEvents)
	router.POST("/events/media/:type", events.MediaEvents)
	router.POST("/cluster/events", cluster.LogEvents)
	router.POST("/cluster/events/process", cluster.ProcessEvents)

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	server := &http.Server{Handler: router}
	server.RegisterOnShutdown(events.CloseStreams)
	server.RegisterOnShutdown(cluster.CloseStreams)

	go server.Serve(listener)

	streams := []struct {
		path   string
		accept string
	}{
		{"/events", "application/x-json-stream"},
		{"/events", "text/event-stream"},
		{"/events/process", "application/x-json-stream"},
		{"/events/media/mem", "application/x-json-stream"},
		{"/cluster/events", "application/x-json-stream"},
		{"/cluster/events", "text/event-stream"},
		{"/cluster/events/process", "application/x-json-stream"},
	}

	ended := make(chan string, len(streams))

	for _, s := range streams {
		name := s.path + " " + s.accept

		req, err := http.NewRequest("POST", "http://"+listener.Addr().String()+s.path, strings.NewReader("{}"))
		require.NoError(t, err)

		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", s.accept)

		// The stream has started when the handler sent the header
		res, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, res.StatusCode, name)

		go func() {
			defer res.Body.Close()

			io.Copy(io.Discard, res.Body)
			ended <- name
		}()
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	start := time.Now()
	require.NoError(t, server.Shutdown(ctx))
	require.Less(t, time.Since(start), time.Second, "the shutdown waited for the streams")

	for range streams {
		select {
		case <-ended:
		case <-time.After(5 * time.Second):
			require.Fail(t, "a stream didn't end")
		}
	}

	// Closing again is fine
	events.CloseStreams()
	cluster.CloseStreams()
}

// TestClusterProcessEventsStart checks that the process events of the cluster start with a
// keepalive right away, like the other event streams, instead of with the first keepalive after 5
// seconds.
func TestClusterProcessEventsStart(t *testing.T) {
	cluster, err := NewCluster(newZoneCluster(t), newZoneIAM(t))
	require.NoError(t, err)
	defer cluster.CloseStreams()

	router := echo.New()
	router.Validator = validator.New()
	router.POST("/cluster/events/process", cluster.ProcessEvents)

	server := httptest.NewServer(router)
	defer server.Close()

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, "POST", server.URL+"/cluster/events/process", strings.NewReader("{}"))
	require.NoError(t, err)

	req.Header.Set("Content-Type", "application/json")

	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer res.Body.Close()

	require.Equal(t, http.StatusOK, res.StatusCode)

	line, err := bufio.NewReader(res.Body).ReadString('\n')
	require.NoError(t, err)
	require.Equal(t, "{\"type\":\"keepalive\"}\n", line)
}
