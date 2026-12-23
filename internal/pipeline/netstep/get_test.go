package netstep

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/store"
)

func TestGet(t *testing.T) {
	e := newEnv(t)
	e.mux.HandleFunc("/btc", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Count", "3")
		w.Header().Set("Set-Cookie", "session=cookie-secret")
		fmt.Fprintf(w, `{"q": %q, "h": %q, "big": 9007199254740993, "f": 1.5}`, r.URL.RawQuery, r.Header.Get("X-Mine"))
	})
	s := e.step("http.get", `{url: "`+e.at("site.test", "/btc?a=1")+`", query: {n: 5, on: true, none: null, tag: [x y, "&"]}, headers: {X-Mine: hello}}`)
	good(t, s, `"status":200`, `"x-count":"3"`, `"big":9007199254740993`, `"f":1.5`, `"h":"hello"`, `a=1`, `n=5`, `on=true`)
	if strings.Contains(s.Preview, "cookie") || strings.Contains(s.Preview, "none=") {
		t.Errorf("output %s", s.Preview)
	}

	// Later steps read json, with whole numbers exact.
	e.save(`version: 1
id: p
trigger: {manual: true}
steps:
  - {id: a, use: http.get, with: {url: "` + e.at("site.test", "/btc") + `"}}
  - {id: b, use: transform.map, with: {items: "${{ [steps.a.json] }}", fields: {big: "${{ item.big }}"}}}
`)
	row, steps := e.run()
	if row.Status != store.RunSuccess || !strings.Contains(steps[1].Preview, "9007199254740993") {
		t.Errorf("run %+v, steps %+v", row, steps)
	}

	// Text that isn't JSON has json null; a body that isn't text is null,
	// and the preview says so.
	e.serve("/text", "text/plain; charset=iso-8859-1", "caf\xe9 {")
	good(t, e.step("http.get", `{url: "`+e.at("site.test", "/text")+`"}`), `"body":"café {"`, `"json":null`)
	e.serve("/png", "text/plain", "\x89PNG\r\n\x1a\n\x00\x00")
	good(t, e.step("http.get", `{url: "`+e.at("site.test", "/png")+`"}`), "the body isn't text (image/png", "http.download")
}

func TestGetStatus(t *testing.T) {
	e := newEnv(t)
	n := 0
	e.mux.HandleFunc("/gone", func(w http.ResponseWriter, _ *http.Request) { n++; w.WriteHeader(404); io.WriteString(w, "no page") })
	url := e.at("site.test", "/gone?key=query-secret")
	s := e.step("http.get", `{url: "`+url+`"}`)
	bad(t, s, "http://site.test:"+e.port+"/gone answered 404 Not Found")
	if strings.Contains(s.Error, "query-secret") {
		t.Errorf("the error holds the query: %s", s.Error)
	}
	good(t, e.step("http.get", `{url: "`+url+`", fail_on_status: false}`), `"status":404`, `"body":"no page"`)

	// A retry can't fix a 404, but may fix a 503.
	n = 0
	e.save("version: 1\nid: p\ntrigger: {manual: true}\nsteps:\n  - {id: s, use: http.get, retry: {max: 3}, with: {url: \"" + url + "\"}}\n")
	if _, steps := e.run(); n != 1 || steps[0].Attempts != 1 {
		t.Errorf("%d requests, %d attempts for a 404", n, steps[0].Attempts)
	}
	tries := 0
	e.mux.HandleFunc("/busy", func(w http.ResponseWriter, _ *http.Request) {
		if tries++; tries == 1 {
			w.WriteHeader(503)
		}
	})
	e.save("version: 1\nid: p\ntrigger: {manual: true}\nsteps:\n  - {id: s, use: http.get, retry: {max: 1}, with: {url: \"" + e.at("site.test", "/busy") + "\"}}\n")
	if _, steps := e.run(); steps[0].Status != store.RunSuccess || steps[0].Attempts != 2 {
		t.Errorf("after a 503: %+v", steps[0])
	}
}

