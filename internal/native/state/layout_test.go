package state

// The layout per chat and the page notices after the P3-10 review: saves
// at close, debounced, retried; docks in a chat not shown; the history of
// docks; the notices' timing; restored files; the Pages list.

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/agent"
	"github.com/amir-saatchi/jenab/internal/app"
	"github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/store"
)

// fakeLayouts is the LayoutsAPI, and the chat service's Send, which all
// log in one place, in order.
type fakeLayouts struct {
	ActionsAPI
	mu      sync.Mutex
	layouts map[id.Chat]string
	saves   int
	fail    int
	log     []string
	shown   shownReport
	// hold, when not nil, holds each SaveLayout until it is closed.
	hold chan struct{}
}

func newFakeLayouts() *fakeLayouts { return &fakeLayouts{layouts: map[id.Chat]string{}} }

func (f *fakeLayouts) Layouts(_ context.Context, p id.Project) (map[id.Chat]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[id.Chat]string{}
	for c, l := range f.layouts {
		out[c] = l
	}
	return out, nil
}

func (f *fakeLayouts) SaveLayout(_ context.Context, p id.Project, c id.Chat, l string) error {
	if f.hold != nil {
		<-f.hold
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail > 0 {
		f.fail--
		return errors.New("the disk is full")
	}
	f.layouts[c] = l
	f.saves++
	f.log = append(f.log, "save "+string(c))
	return nil
}

func (f *fakeLayouts) PageOpened(_ context.Context, p id.Project, c id.Chat, v agent.PageView) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.log = append(f.log, "told "+string(c)+" "+v.Text())
	return nil
}

func (f *fakeLayouts) PageClosed(_ context.Context, p id.Project, c id.Chat) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.log = append(f.log, "closed "+string(c))
	return nil
}

func (f *fakeLayouts) Shown(_ context.Context, p id.Project, c id.Chat, file bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.shown = shownReport{ChatRef{p, c}, file}
	return nil
}

func (f *fakeLayouts) Send(_ context.Context, p id.Project, c id.Chat, text string, _ *chat.Quote) (id.Message, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.log = append(f.log, "send "+string(c)+" "+text)
	return "m1", nil
}

func (f *fakeLayouts) layout(c id.Chat) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.layouts[c]
}

func (f *fakeLayouts) has(line string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Contains(f.log, line)
}

func (f *fakeLayouts) saved() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.saves
}

func (f *fakeLayouts) takeLog() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	l := f.log
	f.log = nil
	return l
}

func (f *fakeLayouts) lastShown() shownReport {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.shown
}

// layoutStores are stores with fl as their layouts, the bitcoin and news
// pages, and project p1's layouts read; wait is layoutWait.
func layoutStores(t *testing.T, fl *fakeLayouts, wait time.Duration) (*Stores, *fakePageViews, *loop) {
	t.Helper()
	old := layoutWait
	layoutWait = wait
	t.Cleanup(func() { layoutWait = old })
	f, fp, l := &fakeServices{}, &fakeProjects{}, newLoop()
	views := &fakePageViews{}
	configs := &fakePageConfigs{pages: map[string]string{"bitcoin": testPage, "news": "version: 1\nid: news\ntitle: News\nrows:\n  - [ { heading: \"News\" } ]\n"}}
	s := NewStores(API{Projects: fp, Chats: f, Settings: &fakeSettings{}, System: f, Layouts: fl, Actions: fl,
		Views: views, Configs: configs, Forms: &fakeForms{}}, l.post)
	t.Cleanup(s.Close)
	s.loadLayouts("p1", nil)
	until(t, l, func() bool { return s.lay.loaded["p1"] })
	return s, views, l
}

// show shows chat c of p1 and syncs the layouts, as a frame does.
func show(s *Stores, c id.Chat) ChatRef {
	ref := ChatRef{"p1", c}
	s.Nav.Go(s.Nav.chatPlace(ref))
	s.SyncLayout()
	return ref
}

