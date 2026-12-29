package srt

import (
	"fmt"
	"net"
	"runtime"
)

// socketBufferResult is the outcome of setting a socket buffer, in bytes as the OS reports them.
type socketBufferResult struct {
	before    int // the size before, -1 if unknown
	requested int
	after     int // the size after, -1 if unknown
}

// String describes the result, e.g. for a log message, with a hint if the OS capped the size.
func (r socketBufferResult) String() string {
	s := fmt.Sprintf("requested %d bytes, was %d bytes, is %d bytes", r.requested, r.before, r.after)

	if r.after >= 0 && r.after < r.requested {
		if runtime.GOOS == "linux" {
			s += " (capped by the OS, see net.core.rmem_max and net.core.wmem_max)"
		} else {
			s += " (capped by the OS)"
		}
	}

	return s
}

// setSocketBuffer sets a socket buffer to the requested size. It's only enlarged, never reduced: the OS default
// may already be larger. If the OS refuses the size (e.g. macOS above kern.ipc.maxsockbuf), it's halved until the
// OS accepts it. libsrt falls back to 64000 bytes then. Linux doesn't refuse a size, it caps it at
// net.core.rmem_max or net.core.wmem_max.
func setSocketBuffer(requested int, get func() (int, error), set func(int) error) socketBufferResult {
	r := socketBufferResult{before: -1, requested: requested, after: -1}

	if size, err := get(); err == nil {
		r.before = size
	}

	if r.before >= requested {
		r.after = r.before
		return r
	}

	for size := requested; size > r.before && size > 0; size /= 2 {
		if set(size) == nil {
			break
		}
	}

	if size, err := get(); err == nil {
		r.after = size
	}

	return r
}

// setSocketBuffers sets the socket's receive and send buffers according to the config, as libsrt does with
// SRTO_UDP_RCVBUF and SRTO_UDP_SNDBUF, and logs the results. The receive buffer defaults to the size of the
// receive buffer, because the OS default (e.g. 208 KiB on Linux) overflows with bursts while the reader is busy.
// The send buffer keeps the OS default, unless it's configured. The config must be valid.
func setSocketBuffers(pc *net.UDPConn, config Config, logMessage func(message string)) {
	raw, err := pc.SyscallConn()
	if err != nil {
		logMessage(fmt.Sprintf("can't set the UDP socket buffers: %s", err))
		return
	}

	r := setSocketBuffer(config.udpReceiveBufferSize(),
		func() (int, error) { return socketBufferSize(raw, true) },
		pc.SetReadBuffer)
	logMessage("UDP receive buffer: " + r.String())

	if config.UDPSendBufferSize != 0 {
		r := setSocketBuffer(int(config.UDPSendBufferSize),
			func() (int, error) { return socketBufferSize(raw, false) },
			pc.SetWriteBuffer)
		logMessage("UDP send buffer: " + r.String())
	}
}
