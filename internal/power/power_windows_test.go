package power

import (
	"testing"
	"time"
)

// The registered callback turns Windows' codes into events for the
// handler; Windows itself is not asked to sleep (a fake source).
func TestCallbackDispatch(t *testing.T) {
	var got []Event
	stop, err := Watch(func(e Event) { got = append(got, e) })
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	for _, code := range []uintptr{4, 10, 18, 7, 0x8013} {
		callback(0, code, 0)
	}
	if len(got) != 3 || got[0] != Suspend || got[1] != Resume || got[2] != Resume {
		t.Errorf("events %v", got)
	}
	stop()
	callback(0, 18, 0)
	if len(got) != 3 {
		t.Errorf("an event after stop: %v", got)
	}
}

// Unregistering waits for a callback in progress (Windows does), so the
// callback must not need a lock the unregister holds: here the unregister
// is held at that point, and a callback still gets through.
func TestCallbackDuringUnregister(t *testing.T) {
	got := make(chan Event, 1)
	stop, err := Watch(func(e Event) { got <- e })
	if err != nil {
		t.Fatal(err)
	}
	reg.Lock() // an unregister in progress, as stop holds it
	done := make(chan struct{})
	go func() { callback(0, 18, 0); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the callback waits for the unregister")
	}
	reg.Unlock()
	stop()
	if e := <-got; e != Resume {
		t.Errorf("event %v", e)
	}
}
