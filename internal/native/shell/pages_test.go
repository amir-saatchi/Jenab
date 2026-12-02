package shell_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/app"
	jc "github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/native/chat"
	"github.com/amir-saatchi/jenab/internal/native/kit"
	"github.com/amir-saatchi/jenab/internal/native/shell"
	"github.com/amir-saatchi/jenab/internal/native/state"
	"github.com/amir-saatchi/jenab/internal/native/state/statetest"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/store"
)

// Pages in the shell (P3-10): the Pages tab, a page docked next to its
// chat, the layout each chat keeps across switches and restarts, the
// notices the chat's agent gets, open_page, a deleted page and the
// narrow window.

const (
	faPage    = "بیت‌کوین"
	faAbout   = "قیمت و خبرهای هفته"
	faChat    = "یادداشت‌های روزانه"
	faHeading = "قیمت‌ها"
	question  = "How is bitcoin doing?"

	bitcoinPage = `version: 1
id: bitcoin
title: "` + faPage + `"
description: "` + faAbout + `"
filters:
  - { param: from_date, control: date, label: "از تاریخ", default: "2026-07-01" }
rows:
  - [ { heading: "` + faHeading + `" } ]
`
	newsPage = `version: 1
id: news
title: News
rows:
  - [ { heading: "Headlines" } ]
`
	openedBitcoin = "[user opened page bitcoin: from_date = 2026-07-01]"
)

// pagesFake is a project with Mother and a Persian chat, and two saved
// pages: bitcoin, with a Persian title, description and date filter, and
// news.
func pagesFake() (f *statetest.Fake, mother, notes id.Chat) {
	f = statetest.New()
	mother = f.AddProjectAs(p, "Demo")
	notes = f.AddChat(p, faChat)
	f.AddMessages(mother, statetest.Text(1, jc.RoleUser, question))
	f.AddMessages(notes, statetest.Text(1, jc.RoleUser, "یادداشت اول"))
	f.SavePage("bitcoin", bitcoinPage)
	f.SavePage("news", newsPage)
	return f, mother, notes
}

// launch starts the app on f, as after a restart when f was used before,
// and opens the project.
func launch(t *testing.T, f *statetest.Fake, dark bool) *fixture {
	t.Helper()
	x := &fixture{f: f, loop: &statetest.Loop{}}
	x.st = state.NewStores(f.API(), x.loop.Post)
	t.Cleanup(x.st.Close)
	x.sh = shell.New(x.st, chat.New(x.st), x.loop.Post)
	x.sh.Start()
	x.settle(func() bool { return x.st.Projects.Loaded })
	tt, err := kit.NewTester(x.sh.View, 1280, 800, dark)
	if err != nil {
		t.Fatal(err)
	}
	x.tt = tt
	if err := tt.Click("Demo"); err != nil {
		t.Fatal(err)
	}
	if !x.settle(func() bool { pl := x.st.Nav.Current(); return pl != nil && x.st.Threads.Threads[pl.Chat] != nil }) {
		t.Fatalf("the project did not open: %q", tt.Texts())
	}
	x.settle(nil)
	return x
}

func bothPages(t *testing.T, test func(t *testing.T, f *statetest.Fake, mother, notes id.Chat, dark bool)) {
	for _, dark := range []bool{false, true} {
		name := "light"
		if dark {
			name = "dark"
		}
		t.Run(name, func(t *testing.T) {
			f, mother, notes := pagesFake()
			test(t, f, mother, notes, dark)
		})
	}
}

// shown is the chat shown.
func (x *fixture) shown(t *testing.T) id.Chat {
	t.Helper()
	pl := x.st.Nav.Current()
	if pl == nil || pl.View != state.ViewChat {
		t.Fatalf("no chat shown: %+v", pl)
	}
	return pl.Chat
}

// pageShown waits for the page docked next to the chat shown to be read
// and run.
func (x *fixture) pageShown(t *testing.T, texts ...string) {
	t.Helper()
	x.settle(func() bool {
		pl := x.st.Nav.Current()
		o := x.st.OpenPages.Open[state.ChatRef{Project: pl.Project, Chat: pl.Chat}]
		return o != nil && o.Page != nil
	})
	x.settle(nil)
	shows(t, x.tt, texts...)
}

