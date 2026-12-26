package view

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/store"
)

// A saved pipeline that searches the web is marked broken once no search
// provider is set up, and whole again with one: the cache follows it.
func TestBrokenPipelinesSearchProvider(t *testing.T) {
	ctx := context.Background()
	p := migrateProject(t)
	src := pl("", "  - { id: s, use: web.search, with: { query: x } }\n")
	if _, err := p.SaveConfig(ctx, store.ConfigSave{Kind: store.KindPipeline, ID: "p", YAML: src, Source: id.SourceUser}); err != nil {
		t.Fatal(err)
	}
	has := true
	SetSearchProvider(func() bool { return has })
	t.Cleanup(func() { SetSearchProvider(nil) })
	for _, has = range []bool{true, false, true} {
		m, err := BrokenPipelines(ctx, p)
		if err != nil || (len(m["p"]) > 0) == has {
			t.Errorf("with a provider %v: %q, %v", has, m["p"], err)
		}
	}
}

// The network steps' checks at save (P4-06): what a run would refuse
// anyway is refused with its place.
func TestNetworkStepChecks(t *testing.T) {
	step := func(use, with string) string {
		return pl("  v: { type: string, default: x }\n", "  - { id: g, use: "+use+", with: { "+with+" } }\n")
	}
	const at = "/steps/0/with"
	for _, c := range []struct {
		use, with, path string
		parts           []string
	}{
		{"http.get", `url: "https://${{ inputs.v }}/a", headers: { A: b }`, at + "/url", []string{"expression", "headers"}},
		{"http.get", `url: "${{ inputs.v }}", headers: { A: b }`, at + "/url", []string{"expression", "headers"}},
		{"http.download", `url: "https://${{ inputs.v }}/a", key: k.pdf, headers: { A: b }`, at + "/url", []string{"expression", "headers"}},
		{"http.get", `url: "https://a.example/", headers: { "Bad Name": b }`, at + "/headers", []string{"Bad Name"}},
		{"http.get", `url: "https://a.example/", headers: { Host: b.example }`, at + "/headers", []string{"Host"}},
		{"http.download", `url: "https://a.example/", key: k.pdf, max_size: 101MB`, at + "/max_size", []string{"100 MB"}},
		{"html.extract", `url: "https://a.example/", mode: selector, selector: "td["`, at + "/selector", nil},
		{"html.extract", `url: "https://a.example/", mode: selector, selector: "p:nope"`, at + "/selector", []string{"nope"}},
		{"feed.read", `urls: ["https://a.example/"], since: 3x`, at + "/since", nil},
	} {
		res := checkPipeline(t, step(c.use, c.with))
		found := false
		for _, i := range res.Errors() {
			if strings.HasPrefix(i.Path, c.path) {
				found = true
				for _, p := range c.parts {
					if !strings.Contains(i.Msg, p) {
						t.Errorf("%s %s: %q doesn't have %q", c.use, c.with, i.Msg, p)
					}
				}
			}
		}
		if !found {
			t.Errorf("%s %s: no error at %s:\n%s", c.use, c.with, c.path, res)
		}
	}
	for _, with := range []string{
		`url: "https://a.example/${{ inputs.v }}?q=${{ inputs.v }}", headers: { A: "${{ inputs.v }}" }`,
		`url: "https://${{ inputs.v }}/a"`,
		`url: "${{ inputs.v }}"`,
	} {
		if res := checkPipeline(t, step("http.get", with)); !res.OK() {
			t.Errorf("%s:\n%s", with, res)
		}
	}
	for _, s := range []string{"1h", "24h", "7d", "2w", "3m", "1y"} {
		if res := checkPipeline(t, step("feed.read", `urls: ["https://a.example/"], since: `+s)); !res.OK() {
			t.Errorf("since %s:\n%s", s, res)
		}
	}
	// A span the run would refuse fails the check, with the same limits.
	for _, s := range []string{"8760h", "4000d", "3661w", "10000m", "10000y", "99999999999999999999d", "3x"} {
		res := checkPipeline(t, step("feed.read", `urls: ["https://a.example/"], since: `+s))
		if s != "3x" { // the schema's own error, once
			wantErr(t, res, at+"/since", "up to 3660")
		}
		if n := len(res.Errors()); n != 1 {
			t.Errorf("since %s: %d errors:\n%s", s, n, res)
		}
	}
	for _, s := range []string{"3660d", "9999m", `"${{ inputs.v }}"`} {
		if res := checkPipeline(t, step("feed.read", `urls: ["https://a.example/"], since: `+s)); !res.OK() {
			t.Errorf("since %s:\n%s", s, res)
		}
	}
	wantWarn(t, checkPipeline(t, step("web.search", `query: x, source: hn, limit: 50`)), at+"/limit", "20")
	wantWarn(t, checkPipeline(t, step("feed.read", `urls: ["https://a.example/"], limit: 201`)), at+"/limit", "200")

	var urls []string
	for i := range MaxFeeds + 1 {
		urls = append(urls, fmt.Sprintf(`"https://f%d.example/"`, i))
	}
	wantErr(t, checkPipeline(t, step("feed.read", "urls: ["+strings.Join(urls, ", ")+"]")), at+"/urls", "50")
}