// openPageNotice is an open_page call's notice for chat c.
func openPageNotice(s *Stores, c id.Chat, page, filters string, dock bool) {
	s.Apply(app.EventPart, chat.PartDone{Project: "p1", Chat: c, Index: 1, Part: chat.Part{Kind: chat.PartNotice,
		Notice: &chat.Notice{Kind: chat.NoticeOpenPage, Text: "Opened " + page, Target: "page:" + page, Details: filters, Dock: dock}}})
	s.SyncLayout()
}

// Quitting right after a change still saves it, with the chat used last
// and the notice queued; the next start opens there as it was left
// (review point 1).
func TestLayoutsSaveOnClose(t *testing.T) {
	fl := newFakeLayouts()
	s, _, l := layoutStores(t, fl, time.Hour) // no wait ends in the test
	show(s, "mother")
	a := show(s, "a")
	s.dockPage(a, "news", "", true)
	s.Shell.Swap("p1")
	s.SyncLayout()
	s.pageTold(a, agent.PageView{Page: "news"})
	l.drain()
	same(t, fl.saved(), 0)
	s.Close()
	if js := fl.layout("a"); !strings.Contains(js, `"key":"news"`) || !strings.Contains(js, `"side":"left"`) || !strings.Contains(js, `"used"`) {
		t.Errorf("a's layout at close: %s", js)
	}
	if log := fl.takeLog(); !slices.Contains(log, "told a [user opened page news]") {
		t.Errorf("the notice queued was dropped: %q", log)
	}

	// The next start opens at a, with its page and side.
	f, fp, l2 := &fakeServices{}, &fakeProjects{}, newLoop()
	f.push(func() (app.ChatSnapshot, error) { return storeSnap("a", 1, agent.Live{}), nil })
	s2 := NewStores(API{Projects: fp, Chats: f, Settings: &fakeSettings{}, System: f, Layouts: fl}, l2.post)
	defer s2.Close()
	s2.OpenProject("p1", "")
	until(t, l2, func() bool { pl := s2.Nav.Current(); return pl != nil && pl.Chat == "a" })
	s2.SyncLayout()
	same(t, s2.Shell.Open[a], Docked{Kind: "page", Key: "news"})
	same(t, s2.Shell.Side["p1"], DockLeft)
}

// A drag saves once, at its end: each change starts the wait again; a
// frame with no change saves nothing (review point 7).
func TestALayoutSavesOnceAfterItsLastChange(t *testing.T) {
	fl := newFakeLayouts()
	s, _, l := layoutStores(t, fl, 60*time.Millisecond)
	show(s, "a")
	until(t, l, func() bool { return fl.saved() == 1 }) // the first show
	for w := 400; w < 600; w += 20 {
		s.Shell.SetWidth("p1", float64(w))
		s.SyncLayout()
		time.Sleep(10 * time.Millisecond)
		l.drain()
	}
	same(t, fl.saved(), 1)
	until(t, l, func() bool { return fl.saved() == 2 })
	if !strings.Contains(fl.layout("a"), `"width":580`) {
		t.Errorf("saved %s", fl.layout("a"))
	}
	for range 5 {
		s.SyncLayout()
	}
	if s.lay.dirty[ChatRef{"p1", "a"}] {
		t.Error("a frame with no change marks the layout")
	}
	time.Sleep(100 * time.Millisecond)
	l.drain()
	same(t, fl.saved(), 2)
}

// A save that failed is tried again at the next flush (review point 8).
func TestAFailedLayoutSaveIsTriedAgain(t *testing.T) {
	fl := newFakeLayouts()
	s, _, l := layoutStores(t, fl, time.Hour)
	a := show(s, "a")
	s.dockPage(a, "news", "", true)
	fl.fail = 1
	s.FlushLayouts()
	until(t, l, func() bool { return len(s.Toasts) == 1 })
	same(t, fl.saved(), 0)
	if s.lay.saved[a] != "" {
		t.Errorf("a failed save was noted as saved: %s", s.lay.saved[a])
	}
	s.FlushLayouts()
	until(t, l, func() bool { return fl.saved() == 1 })
	if !strings.Contains(fl.layout("a"), `"key":"news"`) {
		t.Errorf("saved %s", fl.layout("a"))
	}
}