// told waits for the chat's agent to be told want.
func (x *fixture) told(t *testing.T, c id.Chat, want string) {
	t.Helper()
	var got []statetest.Told
	ok := x.settle(func() bool {
		got = append(got, x.f.TakeTold()...)
		return slices.ContainsFunc(got, func(n statetest.Told) bool { return n.Chat == c && n.Text == want })
	})
	if !ok {
		t.Errorf("told %+v, want %q to chat %s", got, want, c)
	}
	if len(got) > 1 {
		t.Errorf("told more than once: %+v", got)
	}
}

// quiet checks the agents were told nothing.
func (x *fixture) quiet(t *testing.T) {
	t.Helper()
	x.settle(nil)
	time.Sleep(50 * time.Millisecond)
	x.settle(nil)
	if n := x.f.TakeTold(); len(n) > 0 {
		t.Errorf("told %+v", n)
	}
}

// saved waits for chat c's saved layout to hold every part, and not
// the parts that start with "!".
func (x *fixture) saved(t *testing.T, c id.Chat, parts ...string) string {
	t.Helper()
	var js string
	ok := x.settle(func() bool {
		js = x.f.Layout(c)
		for _, s := range parts {
			not, ok := strings.CutPrefix(s, "!")
			if ok == strings.Contains(js, not) {
				return false
			}
		}
		return true
	})
	if !ok {
		t.Errorf("chat %s's layout is %s, want %q", c, js, parts)
	}
	return js
}

func usedOf(t *testing.T, js string) time.Time {
	var l struct {
		Used time.Time `json:"used"`
	}
	if err := json.Unmarshal([]byte(js), &l); err != nil {
		t.Fatal(err)
	}
	return l.Used
}

// pagesListed waits for the Pages tab's list.
func (x *fixture) pagesListed(t *testing.T) {
	t.Helper()
	if !x.settle(func() bool { _, ok := x.st.PageList.ByProject[p]; return ok }) {
		t.Fatal("the pages were not listed")
	}
	x.settle(nil)
}

func (x *fixture) key(mods kit.Modifiers, k kit.Key) {
	x.tt.Key(mods, k)
	x.tt.HoldModifiers(0)
	x.settle(nil)
	x.tt.Frame()
}

