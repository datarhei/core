package api

import (
	"fmt"
	"net/http"
	goslices "slices"
	"strings"
	"sync"
	"time"

	"github.com/datarhei/core/v16/encoding/json"
	"github.com/datarhei/core/v16/event"
	"github.com/datarhei/core/v16/glob"
	"github.com/datarhei/core/v16/http/api"
	apierrors "github.com/datarhei/core/v16/http/errors"
	"github.com/datarhei/core/v16/http/handler/util"

	"github.com/labstack/echo/v4"
)

// The EventsHandler type provides handler functions for retrieving event.
type EventsHandler struct {
	logs    event.EventSource
	media   map[string]event.MediaSource
	process event.EventSource
	lock    sync.Mutex

	closed    chan struct{} // Closed when the streams end
	closeOnce sync.Once
}

// NewEvents returns a new EventsHandler type
func NewEvents() *EventsHandler {
	return &EventsHandler{
		closed: make(chan struct{}),
		media:  map[string]event.MediaSource{},
	}
}

// CloseStreams ends all event streams, e.g. when the server shuts down, such that the shutdown
// doesn't wait for them, and the clients reconnect to the next server. Later streams end right
// away.
func (h *EventsHandler) CloseStreams() {
	h.closeOnce.Do(func() {
		close(h.closed)
	})
}

func (h *EventsHandler) AddMediaSource(name string, source event.MediaSource) {
	if source == nil {
		return
	}

	h.lock.Lock()
	defer h.lock.Unlock()

	h.media[name] = source
}

func (h *EventsHandler) SetProcessSource(source event.EventSource) {
	if source == nil {
		return
	}

	h.lock.Lock()
	defer h.lock.Unlock()

	h.process = source
}

func (h *EventsHandler) SetLogSource(source event.EventSource) {
	if source == nil {
		return
	}

	h.lock.Lock()
	defer h.lock.Unlock()

	h.logs = source
}

// LogEvents returns a stream of event
// @Summary Stream of log events
// @Description Stream of log event of whats happening in the core
// @ID events-3-log
// @Tags v16.?.?
// @Accept json
// @Produce text/event-stream
// @Produce json-stream
// @Param filters body api.LogEventFilters false "Event filters"
// @Success 200 {object} api.LogEvent
// @Security ApiKeyAuth
// @Router /api/v3/events [post]
func (h *EventsHandler) LogEvents(c echo.Context) error {
	filters := api.LogEventFilters{}

	if err := util.ShouldBindJSON(c, &filters); err != nil {
		return apierrors.Err(http.StatusBadRequest, "", "invalid JSON: %s", err.Error())
	}

	filter := map[string]*api.LogEventFilter{}

	for _, f := range filters.Filters {
		f := f

		if err := f.Compile(); err != nil {
			return apierrors.Err(http.StatusBadRequest, "", "invalid filter: %s: %s", f.Component, err.Error())
		}

		component := strings.ToLower(f.Component)
		filter[component] = &f
	}

	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()

	req := c.Request()
	reqctx := req.Context()

	contentType := "text/event-stream"
	accept := req.Header.Get(echo.HeaderAccept)
	if strings.Contains(accept, "application/x-json-stream") {
		contentType = "application/x-json-stream"
	}

	res := c.Response()

	res.Header().Set(echo.HeaderContentType, contentType+"; charset=UTF-8")
	res.Header().Set(echo.HeaderCacheControl, "no-store")
	res.Header().Set(echo.HeaderConnection, "close")
	res.WriteHeader(http.StatusOK)

	evts, cancel, err := h.logs.Events()
	if err != nil {
		return apierrors.Err(http.StatusNotImplemented, "", "events are not implemented for this server")
	}
	defer cancel()

	writer := newEventWriter(res)

	flushTicker := time.NewTicker(eventFlushInterval)
	defer flushTicker.Stop()

	enc := json.NewEncoder(writer)
	enc.SetIndent("", "")

	filterEvent := func(event *api.LogEvent) bool {
		if len(filter) == 0 {
			return true
		}

		f, ok := filter[event.Component]
		if !ok {
			return false
		}

		return event.Filter(f)
	}

	event := api.LogEvent{}

	if contentType == "text/event-stream" {
		writer.Write([]byte(":keepalive\n\n"))
		if err := writer.Flush(); err != nil {
			return err
		}

		for {
			select {
			case <-reqctx.Done():
				return nil
			case <-h.closed:
				// The server shuts down, the client reconnects to the next one
				return nil
			case <-ticker.C:
				writer.Write([]byte(":keepalive\n\n"))
				if err := writer.Flush(); err != nil {
					return err
				}
			case <-flushTicker.C:
				if err := writer.Flush(); err != nil {
					return err
				}
			case e, ok := <-evts:
				if !ok {
					return fmt.Errorf("channel closed")
				}

				event.Unmarshal(e)

				if !filterEvent(&event) {
					continue
				}

				writer.Write([]byte("event: " + event.Component + "\ndata: "))
				if err := enc.Encode(event); err != nil {
					return err
				}
				writer.Write([]byte("\n"))
			}
		}
	} else {
		writer.Write([]byte("{\"event\": \"keepalive\"}\n"))
		if err := writer.Flush(); err != nil {
			return err
		}

		for {
			select {
			case <-reqctx.Done():
				return nil
			case <-h.closed:
				// The server shuts down, the client reconnects to the next one
				return nil
			case <-ticker.C:
				writer.Write([]byte("{\"event\": \"keepalive\"}\n"))
				if err := writer.Flush(); err != nil {
					return err
				}
			case <-flushTicker.C:
				if err := writer.Flush(); err != nil {
					return err
				}
			case e, ok := <-evts:
				if !ok {
					return fmt.Errorf("channel closed")
				}

				event.Unmarshal(e)

				if !filterEvent(&event) {
					continue
				}

				if err := enc.Encode(event); err != nil {
					return err
				}
			}
		}
	}
}