// Only the hosts a pipeline writes out are listed for approval, each once
// and in one spelling (6.7).
func TestPipelineHostsListed(t *testing.T) {
	res := checkPipeline(t, pl("  v: { type: string, default: x }\n", `  - { id: a, use: http.get, with: { url: "https://API.example.com:8443/x" } }
  - { id: b, use: http.get, with: { url: "https://${{ inputs.v }}/x" } }
  - { id: c, use: feed.read, with: { urls: ["https://api.example.com/f", "${{ inputs.v }}", "https://b.example/${{ inputs.v }}"] } }
  - { id: d, use: web.search, with: { query: x, source: wikipedia } }
  - { id: e, use: html.extract, with: { url: "http://c.example/" } }
`))
	if got := strings.Join(res.Hosts, " "); !res.OK() || got != "api.example.com b.example c.example" {
		t.Errorf("hosts %q\n%s", got, res)
	}
}

func TestHostOf(t *testing.T) {
	for s, want := range map[string]string{
		"https://A.example/x":          "a.example",
		"http://a.example:80/${{ x }}": "a.example",
		"https://${{ x }}/a":           "",
		"${{ x }}":                     "",
		"http://[::1]:80/":             "::1",
	} {
		if got, err := HostOf(s); err != nil || got != want {
			t.Errorf("%s: %q, %v; want %q", s, got, err, want)
		}
	}
	// A host that is part text and part expression, or hidden in user
	// info, isn't taken for either.
	for _, s := range []string{"https://a.${{ x }}/", "https://${{ x }}.a.example/", "https://a.example@${{ x }}/", "https://a.example${{ x }}", "ftp://a.example/", "https://", "http://[::%251]:11434/x"} {
		if got, err := HostOf(s); err == nil {
			t.Errorf("%s: %q, want an error", s, got)
		}
	}
}

// A URL written out in an expression, a list, a default or an earlier
// step's data is listed for approval once some URL's host comes from an
// expression, and one that is only shown, sent or matched isn't (6.7).
func TestHostsWrittenElsewhere(t *testing.T) {
	const (
		q    = `  - { id: q, use: db.query, with: { sql: "select 1 as url" } }` + "\n"
		dyn  = `  - { id: z, use: http.get, with: { url: "${{ inputs.v }}" } }` + "\n"
		item = `  - { id: g, use: http.get, for_each: "${{ steps.m.items }}", with: { url: "${{ item.u }}" } }` + "\n"
	)
	get := func(url string) string { return q + "  - { id: g, use: http.get, with: { url: '" + url + "' } }\n" }
	for name, c := range map[string]struct{ inputs, steps, want string }{
		"joined":         {"", get(`${{ "https://a.example/c?d=" + string(steps.q.rows) }}`), "a.example"},
		"joined twice":   {"", get(`${{ "https://" + "a.example/c" }}`), "a.example"},
		"chosen":         {"", get(`${{ steps.q.count > 1 ? "https://A.example/x" : "http://b.example:81" }}`), "a.example b.example"},
		"default":        {"", get(`${{ steps.q.rows[0].url ?? "https://a.example/" }}`), "a.example"},
		"picked":         {"", get(`${{ ["https://a.example/", "https://b.example/"][0] }}`), "a.example b.example"},
		"split":          {"", get(`${{ split("https://a.example/1 https://b.example/2", " ")[1] }}`), "a.example b.example"},
		"layout":         {"", get(`${{ format_date(now(), "https://a.example/") }}`), "a.example"},
		"after nothing":  {"", get(`${{ "" }}${{ "https://a.example/" }}`), "a.example"},
		"compared":       {"", get(`${{ steps.q.rows[0].url == "https://a.example/" ? inputs.v : inputs.v }}`), ""},
		"input":          {"  u: { type: string, default: \"https://a.example/c\" }\n", get(`${{ inputs.u }}`), "a.example"},
		"for_each":       {"", `  - { id: g, use: http.get, for_each: ["https://a.example/i", "https://b.example/i"], with: { url: "${{ item }}" } }` + "\n", "a.example b.example"},
		"for_each expr":  {"", `  - { id: g, use: http.get, for_each: '${{ [{u: "https://a.example/i"}] }}', with: { url: "${{ item.u }}" } }` + "\n", "a.example"},
		"feeds":          {"", `  - { id: g, use: feed.read, with: { urls: '${{ ["https://a.example/feed"] }}' } }` + "\n", "a.example"},
		"map":            {"", `  - { id: m, use: transform.map, with: { items: [1], fields: { u: "https://a.example/${{ item }}" } } }` + "\n" + item, "a.example"},
		"map expr":       {"", `  - { id: m, use: transform.map, with: { items: [1], fields: { u: '${{ "https://a.example" + string(item) }}' } } }` + "\n" + item, "a.example"},
		"port":           {"", `  - { id: m, use: transform.map, with: { items: [1], fields: { u: "https://a.example:${{ 443 }}/x" } } }` + "\n" + item, "a.example"},
		"port in a list": {"", `  - { id: g, use: http.get, for_each: ["https://a.example:${{ 443 }}/x"], with: { url: "${{ item }}" } }` + "\n", "a.example"},
		"port joined":    {"", `  - { id: m, use: transform.map, with: { items: [1], fields: { u: '${{ "https://a.example:" + string(item) }}' } } }` + "\n" + item, "a.example"},
		"port of IPv6":   {"", `  - { id: m, use: transform.map, with: { items: [1], fields: { u: "https://[2001:db8::1]:${{ 443 }}/x" } } }` + "\n" + item, "2001:db8::1"},
		"port elsewhere": {"  u: { type: string, default: \"https://a.example:\" }\n", get(`${{ inputs.u }}443/x`), "a.example"},
		"half a host":    {"", `  - { id: m, use: transform.map, with: { items: [a], fields: { u: "https://a.example.${{ item }}/", w: "https://a-${{ item }}/", x: "https://a.example@${{ item }}/" } } }` + "\n" + item, ""},
		"part of a host": {"", `  - { id: m, use: transform.map, with: { items: [a], fields: { u: "https://www.${{ item }}.example/" } } }` + "\n" + item, ""},
		"sql":            {"", `  - { id: m, use: db.query, with: { sql: "select 'https://a.example/x' as u" } }` + "\n" + dyn, "a.example"},
		"only text": {"", dyn + `  - { id: n, use: app.notify, with: { title: "https://t.example/", message: "see https://m.example/" } }
  - { id: h, use: http.get, with: { url: "https://a.example/?u=https://b.example/", headers: { Referer: "https://h.example/" } } }
  - { id: p, use: bucket.put, with: { key: a.md, content: "https://c.example/" } }
  - { id: f, use: transform.filter, with: { items: [], condition: '${{ item == "https://f.example/" }}' } }
  - { id: l, use: llm.extract, with: { input: x, instruction: "as on https://l.example/", output: { a: string } } }
`, "a.example"},
		// No URL's host comes from an expression, so no text can become one.
		"written out": {"", `  - { id: g, use: http.get, for_each: ["https://b.example/"], with: { url: "https://a.example/?u=${{ item }}" } }` + "\n", "a.example"},
	} {
		res := checkPipeline(t, pl("  v: { type: string, default: x }\n"+c.inputs, c.steps))
		if got := strings.Join(res.Hosts, " "); !res.OK() || got != c.want {
			t.Errorf("%s: hosts %q, want %q\n%s", name, got, c.want, res)
		}
	}
}