func TestThePagesTabOpensAPageNextToTheChat(t *testing.T) {
	bothPages(t, func(t *testing.T, f *statetest.Fake, mother, _ id.Chat, dark bool) {
		x := launch(t, f, dark)
		ref := state.ChatRef{Project: p, Chat: mother}
		if x.shown(t) != mother {
			t.Fatal("the project did not open at Mother the first time")
		}
		// The Pages tab lists the pages with their titles and
		// descriptions.
		x.pagesListed(t)
		if !kit.HasRole(x.tt, "list", "Pages") {
			t.Error("the pages are not a list")
		}
		shows(t, x.tt, faPage, faAbout, "News", "Open the page "+faPage, "Open the page News")
		shot(t, x, "pages-tab")

		// A click docks the page next to the chat; the agent is told.
		x.click(t, "Open the page "+faPage)
		if d, ok := x.docked(); !ok || d.Kind != "page" || d.Key != "bitcoin" {
			t.Fatalf("docked %+v %v", d, ok)
		}
		x.pageShown(t, faHeading, "از تاریخ", question)
		if !kit.HasRole(x.tt, "group", "The page and the chat") {
			t.Error("no split between the page and the chat")
		}
		x.told(t, mother, openedBitcoin)
		// The rail shows the chats as tiles while the list is hidden.
		if !x.st.ListHidden() || kit.HasRole(x.tt, "navigation", "Chats") {
			t.Error("the chat list shows next to a page")
		}
		shows(t, x.tt, faChat)
		shot(t, x, "page-docked")
		// The same page again tells nothing new.
		x.click(t, "Open the page "+faPage)
		x.quiet(t)

		// A filter changed: the agent is told, and the chat keeps it.
		x.st.OpenPages.SetFilter(ref, "from_date", "2026-08-01")
		x.told(t, mother, "[user changed the filters of page bitcoin: from_date = 2026-08-01]")
		if d, _ := x.docked(); d.Filters != `{"from_date":"2026-08-01"}` {
			t.Errorf("the dock's filters are %q", d.Filters)
		}

		// Swap, resize, hide and show, saved in the chat's layout.
		x.click(t, "Move the chat to the left")
		if x.st.Shell.Side[p] != state.DockLeft {
			t.Error("the chat did not move left")
		}
		gx, gy, gw, gh := box(t, x.tt, "The page and the chat", false)
		edge := gx + max(gw/3, state.MinDock) // the divider, the chat's pane on the left
		x.tt.Press(edge, gy+gh/2)
		x.tt.Move(edge+60, gy+gh/2)
		x.tt.Move(edge+120, gy+gh/2)
		x.tt.Release(edge+120, gy+gh/2)
		x.settle(nil)
		w := x.st.Shell.Width[p]
		if w < int(edge-gx)+100 {
			t.Errorf("the dock is %d wide after a drag from %v", w, edge-gx)
		}
		x.saved(t, mother, `"kind":"page"`, `"key":"bitcoin"`, `"from_date":"2026-08-01"`, `"side":"left"`, `"width":`)
		x.click(t, "Hide the chat")
		if x.tt.HasText(question) {
			t.Error("the chat still shows")
		}
		x.saved(t, mother, `"chat_hidden":true`)
		x.click(t, "Show chat")
		shows(t, x.tt, question)

		// The Pipelines tab keeps its empty state until Phase 4.
		x.click(t, "Pipelines")
		shows(t, x.tt, "No pipelines yet")
		x.click(t, "Pages")

		// Close: the full chat, and the list, come back.
		x.click(t, "Close the page")
		if _, ok := x.docked(); ok || x.tt.HasText(faHeading) {
			t.Error("the page did not close")
		}
		if x.st.ListHidden() || !kit.HasRole(x.tt, "navigation", "Chats") {
			t.Error("the chat list did not come back")
		}
		x.saved(t, mother, `"side":"left"`, `!"dock"`)

		// The list is live: a page saved shows, one deleted goes.
		f.SavePage("weekly", "version: 1\nid: weekly\ntitle: \"گزارش هفتگی\"\nrows:\n  - [ { heading: \"Week\" } ]\n")
		f.DeletePage("news")
		x.st.Apply(app.EventConfigs, project.ConfigsChanged{Project: p, Changes: []store.ConfigChange{
			{Kind: store.KindPage, ID: "weekly", Op: "save"}, {Kind: store.KindPage, ID: "news", Op: "delete"}}})
		x.settle(func() bool {
			items := x.st.PageList.ByProject[p]
			return slices.ContainsFunc(items, func(it app.ConfigItem) bool { return it.ID == "weekly" })
		})
		x.settle(nil)
		shows(t, x.tt, "گزارش هفتگی")
		if x.tt.HasText("News") {
			t.Error("the deleted page is still listed")
		}
	})
}

