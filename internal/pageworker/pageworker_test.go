package pageworker

import (
	"context"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/webcheck"
	"github.com/amir-saatchi/jenab/internal/webpage"
	"github.com/amir-saatchi/jenab/internal/webpage/webpagetest"
)

// secret stands for a page's text, which no error may quote.
const secret = "the-page's-own-words"

// TestMain lets the test binary be its own worker, in which these pages do
// what a real one can only do by chance.
func TestMain(m *testing.M) {
	pipe := os.Stdout // a worker's answers go here
	testPage = func(page []byte) (webpage.Extract, bool) {
		cmd, ok := strings.CutPrefix(string(page), "test:")
		if !ok {
			return webpage.Extract{}, false
		}
		switch cmd {
		case "pid":
			return webpage.Extract{Text: strconv.Itoa(os.Getpid())}, true
		case "environment":
			return webpage.Extract{Text: strings.Join(os.Environ(), "\n")}, true
		case "late":
			time.Sleep(50 * time.Millisecond)
			return webpage.Extract{Text: "late"}, true
		case "hang":
			select {}
		case "panic":
			panic(secret)
		case "crash":
			fmt.Fprintln(os.Stderr, secret)
			go panic(secret) // no recover sees it
			select {}
		case "print":
			fmt.Println(secret) // not into the answers
			return webpage.Extract{Text: "printed"}, true
		case "a huge frame":
			pipe.Write([]byte{255, 255, 255, 255, 1})
			select {}
		case "a broken frame":
			pipe.Write([]byte{3, 0, 0, 0, ansRead, 200, 1})
			select {}
		case "too much text":
			return webpage.Extract{Text: strings.Repeat("x", maxAnswer+1)}, true
		case "250 MiB":
			b := make([]byte, 250<<20)
			for i := 0; i < len(b); i += 4096 {
				b[i] = 1
			}
			return webpage.Extract{Text: strconv.Itoa(len(b) >> 20)}, true
		case "a process":
			err := exec.Command(os.Args[0], "-test.run=^$").Run()
			return webpage.Extract{Text: fmt.Sprint(err)}, true
		}
		panic("unknown " + cmd)
	}
	IfWorker()
	if os.Getenv(parentEnv) != "" {
		parent()
		os.Exit(0) // never on to the tests, which would start it again
	}
	os.Exit(m.Run())
}

func newPool(t *testing.T, o Options) *Pool {
	p := New(o)
	t.Cleanup(p.Close)
	return p
}

func request(page string) webpage.Request {
	return webpage.Request{Page: []byte(page), URL: &url.URL{}, Links: true}
}

// pid is the process that reads the pool's next page.
func pid(t *testing.T, p *Pool) int {
	t.Helper()
	x, err := p.Read(t.Context(), request("test:pid"))
	if err != nil {
		t.Fatal(err)
	}
	n, _ := strconv.Atoi(x.Text)
	return n
}

// gone waits until pid has ended.
func gone(t *testing.T, pid int) {
	t.Helper()
	for end := time.Now().Add(3 * time.Second); running(pid); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(end) {
			t.Errorf("worker %d still runs", pid)
			return
		}
	}
}

// pids gives the process of each worker the test starts.
func pids(t *testing.T) <-chan int {
	c := make(chan int, 100)
	started = func(cmd *exec.Cmd) { c <- cmd.Process.Pid }
	t.Cleanup(func() { started = nil })
	return c
}

// The worker's answer is what webpage gives here, in each mode, and its
// errors come through.
func TestRead(t *testing.T) {
	p := newPool(t, Options{})
	u, _ := url.Parse("https://x.test/a/b?q=1")
	page := []byte("<title>قیمت‌ها</title><article>" + webpagetest.Para + "<p>See <a href='c'>the <b>next</b> page</a>, and <a href=https://y.test/>y</a>.</p></article>")
	sel, err := webcheck.ParseSelector("a, p > b")
	if err != nil {
		t.Fatal(err)
	}
	none, _ := webcheck.ParseSelector("h6")
	for _, r := range []webpage.Request{
		{Page: page, URL: u}, {Page: page, URL: u, Links: true}, {Page: page, URL: &url.URL{}, Links: true},
		{Page: page, URL: u, Selector: sel}, {Page: page, URL: u, Selector: none}, {URL: u},
	} {
		want, err := webpage.Read(r)
		if err != nil {
			t.Fatal(err)
		}
		got, err := p.Read(t.Context(), r)
		if err != nil || fmt.Sprintf("%#v", got) != fmt.Sprintf("%#v", want) {
			t.Errorf("%v: %#v, %v, want %#v", r.Selector, got, err, want)
		}
	}
	if _, err := p.Read(t.Context(), request(strings.Repeat("<div>", 600))); !errors.Is(err, webpage.ErrHTML) {
		t.Errorf("nested too deep: %v", err)
	}
	for _, want := range []error{webpage.ErrHTML, webcheck.ErrSelectorTime} {
		if _, err := decodeAnswer(encodeAnswer(webpage.Extract{}, want)[4:]); !errors.Is(err, want) {
			t.Errorf("%v came as %v", want, err)
		}
	}
	if _, err := p.Read(t.Context(), webpage.Request{Page: make([]byte, maxRequest), URL: u}); err == nil {
		t.Error("a page over the largest request was read")
	}
}

