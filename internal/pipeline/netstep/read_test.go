package netstep

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/store"
	"github.com/amir-saatchi/jenab/internal/tool"
	"github.com/amir-saatchi/jenab/internal/view"
	"github.com/amir-saatchi/jenab/internal/web"
)

// rss is a feed named title with an item for each of items, the first the
// newest: an hour old, then a day older each.
func rss(title string, items ...string) string {
	var b strings.Builder
	fmt.Fprintf(&b, `<rss version="2.0"><channel><title>%s</title>`, title)
	for i, it := range items {
		at := time.Now().Add(-time.Hour - time.Duration(i)*24*time.Hour).UTC().Format(time.RFC1123Z)
		fmt.Fprintf(&b, `<item><title>%s</title><link>https://news.example.com/%s</link><description>About %s</description><pubDate>%s</pubDate></item>`, it, it, it, at)
	}
	return b.String() + `</channel></rss>`
}

func TestFeedRead(t *testing.T) {
	e := newEnv(t)
	e.serve("/a", "application/rss+xml", rss("Feed A", "bitcoin", "rain", "bitcoin-old"))
	e.serve("/b", "application/rss+xml", rss("Feed B", "ether", "bitcoin-b"))
	e.serve("/page", "text/html", "<html><body>hi</body></html>")
	a, b := e.at("site.test", "/a"), e.at("feeds.test", "/b")
	s := e.step("feed.read", `{urls: ["`+a+`", "`+b+`"], match: [bitcoin], since: 2d}`)
	good(t, s, `"feed":"Feed A"`, `"feed":"Feed B"`, `"summary":"About bitcoin"`, `"url":"https://news.example.com/bitcoin"`, `"published":"20`)
	if i, j := strings.Index(s.Preview, `"title":"bitcoin"`), strings.Index(s.Preview, `"title":"bitcoin-b"`); i < 0 || j < i {
		t.Errorf("not the newest first: %s", s.Preview)
	}
	if strings.Contains(s.Preview, "rain") || strings.Contains(s.Preview, "bitcoin-old") {
		t.Errorf("match and since: %s", s.Preview)
	}
	s = e.step("feed.read", `{urls: ["`+a+`", "`+b+`"], since: 1m, limit: 3}`)
	good(t, s)
	if n := strings.Count(s.Preview, `"title"`); n != 3 {
		t.Errorf("%d items, want 3: %s", n, s.Preview)
	}

	// One feed that fails fails the step and is named.
	bad(t, e.step("feed.read", `{urls: ["`+a+`", "`+e.at("site.test", "/page")+`"]}`), "/page isn't an RSS or Atom feed")
	bad(t, e.step("feed.read", `{urls: ["`+e.at("site.test", "/none")+`", "`+e.at("site.test", "/page")+`"]}`), "and 1 more of the 2 feeds failed")
}

// The feeds of a step are read a few at a time, and Stop ends them all.
func TestFeedReadAtOnceAndStop(t *testing.T) {
	e := newEnv(t)
	var now, most, all atomic.Int64
	hold := make(chan struct{})
	e.mux.HandleFunc("/slow/", func(w http.ResponseWriter, r *http.Request) {
		n := now.Add(1)
		defer now.Add(-1)
		for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
		}
		if all.Add(1); n == feedsAtOnce {
			select {
			case hold <- struct{}{}:
			default:
			}
		}
		<-r.Context().Done()
	})
	var urls []string
	for i := range 10 {
		urls = append(urls, `"`+e.at("site.test", fmt.Sprintf("/slow/%d", i))+`"`)
	}
	e.save("version: 1\nid: p\ntrigger: {manual: true}\nsteps:\n  - {id: s, use: feed.read, with: {urls: [" + strings.Join(urls, ", ") + "]}}\n")
	rid := e.start()
	select {
	case <-hold:
	case <-time.After(20 * time.Second):
		t.Fatal("the feeds weren't read at the same time")
	}
	at := time.Now()
	e.r.Stop(e.pid, rid)
	if _, err := e.r.WaitRun(e.ctx, e.pid, rid); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(at); d > 10*time.Second || most.Load() != feedsAtOnce || all.Load() != feedsAtOnce {
		t.Errorf("stopped after %s; %d at once, %d in all, want %d", d, most.Load(), all.Load(), feedsAtOnce)
	}
}

