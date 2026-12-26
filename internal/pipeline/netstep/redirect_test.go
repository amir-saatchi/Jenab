package netstep

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/store"
	"github.com/amir-saatchi/jenab/internal/tool"
	"github.com/amir-saatchi/jenab/internal/view"
	"github.com/amir-saatchi/jenab/internal/web"
)

// redirectEnv has one.example, two.example and three.example at public
// addresses, none of them approved, and pages that redirect:
//
//	/via/a/b/end  to a, then to b, whose /end answers with a feed, and
//	              /page with a web page
//	/file         to a file
//	/hops/n       n times, between two.example and three.example
func redirectEnv(t *testing.T, src web.Sources) (e *env, last *http.Request) {
	e = newEnvWith(t, src, tool.Search{})
	last = &http.Request{}
	e.mux.HandleFunc("/via/{rest...}", func(w http.ResponseWriter, r *http.Request) {
		to, rest, _ := strings.Cut(r.PathValue("rest"), "/")
		if to == "end" {
			*last = *r
			w.Header().Set("Content-Type", "application/rss+xml")
			io.WriteString(w, rss("Reached", "one"))
			return
		}
		if to == "page" {
			w.Header().Set("Content-Type", "text/html")
			io.WriteString(w, "<title>Reached</title><p>x</p>")
			return
		}
		http.Redirect(w, r, e.at(to, "/via/"+rest+"?token=redirect-secret"), http.StatusFound)
	})
	e.mux.HandleFunc("/file", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "file:///c:/x", http.StatusFound) })
	e.mux.HandleFunc("/hops/{n}", func(w http.ResponseWriter, r *http.Request) {
		n, _ := strconv.Atoi(r.PathValue("n"))
		if n == 0 {
			io.WriteString(w, "Reached")
			return
		}
		http.Redirect(w, r, e.at([]string{"two.example", "three.example"}[n%2], fmt.Sprint("/hops/", n-1)), http.StatusFound)
	})
	return e, last
}

// fromData runs a step whose URL is the text u that an earlier request
// answered.
func (e *env) fromData(n int, use, with string, u any) store.RunStep {
	e.t.Helper()
	b, err := json.Marshal(u)
	if err != nil {
		e.t.Fatal(err)
	}
	path := fmt.Sprint("/data/", n)
	e.serve(path, "application/json", string(b))
	e.save("version: 1\nid: p\ntrigger: {manual: true}\nsteps:\n  - {id: v, use: http.get, with: {url: \"" + e.at("site.test", path) + "\"}}\n" +
		"  - id: s\n    use: " + use + "\n    retry: {max: 0}\n    with: " + with + "\n")
	row, steps := e.run()
	if len(steps) != 2 {
		e.t.Fatalf("%s %s: %+v", use, with, row)
	}
	return steps[1]
}

const dataURL = `"${{ steps.v.json }}"`

