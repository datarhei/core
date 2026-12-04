package api

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/datarhei/core/v16/encoding/json"
	"github.com/datarhei/core/v16/event"
	"github.com/datarhei/core/v16/http/api"
	"github.com/datarhei/core/v16/http/validator"
	"github.com/datarhei/core/v16/io/fs"

	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/require"
)

func TestMediaEventsList(t *testing.T) {
	memfs, err := fs.NewMemFilesystem(fs.MemConfig{})
	require.NoError(t, err)

	_, _, err = memfs.WriteFile("/live/a.m3u8", []byte("a"))
	require.NoError(t, err)

	time.Sleep(10 * time.Millisecond)

	_, _, err = memfs.WriteFile("/live/b.ts", []byte("b"))
	require.NoError(t, err)

	_, _, err = memfs.WriteFile("/other/c.ts", []byte("c"))
	require.NoError(t, err)

	handler := NewEvents()
	handler.AddMediaSource("mem", memfs)

	router := echo.New()
	router.POST("/events/media/:type", handler.MediaEvents)

	server := httptest.NewServer(router)
	defer server.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, "POST", server.URL+"/events/media/mem?glob=/live/**", nil)
	require.NoError(t, err)

	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer res.Body.Close()

	require.Equal(t, http.StatusOK, res.StatusCode)

	// The first event is the list of the files
	scanner := bufio.NewScanner(res.Body)
	require.True(t, scanner.Scan())

	list := api.MediaEvent{}
	require.NoError(t, json.Unmarshal(scanner.Bytes(), &list))

	require.Equal(t, "list", list.Action)
	require.WithinDuration(t, time.Now(), time.UnixMilli(list.Timestamp), 5*time.Second)

	// The names are still there for older clients, both are filtered by the glob pattern
	require.ElementsMatch(t, []string{"/live/a.m3u8", "/live/b.ts"}, list.Names)

	// Each file has the time of its last modification
	expected := []api.MediaEventFile{}
	for _, name := range []string{"/live/a.m3u8", "/live/b.ts"} {
		info, err := memfs.Stat(name)
		require.NoError(t, err)

		expected = append(expected, api.MediaEventFile{Name: name, Timestamp: info.ModTime().UnixMilli()})
	}

	require.ElementsMatch(t, expected, list.Files)
}

// flushRecorder is a ResponseWriter that records what has been flushed and how often.
type flushRecorder struct {
	lock    sync.Mutex
	header  http.Header
	data    bytes.Buffer
	flushed int // Length of the data at the last flush
	flushes int
}

func newFlushRecorder() *flushRecorder {
	return &flushRecorder{header: http.Header{}}
}

func (r *flushRecorder) Header() http.Header { return r.header }

func (r *flushRecorder) WriteHeader(int) {}

func (r *flushRecorder) Write(p []byte) (int, error) {
	r.lock.Lock()
	defer r.lock.Unlock()

	return r.data.Write(p)
}

func (r *flushRecorder) Flush() {
	r.lock.Lock()
	defer r.lock.Unlock()

	r.flushed = r.data.Len()
	r.flushes++
}

// Lines returns the flushed lines that are not empty, and the number of flushes. Of an event in
// a text/event-stream, only the data line is returned.
func (r *flushRecorder) Lines() ([]string, int) {
	r.lock.Lock()
	defer r.lock.Unlock()

	lines := []string{}

	for _, line := range strings.Split(string(r.data.Bytes()[:r.flushed]), "\n") {
		if len(line) == 0 || strings.HasPrefix(line, "event: ") {
			continue
		}

		lines = append(lines, line)
	}

	return lines, r.flushes
}

// serveEvents serves a request for an event stream until the test ends.
func serveEvents(t *testing.T, router *echo.Echo, path, accept string) *flushRecorder {
	ctx, cancel := context.WithCancel(context.Background())

	req := httptest.NewRequestWithContext(ctx, "POST", path, strings.NewReader("{}"))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", accept)

	rec := newFlushRecorder()

	done := make(chan struct{})

	go func() {
		defer close(done)
		router.ServeHTTP(rec, req)
	}()

	t.Cleanup(func() {
		cancel()
		<-done
	})

	return rec
}

