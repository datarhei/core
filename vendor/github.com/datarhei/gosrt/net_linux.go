//go:build linux

package srt

import "syscall"

func ListenControl(config Config) func(network, address string, c syscall.RawConn) error {
	return func(network, address string, c syscall.RawConn) error {
		var opErr error
		err := c.Control(func(fd uintptr) {
			// Set REUSEADDR
			opErr = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1)
			if opErr != nil {
				return
			}

			// Set TOS
			if config.IPTOS > 0 {
				opErr = syscall.SetsockoptInt(int(fd), syscall.IPPROTO_IP, syscall.IP_TOS, config.IPTOS)
				if opErr != nil {
					return
				}
			}

			// Set TTL
			if config.IPTTL > 0 {
				opErr = syscall.SetsockoptInt(int(fd), syscall.IPPROTO_IP, syscall.IP_TTL, config.IPTTL)
				if opErr != nil {
					return
				}
			}

			// Bind to a specific interface (SO_BINDTODEVICE), so this socket's
			// traffic egresses via that interface regardless of the routing
			// table. Requires CAP_NET_RAW (root).
			if config.BindToDevice != "" {
				opErr = syscall.SetsockoptString(int(fd), syscall.SOL_SOCKET, syscall.SO_BINDTODEVICE, config.BindToDevice)
				if opErr != nil {
					return
				}
			}
		})
		if err != nil {
			return err
		}
		return opErr
	}
}

func DialControl(config Config) func(network string, address string, c syscall.RawConn) error {
	return func(network, address string, c syscall.RawConn) error {
		var opErr error
		err := c.Control(func(fd uintptr) {
			// Set TOS
			if config.IPTOS > 0 {
				opErr = syscall.SetsockoptInt(int(fd), syscall.IPPROTO_IP, syscall.IP_TOS, config.IPTOS)
				if opErr != nil {
					return
				}
			}

			// Set TTL
			if config.IPTTL > 0 {
				opErr = syscall.SetsockoptInt(int(fd), syscall.IPPROTO_IP, syscall.IP_TTL, config.IPTTL)
				if opErr != nil {
					return
				}
			}

			// Bind to a specific interface (SO_BINDTODEVICE), so this socket's
			// traffic egresses via that interface regardless of the routing
			// table. Requires CAP_NET_RAW (root).
			if config.BindToDevice != "" {
				opErr = syscall.SetsockoptString(int(fd), syscall.SOL_SOCKET, syscall.SO_BINDTODEVICE, config.BindToDevice)
				if opErr != nil {
					return
				}
			}
		})
		if err != nil {
			return err
		}
		return opErr
	}
}

// socketBufferSize returns the size of the socket's receive (SO_RCVBUF) or send buffer (SO_SNDBUF), as the OS
// reports it. Linux reports twice the size that has been set, because it accounts for its overhead.
func socketBufferSize(c syscall.RawConn, receive bool) (int, error) {
	opt := syscall.SO_SNDBUF
	if receive {
		opt = syscall.SO_RCVBUF
	}

	var size int
	var opErr error
	err := c.Control(func(fd uintptr) {
		size, opErr = syscall.GetsockoptInt(int(fd), syscall.SOL_SOCKET, opt)
	})
	if err != nil {
		return 0, err
	}

	return size, opErr
}
