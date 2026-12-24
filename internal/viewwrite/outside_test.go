package viewwrite

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/limit"
	"github.com/amir-saatchi/jenab/internal/store"
)

const pickForm = `version: 1
id: pick
title: Pick
type: form
fields:
  - { field: kind, control: select, options: { query: "SELECT name FROM kinds ORDER BY name" } }
submit: { action: run_pipeline, pipeline: fetch_prices }
`

// copyKeyword edits a keyword, starting from what the table feed says.
const copyKeyword = `version: 1
id: copy_keyword
title: Take the feed's keyword
type: form
load: "SELECT w.id, coalesce(f.keyword, w.keyword) AS keyword FROM watch_keywords w LEFT JOIN feed f ON f.id = w.id WHERE w.id = :key"
fields:
  - { field: id, control: number }
  - { field: keyword, control: text, required: true }
submit: { action: update, table: watch_keywords, key: id }
`

// What a form takes from a table with rows from outside the project stays
// marked (TASK-093): the inputs of a run, and the row an update writes.
func TestFormsOutside(t *testing.T) {
	ctx := context.Background()
	w := project(t)
	fake := &fakePipelines{}
	w.Pipelines = fake
	exec(t, w.DB, `CREATE TABLE feed(id INTEGER PRIMARY KEY, keyword TEXT)`, `INSERT INTO watch_keywords(id, keyword) VALUES (1, 'btc')`)
	marked := func(table string) bool {
		t.Helper()
		ts, pending, err := w.DB.OutsideTables(ctx)
		if err != nil || pending {
			t.Fatal(pending, err)
		}
		return slices.Contains(ts, table)
	}
	fromWeb := func(table string, r store.Row) {
		t.Helper()
		if _, err := w.DB.Insert(store.WithOutside(ctx), limit.Background, "run:R", table, []store.Row{r}, store.ConflictFail); err != nil {
			t.Fatal(err)
		}
	}
	pick := func() {
		t.Helper()
		if sub, err := w.Submit(ctx, parse(t, pickForm), nil, map[string]Value{"kind": {Text: "news"}}); err != nil || !sub.OK() {
			t.Fatalf("%+v, %v", sub, err)
		}
	}
	edit := func(form, kw string) {
		t.Helper()
		vals := map[string]Value{"id": {Text: "1"}, "keyword": {Text: kw}}
		if strings.Contains(form, "weight") {
			vals["weight"], vals["added"], vals["active"], vals["kind"] = Value{}, Value{}, Value{Checked: true}, Value{}
		}
		if sub, err := w.Submit(ctx, parse(t, form), 1.0, vals); err != nil || !sub.OK() {
			t.Fatalf("%+v, %v", sub, err)
		}
	}

	pick()
	edit(editKeyword, "eth")
	edit(copyKeyword, "sol")
	if fake.outside || marked("watch_keywords") {
		t.Errorf("nothing from outside yet: run %v, watch_keywords %v", fake.outside, marked("watch_keywords"))
	}
	fromWeb("feed", store.Row{"id": 1, "keyword": "from a page"})
	edit(editKeyword, "eth")
	if marked("watch_keywords") {
		t.Error("a form that reads only its own unmarked table marked it")
	}
	edit(copyKeyword, "from a page")
	if !marked("watch_keywords") {
		t.Error("the row took a value of feed, and watch_keywords isn't marked")
	}
	fromWeb("kinds", store.Row{"name": "from a page"})
	pick()
	if !fake.outside {
		t.Error("the run's input came from kinds, and the run isn't marked")
	}
}

// Forms that save the user's own words with a kind chosen from kinds.
const (
	addWithKind = `version: 1
id: add_with_kind
title: Add a keyword
type: form
fields:
  - { field: keyword, control: text, required: true }
  - { field: kind, control: select, options: { query: "SELECT name FROM kinds ORDER BY name" } }
submit: { action: insert, table: watch_keywords }
`
	changeKind = `version: 1
id: change_kind
title: Change the kind
type: form
load: "SELECT id, kind FROM watch_keywords WHERE id = :key"
fields:
  - { field: kind, control: select, options: { query: "SELECT name FROM kinds ORDER BY name" } }
submit: { action: update, table: watch_keywords, key: id }
`
)

