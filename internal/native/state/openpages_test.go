package state

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/amir-saatchi/jenab/internal/app"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/store"
	"github.com/amir-saatchi/jenab/internal/view"
	"github.com/amir-saatchi/jenab/internal/viewrun"
	"github.com/amir-saatchi/jenab/internal/viewwrite"
)

// pageRun is one Start of fakePageViews.
type pageRun struct {
	key  string
	pid  string
	req  viewrun.PageRequest
	out  func(viewrun.Answer)
	done func(error)
}

// fakePageViews records the runs; the test answers for them. As the
// ViewService does, a Start under a key stops the run before it.
type fakePageViews struct {
	mu    sync.Mutex
	runs  []*pageRun
	stops []string
}

func (f *fakePageViews) Start(key string, p id.Project, pid string, req viewrun.PageRequest, out func(viewrun.Answer), done func(error)) {
	f.mu.Lock()
	var old *pageRun
	for i := len(f.runs) - 1; i >= 0; i-- {
		if f.runs[i].key == key {
			old = f.runs[i]
			break
		}
	}
	f.runs = append(f.runs, &pageRun{key: key, pid: pid, req: req, out: out, done: done})
	f.mu.Unlock()
	if old != nil {
		old.done(context.Canceled)
	}
}

func (f *fakePageViews) Stop(key string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stops = append(f.stops, key)
}

func (f *fakePageViews) last() *pageRun {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.runs) == 0 {
		return nil
	}
	return f.runs[len(f.runs)-1]
}

func (f *fakePageViews) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.runs)
}

type fakePageConfigs struct {
	mu    sync.Mutex
	pages map[string]string
	reads int
}

func (f *fakePageConfigs) Read(_ context.Context, _ id.Project, kind store.ConfigKind, cid string) (store.Config, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads++
	y, ok := f.pages[cid]
	if kind != store.KindPage || !ok {
		return store.Config{}, store.ErrNotFound
	}
	return store.Config{Kind: kind, ID: cid, YAML: y, Revision: f.reads}, nil
}

func (f *fakePageConfigs) set(pid, y string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pages[pid] = y
}

type fakeForms struct {
	mu      sync.Mutex
	forms   map[string]viewwrite.Form
	acted   []viewwrite.Acted // RowAction's answers, in turn
	calls   []string
	submit  viewwrite.Submitted
	undone  []id.Change
	keysGot [][]any
}

func (f *fakeForms) record(s string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, s)
}

func (f *fakeForms) Open(_ context.Context, _ id.Project, fid string, key any) (viewwrite.Form, error) {
	f.record("open " + fid)
	f.mu.Lock()
	defer f.mu.Unlock()
	form := f.forms[fid]
	form.Key = key
	return form, nil
}

func (f *fakeForms) Submit(_ context.Context, _ id.Project, fid string, _ any, values map[string]viewwrite.Value) (viewwrite.Submitted, error) {
	f.record("submit " + fid + " " + values["keyword"].Text)
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.submit, nil
}

func (f *fakeForms) Upload(context.Context, id.Project, string, string, string, func(float64)) (app.FormUpload, error) {
	return app.FormUpload{Key: "uploads/a.png"}, nil
}

func (f *fakeForms) RowAction(_ context.Context, _ id.Project, vid string, action int, keys []any, confirmed bool) (viewwrite.Acted, error) {
	if confirmed {
		f.record("row action confirmed " + vid)
	} else {
		f.record("row action " + vid)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.keysGot = append(f.keysGot, keys)
	a := f.acted[0]
	f.acted = f.acted[1:]
	return a, nil
}

func (f *fakeForms) Undo(_ context.Context, _ id.Project, change id.Change) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.undone = append(f.undone, change)
	return nil
}

func (f *fakeForms) seen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// rowActions are the RowAction calls seen, without the forms' reads.
func (f *fakeForms) rowActions() []string {
	return slices.DeleteFunc(f.seen(), func(c string) bool { return !strings.HasPrefix(c, "row action") })
}

const testPage = `version: 1
id: bitcoin
title: Bitcoin
filters:
  - { param: from_date, control: date, label: "From", default: "today-30d", required: true }
  - { param: coin, control: text, label: "Coin" }
actions:
  - { label: "Add keyword", open_form: add_keyword }
  - { label: "Refresh", run_pipeline: btc_daily, confirm: true }
rows:
  - [ { view: btc_last_price, span: 4 }, { view: btc_price_chart } ]
  - [ { card: "News", rows: [ [ { view: btc_news_list }, { view: add_keyword } ] ] } ]
`

type pageFixture struct {
	l       *loop
	views   *fakePageViews
	configs *fakePageConfigs
	forms   *fakeForms
	store   *OpenPages
	toasts  []Toast
	opened  []string
	ref     ChatRef
}