func TestSinceTime(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	for s, want := range map[string]time.Time{
		"24h": now.Add(-24 * time.Hour), "7d": now.AddDate(0, 0, -7), "2w": now.AddDate(0, 0, -14),
		"3m": now.AddDate(0, -3, 0), "1y": now.AddDate(-1, 0, 0), "": now.AddDate(0, 0, -7), "all": {},
	} {
		if got, err := web.ParseSpan(s, now); err != nil || !got.Equal(want) {
			t.Errorf("%q: %v %v, want %v", s, got, err, want)
		}
	}
	for _, s := range []string{"0d", "3 months", "x", "-1d", "99999y", "8760h", "4000d"} {
		if got, err := web.ParseSpan(s, now); err == nil {
			t.Errorf("%q: %v", s, got)
		}
	}
}

const page = `<!doctype html><html><head><title>Prices today | Example</title></head><body><nav><a href="/home">Home</a></nav>
<article><h1>Prices today</h1>
<p>Bitcoin rose to a new high today, traders said, after a quiet week in which prices had moved little in either direction.</p>
<p>Analysts named three reasons, among them the <a href="/fed">decision of the central bank</a>, and warned that the gains might not last for long.</p>
<p>Other coins followed with smaller gains, and the volume traded on the large exchanges was the highest since the spring of last year.</p>
</article><table class="p"><tr><td class="c">BTC</td><td>91000</td></tr><tr><td class="c">ETH</td><td>3100</td></tr></table></body></html>`

func TestExtract(t *testing.T) {
	e := newEnv(t)
	e.serve("/page", "text/html; charset=utf-8", page)
	url := e.at("site.test", "/page")
	good(t, e.step("html.extract", `{url: "`+url+`"}`), `"status":"ok"`, "Bitcoin rose", `"url":"`+e.at("site.test", "/fed")+`"`, `"title":"Prices today`)
	s := e.step("html.extract", `{url: "`+url+`", mode: selector, selector: "td.c"}`)
	good(t, s, `"status":"ok"`, "BTC", "ETH")
	if strings.Contains(s.Preview, "91000") {
		t.Errorf("more than the matches: %s", s.Preview)
	}
	good(t, e.step("html.extract", `{url: "`+url+`", mode: selector, selector: "td.none"}`), `"status":"no_match"`)
	e.serve("/js", "text/html", `<html><head><title>App</title></head><body><div id="root"></div><script src="/app.js"></script></body></html>`)
	good(t, e.step("html.extract", `{url: "`+e.at("site.test", "/js")+`"}`), `"status":"needs_javascript"`)
	e.serve("/pdf", "application/pdf", pdf)
	bad(t, e.step("html.extract", `{url: "`+e.at("site.test", "/pdf")+`"}`), "isn't a web page")

	// HTML that an earlier step got.
	e.save(`version: 1
id: p
trigger: {manual: true}
steps:
  - {id: get, use: http.get, with: {url: "` + url + `"}}
  - {id: s, use: html.extract, with: {html: "${{ steps.get.body }}", mode: selector, selector: "article a[href]"}}
`)
	row, steps := e.run()
	if row.Status != store.RunSuccess || !strings.Contains(steps[1].Preview, "decision of the central bank") {
		t.Errorf("run %+v, %+v", row, steps)
	}
}