// MediaEvents returns a stream of media event
// @Summary Stream of media events
// @Description Stream of media event of whats happening in the filesystems
// @ID events-3-media
// @Tags v16.?.?
// @Accept json
// @Param glob query string false "glob pattern for media names"
// @Produce json-stream
// @Success 200 {object} api.MediaEvent
// @Security ApiKeyAuth
// @Router /api/v3/events/media/{type} [post]
func (h *EventsHandler) MediaEvents(c echo.Context) error {
	pattern := util.DefaultQuery(c, "glob", "")

	var compiledPattern glob.Glob = nil

	if len(pattern) != 0 {
		var err error
		compiledPattern, err = glob.Compile(pattern, '/')
		if err != nil {
			return apierrors.Err(http.StatusBadRequest, "", "invalid pattern: %w", err)
		}
	}

	mediaType := util.PathParam(c, "type")

	keepaliveTicker := time.NewTicker(5 * time.Second)
	defer keepaliveTicker.Stop()

	listTicker := time.NewTicker(30 * time.Second)
	defer listTicker.Stop()

	req := c.Request()
	reqctx := req.Context()

	contentType := "application/x-json-stream"

	h.lock.Lock()
	mediaSource, ok := h.media[mediaType]
	h.lock.Unlock()

	if !ok {
		return apierrors.Err(http.StatusNotFound, "", "media source not found")
	}

	evts, cancel, err := mediaSource.Events()
	if err != nil {
		return apierrors.Err(http.StatusNotImplemented, "", "events are not implemented for this server")
	}
	defer cancel()

	res := c.Response()

	res.Header().Set(echo.HeaderContentType, contentType+"; charset=UTF-8")
	res.Header().Set(echo.HeaderCacheControl, "no-store")
	res.Header().Set(echo.HeaderConnection, "close")
	res.WriteHeader(http.StatusOK)

	enc := json.NewEncoder(res)
	enc.SetIndent("", "")

	// The list contains the names of the files for older clients, and the names together with
	// the time of their last modification.
	createList := func() api.MediaEvent {
		list := mediaSource.MediaFiles()

		names := make([]string, 0, len(list))
		files := make([]api.MediaEventFile, 0, len(list))

		for _, l := range list {
			if compiledPattern != nil && !compiledPattern.Match(l.Name) {
				continue
			}

			names = append(names, l.Name)
			files = append(files, api.MediaEventFile{
				Name:      l.Name,
				Timestamp: l.LastModified.UnixMilli(),
			})
		}

		event := api.MediaEvent{
			Action:    "list",
			Names:     names,
			Files:     files,
			Timestamp: time.Now().UnixMilli(),
		}

		return event
	}

	if err := enc.Encode(createList()); err != nil {
		return err
	}
	res.Flush()

	event := api.MediaEvent{}

	_, err = res.Write([]byte("{\"action\":\"keepalive\"}\n"))
	if err != nil {
		return err
	}
	res.Flush()

	for {
		select {
		case <-reqctx.Done():
			return nil
		case <-h.closed:
			// The server shuts down, the client reconnects to the next one
			return nil
		case <-keepaliveTicker.C:
			_, err := res.Write([]byte("{\"action\":\"keepalive\"}\n"))
			if err != nil {
				return err
			}
			res.Flush()
		case <-listTicker.C:
			if err := enc.Encode(createList()); err != nil {
				return err
			}
			res.Flush()
		case e, ok := <-evts:
			if !ok {
				return fmt.Errorf("channel closed")
			}

			if !event.Unmarshal(e) {
				continue
			}

			if compiledPattern != nil {
				if !compiledPattern.Match(event.Name) {
					continue
				}
			}

			if err := enc.Encode(event); err != nil {
				return err
			}
			res.Flush()
		}
	}
}