// The queue never blocks: a call given while another under its key waits
// takes its place, and take runs one at once (review point 15).
func TestTheSerialQueueCoalesces(t *testing.T) {
	q := newSerialQueue()
	block := make(chan struct{})
	var mu sync.Mutex
	var ran []int
	note := func(n int) func() { return func() { mu.Lock(); ran = append(ran, n); mu.Unlock() } }
	q.put(serialKey{kind: "first"}, func() { <-block })
	stop := make(chan struct{})
	go q.loop(stop)
	done := make(chan struct{})
	go func() {
		for i := range 10_000 {
			q.put(serialKey{kind: "notice", ref: ChatRef{"p1", "a"}}, note(i))
			q.put(serialKey{kind: "layout", ref: ChatRef{"p1", "a"}}, note(-i))
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("put blocked")
	}
	q.put(serialKey{kind: "x"}, note(7))
	close(block)
	q.take(serialKey{kind: "x"}) // after the call on its way
	close(stop)
	q.drain()
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(ran, []int{7, 9_999, -9_999}) && !slices.Equal(ran, []int{9_999, -9_999, 7}) && !slices.Equal(ran, []int{9_999, 7, -9_999}) {
		t.Errorf("ran %v", ran)
	}
}

// open_page docks only with its notice's Dock, and only while its chat is
// still the one shown with no file docked: the agent learnt what is shown
// a moment before, so else the chip docks it (review points 4, round 2).
// A dock the app makes in a chat not shown, as Back or a restore does,
// leaves the chat shown's list and tab; with no chat shown the tab goes to
// the chat's own layout (review points 2, 3).
func TestOpenPageInAChatNotShown(t *testing.T) {
	fl := newFakeLayouts()
	s, _, l := layoutStores(t, fl, time.Hour)
	show(s, "b")
	a := show(s, "a")
	until(t, l, func() bool { return fl.lastShown() == shownReport{ref: a} })
	s.dockPage(a, "news", "", true)
	s.SetListHidden(false)
	s.Shell.RightTab = TabLinks
	s.SyncLayout()
	b := ChatRef{"p1", "b"}

	openPageNotice(s, "a", "bitcoin", "", false)
	same(t, s.Shell.Open[a].Key, "news")
	// b's agent was told b was shown; the user is at a now.
	openPageNotice(s, "b", "bitcoin", `{"coin":"BTC"}`, true)
	if d, ok := s.Shell.Open[b]; ok {
		t.Errorf("a page docked in a chat no longer shown: %+v", d)
	}
	same(t, s.Shell.Open[a].Key, "news")
	// Its chip docks it there, from b.
	show(s, "b")
	s.OpenPage("p1", "b", "bitcoin", `{"coin":"BTC"}`)
	same(t, s.Shell.Open[b], Docked{Kind: "page", Key: "bitcoin", Filters: `{"coin":"BTC"}`})

	// The app docks in a, not shown: b's list and tab stay.
	s.SetListHidden(false)
	s.Shell.RightTab = TabLinks
	s.SyncLayout()
	s.CloseDock(a)
	s.dockPage(a, "news", "", false)
	same(t, s.Shell.Open[a].Key, "news")
	same(t, s.Shell.ListShown, true)
	same(t, s.Shell.RightTab, TabLinks)
	same(t, s.lay.of[a].Tab, TabPages)
	show(s, "a")
	same(t, s.Shell.RightTab, TabPages)
	show(s, "b")
	same(t, s.Shell.RightTab, TabLinks)
	same(t, s.ListHidden(), false)

	// No chat shown: the chat's own layout gets the tab, not the Shell;
	// open_page docks nothing.
	s.Nav.Go(Place{View: ViewSettings})
	s.SyncLayout()
	until(t, l, func() bool { return fl.lastShown() == shownReport{} })
	s.Shell.RightTab = TabFiles
	openPageNotice(s, "a", "bitcoin", "", true)
	same(t, s.Shell.Open[a].Key, "news")
	s.CloseDock(b)
	s.dockPage(b, "news", "", false)
	same(t, s.Shell.RightTab, TabFiles)
	same(t, s.lay.of[b].Tab, TabPages)

	// The agents were told a is shown with no file; the user docks one
	// before the notice comes: the file stays, and the chip docks it.
	show(s, "a")
	until(t, l, func() bool { return fl.lastShown() == shownReport{ref: a} })
	s.OpenFile("p1", "a", "notes/a.md")
	openPageNotice(s, "a", "bitcoin", "", true)
	same(t, s.Shell.Open[a], Docked{Kind: "file", Key: "notes/a.md"})
	s.OpenPage("p1", "a", "bitcoin", "")
	same(t, s.Shell.Open[a], Docked{Kind: "page", Key: "bitcoin"})
	if log := fl.takeLog(); slices.ContainsFunc(log, func(s string) bool { return strings.HasPrefix(s, "told") }) {
		t.Errorf("open_page told the agent: %q", log)
	}
}

// Back and forward: the user's docks are steps, the app's aren't and
// keep the steps forward; a page comes back with the chat's latest
// filters; back to a step without a dock leaves a page the app docked
// (review points 10, 11).
func TestTheHistoryOfDocks(t *testing.T) {
	fl := newFakeLayouts()
	s, _, _ := layoutStores(t, fl, time.Hour)
	a := show(s, "a")
	steps := func() int { return len(s.Nav.History.Places) }
	s.dockPage(a, "bitcoin", "", true)
	s.SyncLayout()
	same(t, steps(), 2)
	s.pageFiltered(a, "bitcoin", `{"coin":"ETH"}`)
	s.CloseDock(a)
	s.SyncLayout()
	same(t, steps(), 3)
	s.Back()
	s.SyncLayout()
	same(t, s.Shell.Open[a], Docked{Kind: "page", Key: "bitcoin", Filters: `{"coin":"ETH"}`})
	// An open_page dock replaces the step: forward stays.
	openPageNotice(s, "a", "news", "", true)
	same(t, steps(), 3)
	same(t, s.Nav.History.Index, 1)
	same(t, s.Nav.Current().Dock.Key, "news")
	// Back to the chat alone leaves the page the agent docked.
	s.Back()
	s.SyncLayout()
	same(t, s.Shell.Open[a].Key, "news")
	// The user's dock cuts forward history, as a step.
	s.dockPage(a, "bitcoin", "", true)
	s.SyncLayout()
	same(t, s.Nav.History.Index, len(s.Nav.History.Places)-1)
	same(t, s.Nav.Current().Dock.Key, "bitcoin")
}

// The page docked already, opened again from its row, keeps its filters
// and runs nothing (review point 12).
func TestOpeningTheDockedPageAgainKeepsIt(t *testing.T) {
	fl := newFakeLayouts()
	s, views, l := layoutStores(t, fl, time.Hour)
	a := show(s, "a")
	s.OpenPage("p1", "a", "bitcoin", "")
	s.OpenPages.Show(a, "bitcoin", "")
	until(t, l, func() bool { return views.count() == 1 })
	s.pageFiltered(a, "bitcoin", `{"coin":"ETH"}`)
	s.OpenPages.Open[a].Filters = `{"coin":"ETH"}`
	s.OpenPage("p1", "a", "bitcoin", "")
	same(t, s.Shell.Open[a].Filters, `{"coin":"ETH"}`)
	if _, ok := s.OpenPages.tells[a]; ok {
		t.Error("opening the page again is told")
	}
	s.OpenPages.Show(a, "bitcoin", s.Shell.Open[a].Filters)
	l.drain()
	same(t, views.count(), 1)
}

// The notices: a first run that fails still tells, with the defaults; the
// notice goes before the message sent next; a closed page's notice and
// open go (review point 5).
func TestPageNoticesInTime(t *testing.T) {
	fl := newFakeLayouts()
	s, views, l := layoutStores(t, fl, time.Hour)
	a := show(s, "a")
	open := func(page string) *OpenPage {
		t.Helper()
		n := views.count()
		s.OpenPage("p1", "a", page, "")
		p := s.OpenPages.Show(a, page, "")
		until(t, l, func() bool { return views.count() == n+1 })
		return p
	}
	// (a) The run fails before binding: told with the defaults.
	open("bitcoin")
	views.last().done(errors.New("the database is locked"))
	until(t, l, func() bool { return fl.has("told a [user opened page bitcoin: from_date = today-30d, coin = none]") })
	fl.takeLog()

	// (b) A notice waiting for its run goes with the message, before it.
	open("news")
	s.Actions.Send("p1", "a", "why?", nil, nil)
	until(t, l, func() bool { return fl.has("send a why?") })
	// Opening news closed bitcoin first.
	if log := fl.takeLog(); !slices.Equal(log, []string{"closed a", "told a [user opened page news]", "send a why?"}) {
		t.Errorf("the log %q", log)
	}

	// (c, d) Closed before the next request: the notice goes; an open
	// still to tell is dropped, so a restore isn't told as the user's.
	fl.hold = make(chan struct{})
	s.serially("layout", ChatRef{"p1", "x"}, func() { _ = fl.SaveLayout(context.Background(), "p1", "x", "{}") })
	s.pageTold(a, agent.PageView{Page: "news"})
	s.OpenPages.Tell(a, "news")
	s.CloseDock(a)
	if _, ok := s.OpenPages.tells[a]; ok {
		t.Error("the open still to tell stayed")
	}
	close(fl.hold)
	until(t, l, func() bool { return fl.has("closed a") })
	if log := fl.takeLog(); slices.ContainsFunc(log, func(s string) bool { return strings.HasPrefix(s, "told") }) {
		t.Errorf("a closed page's notice went: %q", log)
	}
}

// A file restored from a layout that is gone closes quietly; a layout's
// side, width and tab are checked as they are read (review points 9, 16).
func TestARestoredFileThatIsGoneCloses(t *testing.T) {
	fl := newFakeLayouts()
	fl.layouts["a"] = `{"dock":{"kind":"file","key":"gone.md"},"side":"up","width":5,"tab":"x"}`
	fl.layouts["b"] = `{"side":"left","width":100,"tab":"links"}`
	fl.layouts["c"] = `{"side":"right","width":99999}`
	s, _, _ := layoutStores(t, fl, time.Hour)
	a := ChatRef{"p1", "a"}
	same(t, s.Shell.Open[a], Docked{Kind: "file", Key: "gone.md"})
	same(t, *s.lay.of[a], layout{})
	same(t, s.lay.of[ChatRef{"p1", "b"}].Width, MinDock)
	same(t, s.lay.of[ChatRef{"p1", "b"}].Tab, TabLinks)
	same(t, s.lay.of[ChatRef{"p1", "c"}].Width, maxDockWidth)
	show(s, "a")
	s.Files.Missing("p1", "gone.md")
	s.SyncLayout()
	if _, ok := s.Shell.Open[a]; ok {
		t.Error("the file gone stayed docked")
	}
	same(t, len(s.Nav.History.Places), 1)
	same(t, len(s.Toasts), 0)
	// One the user opened stays, to say it is gone.
	s.OpenFile("p1", "a", "gone.md")
	s.Files.Missing("p1", "gone.md")
	same(t, s.Shell.Open[a].Key, "gone.md")
}

// A project opens at its chat though the dock shown changes meanwhile
// (review point 14).
func TestOpeningAProjectWhileTheDockChanges(t *testing.T) {
	fl := newFakeLayouts()
	s, _, l := layoutStores(t, fl, time.Hour)
	show(s, "a")
	f := s.Threads.api.(*fakeServices)
	f.push(func() (app.ChatSnapshot, error) { return storeSnap("mother", 1, agent.Live{}), nil })
	s.OpenProject("p2", "")
	openPageNotice(s, "a", "news", "", true) // the dock shown changes
	until(t, l, func() bool { pl := s.Nav.Current(); return pl.Project == "p2" })
}

// The Pages list sorts by title as the search folds it, and a failed
// read is tried again (review point 13).
func TestThePagesListSortsAndRetries(t *testing.T) {
	old := pageListRetry
	pageListRetry = 10 * time.Millisecond
	t.Cleanup(func() { pageListRetry = old })
	api := &fakePageList{err: errors.New("locked"), items: []app.ConfigItem{
		{ID: "zeta", Title: "Alpha"}, {ID: "a", Title: "بیت‌کوین"}, {ID: "b", Title: "بیتکوین ۲"}, {ID: "c", Title: "apple"}, {ID: "d"},
	}}
	l := newLoop()
	pl := NewPageList(api, l.post)
	pl.Ensure("p1")
	until(t, l, func() bool { return pl.Err["p1"] != "" })
	pl.Ensure("p1") // too soon
	same(t, api.calls(), 1)
	time.Sleep(20 * time.Millisecond)
	api.mu.Lock()
	api.err = nil
	api.mu.Unlock()
	pl.Ensure("p1")
	until(t, l, func() bool { return pl.ByProject["p1"] != nil })
	var ids []string
	for _, it := range pl.ByProject["p1"] {
		ids = append(ids, it.ID)
	}
	if !slices.Equal(ids, []string{"zeta", "c", "d", "a", "b"}) {
		t.Errorf("sorted %v", ids)
	}
	same(t, pl.Err["p1"], "")
}

type fakePageList struct {
	mu    sync.Mutex
	err   error
	items []app.ConfigItem
	n     int
}

func (f *fakePageList) List(context.Context, id.Project, store.ConfigKind) ([]app.ConfigItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.n++
	if f.err != nil {
		return nil, f.err
	}
	return slices.Clone(f.items), nil
}

func (f *fakePageList) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.n
}