func newPageFixture(t *testing.T) *pageFixture {
	t.Helper()
	f := &pageFixture{l: newLoop(), views: &fakePageViews{}, configs: &fakePageConfigs{pages: map[string]string{"bitcoin": testPage}},
		forms: &fakeForms{forms: map[string]viewwrite.Form{
			"add_keyword":  {View: "add_keyword", Title: "Add keyword", Action: "insert", Fields: []viewwrite.Field{{Field: "keyword", Control: "text"}}},
			"edit_keyword": {View: "edit_keyword", Title: "Edit keyword", Action: "update", Values: map[string]viewwrite.Value{"keyword": {Text: "ETF"}}},
		}},
		ref: ChatRef{Project: "p1", Chat: "c1"}}
	f.store = NewOpenPages(f.views, f.configs, f.forms, f.l.post,
		func(t Toast) { f.toasts = append(f.toasts, t) },
		func(ref ChatRef, page string) { f.opened = append(f.opened, page) })
	return f
}

// open shows the page and waits for its first run.
func (f *pageFixture) open(t *testing.T, filters string) *OpenPage {
	t.Helper()
	p := f.store.Show(f.ref, "bitcoin", filters)
	until(t, f.l, func() bool { return f.views.count() > 0 })
	return p
}

// answer answers for the run r: its filters, then a block at each place
// given, binding params.
func (f *pageFixture) answer(r *pageRun, places map[string][]string) {
	r.out(viewrun.Answer{Filters: []viewrun.Filter{{Param: "from_date", Control: "date", Label: "From", Value: "2026-09-01"}}})
	for _, place := range slices.Sorted(func(yield func(string) bool) {
		for k := range places {
			if !yield(k) {
				return
			}
		}
	}) {
		typ := "table"
		if place == "1.0.0.1" {
			typ = "form"
		}
		r.out(viewrun.Answer{Block: &viewrun.Block{Place: place, View: placeViews[place], Type: typ, Params: places[place]}})
	}
}

// placeViews are testPage's views by place, as the runtime answers them.
var placeViews = map[string]string{
	"0.0": "btc_last_price", "0.1": "btc_price_chart", "1.0.0.0": "btc_news_list", "1.0.0.1": "add_keyword", "2.0": "btc_extra",
}

var allPlaces = map[string][]string{
	"0.0":     nil,
	"0.1":     {"from_date"},
	"1.0.0.0": {"from_date", "coin"},
	"1.0.0.1": nil,
}

func TestOpenPagesRunsEveryBlockOnOpen(t *testing.T) {
	f := newPageFixture(t)
	p := f.open(t, `{"from_date":"2026-09-01"}`)
	r := f.views.last()
	if r.key != "p1/c1" || r.pid != "bitcoin" || r.req.Only != nil {
		t.Fatalf("first run: key %q, page %q, only %v", r.key, r.pid, r.req.Only)
	}
	if r.req.Values["from_date"] != "2026-09-01" {
		t.Fatalf("the open_page filters weren't sent: %v", r.req.Values)
	}
	if got := slices.Sorted(func(yield func(string) bool) {
		for k := range p.Blocks {
			yield(k)
		}
	}); !slices.Equal(got, []string{"0.0", "0.1", "1.0.0.0", "1.0.0.1"}) {
		t.Fatalf("places %v", got)
	}
	for _, b := range p.Blocks {
		if !b.Loading {
			t.Fatalf("block %s isn't loading", b.Place)
		}
	}
	f.answer(r, allPlaces)
	until(t, f.l, func() bool { return !p.Blocks["1.0.0.0"].Loading })
	if p.Bound[0].Value != "2026-09-01" {
		t.Fatalf("bound filters %v", p.Bound)
	}
	// The form block's form is read after its answer.
	until(t, f.l, func() bool { b := p.Blocks["1.0.0.1"]; return b.Form != nil && !b.Form.Loading })
	if p.Blocks["1.0.0.1"].Form.Form.Title != "Add keyword" {
		t.Fatalf("form %+v", p.Blocks["1.0.0.1"].Form)
	}
	// Show with the same page and filters keeps it.
	if f.store.Show(f.ref, "bitcoin", `{"from_date":"2026-09-01"}`) != p || f.views.count() != 1 {
		t.Fatal("showing the page again ran it again")
	}
}

