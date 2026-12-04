package api

import (
	"bufio"
	"time"

	"github.com/labstack/echo/v4"
)

// eventFlushInterval is the maximum time an event stays in the buffer of an eventWriter
var eventFlushInterval = 100 * time.Millisecond

// eventWriter collects the events of a stream and writes them in batches. Flushing each event on
// its own costs a write syscall per event and subscriber, and a read syscall per event on the
// receiving end. Instead, the events are buffered and flushed every eventFlushInterval, or
// earlier if the buffer is full.
type eventWriter struct {
	res    *echo.Response
	buffer *bufio.Writer
	dirty  bool
}

func newEventWriter(res *echo.Response) *eventWriter {
	return &eventWriter{
		res:    res,
		buffer: bufio.NewWriterSize(res, 32*1024),
	}
}

func (w *eventWriter) Write(p []byte) (int, error) {
	w.dirty = true

	return w.buffer.Write(p)
}

// Flush writes the buffered events to the client, if there are any.
func (w *eventWriter) Flush() error {
	if !w.dirty {
		return nil
	}

	if err := w.buffer.Flush(); err != nil {
		return err
	}

	w.res.Flush()
	w.dirty = false

	return nil
}
