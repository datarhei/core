package client

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/datarhei/core/v16/encoding/json"
	"github.com/datarhei/core/v16/http/api"

	"github.com/klauspost/compress/gzip"
	"github.com/klauspost/compress/zstd"
	"github.com/stretchr/testify/require"
)

type flushWriter interface {
	io.Writer
	Flush() error
}

// eventCore acts as the API of a core that streams the given lines as events, encoded with the
// requested content encoding. If endless is set, it keeps writing until the client goes away.
type eventCore struct {
	encoding string
	lines    []string
	endless  bool
	done     chan struct{}
}

func (e *eventCore) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/api" {
		json.NewEncoder(w).Encode(api.About{
			App:     "datarhei-core",
			ID:      "core",
			Version: api.AboutVersion{Number: "16.99.0"},
		})
		return
	}

	defer close(e.done)

	w.Header().Set("Content-Type", "application/x-json-stream")
	w.Header().Set("Content-Encoding", e.encoding)
	w.WriteHeader(http.StatusOK)

	var encoder flushWriter
	if e.encoding == "zstd" {
		zw, _ := zstd.NewWriter(w)
		defer zw.Close()
		encoder = zw
	} else {
		gw := gzip.NewWriter(w)
		defer gw.Close()
		encoder = gw
	}

	write := func(line string) error {
		if _, err := encoder.Write([]byte(line + "\n")); err != nil {
			return err
		}

		if err := encoder.Flush(); err != nil {
			return err
		}

		w.(http.Flusher).Flush()

		return nil
	}

	for _, line := range e.lines {
		if err := write(line); err != nil {
			return
		}
	}

	if !e.endless {
		return
	}

	for {
		select {
		case <-r.Context().Done():
			return
		default:
		}

		if err := write(`{"event":"keepalive","data":"` + strings.Repeat("x", 1024) + `"}`); err != nil {
			return
		}
	}
}

func newEventCore(t *testing.T, core *eventCore) RestClient {
	core.done = make(chan struct{})

	server := httptest.NewServer(core)
	t.Cleanup(func() {
		// Close leftover connections, otherwise Close blocks while the handler is still writing
		server.CloseClientConnections()
		server.Close()
	})

	client, err := New(Config{
		Address: server.URL,
		Timeout: 5 * time.Second,
	})
	require.NoError(t, err)

	return client
}

func TestLogEventsLongLines(t *testing.T) {
	long := `{"data":"` + strings.Repeat("x", 1024*1024) + `"}`

	for _, encoding := range []string{"gzip", "zstd"} {
		t.Run(encoding, func(t *testing.T) {
			client := newEventCore(t, &eventCore{
				encoding: encoding,
				lines:    []string{`{"n":1}`, long, `{"n":3}`},
			})

			ch, err := client.LogEvents(context.Background(), api.LogEventFilters{})
			require.NoError(t, err)

			events := []string{}
			for e := range ch {
				events = append(events, string(e))
			}

			// Lines longer than 64KB don't end the stream
			require.Equal(t, []string{`{"n":1}`, long, `{"n":3}`}, events)
		})
	}
}

func TestStreamCloseClosesConnection(t *testing.T) {
	for _, encoding := range []string{"gzip", "zstd"} {
		t.Run(encoding, func(t *testing.T) {
			core := &eventCore{
				encoding: encoding,
				lines:    []string{`{"n":1}`},
				endless:  true,
			}

			client := newEventCore(t, core)

			stream, err := client.(*restclient).stream(context.Background(), "POST", "/v3/events", nil, nil, "application/json", strings.NewReader("{}"))
			require.NoError(t, err)

			buf := make([]byte, 7)
			_, err = io.ReadFull(stream, buf)
			require.NoError(t, err)
			require.Equal(t, `{"n":1}`, string(buf))

			// Closing the stream without reading it to the end must close the connection, such that the
			// server stops writing
			require.NoError(t, stream.Close())

			select {
			case <-core.done:
			case <-time.After(5 * time.Second):
				require.Fail(t, "the connection is still open after closing the stream")
			}
		})
	}
}

func TestLogEventsContextCancel(t *testing.T) {
	core := &eventCore{
		encoding: "gzip",
		lines:    []string{`{"n":1}`},
		endless:  true,
	}

	client := newEventCore(t, core)

	ctx, cancel := context.WithCancel(context.Background())

	ch, err := client.LogEvents(ctx, api.LogEventFilters{})
	require.NoError(t, err)

	require.Equal(t, `{"n":1}`, string(<-ch))

	// Nobody reads the channel anymore. Cancelling the context must end the stream and close the channel.
	cancel()

	select {
	case <-core.done:
	case <-time.After(5 * time.Second):
		require.Fail(t, "the connection is still open after cancelling the context")
	}

	timeout := time.After(5 * time.Second)
	for {
		select {
		case _, ok := <-ch:
			if !ok {
				return
			}
		case <-timeout:
			require.Fail(t, "the channel hasn't been closed after cancelling the context")
			return
		}
	}
}