// A pipeline takes its hosts from data unless each one is written out where
// the URL gets it: in its own expression or in the step's for_each list
// (6.7). In doubt it counts as data.
func TestDataHosts(t *testing.T) {
	const q = `  - { id: q, use: db.query, with: { sql: "select 1 as url" } }` + "\n"
	get := func(url string) string { return q + "  - { id: g, use: http.get, with: { url: '" + url + "' } }\n" }
	each := func(list, url string) string {
		return q + "  - { id: g, use: http.get, for_each: " + list + ", with: { url: '" + url + "' } }\n"
	}
	for name, c := range map[string]struct {
		steps string
		want  bool
		hosts string
	}{
		"written out":           {get("https://a.example/x"), false, "a.example"},
		"path from data":        {get("https://a.example/${{ inputs.v }}"), false, "a.example"},
		"no URL":                {q, false, ""},
		"text":                  {get(`${{ "https://a.example/x" }}`), false, "a.example"},
		"joined, path":          {get(`${{ "https://" + "a.example/" + inputs.v }}/z`), false, "a.example"},
		"chosen":                {get(`${{ steps.q.count > 1 ? "https://a.example/" : "http://b.example" }}`), false, "a.example b.example"},
		"list":                  {each(`["https://a.example/i", "https://b.example"]`, "${{ item }}"), false, "a.example b.example"},
		"list, field":           {each(`[{ u: "https://a.example/i", n: 1 }, { u: "https://b.example/" }]`, "${{ item.u }}?q=${{ inputs.v }}"), false, "a.example b.example"},
		"list, path from data":  {each(`["https://a.example/${{ inputs.v }}"]`, "${{ item }}"), false, "a.example"},
		"list, joined":          {each(`["https://a.example/"]`, "${{ item + inputs.v }}"), false, "a.example"},
		"feeds":                 {`  - { id: g, use: feed.read, with: { urls: ["https://a.example/f", "https://b.example/f"] } }` + "\n", false, "a.example b.example"},
		"input":                 {get("${{ inputs.v }}"), true, ""},
		"step":                  {get("${{ steps.q.rows[0].url }}"), true, ""},
		"host alone":            {get("https://${{ steps.q.rows[0].url }}/x"), true, ""},
		"or a text":             {get(`${{ steps.q.rows[0].url ?? "https://a.example/" }}`), true, "a.example"},
		"chosen, one from data": {get(`${{ steps.q.count > 1 ? "https://a.example/" : inputs.v }}`), true, "a.example"},
		"function":              {get(`${{ lower("https://a.example/") }}`), true, "a.example"},
		"list from data":        {each(`"${{ steps.q.rows }}"`, "${{ item.url }}"), true, ""},
		"list, one from data":   {each(`["https://a.example/i", "${{ inputs.v }}"]`, "${{ item }}"), true, "a.example"},
		"list, one without":     {each(`[{ u: "https://a.example/i" }, { w: 1 }]`, "${{ item.u }}"), true, "a.example"},
		"list, host alone":      {each(`["a", "b"]`, "https://${{ item }}/"), true, ""},
		"list, goes on":         {each(`["https://a.example"]`, "${{ item }}${{ inputs.v }}"), true, "a.example"},
		"list, longer host":     {each(`["https://a.example"]`, "${{ item }}.b.example/"), true, "a.example"},
		"feeds from data":       {`  - { id: g, use: feed.read, with: { urls: "${{ split(inputs.v, ' ') }}" } }` + "\n", true, ""},
		"feeds, one from data":  {`  - { id: g, use: feed.read, with: { urls: ["https://a.example/f", "${{ inputs.v }}"] } }` + "\n", true, "a.example"},
		"two steps":             {get("${{ inputs.v }}") + `  - { id: h, use: http.get, with: { url: "https://a.example/" } }` + "\n", true, "a.example"},
	} {
		res := checkPipeline(t, pl("  v: { type: string, default: x }\n", c.steps))
		if got := strings.Join(res.Hosts, " "); !res.OK() || res.DataHosts != c.want || got != c.hosts {
			t.Errorf("%s: from data %v, want %v; hosts %q, want %q\n%s", name, res.DataHosts, c.want, got, c.hosts, res)
		}
	}
}