// Each of the ticket's pages ends within the limits, answered or refused,
// and the pool reads the next page.
func TestTicketPages(t *testing.T) {
	p := newPool(t, Options{Time: 4 * time.Second})
	pid(t, p) // a test just built may take seconds to load
	for _, h := range webpagetest.Ticket() {
		start := time.Now()
		_, err := p.Read(t.Context(), request(h.HTML))
		d := time.Since(start)
		t.Logf("%s: %v, %v", h.Name, d.Round(time.Millisecond), err)
		var le *LimitError
		if err != nil && !errors.As(err, &le) || d > 6*time.Second {
			t.Errorf("%s: %v, %v", h.Name, d, err)
		}
		switch h.Name {
		case "an open b":
			if le == nil || le.Memory != MemoryLimit {
				t.Errorf("%s: %v, want the memory limit", h.Name, err)
			}
		case "attributes in nested divs":
			if le == nil || le.Time != 4*time.Second {
				t.Errorf("%s: %v, want the time limit", h.Name, err)
			}
		}
		pid(t, p)
	}
}

// The pages that had bounds of their own end within the limits too, and
// cost the app no memory. The time limit is shorter than the app's, so this
// doesn't take minutes: what ends within it does within the longer one.
func TestProductPages(t *testing.T) {
	p := newPool(t, Options{Time: 2 * time.Second})
	var a, b runtime.MemStats
	runtime.ReadMemStats(&a)
	var wg sync.WaitGroup
	slots := make(chan struct{}, 2) // as many as there are workers
	for _, h := range webpagetest.Products() {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			start := time.Now()
			x, err := p.Read(t.Context(), request(h.HTML))
			d := time.Since(start).Round(time.Millisecond)
			t.Logf("%s (%d KB): %v, %d bytes of text, %v", h.Name, len(h.HTML)>>10, d, len(x.Text), err)
			if err != nil && !errors.As(err, new(*LimitError)) || d > 15*time.Second {
				t.Errorf("%s: %v, %v", h.Name, d, err)
			}
		})
	}
	wg.Wait()
	runtime.ReadMemStats(&b)
	if mb := (b.TotalAlloc - a.TotalAlloc) >> 20; mb > 100 { // most of it the answers
		t.Errorf("the app allocated %d MB", mb)
	}
}

// The memory limit is the one given: a page that needs 250 MiB is read
// under the app's and ends a worker that has 200.
func TestMemoryLimit(t *testing.T) {
	if x, err := newPool(t, Options{}).Read(t.Context(), request("test:250 MiB")); err != nil || x.Text != "250" {
		t.Errorf("under the app's limit: %q, %v", x.Text, err)
	}
	p := newPool(t, Options{Memory: 200 << 20})
	n := pid(t, p)
	_, err := p.Read(t.Context(), request("test:250 MiB"))
	var le *LimitError
	if !errors.As(err, &le) || le.Memory != 200<<20 {
		t.Errorf("over 200 MiB: %v", err)
	}
	gone(t, n)
}

// Stop ends the read at once and the worker with it, whether it reads, was
// just started or its process is still being made.
func TestStop(t *testing.T) {
	read := func(t *testing.T, p *Pool, after time.Duration, stopped <-chan int) {
		t.Helper()
		ctx, cancel := context.WithCancel(t.Context())
		var at time.Time
		time.AfterFunc(after, func() { at = time.Now(); cancel() })
		_, err := p.Read(ctx, request("test:hang"))
		d := time.Since(at)
		if !errors.Is(err, context.Canceled) || errors.As(err, new(*WaitError)) || d > time.Second {
			t.Errorf("%v after the stop: %v", d, err)
		}
		gone(t, <-stopped)
	}
	t.Run("while it reads", func(t *testing.T) {
		ps := pids(t)
		p := newPool(t, Options{})
		pid(t, p)
		read(t, p, 50*time.Millisecond, ps)
		pid(t, p)
	})
	t.Run("while the worker starts", func(t *testing.T) {
		ps := pids(t)
		read(t, newPool(t, Options{}), time.Millisecond, ps)
	})
	t.Run("while the process is made", func(t *testing.T) {
		ps := pids(t)
		was := executable
		executable = func() (string, error) { time.Sleep(700 * time.Millisecond); return was() }
		defer func() { executable = was }()
		p := newPool(t, Options{Workers: 1})
		read(t, p, 50*time.Millisecond, ps)
		pid(t, p) // the slot is free again
	})
	t.Run("before it", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := newPool(t, Options{}).Read(ctx, request("test:hang")); !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
	})
}