func TestOpenPagesFilterRunsOnlyTheBlocksThatUseIt(t *testing.T) {
	f := newPageFixture(t)
	p := f.open(t, "")
	f.answer(f.views.last(), allPlaces)
	until(t, f.l, func() bool { return !p.Blocks["1.0.0.0"].Loading && !p.Blocks["0.0"].Loading })

	f.store.SetFilter(f.ref, "coin", "BTC")
	r := f.views.last()
	if !slices.Equal(r.req.Only, []string{"1.0.0.0"}) || r.req.Values["coin"] != "BTC" {
		t.Fatalf("coin ran %v with %v", r.req.Only, r.req.Values)
	}
	if !p.Blocks["1.0.0.0"].Refreshing || p.Blocks["0.1"].Refreshing {
		t.Fatal("only the news block should refresh")
	}
	f.store.SetFilter(f.ref, "from_date", "2026-09-20")
	r = f.views.last()
	// 1.0.0.0 hadn't answered the coin run, which this run stops: it runs
	// again here.
	if !slices.Equal(r.req.Only, []string{"0.1", "1.0.0.0"}) {
		t.Fatalf("from_date ran %v", r.req.Only)
	}
	// A filter no block binds, with none waiting, runs nothing (P3-09
	// review): a run would only stop the one on its way. Its value is
	// kept for the next run.
	f.answer(r, map[string][]string{"0.1": {"from_date"}, "1.0.0.0": {"from_date", "coin"}})
	until(t, f.l, func() bool { return !p.Blocks["1.0.0.0"].Refreshing })
	runs := f.views.count()
	f.store.SetFilter(f.ref, "nothing", 1)
	if f.views.count() != runs || p.Values["nothing"] != 1 {
		t.Fatalf("a filter no block binds ran %d, values %v", f.views.count()-runs, p.Values)
	}
	f.store.SetFilter(f.ref, "coin", "ETH")
	if f.views.count() != runs+1 || f.views.last().req.Values["nothing"] != 1 {
		t.Fatal("the next run should carry the value")
	}
	// With a block waiting, it runs that one, which a run stopped.
	f.store.SetFilter(f.ref, "nothing", 2)
	if r := f.views.last(); f.views.count() != runs+2 || !slices.Equal(r.req.Only, []string{"1.0.0.0"}) {
		t.Fatalf("with a block waiting it ran %v", r.req.Only)
	}
}

func TestOpenPagesBlockFilterAndTableRunOneBlock(t *testing.T) {
	f := newPageFixture(t)
	p := f.open(t, "")
	f.answer(f.views.last(), allPlaces)
	until(t, f.l, func() bool { return !p.Blocks["0.0"].Loading })

	f.store.SetTable(f.ref, "1.0.0.0", viewrun.TableRequest{Page: 2, Sort: &viewrun.Sort{Field: "date", Desc: true}})
	r := f.views.last()
	if !slices.Equal(r.req.Only, []string{"1.0.0.0"}) || r.req.Blocks["1.0.0.0"].Table.Page != 2 {
		t.Fatalf("table ran %v with %+v", r.req.Only, r.req.Blocks["1.0.0.0"])
	}
	f.answer(r, map[string][]string{"1.0.0.0": nil})
	until(t, f.l, func() bool { return !p.Blocks["1.0.0.0"].Refreshing })
	f.store.SetBlockFilter(f.ref, "1.0.0.0", "q", "etf")
	r = f.views.last()
	req := r.req.Blocks["1.0.0.0"]
	if !slices.Equal(r.req.Only, []string{"1.0.0.0"}) || req.Values["q"] != "etf" || req.Table.Page != 0 || req.Table.Sort == nil {
		t.Fatalf("block filter ran %v with %+v", r.req.Only, req)
	}
}

// A page filter runs its tables from the first page, keeping their sort:
// a filter that leaves fewer rows could leave a table past its end
// (P3-12 review). A block that doesn't bind the filter keeps its page.
func TestOpenPagesFilterStartsTablesAtTheFirstPage(t *testing.T) {
	f := newPageFixture(t)
	p := f.open(t, "")
	f.answer(f.views.last(), allPlaces)
	until(t, f.l, func() bool { return !p.Blocks["1.0.0.0"].Loading && !p.Blocks["0.0"].Loading })
	sort := &viewrun.Sort{Field: "date", Desc: true}
	for _, place := range []string{"0.0", "1.0.0.0"} {
		f.store.SetTable(f.ref, place, viewrun.TableRequest{Page: 7, Sort: sort})
		f.answer(f.views.last(), map[string][]string{place: allPlaces[place]})
		until(t, f.l, func() bool { return !p.Blocks[place].Refreshing })
	}

	f.store.SetFilter(f.ref, "coin", "BTC")
	r := f.views.last()
	req := r.req.Blocks["1.0.0.0"]
	if !slices.Equal(r.req.Only, []string{"1.0.0.0"}) || req.Table.Page != 0 || req.Table.Sort == nil || *req.Table.Sort != *sort {
		t.Fatalf("the filter ran %v with %+v; want 1.0.0.0 from page 0, sorted", r.req.Only, req)
	}
	if got := p.Blocks["0.0"].Table.Page; got != 7 {
		t.Fatalf("a block that doesn't bind coin went to page %d, want 7", got)
	}
}

