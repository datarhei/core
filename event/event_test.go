package event

import (
	"testing"
	"time"
)

// TestPubSubCloseWhileBroadcasting closes PubSubs while they broadcast the last event. Afterwards,
// broadcasting ends without receiving from the closed channel of the published events.
func TestPubSubCloseWhileBroadcasting(t *testing.T) {
	for range 100 {
		w := NewPubSub()

		// Many subscribers, such that broadcasting the event takes a while
		for range 10000 {
			w.Subscribe()
		}

		// Close while the event is broadcast
		w.Publish(NewProcessLogEvent("line"))
		time.Sleep(100 * time.Microsecond)
		w.Close()
	}

	// A panic in a broadcasting goroutine would end the test binary
	time.Sleep(200 * time.Millisecond)
}

// TestPubSubUnsubscribe unsubscribes twice, and after the PubSub has been closed.
func TestPubSubUnsubscribe(t *testing.T) {
	w := NewPubSub()

	ch, unsubscribe := w.Subscribe()
	unsubscribe()
	unsubscribe()

	if _, ok := <-ch; ok {
		t.Fatal("the channel of the subscriber is still open")
	}

	ch, unsubscribe = w.Subscribe()
	w.Close()

	if _, ok := <-ch; ok {
		t.Fatal("the channel of the subscriber is still open after closing")
	}

	unsubscribe()
}