// Each chat keeps its own page, filters, side and width; switching chats,
// Ctrl+Tab, Alt+←/→ and a restart bring them back, and a project opens at
// the chat used last.
func TestEachChatKeepsItsLayout(t *testing.T) {
	bothPages(t, func(t *testing.T, f *statetest.Fake, mother, notes id.Chat, dark bool) {
		x := launch(t, f, dark)
		x.pagesListed(t)
		x.click(t, "Open the page "+faPage)
		x.pageShown(t, faHeading)
		x.told(t, mother, openedBitcoin)
		x.st.OpenPages.SetFilter(state.ChatRef{Project: p, Chat: mother}, "from_date", "2026-08-01")
		x.told(t, mother, "[user changed the filters of page bitcoin: from_date = 2026-08-01]")
		x.click(t, "Move the chat to the left")

		// The other chat, from its rail tile: full width.
		x.click(t, faChat)
		if x.shown(t) != notes {
			t.Fatal("the tile did not open the chat")
		}
		if _, ok := x.docked(); ok || x.tt.HasText(faHeading) {
			t.Error("the other chat opened with Mother's page")
		}
		// The same page, in this chat with its own filters.
		x.pagesListed(t)
		x.click(t, "Open the page "+faPage)
		x.pageShown(t, faHeading)
		x.told(t, notes, openedBitcoin)
		x.click(t, "Move the chat to the right")
		if d, _ := x.docked(); d.Filters == `{"from_date":"2026-08-01"}` {
			t.Error("the chats share the page's filters")
		}
		// The same page in Mother kept its values.
		if d := x.st.Shell.Open[state.ChatRef{Project: p, Chat: mother}]; d.Key != "bitcoin" || d.Filters != `{"from_date":"2026-08-01"}` {
			t.Errorf("Mother's dock is %+v", d)
		}
		x.click(t, "Close the page")
		x.click(t, "Open the page News")
		x.pageShown(t, "Headlines")
		x.told(t, notes, "[user opened page news]")

		// Ctrl+Tab: Mother as it was left, the chat on the left.
		x.key(kit.Ctrl, kit.KeyTab)
		if x.shown(t) != mother {
			t.Fatal("Ctrl+Tab did not go to Mother")
		}
		if d, _ := x.docked(); d.Key != "bitcoin" || d.Filters != `{"from_date":"2026-08-01"}` {
			t.Errorf("Mother came back with %+v", d)
		}
		if x.st.Shell.Side[p] != state.DockLeft {
			t.Error("Mother's dock side did not come back")
		}
		x.pageShown(t, faHeading, question)

		// Alt+←: the other chat with its page, then without; Alt+→ back.
		x.key(kit.Alt, kit.KeyLeft)
		if x.shown(t) != notes {
			t.Fatal("Alt+← did not go back to the chat")
		}
		if d, _ := x.docked(); d.Key != "news" {
			t.Errorf("back landed on %+v", d)
		}
		if x.st.Shell.Side[p] != state.DockRight {
			t.Error("the chat's own dock side did not come back")
		}
		x.key(kit.Alt, kit.KeyLeft)
		if d, ok := x.docked(); ok && d.Key == "news" {
			t.Errorf("back did not step off the page: %+v", d)
		}
		x.key(kit.Alt, kit.KeyRight)
		if d, _ := x.docked(); x.shown(t) != notes || d.Key != "news" {
			t.Errorf("forward landed on %+v", d)
		}
		x.pageShown(t, "Headlines")
		x.quiet(t)

		// The layouts are saved, the chat shown last used last.
		var mjs, njs string
		x.settle(func() bool {
			mjs, njs = f.Layout(mother), f.Layout(notes)
			return strings.Contains(mjs, `"key":"bitcoin"`) && strings.Contains(njs, `"key":"news"`) &&
				usedOf(t, njs).After(usedOf(t, mjs))
		})
		if !strings.Contains(mjs, `"from_date":"2026-08-01"`) || !strings.Contains(mjs, `"side":"left"`) {
			t.Errorf("Mother's layout is %s", mjs)
		}

		// After a restart the project opens at that chat, its page docked.
		x.st.Close()
		y := launch(t, f, dark)
		if y.shown(t) != notes {
			t.Fatalf("the project opened at %s, not the chat used last", y.shown(t))
		}
		if d, _ := y.docked(); d.Key != "news" {
			t.Errorf("the chat came back with %+v", d)
		}
		y.pageShown(t, "Headlines")
		y.click(t, "Mother")
		if y.shown(t) != mother {
			t.Fatalf("Mother did not open: %q", y.tt.Texts())
		}
		if d, _ := y.docked(); d.Key != "bitcoin" || d.Filters != `{"from_date":"2026-08-01"}` {
			t.Errorf("Mother came back with %+v", d)
		}
		if y.st.Shell.Side[p] != state.DockLeft {
			t.Error("Mother's dock side did not come back after a restart")
		}
		y.pageShown(t, faHeading, question)
		// The page opened with the values kept.
		if o := y.st.OpenPages.Open[state.ChatRef{Project: p, Chat: mother}]; o == nil || o.Values["from_date"] != "2026-08-01" {
			t.Errorf("the page opened with %+v", o)
		}
		// A page restored isn't a page the user opened.
		y.quiet(t)
		shot(t, y, "page-restored")
	})
}