func TestOpenPagesDropsAnswersOfAStoppedRun(t *testing.T) {
	f := newPageFixture(t)
	p := f.open(t, "")
	first := f.views.last()
	f.store.SetFilter(f.ref, "coin", "ETH")
	second := f.views.last()
	// Every block was still loading, so the second run runs them all.
	if len(second.req.Only) != 4 {
		t.Fatalf("second run %v", second.req.Only)
	}
	// An answer of the first run that was under way when it stopped is
	// dropped.
	first.out(viewrun.Answer{Block: &viewrun.Block{Place: "0.0", View: "btc_last_price", Type: "stat", Error: "old"}})
	f.l.drain()
	if !p.Blocks["0.0"].Loading || p.Blocks["0.0"].Block != nil {
		t.Fatal("an answer of the stopped run landed")
	}
	// A slow block holds no other: each shows as it answers.
	second.out(viewrun.Answer{Block: &viewrun.Block{Place: "0.1", View: "btc_price_chart", Type: "chart"}})
	f.l.drain()
	if p.Blocks["0.1"].Loading || !p.Blocks["0.0"].Loading {
		t.Fatal("the chart should show while the stat still loads")
	}
	// Closing stops the run.
	f.store.Close(f.ref)
	if f.views.stops[len(f.views.stops)-1] != "p1/c1" || f.store.Open[f.ref] != nil {
		t.Fatal("close didn't stop the run")
	}
	second.out(viewrun.Answer{Block: &viewrun.Block{Place: "0.0", View: "btc_last_price", Type: "stat"}})
	second.done(nil)
	f.l.drain()
}

// A run that fails as a whole says why over the blocks (RunErr), and the
// page stays: Refresh runs it again, and an answer clears the error (P3-09
// review). Only a page that can't be read replaces its rows (Err).
func TestOpenPagesRunErrorShowsOnThePage(t *testing.T) {
	f := newPageFixture(t)
	p := f.open(t, "")
	f.views.last().done(&app.UIError{Kind: app.KindInternal, Message: "The database is locked."})
	until(t, f.l, func() bool { return p.RunErr != "" })
	if p.RunErr != "The database is locked." || p.Err != "" || p.Page == nil || p.Blocks["0.0"].Loading {
		t.Fatalf("run err %q, err %q, loading %v", p.RunErr, p.Err, p.Blocks["0.0"].Loading)
	}
	if b := p.Blocks["0.0"].Block; b == nil || b.Error != NotRun {
		t.Fatalf("a block with no answer: %+v", b)
	}
	f.store.Refresh(f.ref)
	if p.RunErr != "" {
		t.Fatal("a new run should clear the error")
	}
	f.views.last().done(&app.UIError{Kind: app.KindInternal, Message: "The database is locked."})
	until(t, f.l, func() bool { return p.RunErr != "" })
	// An answer of a run under way clears it too, and shows the rows.
	f.store.Refresh(f.ref)
	p.RunErr = "left from before" // as an earlier run's end would leave it
	f.answer(f.views.last(), allPlaces)
	until(t, f.l, func() bool { return !p.Blocks["1.0.0.0"].Refreshing && !p.Blocks["1.0.0.0"].Loading })
	if p.RunErr != "" || p.Err != "" || p.Blocks["1.0.0.0"].Block == nil || p.Blocks["1.0.0.0"].Block.Error != "" {
		t.Fatalf("after an answer: run err %q, block %+v", p.RunErr, p.Blocks["1.0.0.0"].Block)
	}
	// A page that isn't there says so.
	f.store.Close(f.ref)
	p = f.store.Show(f.ref, "nope", "")
	until(t, f.l, func() bool { return p.Err != "" })
	if p.Err != "There is no page nope." {
		t.Fatalf("missing page: %q", p.Err)
	}
}

