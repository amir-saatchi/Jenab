//go:build unix

package proc

import (
	"os"
	"os/exec"
	"sync"
	"time"
)

// On Linux and macOS the owner kills a worker at the deadline, and the
// worker watches its own peak memory and exits with memExit above the
// cap; one large allocation can go over it between two checks. A worker
// ends with the app: Linux sends it SIGKILL (deathSignal), and on every
// system it exits when its stdin closes, even in the middle of a query.
// This is less strict than the Job Object on Windows, and tested on
// Windows only.

// memExit is the exit code of a worker that went over its cap.
const memExit = 3

// Configure prepares cmd before it starts: it ends with the app.
func Configure(cmd *exec.Cmd) { deathSignal(cmd) }

// CheckMemory, called in the worker, exits it if its peak resident memory
// is over limit bytes. A worker calls it before each answer: one that went
// over since the last check would otherwise be ended while it works on the
// next request, which would get the blame.
func CheckMemory(limit uint64) {
	if n, ok := peak(); ok && over(n, limit) {
		os.Exit(memExit)
	}
}

// WatchMemory, called in the worker, has CheckMemory run every 20 ms.
func WatchMemory(limit uint64) {
	if limit == 0 {
		return
	}
	go func() {
		for range time.Tick(20 * time.Millisecond) {
			CheckMemory(limit)
		}
	}()
}

// Job is a started worker.
type Job struct {
	mu       sync.Mutex
	cmd      *exec.Cmd
	released bool
}

// Limit takes the started worker, which watches its own memory
// (WatchMemory).
func Limit(cmd *exec.Cmd, _ uint64) (*Job, error) { return &Job{cmd: cmd}, nil }

// LimitAlone is Limit: nothing here keeps a worker from starting a process.
func LimitAlone(cmd *exec.Cmd, memory uint64) (*Job, error) { return Limit(cmd, memory) }

// Watch has nothing to read: the worker watches its own memory.
func (l *Job) Watch(func()) {}

// Kill ends the worker.
func (l *Job) Kill() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.released {
		l.cmd.Process.Kill()
	}
}

// Release is called once the worker has exited.
func (l *Job) Release() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.released = true
}

// Peak is not measured here.
func (l *Job) Peak() uint64 { return 0 }

// MemoryHit reports whether the worker reached its cap.
func (l *Job) MemoryHit() bool {
	return l.cmd.ProcessState != nil && l.cmd.ProcessState.ExitCode() == memExit
}
