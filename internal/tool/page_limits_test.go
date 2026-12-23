package tool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/web"
	"github.com/amir-saatchi/jenab/internal/webpage/webpagetest"
)

// hostileServer serves pages by their number, as site.test.
func hostileServer(t *testing.T, env *Env, pages ...string) (d Deps, at func(i int) string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var i int
		fmt.Sscanf(r.URL.Path, "/%d", &i)
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, pages[i])
	}))
	t.Cleanup(srv.Close)
	env.PrivateHosts = func(h string) bool { return h == "site.test" }
	c := web.NewClient(web.Options{Resolver: resolver{"site.test": "127.0.0.1"}})
	port := srv.URL[strings.LastIndexByte(srv.URL, ':')+1:]
	return Deps{Web: c}, func(i int) string { return fmt.Sprintf("http://site.test:%s/%d", port, i) }
}

// The pages of TASK-092 end within the limits in a chat, answered or with
// a plain error, and the app's own memory stays level.
func TestFetchPageHostile(t *testing.T) {
	env := testEnv(t)
	var pages []string
	ticket := webpagetest.Ticket()
	for _, p := range ticket {
		pages = append(pages, p.HTML)
	}
	d, at := hostileServer(t, env, pages...)
	want := map[string]string{
		"an open b":                 "reading the page took more than 384 MiB of memory, the most one page gets, so it was stopped",
		"attributes in nested divs": "reading the page took more than 15s, the most one page gets, so it was stopped",
	}
	var a, b runtime.MemStats
	runtime.ReadMemStats(&a)
	var wg sync.WaitGroup
	slots := make(chan struct{}, 2) // so none waits for a worker
	for i, p := range ticket {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			start := time.Now()
			r, err := callWith(t, d, env, "fetch_page", `{"url": "`+at(i)+`"}`)
			took := time.Since(start)
			t.Logf("%s: %v, %v", p.Name, took.Round(time.Millisecond), err)
			// A new worker of a test just built may take seconds to load on a busy
			// computer, before the page's own limit starts.
			if took > 25*time.Second {
				t.Errorf("%s: took %v", p.Name, took)
			}
			var te *Error
			switch msg := want[p.Name]; {
			// On a slow computer one that is read here may reach the limit.
			case err != nil && msg == "" && errors.As(err, new(*web.PageLimitError)):
			case msg == "" && (err != nil || !strings.Contains(r.Text, "Some normal text") && !strings.Contains(r.Text, "some words, here")):
				t.Errorf("%s: %.200s, %v", p.Name, r.Text, err)
			case msg != "" && (!errors.As(err, &te) || te.Msg != "could not fetch "+at(i)+": "+msg):
				t.Errorf("%s: %v, want %q", p.Name, err, msg)
			}
		})
	}
	wg.Wait()
	runtime.ReadMemStats(&b)
	if mb := (b.TotalAlloc - a.TotalAlloc) >> 20; mb > 64 {
		t.Errorf("the app allocated %d MB for them", mb)
	}
}

// With both workers held by hostile pages, a fetch_page runs into its own
// time limit and says why. Stop ends one at once while its page is read, and
// then a page is read again.
func TestFetchPageWaits(t *testing.T) {
	env := testEnv(t)
	slow := webpagetest.Meta(700 << 10)
	d, at := hostileServer(t, env, slow, "<title>Next</title><article>"+webpagetest.Para)
	fetch := func(ctx context.Context, tl Tool, i int) (Result, error) {
		return Run(ctx, tl, Call{Args: json.RawMessage(`{"url": "` + at(i) + `"}`), Env: env})
	}
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	held := make(chan error, 2)
	for range 2 {
		go func() {
			_, err := web.ExtractHTML(ctx, slow, nil)
			held <- err
		}()
	}
	time.Sleep(300 * time.Millisecond) // each has its worker, started or not
	short := newFetchPage(d.Web).(*fetchPage)
	short.spec.Timeout = time.Second
	_, err := fetch(t.Context(), short, 1)
	var te *Error
	if !errors.As(err, &te) || !strings.HasPrefix(te.Msg, "fetch_page timed out after 1s: the page waited ") || !strings.HasSuffix(te.Msg, " while other pages were being read") {
		t.Errorf("a page that waited: %v", err)
	}
	stop()
	for range 2 {
		if err := <-held; !errors.Is(err, context.Canceled) {
			t.Errorf("a page that held a worker: %v", err)
		}
	}

	ctx, stop = context.WithCancel(t.Context())
	defer stop()
	var stopped time.Time
	time.AfterFunc(700*time.Millisecond, func() { stopped = time.Now(); stop() })
	_, err = fetch(ctx, newFetchPage(d.Web), 0)
	if took := time.Since(stopped); !errors.Is(err, context.Canceled) || took > time.Second {
		t.Errorf("%v after Stop: %v", took, err)
	}
	if r, err := fetch(t.Context(), newFetchPage(d.Web), 1); err != nil || !strings.Contains(r.Text, "Some normal text") {
		t.Errorf("the next page: %.100s, %v", r.Text, err)
	}
}