// A request whose host comes from data may be redirected to any public
// host, in every step that takes a URL. Nothing else about it changes
// (the user's decision of 2026-12-23).
func TestDataHostRedirects(t *testing.T) {
	e, last := redirectEnv(t, web.Sources{})
	onRevoke := func() {}
	e.mux.HandleFunc("/revoke", func(http.ResponseWriter, *http.Request) { onRevoke() })
	n := 0
	run := func(use, with, u string) store.RunStep {
		t.Helper()
		n++
		return e.fromData(n, use, with, u)
	}
	get := func(u string) store.RunStep { t.Helper(); return run("http.get", `{url: `+dataURL+`}`, u) }

	two := e.at("one.example", "/via/two.example/end")
	good(t, get(two), "Reached")
	if last.Host != "two.example:"+e.port || last.Header.Get("Referer") != "" {
		t.Errorf("the request at the end: %s, %v", last.Host, last.Header)
	}
	good(t, get(e.at("one.example", "/via/two.example/three.example/one.example/end")), "Reached")
	good(t, run("http.download", `{url: `+dataURL+`, key: a.xml}`, two), "a.xml")
	good(t, run("html.extract", `{url: `+dataURL+`, mode: selector, selector: p}`, e.at("one.example", "/via/two.example/page")), "Reached")
	good(t, run("feed.read", `{urls: [`+dataURL+`], since: 9y}`, two), "one")
	// Through an approved host too, and to one.
	good(t, get(e.at("one.example", "/via/site.test/two.example/end")), "Reached")

	// Private addresses stay blocked at every hop: by name, by address, and
	// behind a public redirect. No connection is made.
	for _, private := range []string{"lan.test", "other.test", "192.168.7.7", "127.0.0.1", "[::1]", "169.254.169.254"} {
		for _, path := range []string{"/via/" + private + "/end", "/via/two.example/" + private + "/end", "/via/two.example/three.example/" + private + "/end"} {
			e.res.dials = nil
			s := get(e.at("one.example", path))
			bad(t, s, strings.Trim(private, "[]")+" is blocked", "private-network exceptions")
			if strings.Contains(s.Error, "redirect-secret") {
				t.Errorf("error %s", s.Error)
			}
			// The one dial of 127.0.0.1 is site.test, for the data.
			for i, a := range e.res.dials {
				if i > 0 && !strings.HasPrefix(a, "203.0.113.") {
					t.Errorf("%s: connected to %q", path, e.res.dials)
				}
			}
		}
	}

	// An address with a zone is refused, from the data and at a hop.
	for _, u := range []string{e.at("[::%251]", "/via/end"), e.at("one.example", "/via/[::%25251]/end"), e.at("one.example", "/via/two.example/[::%2525251]/end")} {
		e.res.dials = nil
		bad(t, get(u), "is blocked", "zone")
		for _, a := range e.res.dials {
			if strings.Contains(a, "::") {
				t.Errorf("%s: connected to %q", u, e.res.dials)
			}
		}
	}

	// A private-network exception isn't public: it needs its approval.
	e.except("site.test", "other.test")
	for _, path := range []string{"/via/other.test/end", "/via/two.example/other.test/end"} {
		bad(t, get(e.at("one.example", path)), "redirects to other.test, a host not approved for this project")
	}
	e.approve("other.test")
	good(t, get(e.at("one.example", "/via/two.example/other.test/end")), "Reached")

	// Nor may it go to a host the pipeline writes out that isn't approved
	// any more, first or later. The run starts while it is approved.
	e.approve("two.example")
	for i, path := range []string{"/via/two.example/end", "/via/three.example/two.example/end"} {
		u := e.at("one.example", path)
		e.serve(fmt.Sprint("/taken/", i), "application/json", `"`+u+`"`)
		src := "version: 1\nid: p\ntrigger: {manual: true}\nsteps:\n  - {id: v, use: http.get, with: {url: \"" + e.at("site.test", fmt.Sprint("/taken/", i)) + "\"}}\n" +
			"  - {id: x, use: http.get, with: {url: \"" + e.at("two.example", "/revoke") + "\"}}\n" +
			"  - {id: s, use: http.get, retry: {max: 0}, with: {url: " + dataURL + "}}\n"
		for _, revoke := range []bool{false, true} {
			e.grant(chat.GrantAlways, "two.example")
			onRevoke = func() {
				if revoke {
					e.grant(chat.GrantDeny, "two.example")
				}
			}
			e.save(src)
			_, steps := e.run()
			if len(steps) != 3 {
				t.Fatalf("%s: %+v", path, steps)
			}
			if revoke {
				bad(t, steps[2], "redirects to two.example, a host not approved for this project")
			} else {
				good(t, steps[2], "Reached")
			}
		}
	}
	// The same for a name written without its URL, which no save asked for.
	bare := func() store.RunStep {
		u := e.at("one.example", "/via/two.example/end")
		e.serve("/bare/"+strconv.Itoa(n), "application/json", `"`+u+`"`)
		e.save("version: 1\nid: p\ntrigger: {manual: true}\nsteps:\n  - {id: v, use: http.get, with: {url: \"" + e.at("site.test", "/bare/"+strconv.Itoa(n)) + "\"}}\n" +
			"  - {id: m, use: transform.map, with: {items: [1], fields: {h: two.example}}}\n" +
			"  - {id: s, use: http.get, retry: {max: 0}, with: {url: " + dataURL + "}}\n" +
			"  - {id: b, use: http.get, retry: {max: 0}, with: {url: \"http://${{ steps.m.items[0].h }}:" + e.port + "/via/end\"}}\n")
		n++
		_, steps := e.run()
		return steps[2]
	}
	bad(t, bare(), "redirects to two.example, a host not approved for this project")
	e.approve("two.example")
	good(t, bare(), "Reached")

	// http and https only, and at most 10 redirects.
	bad(t, get(e.at("one.example", "/file")), "")
	good(t, get(e.at("one.example", "/hops/10")), "Reached")
	bad(t, get(e.at("one.example", "/hops/11")), "more than 10 redirects")

	// No custom headers: such a pipeline can't be saved.
	v := view.ForProject(e.proj.DB)
	v.Steps = e.cat
	_, res, err := v.Pipeline(e.ctx, []byte(`version: 1
id: p
trigger: {manual: true}
steps:
  - {id: v, use: http.get, with: {url: "`+e.at("site.test", "/data/1")+`"}}
  - {id: s, use: http.get, with: {url: `+dataURL+`, headers: {X-Key: k}}}
`))
	if err != nil || res.OK() || !strings.Contains(res.String(), "the request can't send headers") {
		t.Errorf("headers: %v\n%s", err, res)
	}
}

