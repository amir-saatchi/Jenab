package app

import (
	"context"
	"slices"
	"testing"

	"github.com/amir-saatchi/jenab/internal/agent"
	"github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/provider/fake"
	"github.com/amir-saatchi/jenab/internal/store"
)

// TestLayoutService: a chat's layout is saved and listed per chat (SPEC
// 5.9), with no event; the page notice reaches the chat's next request;
// the Pages tab gets each page's description.
func TestLayoutService(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, t.TempDir())
	op, err := e.svc.Project.Create(ctx, "Coins")
	if err != nil {
		t.Fatal(err)
	}
	layout := `{"dock":{"kind":"page","key":"bitcoin"},"side":"left","width":480}`
	e.sink.configEvents()
	if err := e.svc.Chat.SaveLayout(ctx, op.ID, op.Mother, layout); err != nil {
		t.Fatal(err)
	}
	got, err := e.svc.Chat.Layouts(ctx, op.ID)
	if err != nil || got[op.Mother] != layout || len(got) != 1 {
		t.Fatalf("layouts %v, %v", got, err)
	}
	err = e.svc.Chat.SaveLayout(ctx, op.ID, op.Mother, "[]")
	if err == nil {
		t.Error("a layout that is no JSON object was saved")
	}

	// The notice goes out with the next request, as a user line.
	if err := e.svc.Chat.PageOpened(ctx, op.ID, op.Mother, agent.PageView{Page: "bitcoin", Filters: []agent.PageFilter{{Param: "from_date", Value: "2026-07-01"}}}); err != nil {
		t.Fatal(err)
	}
	e.fp.Push(fake.Text("It dropped."))
	if _, err := e.svc.Chat.Send(ctx, op.ID, op.Mother, "چرا افت کرد؟", nil); err != nil {
		t.Fatal(err)
	}
	e.idle(op.Mother)
	if texts := pageNotices(e); !slices.Equal(texts, []string{"[user opened page bitcoin: from_date = 2026-07-01]"}) {
		t.Errorf("the request's page notices %q", texts)
	}

	// A notice dropped, because the user closed the page or archived the
	// chat, reaches no request.
	other, err := e.svc.Chat.Create(ctx, op.ID, "قیمت‌ها", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []id.Chat{op.Mother, other.ID} {
		if err := e.svc.Chat.PageOpened(ctx, op.ID, c, agent.PageView{Page: "bitcoin"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.svc.Chat.PageClosed(ctx, op.ID, op.Mother); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Chat.Archive(ctx, op.ID, other.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Chat.Archive(ctx, op.ID, other.ID, false); err != nil {
		t.Fatal(err)
	}
	for _, c := range []id.Chat{op.Mother, other.ID} {
		e.fp.Push(fake.Text("Fine."))
		if _, err := e.svc.Chat.Send(ctx, op.ID, c, "و حالا؟", nil); err != nil {
			t.Fatal(err)
		}
		e.idle(c)
		if texts := pageNotices(e); slices.Contains(texts, "[user opened page bitcoin]") {
			t.Errorf("chat %s: a dropped notice was sent: %q", c, texts)
		}
	}

	// A page's description is listed; a view has none.
	if err := open(ctx, e.pm, op.ID, func(p *project.Project) error {
		if _, err := p.DB.SaveConfig(ctx, store.ConfigSave{Kind: store.KindView, ID: "btc", Type: "table", Title: "BTC", Source: id.SourceUser,
			YAML: "version: 1\nid: btc\ntitle: BTC\ntype: table\nquery: SELECT 1\n"}); err != nil {
			return err
		}
		_, err := p.DB.SaveConfig(ctx, store.ConfigSave{Kind: store.KindPage, ID: "bitcoin", Title: "بیت‌کوین", Source: id.SourceUser,
			YAML: "version: 1\nid: bitcoin\ntitle: بیت‌کوین\ndescription: قیمت روزانه\nrows:\n  - [ { view: btc } ]\n"})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	l, err := e.svc.Config.List(ctx, op.ID, store.KindPage)
	if err != nil || len(l) != 1 || l[0].Description != "قیمت روزانه" || l[0].Title != "بیت‌کوین" {
		t.Fatalf("pages %+v, %v", l, err)
	}
	// A list of views and pages has the page's description too.
	l, err = e.svc.Config.List(ctx, op.ID, "")
	if err != nil || len(l) != 2 || l[0].Description != "" || l[1].Description != "قیمت روزانه" || l[1].Title != "بیت‌کوین" {
		t.Fatalf("list %+v, %v", l, err)
	}
}

// An archived chat's layout comes without "used", so a project never
// opens at a chat its list doesn't show; it keeps the rest, for when it
// comes back.
func TestArchivedLayoutsAreNotUsed(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, t.TempDir())
	op, err := e.svc.Project.Create(ctx, "Coins")
	if err != nil {
		t.Fatal(err)
	}
	old, err := e.svc.Chat.Create(ctx, op.ID, "قدیمی", "")
	if err != nil {
		t.Fatal(err)
	}
	layouts := map[id.Chat]string{
		op.Mother: `{"used":"2026-12-01T10:00:00Z","side":"left"}`,
		old.ID:    `{"used":"2026-12-02T10:00:00Z","dock":{"kind":"page","key":"bitcoin"},"side":"right"}`,
	}
	for c, l := range layouts {
		if err := e.svc.Chat.SaveLayout(ctx, op.ID, c, l); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.svc.Chat.Archive(ctx, op.ID, old.ID, true); err != nil {
		t.Fatal(err)
	}
	got, err := e.svc.Chat.Layouts(ctx, op.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got[op.Mother] != layouts[op.Mother] || got[old.ID] != `{"dock":{"kind":"page","key":"bitcoin"},"side":"right"}` {
		t.Errorf("layouts %q", got)
	}
	// A page notice for it, as from a run that ended after the archive,
	// is dropped; one for a chat deleted meanwhile is no error.
	if err := e.svc.Chat.PageOpened(ctx, op.ID, old.ID, agent.PageView{Page: "bitcoin"}); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Chat.PageOpened(ctx, op.ID, "gone", agent.PageView{Page: "bitcoin"}); err != nil {
		t.Errorf("a deleted chat: %v", err)
	}
	if err := e.svc.Chat.Archive(ctx, op.ID, old.ID, false); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.svc.Chat.Layouts(ctx, op.ID); got[old.ID] != layouts[old.ID] {
		t.Errorf("unarchived: %q", got[old.ID])
	}
	e.fp.Push(fake.Text("Fine."))
	if _, err := e.svc.Chat.Send(ctx, op.ID, old.ID, "و حالا؟", nil); err != nil {
		t.Fatal(err)
	}
	e.idle(old.ID)
	if texts := pageNotices(e); len(texts) != 0 {
		t.Errorf("the archived chat's notice was sent: %q", texts)
	}
}

// pageNotices are the page notices in the last request.
func pageNotices(e *env) []string {
	calls := e.fp.Calls()
	var texts []string
	for _, m := range calls[len(calls)-1].Messages {
		for _, p := range m.Parts {
			if m.Role == chat.RoleUser && p.Notice != nil && p.Notice.Kind == chat.NoticePageOpened {
				texts = append(texts, p.Notice.Text)
			}
		}
	}
	return texts
}