func TestOpenPagesLiveChange(t *testing.T) {
	f := newPageFixture(t)
	p := f.open(t, "")
	f.answer(f.views.last(), allPlaces)
	until(t, f.l, func() bool { return !p.Blocks["1.0.0.0"].Loading && p.Blocks["1.0.0.1"].Form != nil })
	runs := f.views.count()

	// Another chat changes a view: only its blocks run again, and a
	// changed form is read again.
	f.store.Changed(project.ConfigsChanged{Project: "p1", Changes: []store.ConfigChange{{Kind: store.KindView, ID: "btc_news_list", Op: "delete"}}})
	r := f.views.last()
	if f.views.count() != runs+1 || !slices.Equal(r.req.Only, []string{"1.0.0.0"}) {
		t.Fatalf("view change ran %v", r.req.Only)
	}
	r.out(viewrun.Answer{Block: &viewrun.Block{Place: "1.0.0.0", View: "btc_news_list", Error: "There is no view btc_news_list."}})
	until(t, f.l, func() bool { return !p.Blocks["1.0.0.0"].Refreshing })
	if p.Blocks["1.0.0.0"].Block.Error != "There is no view btc_news_list." {
		t.Fatal("a deleted view should show its error on its block")
	}
	// Another project's change does nothing.
	f.store.Changed(project.ConfigsChanged{Project: "p2", Changes: []store.ConfigChange{{Kind: store.KindPage, ID: "bitcoin", Op: "save"}}})
	if f.views.count() != runs+1 {
		t.Fatal("another project's change ran the page")
	}

	// The page itself is saved with a new row: it is read again; the
	// blocks that stay keep their answers while they run again.
	f.configs.set("bitcoin", testPage+"  - [ { view: btc_extra } ]\n")
	f.store.Changed(project.ConfigsChanged{Project: "p1", Changes: []store.ConfigChange{{Kind: store.KindPage, ID: "bitcoin", Op: "save", Revision: 2}}})
	until(t, f.l, func() bool { return f.views.count() == runs+2 })
	if p.Blocks["2.0"] == nil || !p.Blocks["2.0"].Loading || p.Blocks["0.0"].Block == nil || !p.Blocks["0.0"].Refreshing {
		t.Fatalf("after a save: %+v %+v", p.Blocks["2.0"], p.Blocks["0.0"])
	}
	if f.views.last().req.Only != nil {
		t.Fatal("a saved page runs all its blocks")
	}

	// Deleted: it closes.
	f.store.Changed(project.ConfigsChanged{Project: "p1", Changes: []store.ConfigChange{{Kind: store.KindPage, ID: "bitcoin", Op: "delete"}}})
	if f.store.Open[f.ref] != nil {
		t.Fatal("a deleted page should close")
	}
}

func TestOpenPagesKeepClosesUndockedPages(t *testing.T) {
	f := newPageFixture(t)
	f.open(t, "")
	f.store.Keep(map[ChatRef]Docked{f.ref: {Kind: "page", Key: "bitcoin"}})
	if f.store.Open[f.ref] == nil {
		t.Fatal("a docked page closed")
	}
	f.store.Keep(map[ChatRef]Docked{f.ref: {Kind: "file", Key: "a.png"}})
	if f.store.Open[f.ref] != nil {
		t.Fatal("a page no longer docked stayed open")
	}
}

// An answer whose view isn't the block's (the page was saved with another
// view at that place since the run read it) is dropped (P3-09 review).
func TestOpenPagesDropsAnswersOfAnotherView(t *testing.T) {
	f := newPageFixture(t)
	p := f.open(t, "")
	r := f.views.last()
	r.out(viewrun.Answer{Block: &viewrun.Block{Place: "0.0", View: "old_view", Type: "stat", Error: "old"}})
	f.l.drain()
	if !p.Blocks["0.0"].Loading || p.Blocks["0.0"].Block != nil {
		t.Fatal("an answer of another view landed")
	}
	r.out(viewrun.Answer{Block: &viewrun.Block{Place: "0.0", View: "btc_last_price", Type: "stat"}})
	f.l.drain()
	if p.Blocks["0.0"].Loading || p.Blocks["0.0"].Block == nil {
		t.Fatal("the block's own answer should land")
	}
}

// A second row action of a block while one is on its way does nothing:
// a double click writes once (P3-09 review).
func TestOpenPagesRowActionRunsOnceAtATime(t *testing.T) {
	f := newPageFixture(t)
	p := f.open(t, "")
	f.answer(f.views.last(), allPlaces)
	until(t, f.l, func() bool { return !p.Blocks["1.0.0.0"].Loading })
	f.forms.acted = []viewwrite.Acted{
		{Change: "ch1", Table: "btc_news", Rows: 1, Notice: "Deleted 1 row from btc_news."},
		{Change: "ch2", Table: "btc_news", Rows: 1, Notice: "Deleted 1 row from btc_news."},
	}
	f.store.RowAction(f.ref, "1.0.0.0", 0, []any{"a"})
	f.store.RowAction(f.ref, "1.0.0.0", 0, []any{"a"})
	until(t, f.l, func() bool { return len(f.toasts) == 1 })
	if got := f.forms.rowActions(); len(got) != 1 || p.Blocks["1.0.0.0"].Acting {
		t.Fatalf("two quick clicks: calls %v, acting %v", got, p.Blocks["1.0.0.0"].Acting)
	}
	// Once it answered, the next runs.
	f.store.RowAction(f.ref, "1.0.0.0", 0, []any{"b"})
	until(t, f.l, func() bool { return len(f.toasts) == 2 })
	if got := f.forms.rowActions(); len(got) != 2 {
		t.Fatalf("calls %v", got)
	}
}

