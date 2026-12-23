package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/expr"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/limit"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/store"
	"github.com/amir-saatchi/jenab/internal/view"
)

// dataEnv is a project with the data steps registered in a catalog of
// their own, and a runner that uses it.
type dataEnv struct {
	*env
	cat      *view.Catalog
	runner   *Runner
	mu       sync.Mutex
	notified []store.Notification
	holds    atomic.Int32
	took     time.Duration // the last call's step, without the evaluation of with
	attempt  int           // the try call gives; 0 is 1
	item     *int          // the for_each item's place call gives; nil for none
}

func newDataEnv(t *testing.T) *dataEnv {
	t.Helper()
	d := &dataEnv{env: newEnv(t, opts{})}
	d.cat = view.BuiltinSteps()
	if err := RegisterDataSteps(d.cat, DataSteps{Notify: func(p *project.Project, n store.Notification) {
		d.mu.Lock()
		d.notified = append(d.notified, n)
		d.mu.Unlock()
	}}); err != nil {
		t.Fatal(err)
	}
	appCtx, cancel := context.WithCancel(context.Background())
	d.runner = New(Deps{Context: appCtx, Projects: d.pm, Steps: d.cat, MaxParallel: 2, Clock: d.clock, Log: d.r.d.Log,
		Location: func() *time.Location { return time.UTC }})
	t.Cleanup(func() { // before the env's own cleanup
		d.runner.Refuse()
		cancel()
		ctx, done := context.WithTimeout(context.Background(), 20*time.Second)
		defer done()
		if err := d.runner.Wait(ctx); err != nil {
			t.Errorf("data runs still going: %v", err)
		}
	})
	return d
}

var testNow = time.Date(2026, 12, 20, 9, 30, 0, 0, time.UTC)

// call runs the step use once, as the runner would, with with evaluated
// and per as its per-item fields. steps are earlier steps' outputs.
func (d *dataEnv) call(use string, with, per map[string]any) (Output, error) {
	d.t.Helper()
	return d.callIn(context.Background(), use, with, per, nil)
}

func (d *dataEnv) callIn(ctx context.Context, use string, with, per map[string]any, steps map[string]any) (Output, error) {
	d.t.Helper()
	rt, ok := d.cat.Runtime(use).(Step)
	if !ok {
		d.t.Fatalf("no runtime for %s", use)
	}
	env, err := expr.NewEnv(expr.Vars{Steps: steps})
	if err != nil {
		d.t.Fatal(err)
	}
	pt := map[string]*expr.Template{}
	for k, v := range per {
		if pt[k], err = expr.CompileTemplate(v, expr.Config{Location: time.UTC}); err != nil {
			d.t.Fatal(err)
		}
	}
	// with goes through the evaluation, as the runner gives it: numbers
	// normalised, expressions evaluated.
	wt, err := expr.CompileTemplate(with, expr.Config{Location: time.UTC})
	if err != nil {
		d.t.Fatal(err)
	}
	w, err := wt.Eval(context.Background(), env)
	if err != nil {
		d.t.Fatal(err)
	}
	in := &Input{Project: d.proj, DB: d.proj.DB, Run: "RTEST", Pipeline: "p", Step: "s", Use: use, Source: id.SourceOf("run", "RTEST"),
		Priority: limit.Background, With: w.(map[string]any), PerItem: pt, Env: env, Attempt: max(1, d.attempt), Now: func() time.Time { return testNow },
		Hold: func() func() {
			d.holds.Add(1)
			return func() {}
		},
		Redact: strings.NewReplacer(testSecret, "[secret:conn]").Replace, Log: d.r.d.Log}
	if d.item != nil {
		in.HasItem, in.ItemIndex = true, *d.item
	}
	start := time.Now()
	o, err := rt.Run(ctx, in)
	d.took = time.Since(start)
	return o, err
}

func (d *dataEnv) out(o Output, err error) map[string]any {
	t := d.t
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := expr.NewEnv(expr.Vars{Steps: map[string]any{"x": o.Values}}); err != nil {
		t.Fatalf("the outputs aren't JSON-like: %v", err)
	}
	return o.Values
}

func asJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// wantErr checks that err contains msg and whether it is permanent.
func wantErr(t *testing.T, err error, msg string, permanent bool) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), msg) {
		t.Fatalf("err %v, want %q", err, msg)
	}
	if IsPermanent(err) != permanent {
		t.Errorf("err %v: permanent %v, want %v", err, IsPermanent(err), permanent)
	}
}

func TestJSONExtract(t *testing.T) {
	d := newDataEnv(t)
	input := map[string]any{"data": []any{
		map[string]any{"name": "btc", "price": 1.5, "tags": []any{"a", "b"}},
		map[string]any{"name": "eth", "price": int64(2), "tags": []any{}},
	}, "odd key": "x", "meta": map[string]any{"name": "list"}}
	cases := []struct{ path, want string }{
		{"$", asJSON(input)},
		{"$.data[0].price", `1.5`},
		{"$.data[-1].name", `"eth"`},
		{"$['odd key']", `"x"`},
		{`$["meta"].name`, `"list"`},
		{"$.data[*].name", `["btc","eth"]`},
		{"$.data[*].tags[*]", `["a","b"]`},
		{"$.data[0,1].price", `[1.5,2]`},
		{"$.data[:1].name", `["btc"]`},
		{"$.data[-1:].name", `["eth"]`},
		{"$..name", `["btc","eth","list"]`}, // object fields in name order
		{"$.data[*].missing", `[]`},
		{"$.meta.*", `["list"]`},
	}
	for _, c := range cases {
		v := d.out(d.call("json.extract", map[string]any{"input": input, "path": c.path}, nil))
		if got := asJSON(v["value"]); got != c.want {
			t.Errorf("%s: %s, want %s", c.path, got, c.want)
		}
	}
	// Text holding JSON is read as JSON.
	v := d.out(d.call("json.extract", map[string]any{"input": ` {"a": [1, 2, 3]}`, "path": "$.a[1]"}, nil))
	if asJSON(v["value"]) != "2" {
		t.Errorf("text input: %v", v)
	}
	v = d.out(d.call("json.extract", map[string]any{"input": "plain", "path": "$"}, nil))
	if v["value"] != "plain" {
		t.Errorf("plain text: %v", v)
	}
	for _, c := range []struct{ path, input, msg string }{
		{"$.data[5]", "", "$.data has 2 elements, so it has no element 5"},
		{"$.nope", "", "$ has no field nope"},
		{"$.data.name", "", "$.data is a list, not an object, so it has no field name"},
		{"data", "", "a JSONPath starts with $"},
		{"$.data[?(@.price > 1)]", "", "filters and scripts aren't supported; use transform.filter"},
		{"$.data[1:2:1]", "", "a slice is [from:to], without a step"},
		{"$.data[x]", "", `"x" is not an index`},
		{"$", "{nope", "input is text that starts with {, so it was read as JSON, but it isn't JSON"},
		{"$.data.0", "", ".0 is not an index; write [0] for a list's element, or ['0'] for a field named 0"},
	} {
		var in any = input
		if c.input != "" {
			in = c.input
		}
		_, err := d.call("json.extract", map[string]any{"input": in, "path": c.path}, nil)
		wantErr(t, err, c.msg, true)
	}
}