// A body over 5 MB fails the step, whether or not the server says its
// size; 5 MB is read.
func TestGetLimit(t *testing.T) {
	e := newEnv(t)
	send := func(n int, length bool) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/plain")
			if length {
				w.Header().Set("Content-Length", fmt.Sprint(n))
			}
			b := []byte(strings.Repeat("a", 64<<10))
			for ; n > 0; n -= len(b) {
				if _, err := w.Write(b[:min(n, len(b))]); err != nil {
					return
				}
			}
		}
	}
	e.mux.HandleFunc("/6", send(6<<20, true))
	e.mux.HandleFunc("/6chunked", send(6<<20, false))
	e.mux.HandleFunc("/5", send(5<<20, true))
	for _, p := range []string{"/6", "/6chunked"} {
		bad(t, e.step("http.get", `{url: "`+e.at("site.test", p)+`"}`), "is larger than 5 MB")
	}
	good(t, e.step("http.get", `{url: "`+e.at("site.test", "/5")+`"}`), `{"body":"aaaa`)
}

// A run whose host resolves to an address of this computer or the local
// network is blocked, with the setting's name, and runs once the host is
// an exception (6.7).
func TestPrivateHostNeedsAnException(t *testing.T) {
	e := newEnv(t)
	e.serve("/x", "text/plain", "reached")
	e.approve("local.test", "lan.test")
	with := `{url: "` + e.at("local.test", "/x") + `"}`
	bad(t, e.step("http.get", with), "local.test is blocked", "loopback", "private-network exceptions", "project settings")
	bad(t, e.step("http.get", `{url: "http://lan.test/x"}`), "lan.test is blocked", "private address", "private-network exceptions")
	e.except("local.test")
	good(t, e.step("http.get", with), "reached")
	e.except()
	bad(t, e.step("http.get", with), "local.test is blocked")

	// The other steps follow the same rule.
	for use, with := range map[string]string{
		"http.download": `{url: "` + e.at("local.test", "/x") + `", key: a.txt}`,
		"feed.read":     `{urls: ["` + e.at("local.test", "/x") + `"]}`,
		"html.extract":  `{url: "` + e.at("local.test", "/x") + `"}`,
	} {
		bad(t, e.step(use, with), "local.test is blocked", "private-network exceptions")
	}
}

// A redirect goes only to an approved host, and to a private address only
// for an exception; custom headers don't follow it to another host.
func TestRedirects(t *testing.T) {
	e := newEnv(t)
	hits := map[string]string{}
	e.mux.HandleFunc("/end", func(w http.ResponseWriter, r *http.Request) {
		host, _, _ := strings.Cut(r.Host, ":")
		hits[host] = r.Header.Get("X-Key") + "|" + r.Header.Get("Authorization")
		io.WriteString(w, "end")
	})
	e.mux.HandleFunc("/to/{host}", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, e.at(r.PathValue("host"), "/end?token=redirect-secret"), http.StatusFound)
	})
	e.mux.HandleFunc("/file", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "file:///c:/x", http.StatusFound) })
	get := func(path string) store.RunStep {
		return e.step("http.get", `{url: "`+e.at("site.test", path)+`", headers: {X-Key: k1, Authorization: a1}}`)
	}
	good(t, get("/to/site.test"), "end")
	if hits["site.test"] != "k1|a1" {
		t.Errorf("the same host got %q", hits["site.test"])
	}
	good(t, get("/to/feeds.test"), "end")
	if hits["feeds.test"] != "|" {
		t.Errorf("the headers followed to another host: %q", hits["feeds.test"])
	}
	s := get("/to/other.test")
	bad(t, s, "redirects to other.test, a host not approved for this project")
	if strings.Contains(s.Error, "redirect-secret") {
		t.Errorf("error %s", s.Error)
	}
	e.approve("other.test")
	bad(t, get("/to/other.test"), "other.test is blocked", "private-network exceptions")
	if _, ok := hits["other.test"]; ok {
		t.Error("other.test was reached")
	}
	bad(t, get("/file"), "")
	for use, with := range map[string]string{
		"http.download": `{url: "` + e.at("site.test", "/to/lan.test") + `", key: a.txt}`,
		"feed.read":     `{urls: ["` + e.at("site.test", "/to/lan.test") + `"]}`,
		"html.extract":  `{url: "` + e.at("site.test", "/to/lan.test") + `"}`,
	} {
		bad(t, e.step(use, with), "redirects to lan.test, a host not approved")
	}
}

