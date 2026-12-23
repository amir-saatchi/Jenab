package view

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/limit"
	"github.com/amir-saatchi/jenab/internal/store"
)

// dailyBTC is SPEC 9.2's pipeline.
const dailyBTC = `version: 1
id: daily_btc
description: Daily BTC price and the 5 news items most likely to affect it
trigger:
  schedule: "0 8 * * *"
  timezone: UTC
  catch_up: once
  manual: true
steps:
  - id: price
    use: http.get
    with:
      url: https://api.example.com/btc/daily

  - id: save_price
    use: db.insert
    with:
      table: btc_prices
      on_conflict: update
      row:
        date: ${{ today() }}
        price: ${{ steps.price.json.close }}

  - id: keywords
    use: db.query
    with:
      sql: SELECT keyword FROM watch_keywords

  - id: news
    use: feed.read
    with:
      urls:
        - https://news.example.com/crypto/rss
        - https://markets.example.org/feed.xml
      match: ${{ map(steps.keywords.rows, .keyword) }}
      since: 1d
      limit: 40

  - id: top5
    use: llm.select
    with:
      items: ${{ steps.news.items }}
      count: 5
      instruction: Pick the items most likely to affect the Bitcoin price today.
      add: { reason: string }

  - id: news_rows
    use: transform.map
    with:
      items: ${{ steps.top5.items }}
      fields:
        url: ${{ item.url }}
        title: ${{ item.title }}
        reason: ${{ item.reason }}
        date: ${{ today() }}

  - id: save_news
    use: db.insert_many
    with:
      table: btc_news
      on_conflict: skip
      rows: ${{ steps.news_rows.items }}
`