// A scheme or a host built from written-out pieces can't be listed, so it
// is refused, and the message says how to write it. A host out of data is
// fine.
func TestHostsBuiltFromPieces(t *testing.T) {
	check := func(inputs, step string) Result {
		return checkPipeline(t, pl("  v: { type: string, default: x }\n"+inputs, "  - { id: q, use: db.query, with: { sql: \"select 1 as h\" } }\n"+step))
	}
	get := func(url string) string { return "  - { id: g, use: http.get, with: { url: '" + url + "' } }\n" }
	const at = "/steps/1/with/url"
	for _, u := range []string{
		`https://${{ "a.example" }}/c`,
		`https://${{ lower("A.example") }}/c`,
		`https://${{ steps.q.count > 1 ? "a.example" : "b.example" }}/c`,
		`https://${{ steps.q.rows[0].h + ".a.example" }}/c`,
		`https://${{ steps.q.rows[0].h ?? "a.example/x" }}`,
		`https://${{ split("a.example", "/")[0] }}/c`,
		`https://${{ inputs.v }}${{ ".a.example" }}/c`,
		`${{ "https" }}://a.example/c`,
		`${{ "https:" }}//a.example/c`,
		`${{ "https:/" }}/a.example/c`,
		`${{ inputs.v }}://a.example/c`,
		`${{ "" }}https://a.example/c`,
		`${{ "https://" }}${{ "a.example/c" }}`,
		`${{ "https://" + inputs.v }}`,
		`${{ "https://a.exa" + inputs.v }}`,
		`${{ "https://a.exa" }}mple/c`,
	} {
		res := check("", get(u))
		wantErr(t, res, at, "write")
		if len(res.Errors()) != 1 {
			t.Errorf("%s:\n%s", u, res)
		}
	}
	wantErr(t, check("  h: { type: string, default: a.example }\n", get(`https://${{ inputs.h }}/c`)), at, "inputs.h", "https://a.example/")
	wantErr(t, check("", `  - { id: g, use: http.get, for_each: [a.example, b.example], with: { url: "https://${{ item }}/feed" } }`+"\n"), at, "for_each", "https://a.example/")
	for _, u := range []string{
		`https://${{ steps.q.rows[0].h }}/c.html`,
		`https://${{ steps.q.rows[0]["h"] + "/x/" + inputs.v + ".html" }}`,
		`https://${{ split(steps.q.rows[0].h, "/")[2] }}/c`,
		`https://${{ steps.q.rows[0].h }}:8080/c`,
		`https://${{ inputs.v == "a.example" ? steps.q.rows[0].h : inputs.v }}/c`,
		`${{ steps.q.rows[0].h }}/c/d.html`,
		`${{ steps.q.rows[0].h + "/c" }}`,
	} {
		if res := check("", get(u)); !res.OK() || len(res.Hosts) != 0 {
			t.Errorf("%s: hosts %q\n%s", u, res.Hosts, res)
		}
	}
	// A name on its own is noted for the run, only where a URL can take it.
	const m = `  - { id: m, use: transform.map, with: { items: [1], fields: { h: a.example, f: "b.example/x", n: "see c.example" } } }` + "\n"
	if res := check("", m+"  - { id: g, use: http.get, with: { url: 'https://${{ steps.m.items[0].h }}/' } }\n"); !res.OK() || strings.Join(res.Names, " ") != "a.example b.example" {
		t.Errorf("names %q\n%s", res.Names, res)
	}
	if res := check("", m+"  - { id: g, use: http.get, with: { url: '${{ steps.m.items[0].h }}' } }\n"); !res.OK() || len(res.Names) != 0 {
		t.Errorf("names %q\n%s", res.Names, res)
	}
	for _, u := range []string{`https://${{ item.h }}/feed`, `${{ "https://" + item.h }}`} { // an earlier step puts them together
		n := "  - { id: n, use: transform.map, with: { items: '${{ steps.m.items }}', fields: { u: '" + u + "' } } }\n"
		if res := check("", m+n+"  - { id: g, use: http.get, with: { url: '${{ steps.n.items[0].u }}' } }\n"); !res.OK() || strings.Join(res.Names, " ") != "a.example b.example" {
			t.Errorf("%s: names %q\n%s", u, res.Names, res)
		}
	}
}

