package net

import (
	"errors"
	"io"
	"net"
	"os"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// writeTimeoutPair returns a connection accepted by a write timeout listener and the client side of it
func writeTimeoutPair(t *testing.T, timeout time.Duration) (net.Conn, *net.TCPConn) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	listener := NewWriteTimeoutListener(l, timeout)
	t.Cleanup(func() { listener.Close() })

	accepted := make(chan net.Conn, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			close(accepted)
			return
		}
		accepted <- conn
	}()

	client, err := net.DialTCP("tcp", nil, l.Addr().(*net.TCPAddr))
	require.NoError(t, err)
	t.Cleanup(func() { client.Close() })

	server, ok := <-accepted
	require.True(t, ok)
	t.Cleanup(func() { server.Close() })

	return server, client
}

func TestWriteTimeoutStalledReader(t *testing.T) {
	server, client := writeTimeoutPair(t, 200*time.Millisecond)
	client.SetReadBuffer(4096)

	// The client doesn't read. Writing fails as soon as the buffers are full and nothing happens
	// for longer than the timeout.
	errChan := make(chan error, 1)
	go func() {
		data := make([]byte, 64*1024)
		for {
			if _, err := server.Write(data); err != nil {
				errChan <- err
				return
			}
		}
	}()

	select {
	case err := <-errChan:
		require.True(t, errors.Is(err, os.ErrDeadlineExceeded), err)
	case <-time.After(10 * time.Second):
		require.Fail(t, "writing doesn't time out")
	}

	// Closing the connection resets it, the unsent data is discarded
	require.NoError(t, server.Close())

	client.SetReadDeadline(time.Now().Add(10 * time.Second))
	_, err := io.Copy(io.Discard, client)
	require.True(t, errors.Is(err, syscall.ECONNRESET), err)
}

func TestWriteTimeoutSlowReader(t *testing.T) {
	timeout := 300 * time.Millisecond

	server, client := writeTimeoutPair(t, timeout)

	data := make([]byte, 16*1024*1024)
	for i := range data {
		data[i] = byte(i)
	}

	// The client reads slowly, but steadily. The single large write takes much longer than the
	// timeout, but it doesn't fail because it makes progress.
	received := make(chan []byte, 1)
	go func() {
		buf := []byte{}
		chunk := make([]byte, 256*1024)
		for len(buf) < len(data) {
			n, err := io.ReadFull(client, chunk[:min(len(chunk), len(data)-len(buf))])
			buf = append(buf, chunk[:n]...)
			if err != nil {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		received <- buf
	}()

	start := time.Now()

	n, err := server.Write(data)
	require.NoError(t, err)
	require.Equal(t, len(data), n)

	require.Equal(t, data, <-received)
	require.Greater(t, time.Since(start), 2*timeout)
}

func TestWriteTimeoutCloseWrite(t *testing.T) {
	server, client := writeTimeoutPair(t, time.Second)

	cw, ok := server.(interface{ CloseWrite() error })
	require.True(t, ok)

	_, err := server.Write([]byte("bye"))
	require.NoError(t, err)

	require.NoError(t, cw.CloseWrite())

	// The client receives the data and then EOF
	data, err := io.ReadAll(client)
	require.NoError(t, err)
	require.Equal(t, "bye", string(data))
}
