package state

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/app"
	"github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/store"
	"github.com/amir-saatchi/jenab/internal/viewrun"
)

type fakeMCP struct {
	mu       sync.Mutex
	waiting  []app.MCPApproval
	answers  []string
	changes  map[id.Project][]app.MCPChange
	reads    int
	undos    []string
	lists    int   // Waiting calls
	versions []int // the versions answered
	err      error // Answer's error
}

func (f *fakeMCP) Waiting(context.Context) ([]app.MCPApproval, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lists++
	return f.waiting, nil
}

func (f *fakeMCP) Answer(_ context.Context, wid string, version int, g chat.Grant, note string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.answers = append(f.answers, wid+"|"+string(g)+"|"+note)
	f.versions = append(f.versions, version)
	return f.err
}

func (f *fakeMCP) Changes(_ context.Context, p id.Project) ([]app.MCPChange, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads++
	return f.changes[p], nil
}

func (f *fakeMCP) Undo(_ context.Context, p id.Project, c id.Change, redo bool) (store.UndoResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	op := "undo"
	if redo {
		op = "redo"
	}
	f.undos = append(f.undos, string(p)+"|"+string(c)+"|"+op)
	return store.UndoResult{}, nil
}

func (f *fakeMCP) count(fn func() int) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return fn()
}

// An outside write to a project's tables (another app over MCP, an undo)
// runs again the blocks of its open pages whose queries read a table
// written, and nothing for another table or another project (SPEC 8.12).
// A burst of writes runs them once, after it.
func TestStoresTablesRefreshOpenPages(t *testing.T) {
	l := newLoop()
	views := &fakePageViews{}
	configs := &fakePageConfigs{pages: map[string]string{"bitcoin": testPage}}
	s := NewStores(API{Views: views, Configs: configs, Forms: &fakeForms{}}, l.post)
	defer s.Close()
	s.OpenPages.TablesDelay = 50 * time.Millisecond
	ref := ChatRef{Project: "p1", Chat: "c1"}
	s.OpenPage(ref.Project, ref.Chat, "bitcoin", "")
	p := s.OpenPages.Show(ref, "bitcoin", "")
	until(t, l, func() bool { return views.count() == 1 })
	// The blocks answer, with the names their queries read.
	reads := map[string][]string{
		"btc_last_price":  {"select", "price", "from", "prices"},
		"btc_price_chart": {"select", "day", "price", "from", "prices"},
		"btc_news_list":   {"select", "title", "from", "btc_news"},
	}
	run := views.last()
	for place, b := range p.Blocks {
		if r, ok := reads[b.View]; ok {
			run.out(viewrun.Answer{Block: &viewrun.Block{Place: place, View: b.View, Type: "table", Reads: r}})
		}
	}
	run.done(nil)
	until(t, l, func() bool { return p.Blocks["1.0.0.0"].Block != nil })
	settled := func() {
		t.Helper()
		time.Sleep(150 * time.Millisecond) // past TablesDelay
		l.drain()
	}
	for _, c := range []project.TablesChanged{
		{Project: "p2", Tables: []string{"prices"}}, // another project
		{Project: "p1", Tables: []string{"coins"}},  // a table no block reads
	} {
		s.Apply(app.EventTables, c)
	}
	settled()
	if n := views.count(); n != 1 {
		t.Fatalf("a write no block reads ran the page: %d runs", n)
	}
	// A burst: one run after it, of the blocks that read prices.
	for range 5 {
		s.Apply(app.EventTables, project.TablesChanged{Project: "p1", Tables: []string{"Prices"}})
	}
	until(t, l, func() bool { return views.count() == 2 })
	settled()
	if n := views.count(); n != 2 {
		t.Fatalf("the burst ran the page %d times", n-1)
	}
	only := views.last().req.Only
	var got []string
	for _, place := range only {
		got = append(got, p.Blocks[place].View)
	}
	slices.Sort(got)
	if strings.Join(got, ",") != "btc_last_price,btc_price_chart" {
		t.Errorf("ran %v", got)
	}
	// The page stays open.
	if s.OpenPages.Open[ref] != p {
		t.Error("the page closed")
	}
}