// A project opens at the chat used last that its list shows: the chat
// service gives an archived chat's layout without "used" (review round 2,
// point 1).
func TestAnArchivedChatIsNotUsedLast(t *testing.T) {
	fl := newFakeLayouts()
	fl.layouts["a"] = `{"dock":{"kind":"page","key":"news"}}` // archived, used last
	fl.layouts["b"] = `{"used":"2026-12-01T10:00:00Z"}`
	fl.layouts["mother"] = `{"used":"2026-11-01T10:00:00Z"}`
	f, fp, l := &fakeServices{}, &fakeProjects{}, newLoop()
	f.push(func() (app.ChatSnapshot, error) { return storeSnap("b", 1, agent.Live{}), nil })
	s := NewStores(API{Projects: fp, Chats: f, Settings: &fakeSettings{}, System: f, Layouts: fl}, l.post)
	defer s.Close()
	s.OpenProject("p1", "")
	until(t, l, func() bool { pl := s.Nav.Current(); return pl != nil && pl.View == ViewChat })
	same(t, s.Nav.Current().Chat, id.Chat("b"))
}

// Archiving a chat while its page's first run is on its way: the run's
// end tells nothing (review round 2, point 2).
func TestArchivingDropsTheNoticeToGo(t *testing.T) {
	fl := newFakeLayouts()
	s, views, l := layoutStores(t, fl, time.Hour)
	a := show(s, "a")
	s.OpenPage("p1", "a", "bitcoin", "")
	s.OpenPages.Show(a, "bitcoin", "")
	until(t, l, func() bool { return views.count() == 1 })
	f := s.Threads.api.(*fakeServices)
	f.items = []app.ChatItem{{Chat: chat.Chat{ID: "mother", Kind: chat.KindMother}}, {Chat: chat.Chat{ID: "a", Archived: true}}}
	done := s.Chats.Load("p1")
	until(t, l, func() bool { return len(done) == 1 })
	views.last().done(errors.New("the database is locked"))
	l.drain()
	s.serial.take(serialKey{"notice", a})
	if log := fl.takeLog(); slices.ContainsFunc(log, func(s string) bool { return strings.HasPrefix(s, "told") }) {
		t.Errorf("an archived chat was told of its page: %q", log)
	}
}

