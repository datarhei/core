package srt

import (
	"fmt"
	"sync"
	"time"
)

// queueFullLogInterval is the minimum time between two messages about packets that have been dropped because a
// queue is full.
const queueFullLogInterval = 10 * time.Second

// queueFullLog limits the messages about packets that are dropped because a queue is full, such that an overload
// doesn't cause a message for each packet. The first drop is logged right away, later ones at most every
// queueFullLogInterval, with the number of packets dropped since the last message. It's safe for concurrent use.
type queueFullLog struct {
	lock    sync.Mutex
	logged  bool
	lastLog time.Time
	dropped uint64 // packets dropped since the last message
}

// drop counts a dropped packet and returns the message to log, or an empty string if it's not time for one.
// what describes the queue, e.g. "network queue is full (1024 packets)".
func (l *queueFullLog) drop(now time.Time, what string) string {
	l.lock.Lock()
	defer l.lock.Unlock()

	l.dropped++

	if l.logged && now.Sub(l.lastLog) < queueFullLogInterval {
		return ""
	}

	first := !l.logged
	dropped := l.dropped
	since := now.Sub(l.lastLog)

	l.logged = true
	l.lastLog = now
	l.dropped = 0

	if first {
		return fmt.Sprintf("%s, dropped a packet. The application doesn't keep up with receiving", what)
	}

	return fmt.Sprintf("%s, dropped %d packets in the last %s. The application doesn't keep up with receiving", what, dropped, since.Round(time.Second))
}