// A write while a page's first run is on its way runs again, once that
// run ends, the blocks that read a table written: the run may have read
// before the write.
func TestStoresTablesDuringTheFirstRun(t *testing.T) {
	for _, c := range []struct {
		table string
		fail  bool   // btc_news_list fails, as a table it reads was just made
		want  string // the views run again
	}{
		{"prices", false, "btc_last_price,btc_price_chart"},
		{"coins", false, ""},
		{"coins", true, "btc_news_list"},
	} {
		l := newLoop()
		views := &fakePageViews{}
		configs := &fakePageConfigs{pages: map[string]string{"bitcoin": testPage}}
		s := NewStores(API{Views: views, Configs: configs, Forms: &fakeForms{}}, l.post)
		s.OpenPages.TablesDelay = 20 * time.Millisecond
		ref := ChatRef{Project: "p1", Chat: "c1"}
		s.OpenPage(ref.Project, ref.Chat, "bitcoin", "")
		p := s.OpenPages.Show(ref, "bitcoin", "")
		until(t, l, func() bool { return views.count() == 1 })
		s.Apply(app.EventTables, project.TablesChanged{Project: "p1", Tables: []string{c.table}})
		time.Sleep(100 * time.Millisecond) // past TablesDelay
		l.drain()
		if n := views.count(); n != 1 {
			t.Fatalf("%s: the write stopped the first run: %d runs", c.table, n)
		}
		reads := map[string][]string{
			"btc_last_price":  {"prices"},
			"btc_price_chart": {"prices"},
			"btc_news_list":   {"btc_news"},
		}
		run := views.last()
		for place, b := range p.Blocks {
			if r, ok := reads[b.View]; ok {
				blk := &viewrun.Block{Place: place, View: b.View, Type: "table", Reads: r}
				if c.fail && b.View == "btc_news_list" {
					blk.Reads, blk.Error = nil, "no such table: btc_news"
				}
				run.out(viewrun.Answer{Block: blk})
			}
		}
		run.done(nil)
		l.drain()
		var got []string
		if views.count() == 2 {
			for _, place := range views.last().req.Only {
				got = append(got, p.Blocks[place].View)
			}
		} else if views.count() > 2 {
			t.Fatalf("%s: %d runs", c.table, views.count())
		}
		slices.Sort(got)
		if strings.Join(got, ",") != c.want {
			t.Errorf("%s: ran %v again", c.table, got)
		}
		for _, b := range p.Blocks {
			if len(b.written) > 0 {
				t.Errorf("%s: %s keeps %v", c.table, b.View, b.written)
			}
		}
		s.Close()
	}
}

// An answer the app refuses because the card's options changed leaves
// the card, drawn again as the app has it; only a card that is gone
// leaves the list.
// An answer carries the version of the card the user saw.
func TestStoresMCPAnswerSendsTheVersion(t *testing.T) {
	l := newLoop()
	api := &fakeMCP{}
	m := NewMCP(api, l.post, func(err error) { t.Error(err) })
	m.Set([]app.MCPApproval{{ID: "w1", Version: 3, Card: chat.Approval{Options: []chat.ApprovalOption{{Grant: chat.GrantOnce}}}}})
	m.Answer("w1", chat.GrantOnce)
	until(t, l, func() bool { return !m.Answering["w1"] })
	if got := api.count(func() int { return len(api.versions) }); got != 1 || api.versions[0] != 3 {
		t.Errorf("versions %v", api.versions)
	}
}

// A card the list doesn't have isn't answered: no version 0 goes out;
// the list is read again, and the user is asked to choose again.
func TestStoresMCPAnswerUnlistedCard(t *testing.T) {
	l := newLoop()
	var errs []error
	api := &fakeMCP{}
	m := NewMCP(api, l.post, func(err error) { errs = append(errs, err) })
	m.Answer("w9", chat.GrantOnce)
	until(t, l, func() bool { return api.count(func() int { return api.lists }) == 1 })
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "choose again") || m.Answering["w9"] {
		t.Errorf("errors %v, answering %v", errs, m.Answering)
	}
	if n := api.count(func() int { return len(api.answers) }); n != 0 {
		t.Errorf("%d answers sent", n)
	}
}

func TestStoresMCPAnswerRefused(t *testing.T) {
	for _, c := range []struct {
		kind string
		stay bool
	}{{app.KindInvalid, true}, {app.KindNotFound, false}} {
		l := newLoop()
		var errs []error
		card := app.MCPApproval{ID: "w1", Project: "p1", Client: "claude-code",
			Card: chat.Approval{Ask: "Add 1 row?", Options: []chat.ApprovalOption{{Label: "Once", Grant: chat.GrantOnce}, {Label: "Always", Grant: chat.GrantAlways}}}}
		now := card
		now.Card.Options = []chat.ApprovalOption{{Label: "Once (replaces the earlier Always)", Grant: chat.GrantOnce}}
		api := &fakeMCP{waiting: []app.MCPApproval{now}, err: &app.UIError{Kind: c.kind, Message: "x"}}
		m := NewMCP(api, l.post, func(err error) { errs = append(errs, err) })
		m.Set([]app.MCPApproval{card})
		m.Answer("w1", chat.GrantAlways)
		until(t, l, func() bool { return !m.Answering["w1"] && len(errs) == 1 })
		if c.stay {
			until(t, l, func() bool {
				return api.count(func() int { return api.lists }) == 1 && len(m.Waiting) == 1 && len(m.Waiting[0].Card.Options) == 1
			})
			continue
		}
		l.drain()
		if len(m.Waiting) != 0 || api.count(func() int { return api.lists }) != 0 {
			t.Errorf("%s: %+v, %d reads", c.kind, m.Waiting, api.lists)
		}
	}
}