// A run checks that a host the pipeline names is still approved, before
// any request or lookup. One from an expression needs no approval, but
// can't carry headers.
func TestHostApproval(t *testing.T) {
	e := newEnv(t)
	e.serve("/x", "text/plain", "reached")
	e.except("site.test", "feeds.test", "other.test")
	bad(t, e.step("http.get", `{url: "`+e.at("other.test", "/x")+`"}`), "the pipeline calls other.test, not approved for this project", "save the pipeline again")
	if len(e.res.asked) != 0 {
		t.Errorf("looked up %q", e.res.asked)
	}
	e.grant(chat.GrantDeny, "site.test")
	bad(t, e.step("http.get", `{url: "`+e.at("site.test", "/x")+`"}`), "the pipeline calls site.test, not approved")

	// A host that only comes out of data needs none.
	e.serve("/feed", "application/rss+xml", rss("A", "one"))
	for _, step := range []string{
		`use: http.get, with: {url: "http://${{ steps.q.rows[0].h }}:` + e.port + `/x"}`,
		`use: feed.read, with: {urls: ["` + e.at("feeds.test", "/feed") + `", "${{ steps.q.rows[0].u }}:` + e.port + `/feed"]}`,
	} {
		e.save("version: 1\nid: p\ntrigger: {manual: true}\nsteps:\n" +
			"  - {id: q, use: db.query, with: {sql: \"select 'other' || '.test' as h, 'http:' || '//other.test' as u\"}}\n" +
			"  - {id: s, retry: {max: 0}, " + step + "}\n")
		_, ran := e.run()
		if len(ran) != 2 {
			t.Fatalf("steps %+v", ran)
		}
		good(t, ran[1])
	}
}

// A host the pipeline writes out somewhere else than in the URL needs the
// approval as well, before the first step and again at the request.
func TestHostsWrittenElsewhere(t *testing.T) {
	e := newEnv(t)
	e.serve("/x", "text/plain", "reached")
	e.serve("/feed", "application/rss+xml", rss("A", "one"))
	e.except("site.test", "feeds.test", "other.test")
	x, feed := e.at("other.test", "/x"), e.at("other.test", "/feed")
	def := func(u string) string { return `v: {type: string, default: "` + u + `"}` }
	for _, c := range []struct{ use, with, in string }{
		{"http.get", `{url: "${{ '` + x + `?d=' + string(1) }}"}`, def("x")},
		{"http.get", `{url: "${{ inputs.v }}"}`, def(x)},
		{"http.download", `{url: "${{ inputs.v }}", key: a.txt}`, def(x)},
		{"html.extract", `{url: "${{ inputs.v }}"}`, def(x)},
		{"feed.read", `{urls: ["` + e.at("feeds.test", "/feed") + `", "${{ inputs.v }}"]}`, def(feed)},
		{"feed.read", `{urls: "${{ ['` + feed + `'] }}"}`, def("x")},
	} {
		bad(t, e.step(c.use, c.with, c.in), "the pipeline calls other.test, not approved for this project")
	}
	e.save("version: 1\nid: p\ntrigger: {manual: true}\nsteps:\n  - {id: s, use: http.get, for_each: [\"" + x + "\"], with: {url: \"${{ item }}\"}}\n")
	if row, ran := e.run(); len(ran) != 0 || !strings.Contains(row.Error, "calls other.test, not approved") {
		t.Errorf("run %+v, %d steps", row, len(ran))
	}
	if len(e.res.asked) != 0 {
		t.Errorf("looked up %q", e.res.asked)
	}
	e.approve("other.test")
	good(t, e.step("http.get", `{url: "${{ inputs.v }}"}`, def(x)), "reached")

	// The approval is taken back between the start and the request.
	e.mux.HandleFunc("/deny", func(w http.ResponseWriter, _ *http.Request) { e.grant(chat.GrantDeny, "other.test") })
	steps := func(second string) string {
		return "version: 1\nid: p\ntrigger: {manual: true}\ninputs: {" + def(x) + "}\nsteps:\n" +
			"  - {id: a, use: http.get, with: {url: \"" + e.at("site.test", "/deny") + "\"}}\n" + second
	}
	e.save(steps("  - {id: b, use: http.get, retry: {max: 0}, with: {url: \"${{ inputs.v }}\"}}\n"))
	_, ran := e.run()
	if len(ran) != 2 {
		t.Fatalf("steps %+v", ran)
	}
	bad(t, ran[1], "the host other.test is not approved for this project")
}