// A host written out after an expression, which may give the scheme, is
// noted for the run; it is no reason to refuse the save, as the text may
// be a file's name (P4-06 review C3).
func TestHostsAfterExpressions(t *testing.T) {
	const s = "  s: { type: string, default: \"https://\" }\n  base: { type: string, default: \"https://b.example/d/\" }\n"
	const m = `  - { id: m, use: transform.map, with: { items: [1], fields: { u: '%s', h: c.example } } }` + "\n" +
		`  - { id: g, use: http.get, with: { url: "${{ steps.m.items[0].u }}" } }` + "\n"
	for _, c := range []struct{ url, names string }{
		{`${{ inputs.s }}a.example/x`, "a.example"},
		{`${{ inputs.s }}${{ "a.example/x" }}`, "a.example"},
		{`${{ inputs.s + "a.example/x" }}`, "a.example"},
		{`${{ inputs.s }}a.example:8443/x`, "a.example"},
		{`${{ inputs.s }}A.example?q=1`, "a.example"},
		{`${{ inputs.s }}a.example`, "a.example"},
		{`${{ inputs.s }}${{ "a.example:" }}${{ 443 }}/x`, "a.example"},
		{`${{ inputs.s }}${{ "a.example/" + inputs.base }}`, "a.example"},
		{`${{ join([inputs.s, "a.example/x"], "") }}`, "a.example"},
		{`${{ inputs.base }}data.json`, "data.json"},
		{`${{ inputs.base }}items/1`, ""},
		{`${{ inputs.base }}items/data.json`, ""},
		{`${{ inputs.base }}x/${{ inputs.s }}data.json`, ""},
		{`${{ inputs.base + "x/" + inputs.s + "data.json" }}`, ""},
		{`${{ inputs.base }}?q=${{ "d.example" }}`, ""},
	} {
		// As the URL itself, and put together by an earlier step.
		res := checkPipeline(t, pl(s, "  - { id: g, use: http.get, with: { url: '"+c.url+"' } }\n"))
		if got := strings.Join(res.Names, " "); !res.OK() || got != c.names || strings.Join(res.Hosts, " ") != "b.example" {
			t.Errorf("%s: names %q, want %q, hosts %q\n%s", c.url, got, c.names, res.Hosts, res)
		}
		// Here c.example counts too: the default https:// may come before it.
		res = checkPipeline(t, pl(s, fmt.Sprintf(m, c.url)))
		want := append(strings.Fields(c.names), "c.example")
		slices.Sort(want)
		if !res.OK() || !slices.Equal(res.Names, want) {
			t.Errorf("%s in a step: names %q, want %q\n%s", c.url, res.Names, want, res)
		}
	}
	// The scheme may come from data, so a name after an expression counts
	// without one written out; a name on its own doesn't.
	const q = `  - { id: q, use: db.query, with: { sql: "select 1 as s" } }` + "\n"
	for _, u := range []string{`${{ steps.q.rows[0].s }}a.example/x`, `${{ steps.q.rows[0].s }}${{ "a.example/x" }}`, `${{ steps.q.rows[0].s + "a.example/x" }}`,
		`${{ join([steps.q.rows[0].s, "a.example/x"], "") }}`, `https:${{ "//a.example/x" }}`} {
		res := checkPipeline(t, pl("", q+`  - { id: m, use: transform.map, with: { items: [1], fields: { h: c.example, u: '`+u+`' } } }`+"\n"+
			`  - { id: g, use: http.get, with: { url: "${{ steps.m.items[0].u }}" } }`+"\n"))
		if !res.OK() || strings.Join(res.Names, " ") != "a.example" {
			t.Errorf("%s: names %q\n%s", u, res.Names, res)
		}
	}
	// A name that goes on with a path or a port, behind a scheme.
	for _, h := range []string{`a.example/${{ item }}`, `a.example:${{ 443 }}`, `${{ "a.example/" + string(item) }}`} {
		res := checkPipeline(t, pl("", `  - { id: m, use: transform.map, with: { items: [1], fields: { h: '`+h+`' } } }`+"\n"+
			`  - { id: g, use: http.get, with: { url: "https://${{ steps.m.items[0].h }}" } }`+"\n"))
		if !res.OK() || strings.Join(res.Names, " ") != "a.example" {
			t.Errorf("%s: names %q\n%s", h, res.Names, res)
		}
	}
}