// A bad selector is refused when the pipeline is checked, with its place;
// so is one the matcher doesn't take.
func TestSelectorCheckedAtSave(t *testing.T) {
	e := newEnv(t)
	for _, sel := range []string{"td[", "a >", "p:nope", ""} {
		v := view.ForProject(e.proj.DB)
		v.Steps = e.cat
		_, res, err := v.Pipeline(e.ctx, []byte("version: 1\nid: p\ntrigger: {manual: true}\nsteps:\n  - {id: s, use: html.extract, with: {url: \""+e.at("site.test", "/x")+"\", mode: selector, selector: \""+sel+"\"}}\n"))
		if err != nil || res.OK() || !strings.Contains(res.String(), "selector") {
			t.Errorf("%q: %v %s", sel, err, res)
		}
	}
}

// web.search asks for no host approval. A SearXNG on this computer or the
// local network is reached only as an exception (6.7), and its error
// shows nothing of its URL but the host.
func TestSearch(t *testing.T) {
	var base string
	search := tool.Search{Kind: func() string { return web.ProviderSearXNG }, Provider: func(context.Context) (*web.Provider, error) {
		return &web.Provider{Kind: web.ProviderSearXNG, URL: base}, nil
	}}
	e := newEnvWith(t, web.Sources{HN: "http://site.test:PORT/hn"}, search)
	view.SetSearchProvider(func() bool { return true })
	t.Cleanup(func() { view.SetSearchProvider(nil) })
	base = e.at("lan-search.test", "/path-secret/")
	e.res.names["lan-search.test"] = "127.0.0.1"
	e.mux.HandleFunc("/path-secret/", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"results": [{"title": "Found", "url": "https://a.example/1", "content": "a snippet"}]}`)
	})
	s := e.step("web.search", `{query: btc}`)
	bad(t, s, "lan-search.test", "private-network exceptions")
	if strings.Contains(s.Error, "path-secret") {
		t.Errorf("the error holds the provider's URL: %s", s.Error)
	}
	e.except("lan-search.test")
	good(t, e.step("web.search", `{query: btc}`), `"title":"Found"`, `"url":"https://a.example/1"`, `"snippet":"a snippet"`, `"published":null`)

	// A keyless source, without any approval for its host.
	e.except("site.test")
	e.mux.HandleFunc("/hn/", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"hits": [{"title": "On HN", "url": "https://b.example/2", "objectID": "7", "created_at": "2026-12-20T10:00:00Z"}]}`)
	})
	if err := e.proj.DB.RecordApproval(e.ctx, store.Approval{ID: "x", Kind: "host", Target: "site.test", Answer: "deny", Source: "user"}); err != nil {
		t.Fatal(err)
	}
	good(t, e.step("web.search", `{query: btc, source: hn}`), `"title":"On HN"`, `"published":"2026-12-20T10:00:00Z"`)
}

// Without a provider, source web is refused at the check and names the
// sources that work, and nothing about a key (6.5).
func TestSearchNeedsAProvider(t *testing.T) {
	e := newEnv(t)
	check := func(with string) string {
		v := view.ForProject(e.proj.DB)
		v.Steps = e.cat
		_, res, err := v.Pipeline(e.ctx, []byte("version: 1\nid: p\ntrigger: {manual: true}\nsteps:\n  - {id: s, use: web.search, with: "+with+"}\n"))
		if err != nil {
			t.Fatal(err)
		}
		if res.OK() {
			return ""
		}
		return res.String()
	}
	has := false
	view.SetSearchProvider(func() bool { return has })
	t.Cleanup(func() { view.SetSearchProvider(nil) })
	for _, with := range []string{"{query: x}", "{query: x, source: web}"} {
		msg := check(with)
		if !strings.Contains(msg, "wikipedia") || !strings.Contains(msg, "hn") || strings.Contains(strings.ToLower(msg), "key") {
			t.Errorf("%s: %q", with, msg)
		}
	}
	if msg := check("{query: x, source: hn}"); msg != "" {
		t.Errorf("hn: %s", msg)
	}
	has = true
	if msg := check("{query: x}"); msg != "" {
		t.Errorf("with a provider: %s", msg)
	}
}