// A host written without a URL that a step or the URL puts behind a scheme
// isn't listed; the request needs its approval.
func TestBareHostNeedsApproval(t *testing.T) {
	e := newEnv(t)
	e.serve("/x", "text/plain", "reached")
	e.except("site.test", "feeds.test", "other.test")
	last := func() store.RunStep {
		t.Helper()
		_, ran := e.run()
		if len(ran) != 2 {
			t.Fatalf("steps %+v", ran)
		}
		return ran[1]
	}
	for _, c := range [][3]string{
		{"[1]", "other.test", "http://${{ steps.m.items[0].u }}:" + e.port + "/x"},
		{"[other.test]", "http://${{ item }}:" + e.port + "/x", "${{ steps.m.items[0].u }}"},
	} {
		e.save("version: 1\nid: p\ntrigger: {manual: true}\nsteps:\n  - {id: m, use: transform.map, with: {items: " + c[0] + ", fields: {u: \"" + c[1] + "\"}}}\n" +
			"  - {id: s, use: http.get, retry: {max: 0}, with: {url: \"" + c[2] + "\"}}\n")
		e.grant(chat.GrantDeny, "other.test")
		bad(t, last(), "writes the host other.test without its URL", "https://other.test/")
		if len(e.res.asked) != 0 {
			t.Errorf("looked up %q", e.res.asked)
		}
		e.approve("other.test")
		good(t, last(), "reached")
		e.res.asked = nil
	}
}

// A host written before a port that an expression gives is one the pipeline
// writes out, so the run checks it before a step. One written after an
// expression that gives the scheme counts only as the request's own host,
// so a file name there does no harm.
func TestHostsBeforePortsAndAfterExpressions(t *testing.T) {
	e := newEnv(t)
	e.serve("/x", "text/plain", "reached")
	e.serve("/data.json", "text/plain", "reached")
	e.except("site.test", "other.test")
	port := `n: {type: string, default: "` + e.port + `"}`
	base := func(v string) string { return `b: {type: string, default: "` + v + `"}` }
	for _, c := range []struct{ url, in, err string }{
		{"${{ inputs.b }}other.test:" + e.port + "/x", base("http://"), "writes the host other.test without its URL"},
		{"${{ inputs.b }}${{ 'other.test:" + e.port + "/x' }}", base("http://"), "writes the host other.test without its URL"},
	} {
		e.grant(chat.GrantDeny, "other.test")
		bad(t, e.step("http.get", `{url: "`+c.url+`"}`, c.in), c.err)
		if len(e.res.asked) != 0 {
			t.Errorf("%s: looked up %q", c.url, e.res.asked)
		}
		e.approve("other.test")
		good(t, e.step("http.get", `{url: "`+c.url+`"}`, c.in), "reached")
		e.res.asked = nil
	}
	good(t, e.step("http.get", `{url: "${{ inputs.b }}data.json"}`, base(e.at("site.test", "/"))), "reached")

	for _, item := range []string{"http://other.test:${{ inputs.n }}/x", "${{ 'http://other.test:' + inputs.n + '/x' }}"} {
		e.save("version: 1\nid: p\ntrigger: {manual: true}\ninputs: {" + port + "}\nsteps:\n" +
			"  - {id: s, use: http.get, for_each: [\"" + item + "\"], with: {url: \"${{ item }}\"}}\n")
		e.approve("other.test")
		if _, ran := e.run(); len(ran) != 1 || ran[0].Status != store.RunSuccess {
			t.Errorf("%s: approved: %+v", item, ran)
		}
		e.grant(chat.GrantDeny, "other.test")
		if row, ran := e.run(); len(ran) != 0 || !strings.Contains(row.Error, "calls other.test, not approved") {
			t.Errorf("%s: run %+v, %d steps", item, row, len(ran))
		}
	}
}

