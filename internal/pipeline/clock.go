package pipeline

import (
	"context"
	"sync"
	"time"
)

// Clock is the runner's time: the run and step timeouts, the queue's
// timeout and the retry backoff all use it, so tests drive them with a
// fake clock instead of sleeping.
type Clock interface {
	Now() time.Time
	// AfterFunc calls f in its own goroutine once d has passed.
	AfterFunc(d time.Duration, f func()) Stopper
}

// Stopper stops a timer from AfterFunc; it reports whether it stopped it
// before it fired.
type Stopper interface{ Stop() bool }

type realClock struct{}

func (realClock) Now() time.Time                              { return time.Now() }
func (realClock) AfterFunc(d time.Duration, f func()) Stopper { return time.AfterFunc(d, f) }

// timeout returns a context that is cancelled with cause once d has passed
// on c. Its cancel stops the timer.
func timeout(parent context.Context, c Clock, d time.Duration, cause error) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancelCause(parent)
	t := c.AfterFunc(d, func() { cancel(cause) })
	return ctx, func() { t.Stop(); cancel(context.Canceled) }
}

// sleep waits d on c, or until ctx is done.
func sleep(ctx context.Context, c Clock, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	done := make(chan struct{})
	t := c.AfterFunc(d, func() { close(done) })
	defer t.Stop()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// stepClock is a step's timeout that can be held: while a step waits for
// the writer behind a long migration, or for an LLM slot, the time doesn't
// count (SPEC 7.5, 7.6). The context it guards is cancelled with cause
// once the step has run, not held, for the limit.
type stepClock struct {
	clock  Clock
	cancel context.CancelCauseFunc
	cause  error

	mu    sync.Mutex
	left  time.Duration
	since time.Time
	held  int
	gen   int // bumped whenever the timer is stopped, so a late one does nothing
	timer Stopper
	done  bool // fired or stopped
}

func newStepClock(parent context.Context, c Clock, limit time.Duration, cause error) (context.Context, *stepClock) {
	ctx, cancel := context.WithCancelCause(parent)
	s := &stepClock{clock: c, cancel: cancel, cause: cause, left: limit}
	s.mu.Lock()
	s.start()
	s.mu.Unlock()
	return ctx, s
}

// start runs the timer for what is left. The caller holds s.mu.
func (s *stepClock) start() {
	s.since = s.clock.Now()
	g := s.gen
	s.timer = s.clock.AfterFunc(s.left, func() { s.fire(g) })
}

func (s *stepClock) fire(g int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.done || g != s.gen || s.held > 0 {
		return
	}
	s.done = true
	s.cancel(s.cause)
}

// hold stops the clock until the returned release is called. Holds nest;
// release may be called more than once.
func (s *stepClock) hold() (release func()) {
	s.mu.Lock()
	if !s.done {
		if s.held == 0 {
			s.gen++
			s.timer.Stop()
			s.left -= s.clock.Now().Sub(s.since)
		}
		s.held++
	}
	s.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.done || s.held == 0 {
				return
			}
			if s.held--; s.held == 0 {
				s.start()
			}
		})
	}
}

// stop ends the clock and frees its context.
func (s *stepClock) stop() {
	s.mu.Lock()
	if !s.done {
		s.done = true
		s.gen++
		s.timer.Stop()
	}
	s.mu.Unlock()
	s.cancel(context.Canceled)
}