// A choice saved from a table with rows from outside marks the form's table;
// a form saved without one doesn't (TASK-093).
func TestFormsOutsideChoice(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name, form string
		key        any
		web        bool // kinds has a row from the web
		kind       string
		want       bool
	}{
		{"insert a choice", addWithKind, nil, true, "news", true},
		{"insert without one", addWithKind, nil, true, "", false},
		{"insert a choice of the user's", addWithKind, nil, false, "news", false},
		{"update to a choice", changeKind, 1.0, true, "news", true},
		{"update to none", changeKind, 1.0, true, "", false},
		{"update to a choice of the user's", changeKind, 1.0, false, "news", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := project(t)
			exec(t, w.DB, `INSERT INTO watch_keywords(id, keyword) VALUES (1, 'btc')`)
			if tc.web {
				if _, err := w.DB.Insert(store.WithOutside(ctx), limit.Background, "run:R", "kinds", []store.Row{{"name": "from a page"}}, store.ConflictFail); err != nil {
					t.Fatal(err)
				}
			}
			marked := func() bool {
				t.Helper()
				ts, pending, err := w.DB.OutsideTables(ctx)
				if err != nil || pending {
					t.Fatal(pending, err)
				}
				return slices.Contains(ts, "watch_keywords")
			}
			vals := map[string]Value{"kind": {Text: tc.kind}}
			if tc.key == nil {
				vals["keyword"] = Value{Text: "eth"}
			}
			if tc.kind != "" {
				w.readsOutside = func(context.Context, string) (bool, error) { return false, errors.New("no worker started") }
				sub, err := w.Submit(ctx, parse(t, tc.form), tc.key, vals)
				if err != nil || sub.Change != "" || !strings.HasPrefix(sub.Problem, "Not saved: the app couldn't check") || marked() {
					t.Errorf("without a worker: %+v, %v, marked %v", sub, err, marked())
				}
				w.readsOutside = nil
			}
			sub, err := w.Submit(ctx, parse(t, tc.form), tc.key, vals)
			if err != nil || !sub.OK() || sub.Change == "" {
				t.Fatalf("%+v, %v", sub, err)
			}
			if got := marked(); got != tc.want {
				t.Errorf("marked %v, want %v", got, tc.want)
			}
		})
	}
}

// Busy workers say nothing about where a form's values come from: the save
// waits for one, and if it can't be told it isn't saved. Neither marks the
// user's table.
func TestFormsOutsideBusy(t *testing.T) {
	ctx := context.Background()
	w := project(t)
	fake := &fakePipelines{}
	w.Pipelines = fake
	exec(t, w.DB, `CREATE TABLE feed(id INTEGER PRIMARY KEY, keyword TEXT)`, `INSERT INTO watch_keywords(id, keyword) VALUES (1, 'btc')`)
	marks := func() string {
		t.Helper()
		ts, pending, err := w.DB.OutsideTables(ctx)
		if err != nil || pending {
			t.Fatal(pending, err)
		}
		return strings.Join(ts, " ")
	}
	const slow = "WITH RECURSIVE r(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM r) SELECT count(*) FROM r"
	save := func(ctx context.Context) (Submitted, error) {
		return w.Submit(ctx, parse(t, copyKeyword), 1.0, map[string]Value{"id": {Text: "1"}, "keyword": {Text: "eth"}})
	}

	// More slow queries than there are workers, for longer than a view's 2 s.
	busy, stop := context.WithCancel(ctx)
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() { w.DB.AgentQuery(busy, slow, nil, 1) })
	}
	time.Sleep(300 * time.Millisecond)
	timer := time.AfterFunc(3*time.Second, stop)
	defer timer.Stop()
	begin := time.Now()
	sub, err := save(ctx)
	if took := time.Since(begin); err != nil || !sub.OK() || sub.Change == "" || took < 2*time.Second {
		t.Errorf("with every worker busy: %+v, %v after %v", sub, err, took)
	}
	stop()
	wg.Wait()
	if got := marks(); got != "" {
		t.Errorf("busy workers marked %q", got)
	}

	// No worker at all.
	w.readsOutside = func(context.Context, string) (bool, error) { return false, errors.New("no worker started") }
	change := sub.Change
	if sub, err = save(ctx); err != nil || sub.Change != "" || !strings.HasPrefix(sub.Problem, "Not saved: the app couldn't check") {
		t.Errorf("without a worker: %+v, %v", sub, err)
	}
	if sub, err = w.Submit(ctx, parse(t, pickForm), nil, map[string]Value{"kind": {Text: "news"}}); err != nil || sub.Run != "" || !strings.HasPrefix(sub.Problem, "Not started: the app couldn't check") {
		t.Errorf("a run without a worker: %+v, %v", sub, err)
	}
	if got := marks(); got != "" || change == "" {
		t.Errorf("a missing worker marked %q", got)
	}

	// The project closing, or the page gone, is no message for the user.
	w.readsOutside = func(context.Context, string) (bool, error) { return false, store.ErrClosed }
	if _, err := save(ctx); !errors.Is(err, store.ErrClosed) {
		t.Errorf("closed: %v", err)
	}
}