// ProcessEvents returns a stream of process event
// @Summary Stream of process events
// @Description Stream of process event of whats happening in the processes
// @ID events-3-process
// @Tags v16.?.?
// @Accept json
// @Produce json-stream
// @Param filters body api.ProcessEventFilters false "Event filters"
// @Success 200 {object} api.ProcessEvent
// @Security ApiKeyAuth
// @Router /api/v3/events/process [post]
func (h *EventsHandler) ProcessEvents(c echo.Context) error {
	filters := api.ProcessEventFilters{}

	if err := util.ShouldBindJSON(c, &filters); err != nil {
		return apierrors.Err(http.StatusBadRequest, "", "invalid JSON: %s", err.Error())
	}

	filter := []*api.ProcessEventFilter{}

	for _, f := range filters.Filters {
		f := f

		if err := f.Compile(); err != nil {
			return apierrors.Err(http.StatusBadRequest, "", "invalid filter: %s", err.Error())
		}

		filter = append(filter, &f)
	}

	keepaliveTicker := time.NewTicker(5 * time.Second)
	defer keepaliveTicker.Stop()

	req := c.Request()
	reqctx := req.Context()

	contentType := "application/x-json-stream"

	evts, cancel, err := h.process.Events()
	if err != nil {
		return apierrors.Err(http.StatusNotImplemented, "", "events are not implemented for this server")
	}
	defer cancel()

	res := c.Response()

	res.Header().Set(echo.HeaderContentType, contentType+"; charset=UTF-8")
	res.Header().Set(echo.HeaderCacheControl, "no-store")
	res.Header().Set(echo.HeaderConnection, "close")
	res.WriteHeader(http.StatusOK)

	writer := newEventWriter(res)

	flushTicker := time.NewTicker(eventFlushInterval)
	defer flushTicker.Stop()

	enc := json.NewEncoder(writer)
	enc.SetIndent("", "")

	filterEvent := func(event *api.ProcessEvent) bool {
		if len(filter) == 0 {
			return true
		}

		return goslices.ContainsFunc(filter, event.Filter)
	}

	event := api.ProcessEvent{}

	writer.Write([]byte("{\"type\":\"keepalive\"}\n"))
	if err := writer.Flush(); err != nil {
		return err
	}

	for {
		select {
		case <-reqctx.Done():
			return nil
		case <-h.closed:
			// The server shuts down, the client reconnects to the next one
			return nil
		case <-keepaliveTicker.C:
			writer.Write([]byte("{\"type\":\"keepalive\"}\n"))
			if err := writer.Flush(); err != nil {
				return err
			}
		case <-flushTicker.C:
			if err := writer.Flush(); err != nil {
				return err
			}
		case e, ok := <-evts:
			if !ok {
				return fmt.Errorf("channel closed")
			}

			if !event.Unmarshal(e) {
				continue
			}

			if !filterEvent(&event) {
				continue
			}

			if err := enc.Encode(event); err != nil {
				return err
			}
		}
	}
}