func TestTransformMapFilter(t *testing.T) {
	d := newDataEnv(t)
	items := []any{
		map[string]any{"id": "btc", "price": int64(10)},
		map[string]any{"id": "eth", "price": 2.5},
		map[string]any{"id": "sol", "price": int64(0)},
	}
	v := d.out(d.call("transform.map", map[string]any{"items": items},
		map[string]any{"fields": map[string]any{"coin": "${{ upper(item.id) }}", "double": "${{ item.price * 2 }}", "fixed": "x", "label": "${{ item.id }}: ${{ item.price }}"}}))
	if got := asJSON(v["items"]); got != `[{"coin":"BTC","double":20,"fixed":"x","label":"btc: 10"},{"coin":"ETH","double":5,"fixed":"x","label":"eth: 2.5"},{"coin":"SOL","double":0,"fixed":"x","label":"sol: 0"}]` {
		t.Errorf("map: %s", got)
	}
	v = d.out(d.call("transform.filter", map[string]any{"items": items}, map[string]any{"condition": "${{ item.price > 1 }}"}))
	if got := asJSON(v["items"]); got != `[{"id":"btc","price":10},{"id":"eth","price":2.5}]` {
		t.Errorf("filter: %s", got)
	}
	v = d.out(d.call("transform.filter", map[string]any{"items": []any{}}, map[string]any{"condition": "${{ item.x }}"}))
	if asJSON(v["items"]) != "[]" {
		t.Errorf("empty: %v", v)
	}
	// Errors: not a list, a missing field (item 3 has none), a condition
	// that isn't true or false.
	_, err := d.call("transform.map", map[string]any{"items": "text"}, map[string]any{"fields": map[string]any{"a": "${{ item }}"}})
	wantErr(t, err, "items is text, not a list", true)
	_, err = d.call("transform.map", map[string]any{"items": []any{map[string]any{"a": int64(1)}, map[string]any{"a": int64(2)}, map[string]any{}}},
		map[string]any{"fields": map[string]any{"a": "${{ item.a }}"}})
	wantErr(t, err, "item 3", true)
	_, err = d.call("transform.filter", map[string]any{"items": items}, map[string]any{"condition": "${{ item.price }}"})
	wantErr(t, err, "item 1: the condition gave a number, not true or false", true)
	// A stopped step stops evaluating, and the error isn't permanent.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = d.callIn(ctx, "transform.map", map[string]any{"items": items}, map[string]any{"fields": map[string]any{"a": "${{ item.id }}"}}, nil)
	if err == nil || IsPermanent(err) {
		t.Errorf("stopped: %v", err)
	}
}

func TestDBQueryStep(t *testing.T) {
	d := newDataEnv(t)
	d.exec(`CREATE TABLE coins (id TEXT PRIMARY KEY, price REAL, raw BLOB, meta TEXT)`)
	d.exec(`INSERT INTO coins VALUES ('btc', 10.5, x'00ff', '{"a":1}'), ('eth', 2, 'hi', NULL)`)
	v := d.out(d.call("db.query", map[string]any{"sql": "SELECT id, price, raw, meta FROM coins WHERE price > :min ORDER BY id", "params": map[string]any{"min": int64(1)}}, nil))
	if got := asJSON(v); got != `{"count":2,"rows":[{"id":"btc","meta":"{\"a\":1}","price":10.5,"raw":"AP8="},{"id":"eth","meta":null,"price":2,"raw":"hi"}]}` {
		t.Errorf("rows: %s", got)
	}
	// A list param is bound as JSON text.
	v = d.out(d.call("db.query", map[string]any{"sql": "SELECT count(*) AS n FROM coins WHERE id IN (SELECT value FROM json_each(:ids))",
		"params": map[string]any{"ids": []any{"btc", "x"}}}, nil))
	if asJSON(v["rows"]) != `[{"n":1}]` {
		t.Errorf("list param: %v", v)
	}
	_, err := d.call("db.query", map[string]any{"sql": "SELECT * FROM coins WHERE id = :id"}, nil)
	wantErr(t, err, ":id has no value: add id to params", true)
	_, err = d.call("db.query", map[string]any{"sql": "SELECT * FROM coins WHERE id = ?", "params": map[string]any{}}, nil)
	wantErr(t, err, "only :name parameters are bound", true)
	_, err = d.call("db.query", map[string]any{"sql": "SELECT * FROM _jenab_runs"}, nil)
	wantErr(t, err, "_jenab_", true)
	_, err = d.call("db.query", map[string]any{"sql": "SELECT nope FROM coins"}, nil)
	wantErr(t, err, "no such column", true)
	v = d.out(d.call("db.query", map[string]any{"sql": "SELECT id, price AS id FROM coins WHERE id = 'eth'"}, nil))
	if asJSON(v["rows"]) != `[{"id":"eth","id:1":2}]` {
		t.Errorf("a repeated column: %v", asJSON(v))
	}
	_, err = d.call("db.query", map[string]any{"sql": fmt.Sprintf("WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < %d) SELECT i FROM n", DBQueryMax+1)}, nil)
	wantErr(t, err, "more than 10000 rows", true)
}

// opps is a table with match columns (TASK-088) and the pipeline columns.
func (d *dataEnv) opps() {
	d.t.Helper()
	m := store.Migration{Steps: []json.RawMessage{json.RawMessage(`{"op": "create_table", "table": "opps", "columns": [
		{"name": "id", "type": "INTEGER"}, {"name": "title", "type": "TEXT", "not_null": true},
		{"name": "institution", "type": "TEXT"}, {"name": "deadline", "type": "TEXT"}, {"name": "link", "type": "TEXT"},
		{"name": "_run_id", "type": "TEXT"}, {"name": "_fetched_at", "type": "TEXT"}],
		"primary_key": ["id"], "match_on": ["title", "institution"]}`)}}
	if _, err := d.proj.DB.Migrate(d.ctx, id.SourceOf("migration", id.New()), m, store.MigrateOptions{}); err != nil {
		d.t.Fatal(err)
	}
}

