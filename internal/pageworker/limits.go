package pageworker

import (
	"errors"
	"fmt"
	"time"
)

// The limits of one page, for every page the app reads.
//
// Measured on Windows (TASK-092): the largest real page tried, 5 MB of the
// HTML standard, commits 183 MiB in a new worker, and the slowest, a Hacker
// News thread of 3.3 MB, takes 1.1 s. Pages of 5 MB made to be large reach
// 226–283 MiB as a table and up to 389 MiB as empty elements without the
// soft limit. An idle worker commits about 62 MiB.
const (
	// MemoryLimit caps a worker's committed memory: past it the worker is
	// ended.
	MemoryLimit = 384 << 20
	// softMemory is where the worker's garbage collector starts to work
	// against the growth, so garbage alone doesn't reach the cap.
	softMemory = 320 << 20
	// TimeLimit is how long a worker may take for a page, from when it has
	// it: a wait for a free worker, or for a new one to start, doesn't count.
	TimeLimit = 15 * time.Second
)

const (
	// workers is how many pages are read at once, in the whole app.
	workers = 2
	// idleTime is how long a worker waits for its next page before it is
	// stopped.
	idleTime = 3 * time.Minute
	// startTimeout bounds a worker's start, which takes 0.1 s, but took 4 s
	// with a newly built program while the disk and the virus scanner were
	// busy.
	startTimeout = 30 * time.Second
)

// LimitError is a page that reached a limit. It would again.
type LimitError struct {
	Time   time.Duration // the time limit, when that was it
	Memory uint64        // the memory limit in bytes, when that was it
}

func (e *LimitError) Error() string {
	if e.Memory > 0 {
		return fmt.Sprintf("web: reading the page took more than %d MiB of memory, the most one page gets, so it was stopped", e.Memory>>20)
	}
	return fmt.Sprintf("web: reading the page took more than %v, the most one page gets, so it was stopped", e.Time)
}

// WaitError is a page whose caller stopped, or ran out of time, after it
// had to wait for a worker because other pages were being read. Err is the
// context's error.
type WaitError struct {
	For time.Duration
	Err error
}

func (e *WaitError) Error() string { return "web: " + e.Waited() + ": " + e.Err.Error() }

// Waited says so for the error of a tool's or a step's time limit.
func (e *WaitError) Waited() string {
	return fmt.Sprintf("the page waited %v while other pages were being read", e.For.Round(100*time.Millisecond))
}

func (e *WaitError) Unwrap() error { return e.Err }

var (
	// ErrPage is a page whose reading failed, or ended its worker. It says
	// nothing about how, since what the libraries say may hold the page's
	// text.
	ErrPage = errors.New("web: the page can't be read")
	// ErrTooLarge is a page whose text and links are over maxAnswer.
	ErrTooLarge = fmt.Errorf("web: the page's text is larger than %d MB", maxAnswer>>20)
	// ErrClosed is a page on a closed pool, or one the closing stopped.
	ErrClosed = errors.New("web: the app is closing")
	// ErrStart is a worker that couldn't be started, which says nothing of
	// the page.
	ErrStart = errors.New("web: the reader of pages couldn't start")

	errDisabled  = errors.New("pageworker: this program can't read pages: call IfWorker first in main, or in TestMain")
	errSlowStart = fmt.Errorf("it took more than %v", startTimeout)
)