func TestStoresMCPWaiting(t *testing.T) {
	l := newLoop()
	sys := &fakeServices{}
	api := &fakeMCP{changes: map[id.Project][]app.MCPChange{}}
	s := NewStores(API{System: sys, MCP: api}, l.post)
	defer s.Close()
	card := app.MCPApproval{ID: "w1", Project: "p1", ProjectName: "Coins", Client: "claude-code",
		Card: chat.Approval{Ask: "Add 1 row to prices in Coins?", Options: []chat.ApprovalOption{{Grant: chat.GrantOnce}, {Grant: chat.GrantDeny}}}, At: time.Now()}
	s.Apply(app.EventMCPWaiting, []app.MCPApproval{card})
	until(t, l, func() bool { return len(sys.notifications()) == 1 })
	if n := sys.notifications()[0]; n.Title != "Claude Code is waiting for your approval" || n.Body != card.Card.Ask || n.Project != "p1" {
		t.Errorf("notification %+v", n)
	}
	if len(s.MCP.Waiting) != 1 || len(s.MCP.WaitingIn("p1")) != 1 || len(s.MCP.WaitingIn("p2")) != 0 {
		t.Fatalf("waiting %+v", s.MCP.Waiting)
	}
	// The same list again notifies nothing new; an active window shows the
	// card itself.
	s.Apply(app.EventMCPWaiting, []app.MCPApproval{card})
	s.WindowActive = func() bool { return true }
	second := card
	second.ID = "w2"
	s.Apply(app.EventMCPWaiting, []app.MCPApproval{card, second})
	l.drain()
	if n := len(sys.notifications()); n != 1 {
		t.Errorf("%d notifications", n)
	}
	// Deny sends the note typed on the card.
	*s.MCP.Note("w1") = "not now"
	s.MCP.Answer("w1", chat.GrantDeny)
	s.MCP.Answer("w1", chat.GrantDeny) // a second click while it goes in does nothing
	until(t, l, func() bool { return api.count(func() int { return len(api.answers) }) == 1 && !s.MCP.Answering["w1"] })
	if a := api.answers[0]; a != "w1|deny|not now" {
		t.Errorf("answer %q", a)
	}
	s.Apply(app.EventMCPWaiting, []app.MCPApproval{second})
	if _, ok := s.MCP.Notes["w1"]; ok || len(s.MCP.Waiting) != 1 {
		t.Error("an answered card should leave nothing behind")
	}
}

func TestStoresMCPChanges(t *testing.T) {
	l := newLoop()
	api := &fakeMCP{changes: map[id.Project][]app.MCPChange{
		"p1": {{ChangeEntry: store.ChangeEntry{ID: "c1", Target: "table:prices", Op: "insert", Inserted: 2}, Client: "claude-code"}},
	}}
	s := NewStores(API{MCP: api}, l.post)
	defer s.Close()
	// A project not shown isn't read on a write.
	s.Apply(app.EventTables, project.TablesChanged{Project: "p1", Tables: []string{"prices"}})
	l.drain()
	if api.count(func() int { return api.reads }) != 0 {
		t.Fatal("read a list not shown")
	}
	s.MCP.LoadChanges("p1")
	until(t, l, func() bool { return len(s.MCP.Changes["p1"]) == 1 })
	s.Apply(app.EventTables, project.TablesChanged{Project: "p1", Tables: []string{"prices"}})
	until(t, l, func() bool { return api.count(func() int { return api.reads }) == 2 })
	done := false
	s.MCP.Undo("p1", "c1", false, func(_ store.UndoResult, err error) { done = err == nil })
	until(t, l, func() bool { return done && api.count(func() int { return api.reads }) == 3 })
	if u := api.undos; len(u) != 1 || u[0] != "p1|c1|undo" {
		t.Errorf("undos %v", u)
	}
}

// A project another app made reads the projects and the settings again,
// so a change to the settings made outside the UI shows too.
func TestStoresProjectsEventReadsTheSettings(t *testing.T) {
	l := newLoop()
	f := &fakeSettings{}
	s := NewStores(API{Settings: f, Projects: &fakeProjects{}}, l.post)
	defer s.Close()
	if err := await(t, l, s.Settings.Load()); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.disk.MCPOff = []string{"p9"}
	f.mu.Unlock()
	s.Apply(app.EventProjects, id.Project("p9"))
	until(t, l, func() bool { return s.Settings.View != nil && len(s.Settings.View.Settings.MCPOff) == 1 })
}