// A new chat starts full width, or with its default_page, which tells
// the agent nothing.
func TestADefaultPage(t *testing.T) {
	bothPages(t, func(t *testing.T, f *statetest.Fake, mother, notes id.Chat, dark bool) {
		f.SetDefaultPage(p, notes, "news")
		x := launch(t, f, dark)
		if _, ok := x.docked(); ok {
			t.Error("Mother opened with a page")
		}
		x.click(t, faChat)
		if d, ok := x.docked(); !ok || d.Key != "news" {
			t.Fatalf("the chat opened with %+v %v", d, ok)
		}
		x.pageShown(t, "Headlines", "یادداشت اول")
		x.quiet(t)
		// Back goes to Mother, not to the chat without its page.
		x.key(kit.Alt, kit.KeyLeft)
		if x.shown(t) != mother {
			t.Error("back did not go to Mother")
		}
		// Closed, the page stays closed when the chat comes back.
		x.key(kit.Alt, kit.KeyRight)
		x.click(t, "Close the page")
		x.saved(t, notes, `"side"`, `!"dock"`)
		x.click(t, "Mother")
		x.click(t, faChat)
		if d, ok := x.docked(); ok {
			t.Errorf("the default page came back: %+v", d)
		}
	})
}

// open_page docks its page only when its notice says so (the agent's
// chat shown, its own turn, SPEC 5.9) and the chat is still shown: next
// to it, at once; for a chat no longer shown, nothing moves and the chip
// docks it; never over a file the user docked. The agent isn't told of
// it.
func TestOpenPageDocksInTheAgentsChat(t *testing.T) {
	bothPages(t, func(t *testing.T, f *statetest.Fake, mother, notes id.Chat, dark bool) {
		x := launch(t, f, dark)
		notice := func(c id.Chat, page, filters string, dock bool) {
			x.st.Apply(app.EventPart, jc.PartDone{Project: p, Chat: c, Index: 1, Part: jc.Part{Kind: jc.PartNotice,
				Notice: &jc.Notice{Kind: jc.NoticeOpenPage, Text: "Opened " + page, Target: "page:" + page, Details: filters, Dock: dock}}})
			x.settle(nil)
		}
		x.settle(func() bool { return f.LastShown().Chat == mother })
		if s := f.LastShown(); s != (statetest.ShownChat{Project: p, Chat: mother}) {
			t.Errorf("the agents were told %+v is shown", s)
		}
		// Without Dock, the chip opens it: nothing moves.
		notice(mother, "news", "", false)
		if d, ok := x.docked(); ok {
			t.Errorf("a page docked with no Dock: %+v", d)
		}
		// In the chat shown, at once.
		notice(mother, "news", "", true)
		if d, ok := x.docked(); !ok || d.Key != "news" {
			t.Errorf("docked %+v %v", d, ok)
		}
		x.pageShown(t, "Headlines", question)
		x.click(t, "Show the chat list")

		// For a chat no longer shown (its agent was told it was): nothing
		// moves; Mother keeps its page and list, and the chip docks it.
		notice(notes, "bitcoin", `{"from_date":"2026-09-01"}`, true)
		if d, ok := x.docked(); !ok || d.Key != "news" {
			t.Errorf("the chat shown now docks %+v %v", d, ok)
		}
		if !kit.HasRole(x.tt, "navigation", "Chats") {
			t.Error("a page for another chat hid the chat list")
		}
		if d, ok := x.st.Shell.Open[state.ChatRef{Project: p, Chat: notes}]; ok {
			t.Errorf("the agent's chat, not shown, docked %+v", d)
		}
		x.click(t, faChat)
		x.st.OpenPage(p, notes, "bitcoin", `{"from_date":"2026-09-01"}`) // the chip's Open
		x.pageShown(t, faHeading)
		if o := x.st.OpenPages.Open[state.ChatRef{Project: p, Chat: notes}]; o == nil || o.Values["from_date"] != "2026-09-01" {
			t.Errorf("the page opened with %+v", o)
		}
		// The user opened it: its agent is told so.
		x.told(t, notes, "[user opened page bitcoin: from_date = 2026-09-01]")
		if kit.HasRole(x.tt, "navigation", "Chats") {
			t.Error("the page opened in its chat with the list shown")
		}
		x.click(t, "Mother")
		x.settle(nil)
		if !kit.HasRole(x.tt, "navigation", "Chats") {
			t.Error("Mother's list did not stay shown")
		}

		// A file the user docked stays.
		f.AddFile(p, "notes/plan.md", statetest.File{Data: []byte("# Plan"), MIME: "text/markdown", Title: "plan.md"})
		x.st.OpenFile(p, mother, "notes/plan.md")
		x.settle(func() bool { return f.LastShown().File })
		notice(mother, "bitcoin", "", true)
		if d, ok := x.docked(); !ok || d.Kind != "file" {
			t.Errorf("a page replaced the file: %+v", d)
		}
		x.st.CloseDock(state.ChatRef{Project: p, Chat: mother})
		x.settle(func() bool { return !f.LastShown().File })
		notice(mother, "bitcoin", "", true)
		if d, ok := x.docked(); !ok || d.Key != "bitcoin" {
			t.Errorf("docked %+v %v", d, ok)
		}
		x.quiet(t)
	})
}

