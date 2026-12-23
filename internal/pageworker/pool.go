// Package pageworker reads web pages in processes of their own (SPEC 3.7):
// this program started again. The parsing libraries can't be stopped or
// limited from outside, and a small page made for it takes them minutes or
// gigabytes. A worker gets the page's bytes and gives back its title, text
// and links; past a limit, or when its caller stops, it is ended.
//
// It gets none of the app's environment, starts no process (on Windows its
// job doesn't let it) and opens no connection, file or database. On Linux it
// reads its own /proc/self/status, for the memory limit.
package pageworker

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/amir-saatchi/jenab/internal/webpage"
)

// Options configure a pool; the app has one with the defaults, which are
// this package's constants. The tests set others.
type Options struct {
	Workers int
	Memory  uint64 // bytes
	Soft    int64  // bytes
	Time    time.Duration
	Idle    time.Duration
}

// shared is the app's pool.
var shared = New(Options{})

// Read reads a page in one of the app's workers. See Pool.Read.
func Read(ctx context.Context, r webpage.Request) (webpage.Extract, error) {
	return shared.Read(ctx, r)
}

// Warm has a worker started in the background if there is none, for a page
// that is on its way.
func Warm() { shared.Warm() }

// Close ends the app's workers, when it quits.
func Close() { shared.Close() }

// Pool reads pages in workers it starts when they are first needed. It is
// safe for concurrent use.
type Pool struct {
	o     Options
	slots chan struct{} // a page holds one until its worker is free or gone

	mu     sync.Mutex
	idle   []*worker // some may still be starting
	all    map[*worker]bool
	closed bool
}

// New returns a pool. It starts no worker yet.
func New(o Options) *Pool {
	if o.Workers <= 0 {
		o.Workers = workers
	}
	if o.Memory == 0 {
		o.Memory = MemoryLimit
	}
	if o.Soft == 0 {
		o.Soft = softMemory
	}
	if o.Time <= 0 {
		o.Time = TimeLimit
	}
	if o.Idle <= 0 {
		o.Idle = idleTime
	}
	return &Pool{o: o, slots: make(chan struct{}, o.Workers), all: map[*worker]bool{}}
}

// Read reads r's page in a worker. It waits for a free one as long as ctx
// allows, and returns as soon as ctx ends, with the worker ended: ctx's
// error, in a *WaitError if the page had to wait. A page past a limit is a
// *LimitError. The other errors are webpage's, webcheck.ErrSelectorTime,
// ErrPage, ErrTooLarge and ErrClosed; none quotes the page.
func (p *Pool) Read(ctx context.Context, r webpage.Request) (webpage.Extract, error) {
	if !enabled.Load() {
		return webpage.Extract{}, errDisabled
	}
	if err := ctx.Err(); err != nil {
		return webpage.Extract{}, err
	}
	head, err := requestHead(r)
	if err != nil {
		return webpage.Extract{}, err
	}
	var waited time.Duration
	select {
	case p.slots <- struct{}{}:
	default:
		begin := time.Now()
		select {
		case p.slots <- struct{}{}:
			waited = time.Since(begin)
		case <-ctx.Done():
			return webpage.Extract{}, &WaitError{For: time.Since(begin), Err: ctx.Err()}
		}
	}
	type result struct {
		x   webpage.Extract
		err error
	}
	done := make(chan result, 1)
	// On its own, so that a worker still being started doesn't hold up a
	// caller that stops. It keeps the slot until that worker is gone.
	go func() {
		x, err := p.read(ctx, head, r.Page)
		<-p.slots
		done <- result{x, err}
	}()
	select {
	case res := <-done:
		if res.err == nil || ctx.Err() == nil || !errors.Is(res.err, ctx.Err()) {
			return res.x, res.err
		}
	case <-ctx.Done():
	}
	if waited > 0 {
		return webpage.Extract{}, &WaitError{For: waited, Err: ctx.Err()}
	}
	return webpage.Extract{}, ctx.Err()
}

func (p *Pool) read(ctx context.Context, head, page []byte) (webpage.Extract, error) {
	for {
		w, used, err := p.take()
		if err != nil {
			return webpage.Extract{}, err
		}
		x, err := w.read(ctx, head, page)
		p.put(w)
		// A worker that was ended from outside while it waited gives no
		// answer: the page is read once more, in a new one.
		if errors.As(err, new(noAnswer)) {
			if used && ctx.Err() == nil {
				p.dropDead()
				continue
			}
			err = errors.Unwrap(err)
		}
		return x, err
	}
}

// Warm starts a worker in the background if the pool has none. In a program
// that doesn't call IfWorker it does nothing.
func (p *Pool) Warm() {
	if !enabled.Load() {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || len(p.all) > 0 {
		return
	}
	w := newWorker(p.o)
	p.all[w] = true
	p.wait(w)
}

// Close ends every worker and waits until they have exited. Pages still
// being read return ErrClosed.
func (p *Pool) Close() {
	p.mu.Lock()
	p.closed = true
	ws := p.all
	p.idle, p.all = nil, map[*worker]bool{}
	p.mu.Unlock()
	for w := range ws {
		w.end(whyClosed)
	}
	for w := range ws {
		<-w.exited
	}
}

// take returns a worker that waits, or starts one; used says that it was
// there already.
func (p *Pool) take() (w *worker, used bool, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil, false, ErrClosed
	}
	for len(p.idle) > 0 {
		w := p.idle[len(p.idle)-1]
		p.idle = p.idle[:len(p.idle)-1]
		w.idle.Stop()
		if w.alive() {
			return w, true, nil
		}
		delete(p.all, w)
	}
	w = newWorker(p.o)
	p.all[w] = true
	return w, false, nil
}

// put takes a worker back after a page. One that was ended is gone when
// put returns.
func (p *Pool) put(w *worker) {
	p.mu.Lock()
	if !p.closed && w.alive() {
		p.wait(w)
		p.mu.Unlock()
		return
	}
	p.mu.Unlock()
	w.end(whyDone)
	<-w.exited
	p.mu.Lock()
	delete(p.all, w)
	p.mu.Unlock()
}

// wait has w wait for a page, for Idle at most. p.mu is held.
func (p *Pool) wait(w *worker) {
	p.idle = append(p.idle, w)
	w.idle = time.AfterFunc(p.o.Idle, func() {
		p.mu.Lock()
		i := slices.Index(p.idle, w)
		if i >= 0 {
			p.idle = slices.Delete(p.idle, i, i+1)
			delete(p.all, w)
		}
		p.mu.Unlock()
		if i >= 0 {
			w.end(whyDone)
		}
	})
}

// dropDead forgets the waiting workers that have ended.
func (p *Pool) dropDead() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.idle = slices.DeleteFunc(p.idle, func(w *worker) bool {
		if w.alive() {
			return false
		}
		w.idle.Stop()
		delete(p.all, w)
		return true
	})
}
