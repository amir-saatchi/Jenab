package store

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/id"
)

func TestApprovals(t *testing.T) {
	p, _ := openTestProject(t)
	ctx := context.Background()
	approved := func(kind, target string) bool {
		t.Helper()
		ok, err := p.Approved(ctx, kind, target)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	record := func(target string, g chat.Grant, at time.Time) id.Approval {
		t.Helper()
		a := Approval{ID: id.Approval(id.New()), Kind: "host", Target: target, Answer: g, Note: "n", Source: id.SourceUser, CreatedAt: at}
		if err := p.RecordApproval(ctx, a); err != nil {
			t.Fatal(err)
		}
		return a.ID
	}
	if approved("host", "example.com") {
		t.Fatal("approved before any decision")
	}
	at := time.Date(2026, 10, 5, 10, 0, 0, 0, time.UTC)
	record("example.com", chat.GrantDeny, at)
	if approved("host", "example.com") {
		t.Error("approved after a deny")
	}
	record("example.com", chat.GrantOnce, at.Add(time.Minute))
	if approved("host", "example.com") {
		t.Error("approved after a once")
	}
	always := record("example.com", chat.GrantAlways, at.Add(2*time.Minute))
	if !approved("host", "example.com") {
		t.Error("not approved after always")
	}
	if approved("host", "other.com") || approved("starlark", "example.com") {
		t.Error("an approval counts for another target or kind")
	}
	// The same time: the later row wins.
	last := record("example.com", chat.GrantDeny, at.Add(2*time.Minute))
	if approved("host", "example.com") {
		t.Error("an always still counts after a newer deny")
	}
	all, err := p.Approvals(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 4 || all[0].ID != last || all[1].ID != always || !all[1].CreatedAt.Equal(at.Add(2*time.Minute)) {
		t.Errorf("Approvals = %+v", all)
	}
	if a := all[1]; a.Kind != "host" || a.Target != "example.com" || a.Answer != chat.GrantAlways || a.Note != "n" || a.Source != id.SourceUser {
		t.Errorf("read back %+v", a)
	}
	// No time set: now.
	if err := p.RecordApproval(ctx, Approval{ID: id.Approval(id.New()), Kind: "host", Target: "x.org", Answer: chat.GrantAlways, Source: id.SourceAuto}); err != nil {
		t.Fatal(err)
	}
	if all, _ = p.Approvals(ctx); time.Since(all[0].CreatedAt) > time.Minute {
		t.Errorf("created at %v", all[0].CreatedAt)
	}
}

// A card for several targets is on record for all of them or for none.
func TestRecordApprovals(t *testing.T) {
	p, _ := openTestProject(t)
	ctx := context.Background()
	row := func(aid id.Approval, target string) Approval {
		return Approval{ID: aid, Kind: "host", Target: target, Answer: chat.GrantAlways, Source: id.SourceUser}
	}
	if err := p.RecordApprovals(ctx, []Approval{row("a1", "one.example"), row("a1", "two.example")}); err == nil {
		t.Fatal("two rows with one ID were stored")
	}
	if as, err := p.Approvals(ctx); err != nil || len(as) != 0 {
		t.Fatalf("after a failure: %+v, %v", as, err)
	}
	if err := p.RecordApprovals(ctx, []Approval{row("a1", "one.example"), row("a2", "two.example")}); err != nil {
		t.Fatal(err)
	}
	for _, h := range []string{"one.example", "two.example"} {
		if ok, err := p.Approved(ctx, "host", h); err != nil || !ok {
			t.Errorf("%s: %v, %v", h, ok, err)
		}
	}
}

// An approval with a text covers the texts it was given for or extended to,
// until a decision that isn't Always.
func TestApprovalOfText(t *testing.T) {
	p, _ := openTestProject(t)
	ctx := context.Background()
	const kind, target = chat.DataHosts, "news"
	want := func(when string, approved bool, covered ...string) {
		t.Helper()
		for _, text := range []string{"a", "b", "c", ""} {
			s, err := p.Standing(ctx, kind, target)
			if err != nil || s.Approved != approved || s.Denied != (when == "denied") || s.Covers(text) != slices.Contains(covered, text) {
				t.Errorf("%s, text %q: %+v, %v", when, text, s, err)
			}
		}
		if ok, err := p.Approved(ctx, kind, target); err != nil || ok != approved {
			t.Errorf("%s: Approved is %v, %v", when, ok, err)
		}
	}
	at := time.Date(2020, 1, 1, 10, 0, 0, 0, time.UTC) // long ago: an extension keeps it
	record := func(g chat.Grant, text string, at time.Time) {
		t.Helper()
		if err := p.RecordApproval(ctx, Approval{ID: id.Approval(id.New()), Kind: kind, Target: target, Text: text, Answer: g, Source: id.SourceUser, CreatedAt: at}); err != nil {
			t.Fatal(err)
		}
	}
	cover := func(text string, want bool) {
		t.Helper()
		if ok, err := p.CoverText(ctx, "message:m", kind, target, text); err != nil || ok != want {
			t.Errorf("CoverText(%q) = %v, %v", text, ok, err)
		}
	}
	want("no decision", false)
	cover("a", false)
	want("nothing to extend", false)
	record(chat.GrantAlways, "a", at)
	want("approved", true, "a")
	cover("b", true)
	cover("b", true)
	want("extended", true, "a", "b")
	if as, err := p.Approvals(ctx); err != nil || len(as) != 2 || as[0].Text != "b" || as[0].Source != "message:m" || as[1].Text != "a" {
		t.Errorf("records %+v, %v", as, err)
	}
	record(chat.GrantDeny, "b", at) // answered just before the extension was stored
	want("denied", false)
	cover("c", false)
	want("denied", false)
	record(chat.GrantAlways, "c", at.Add(time.Minute))
	want("approved again", true, "c")
	if s, err := p.Standing(ctx, kind, "other"); s.Approved || s.Denied || s.Covers("a") || err != nil {
		t.Errorf("another pipeline: %+v, %v", s, err)
	}
}

// A project from before the text column keeps its approvals.
func TestApprovalsOldFormat(t *testing.T) {
	dir := t.TempDir()
	old := openTest(t, filepath.Join(dir, "project.db"), Format{Name: "project", Steps: ProjectFormat.Steps[:13]})
	mustExec(t, old, `INSERT INTO _jenab_approvals (id, kind, target, answer, source, created_at) VALUES ('1', 'host', 'a.example', 'always', 'user', '2026-12-01T00:00:00.000Z')`)
	old.Close(context.Background())
	p, err := OpenProject(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(context.Background())
	if ok, err := p.Approved(context.Background(), "host", "a.example"); err != nil || !ok {
		t.Errorf("approved %v, %v", ok, err)
	}
	if as, err := p.Approvals(context.Background()); err != nil || len(as) != 1 || as[0].Text != "" {
		t.Errorf("approvals %+v, %v", as, err)
	}
}

// Line ends and blank lines at its end don't make another text.
func TestTextHash(t *testing.T) {
	if TextHash("a\nb") != TextHash("a\r\nb\r\n\n") || TextHash("a\nb") == TextHash("a\n b") {
		t.Error("wrong texts are the same")
	}
}
