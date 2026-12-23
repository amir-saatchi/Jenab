package pageworker

import (
	"bufio"
	"errors"
	"io"
	"os"
	"runtime/debug"
	"strconv"
	"sync/atomic"

	"github.com/amir-saatchi/jenab/internal/proc"
	"github.com/amir-saatchi/jenab/internal/webpage"
)

// Flag is the first argument of a worker process; the second is its memory
// limit in bytes and the third the soft one.
const Flag = "--page-worker"

// enabled is set once IfWorker has returned: this program can be started
// as a worker. In one that never called it, such as another package's
// tests, reading a page is an error: it is never read in the app instead.
var enabled atomic.Bool

// IfWorker makes this process a worker, if the pool started it as one, and
// exits when the pool is done with it. Call it first in main, before
// anything else starts, and in TestMain of a package whose tests read web
// pages.
func IfWorker() {
	if len(os.Args) != 4 || os.Args[1] != Flag {
		enabled.Store(true)
		return
	}
	limit, err := strconv.ParseUint(os.Args[2], 10, 64)
	soft, err2 := strconv.ParseInt(os.Args[3], 10, 64)
	if err != nil || err2 != nil {
		os.Exit(1)
	}
	proc.WatchMemory(limit)
	debug.SetMemoryLimit(soft)
	out := os.Stdout
	os.Stdout = os.Stderr // the Markdown converter may print a warning
	os.Exit(serve(limit, os.Stdin, out))
}

// testPage, set by the tests, may answer for a page in the worker; it
// returns false to have the page read.
var testPage func(page []byte) (webpage.Extract, bool)

// serve reads pages from in until it closes: the pool is done with the
// worker, or the app has ended. It opens nothing. limit is its memory limit.
func serve(limit uint64, in io.Reader, out io.Writer) int {
	if _, err := out.Write([]byte{1, 0, 0, 0, ansReady}); err != nil {
		return 1
	}
	reqs := make(chan []byte)
	go func() {
		r := bufio.NewReader(in)
		for {
			b, err := readFrame(r, maxRequest)
			if err != nil {
				// The pool closed the pipe, or the app ended: stop at once,
				// even in the middle of a page.
				if errors.Is(err, io.EOF) {
					os.Exit(0)
				}
				os.Exit(1)
			}
			reqs <- b
		}
	}()
	for {
		if !answer(limit, <-reqs, out) {
			return 1
		}
		// The next page starts without this one's garbage.
		debug.FreeOSMemory()
	}
}

// answer reads one page and writes the answer.
func answer(limit uint64, b []byte, out io.Writer) bool {
	req, err := decodeRequest(b)
	var x webpage.Extract
	if err == nil {
		x, err = read(req)
	}
	a := encodeAnswer(x, err)
	proc.CheckMemory(limit) // the answer took memory, too
	_, err = out.Write(a)
	return err == nil
}

// read is webpage.Read with a panic made an error. What it says isn't
// kept, since it may quote the page.
func read(r webpage.Request) (x webpage.Extract, err error) {
	defer func() {
		if recover() != nil {
			x, err = webpage.Extract{}, ErrPage
		}
	}()
	if testPage != nil {
		if x, ok := testPage(r.Page); ok {
			return x, nil
		}
	}
	return webpage.Read(r)
}