// A save that keeps failing is tried again on its own, later each time,
// with one error shown; it saves once the disk is back (review round 2,
// point 3).
func TestAFailedLayoutSaveRetriesOnItsOwn(t *testing.T) {
	old := layoutRetry
	layoutRetry = []time.Duration{20 * time.Millisecond, 40 * time.Millisecond}
	t.Cleanup(func() { layoutRetry = old })
	fl := newFakeLayouts()
	s, _, l := layoutStores(t, fl, time.Millisecond)
	a := show(s, "a")
	until(t, l, func() bool { return fl.saved() == 1 })
	fl.mu.Lock()
	fl.fail = 3
	fl.mu.Unlock()
	start := time.Now()
	s.dockPage(a, "news", "", true)
	s.SyncLayout()
	until(t, l, func() bool { return fl.saved() == 2 })
	if took := time.Since(start); took < 20*time.Millisecond+40*time.Millisecond+40*time.Millisecond {
		t.Errorf("three failures retried in %v", took)
	}
	same(t, len(s.Toasts), 1)
	if !strings.Contains(fl.layout("a"), `"key":"news"`) {
		t.Errorf("saved %s", fl.layout("a"))
	}
	same(t, len(s.lay.failed), 0)
}

// An open waiting in the queue that a filter change replaces stays an
// open, with the new values (review round 2, point 7).
func TestAQueuedOpenStaysAnOpen(t *testing.T) {
	fl := newFakeLayouts()
	s, _, l := layoutStores(t, fl, time.Hour)
	a := show(s, "a")
	fl.hold = make(chan struct{})
	s.serially("layout", ChatRef{"p1", "x"}, func() { _ = fl.SaveLayout(context.Background(), "p1", "x", "{}") })
	s.pageTold(a, agent.PageView{Page: "bitcoin", Filters: []agent.PageFilter{{Param: "coin", Value: "BTC"}}})
	s.pageTold(a, agent.PageView{Page: "bitcoin", Changed: true, Filters: []agent.PageFilter{{Param: "coin", Value: "ETH"}}})
	close(fl.hold)
	until(t, l, func() bool { return fl.has("save x") })
	s.serial.take(serialKey{"notice", a})
	if log := fl.takeLog(); !slices.Equal(log, []string{"save x", "told a [user opened page bitcoin: coin = ETH]"}) {
		t.Errorf("the log %q", log)
	}
}

