package pageworker

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"strconv"
	"sync"
	"time"

	"github.com/amir-saatchi/jenab/internal/proc"
	"github.com/amir-saatchi/jenab/internal/webpage"
)

// executable is the worker's program: this one, which must call IfWorker
// first in main or TestMain.
var executable = os.Executable

// started, when set, gets each worker's process as soon as it runs; for
// tests.
var started func(*exec.Cmd)

// Why a worker was ended.
type why int

const (
	whyNone    why = iota
	whyStopped     // its caller stopped
	whyTime
	whyMemory
	whyClosed
	whyDone // idle too long, or not to be used again
	whySlow // it didn't start in time
)

// worker is one worker process, from before it runs until it has exited.
type worker struct {
	o      Options
	ready  chan struct{} // closed once it waits for a page, or has failed to start: err
	err    error
	exited chan struct{} // closed when no process is left of it
	in     io.WriteCloser
	out    *bufio.Reader

	mu  sync.Mutex
	why why       // the first reason it was ended
	job *proc.Job // nil until the process runs
	cmd *exec.Cmd

	idle *time.Timer // while it waits for a page; guarded by the pool's mu
}

// newWorker starts a worker in the background.
func newWorker(o Options) *worker {
	w := &worker{o: o, ready: make(chan struct{}), exited: make(chan struct{})}
	go func() {
		defer close(w.ready)
		if err := w.start(); err != nil {
			// Without the program's path, which may name the user.
			if pe := new(fs.PathError); errors.As(err, &pe) {
				err = pe.Err
			}
			w.err = fmt.Errorf("%w: %w", ErrStart, err)
			w.end(whyDone)
		}
	}()
	return w
}

// start runs the process and waits until it is ready. It closes exited if
// there is no process, and otherwise has that done once it ends.
func (w *worker) start() error {
	none := func(err error) error {
		close(w.exited)
		return err
	}
	exe, err := executable()
	if err != nil {
		return none(err)
	}
	cmd := exec.Command(exe, Flag, strconv.FormatUint(w.o.Memory, 10), strconv.FormatInt(w.o.Soft, 10))
	proc.Configure(cmd)
	// The worker needs nothing of the app's environment, which may hold
	// keys. os/exec adds SYSTEMROOT on Windows. Its stderr goes nowhere: a
	// crash may print the page's text.
	cmd.Env = []string{}
	if w.in, err = cmd.StdinPipe(); err != nil {
		return none(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return none(err)
	}
	if err := cmd.Start(); err != nil {
		return none(err)
	}
	if started != nil {
		started(cmd)
	}
	w.out = bufio.NewReaderSize(out, 64<<10)
	// Before its first page, which comes after this, the worker only says
	// that it is ready.
	job, err := proc.LimitAlone(cmd, w.o.Memory)
	if err != nil {
		cmd.Process.Kill()
		cmd.Wait()
		return none(err)
	}
	go job.Watch(func() { w.end(whyMemory) })
	go func() {
		cmd.Wait()
		job.Release()
		close(w.exited)
	}()
	w.mu.Lock()
	w.job, w.cmd = job, cmd
	ended := w.why != whyNone
	w.mu.Unlock()
	if ended { // while the process was being made
		job.Kill()
	}
	slow := time.AfterFunc(startTimeout, func() { w.end(whySlow) })
	b, err := readFrame(w.out, 1)
	switch {
	case !slow.Stop():
		w.end(whySlow) // it may be ready, and slow's own call still to come
		return errSlowStart
	case err != nil:
		return err
	case len(b) != 1 || b[0] != ansReady:
		return errBroken
	}
	return nil
}

// end ends the worker at once; the first reason given is kept. One whose
// process is still being made ends as soon as it is there.
func (w *worker) end(y why) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.why == whyNone {
		w.why = y
	}
	if w.job != nil {
		w.job.Kill()
	}
}

func (w *worker) reason() why {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.why
}

// alive reports whether the worker can take a page, or will once it has
// started.
func (w *worker) alive() bool {
	select {
	case <-w.exited:
		return false
	default:
		return w.reason() == whyNone
	}
}

// noAnswer is a worker that ended on its own before it gave any answer.
type noAnswer struct{ error }

func (e noAnswer) Unwrap() error { return e.error }

// read gives the worker a page and waits for the answer. ctx ending, or the
// time limit, ends the worker, and so does any answer but a page that was
// read. No end that this page caused comes after read returns: the worker may
// be reading another one by then.
func (w *worker) read(ctx context.Context, head, page []byte) (webpage.Extract, error) {
	stop := context.AfterFunc(ctx, func() { w.end(whyStopped) })
	defer func() {
		if !stop() { // its call may still be to come
			w.end(whyStopped)
		}
	}()
	<-w.ready
	if w.err != nil {
		switch y := w.reason(); {
		case y == whyClosed:
			return webpage.Extract{}, ErrClosed
		case ctx.Err() != nil:
			return webpage.Extract{}, ctx.Err()
		}
		return webpage.Extract{}, noAnswer{w.err}
	}
	limit := time.AfterFunc(w.o.Time, func() { w.end(whyTime) })
	defer func() {
		if !limit.Stop() {
			w.end(whyTime)
		}
	}()
	_, err := w.in.Write(head)
	if err == nil {
		_, err = w.in.Write(page)
	}
	var b []byte
	if err == nil {
		b, err = readFrame(w.out, maxAnswer)
	}
	if err == nil {
		x, err := decodeAnswer(b)
		if err != nil {
			w.end(whyDone)
			if errors.Is(err, errBroken) {
				err = ErrPage
			}
		}
		return x, err
	}
	broken := errors.Is(err, errBroken)
	w.end(whyDone)
	<-w.exited // now the job has told whether it reached the memory limit
	switch y := w.reason(); {
	case y == whyMemory || w.job.MemoryHit():
		return webpage.Extract{}, &LimitError{Memory: w.o.Memory}
	case y == whyTime:
		return webpage.Extract{}, &LimitError{Time: w.o.Time}
	case y == whyClosed:
		return webpage.Extract{}, ErrClosed
	case y == whyStopped && ctx.Err() != nil:
		return webpage.Extract{}, ctx.Err()
	case broken:
		return webpage.Extract{}, ErrPage
	}
	return webpage.Extract{}, noAnswer{ErrPage}
}