func TestDBInsertStep(t *testing.T) {
	d := newDataEnv(t)
	d.opps()
	row := map[string]any{"title": "PhD in Physics", "institution": "Uni A", "deadline": "2027-01-01", "link": "https://a.example/1"}
	v := d.out(d.call("db.insert", map[string]any{"table": "opps", "row": row}, nil))
	if asJSON(v) != `{"id":1,"inserted":1,"skipped":0,"updated":0}` {
		t.Errorf("insert: %v", v)
	}
	if got := queryOne[string](d.env, `SELECT _run_id || ' ' || _fetched_at FROM opps WHERE id = 1`); got != "RTEST 2026-12-20T09:30:00Z" {
		t.Errorf("pipeline columns: %s", got)
	}
	if d.holds.Load() == 0 {
		t.Error("the write didn't hold the step's clock while it waited for the writer")
	}
	// error (the default): the same item fails the step.
	same := map[string]any{"title": "phd in physics!", "institution": "UNI  A", "deadline": "2027-02-02"}
	_, err := d.call("db.insert", map[string]any{"table": "opps", "row": same}, nil)
	wantErr(t, err, "row: ", true)
	wantErr(t, err, "with on_conflict: skip or update a row that is there doesn't fail the step", true)
	// skip: found by the match columns, left as it is, its id given.
	v = d.out(d.call("db.insert", map[string]any{"table": "opps", "row": same, "on_conflict": "skip"}, nil))
	if asJSON(v) != `{"id":1,"inserted":0,"skipped":1,"updated":0}` {
		t.Errorf("skip: %v", v)
	}
	// update: only the columns given change, and the stamp with them.
	d.exec(`UPDATE opps SET _run_id = 'OLD'`)
	v = d.out(d.call("db.insert", map[string]any{"table": "opps", "row": same, "on_conflict": "update"}, nil))
	if asJSON(v) != `{"id":1,"inserted":0,"skipped":0,"updated":1}` {
		t.Errorf("update: %v", v)
	}
	if got := queryOne[string](d.env, `SELECT title || '|' || deadline || '|' || link || '|' || _run_id FROM opps`); got != "PhD in Physics|2027-02-02|https://a.example/1|RTEST" {
		t.Errorf("after the update: %s", got)
	}
	// An update that changes nothing leaves the row, stamp and all.
	d.exec(`UPDATE opps SET _run_id = 'OLD'`)
	v = d.out(d.call("db.insert", map[string]any{"table": "opps", "row": same, "on_conflict": "update"}, nil))
	if asJSON(v) != `{"id":1,"inserted":0,"skipped":1,"updated":0}` || queryOne[string](d.env, `SELECT _run_id FROM opps`) != "OLD" {
		t.Errorf("unchanged update: %v", v)
	}
	// Errors.
	_, err = d.call("db.insert", map[string]any{"table": "opps", "row": "x"}, nil)
	wantErr(t, err, "row is text, not an object of column values", true)
	_, err = d.call("db.insert", map[string]any{"table": "opps", "row": map[string]any{"nope": int64(1)}}, nil)
	wantErr(t, err, "nope", true)
	_, err = d.call("db.insert", map[string]any{"table": "opps", "row": row, "on_conflict": "skip", "conflict_key": "link"}, nil)
	wantErr(t, err, "has match columns", true)
	_, err = d.call("db.insert", map[string]any{"table": "opps", "row": row, "on_conflict": "replace"}, nil)
	wantErr(t, err, "on_conflict is error, skip or update", true)
	// A list or an object value is stored as its JSON text.
	v = d.out(d.call("db.insert", map[string]any{"table": "opps", "row": map[string]any{"title": "T", "link": map[string]any{"u": "x"}}}, nil))
	if queryOne[string](d.env, `SELECT link FROM opps WHERE id = ?`, v["id"]) != `{"u":"x"}` {
		t.Error("object value")
	}
}

func TestDBInsertManyStep(t *testing.T) {
	d := newDataEnv(t)
	d.opps()
	rows := make([]any, 1200)
	for i := range rows {
		rows[i] = map[string]any{"title": fmt.Sprintf("Position %d", i), "institution": "Uni B"}
	}
	// A possible duplicate: one match column the same, the other close.
	rows[1199] = map[string]any{"title": "Position 7", "institution": "Uni B."}       // folds to the same key as rows[7]: merged
	rows[1198] = map[string]any{"title": "Position 8", "institution": "Uni B Berlin"} // close to rows[8]: added, and listed
	v := d.out(d.call("db.insert_many", map[string]any{"table": "opps", "rows": rows, "on_conflict": "skip"}, nil))
	if v["inserted"] != int64(1199) || v["skipped"] != int64(1) {
		t.Errorf("counts: %v", asJSON(map[string]any{"i": v["inserted"], "s": v["skipped"], "u": v["updated"]}))
	}
	if n := queryOne[int](d.env, `SELECT count(*) FROM _jenab_changes WHERE source = 'run:RTEST'`); n != 3 {
		t.Errorf("%d change entries, want one per chunk of 500 (3)", n)
	}
	dups, _ := v["duplicates"].([]any)
	if len(dups) == 0 || !strings.Contains(asJSON(dups), `"row":1198`) || !strings.Contains(asJSON(dups), `"column":"institution"`) {
		t.Errorf("duplicates: %s", asJSON(dups))
	}
	out, _ := d.call("db.insert_many", map[string]any{"table": "opps", "rows": []any{rows[0]}, "on_conflict": "skip"}, nil)
	if !strings.HasPrefix(out.Preview, "inserted 0, updated 0, skipped 1 (compared on the match columns title, institution)") {
		t.Errorf("preview: %s", out.Preview)
	}
	// An empty list writes nothing.
	v = d.out(d.call("db.insert_many", map[string]any{"table": "opps", "rows": []any{}}, nil))
	if asJSON(v) != `{"duplicates":[],"duplicates_truncated":false,"inserted":0,"skipped":0,"updated":0}` {
		t.Errorf("empty: %v", v)
	}
	// A bad row in the second chunk: named in the whole step, after the
	// first chunk was written.
	bad := make([]any, 700)
	for i := range bad {
		bad[i] = map[string]any{"title": fmt.Sprintf("New %d", i)}
	}
	bad[650] = map[string]any{"title": nil}
	_, err := d.call("db.insert_many", map[string]any{"table": "opps", "rows": bad, "on_conflict": "skip"}, nil)
	wantErr(t, err, "after 500 of 700 rows were written: rows[650]", true)
	bad[3] = "x"
	_, err = d.call("db.insert_many", map[string]any{"table": "opps", "rows": bad}, nil)
	wantErr(t, err, "rows[3] is text", true)
	// The retry with skip writes the rest once.
	bad[3] = map[string]any{"title": "New 3"}
	bad[650] = map[string]any{"title": "New 650"}
	v = d.out(d.call("db.insert_many", map[string]any{"table": "opps", "rows": bad, "on_conflict": "skip"}, nil))
	if v["inserted"] != int64(200) || v["skipped"] != int64(500) {
		t.Errorf("the retry: %v %v", v["inserted"], v["skipped"])
	}
}