func TestEventStreamsAreFlushedInBatches(t *testing.T) {
	// Closed after the streams have ended
	logs := event.NewPubSub()
	t.Cleanup(logs.Close)

	processes := event.NewPubSub()
	t.Cleanup(processes.Close)

	handler := NewEvents()
	handler.SetLogSource(logs.EventSource())
	handler.SetProcessSource(processes.EventSource())

	router := echo.New()
	router.Validator = validator.New()
	router.POST("/events", handler.LogEvents)
	router.POST("/events/process", handler.ProcessEvents)

	type stream struct {
		rec     *flushRecorder
		publish func(i int)
		line    func(line string) string // Extracts the number of an event from its line
	}

	logLine := func(line string) string {
		line = strings.TrimPrefix(line, "data: ")

		e := api.LogEvent{}
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			return ""
		}

		return e.Message
	}

	publishLog := func(i int) {
		logs.Publish(event.NewLogEvent(time.Now(), "DEBUG", "test", "", fmt.Sprintf("%d", i), nil))
	}

	streams := map[string]stream{
		"json-stream": {
			rec:     serveEvents(t, router, "/events", "application/x-json-stream"),
			publish: publishLog,
			line:    logLine,
		},
		"event-stream": {
			rec: serveEvents(t, router, "/events", "text/event-stream"),
			// Gets the same events as the json-stream
			publish: func(int) {},
			line:    logLine,
		},
		"process": {
			rec: serveEvents(t, router, "/events/process", "application/x-json-stream"),
			publish: func(i int) {
				processes.Publish(event.NewProcessLogEvent(fmt.Sprintf("%d", i)))
			},
			line: func(line string) string {
				e := api.ProcessEvent{}
				if err := json.Unmarshal([]byte(line), &e); err != nil {
					return ""
				}

				return e.Line
			},
		},
	}

	// The keepalive at the beginning is flushed immediately
	for name, s := range streams {
		require.Eventually(t, func() bool {
			lines, flushes := s.rec.Lines()
			return len(lines) == 1 && flushes == 1
		}, time.Second, 10*time.Millisecond, name)
	}

	// A single event is flushed within the flush interval
	start := time.Now()

	for _, s := range streams {
		s.publish(0)
	}

	for name, s := range streams {
		require.Eventually(t, func() bool {
			lines, _ := s.rec.Lines()
			return len(lines) == 2 && s.line(lines[1]) == "0"
		}, time.Second, time.Millisecond, name)
	}

	require.Less(t, time.Since(start), 5*eventFlushInterval)

	// Many events are flushed together, completely and in order. They are published in batches,
	// because a subscriber of the publisher drops events if more than 128 are pending.
	for batch := range 10 {
		for i := batch*100 + 1; i <= (batch+1)*100; i++ {
			for _, s := range streams {
				s.publish(i)
			}
		}

		for name, s := range streams {
			require.Eventually(t, func() bool {
				lines, _ := s.rec.Lines()
				return len(lines) == (batch+1)*100+2
			}, 5*time.Second, time.Millisecond, name)
		}
	}

	for name, s := range streams {
		lines, flushes := s.rec.Lines()
		for i, line := range lines[1:] {
			require.Equal(t, fmt.Sprintf("%d", i), s.line(line), name)
		}

		// One flush for the keepalive, one for the first event, and a few for each batch
		require.Less(t, flushes, 50, name)
	}
}

func TestMediaEventsAreFlushedEach(t *testing.T) {
	memfs, err := fs.NewMemFilesystem(fs.MemConfig{})
	require.NoError(t, err)

	handler := NewEvents()
	handler.AddMediaSource("mem", memfs)

	router := echo.New()
	router.POST("/events/media/:type", handler.MediaEvents)

	rec := serveEvents(t, router, "/events/media/mem", "application/x-json-stream")

	// The list and the keepalive
	require.Eventually(t, func() bool {
		lines, flushes := rec.Lines()
		return len(lines) == 2 && flushes == 2
	}, time.Second, 10*time.Millisecond)

	for i := range 10 {
		_, _, err := memfs.WriteFile(fmt.Sprintf("/file%d", i), []byte("a"))
		require.NoError(t, err)

		// Each event is flushed on its own, without waiting
		require.Eventually(t, func() bool {
			lines, flushes := rec.Lines()
			return len(lines) == 3+i && flushes == 3+i
		}, time.Second, time.Millisecond)
	}
}