func checkPipeline(t *testing.T, src string) Result {
	t.Helper()
	_, res, err := validator().Pipeline(context.Background(), []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// SPEC 9.2's pipeline validates against 9.1's tables, and the result
// lists the hosts its steps call (step 8).
func TestDailyBTC(t *testing.T) {
	p, res, err := validator().Pipeline(context.Background(), []byte(dailyBTC))
	if err != nil {
		t.Fatal(err)
	}
	wantOK(t, res)
	if p == nil || p.ID != "daily_btc" || len(p.Steps) != 7 || p.Trigger.Schedule != "0 8 * * *" || !p.Trigger.Manual {
		t.Fatalf("parsed %+v", p)
	}
	if want := []string{"api.example.com", "markets.example.org", "news.example.com"}; !slices.Equal(res.Hosts, want) {
		t.Errorf("hosts %v, want %v", res.Hosts, want)
	}
	kind, parsed, res, err := validator().Config(context.Background(), []byte(dailyBTC))
	if err != nil || kind != "pipeline" || !res.OK() {
		t.Fatalf("Config: %v %v %v\n%s", kind, parsed, err, res)
	}
	if got := TriggerText(p.Trigger); got != `schedule "0 8 * * *" (UTC), and manual` {
		t.Errorf("trigger text %q", got)
	}
}

// brokenBTC is dailyBTC with old replaced by new, once.
func brokenBTC(t *testing.T, old, new string) string {
	t.Helper()
	if strings.Count(dailyBTC, old) != 1 {
		t.Fatalf("%q is in daily_btc %d times", old, strings.Count(dailyBTC, old))
	}
	return strings.Replace(dailyBTC, old, new, 1)
}

// A broken copy of daily_btc for each of SPEC 10's checks fails with an
// error at its path, from its step, and no other error but n-1 that
// belong to it (P4-02, done when).
func TestPipelineChecks(t *testing.T) {
	for _, c := range []struct {
		name, old, new string
		step           Step
		path           string
		parts          []string
		n              int
	}{
		// 1. Parse and schema.
		{"yaml", "  catch_up: once\n", "  catch_up: [once\n", StepParse, "", nil, 1},
		{"unknown field", "description:", "colour: red\ndescription:", StepParse, "/colour", []string{"unknown field"}, 1},
		{"catch_up", "catch_up: once", "catch_up: always", StepParse, "/trigger/catch_up", []string{"always is not one of once, skip"}, 1},
		{"no steps", "steps:\n", "stepz:\n", StepParse, "/steps", []string{"is required"}, 2},
		// 2. Steps.
		{"unknown step", "use: http.get", "use: http.fetch", StepSteps, "/steps/0/use", []string{"http.fetch", "http.get"}, 1},
		{"later step", "use: llm.select", "use: llm.decide", StepSteps, "/steps/4/use", []string{"llm.decide"}, 1},
		{"step field", "      url: https://api.example.com/btc/daily", "      link: https://api.example.com/btc/daily", StepSteps, "/steps/0/with/link", []string{"unknown field"}, 2},
		{"duplicate id", "  - id: save_news", "  - id: save_price", StepParse, "/steps/6/id", []string{"steps[1]"}, 1},
		// 3. References.
		{"later step ref", "price: ${{ steps.price.json.close }}", "price: ${{ steps.news.items }}", StepReferences, "/steps/1/with/row/price", []string{`"news"`, "earlier"}, 1},
		{"item outside", "date: ${{ today() }}\n        price:", "date: ${{ item.date }}\n        price:", StepReferences, "/steps/1/with/row/date", []string{"item"}, 1},
		{"input not declared", "count: 5", "count: ${{ inputs.n }}", StepReferences, "/steps/4/with/count", []string{`"n"`, "not declared"}, 1},
		// 4. Schema.
		{"table", "table: btc_prices", "table: btc_price", StepSchema, "/steps/1/with/table", []string{"btc_price", "btc_prices"}, 1},
		{"column", "        price: ${{ steps.price.json.close }}", "        prise: ${{ steps.price.json.close }}", StepSchema, "/steps/1/with/row/prise", []string{"prise", "did you mean price"}, 2},
		{"own table", "table: btc_news", "table: _jenab_views", StepSchema, "/steps/6/with/table", []string{"_jenab_views"}, 1},
		{"map field", "        title: ${{ item.title }}", "        headline: ${{ item.title }}", StepSchema, "/steps/6/with/rows", []string{"headline"}, 2},
		// 5. SQL.
		{"sql", "sql: SELECT keyword FROM watch_keywords", "sql: SELECT keywrd FROM watch_keywords", StepSQL, "/steps/2/with/sql", []string{"keywrd"}, 1},
		{"sql write", "sql: SELECT keyword FROM watch_keywords", "sql: DELETE FROM watch_keywords", StepSQL, "/steps/2/with/sql", nil, 1},
		// 6. Expressions.
		{"syntax", "date: ${{ today() }}\n        price:", "date: ${{ today( }}\n        price:", StepExpressions, "/steps/1/with/row/date", nil, 1},
		{"function", "date: ${{ today() }}\n        price:", "date: ${{ tomorrow() }}\n        price:", StepExpressions, "/steps/1/with/row/date", []string{"tomorrow"}, 1},
		// 7. Trigger.
		{"cron", `schedule: "0 8 * * *"`, `schedule: "0 25 * * *"`, StepTrigger, "/trigger/schedule", []string{"25"}, 1},
		{"zone", "timezone: UTC", "timezone: Mars/Olympus", StepTrigger, "/trigger/timezone", []string{"Mars/Olympus"}, 1},
		{"no trigger", "  schedule: \"0 8 * * *\"\n  timezone: UTC\n  catch_up: once\n  manual: true\n", "  manual: false\n", StepTrigger, "/trigger", nil, 1},
		// 8. Network.
		{"scheme", "url: https://api.example.com/btc/daily", "url: ftp://api.example.com/btc/daily", StepNetwork, "/steps/0/with/url", []string{"http"}, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			res := checkPipeline(t, brokenBTC(t, c.old, c.new))
			if n := max(c.n, 1); len(res.Errors()) != n {
				t.Fatalf("want %d errors, got:\n%s", n, res)
			}
			i := wantErr(t, res, c.path, c.parts...)
			if i.Step != c.step {
				t.Errorf("issue %+v, want step %d", i, c.step)
			}
			if c.step != StepParse && i.Line == 0 {
				t.Errorf("no line: %+v", i)
			}
		})
	}
}

// One copy with errors from several checks gets all of them, in SPEC
// 10's order, each with its line (P4-02, done when).
func TestPipelineManyErrors(t *testing.T) {
	src := dailyBTC
	for old, new := range map[string]string{
		"description:":                            "colour: red\ndescription:",
		`schedule: "0 8 * * *"`:                   `schedule: "0 8 * * mon-sun-x"`,
		"use: http.get":                           "use: http.fetch",
		"table: btc_prices":                       "table: btc_price",
		"sql: SELECT keyword FROM watch_keywords": "sql: SELECT keywrd FROM watch_keywords",
		"https://news.example.com/crypto/rss":     "ftp://news.example.com/crypto/rss",
		"count: 5":                                "count: ${{ 5 + }}",
	} {
		src = strings.Replace(src, old, new, 1)
	}
	res := checkPipeline(t, src)
	wantErr(t, res, "/colour", "unknown field")
	wantErr(t, res, "/trigger/schedule")
	wantErr(t, res, "/steps/0/use", "http.fetch")
	wantErr(t, res, "/steps/1/with/table", "btc_price")
	wantErr(t, res, "/steps/2/with/sql", "keywrd")
	wantErr(t, res, "/steps/3/with/urls/0", "http")
	wantErr(t, res, "/steps/4/with/count")
	wantN(t, res, 7)
	errs := res.Errors()
	if !slices.IsSortedFunc(errs, func(a, b Issue) int { return int(a.Step) - int(b.Step) }) {
		t.Errorf("not in SPEC 10's order:\n%s", res)
	}
	for _, i := range errs {
		if i.Line == 0 {
			t.Errorf("no line: %+v", i)
		}
	}
	if !strings.HasPrefix(res.String(), "7 errors:\n") {
		t.Errorf("result %q", res.String())
	}
}

// pl is a pipeline started by hand, with inputs and steps as YAML.
func pl(inputs, steps string) string {
	s := "version: 1\nid: p\ntrigger: { manual: true }\n"
	if inputs != "" {
		s += "inputs:\n" + inputs
	}
	return s + "steps:\n" + steps
}

// fakeConns are the user's connections, for api.get.
type fakeConns map[string]Connection

func (f fakeConns) Connection(_ context.Context, id string) (Connection, bool, error) {
	c, ok := f[id]
	return c, ok, nil
}

func (f fakeConns) IDs(context.Context) ([]string, error) {
	return slices.Sorted(maps.Keys(f)), nil
}

// Step 8 and the connections seam: written-out hosts are listed, only
// http and https go out, a host that comes from an expression can't take
// headers, and api.get paths stay on the connection's host.
func TestPipelineNetwork(t *testing.T) {
	conns := fakeConns{
		"weather": {ID: "weather", Host: "api.openweathermap.org", Keyed: true, HasKey: true},
		"nokey":   {ID: "nokey", Host: "api.example.com", Keyed: true},
	}
	check := func(src string, c Connections) Result {
		t.Helper()
		v := validator()
		v.Conns = c
		_, res, err := v.Pipeline(context.Background(), []byte(src))
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	city := "  city: { type: string, default: Tehran }\n"

	res := check(pl(city, "  - { id: w, use: api.get, with: { connection: weather, path: \"/data/2.5/weather?q=${{ inputs.city }}\" } }\n"), conns)
	wantOK(t, res)
	res = check(pl(city, "  - { id: w, use: api.get, with: { connection: weather, path: /data } }\n"), nil)
	wantErr(t, res, "/steps/0/with/connection", "no connection weather", "no connections yet")
	res = check(pl(city, "  - { id: w, use: api.get, with: { connection: wether, path: /data } }\n"), conns)
	wantErr(t, res, "/steps/0/with/connection", "no connection wether", "did you mean weather?")
	res = check(pl(city, "  - { id: w, use: api.get, with: { connection: nokey, path: /data } }\n"), conns)
	wantErr(t, res, "/steps/0/with/connection", "no key")
	for _, path := range []string{"data/2.5", "//evil.example.com/x", "/redirect?to=https://evil.example.com"} {
		res = check(pl(city, "  - { id: w, use: api.get, with: { connection: weather, path: \""+path+"\" } }\n"), conns)
		wantErr(t, res, "/steps/0/with/path")
		wantN(t, res, 1)
	}

	res = check(pl("  url: { type: string, default: \"https://example.com\" }\n", "  - { id: g, use: http.get, with: { url: \"${{ inputs.url }}\" } }\n"), nil)
	wantOK(t, res)
	if !slices.Equal(res.Hosts, []string{"example.com"}) { // the default is the pipeline's own text
		t.Errorf("hosts %v", res.Hosts)
	}
	res = check(pl("  url: { type: string, default: \"https://example.com\" }\n", "  - { id: g, use: http.get, with: { url: \"${{ inputs.url }}\", headers: { Accept: text/csv } } }\n"), nil)
	wantErr(t, res, "/steps/0/with/url", "headers")
	res = check(pl("", "  - { id: g, use: http.get, with: { url: \"https://user:pw@example.com/x\" } }\n"), nil)
	wantErr(t, res, "/steps/0/with/url", "user name or password")
	res = check(pl("", "  - { id: g, use: http.get, with: { url: \"file:///etc/passwd\" } }\n"), nil)
	wantErr(t, res, "/steps/0/with/url", "only http and https")
	res = check(pl("", "  - { id: g, use: http.download, with: { url: \"https://files.example.com/a.pdf\", key: \"docs/a.pdf\" } }\n  - { id: h, use: http.get, with: { url: \"https://API.Example.com/x\" } }\n"), nil)
	wantOK(t, res)
	if want := []string{"api.example.com", "files.example.com"}; !slices.Equal(res.Hosts, want) {
		t.Errorf("hosts %v, want %v", res.Hosts, want)
	}
}

// The db steps' checks beyond daily_btc's: a conflict key that isn't
// unique, an update's set and where, and SQL parameters.
func TestPipelineDBSteps(t *testing.T) {
	res := checkPipeline(t, pl("", "  - { id: k, use: db.insert, with: { table: watch_keywords, row: { keyword: ETF }, on_conflict: update, conflict_key: [keyword] } }\n"))
	wantOK(t, res)
	res = checkPipeline(t, pl("", "  - { id: k, use: db.insert, with: { table: btc_news, row: { url: a, date: b, title: c }, on_conflict: update, conflict_key: [title] } }\n"))
	wantErr(t, res, "/steps/0/with/conflict_key")
	res = checkPipeline(t, pl("", "  - { id: k, use: db.insert, with: { table: btc_news, row: { url: a, date: b, title: c, _run_id: x } } }\n"))
	wantErr(t, res, "/steps/0/with/row/_run_id", "filled by the run itself")

	res = checkPipeline(t, pl("", "  - { id: u, use: db.update, with: { table: docs, set: { read: 1 }, where: \"status = :s\", params: { s: new } } }\n"))
	wantOK(t, res)
	res = checkPipeline(t, pl("", "  - { id: u, use: db.update, with: { table: docs, set: { id: 2 }, where: \"status = 'x'\" } }\n"))
	wantErr(t, res, "/steps/0/with/set/id")
	res = checkPipeline(t, pl("", "  - { id: u, use: db.update, with: { table: docs, set: { read: 1 }, where: \"stat = 'x'\" } }\n"))
	wantErr(t, res, "/steps/0/with/where", "stat")
	res = checkPipeline(t, pl("", "  - { id: u, use: db.update, with: { table: docs, set: { read: 1 }, where: \"status = :s\" } }\n"))
	wantErr(t, res, "/steps/0/with/where", ":s has no value")

	res = checkPipeline(t, pl("", "  - { id: q, use: db.query, with: { sql: \"SELECT * FROM btc_prices WHERE date >= :d\", params: { d: \"${{ today() }}\" } } }\n"))
	wantOK(t, res)
	res = checkPipeline(t, pl("", "  - { id: q, use: db.query, with: { sql: \"SELECT * FROM ${{ inputs.t }}\" } }\n"))
	wantErr(t, res, "/steps/0/with/sql", "expression")
}

// Step 7's minimal check, until P4-10's full one replaces CronCheck.
func TestCronCheck(t *testing.T) {
	for _, s := range []string{"0 8 * * *", "*/15 * * * *", "0 9 * * mon-fri", "0 0 1 jan,jul *", "30 6 29 2 *", "0 12 * * 7", "@daily", "5-10/2 0 1-15 * 1"} {
		if err := checkCron(s); err != nil {
			t.Errorf("%q: %v", s, err)
		}
	}
	for _, s := range []string{"", "0 8 * *", "0 8 * * * *", "60 8 * * *", "0 24 * * *", "0 0 0 * *", "0 0 * 13 *", "0 0 * * 8",
		"0 0 30 2 *", "0 0 31 4,6 *", "10-5 * * * *", "0 0 L * *", "0 0 * * 1#2", "CRON_TZ=UTC 0 8 * * *", "@reboot", "@every 5m", "5/10 * * * *"} {
		if err := checkCron(s); err == nil {
			t.Errorf("%q passed", s)
		}
	}
}

// run_pipeline targets validate against the saved pipeline: a form's
// fields are its inputs, with controls that fit their types, and a
// button needs every input to have a default. A deleted pipeline fails
// them (P4-02, done when).
func TestRunPipelineTargets(t *testing.T) {
	ctx := context.Background()
	const refresh = `version: 1
id: refresh_prices
trigger: { manual: true }
inputs:
  coin: { type: string }
  days: { type: number, default: 7 }
steps:
  - { id: g, use: http.get, with: { url: "https://api.example.com/${{ inputs.coin }}?days=${{ inputs.days }}" } }
`
	if _, res, err := validator().Pipeline(ctx, []byte(refresh)); err != nil || !res.OK() {
		t.Fatalf("%v\n%s", err, res)
	}
	if err := saveConfig(store.KindPipeline, "refresh_prices", "", refresh); err != nil {
		t.Fatal(err)
	}
	form := func(fields string) string {
		return "version: 1\nid: run_refresh\ntitle: Refresh\ntype: form\nfields:\n" + fields + "submit: { action: run_pipeline, pipeline: refresh_prices }\n"
	}
	wantOK(t, checkView(t, form("  - { field: coin, control: text, required: true }\n  - { field: days, control: number }\n")))
	wantOK(t, checkView(t, form("  - { field: coin, control: select, options: [btc, eth] }\n")))
	res := checkView(t, form("  - { field: coin, control: text }\n  - { field: dayz, control: number }\n"))
	wantErr(t, res, "/fields/1/field", "dayz", "did you mean days?")
	wantN(t, res, 1)
	res = checkView(t, form("  - { field: coin, control: text }\n  - { field: days, control: checkbox }\n"))
	wantErr(t, res, "/fields/1/control", "number")
	res = checkView(t, form("  - { field: days, control: number }\n"))
	wantErr(t, res, "/fields", "coin")

	res = checkPage(t, page("run1", "  - [ { button: Refresh, run_pipeline: refresh_prices } ]\n"))
	wantErr(t, res, "/rows/1/0/run_pipeline", "coin", "default")
	res = checkView(t, specViews["btc_price_table"]+"actions:\n  - { label: Refresh, run_pipeline: refresh_prices }\n")
	wantErr(t, res, "/actions/0/run_pipeline", "coin")

	// A pipeline with defaults for all its inputs runs from a button.
	if err := saveConfig(store.KindPipeline, "refresh_all", "", strings.NewReplacer("id: refresh_prices", "id: refresh_all", "{ type: string }", "{ type: string, default: btc }").Replace(refresh)); err != nil {
		t.Fatal(err)
	}
	wantOK(t, checkPage(t, page("run2", "  - [ { button: Refresh, run_pipeline: refresh_all } ]\n")))
	res = checkPage(t, page("run3", "  - [ { button: Refresh, open_form: refresh_all } ]\n"))
	wantErr(t, res, "/rows/1/0/open_form", "refresh_all is a pipeline")

	// Deleted, the pipeline fails the form that runs it.
	if _, err := fixture.DeleteConfig(ctx, store.ConfigDelete{Kind: store.KindPipeline, ID: "refresh_prices", Source: id.SourceUser}); err != nil {
		t.Fatal(err)
	}
	res = checkView(t, form("  - { field: coin, control: text }\n"))
	wantErr(t, res, "/submit/pipeline", "no pipeline refresh_prices")
}

// A saved pipeline's IDs are taken: a view can't have one, and validation
// says so before the save.
func TestPipelineSharesIDs(t *testing.T) {
	res := checkPipeline(t, strings.Replace(dailyBTC, "id: daily_btc", "id: btc_today", 1))
	wantErr(t, res, "/id", "btc_today", "view")
}

// A config that isn't a mapping, or isn't YAML, fails step 1 alone.
func TestPipelineNotAMapping(t *testing.T) {
	for _, src := range []string{"- a\n- b\n", "just text\n", "steps: [\n", "42\n"} {
		p, res, err := validator().Pipeline(context.Background(), []byte(src))
		if err != nil || p != nil || res.OK() {
			t.Errorf("%q: %v %v\n%s", src, p, err, res)
		}
		for _, i := range res.Errors() {
			if i.Step != StepParse {
				t.Errorf("%q: %+v", src, i)
			}
		}
	}
	res := checkPipeline(t, pl("", "  - { id: 2x, use: http.get, with: { url: \"https://example.com\" } }\n  - { id: Ab_1, use: http.get, with: { url: \"https://example.com\" } }\n"))
	wantErr(t, res, "/steps/0/id", "is not a step ID")
	wantN(t, res, 1)
}

// A form can't run a pipeline that takes no inputs: a form has fields.
func TestRunFormNoInputs(t *testing.T) {
	res := checkView(t, "version: 1\nid: run_daily\ntitle: Run\ntype: form\nfields:\n  - { field: coin, control: text }\nsubmit: { action: run_pipeline, pipeline: noinputs }\n")
	wantErr(t, res, "/submit/pipeline", "no pipeline noinputs")
	if err := saveConfig(store.KindPipeline, "noinputs", "", strings.Replace(pl("", "  - { id: g, use: http.get, with: { url: \"https://example.com\" } }\n"), "id: p", "id: noinputs", 1)); err != nil {
		t.Fatal(err)
	}
	res = checkView(t, "version: 1\nid: run_daily\ntitle: Run\ntype: form\nfields:\n  - { field: coin, control: text }\nsubmit: { action: run_pipeline, pipeline: noinputs }\n")
	wantErr(t, res, "/fields/0/field", "takes no inputs", "button")
	wantN(t, res, 1)
}

// A db.update's where is one condition: it can't close the brackets it is
// checked in, and its errors are at its own line and column (review item
// 3). It is prepared as the UPDATE the step runs too.
func TestDBUpdateWhere(t *testing.T) {
	upd := func(where string) Result {
		t.Helper()
		return checkPipeline(t, pl("", "  - id: u\n    use: db.update\n    with:\n      table: docs\n      set: { read: 1 }\n      where: "+where+"\n"))
	}
	for _, where := range []string{
		`"id = 1) UNION SELECT 1 WHERE (1"`,
		`"id = :id) OR (1=1"`,
		`"(id = 1"`,
		`"id = 1; DELETE FROM docs"`,
		`"id = 1 /* )"`,
		`"title = 'a"`,
	} {
		res := upd(where)
		wantErr(t, res, "/steps/0/with/where", "condition")
		wantN(t, res, 1)
	}
	// Brackets in strings, quoted names and comments don't count.
	for _, where := range []string{
		`"title = ')' AND (status = 'x')"`,
		`"\"title\" = 'it''s (' -- )\n"`,
		`"note = '/*' AND [status] IN ('a', 'b')"`,
	} {
		wantOK(t, upd(where))
	}
	// The SQL check's place is the condition's, not the query's.
	res := upd(`"status = 'x' AND sqlite_version() = 1"`)
	if i := wantErr(t, res, "/steps/0/with/where", "line 1:"); !strings.Contains(i.Msg, "line 1:18 of the condition") {
		t.Errorf("place: %q", i.Msg)
	}
	// The UPDATE the step runs is prepared, with its set columns; an
	// error of SQLite's is the step's.
	var qs []string
	v := &Validator{Env: recordEnv{ProjectEnv{DB: fixture}, &qs, nil}}
	src := pl("", "  - { id: u, use: db.update, with: { table: docs, set: { read: 1, nope: 2 }, where: \"status = 'x'\" } }\n")
	if _, _, err := v.Pipeline(context.Background(), []byte(src)); err != nil {
		t.Fatal(err)
	}
	if want := []string{"UPDATE \"docs\" SET \"read\" = NULL WHERE (status = 'x'\n)"}; !slices.Equal(qs, want) {
		t.Errorf("prepared %q, want %q", qs, want)
	}
	sqlErr := fixture.PrepareWrite(context.Background(), `UPDATE docs SET x = 1`)
	if sqlErr == nil {
		t.Fatal("preparing an UPDATE of a column that isn't there passed")
	}
	v.Env = recordEnv{ProjectEnv{DB: fixture}, &qs, sqlErr}
	_, res, err := v.Pipeline(context.Background(), []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	wantErr(t, res, "/steps/0/with/where", "x")
	if err := fixture.PrepareWrite(context.Background(), `UPDATE docs SET read = 1 WHERE (id = 2)`); err != nil {
		t.Errorf("preparing a good UPDATE on a reader: %v", err)
	}

}

// recordEnv records the writes it is asked to prepare, failing them with
// err.
type recordEnv struct {
	ProjectEnv
	qs  *[]string
	err error
}

func (e recordEnv) PrepareWrite(_ context.Context, q string) error {
	*e.qs = append(*e.qs, q)
	return e.err
}

// A field that takes a value or an expression takes one expression and
// nothing else: text around it, or two of them, would make it text
// (review item 4).
func TestWholeExpressionFields(t *testing.T) {
	get := func(extra, with string) string {
		return pl("  n: { type: number, default: 5 }\n", "  - id: g\n    use: http.get\n"+extra+"    with: { url: \"https://example.com\""+with+" }\n")
	}
	for _, c := range []struct{ extra, with, path string }{
		{"    if: \"${{ true }} and ${{ false }}\"\n", "", "/steps/0/if"},
		{"    if: \"yes ${{ true }}\"\n", "", "/steps/0/if"},
		{"    for_each: \"${{ [1] }}, ${{ [2] }}\"\n", "", "/steps/0/for_each"},
		{"", ", fail_on_status: \"${{ true }}!\"", "/steps/0/with/fail_on_status"},
	} {
		res := checkPipeline(t, get(c.extra, c.with))
		// Text before the expression fails the schema already; text after it,
		// or between two, the expression check.
		wantErr(t, res, c.path, "expression ${{")
		wantN(t, res, 1)
	}
	wantErr(t, checkPipeline(t, get("    if: \"${{ true }} and ${{ false }}\"\n", "")), "/steps/0/if", "one expression", "nothing else")
	for _, c := range []struct{ extra, with string }{
		{"    if: \" ${{ inputs.n > 1 }}\\n\"\n", ""},
		{"    if: true\n", ""},
		{"", ", fail_on_status: \"${{ inputs.n > 1 }}\""},
		{"", ", headers: { X-Count: \"n=${{ inputs.n }}, again ${{ inputs.n }}\" }"},
	} {
		wantOK(t, checkPipeline(t, get(c.extra, c.with)))
	}
	res := checkPipeline(t, pl("", "  - { id: f, use: feed.read, with: { urls: [\"https://example.com/rss\"], limit: \"${{ 2 }}${{ 3 }}\" } }\n"))
	wantErr(t, res, "/steps/0/with/limit", "one expression")
}

// The cron check refuses what would be stored as it isn't meant (review
// item 8): spaces around it, tabs and line breaks, macros not written as
// SPEC 6.2 lists them, and says why a negative value fails.
func TestCronCheckStrict(t *testing.T) {
	for s, want := range map[string]string{
		"0 0 * * *\n":   "before or after",
		" 0 0 * * *":    "before or after",
		"0 0\t* * *":    "separated by spaces",
		"@Daily":        "not allowed",
		"@DAILY":        "not allowed",
		"-1 * * * *":    "can't be negative",
		"0 -5 * * *":    "can't be negative",
		"0 0 * * mon-x": "three-letter name",
	} {
		err := checkCron(s)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q", s, err, want)
		}
	}
	res := checkPipeline(t, brokenBTC(t, `schedule: "0 8 * * *"`, `schedule: "0 8 * * *\n"`))
	wantErr(t, res, "/trigger/schedule", "before or after")
}

// URLs (review item 7): ports in range, no spaces or control characters,
// a clear message for spaces around the URL, and a host is written out
// whole or comes whole from an expression.
func TestPipelineURLs(t *testing.T) {
	get := func(u string) Result {
		t.Helper()
		return checkPipeline(t, pl("  sub: { type: string, default: api }\n", "  - { id: g, use: http.get, with: { url: \""+u+"\" } }\n"))
	}
	for u, want := range map[string]string{
		"https://example.com:99999/x":        "not a port",
		"https://example.com:0/x":            "not a port",
		"https://example.com/a b":            "spaces",
		"https://example.com/a\\tb":          "control characters",
		" https://example.com/x":             "before or after",
		"https://example.com/x ":             "before or after",
		"https://api.com${{ inputs.sub }}/x": "written out in part",
		"https://api.${{ inputs.sub }}":      "written out in part",
		// An expression, then host text: a host is all written out or
		// all from an expression (second review, item 2).
		"https://${{ inputs.sub }}.trusted.com/":        "goes on with .trusted.com",
		"https://${{ inputs.sub }}${{ inputs.sub }}x?q": "goes on with x",
		"https://${{ inputs.sub }}:80x/":                "goes on with :80x",
	} {
		res := get(u)
		wantErr(t, res, "/steps/0/with/url", want)
		wantN(t, res, 1)
	}
	for _, u := range []string{
		"https://example.com:8443/x",
		"https://${{ inputs.sub }}/x",
		"https://${{ inputs.sub }}:8443/x",
		"https://example.com/${{ inputs.sub }}?q=${{ inputs.sub }}",
		// A }} in a quoted string doesn't end the expression, so the
		// space in it isn't the URL's (item 4).
		"https://example.com/${{ \\\"}} \\\" }}",
		"https://example.com/$${{ x }}",
	} {
		wantOK(t, get(u))
	}
	if res := get("https://example.com:8443/x"); !slices.Equal(res.Hosts, []string{"example.com"}) {
		t.Errorf("hosts %v", res.Hosts)
	}
}

// on_conflict needs something to conflict on, and conflict_key goes with
// skip or update (review item 14). Step IDs can't start with __ (12).
func TestOnConflictAndIDs(t *testing.T) {
	ins := func(with string) Result {
		t.Helper()
		return checkPipeline(t, pl("", "  - { id: k, use: db.insert, with: { "+with+" } }\n"))
	}
	// Migrations give every table a primary key; a table from before them
	// may have none.
	if _, err := store.Do(context.Background(), fixture.DB, limit.Interactive, func(tx *sql.Tx) (struct{}, error) {
		_, err := tx.Exec(`CREATE TABLE notes_log(note TEXT)`)
		return struct{}{}, err
	}); err != nil {
		t.Fatal(err)
	}
	res := ins("table: notes_log, row: { note: a }, on_conflict: skip")
	wantErr(t, res, "/steps/0/with/on_conflict", "no match columns, primary key or unique index")
	wantN(t, res, 1)
	wantOK(t, ins("table: notes_log, row: { note: a }"))
	wantOK(t, ins("table: watch_keywords, row: { keyword: a }, on_conflict: skip"))

	res = ins("table: watch_keywords, row: { keyword: a }, conflict_key: [keyword]")
	wantWarn(t, res, "/steps/0/with/conflict_key", "skip or update", "error (the default)")
	wantN(t, res, 0)
	res = ins("table: watch_keywords, row: { keyword: a }, on_conflict: error, conflict_key: [keyword]")
	wantWarn(t, res, "/steps/0/with/conflict_key", "on_conflict: error")

	res = checkPipeline(t, pl("", "  - { id: __g, use: http.get, with: { url: \"https://example.com\" } }\n"))
	wantErr(t, res, "/steps/0/id", "starts with __")
	wantN(t, res, 1)
	wantOK(t, checkPipeline(t, pl("", "  - { id: _g, use: http.get, with: { url: \"https://example.com\" } }\n")))
}

// A config with a field only pipelines have is taken for a pipeline, so
// its errors are a pipeline's (review item 6).
func TestConfigDetectsPipelines(t *testing.T) {
	for _, src := range []string{
		"version: 1\nid: p\ninputs: { n: { type: number } }\n",
		"version: 1\nid: p\non_error: stop\n",
		"version: 1\nid: p\ntimeout: 5m\n",
	} {
		kind, _, res, err := validator().Config(context.Background(), []byte(src))
		if err != nil || kind != store.KindPipeline {
			t.Errorf("%q: %v %v\n%s", src, kind, err, res)
		}
		wantErr(t, res, "/steps", "is required")
	}
}

// Over 50 steps, the error says to fix that first: the issue cap may hide
// the steps' own errors (review item 11).
func TestTooManySteps(t *testing.T) {
	var b strings.Builder
	for i := range 51 {
		fmt.Fprintf(&b, "  - { id: g%d, use: http.get, with: { url: \"https://example.com\" } }\n", i)
	}
	res := checkPipeline(t, pl("", b.String()))
	wantErr(t, res, "/steps", "fix this first, other errors may follow")
}

// A form or button whose pipeline is saved but doesn't load says the
// pipeline is broken (review item 16).
func TestRunBrokenPipeline(t *testing.T) {
	if err := saveConfig(store.KindPipeline, "unreadable", "", "version: 1\nid: unreadable\nsteps: [\n"); err != nil {
		t.Fatal(err)
	}
	res := checkView(t, "version: 1\nid: run_bad\ntitle: Run\ntype: form\nfields:\n  - { field: coin, control: text }\nsubmit: { action: run_pipeline, pipeline: unreadable }\n")
	wantErr(t, res, "/submit/pipeline", "unreadable is broken")
	wantN(t, res, 1)
}

// An llm step's model goes through the validator's Model check, when it
// has one (review item 15, the seam P4-08 fills).
func TestLLMModelSeam(t *testing.T) {
	src := pl("", "  - { id: s, use: llm.select, with: { items: [a, b], instruction: pick one, count: 1, model: quick } }\n")
	wantOK(t, checkPipeline(t, src))
	v := &Validator{Env: ProjectEnv{DB: fixture}, Model: func(name string) string {
		if name == "fast" {
			return ""
		}
		return "no model alias " + name + "; the aliases are default, fast"
	}}
	_, res, err := v.Pipeline(context.Background(), []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	wantErr(t, res, "/steps/0/with/model", "no model alias quick")

	// A step that names no model uses fast (P4-08).
	noModel := pl("", "  - { id: s, use: llm.extract, with: { input: x, instruction: get it, output: { a: string } } }\n")
	v.Model = func(name string) string { return "no model alias " + name }
	if _, res, err = v.Pipeline(context.Background(), []byte(noModel)); err != nil {
		t.Fatal(err)
	}
	wantErr(t, res, "/steps/0", "the step names no model, so it uses the alias fast (the default for pipeline steps): no model alias fast")
	// A Settings issue keeps its own words, at the step.
	v.Model = func(name string) string { return store.SettingsIssue + "no model is connected for the alias " + name }
	if _, res, err = v.Pipeline(context.Background(), []byte(noModel)); err != nil {
		t.Fatal(err)
	}
	wantErr(t, res, "/steps/0", store.SettingsIssue+"no model is connected for the alias fast")
	// An instruction reads only inputs: data goes in items or input.
	instr := func(steps string) string {
		return "version: 1\nid: p\ntrigger: { manual: true }\ninputs:\n  topic: { type: string, default: btc }\nsteps:\n" +
			"  - { id: a, use: llm.extract, with: { input: x, instruction: get it, output: { t: string } } }\n" + steps
	}
	v.Model = nil
	for _, c := range []struct{ step, want string }{
		{"  - { id: s, use: llm.select, with: { items: [a], instruction: 'pick ${{ steps.a.data.t }}', count: 1 } }\n", "the instruction reads steps.a; an instruction may read only inputs. Data for the model goes in items"},
		{"  - { id: s, use: llm.extract, for_each: '${{ [1, 2] }}', with: { input: x, instruction: 'about ${{ item }}', output: { t: string } } }\n", "the instruction reads item; an instruction may read only inputs. Data for the model goes in input"},
	} {
		_, res, err := v.Pipeline(context.Background(), []byte(instr(c.step)))
		if err != nil {
			t.Fatal(err)
		}
		wantErr(t, res, "/steps/1/with/instruction", c.want)
	}
	_, res, err = v.Pipeline(context.Background(), []byte(instr("  - { id: s, use: llm.select, with: { items: [a], instruction: 'news about ${{ inputs.topic }}', count: 1 } }\n")))
	if err != nil {
		t.Fatal(err)
	}
	wantOK(t, res)
	// add can't name the index field.
	wantErr(t, checkPipeline(t, pl("", "  - { id: s, use: llm.select, with: { items: [a], instruction: pick, count: 1, add: { index: string } } }\n")),
		"/steps/0/with/add/index", "index is the name of each chosen item's place")
}

// A where that is only comments has no condition (second review, item 3).
func TestDBUpdateWhereOnlyComments(t *testing.T) {
	for _, where := range []string{`"-- c"`, `"/* c */"`, `" /* a */ -- b\n "`} {
		res := checkPipeline(t, pl("", "  - id: u\n    use: db.update\n    with:\n      table: docs\n      set: { read: 1 }\n      where: "+where+"\n"))
		wantErr(t, res, "/steps/0/with/where", "needs a condition")
		wantN(t, res, 1)
	}
}