// A table without match columns is compared on conflict_key, or without
// one on its unique columns, then its primary key.
func TestDBInsertConflictKey(t *testing.T) {
	d := newDataEnv(t)
	d.exec(`CREATE TABLE links (id INTEGER PRIMARY KEY, url TEXT UNIQUE, title TEXT, _fetched_at TEXT)`)
	d.exec(`INSERT INTO links VALUES (1, 'https://a', 'A', NULL)`)
	v := d.out(d.call("db.insert_many", map[string]any{"table": "links", "on_conflict": "update", "conflict_key": []any{"url"},
		"rows": []any{map[string]any{"url": "https://a", "title": "A2"}, map[string]any{"url": "https://b", "title": "B"}}}, nil))
	if v["inserted"] != int64(1) || v["updated"] != int64(1) {
		t.Errorf("conflict_key url: %v", asJSON(v))
	}
	if got := queryOne[string](d.env, `SELECT group_concat(id || url || title || coalesce(_fetched_at, '-'), ';') FROM (SELECT * FROM links ORDER BY id)`); got != "1https://aA22026-12-20T09:30:00Z;2https://bB2026-12-20T09:30:00Z" {
		t.Errorf("rows: %s", got)
	}
	// On the primary key, a taken url is a constraint error.
	_, err := d.call("db.insert", map[string]any{"table": "links", "on_conflict": "skip", "conflict_key": "id", "row": map[string]any{"id": int64(9), "url": "https://a"}}, nil)
	wantErr(t, err, "unique", true)
	_, err = d.call("db.insert", map[string]any{"table": "links", "on_conflict": "skip", "conflict_key": "title", "row": map[string]any{"title": "x"}}, nil)
	wantErr(t, err, "not the primary key of links or the columns of a unique index", true)
	// No conflict_key: the unique columns, then the key.
	v = d.out(d.call("db.insert", map[string]any{"table": "links", "on_conflict": "skip", "row": map[string]any{"url": "https://b"}}, nil))
	if asJSON(v) != `{"id":2,"inserted":0,"skipped":1,"updated":0}` {
		t.Errorf("no key: %v", v)
	}
	// With error, conflict_key isn't used.
	_, err = d.call("db.insert", map[string]any{"table": "links", "conflict_key": "title", "row": map[string]any{"url": "https://b"}}, nil)
	wantErr(t, err, "", true)
}

func TestDBUpdateStep(t *testing.T) {
	d := newDataEnv(t)
	d.exec(`CREATE TABLE items (a TEXT, b INTEGER, status TEXT, n INTEGER, PRIMARY KEY (a, b))`)
	d.exec(`WITH RECURSIVE x(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM x WHERE i < 1199) INSERT INTO items SELECT 'k' || (i % 3), i, 'new', i FROM x`)
	// Updated rows still match the condition: each is updated once.
	v := d.out(d.call("db.update", map[string]any{"table": "items", "set": map[string]any{"status": "seen"},
		"where": "n >= :from -- a comment that runs to the end", "params": map[string]any{"from": int64(100)}}, nil))
	if v["updated"] != int64(1100) {
		t.Errorf("updated %v", v["updated"])
	}
	if queryOne[int](d.env, `SELECT count(*) FROM items WHERE status = 'seen'`) != 1100 || queryOne[int](d.env, `SELECT count(*) FROM _jenab_changes WHERE source = 'run:RTEST'`) != 1 {
		t.Error("rows or change entries")
	}
	if queryOne[int](d.env, `SELECT count(*) FROM _jenab_change_rows r JOIN _jenab_changes c ON c.id = r.change_id WHERE c.source = 'run:RTEST'`) != 1100 {
		t.Error("row entries")
	}
	v = d.out(d.call("db.update", map[string]any{"table": "items", "set": map[string]any{"n": int64(0)}, "where": "status = 'none'"}, nil))
	if v["updated"] != int64(0) {
		t.Errorf("no match: %v", v)
	}
	// Reverting the run puts them back.
	if _, err := d.proj.DB.RevertRun(d.ctx, "RTEST", store.UndoOptions{}); err != nil {
		t.Fatal(err)
	}
	if queryOne[int](d.env, `SELECT count(*) FROM items WHERE status = 'seen'`) != 0 {
		t.Error("the revert")
	}
	_, err := d.call("db.update", map[string]any{"table": "items", "set": map[string]any{"status": "x"}, "where": "  "}, nil)
	wantErr(t, err, "db.update needs a condition", true)
	_, err = d.call("db.update", map[string]any{"table": "items", "set": map[string]any{"a": "x"}, "where": "n = 1"}, nil)
	wantErr(t, err, "part of the key", true)
	_, err = d.call("db.update", map[string]any{"table": "items", "set": map[string]any{"status": "x"}, "where": "n = :n"}, nil)
	wantErr(t, err, ":n has no value", true)
	_, err = d.call("db.update", map[string]any{"table": "items", "set": map[string]any{"status": "x"}, "where": "n IN (SELECT 1 FROM _jenab_runs)"}, nil)
	wantErr(t, err, "_jenab_", true)
}

func TestBucketSteps(t *testing.T) {
	d := newDataEnv(t)
	v := d.out(d.call("bucket.put", map[string]any{"key": "notes/a.txt", "content": "hello"}, nil))
	if asJSON(v) != `{"key":"notes/a.txt","size":5}` {
		t.Errorf("put: %v", v)
	}
	d.out(d.call("bucket.put", map[string]any{"key": "notes/deep/b", "content": map[string]any{"a": []any{int64(1), "<x>"}}}, nil))
	d.out(d.call("bucket.put", map[string]any{"key": "notes/c.csv", "content": "a,b\n1,2\n", "mime": "text/csv"}, nil))
	d.out(d.call("bucket.put", map[string]any{"key": "other/d", "content": "<html><body>x</body></html>", "mime": "text/plain"}, nil))
	obj, rc, err := d.proj.DB.OpenObject(d.ctx, "notes/deep/b")
	if err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 100)
	n, _ := rc.Read(b)
	rc.Close()
	if string(b[:n]) != `{"a":[1,"<x>"]}` || !strings.HasPrefix(obj.MIME, "application/json") || obj.Source != "pipeline" || obj.CreatedBy != "run:RTEST" {
		t.Errorf("JSON content: %s %+v", b[:n], obj)
	}
	v = d.out(d.call("bucket.list", map[string]any{"prefix": "notes/"}, nil))
	objs := v["objects"].([]any)
	var keys []string
	for _, o := range objs {
		keys = append(keys, o.(map[string]any)["key"].(string))
	}
	if strings.Join(keys, " ") != "notes/a.txt notes/c.csv notes/deep/b" {
		t.Errorf("list: %v", keys)
	}
	first := objs[1].(map[string]any)
	if !strings.HasPrefix(first["mime"].(string), "text/csv") || first["size"] != int64(8) || first["updated_at"] == "" {
		t.Errorf("an object: %v", first)
	}
	// A declared type never makes HTML plain text.
	if o, _ := d.proj.DB.HeadObject(d.ctx, "other/d"); !strings.HasPrefix(o.MIME, "text/html") {
		t.Errorf("html: %s", o.MIME)
	}
	v = d.out(d.call("bucket.list", map[string]any{}, nil))
	if len(v["objects"].([]any)) != 4 {
		t.Errorf("all: %v", v)
	}
	_, err = d.call("bucket.put", map[string]any{"key": "../x", "content": "a"}, nil)
	wantErr(t, err, "key", true)
	_, err = d.call("bucket.list", map[string]any{"prefix": "/abs"}, nil)
	wantErr(t, err, "prefix", true)
}