// A run whose hosts aren't all approved ends before its first step, so it
// has written nothing, and names each of them. An approval taken back
// while it runs stops the request.
func TestHostsCheckedBeforeTheFirstStep(t *testing.T) {
	e := newEnv(t)
	e.serve("/x", "text/plain", "reached")
	steps := "version: 1\nid: p\ntrigger: {manual: true}\nsteps:\n" +
		"  - {id: a, use: http.download, with: {url: \"" + e.at("site.test", "/first") + "\", key: a.txt}}\n" +
		"  - {id: b, use: http.get, retry: {max: 0}, with: {url: \"" + e.at("feeds.test", "/x") + "\"}}\n"
	e.mux.HandleFunc("/first", func(w http.ResponseWriter, _ *http.Request) {
		e.grant(chat.GrantDeny, "feeds.test")
		io.WriteString(w, "first")
	})
	e.save(steps + "  - {id: c, use: http.get, with: {url: \"" + e.at("other.test", "/x") + "\"}}\n" +
		"  - {id: d, use: http.get, with: {url: \"" + e.at("lan.test", "/x") + "\"}}\n")
	row, ran := e.run()
	if row.Status != store.RunFailed || len(ran) != 0 || !strings.Contains(row.Error, "calls lan.test, other.test, not approved") {
		t.Errorf("run %+v, %d steps", row, len(ran))
	}
	if _, err := e.proj.DB.HeadObject(e.ctx, "a.txt"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the first step wrote: %v", err)
	}
	e.save(steps)
	_, ran = e.run()
	if len(ran) != 2 {
		t.Fatalf("steps %+v", ran)
	}
	good(t, ran[0], "a.txt")
	bad(t, ran[1], "the host feeds.test is not approved for this project")
}

// Stopping a run stops the requests of a for_each over many URLs.
func TestForEachStops(t *testing.T) {
	e := newEnv(t)
	var asked atomic.Int64
	third := make(chan struct{})
	e.mux.HandleFunc("/n/", func(w http.ResponseWriter, r *http.Request) {
		if asked.Add(1) == 3 {
			close(third)
			<-r.Context().Done()
		}
	})
	e.save("version: 1\nid: p\ntrigger: {manual: true}\nsteps:\n  - id: s\n    for_each: \"${{ [1" + strings.Repeat(", 1", 49) + "] }}\"\n    use: http.get\n" +
		"    with: {url: \"" + e.at("site.test", "/n/") + "${{ item }}\"}\n")
	rid := e.start()
	<-third
	if !e.r.Stop(e.pid, rid) {
		t.Fatal("the run isn't going")
	}
	if _, err := e.r.WaitRun(e.ctx, e.pid, rid); err != nil {
		t.Fatal(err)
	}
	if row, err := e.proj.DB.Run(e.ctx, rid); err != nil || row.Status != store.RunFailed || !strings.Contains(row.Error, "stopped by the user") {
		t.Errorf("run %+v, %v", row, err)
	}
	if n := asked.Load(); n != 3 {
		t.Errorf("%d requests", n)
	}
}

// Values that only a run knows are checked there, and their errors name
// no secret.
func TestRunTimeValues(t *testing.T) {
	e := newEnv(t)
	e.serve("/x", "text/plain", "reached")
	in := func(v string) string { return `v: {type: string, default: "` + v + `"}` }
	bad(t, e.step("http.get", `{url: "${{ inputs.v }}"}`, in("ftp://site.test/x")), "blocked")
	s := e.step("http.get", `{url: "${{ inputs.v }}"}`, in("http://user:pass-secret@site.test/x"))
	if strings.Contains(s.Error+s.Preview, "pass-secret") {
		t.Errorf("the user info is in the log: %s %s", s.Error, s.Preview)
	}
	s = e.step("http.get", `{url: "`+e.at("site.test", "/x")+`", headers: {X-Key: "${{ inputs.v }}"}}`, in(`header-secret\nHost: evil`))
	bad(t, s, "X-Key")
	if strings.Contains(s.Error, "header-secret") {
		t.Errorf("error %s", s.Error)
	}
	bad(t, e.step("http.get", `{url: "`+e.at("site.test", "/x")+`", query: {a: "${{ {'b': 1} }}"}}`), "query's a is an object")
}