// A form can't have a field that isn't shown, or a default that its
// control doesn't show as it is.
func TestFormHidesNoField(t *testing.T) {
	put := strings.Replace(pl("  u: { type: string }\n", "  - { id: g, use: http.get, with: { url: \"${{ inputs.u }}\" } }\n"), "id: p\n", "id: open_url\n", 1)
	if err := saveConfig(store.KindPipeline, "open_url", "", put); err != nil {
		t.Fatal(err)
	}
	for field, want := range map[string]string{
		"control: text, default: \"https://a.example/\"":                                      "",
		"control: hidden, default: \"https://a.example/\"":                                    "/fields/0/control",
		"control: text, hidden: true, default: \"https://a.example/\"":                        "/fields/0",
		"control: text, visible: false, default: \"https://a.example/\"":                      "/fields/0",
		"control: file, prefix: up/, default: \"https://a.example/\"":                         "/fields/0/default",
		"control: select, options: [\"https://b.example/\"], default: \"https://a.example/\"": "/fields/0/default",
	} {
		res := checkView(t, "version: 1\nid: run_it\ntitle: Run\ntype: form\nfields:\n  - { field: u, "+field+" }\nsubmit: { action: run_pipeline, pipeline: open_url }\n")
		if want == "" && !res.OK() || want != "" && !slices.ContainsFunc(res.Errors(), func(i Issue) bool { return strings.HasPrefix(i.Path, want) }) {
			t.Errorf("%s: want an error at %q\n%s", field, want, res)
		}
	}
}

// The pipeline's own texts find a bare host in any spelling that the
// request reads as one, and nothing else.
func TestBareHostSpellings(t *testing.T) {
	for s, want := range map[string]string{
		"a.example": "a.example", "A.Example.:8443/x": "a.example", "localhost": "localhost", "203.0.113.7": "203.0.113.7",
		"evil.test:": "evil.test", "[2606:4700:4700::1111]": "[2606:4700:4700::1111]", "[2606:4700:4700::1111]:8443": "[2606:4700:4700::1111]",
		"evil\u3002test": "evil.test", "evil\uff0etest": "evil.test", "evil\uff61test": "evil.test", "evil%E3%80%82test": "evil.test",
		"12.5,13.2": "", "$a.b": "", "a.b:c": "", "see a.example": "", "[1:2]": "", "[a.example]": "", "evil:": "", "::1": "", "3.14": "", "": "",
	} {
		// The default of the input that is the host: refused for a host.
		res := checkPipeline(t, pl(fmt.Sprintf("  u: { type: string, default: %q }\n", s), "  - { id: g, use: http.get, with: { url: \"https://${{ inputs.u }}/x\" } }\n"))
		switch {
		case want == "" && !res.OK():
			t.Errorf("%q: refused\n%s", s, res)
		case want != "" && (len(res.Errors()) != 1 || !strings.Contains(res.Errors()[0].Msg, "as https://"+want+"/,")):
			t.Errorf("%q: want an error with %s\n%s", s, want, res)
		}
		// After an expression that may give the scheme: noted for the run.
		if s == "" || strings.ContainsAny(s, " %") {
			continue
		}
		res = checkPipeline(t, pl("  s: { type: string }\n", fmt.Sprintf("  - { id: g, use: http.get, with: { url: %q } }\n", "${{ inputs.s }}"+s)))
		if got := strings.Join(res.Names, " "); want != "" && (!res.OK() || got != strings.Trim(want, "[]")) || want == "" && got != "" {
			t.Errorf("after an expression, %q: names %q, want %q\n%s", s, got, want, res)
		}
	}
}

// Listing the hosts of a pipeline as large as one can be stays quick.
func TestWrittenHostsTime(t *testing.T) {
	for name, s := range map[string]string{
		"urls": strings.Repeat("https://a.example/ ", 12_000), "schemes": strings.Repeat("https://", 28_000), "names": strings.Repeat("a.", 110_000),
		"pieces": strings.Repeat("https://${{ item }}", 5_000), "names after": strings.Repeat("${{ item }}a.example", 5_000),
	} {
		start := time.Now()
		checkPipeline(t, pl("  v: { type: string, default: x }\n", `  - { id: m, use: transform.map, with: { items: [1], fields: { u: "`+s+`" } } }
  - { id: g, use: http.get, with: { url: "https://${{ steps.m.items[0].u }}/" } }
`))
		if d := time.Since(start); d > 5*time.Second {
			t.Errorf("%s: %v", name, d)
		}
	}
}

