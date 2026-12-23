package netstep

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/amir-saatchi/jenab/internal/pipeline"
	"github.com/amir-saatchi/jenab/internal/store"
	"github.com/amir-saatchi/jenab/internal/tool"
	"github.com/amir-saatchi/jenab/internal/view"
	"github.com/amir-saatchi/jenab/internal/web"
)

// tooBig serves a body of unit over web.MaxBody at path, and counts the
// requests.
func (e *env) tooBig(path, ct, head, unit string) *atomic.Int64 {
	var n atomic.Int64
	e.mux.HandleFunc(path, func(w http.ResponseWriter, _ *http.Request) {
		n.Add(1)
		w.Header().Set("Content-Type", ct)
		io.WriteString(w, head+strings.Repeat(unit, web.MaxBody/len(unit)+1000))
	})
	return &n
}

// An answer over 5 MB fails each step that reads one whole, says so, and
// isn't asked for again: it would be the same (review round 1, B2).
func TestLargeAnswersAreNotRetried(t *testing.T) {
	var base string
	search := tool.Search{Kind: func() string { return web.ProviderSearXNG }, Provider: func(context.Context) (*web.Provider, error) {
		return &web.Provider{Kind: web.ProviderSearXNG, URL: base}, nil
	}}
	e := newEnvWith(t, web.Sources{}, search)
	base = e.at("site.test", "/searx/")
	view.SetSearchProvider(func() bool { return true })
	t.Cleanup(func() { view.SetSearchProvider(nil) })
	for _, c := range []struct {
		use, with, want string
		n               *atomic.Int64
	}{
		{"feed.read", `{urls: ["` + e.at("site.test", "/feed") + `"]}`, "/feed is larger than 5 MB", e.tooBig("/feed", "application/rss+xml", "<rss><channel>", "<item/>")},
		{"html.extract", `{url: "` + e.at("site.test", "/page") + `"}`, "/page is larger than 5 MB", e.tooBig("/page", "text/html", "<html><body>", "<p>x</p>")},
		{"http.get", `{url: "` + e.at("site.test", "/get") + `"}`, "/get is larger than 5 MB", e.tooBig("/get", "text/plain", "", "x")},
		{"web.search", `{query: x}`, "answer is larger than 5 MB", e.tooBig("/searx/", "application/json", `{"results": [`, "    ")},
	} {
		e.save("version: 1\nid: p\ntrigger: {manual: true}\nsteps:\n  - id: s\n    use: " + c.use + "\n    retry: {max: 2, backoff: 1s}\n    with: " + c.with + "\n")
		_, steps := e.run()
		bad(t, steps[0], c.want)
		if strings.Contains(steps[0].Error, "redirect") || c.n.Load() != 1 || steps[0].Attempts != 1 {
			t.Errorf("%s: %d requests, %d attempts: %s", c.use, c.n.Load(), steps[0].Attempts, steps[0].Error)
		}
	}
	// HTML from an earlier step: 3 MB in windows-1252 are 6 MB as text.
	e.save(`version: 1
id: p
trigger: {manual: true}
steps:
  - {id: get, use: http.get, with: {url: "` + e.at("site.test", "/3") + `"}}
  - {id: s, use: html.extract, with: {html: "${{ steps.get.body }}"}}
`)
	e.serve("/3", "text/html; charset=windows-1252", "<html><body>"+strings.Repeat("\xe9", 3<<20))
	if row, _ := e.run(); !strings.Contains(row.Error, "html is larger than 5 MB") {
		t.Errorf("html: %s", row.Error)
	}
}

// What an expression gives at the run keeps the limits that the check has
// for written-out values.
func TestLimitsAtTheRun(t *testing.T) {
	e := newEnv(t)
	n := 0
	run := func(use, with string, value any) store.RunStep {
		t.Helper()
		n++
		b, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		e.serve(fmt.Sprint("/v", n), "application/json", string(b))
		e.save("version: 1\nid: p\ntrigger: {manual: true}\nsteps:\n  - {id: v, use: http.get, with: {url: \"" + e.at("site.test", fmt.Sprint("/v", n)) + "\"}}\n" +
			"  - id: s\n    use: " + use + "\n    with: " + with + "\n")
		row, steps := e.run()
		if len(steps) != 2 {
			t.Fatalf("%s %s: %+v", use, with, row)
		}
		return steps[1]
	}
	e.serve("/feed", "application/rss+xml", rss("Feed", "a"))
	feed := e.at("site.test", "/feed")
	const value = `"${{ steps.v.json }}"`

	bad(t, run("feed.read", `{urls: `+value+`}`, make([]string, view.MaxFeeds+1)), "51 feeds", "at most 50")
	bad(t, run("feed.read", `{urls: ["`+feed+`"], since: `+value+`}`, "4000d"), "up to 3660")
	bad(t, run("web.search", `{query: `+value+`, source: hn}`, strings.Repeat("a", 401)), "401 characters")
	bad(t, run("html.extract", `{html: "<p>x</p>", mode: selector, selector: `+value+`}`, strings.Repeat("a", 501)), "over 500 characters")
	bad(t, run("html.extract", `{html: "<p>x</p>", mode: selector, selector: `+value+`}`, strings.Repeat("a ", 64)+"a"), "over 64 parts")
}

// feed.read gives at most 200 items, however many feeds and whatever the
// limit.
func TestFeedLimitAtTheRun(t *testing.T) {
	e := newEnv(t)
	var items []string
	for i := range 2 * web.MaxFeedLimit {
		items = append(items, fmt.Sprint("i", i))
	}
	e.serve("/long", "application/rss+xml", rss("Long", items...))
	feed := e.at("site.test", "/long")
	in := func(limit any) *pipeline.Input {
		return &pipeline.Input{With: map[string]any{"limit": limit}}
	}
	for v, want := range map[int64]int{1: 1, 200: 200, 201: 200, 1 << 60: 200} {
		if got, err := count(in(v), "limit", web.MaxFeedLimit); err != nil || got != want {
			t.Errorf("limit %d: %d, %v", v, got, err)
		}
	}
	e.save(`version: 1
id: p
trigger: {manual: true}
steps:
  - {id: f, use: feed.read, with: {urls: ["` + feed + `", "` + feed + `"], since: 9y, limit: 100000}}
  - {id: n, use: http.get, with: {url: "` + e.at("site.test", "/count") + `", query: {n: "${{ len(steps.f.items) }}"}}}
`)
	got := ""
	e.mux.HandleFunc("/count", func(w http.ResponseWriter, r *http.Request) { got = r.URL.Query().Get("n") })
	if row, _ := e.run(); row.Status != store.RunSuccess || got != "200" {
		t.Errorf("%s items: %s", got, row.Error)
	}
}

// A server's header block is limited to 1 MB: the headers are an output.
func TestHeaderLimit(t *testing.T) {
	e := newEnv(t)
	e.mux.HandleFunc("/h", func(w http.ResponseWriter, _ *http.Request) {
		for i := range 200 {
			w.Header().Set(fmt.Sprint("X-", i), strings.Repeat("h", 10_000))
		}
	})
	bad(t, e.step("http.get", `{url: "`+e.at("site.test", "/h")+`"}`), "/h failed")
}
