package pipeline

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/amir-saatchi/jenab/internal/store"
)

// What a run writes marks its tables once the run has values from outside
// the project (TASK-093): from a step that fetches, from a table that is
// marked, or from its inputs.
func TestRunsMarkOutside(t *testing.T) {
	d := newDataEnv(t)
	fetch := func(ctx context.Context, in *Input) (Output, error) {
		return Output{Values: map[string]any{"status": int64(200), "headers": map[string]any{}, "body": "text of a page", "json": nil}}, nil
	}
	if err := Register(d.cat, "http.get", Step{Run: fetch}); err != nil {
		t.Fatal(err)
	}
	for _, tab := range []string{"mine", "copied", "web", "joined", "given", "failed"} {
		d.exec("CREATE TABLE " + tab + " (k TEXT PRIMARY KEY, v TEXT)")
	}
	d.exec("INSERT INTO mine VALUES ('a', 'typed')")
	if err := d.proj.DB.RecordApproval(d.ctx, store.Approval{ID: "x", Kind: "host", Target: "news.example", Answer: "always", Source: "user"}); err != nil {
		t.Fatal(err)
	}
	marked := func() string {
		t.Helper()
		ts, pending, err := d.proj.DB.OutsideTables(d.ctx)
		if err != nil || pending {
			t.Fatal(pending, err)
		}
		return strings.Join(ts, " ")
	}
	const get = `  - {id: page, use: http.get, with: {url: "https://news.example/"}}
`
	pipe := func(id, steps string) {
		t.Helper()
		d.save("version: 1\nid: " + id + "\ntrigger: {manual: true}\ninputs:\n  q: {type: string, default: x}\nsteps:\n" + steps)
	}
	run := func(id string, want store.RunStatus) {
		t.Helper()
		if _, row, _ := d.runData(id); row.Status != want {
			t.Fatalf("%s: %s %s", id, row.Status, row.Error)
		}
	}

	// The user's rows, worked on and written to another table: no mark.
	pipe("own", `  - {id: rows, use: db.query, with: {sql: "SELECT k, v FROM mine"}}
  - id: map
    use: transform.map
    with: {items: "${{ steps.rows.rows }}", fields: {k: "${{ item.k }}", v: "${{ item.v }}"}}
  - {id: put, use: db.insert_many, with: {table: copied, rows: "${{ steps.map.items }}"}}
  - {id: upd, use: db.update, with: {table: mine, set: {v: "${{ inputs.q }}"}, where: "k = 'a'"}}
`)
	run("own", store.RunSuccess)
	if got := marked(); got != "" {
		t.Fatalf("the user's rows: marked %q", got)
	}
	// Inputs from outside mark what the run writes.
	pipe("inputs", `  - {id: put, use: db.insert, with: {table: given, row: {k: "${{ inputs.q }}"}}}
`)
	rid, err := d.runner.Start(d.ctx, Request{Project: d.pid, Pipeline: "inputs", Trigger: TriggerForm, Outside: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.runner.WaitRun(d.ctx, d.pid, rid); err != nil {
		t.Fatal(err)
	}
	if got := marked(); got != "given" {
		t.Fatalf("inputs from outside: marked %q", got)
	}
	// A page, through a step between, into a table; what was written
	// before the page isn't marked.
	pipe("web", `  - {id: before, use: db.insert, with: {table: copied, row: {k: before}}}
`+get+`  - {id: put, use: db.insert, with: {table: web, row: {k: p, v: "${{ steps.page.body }}"}}}
`)
	run("web", store.RunSuccess)
	if got := marked(); got != "given web" {
		t.Fatalf("a page: marked %q", got)
	}
	// Another run copies the page's text on; a join counts as well.
	pipe("again", `  - {id: rows, use: db.query, with: {sql: "SELECT m.k, w.v FROM mine m, web w"}}
  - {id: put, use: db.insert_many, with: {table: joined, rows: "${{ steps.rows.rows }}"}}
`)
	run("again", store.RunSuccess)
	if got := marked(); got != "given joined web" {
		t.Fatalf("copied on: marked %q", got)
	}
	// A step that fetches marks the run even when it fails.
	if err := d.cat.SetRuntime("feed.read", Step{Run: func(context.Context, *Input) (Output, error) {
		return Output{}, Permanent(errors.New("the feed says: hello"))
	}}); err != nil {
		t.Fatal(err)
	}
	pipe("err", `  - {id: feed, use: feed.read, continue_on_error: true, with: {urls: ["https://news.example/rss"]}}
  - {id: put, use: db.insert, with: {table: failed, row: {k: x}}}
`)
	run("err", store.RunPartial)
	if got := marked(); got != "failed given joined web" {
		t.Fatalf("a failed fetch: marked %q", got)
	}
}

type alertList struct {
	mu sync.Mutex
	as []Alert
}

func (l *alertList) RunAlert(a Alert) {
	l.mu.Lock()
	l.as = append(l.as, a)
	l.mu.Unlock()
}

// The alert of a failed run says when its error can quote outside data,
// which Mother's notice of it then does too.
func TestAlertsOutside(t *testing.T) {
	d := newDataEnv(t)
	l := &alertList{}
	d.runner.d.Alerts = l
	d.exec("CREATE TABLE mine (k TEXT PRIMARY KEY, v TEXT)")
	d.exec("CREATE TABLE web (k TEXT PRIMARY KEY, v TEXT)")
	if err := d.proj.DB.RecordApproval(d.ctx, store.Approval{ID: "x", Kind: "host", Target: "news.example", Answer: "always", Source: "user"}); err != nil {
		t.Fatal(err)
	}
	if err := Register(d.cat, "http.get", Step{Run: func(context.Context, *Input) (Output, error) {
		return Output{Values: map[string]any{"status": int64(200), "headers": map[string]any{}, "body": "text of a page", "json": nil}}, nil
	}}); err != nil {
		t.Fatal(err)
	}
	const page = "  - {id: page, use: http.get, with: {url: \"https://news.example/\"}}\n"
	for _, tc := range []struct {
		id, steps, table string
		outside          bool
	}{
		{"own", "", "mine", false},
		{"page", page, "web", true},
		// No page of its own, but its error names a row of a marked table.
		{"own_in_web", "", "web", true},
	} {
		id := tc.id
		d.save("version: 1\nid: " + id + "\ntrigger: {manual: true}\nsteps:\n" + tc.steps +
			"  - {id: put, use: db.insert, with: {table: " + tc.table + ", row: {k: " + id + "}}}\n")
		for _, fails := range []bool{false, true} { // the second finds its row there
			rid, err := d.runner.Start(d.ctx, Request{Project: d.pid, Pipeline: id, Trigger: TriggerSchedule})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := d.runner.WaitRun(d.ctx, d.pid, rid); err != nil {
				t.Fatal(err)
			}
			l.mu.Lock()
			if len(l.as) != 1 || l.as[0].Failed() != fails || l.as[0].Outside != (fails && tc.outside) {
				t.Errorf("%s, fails %v: alerts %+v", id, fails, l.as)
			}
			l.as = nil
			l.mu.Unlock()
		}
	}
}
