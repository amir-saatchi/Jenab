package pipeline

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"
)

// fakeClock is a Clock that moves only when a test calls Advance. Timers
// fire in Advance, in their order, each in its own goroutine as
// time.AfterFunc's do.
type fakeClock struct {
	mu      sync.Mutex
	now     time.Time
	timers  []*fakeTimer
	changed chan struct{} // closed and replaced whenever a timer is added or stopped
}

type fakeTimer struct {
	c       *fakeClock
	at      time.Time
	f       func()
	stopped bool
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, 9, 27, 8, 0, 0, 0, time.UTC), changed: make(chan struct{})}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) AfterFunc(d time.Duration, f func()) Stopper {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := &fakeTimer{c: c, at: c.now.Add(d), f: f}
	if d <= 0 {
		go f()
		t.stopped = true
		return t
	}
	c.timers = append(c.timers, t)
	c.signal()
	return t
}

// signal wakes the waiters of WaitTimers. The caller holds c.mu.
func (c *fakeClock) signal() {
	close(c.changed)
	c.changed = make(chan struct{})
}

func (t *fakeTimer) Stop() bool {
	t.c.mu.Lock()
	defer t.c.mu.Unlock()
	if t.stopped {
		return false
	}
	t.stopped = true
	t.c.timers = slices.DeleteFunc(t.c.timers, func(x *fakeTimer) bool { return x == t })
	t.c.signal()
	return true
}

// Advance moves the clock on by d and fires the timers that are due.
func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	var due []*fakeTimer
	c.timers = slices.DeleteFunc(c.timers, func(t *fakeTimer) bool {
		if !t.at.After(c.now) {
			t.stopped = true
			due = append(due, t)
			return true
		}
		return false
	})
	slices.SortStableFunc(due, func(a, b *fakeTimer) int { return a.at.Compare(b.at) })
	c.signal()
	c.mu.Unlock()
	for _, t := range due {
		go t.f()
	}
}

// pending is the number of timers waiting to fire.
func (c *fakeClock) pending() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.timers)
}

// WaitTimers waits until at least n timers wait to fire, so a test knows
// the runner is waiting on the clock before it advances it. It gives up
// after a long real-time limit, which only a broken test reaches.
func (c *fakeClock) WaitTimers(t *testing.T, n int) {
	t.Helper()
	deadline := time.After(20 * time.Second)
	for {
		c.mu.Lock()
		have, ch := len(c.timers), c.changed
		c.mu.Unlock()
		if have >= n {
			return
		}
		select {
		case <-ch:
		case <-deadline:
			t.Fatalf("waited for %d timers; %d are set", n, have)
		}
	}
}

// WaitTimer waits until a timer is set to fire d from now, such as a
// retry's backoff, so the test knows which wait the runner is in.
func (c *fakeClock) WaitTimer(t *testing.T, d time.Duration) {
	t.Helper()
	deadline := time.After(20 * time.Second)
	for {
		c.mu.Lock()
		found := slices.ContainsFunc(c.timers, func(x *fakeTimer) bool { return x.at.Equal(c.now.Add(d)) })
		ch := c.changed
		c.mu.Unlock()
		if found {
			return
		}
		select {
		case <-ch:
		case <-deadline:
			t.Fatalf("no timer was set for %s", d)
		}
	}
}

func TestFakeClock(t *testing.T) {
	c := newFakeClock()
	fired := make(chan int, 3)
	c.AfterFunc(2*time.Second, func() { fired <- 2 })
	t1 := c.AfterFunc(time.Second, func() { fired <- 1 })
	c.AfterFunc(3*time.Second, func() { fired <- 3 })
	t1.Stop()
	c.WaitTimers(t, 2)
	c.Advance(2 * time.Second)
	if got := <-fired; got != 2 {
		t.Fatalf("fired %d", got)
	}
	if c.pending() != 1 {
		t.Fatalf("pending %d", c.pending())
	}
	c.Advance(time.Second)
	if got := <-fired; got != 3 {
		t.Fatalf("fired %d", got)
	}
}

// A step's clock that is held doesn't run: the step may wait for the
// writer behind a long migration without timing out (SPEC 7.5).
func TestStepClockHold(t *testing.T) {
	c := newFakeClock()
	cause := errors.New("timed out")
	ctx, sc := newStepClock(context.Background(), c, 10*time.Second, cause)
	defer sc.stop()
	c.Advance(6 * time.Second)
	release := sc.hold()
	inner := sc.hold() // holds nest
	c.Advance(time.Hour)
	inner()
	if ctx.Err() != nil {
		t.Fatal("the clock ran while held")
	}
	release()
	release() // twice does nothing
	c.WaitTimers(t, 1)
	c.Advance(3 * time.Second)
	if ctx.Err() != nil {
		t.Fatal("timed out early: 9 s of 10 ran")
	}
	c.Advance(time.Second)
	<-ctx.Done()
	if !errors.Is(context.Cause(ctx), cause) {
		t.Fatalf("cause %v", context.Cause(ctx))
	}
	// Held after it fired: nothing changes.
	sc.hold()()
}