// A close queued is never lost to an open queued after it: the chat's
// call sends the close, then the latest open; an open the close came
// after is dropped (the flake in TestPageNoticesInTime's step b).
func TestAQueuedCloseKeepsItsPlace(t *testing.T) {
	news := agent.PageView{Page: "news"}
	coins := agent.PageView{Page: "bitcoin"}
	for _, c := range []struct {
		name  string
		calls func(s *Stores, a ChatRef)
		want  []string
	}{
		{"close, open", func(s *Stores, a ChatRef) { s.pageClosed(a); s.pageTold(a, news) },
			[]string{"closed a", "told a [user opened page news]"}},
		{"open, close", func(s *Stores, a ChatRef) { s.pageTold(a, news); s.pageClosed(a) },
			[]string{"closed a"}},
		{"open, close, open", func(s *Stores, a ChatRef) { s.pageTold(a, coins); s.pageClosed(a); s.pageTold(a, news) },
			[]string{"closed a", "told a [user opened page news]"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			fl := newFakeLayouts()
			s, _, l := layoutStores(t, fl, time.Hour)
			a := show(s, "a")
			fl.hold = make(chan struct{})
			s.serially("layout", ChatRef{"p1", "x"}, func() { _ = fl.SaveLayout(context.Background(), "p1", "x", "{}") })
			c.calls(s, a)
			close(fl.hold)
			until(t, l, func() bool { return fl.has("save x") })
			s.serial.take(serialKey{"notice", a})
			if log := fl.takeLog(); !slices.Equal(log, append([]string{"save x"}, c.want...)) {
				t.Errorf("the log %q", log)
			}
		})
	}
}

// Quitting while a save is on its way and a notice waits behind it: Close
// returns once both went (review round 2).
func TestCloseWaitsForTheSaveOnItsWay(t *testing.T) {
	fl := newFakeLayouts()
	s, _, _ := layoutStores(t, fl, time.Hour)
	a := show(s, "a")
	fl.hold = make(chan struct{})
	s.FlushLayouts() // a's layout, held on its way
	s.dockPage(a, "news", "", true)
	s.pageTold(a, agent.PageView{Page: "news"})
	go func() {
		time.Sleep(50 * time.Millisecond)
		close(fl.hold)
	}()
	s.Close()
	if !fl.has("told a [user opened page news]") || !strings.Contains(fl.layout("a"), `"key":"news"`) {
		t.Errorf("after Close: %q, a %s", fl.takeLog(), fl.layout("a"))
	}
}