func TestNotifyStep(t *testing.T) {
	d := newDataEnv(t)
	out, err := d.call("app.notify", map[string]any{"title": "Done", "message": "3 new items, key " + testSecret}, nil)
	v := d.out(out, err)
	if len(v) != 0 || out.Preview == "" {
		t.Errorf("outputs %v, preview %q", v, out.Preview)
	}
	ns, err := d.proj.DB.Notifications(d.ctx, 10)
	if err != nil || len(ns) != 1 {
		t.Fatalf("%v, %v", ns, err)
	}
	n := ns[0]
	if n.Level != "info" || n.Title != "Done" || n.Message != "3 new items, key [secret:conn]" || n.Source != "run:RTEST" || n.Run != "RTEST" || n.Pipeline != "p" || !n.At.Equal(testNow) || !n.ReadAt.IsZero() {
		t.Errorf("stored %+v", n)
	}
	d.mu.Lock()
	if len(d.notified) != 1 || d.notified[0].ID != n.ID {
		t.Errorf("the desktop seam got %+v", d.notified)
	}
	d.mu.Unlock()
	d.out(d.call("app.notify", map[string]any{"title": strings.Repeat("é", 300), "message": "m", "level": "warning"}, nil))
	ns, _ = d.proj.DB.Notifications(d.ctx, 10)
	if ns[0].Level != "warning" || len(ns[0].Title) > store.MaxNotifyTitle || !strings.HasSuffix(ns[0].Title, "…") {
		t.Errorf("cut: %+v", ns[0])
	}
	_, err = d.call("app.notify", map[string]any{"title": "x", "message": "y", "level": "error"}, nil)
	wantErr(t, err, "level is info or warning", true)
	_, err = d.call("app.notify", map[string]any{"title": " ", "message": "y"}, nil)
	wantErr(t, err, "needs a title and a message", true)
}

// saveData validates and saves a pipeline with the data catalog.
func (d *dataEnv) saveData(src string) {
	d.t.Helper()
	v := view.ForProject(d.proj.DB)
	v.Steps = d.cat
	pl, res, err := v.Pipeline(d.ctx, []byte(src))
	if err != nil || !res.OK() {
		d.t.Fatalf("the pipeline doesn't validate: %v\n%s", err, res)
	}
	if _, err := d.proj.DB.SaveConfig(d.ctx, store.ConfigSave{Kind: store.KindPipeline, ID: pl.ID, Title: pl.Description, YAML: src, Source: id.SourceUser}); err != nil {
		d.t.Fatal(err)
	}
}