// A deleted page closes in every chat, back to full width, and leaves the
// history; a layout naming a page gone opens the chat full width.
func TestADeletedPageCloses(t *testing.T) {
	bothPages(t, func(t *testing.T, f *statetest.Fake, mother, notes id.Chat, dark bool) {
		f.SetLayout(notes, `{"used":"2020-01-01T00:00:00Z","dock":{"kind":"page","key":"gone"}}`)
		x := launch(t, f, dark)
		x.click(t, faChat)
		x.settle(func() bool { _, ok := x.docked(); return !ok })
		if d, ok := x.docked(); ok {
			t.Errorf("a page gone stayed docked: %+v", d)
		}
		if kit.Shows(x.tt, "There is no page") {
			t.Error("a page gone from a layout says so")
		}
		x.pagesListed(t)
		x.click(t, "Open the page "+faPage)
		x.pageShown(t, faHeading)
		x.click(t, "Mother")
		x.click(t, "Open the page "+faPage)
		x.pageShown(t, faHeading)

		f.DeletePage("bitcoin")
		x.st.Apply(app.EventConfigs, project.ConfigsChanged{Project: p, Changes: []store.ConfigChange{{Kind: store.KindPage, ID: "bitcoin", Op: "delete"}}})
		x.settle(nil)
		for _, c := range []id.Chat{mother, notes} {
			if d, ok := x.st.Shell.Open[state.ChatRef{Project: p, Chat: c}]; ok {
				t.Errorf("chat %s still docks %+v", c, d)
			}
		}
		if x.tt.HasText(faHeading) || !kit.HasRole(x.tt, "navigation", "Chats") {
			t.Error("the chat did not go back to full width")
		}
		x.settle(func() bool { return len(x.st.PageList.ByProject[p]) == 1 })
		x.settle(nil)
		if x.tt.HasText(faPage) {
			t.Error("the deleted page is still listed")
		}
		// Back never lands on it.
		for range 4 {
			x.key(kit.Alt, kit.KeyLeft)
			if d, ok := x.docked(); ok && d.Key == "bitcoin" {
				t.Fatalf("back landed on the deleted page")
			}
		}
		x.saved(t, mother, `"side"`, "!bitcoin")
	})
}

// Below 900 px the page fills the area and the chat is a drawer.
func TestThePageInANarrowWindow(t *testing.T) {
	bothPages(t, func(t *testing.T, f *statetest.Fake, _, _ id.Chat, dark bool) {
		x := launch(t, f, dark)
		x.pagesListed(t)
		x.click(t, "Open the page "+faPage)
		x.pageShown(t, faHeading)
		x.resize(800)
		shows(t, x.tt, faHeading, "Chat", "Close the page")
		if x.tt.HasText(question) || kit.HasRole(x.tt, "group", "The page and the chat") {
			t.Error("the chat shows next to the page in a narrow window")
		}
		if kit.Shows(x.tt, "Hide the chat") || kit.Shows(x.tt, "Move the chat to the left") {
			t.Error("the wide dock's buttons show")
		}
		shot(t, x, "narrow-page")
		x.click(t, "Chat")
		if !kit.HasRole(x.tt, "dialog", "Chat") {
			t.Fatal("the drawer did not open")
		}
		shows(t, x.tt, question)
		shot(t, x, "narrow-page-drawer")
		x.escape()
		if kit.HasRole(x.tt, "dialog", "Chat") {
			t.Error("Escape did not close the drawer")
		}
		x.click(t, "Close the page")
		x.resize(1280)
		if _, ok := x.docked(); ok {
			t.Error("the page did not close")
		}
		shows(t, x.tt, question)
	})
}