// A row action confirmed after its block changed (the page saved with
// another view there, or without the block) does nothing, and says so
// (P3-09 review).
func TestOpenPagesConfirmOnAChangedBlockDoesNothing(t *testing.T) {
	for _, tc := range []struct{ name, page string }{
		{"another view", strings.Replace(testPage, "{ view: btc_news_list }", "{ view: eth_news_list }", 1)},
		{"gone", strings.Replace(testPage, `  - [ { card: "News", rows: [ [ { view: btc_news_list }, { view: add_keyword } ] ] } ]
`, "", 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPageFixture(t)
			p := f.open(t, "")
			f.answer(f.views.last(), allPlaces)
			until(t, f.l, func() bool { return !p.Blocks["1.0.0.0"].Loading })
			f.forms.acted = []viewwrite.Acted{{Confirm: "Delete 2 rows?"}, {Notice: "should not run"}}
			f.store.RowAction(f.ref, "1.0.0.0", 0, []any{"a", "b"})
			until(t, f.l, func() bool { return p.Ask != nil })
			runs := f.views.count()
			f.configs.set("bitcoin", tc.page)
			f.store.Changed(project.ConfigsChanged{Project: "p1", Changes: []store.ConfigChange{{Kind: store.KindPage, ID: "bitcoin", Op: "save", Revision: 2}}})
			until(t, f.l, func() bool { return f.views.count() == runs+1 })
			f.store.Answer(f.ref, true)
			f.l.drain()
			if got := f.forms.rowActions(); len(got) != 1 || len(f.toasts) != 1 || f.toasts[0].Text != PageChanged {
				t.Fatalf("calls %v, toasts %+v", got, f.toasts)
			}
		})
	}
}

func TestOpenPagesActions(t *testing.T) {
	f := newPageFixture(t)
	p := f.open(t, "")
	// open_form opens the dialog with the form read.
	f.store.Action(f.ref, p.Page.Actions[0])
	until(t, f.l, func() bool { return p.Dialog != nil && !p.Dialog.Loading })
	if p.Dialog.Form.Title != "Add keyword" {
		t.Fatalf("dialog %+v", p.Dialog)
	}
	f.store.CloseDialog(f.ref)
	// run_pipeline with confirm asks first; then says pipelines can't
	// run yet.
	f.store.Action(f.ref, p.Page.Actions[1])
	if p.Ask == nil || p.Ask.Title != "Run btc_daily?" || len(f.toasts) != 0 {
		t.Fatalf("ask %+v", p.Ask)
	}
	f.store.Answer(f.ref, false)
	if p.Ask != nil || len(f.toasts) != 0 {
		t.Fatal("no should do nothing")
	}
	f.store.Action(f.ref, p.Page.Actions[1])
	f.store.Answer(f.ref, true)
	if len(f.toasts) != 1 || f.toasts[0].Text != NoPipelines {
		t.Fatalf("toasts %+v", f.toasts)
	}
	// open_page docks the page.
	f.store.Action(f.ref, view.Action{Label: "Other", OpenPage: "other"})
	if !slices.Equal(f.opened, []string{"other"}) {
		t.Fatalf("opened %v", f.opened)
	}
}

func TestOpenPagesRowActionAsksWritesAndUndoes(t *testing.T) {
	f := newPageFixture(t)
	p := f.open(t, "")
	f.answer(f.views.last(), allPlaces)
	until(t, f.l, func() bool { return !p.Blocks["1.0.0.0"].Loading })
	runs := f.views.count()
	f.forms.acted = []viewwrite.Acted{
		{Confirm: "Delete 2 rows?"},
		{Change: "ch1", Table: "btc_news", Rows: 2, Notice: "Deleted 2 rows from btc_news."},
		{OpenForm: "edit_keyword", Key: int64(7)},
	}
	f.store.RowAction(f.ref, "1.0.0.0", 0, []any{"a", "b"})
	until(t, f.l, func() bool { return p.Ask != nil })
	if p.Ask.Title != "Delete 2 rows?" {
		t.Fatalf("ask %+v", p.Ask)
	}
	f.store.Answer(f.ref, true)
	until(t, f.l, func() bool { return len(f.toasts) == 1 })
	if f.toasts[0].Text != "Deleted 2 rows from btc_news." || f.toasts[0].Action != "Undo" || p.Blocks["1.0.0.0"].Cleared != 1 {
		t.Fatalf("toast %+v", f.toasts[0])
	}
	// The write runs the data blocks again, not the form.
	if f.views.count() != runs+1 || slices.Contains(f.views.last().req.Only, "1.0.0.1") || len(f.views.last().req.Only) != 3 {
		t.Fatalf("after the write ran %v", f.views.last().req.Only)
	}
	f.toasts[0].OnAction()
	until(t, f.l, func() bool { return len(f.toasts) == 2 })
	if f.toasts[1].Text != "Undone." || !slices.Equal(f.forms.undone, []id.Change{"ch1"}) || f.views.count() != runs+2 {
		t.Fatalf("undo: %+v %v", f.toasts[1], f.forms.undone)
	}
	// An edit action opens its form on the row.
	f.store.RowAction(f.ref, "1.0.0.0", 1, []any{int64(7)})
	until(t, f.l, func() bool { return p.Dialog != nil && !p.Dialog.Loading })
	if p.Dialog.View != "edit_keyword" || p.Dialog.Key != int64(7) || p.Dialog.Values["keyword"].Text != "ETF" {
		t.Fatalf("dialog %+v", p.Dialog)
	}
}