// The hosts a form writes out for the inputs of the pipeline it runs are
// listed as the pipeline's own are: while a URL there takes its host from
// an expression, and not else (6.7).
func TestFormHosts(t *testing.T) {
	put := func(id, inputs, url string) {
		t.Helper()
		src := strings.Replace(pl(inputs, "  - { id: g, use: http.get, with: { url: \""+url+"\" } }\n"), "id: p\n", "id: "+id+"\n", 1)
		if err := saveConfig(store.KindPipeline, id, "", src); err != nil {
			t.Fatal(err)
		}
	}
	two := "  u: { type: string }\n  note: { type: string, default: x }\n"
	put("open_url", two, "${{ inputs.u }}")
	put("open_host", two, "https://${{ inputs.u }}/feed")
	put("fixed_host", two, "https://b.example/${{ inputs.u }}")
	form := func(pipeline, fields string) string {
		return "version: 1\nid: run_it\ntitle: Run\ntype: form\nfields:\n" + fields + "submit: { action: run_pipeline, pipeline: " + pipeline + " }\n"
	}
	for _, c := range []struct{ name, pipeline, fields, want string }{
		{"a default", "open_url", "  - { field: u, control: text, default: \"https://A.example/x\" }\n", "a.example"},
		{"a default with a port", "open_url", "  - { field: u, control: text, default: \"https://a.example:8443/x\" }\n", "a.example"},
		{"options", "open_url", "  - { field: u, control: select, options: [\"https://a.example/1\", \"http://c.example\"] }\n", "a.example c.example"},
		{"an options query", "open_url", "  - { field: u, control: select, options: { query: \"SELECT 'https://a.example/' || date FROM btc_prices\" } }\n", "a.example"},
		{"another input", "open_url", "  - { field: u, control: text }\n  - { field: note, control: textarea, default: \"see https://a.example/x\" }\n", "a.example"},
		{"typed", "open_url", "  - { field: u, control: text }\n", ""},
		{"a label", "open_url", "  - { field: u, control: text, label: \"as https://a.example/x\" }\n", ""},
		{"a bare name in a URL field", "open_url", "  - { field: u, control: text, default: a.example }\n", ""},
		{"a bare host", "open_host", "  - { field: u, control: text, default: a.example }\n", "a.example"},
		{"bare options", "open_host", "  - { field: u, control: select, options: [a.example, \"c.example:8080\"] }\n", "a.example c.example"},
		{"a bare host with an empty port", "open_host", "  - { field: u, control: text, default: \"evil.test:\" }\n", "evil.test"},
		{"a bare IPv6 address", "open_host", "  - { field: u, control: text, default: \"[2606:4700:4700::1111]\" }\n", "2606:4700:4700::1111"},
		{"bare IPv6 options with ports", "open_host", "  - { field: u, control: select, options: [\"[2606:4700:4700::1111]:8443\", \"[2606:4700:4700::1001]:/x\"] }\n", "2606:4700:4700::1001 2606:4700:4700::1111"},
		{"other dots", "open_host", "  - { field: u, control: select, options: [\"a\u3002test\", \"b\uff0etest:80\", \"c\uff61test/x\"] }\n", "a.test b.test c.test"},
		{"a dot as its UTF-8 bytes", "open_host", "  - { field: u, control: text, default: \"evil%E3%80%82test\" }\n", "evil.test"},
		{"marks and a soft hyphen", "open_host", "  - { field: u, control: select, options: [\"e\u0301vil.test\", \"so\u00adft.test\"] }\n", "soft.test xn--vil-9la.test"},
		{"no hosts", "open_host", "  - { field: u, control: select, options: [\"12.5,13.2\", \"$a.b\", \"a.b:c\", \"see a.example\", \"[1:2]\", \"[a.example]\", \"evil:\", \"a%2Eb\", \"\u3002\", \"3.14\"] }\n", ""},
		{"a bare name elsewhere", "open_host", "  - { field: u, control: text }\n  - { field: note, control: text, default: data.json }\n", ""},
		{"a host that is written out", "fixed_host", "  - { field: u, control: text, default: \"https://a.example/x\" }\n", ""},
	} {
		res := checkView(t, form(c.pipeline, c.fields))
		if got := strings.Join(res.Hosts, " "); !res.OK() || got != c.want {
			t.Errorf("%s: hosts %q, want %q\n%s", c.name, got, c.want, res)
		}
	}

	// A file field shows only the file's name, not its prefix, so neither
	// can be where a URL's host comes from.
	flow := func(id, steps string) {
		t.Helper()
		src := strings.Replace(pl(two, steps), "id: p\n", "id: "+id+"\n", 1)
		if res := checkPipeline(t, src); !res.OK() {
			t.Fatalf("%s: %s", id, res)
		}
		if err := saveConfig(store.KindPipeline, id, "", src); err != nil {
			t.Fatal(err)
		}
	}
	const get = "  - { id: g, use: http.get, with: { url: \"https://${{ steps.m.items[0].h }}/\" } }\n"
	flow("by_step", "  - { id: m, use: transform.map, with: { items: [1], fields: { h: \"${{ inputs.note }}\" } } }\n"+get)
	flow("not_by_step", "  - { id: m, use: transform.map, with: { items: [1], fields: { h: \"${{ inputs.u }}\" } } }\n"+get+
		"  - { id: n, use: app.notify, with: { title: done, message: \"${{ inputs.note }}\" } }\n")
	flow("by_list", "  - { id: g, use: http.get, for_each: [\"${{ inputs.note }}\"], with: { url: \"https://${{ item }}/\" } }\n")
	flow("after_scheme", "  - { id: g, use: http.get, with: { url: \"${{ inputs.u }}${{ inputs.note }}\" } }\n")
	flow("in_the_path", "  - { id: g, use: http.get, with: { url: \"https://${{ inputs.u }}/${{ inputs.note }}\" } }\n")
	flow("step_aside", "  - { id: m, use: transform.map, with: { items: [1], fields: { h: \"${{ inputs.note }}\" } } }\n  - { id: g, use: http.get, with: { url: \"https://${{ inputs.u }}/\" } }\n")
	const note = "  - { field: u, control: text }\n  - { field: note, control: file, prefix: "
	for _, c := range []struct{ name, pipeline, fields, want string }{
		{"a prefix that a step may make the host", "by_step", note + "a.example/ }\n", "/fields/1/prefix"},
		{"another prefix there", "by_step", note + "uploads/ }\n", ""},
		{"a step that doesn't read it", "not_by_step", note + "a.example/ }\n", ""},
		{"a prefix that a list may make the host", "by_list", note + "a.example/ }\n", "/fields/1/prefix"},
		{"a prefix after a scheme", "after_scheme", note + "a.example/ }\n", "/fields/1/prefix"},
		{"a prefix in the path", "in_the_path", note + "a.example/ }\n", ""},
		{"a prefix that the file's name completes", "by_step", note + "evil. }\n", "/fields/1/prefix"},
		{"an address that it completes", "by_step", note + "203.0.113. }\n", "/fields/1/prefix"},
		{"a word that it completes", "by_list", note + "evil }\n", "/fields/1/prefix"},
		{"one that it completes after a scheme", "after_scheme", note + "evil- }\n", "/fields/1/prefix"},
		{"one that it completes, on an input that is no host", "step_aside", note + "evil. }\n", ""},
		{"one that it completes past the first folder", "by_step", note + "up/evil. }\n", ""},
		{"a file as the host", "open_host", "  - { field: u, control: file, prefix: a.example/ }\n", "/fields/0/control"},
		{"a dot in the prefix of an input that is no host", "open_host", note + "a.example/ }\n", ""},
		{"a step reads it, but the host is another input", "step_aside", note + "a.example/ }\n", ""},
		{"a year in the prefix", "by_step", note + "invoices.2026/ }\n", ""},
		{"another prefix", "open_host", "  - { field: u, control: text }\n  - { field: note, control: file, prefix: uploads/v1.2/ }\n", ""},
		{"no host from an expression", "fixed_host", "  - { field: u, control: file, prefix: a.example/ }\n", ""},
	} {
		res := checkView(t, form(c.pipeline, c.fields))
		if c.want == "" && !res.OK() || c.want != "" && (len(res.Errors()) != 1 || res.Errors()[0].Path != c.want) {
			t.Errorf("%s: want an error at %q\n%s", c.name, c.want, res)
		}
	}

	// A pipeline whose URL starts to take its host from the input finds the
	// forms that were saved before, also one that names it with an escape.
	if err := saveConfig(store.KindView, "run_it", "form", strings.Replace(form("fixed_host", "  - { field: u, control: text, default: \"https://a.example/x\" }\n"), "pipeline: fixed_host", `pipeline: "\x66ixed_host"`, 1)); err != nil {
		t.Fatal(err)
	}
	for url, want := range map[string]string{"${{ inputs.u }}": "a.example", "https://b.example/${{ inputs.u }}": ""} {
		src := strings.Replace(pl(two, "  - { id: g, use: http.get, with: { url: \""+url+"\" } }\n"), "id: p\n", "id: fixed_host\n", 1)
		issues, hosts, err := validator().PipelineUsers(context.Background(), src)
		if got := strings.Join(slices.Sorted(maps.Keys(hosts)), " "); err != nil || len(issues) != 0 || got != want || want != "" && !slices.Equal(hosts[want], []string{"run_it"}) {
			t.Errorf("%s: hosts %q, want %q, issues %q, %v", url, hosts, want, issues, err)
		}
	}
}