// A stop or time limit that comes while the page's answer does ends the
// worker before read returns, so that it can't end the next page's reading.
// The test holds the lock that ending a worker takes, which keeps the stop
// under way for as long as the answer needs.
func TestLateEnd(t *testing.T) {
	stopped, cancel := context.WithCancel(t.Context())
	cancel()
	for name, c := range map[string]struct {
		ctx context.Context
		o   Options
	}{
		"stop":       {stopped, Options{}},
		"time limit": {t.Context(), Options{Time: time.Millisecond}},
	} {
		t.Run(name, func(t *testing.T) {
			p := newPool(t, c.o)
			w, _, err := p.take()
			if err != nil {
				t.Fatal(err)
			}
			defer p.put(w)
			if <-w.ready; w.err != nil {
				t.Fatal(w.err)
			}
			head, err := requestHead(request("test:late"))
			if err != nil {
				t.Fatal(err)
			}
			w.mu.Lock()
			done := make(chan struct{})
			go func() {
				defer close(done)
				w.read(c.ctx, head, []byte("test:late"))
			}()
			select {
			case <-done:
				t.Error("read returned with its " + name + " still under way")
			case <-time.After(500 * time.Millisecond): // the answer is there
			}
			w.mu.Unlock()
			<-done
			if w.alive() {
				t.Error("the worker would be kept for the next page")
			}
		})
	}
}

// A worker that something else ended gives an error, never an empty page.
func TestEndedForNoReason(t *testing.T) {
	for _, y := range []why{whyStopped, whyTime, whyMemory, whyClosed, whyDone, whySlow} {
		p := newPool(t, Options{})
		w, _, err := p.take()
		if err != nil {
			t.Fatal(err)
		}
		if <-w.ready; w.err != nil {
			t.Fatal(w.err)
		}
		time.AfterFunc(20*time.Millisecond, func() { w.end(y) })
		head, _ := requestHead(request("test:hang"))
		if x, err := w.read(t.Context(), head, []byte("test:hang")); err == nil {
			t.Errorf("ended for reason %d: %+v without an error", y, x)
		}
		p.put(w)
	}
}

// With every worker held by a hostile page, the next page waits: it ends
// with its caller, saying that it waited, or is read once a worker is free.
func TestWait(t *testing.T) {
	p := newPool(t, Options{Time: 2 * time.Second})
	pid(t, p)
	var held sync.WaitGroup
	for range 2 {
		held.Go(func() {
			if _, err := p.Read(t.Context(), request("test:hang")); !errors.As(err, new(*LimitError)) {
				t.Errorf("a hostile page: %v", err)
			}
		})
	}
	for len(p.slots) < 2 {
		time.Sleep(time.Millisecond)
	}
	start := time.Now()
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	_, err := p.Read(ctx, request("test:pid"))
	var we *WaitError
	if d := time.Since(start); !errors.As(err, &we) || !errors.Is(err, context.DeadlineExceeded) || d > 1300*time.Millisecond {
		t.Errorf("a page that waited: %v, after %v", err, d)
	} else {
		s, start := strings.CutPrefix(we.Waited(), "the page waited ")
		s, end := strings.CutSuffix(s, " while other pages were being read")
		if w, err := time.ParseDuration(s); !start || !end || err != nil || w < 200*time.Millisecond || w > 1300*time.Millisecond {
			t.Errorf("%q", we.Waited())
		}
	}
	// One that waits longer than its worker's own limit is still read: the
	// limit starts when a worker takes it.
	pid(t, p)
	if d := time.Since(start); d < time.Second || d > 20*time.Second {
		t.Errorf("the next page took %v", d)
	}
	held.Wait()

	// A page that waited and then ran out of its caller's time says so too.
	held.Go(func() { p.Read(t.Context(), request("test:hang")) })
	held.Go(func() { p.Read(t.Context(), request("test:hang")) })
	for len(p.slots) < 2 {
		time.Sleep(time.Millisecond)
	}
	ctx, cancel = context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if _, err := p.Read(ctx, request("test:hang")); !errors.As(err, &we) || !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a page that waited, then was read: %v", err)
	}
	held.Wait()
}