func TestOpenPagesFormSubmit(t *testing.T) {
	f := newPageFixture(t)
	p := f.open(t, "")
	f.answer(f.views.last(), allPlaces)
	until(t, f.l, func() bool { b := p.Blocks["1.0.0.1"]; return b.Form != nil && !b.Form.Loading })
	form := p.Blocks["1.0.0.1"].Form
	fill := form.Fill

	f.forms.submit = viewwrite.Submitted{Errors: map[string]string{"keyword": "a row with this value already exists"}}
	f.store.Submit(f.ref, "1.0.0.1", map[string]viewwrite.Value{"keyword": {Text: "ETF"}})
	if !form.Busy {
		t.Fatal("a submit should be busy")
	}
	until(t, f.l, func() bool { return !form.Busy })
	if form.Errors["keyword"] == "" || form.Values["keyword"].Text != "ETF" || form.Fill != fill {
		t.Fatalf("failed submit: %+v", form)
	}
	runs := f.views.count()
	f.forms.submit = viewwrite.Submitted{Change: "ch2", Table: "watch_keywords", Notice: "Saved to watch_keywords."}
	f.store.Submit(f.ref, "1.0.0.1", map[string]viewwrite.Value{"keyword": {Text: "halving"}})
	until(t, f.l, func() bool { return !form.Busy })
	if len(form.Errors) != 0 || form.Fill != fill+1 || form.Values["keyword"].Text != "" {
		t.Fatalf("an insert form should start again: %+v", form)
	}
	if len(f.toasts) != 1 || f.toasts[0].Action != "Undo" || f.views.count() != runs+1 {
		t.Fatalf("toasts %+v, runs %d", f.toasts, f.views.count()-runs)
	}
	// The dialog closes on a write.
	f.store.Action(f.ref, p.Page.Actions[0])
	until(t, f.l, func() bool { return p.Dialog != nil && !p.Dialog.Loading })
	f.store.Submit(f.ref, "", map[string]viewwrite.Value{"keyword": {Text: "miners"}})
	until(t, f.l, func() bool { return p.Dialog == nil })
	if got := f.forms.seen(); !slices.Contains(got, "submit add_keyword miners") {
		t.Fatalf("calls %v", got)
	}
	// An upload reports on the UI thread.
	done := make(chan string, 1)
	f.store.Upload(f.ref, "1.0.0.1", "file", "a.png", func(float64) {}, func(key string, err error) { done <- key })
	if got := await(t, f.l, done); got != "uploads/a.png" {
		t.Fatalf("upload %q", got)
	}
}

// A failed submit that threw away the new file puts the row's own back in
// the field, so saving again keeps it.
func TestOpenPagesFormKeepsFile(t *testing.T) {
	f := newPageFixture(t)
	f.forms.forms["edit_keyword"] = viewwrite.Form{View: "edit_keyword", Action: "update",
		Values: map[string]viewwrite.Value{"keyword": {Text: "ETF"}, "file": {Text: "uploads/own.png"}}}
	p := f.open(t, "")
	f.answer(f.views.last(), allPlaces)
	until(t, f.l, func() bool { return !p.Blocks["1.0.0.0"].Loading })
	f.forms.acted = []viewwrite.Acted{{OpenForm: "edit_keyword", Key: int64(7)}}
	f.store.RowAction(f.ref, "1.0.0.0", 1, []any{int64(7)})
	until(t, f.l, func() bool { return p.Dialog != nil && !p.Dialog.Loading })
	form := p.Dialog
	f.forms.submit = viewwrite.Submitted{Errors: map[string]string{"keyword": "is taken"}, Removed: []string{"file"}}
	f.store.Submit(f.ref, "", map[string]viewwrite.Value{"keyword": {Text: "BTC"}, "file": {Text: "uploads/new.png"}})
	until(t, f.l, func() bool { return !form.Busy })
	if form.Values["file"].Text != "uploads/own.png" || form.Values["keyword"].Text != "BTC" {
		t.Errorf("after the failed submit: %+v", form.Values)
	}
}

