package net

import (
	"errors"
	"net"
	"os"
	"time"
)

// writeTimeoutChunkSize is the maximum number of bytes that are written with one deadline. Larger
// writes are split, such that each part gets its own deadline.
const writeTimeoutChunkSize = 64 * 1024

// NewWriteTimeoutListener returns a listener whose connections fail a write if it doesn't make any
// progress within the timeout, e.g. because the peer doesn't read anymore. The timeout applies to
// each write of at most 64KB, not to the lifetime of the connection. Reads are not affected. After
// a write timed out, closing the connection resets it and discards the unsent data.
func NewWriteTimeoutListener(l net.Listener, timeout time.Duration) net.Listener {
	return &writeTimeoutListener{
		Listener: l,
		timeout:  timeout,
	}
}

type writeTimeoutListener struct {
	net.Listener

	timeout time.Duration
}

func (l *writeTimeoutListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}

	return &writeTimeoutConn{
		Conn:    conn,
		timeout: l.timeout,
	}, nil
}

type writeTimeoutConn struct {
	net.Conn

	timeout time.Duration
}

func (c *writeTimeoutConn) Write(p []byte) (int, error) {
	written := 0

	for len(p) != 0 {
		chunk := p
		if len(chunk) > writeTimeoutChunkSize {
			chunk = chunk[:writeTimeoutChunkSize]
		}

		if err := c.Conn.SetWriteDeadline(time.Now().Add(c.timeout)); err != nil {
			return written, err
		}

		n, err := c.Conn.Write(chunk)
		written += n

		if err != nil {
			if errors.Is(err, os.ErrDeadlineExceeded) {
				// The peer doesn't read anymore. Closing the connection shall discard the unsent
				// data and reset the connection, instead of keeping the data in the buffers while
				// trying to deliver it.
				if tc, ok := c.Conn.(*net.TCPConn); ok {
					tc.SetLinger(0)
				}
			}

			return written, err
		}

		p = p[n:]
	}

	return written, nil
}

// CloseWrite closes the writing side of the connection, if the connection supports it. The HTTP
// server uses it to close connections gracefully.
func (c *writeTimeoutConn) CloseWrite() error {
	if cw, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}

	return nil
}