// A worker is kept after a page that was read and replaced after anything
// else, and no error quotes the page.
func TestReplaced(t *testing.T) {
	p := newPool(t, Options{Time: time.Second})
	last := pid(t, p)
	if x, err := p.Read(t.Context(), request("test:print")); err != nil || x.Text != "printed" {
		t.Errorf("a worker that prints: %q, %v", x.Text, err)
	}
	if n := pid(t, p); n != last {
		t.Errorf("a new worker after a page that was read")
	}
	for _, c := range []struct {
		page string
		want error
	}{
		{"test:panic", ErrPage}, {"test:crash", ErrPage}, {"test:a huge frame", ErrPage}, {"test:a broken frame", ErrPage},
		{"test:too much text", ErrTooLarge}, {strings.Repeat("<div>", 600), webpage.ErrHTML}, {"test:hang", nil},
	} {
		x, err := p.Read(t.Context(), request(c.page))
		if c.want == nil && !errors.As(err, new(*LimitError)) || c.want != nil && !errors.Is(err, c.want) || x.Text != "" {
			t.Errorf("%.30s: %.50q, %v", c.page, x.Text, err)
		}
		if strings.Contains(fmt.Sprintf("%v %#v", err, err), secret) {
			t.Errorf("%.30s: the error quotes the page: %v", c.page, err)
		}
		gone(t, last)
		n := pid(t, p)
		if n == last {
			t.Errorf("%.30s: the worker was kept", c.page)
		}
		last = n
	}
}

// The worker gets nothing of the app's environment, and its stderr goes
// nowhere.
func TestEnvironment(t *testing.T) {
	t.Setenv("JENAB_TEST_API_KEY", "sk-test")
	var stderr any = "not started"
	started = func(cmd *exec.Cmd) { stderr = cmd.Stderr }
	defer func() { started = nil }()
	x, err := newPool(t, Options{}).Read(t.Context(), request("test:environment"))
	if err != nil {
		t.Fatal(err)
	}
	for l := range strings.Lines(x.Text) {
		if name, _, _ := strings.Cut(l, "="); !strings.EqualFold(name, "SYSTEMROOT") {
			t.Errorf("the worker has %s", name)
		}
	}
	if stderr != nil {
		t.Errorf("stderr goes to %v", stderr)
	}
}

// The job lets the worker start no process.
func TestNoProcess(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("only a Windows job can refuse it")
	}
	x, err := newPool(t, Options{}).Read(t.Context(), request("test:a process"))
	if err != nil || x.Text == "<nil>" {
		t.Errorf("the worker started a process: %q, %v", x.Text, err)
	}
}

// A worker that waited too long is ended, and one that was ended from
// outside is replaced without its page's caller seeing it.
func TestIdle(t *testing.T) {
	gone(t, pid(t, newPool(t, Options{Idle: 300 * time.Millisecond})))

	// With the usual idle time, the only thing that ends this one is the
	// test, through the process it was given rather than an ID, which another
	// program could have by then.
	ws := make(chan *exec.Cmd, 100)
	started = func(cmd *exec.Cmd) { ws <- cmd }
	defer func() { started = nil }()
	p := newPool(t, Options{})
	pid(t, p)
	if err := (<-ws).Process.Kill(); err != nil {
		t.Fatal(err)
	}
	pid(t, p)
	if len(ws) != 1 {
		t.Errorf("%d workers were started after the first was killed, want 1", len(ws))
	}
}

// Warm starts one worker, which the next page then uses.
func TestWarm(t *testing.T) {
	ps := pids(t)
	p := newPool(t, Options{})
	p.Warm()
	p.Warm()
	if n := pid(t, p); n != <-ps {
		t.Error("the page started a worker of its own")
	}
	p.Warm()
	if len(ps) > 0 {
		t.Error("a second worker was started")
	}
}

// Close ends the workers, with the pages they read, and no page is read
// after it.
func TestClose(t *testing.T) {
	ps := pids(t)
	p := New(Options{})
	got := make(chan error)
	go func() {
		_, err := p.Read(context.Background(), request("test:hang"))
		got <- err
	}()
	n := <-ps
	time.Sleep(50 * time.Millisecond)
	p.Close()
	if running(n) {
		t.Error("a worker still runs after Close")
	}
	if err := <-got; !errors.Is(err, ErrClosed) {
		t.Errorf("a page during Close: %v", err)
	}
	p.Warm()
	if _, err := p.Read(t.Context(), request("test:pid")); !errors.Is(err, ErrClosed) || len(ps) > 0 {
		t.Errorf("a page after Close: %v", err)
	}
}