// A host the pipeline writes out keeps the strict rule, wherever it is
// written and whatever its redirects pass through.
func TestWrittenHostRedirects(t *testing.T) {
	e, _ := redirectEnv(t, web.Sources{HN: "http://one.example:PORT/via/two.example"})
	e.approve("one.example", "three.example")
	const refused = "redirects to two.example, a host not approved for this project"
	two := e.at("one.example", "/via/two.example/end")
	// Through an approved host, which a request from data could leave.
	chain := e.at("one.example", "/via/three.example/two.example/end")

	good(t, e.step("http.get", `{url: "`+e.at("one.example", "/via/one.example/three.example/end")+`"}`), "Reached")
	for _, u := range []string{two, chain} {
		for use, with := range map[string]string{
			"http.get":      `{url: "` + u + `"}`,
			"http.download": `{url: "` + u + `", key: a.xml}`,
			"html.extract":  `{url: "` + u + `"}`,
			"feed.read":     `{urls: ["` + u + `"]}`,
		} {
			bad(t, e.step(use, with), refused)
		}
		// Written out elsewhere: a default, a list, a part of the expression.
		bad(t, e.step("http.get", `{url: "${{ inputs.u }}"}`, `u: {type: string, default: "`+u+`"}`), refused)
		bad(t, e.step("http.get", `{url: "${{ '`+u+`' }}"}`), refused)
		e.save("version: 1\nid: p\ntrigger: {manual: true}\nsteps:\n  - id: s\n    use: http.get\n    for_each: \"${{ ['" + u + "'] }}\"\n    retry: {max: 0}\n    with: {url: \"${{ item }}\"}\n")
		if row, _ := e.run(); !strings.Contains(row.Error, refused) {
			t.Errorf("a list: %s", row.Error)
		}
	}
	// Data that names a host the pipeline writes out gains nothing.
	e.serve("/data", "application/json", `"`+two+`"`)
	e.serve("/x", "text/plain", "x")
	e.save("version: 1\nid: p\ntrigger: {manual: true}\nsteps:\n  - {id: v, use: http.get, with: {url: \"" + e.at("site.test", "/data") + "\"}}\n" +
		"  - {id: x, use: http.get, with: {url: \"" + e.at("one.example", "/x") + "\"}}\n" +
		"  - {id: s, use: http.get, with: {url: " + dataURL + "}}\n")
	if row, _ := e.run(); !strings.Contains(row.Error, refused) {
		t.Errorf("a written-out host from data: %s", row.Error)
	}
	// A host written without its URL.
	e.save("version: 1\nid: p\ntrigger: {manual: true}\nsteps:\n  - {id: m, use: transform.map, with: {items: [1], fields: {h: one.example}}}\n" +
		"  - {id: s, use: http.get, retry: {max: 0}, with: {url: \"http://${{ steps.m.items[0].h }}:" + e.port + "/via/two.example/end\"}}\n")
	if row, _ := e.run(); !strings.Contains(row.Error, refused) {
		t.Errorf("a bare name: %s", row.Error)
	}
	// Among feeds, each by its own URL.
	e.serve("/feed", "application/rss+xml", rss("A", "one"))
	fromTwo := e.at("two.example", "/via/three.example/one.example/end")
	good(t, e.fromData(100, "feed.read", `{urls: ["`+e.at("one.example", "/feed")+`", `+dataURL+`], since: 9y}`, fromTwo))
	bad(t, e.fromData(101, "feed.read", `{urls: ["`+two+`", `+dataURL+`], since: 9y}`, e.at("three.example", "/feed")), refused)
	// A search service is no data.
	e.res.dials = nil
	bad(t, e.step("web.search", `{query: x, source: hn}`), "two.example")
	if !slices.Equal(e.res.dials, []string{"203.0.113.1"}) {
		t.Errorf("the search connected to %q", e.res.dials)
	}
}
