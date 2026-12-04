package client

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"net/http"
	"net/url"

	"github.com/datarhei/core/v16/encoding/json"
	"github.com/datarhei/core/v16/http/api"
)

// eventStreamHeader returns the header for requesting an event stream. The stream is requested
// uncompressed: the server flushes the stream after each event, such that each event would be
// compressed on its own. That costs CPU on both ends for little benefit.
func eventStreamHeader() http.Header {
	header := make(http.Header)
	header.Set("Accept", "application/x-json-stream")
	header.Set("Accept-Encoding", "identity")

	return header
}

func (r *restclient) LogEvents(ctx context.Context, filters api.LogEventFilters) (<-chan api.LogEventRaw, error) {
	body := jsonBody(filters)

	header := eventStreamHeader()

	stream, err := r.stream(ctx, "POST", "/v3/events", nil, header, "application/json", body)
	if err != nil {
		return nil, err
	}

	channel := make(chan api.LogEventRaw, 128)

	go readEvents(ctx, stream, channel)

	return channel, nil
}

func (r *restclient) MediaEvents(ctx context.Context, storage, pattern string) (<-chan api.MediaEvent, error) {
	header := eventStreamHeader()
	header.Set("Connection", "close")

	query := &url.Values{}
	query.Set("glob", pattern)

	stream, err := r.stream(ctx, "POST", "/v3/events/media/"+url.PathEscape(storage), query, header, "", nil)
	if err != nil {
		return nil, err
	}

	channel := make(chan api.MediaEvent, 128)

	go func(stream io.ReadCloser, ch chan<- api.MediaEvent) {
		defer close(channel)
		defer stream.Close()

		decoder := json.NewDecoder(stream)

		for decoder.More() {
			var event api.MediaEvent
			if err := decoder.Decode(&event); err == io.EOF {
				return
			} else if err != nil {
				event.Action = "error"
				event.Name = err.Error()
			}

			// Don't emit keepalives
			if event.Action == "keepalive" {
				continue
			}

			select {
			case ch <- event:
			case <-ctx.Done():
				return
			}

			if event.Action == "" || event.Action == "error" {
				return
			}
		}
	}(stream, channel)

	return channel, nil
}

func (r *restclient) ProcessEvents(ctx context.Context, filters api.ProcessEventFilters) (<-chan api.ProcessEventRaw, error) {
	body := jsonBody(filters)

	header := eventStreamHeader()

	stream, err := r.stream(ctx, "POST", "/v3/events/process", nil, header, "application/json", body)
	if err != nil {
		return nil, err
	}

	channel := make(chan api.ProcessEventRaw, 128)

	go readEvents(ctx, stream, channel)

	return channel, nil
}

// readEvents sends each line of the stream as an event to the channel, until the stream ends or the
// context is cancelled. Lines can be of any length. Afterwards, the stream and the channel are closed.
func readEvents[T ~[]byte](ctx context.Context, stream io.ReadCloser, ch chan<- T) {
	defer close(ch)
	defer stream.Close()

	reader := bufio.NewReader(stream)

	for {
		line, err := reader.ReadBytes('\n')
		if err != nil && len(line) == 0 {
			return
		}

		line = bytes.TrimSuffix(line, []byte{'\n'})
		line = bytes.TrimSuffix(line, []byte{'\r'})

		select {
		case ch <- T(line):
		case <-ctx.Done():
			return
		}

		if err != nil {
			return
		}
	}
}