func (d *dataEnv) runData(pipeline string) (id.Run, store.Run, []store.RunStep) {
	d.t.Helper()
	rid, err := d.runner.Start(d.ctx, Request{Project: d.pid, Pipeline: pipeline, Trigger: TriggerManual})
	if err != nil {
		d.t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(d.ctx, 60*time.Second)
	defer cancel()
	if _, err := d.runner.WaitRun(ctx, d.pid, rid); err != nil {
		d.t.Fatal(err)
	}
	row, _ := d.proj.DB.Run(d.ctx, rid)
	steps, _ := d.proj.DB.RunSteps(d.ctx, rid)
	return rid, row, steps
}

// The ticket's case (P4-04): db.insert_many of 5,000 rows on a table with
// match columns. A re-run with the titles worded differently skips them
// all; an update run changes only the columns it gives. Then Revert run
// undoes the update run.
func TestInsertMany5000(t *testing.T) {
	d := newDataEnv(t)
	d.opps()
	d.exec(`CREATE TABLE src (n INTEGER PRIMARY KEY, title TEXT, inst TEXT, deadline TEXT)`)
	d.exec(`WITH RECURSIVE x(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM x WHERE i < 4999)
		INSERT INTO src SELECT i, 'PhD Position ' || i || ' in Physics', 'Institute ' || (i % 40), '2027-01-01' FROM x`)
	d.saveData(`version: 1
id: fetch
trigger: { manual: true }
steps:
  - id: read
    use: db.query
    with: { sql: "SELECT title, inst, deadline FROM src ORDER BY n" }
  - id: rows
    use: transform.map
    with:
      items: ${{ steps.read.rows }}
      fields: { title: "${{ item.title }}", institution: "${{ item.inst }}", deadline: "${{ item.deadline }}", link: "https://x.example/${{ item.title }}" }
  - id: save
    use: db.insert_many
    with: { table: opps, rows: "${{ steps.rows.items }}", on_conflict: skip }
  - id: tell
    use: app.notify
    with: { title: "Fetched", message: "${{ steps.save.inserted }} new, ${{ steps.save.skipped }} there" }
`)
	_, row, steps := d.runData("fetch")
	if row.Status != store.RunSuccess || queryOne[int](d.env, `SELECT count(*) FROM opps`) != 5000 {
		t.Fatalf("first run: %+v %+v", row, steps)
	}
	if !strings.HasPrefix(steps[2].Preview, "inserted 5000, updated 0, skipped 0") {
		t.Errorf("preview: %s", steps[2].Preview)
	}
	// Worded differently: case, punctuation, spaces.
	d.exec(`UPDATE src SET title = upper(replace(title, ' in ', ' — in  ')) || '.', inst = lower(inst) || ','`)
	_, row, steps = d.runData("fetch")
	if row.Status != store.RunSuccess || !strings.HasPrefix(steps[2].Preview, "inserted 0, updated 0, skipped 5000") || queryOne[int](d.env, `SELECT count(*) FROM opps`) != 5000 {
		t.Fatalf("re-run: %+v %s", row, steps[2].Preview)
	}
	ns, _ := d.proj.DB.Notifications(d.ctx, 10)
	if len(ns) != 2 || ns[0].Message != "0 new, 5000 there" {
		t.Errorf("notifications %+v", ns)
	}

	// update: only title, institution and deadline are given.
	d.exec(`UPDATE src SET deadline = '2027-06-30'`)
	d.saveData(`version: 1
id: refresh
trigger: { manual: true }
steps:
  - id: read
    use: db.query
    with: { sql: "SELECT title, inst, deadline FROM src ORDER BY n" }
  - id: rows
    use: transform.map
    with:
      items: ${{ steps.read.rows }}
      fields: { title: "${{ item.title }}", institution: "${{ item.inst }}", deadline: "${{ item.deadline }}" }
  - id: save
    use: db.insert_many
    with: { table: opps, rows: "${{ steps.rows.items }}", on_conflict: update }
`)
	before := queryOne[string](d.env, `SELECT group_concat(id || title || institution || link, ';') FROM (SELECT * FROM opps ORDER BY id)`)
	rid, row, steps := d.runData("refresh")
	if row.Status != store.RunSuccess || !strings.HasPrefix(steps[2].Preview, "inserted 0, updated 5000, skipped 0") {
		t.Fatalf("update run: %+v %s", row, steps[2].Preview)
	}
	// The match columns, the key and link are as they were; deadline and
	// the stamp changed.
	if queryOne[string](d.env, `SELECT group_concat(id || title || institution || link, ';') FROM (SELECT * FROM opps ORDER BY id)`) != before {
		t.Error("the update changed columns it wasn't given")
	}
	if queryOne[int](d.env, `SELECT count(*) FROM opps WHERE deadline = '2027-06-30' AND _run_id = ?`, string(rid)) != 5000 {
		t.Error("deadline and _run_id")
	}
	// Revert run puts the deadlines back.
	res, err := d.proj.DB.RevertRun(d.ctx, rid, store.UndoOptions{})
	if err != nil || res.Plan.Entries != 5000 {
		t.Fatalf("revert: %+v, %v", res.Plan, err)
	}
	if queryOne[int](d.env, `SELECT count(*) FROM opps WHERE deadline = '2027-01-01'`) != 5000 {
		t.Error("the revert didn't put the deadlines back")
	}
}

// SPEC 2.6: a 5,000-row upsert with the change log stays under 1 s. The
// step is timed on its own; the time is checked only with
// JENAB_PERF_TEST=1, as it needs a quiet machine, and logged always.
func TestUpsert5000Speed(t *testing.T) {
	d := newDataEnv(t)
	d.opps()
	rows := make([]any, 5000)
	for i := range rows {
		rows[i] = map[string]any{"title": fmt.Sprintf("Position %d", i), "institution": fmt.Sprintf("Uni %d", i%40), "deadline": "2027-01-01", "link": fmt.Sprint("https://x/", i)}
	}
	d.out(d.call("db.insert_many", map[string]any{"table": "opps", "rows": rows}, nil))
	var times []time.Duration
	for k, half := range []bool{true, true, true} {
		for i := range rows {
			r := maps.Clone(rows[i].(map[string]any))
			r["deadline"] = fmt.Sprintf("2027-02-%02d", k+1)
			if half && i%2 == 1 {
				r["title"] = fmt.Sprintf("New %d %d", k, i)
			}
			rows[i] = r
		}
		v := d.out(d.call("db.insert_many", map[string]any{"table": "opps", "rows": rows, "on_conflict": "update"}, nil))
		took := d.took
		times = append(times, took)
		t.Logf("5,000-row upsert (half updates, half new) through db.insert_many: %v (inserted %v, updated %v)", took.Round(time.Millisecond), v["inserted"], v["updated"])
		if v["inserted"].(int64)+v["updated"].(int64) != 5000 {
			t.Errorf("counts %v", v)
		}
	}
	if os.Getenv("JENAB_PERF_TEST") == "1" && min(times[0], times[1], times[2]) > time.Second {
		t.Errorf("5,000-row upserts took %v, over 1 s (SPEC 2.6)", times)
	}
}

// The steps honour a cancelled context: a stopped db.insert_many stops
// between chunks.
func TestInsertManyStops(t *testing.T) {
	d := newDataEnv(t)
	d.opps()
	rows := make([]any, 1500)
	for i := range rows {
		rows[i] = map[string]any{"title": fmt.Sprint("T", i)}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := d.callIn(ctx, "db.insert_many", map[string]any{"table": "opps", "rows": rows}, nil, nil)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err %v", err)
	}
	if n := queryOne[int](d.env, `SELECT count(*) FROM opps`); n > 500 {
		t.Errorf("%d rows written after the stop", n)
	}
}

// json.extract: a deep input, the cap on what a wildcard finds (checked
// as the walk goes), and a stop.
func TestJSONExtractBounds(t *testing.T) {
	d := newDataEnv(t)
	var deep any = "bottom"
	for range 200 {
		deep = map[string]any{"a": []any{deep}}
	}
	v := d.out(d.call("json.extract", map[string]any{"input": deep, "path": "$..a[0]"}, nil))
	if n := len(v["value"].([]any)); n != 200 {
		t.Errorf("deep: %d values", n)
	}
	_, err := d.call("json.extract", map[string]any{"input": deep, "path": "$" + strings.Repeat(".a", maxPathLen/2)}, nil)
	wantErr(t, err, "the path is 4097 bytes; at most 4096", true)
	path := "$" + strings.Repeat(".a[0]", 200)
	if v := d.out(d.call("json.extract", map[string]any{"input": deep, "path": path}, nil)); v["value"] != "bottom" {
		t.Errorf("the bottom: %v", v["value"])
	}
	wide := make([]any, 50)
	for i := range wide {
		wide[i] = map[string]any{"x": []any{int64(1), int64(2), int64(3)}}
	}
	old := maxPathResults
	maxPathResults = 150
	defer func() { maxPathResults = old }()
	v = d.out(d.call("json.extract", map[string]any{"input": wide, "path": "$[*].x[*]"}, nil))
	if len(v["value"].([]any)) != 150 {
		t.Errorf("under the cap per segment: %d", len(v["value"].([]any)))
	}
	_, err = d.call("json.extract", map[string]any{"input": map[string]any{"w": wide}, "path": "$..*"}, nil)
	wantErr(t, err, "the path finds more than 150 values", true)
	big := make([]any, 20_000)
	for i := range big {
		big[i] = map[string]any{"x": int64(i)}
	}
	maxPathResults = MaxPathResults
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = d.callIn(ctx, "json.extract", map[string]any{"input": big, "path": "$..x"}, nil, nil)
	if !errors.Is(err, context.Canceled) || IsPermanent(err) {
		t.Errorf("stopped: %v", err)
	}
}

// db.query's row cap fails the step and says why.
func TestDBQueryCap(t *testing.T) {
	d := newDataEnv(t)
	old := dbQueryMax
	dbQueryMax = 3
	defer func() { dbQueryMax = old }()
	d.out(d.call("db.query", map[string]any{"sql": "SELECT 1 UNION ALL SELECT 2 UNION ALL SELECT 3"}, nil))
	_, err := d.call("db.query", map[string]any{"sql": "SELECT 1 UNION ALL SELECT 2 UNION ALL SELECT 3 UNION ALL SELECT 4"}, nil)
	wantErr(t, err, "more than 3 rows or 8 MiB, and db.query fails rather than go on with part of them", true)
}

// db.update fills _run_id and _fetched_at, over the step's own values.
func TestDBUpdateStamp(t *testing.T) {
	d := newDataEnv(t)
	d.opps()
	d.exec(`INSERT INTO opps (id, title, institution, _run_id) VALUES (1, 'A', 'X', 'OLD'), (2, 'B', 'X', 'OLD')`)
	v := d.out(d.call("db.update", map[string]any{"table": "opps", "set": map[string]any{"deadline": "2027-01-01", "_run_id": "FOREIGN"}, "where": "id = 1"}, nil))
	if v["updated"] != int64(1) {
		t.Fatalf("%v", v)
	}
	if got := queryOne[string](d.env, `SELECT group_concat(id || deadline || _run_id || coalesce(_fetched_at, '-'), ';') FROM (SELECT * FROM opps WHERE deadline IS NOT NULL)`); got != "12027-01-01RTEST2026-12-20T09:30:00Z" {
		t.Errorf("stamped: %s", got)
	}
	if queryOne[string](d.env, `SELECT _run_id FROM opps WHERE id = 2`) != "OLD" {
		t.Error("a row the condition didn't match")
	}
	// A row's own _run_id never wins on insert either.
	v = d.out(d.call("db.insert", map[string]any{"table": "opps", "row": map[string]any{"title": "C", "_run_id": "FOREIGN", "_fetched_at": "x"}}, nil))
	if got := queryOne[string](d.env, `SELECT _run_id || ' ' || _fetched_at FROM opps WHERE id = ?`, v["id"]); got != "RTEST 2026-12-20T09:30:00Z" {
		t.Errorf("insert: %s", got)
	}
}

// A db.insert_many that a failure stops after its first chunk goes on
// where it stopped on the retry: a table that can't tell rows apart gets
// each row once, and the outputs count the whole step.
func TestDBInsertManyResume(t *testing.T) {
	d := newDataEnv(t)
	d.exec(`CREATE TABLE log (id INTEGER PRIMARY KEY, msg TEXT)`) // rows without an id: nothing tells them apart
	rows := make([]any, 1200)
	for i := range rows {
		rows[i] = map[string]any{"msg": fmt.Sprint("line ", i)}
	}
	fails := 0
	insertHook = func(from int) error {
		if from == 1000 && fails == 0 {
			fails++
			return errors.New("the disk was busy")
		}
		return nil
	}
	defer func() { insertHook = nil }()
	with := map[string]any{"table": "log", "rows": rows}
	_, err := d.call("db.insert_many", with, nil)
	wantErr(t, err, "after 1000 of 1200 rows were written: the disk was busy", false)
	d.attempt = 2
	out, err := d.call("db.insert_many", with, nil)
	v := d.out(out, err)
	if v["inserted"] != int64(1200) || queryOne[int](d.env, `SELECT count(*) FROM log`) != 1200 || queryOne[int](d.env, `SELECT count(DISTINCT msg) FROM log`) != 1200 {
		t.Errorf("the retry: %v, %d rows", v["inserted"], queryOne[int](d.env, `SELECT count(*) FROM log`))
	}
	if !strings.HasPrefix(out.Preview, "went on after the 1000 rows an earlier try wrote; inserted 1200") {
		t.Errorf("preview: %s", out.Preview)
	}
	// Other rows aren't taken for the same: a retry with rows of its own
	// starts at the first.
	d.attempt = 3
	other := append([]any{map[string]any{"msg": "new"}}, rows[1:]...)
	if v := d.out(d.call("db.insert_many", map[string]any{"table": "log", "rows": other}, nil)); v["inserted"] != int64(1200) {
		t.Errorf("other rows: %v", v["inserted"])
	}
	// On a keyed table, a row there with on_conflict: error fails for good.
	d.attempt = 1
	d.opps()
	d.out(d.call("db.insert", map[string]any{"table": "opps", "row": map[string]any{"title": "T"}}, nil))
	d.attempt = 2
	_, err = d.call("db.insert", map[string]any{"table": "opps", "row": map[string]any{"title": "t."}}, nil)
	wantErr(t, err, "row: ", true)
}

// A stop between two chunks (the step's timeout) keeps how far the step
// got, so the retry goes on from there and doesn't meet its own rows. In
// a for_each, another item with the same rows has a resume of its own.
func TestDBInsertManyResumeAfterStop(t *testing.T) {
	d := newDataEnv(t)
	d.opps()
	rows := make([]any, 2000)
	for i := range rows {
		rows[i] = map[string]any{"title": fmt.Sprint("Position ", i), "institution": "Uni"}
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	insertDone = func(to int) {
		if to == 1500 {
			cancel(context.DeadlineExceeded) // the step's timeout, after 3 chunks
		}
	}
	defer func() { insertDone = nil }()
	with := map[string]any{"table": "opps", "rows": rows} // on_conflict: error
	_, err := d.callIn(ctx, "db.insert_many", with, nil, nil)
	wantErr(t, err, "stopped after 1500 of 2000 rows", false)
	insertDone = nil
	d.attempt = 2
	out, err := d.call("db.insert_many", with, nil)
	v := d.out(out, err)
	if v["inserted"] != int64(2000) || queryOne[int](d.env, `SELECT count(*) FROM opps`) != 2000 {
		t.Errorf("the retry: %v, %d rows", v["inserted"], queryOne[int](d.env, `SELECT count(*) FROM opps`))
	}
	if !strings.HasPrefix(out.Preview, "went on after the 1500 rows an earlier try wrote") {
		t.Errorf("preview: %s", out.Preview)
	}

	// Two items of a for_each with the same rows: item 0's stop doesn't
	// make item 1 start in the middle.
	d.exec(`CREATE TABLE log (id INTEGER PRIMARY KEY, msg TEXT)`)
	lines := make([]any, 1200)
	for i := range lines {
		lines[i] = map[string]any{"msg": fmt.Sprint("line ", i)}
	}
	insertHook = func(from int) error {
		if from == 1000 {
			return errors.New("the disk was busy")
		}
		return nil
	}
	zero, one := 0, 1
	d.item, d.attempt = &zero, 1
	_, err = d.call("db.insert_many", map[string]any{"table": "log", "rows": lines}, nil)
	wantErr(t, err, "the disk was busy", false)
	insertHook = nil
	d.item, d.attempt = &one, 2
	if v := d.out(d.call("db.insert_many", map[string]any{"table": "log", "rows": lines}, nil)); v["inserted"] != int64(1200) || queryOne[int](d.env, `SELECT count(*) FROM log`) != 2200 {
		t.Errorf("item 1: %v, %d rows", v["inserted"], queryOne[int](d.env, `SELECT count(*) FROM log`))
	}
	d.item = nil
}

// A row skip leaves out because another row has its unique values gives
// that row's id; the duplicate list says when it was cut.
func TestDBInsertTakenAndCut(t *testing.T) {
	d := newDataEnv(t)
	d.opps()
	d.exec(`CREATE UNIQUE INDEX opps_link ON opps (link)`)
	d.out(d.call("db.insert", map[string]any{"table": "opps", "row": map[string]any{"title": "A", "institution": "X", "link": "https://a"}}, nil))
	v := d.out(d.call("db.insert", map[string]any{"table": "opps", "on_conflict": "skip", "row": map[string]any{"title": "Other", "institution": "Y", "link": "https://a"}}, nil))
	if asJSON(v) != `{"id":1,"inserted":0,"skipped":1,"updated":0}` {
		t.Errorf("taken: %v", asJSON(v))
	}
	var first, close []any
	for i := range 30 {
		first = append(first, map[string]any{"title": fmt.Sprintf("Position %d", i), "institution": "Uni B"})
		close = append(close, map[string]any{"title": fmt.Sprintf("Position %d", i), "institution": "Uni B Berlin"})
	}
	d.out(d.call("db.insert_many", map[string]any{"table": "opps", "rows": first}, nil))
	out, err := d.call("db.insert_many", map[string]any{"table": "opps", "rows": close}, nil)
	v = d.out(out, err)
	if v["duplicates_truncated"] != true || len(v["duplicates"].([]any)) != 20 || !strings.Contains(out.Preview, "possible duplicates (20, the first of each chunk of 500 rows; there are more)") {
		t.Errorf("cut: %v %d\n%s", v["duplicates_truncated"], len(v["duplicates"].([]any)), out.Preview)
	}
}

// bucket.put refuses null content, and adds no version for content and a
// type that are the current version's; bucket.list with many objects and
// a prefix that ends inside a name.
func TestBucketPutAgainAndList(t *testing.T) {
	d := newDataEnv(t)
	_, err := d.call("bucket.put", map[string]any{"key": "a.txt", "content": nil}, nil)
	wantErr(t, err, "content is null", true)
	d.out(d.call("bucket.put", map[string]any{"key": "a.txt", "content": "hello"}, nil))
	out, err := d.call("bucket.put", map[string]any{"key": "a.txt", "content": "hello"}, nil)
	d.out(out, err)
	if !strings.Contains(out.Preview, "no new version") {
		t.Errorf("preview: %s", out.Preview)
	}
	d.out(d.call("bucket.put", map[string]any{"key": "a.txt", "content": "hello", "mime": "text/markdown"}, nil)) // a new type
	d.out(d.call("bucket.put", map[string]any{"key": "a.txt", "content": "hello!", "mime": "text/markdown"}, nil))
	// The store adds no version for the same bytes; the step also writes
	// nothing, so no change entry either.
	if vs, err := d.proj.DB.ObjectVersions(d.ctx, "a.txt"); err != nil || len(vs) != 2 {
		t.Errorf("versions: %d, %v", len(vs), err)
	}
	if n := queryOne[int](d.env, `SELECT count(*) FROM _jenab_changes WHERE target = 'object:a.txt'`); n != 3 {
		t.Errorf("%d change entries, want 3 (the same put again wrote none)", n)
	}
	for _, k := range []string{"notes/a1", "notes/a2", "notes/ab/c", "notes/abc", "notes/b", "notes/a/x", "nota"} {
		d.out(d.call("bucket.put", map[string]any{"key": k, "content": k}, nil))
	}
	v := d.out(d.call("bucket.list", map[string]any{"prefix": "notes/a"}, nil))
	var keys []string
	for _, o := range v["objects"].([]any) {
		keys = append(keys, o.(map[string]any)["key"].(string))
	}
	if strings.Join(keys, " ") != "notes/a/x notes/a1 notes/a2 notes/ab/c notes/abc" {
		t.Errorf("mid-name prefix: %v", keys)
	}
	old := bucketListMax
	bucketListMax = 4
	defer func() { bucketListMax = old }()
	_, err = d.call("bucket.list", map[string]any{"prefix": "notes/"}, nil)
	wantErr(t, err, `there are more than 4 objects under "notes/"`, true)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	bucketListMax = old
	if _, err := d.callIn(ctx, "bucket.list", map[string]any{}, nil, nil); !errors.Is(err, context.Canceled) {
		t.Errorf("stopped: %v", err)
	}
}

// A retried app.notify stores and shows one entry.
func TestNotifyRetry(t *testing.T) {
	d := newDataEnv(t)
	with := map[string]any{"title": "Done", "message": "3 new"}
	d.out(d.call("app.notify", with, nil))
	d.attempt = 2
	d.out(d.call("app.notify", with, nil))
	if ns, _ := d.proj.DB.Notifications(d.ctx, 10); len(ns) != 1 {
		t.Errorf("%d stored", len(ns))
	}
	// Two items of a for_each with the same text are two notifications;
	// each item's retry still notifies once.
	zero, one := 0, 1
	for _, it := range []*int{&zero, &one, &one} {
		d.item, d.attempt = it, 1
		d.out(d.call("app.notify", with, nil))
	}
	d.item = nil
	if ns, _ := d.proj.DB.Notifications(d.ctx, 10); len(ns) != 3 {
		t.Errorf("%d stored, want 3 (no item, item 0, item 1)", len(ns))
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.notified) != 3 {
		t.Errorf("shown %d times", len(d.notified))
	}
}

// Validation: bucket.put with null content is an error, and a mime that
// isn't a safe text type a warning that says the rule.
func TestBucketPutValidation(t *testing.T) {
	d := newDataEnv(t)
	v := view.ForProject(d.proj.DB)
	v.Steps = d.cat
	_, res, err := v.Pipeline(d.ctx, []byte(`version: 1
id: put
trigger: { manual: true }
steps:
  - id: a
    use: bucket.put
    with: { key: a.html, content: "<b>x</b>", mime: text/html }
  - id: b
    use: bucket.put
    with: { key: b.txt, content: null }
`))
	if err != nil {
		t.Fatal(err)
	}
	got := fmt.Sprint(res)
	if res.OK() || !strings.Contains(got, "text/html is not used: mime only makes plain text more specific") || !strings.Contains(got, "is null") {
		t.Errorf("%s", got)
	}
}