// A page closes with its dock: closing the dock, docking a file in its
// place, or the page's delete stops its run. A page somehow left open
// with no dock runs nothing on a view change or a write: it closes
// (P3-09 review).
func TestStoresClosePagesNoLongerDocked(t *testing.T) {
	l := newLoop()
	views := &fakePageViews{}
	configs := &fakePageConfigs{pages: map[string]string{"bitcoin": testPage}}
	forms := &fakeForms{acted: []viewwrite.Acted{{Change: "ch1", Table: "btc_news", Rows: 1, Notice: "Deleted 1 row."}}}
	s := NewStores(API{Views: views, Configs: configs, Forms: forms}, l.post)
	defer s.Close()
	a, b := ChatRef{Project: "p1", Chat: "c1"}, ChatRef{Project: "p1", Chat: "c2"}
	show := func(ref ChatRef) *OpenPage {
		t.Helper()
		s.OpenPage(ref.Project, ref.Chat, "bitcoin", "")
		n := views.count()
		p := s.OpenPages.Show(ref, "bitcoin", "")
		until(t, l, func() bool { return views.count() == n+1 })
		return p
	}
	stopped := func(ref ChatRef) bool {
		views.mu.Lock()
		defer views.mu.Unlock()
		return len(views.stops) > 0 && views.stops[len(views.stops)-1] == runKey(ref)
	}

	show(a)
	s.Shell.Close(a)
	if s.OpenPages.Open[a] != nil || !stopped(a) {
		t.Fatal("closing the dock should close the page and stop its run")
	}
	show(a)
	s.OpenFile(a.Project, a.Chat, "a.png")
	if s.OpenPages.Open[a] != nil || !stopped(a) {
		t.Fatal("a file docked in its place should close the page")
	}
	show(a)
	s.Shell.ClosePage(a.Project, "bitcoin")
	if s.OpenPages.Open[a] != nil {
		t.Fatal("ClosePage should close the page")
	}

	// The safety net: the dock of b goes without the hook.
	pa := show(a)
	l.drain()
	show(b)
	delete(s.Shell.Open, b)
	views.mu.Lock()
	for _, r := range views.runs {
		if r.key == runKey(a) {
			r.out(viewrun.Answer{Block: &viewrun.Block{Place: "1.0.0.0", View: "btc_news_list", Type: "table"}})
		}
	}
	views.mu.Unlock()
	until(t, l, func() bool { return pa.Blocks["1.0.0.0"].Block != nil })
	runs := views.count()
	s.Apply(app.EventConfigs, project.ConfigsChanged{Project: "p1", Changes: []store.ConfigChange{{Kind: store.KindView, ID: "btc_news_list", Op: "save"}}})
	views.mu.Lock()
	for _, r := range views.runs[runs:] {
		if r.key == runKey(b) {
			t.Error("a view change ran a page no chat docks")
		}
	}
	views.mu.Unlock()
	if s.OpenPages.Open[b] != nil {
		t.Fatal("a page no chat docks should close on a change")
	}
	show(b)
	delete(s.Shell.Open, b)
	runs = views.count()
	s.OpenPages.RowAction(a, "1.0.0.0", 0, []any{"x"})
	until(t, l, func() bool { return len(s.Toasts) > 0 })
	views.mu.Lock()
	for _, r := range views.runs[runs:] {
		if r.key == runKey(b) {
			t.Error("a write ran a page no chat docks")
		}
	}
	views.mu.Unlock()
	// A write to the data closes nothing: Keep closes a page no chat
	// docks.
	if s.OpenPages.Open[a] == nil {
		t.Fatal("a write should keep the docked page")
	}
}

func TestStoresApplyConfigsReachesOpenPages(t *testing.T) {
	l := newLoop()
	views := &fakePageViews{}
	configs := &fakePageConfigs{pages: map[string]string{"bitcoin": testPage}}
	s := NewStores(API{Views: views, Configs: configs, Forms: &fakeForms{}}, l.post)
	defer s.Close()
	ref := ChatRef{Project: "p1", Chat: "c1"}
	s.OpenPage(ref.Project, ref.Chat, "bitcoin", "")
	s.OpenPages.Show(ref, "bitcoin", "")
	until(t, l, func() bool { return views.count() == 1 })
	s.Apply(app.EventConfigs, project.ConfigsChanged{Project: "p1", Changes: []store.ConfigChange{{Kind: store.KindPage, ID: "bitcoin", Op: "delete"}}})
	if s.OpenPages.Open[ref] != nil || s.Shell.Open[ref].Key != "" {
		t.Fatal("a deleted page should close in the store and the shell")
	}
}
