package netstep

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/pageworker"
	"github.com/amir-saatchi/jenab/internal/pipeline"
	"github.com/amir-saatchi/jenab/internal/store"
	"github.com/amir-saatchi/jenab/internal/web"
	"github.com/amir-saatchi/jenab/internal/webpage/webpagetest"
)

// The pages of TASK-092 end within the limits in a run, answered or failed
// with a plain error that isn't tried again, and the app's own memory stays
// level.
func TestExtractHostile(t *testing.T) {
	want := map[string]string{
		"an open b":                 "reading the page took more than 384 MiB of memory, the most one page gets, so it was stopped",
		"attributes in nested divs": "reading the page took more than 15s, the most one page gets, so it was stopped",
	}
	var a, b runtime.MemStats
	runtime.ReadMemStats(&a)
	slots := make(chan struct{}, 2) // so none waits for a worker
	t.Run("pages", func(t *testing.T) {
		for _, p := range webpagetest.Ticket() {
			t.Run(p.Name, func(t *testing.T) {
				t.Parallel()
				slots <- struct{}{}
				defer func() { <-slots }()
				e := newEnv(t)
				var asked atomic.Int64
				e.mux.HandleFunc("/hostile", func(w http.ResponseWriter, _ *http.Request) {
					asked.Add(1)
					w.Header().Set("Content-Type", "text/html")
					io.WriteString(w, p.HTML)
				})
				e.save("version: 1\nid: p\ntrigger: {manual: true}\nsteps:\n  - {id: s, use: html.extract, retry: {max: 1}, with: {url: \"" + e.at("site.test", "/hostile") + "\"}}\n")
				start := time.Now()
				_, steps := e.run()
				took := time.Since(start)
				t.Logf("%v: %s", took.Round(time.Millisecond), steps[0].Error)
				// A new worker of a test just built may take seconds to load on a busy
				// computer, before the page's own limit starts.
				if took > 25*time.Second || asked.Load() != 1 || steps[0].Attempts != 1 {
					t.Errorf("took %v in %d tries, %d requests", took, steps[0].Attempts, asked.Load())
				}
				msg := want[p.Name]
				// On a slow computer one that is read here may reach the limit.
				if msg == "" && steps[0].Status == store.RunSuccess {
					return
				}
				bad(t, steps[0], "/hostile: reading the page took more than "+strings.TrimPrefix(msg, "reading the page took more than "))
			})
		}
	})
	runtime.ReadMemStats(&b)
	if mb := (b.TotalAlloc - a.TotalAlloc) >> 20; mb > 128 { // with four projects
		t.Errorf("the app allocated %d MB for them", mb)
	}
}

// With both workers held by hostile pages, a step that waited for one until
// its timeout says so. Stop ends a run at once while its page is read, and
// then a page is read again.
func TestExtractWaitAndStop(t *testing.T) {
	e := newEnv(t)
	asked := make(chan struct{}, 1)
	for path, page := range map[string]string{"/hostile": webpagetest.Meta(700 << 10), "/next": "<title>Next</title><article>" + webpagetest.Para} {
		e.mux.HandleFunc(path, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			io.WriteString(w, page)
			if path == "/hostile" {
				asked <- struct{}{}
			}
		})
	}
	start := func(path, timeout string) id.Run {
		t.Helper()
		e.save("version: 1\nid: p\ntrigger: {manual: true}\nsteps:\n  - {id: s, use: html.extract, timeout: " + timeout + ", retry: {max: 0}, with: {url: \"" + e.at("site.test", path) + "\"}}\n")
		return e.start()
	}
	end := func(rid id.Run) store.RunStep {
		t.Helper()
		if _, err := e.r.WaitRun(e.ctx, e.pid, rid); err != nil {
			t.Fatal(err)
		}
		steps, err := e.proj.DB.RunSteps(e.ctx, rid)
		if err != nil || len(steps) != 1 {
			t.Fatal(steps, err)
		}
		return steps[0]
	}

	ctx, free := context.WithCancel(t.Context())
	defer free()
	held := make(chan error, 2)
	for range 2 {
		go func() {
			_, err := web.ExtractHTML(ctx, webpagetest.Meta(700<<10), nil)
			held <- err
		}()
	}
	time.Sleep(300 * time.Millisecond) // each has its worker, started or not
	bad(t, end(start("/next", "1s")), "the step took longer than its timeout (1s): the page waited ", " while other pages were being read")
	free()
	for range 2 {
		if err := <-held; !errors.Is(err, context.Canceled) {
			t.Errorf("a page that held a worker: %v", err)
		}
	}

	rid := start("/hostile", "1m")
	<-asked
	time.Sleep(500 * time.Millisecond) // it is being read, or its worker started
	at := time.Now()
	e.r.Stop(e.pid, rid)
	s := end(rid)
	if d := time.Since(at); d > time.Second || s.Error != "stopped by the user" {
		t.Errorf("the run ended %v after Stop: %s", d, s.Error)
	}
	good(t, end(start("/next", "1m")), "Some normal text")
}

// Which errors of a page a retry can't fix.
func TestPageErrors(t *testing.T) {
	tg := target{shown: "http://site.test/x"}
	for _, c := range []struct {
		err       error
		permanent bool
		want      string
	}{
		{&web.PageLimitError{Memory: pageworker.MemoryLimit}, true, "http://site.test/x: reading the page took more than 384 MiB of memory, the most one page gets, so it was stopped"},
		{web.ErrPageHTML, true, "http://site.test/x: " + strings.TrimPrefix(web.ErrPageHTML.Error(), "web: ")},
		{web.ErrPageRead, true, "http://site.test/x: the page can't be read"},
		{web.ErrPageLarge, true, "http://site.test/x: the page's text is larger than 32 MB"},
		{web.ErrSelectorTime, true, strings.TrimPrefix(web.ErrSelectorTime.Error(), "web: ")},
		{fmt.Errorf("%w: access is denied", web.ErrPageReader), false, "http://site.test/x: the reader of pages couldn't start: access is denied"},
		{&url.Error{Op: "Get", URL: "http://site.test/x?secret", Err: errors.New("connection refused")}, false, "the request to http://site.test/x failed: connection refused"},
	} {
		err := failed(t.Context(), tg, c.err)
		if err.Error() != c.want || pipeline.IsPermanent(err) != c.permanent {
			t.Errorf("%v: %q, permanent %v, want %q, %v", c.err, err, pipeline.IsPermanent(err), c.want, c.permanent)
		}
	}
}
