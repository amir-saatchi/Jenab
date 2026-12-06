package mcpserver

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

// Host is the app's side of the channel. It listens only while the
// setting is on (SPEC 8.12): while it is off there is no pipe, and a
// bridge's call says how to turn the setting on.
type Host struct {
	root string
	call Caller
	log  *slog.Logger
	// listen makes the listener; Listen unless a test sets it.
	listen func(root string) (Listener, error)
	// retryMin and retryMax bound the wait between tries to make a
	// listener that failed; tests shorten them.
	retryMin, retryMax time.Duration
	// closeWait bounds how long Close waits for stopped calls to send
	// their answer.
	closeWait time.Duration

	mu     sync.Mutex
	want   bool // the setting
	srv    *Server
	ln     Listener
	done   chan struct{}
	err    error
	ready  chan struct{} // closed while the channel listens; Ready
	retry  *time.Timer
	gen    int           // the retry timer's number: one that fired late finds it changed
	delay  time.Duration // the next retry's wait
	closed bool
}

// NewHost serves the channel for the data root with call, once Set turns
// it on.
func NewHost(root string, call Caller, log *slog.Logger) *Host {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Host{root: root, call: call, log: log, listen: Listen, ready: make(chan struct{}),
		retryMin: 250 * time.Millisecond, retryMax: 10 * time.Second, closeWait: 2 * time.Second}
}

// Ready is closed once the channel listens: at once if it does now, else
// when a later start (or retry) makes it. A stop makes a new one. Close
// closes it for good, so no one waits on it past the app's end: after it
// is closed, On tells whether the channel listens.
func (h *Host) Ready() <-chan struct{} {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.ready
}

// Set turns the channel on or off. Turning it off ends the bridges'
// watches, so each bridge exits (its client shows the server as
// disconnected until it reconnects), stops the calls still running, which
// answer with ClosingText, and stops taking connections.
//
// A listener that can't be made, such as while the pipe's last instance
// from before is still closing, is logged and tried again, waiting longer
// each time, up to retryMax, until it is made or the setting goes off;
// Err reports why meanwhile.
func (h *Host) Set(on bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	h.want = on
	if !on {
		h.stopRetryLocked()
		h.stopLocked()
		h.err = nil
		return
	}
	if h.srv != nil || h.retry != nil {
		return
	}
	h.delay = h.retryMin
	h.startLocked()
}

// startLocked makes the listener and serves it, or schedules a retry.
func (h *Host) startLocked() {
	ln, err := h.listen(h.root)
	h.err = err
	if err != nil {
		h.log.Error("mcp: other apps can't reach Jenab; trying again", "err", err, "in", h.delay)
		wait := h.delay
		h.delay = min(2*h.delay, h.retryMax)
		h.gen++
		gen := h.gen
		h.retry = time.AfterFunc(wait, func() { h.tryAgain(gen) })
		return
	}
	s := &Server{Call: h.call, Log: h.log}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = s.Serve(context.Background(), ln)
	}()
	h.srv, h.ln, h.done = s, ln, done
	close(h.ready)
	h.log.Info("mcp: other apps can read the projects", "channel", ln.Addr())
}

// tryAgain is retry timer gen firing. A timer that fired while Set
// stopped it, and maybe started another, finds gen changed and does
// nothing, so one chain of retries runs at a time.
func (h *Host) tryAgain(gen int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if gen != h.gen {
		return
	}
	h.retry = nil
	if h.closed || !h.want || h.srv != nil {
		return
	}
	h.startLocked()
}

func (h *Host) stopRetryLocked() {
	h.gen++
	if h.retry != nil {
		h.retry.Stop()
		h.retry = nil
	}
}

// On reports whether the channel listens.
func (h *Host) On() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.srv != nil
}

// Err is why the channel couldn't be made, while the setting is on and
// Host still tries; nil when it listens or the setting is off.
func (h *Host) Err() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.err
}

// Close turns the channel off for good, at the app's quit, before the
// projects close: the bridges see the app go. It waits, up to closeWait,
// for the calls it stopped to send their answer, so a client gets it
// before the process ends. The wait doesn't hold the lock: Err and Set
// answer meanwhile.
func (h *Host) Close() {
	h.mu.Lock()
	if h.closed { // a second Close has nothing to do
		h.mu.Unlock()
		return
	}
	h.closed = true
	h.stopRetryLocked()
	srv := h.srv
	h.stopLocked()
	close(h.ready) // open: stopLocked made it anew, or it never listened
	h.mu.Unlock()
	if srv != nil {
		srv.waitCalls(h.closeWait)
	}
}

func (h *Host) stopLocked() {
	if h.srv == nil {
		return
	}
	h.srv.Close()
	h.ln.Close()
	<-h.done
	h.srv, h.ln, h.done = nil, nil, nil
	h.ready = make(chan struct{})
	h.log.Info("mcp: other apps can no longer read the projects")
}