// A program that never called IfWorker reads no page, rather than in its
// own process.
func TestDisabled(t *testing.T) {
	enabled.Store(false)
	defer enabled.Store(true)
	p := newPool(t, Options{})
	p.Warm()
	if _, err := p.Read(t.Context(), request("<p>x")); !errors.Is(err, errDisabled) || len(p.all) > 0 {
		t.Error(err)
	}
}

// An executable that can't be run is an error without its path.
func TestNoStart(t *testing.T) {
	was := executable
	defer func() { executable = was }()
	executable = func() (string, error) { return filepath.Join(t.TempDir(), "a-name", "none.exe"), nil }
	p := newPool(t, Options{})
	if _, err := p.Read(t.Context(), request("<p>x")); err == nil || strings.Contains(err.Error(), "a-name") {
		t.Error(err)
	}
	executable = was
	pid(t, p)
}

const parentEnv = "JENAB_TEST_PAGE_PARENT"

// parent is an app that is killed while a worker reads a page.
func parent() {
	started = func(cmd *exec.Cmd) { fmt.Println(cmd.Process.Pid) }
	New(Options{}).Read(context.Background(), request("test:hang"))
}

// A worker ends with the app, however it ends.
func TestEndsWithTheApp(t *testing.T) {
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), parentEnv+"=1")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { // however the test ends
		cmd.Process.Kill()
		cmd.Wait()
	})
	var n int
	if _, err := fmt.Fscan(out, &n); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond) // it reads its page
	if !running(n) {
		t.Error("the worker ended before its app")
	}
	cmd.Process.Kill()
	cmd.Wait()
	gone(t, n)
}

// What a worker might send is an answer or an error, never a panic, and
// takes little more memory than it is long.
func FuzzDecodeAnswer(f *testing.F) {
	f.Add(encodeAnswer(webpage.Extract{Title: "t", Text: "x", Matches: 2, Links: []webpage.Link{{Text: "a", URL: "https://x.test/"}}}, nil)[4:])
	f.Add([]byte{ansRead, 1, 'a', 255, 255, 255, 255, 255, 255, 255, 255, 1})
	f.Add([]byte{ansFailed})
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, b []byte) {
		x, err := decodeAnswer(b)
		if err == nil && len(x.Title)+len(x.Text) > len(b) {
			t.Error("more text than was sent")
		}
	})
}

// The parsing code and the worker's own open no connection, file or
// database: they import nothing that does. The readability library imports
// net/http, for a function that isn't called here (its use is checked too).
func TestImports(t *testing.T) {
	outside := []string{"codeberg.org/readeck/go-readability/v2", "github.com/JohannesKaufmann/html-to-markdown/v2/converter",
		"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/base", "github.com/JohannesKaufmann/html-to-markdown/v2/plugin/commonmark",
		"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/table", "golang.org/x/net/html", "golang.org/x/net/html/atom",
		"golang.org/x/text/unicode/norm"}
	own := []string{"internal/webcheck", "internal/webpage", "internal/proc"}
	files, err := filepath.Glob("../webpage/*.go")
	if err != nil || len(files) == 0 {
		t.Fatal(files, err)
	}
	for _, n := range append(files, "serve.go", "proto.go") {
		if strings.HasSuffix(n, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), n, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, im := range f.Imports {
			path, _ := strconv.Unquote(im.Path.Value)
			ours, isOurs := strings.CutPrefix(path, "github.com/amir-saatchi/jenab/")
			switch {
			case isOurs && slices.Contains(own, ours), slices.Contains(outside, path), path == "net/url":
			case path == "os" && n == "serve.go": // its pipes and its exit
			case isOurs, strings.Contains(path, "."), path == "os", strings.HasPrefix(path, "os/"), path == "net", strings.HasPrefix(path, "net/"),
				path == "syscall", path == "plugin", strings.HasPrefix(path, "database/"):
				t.Errorf("%s imports %s", n, path)
			}
		}
		src, err := os.ReadFile(n)
		if err != nil {
			t.Fatal(err)
		}
		for _, call := range []string{"readability.FromURL", "os.Open", "os.Create", "os.ReadFile", "os.WriteFile", "os.Getenv"} {
			if strings.Contains(string(src), call) {
				t.Errorf("%s calls %s", n, call)
			}
		}
	}
}
