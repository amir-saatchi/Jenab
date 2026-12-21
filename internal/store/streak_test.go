package store

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/id"
)

// The failure streak counts the scheduled runs that failed or ended
// partial, newest first, a failed-before-start row for as many failures
// as it stands for; a success of any trigger ends it; skipped,
// interrupted and manual failures are passed over (SPEC 6.2, P4-11).
func TestFailureStreak(t *testing.T) {
	ctx := context.Background()
	p, _ := openTestProject(t)
	at := time.Date(2026, 9, 27, 8, 0, 0, 0, time.UTC)
	add := func(pipeline, trigger string, status RunStatus, text string) id.Run {
		t.Helper()
		at = at.Add(time.Minute)
		rid := id.Run(id.New())
		if status == RunSuccess || status == RunPartial {
			if err := p.StartRun(ctx, Run{ID: rid, Pipeline: pipeline, Trigger: trigger, StartedBy: id.SourceApp, Status: RunRunning,
				QueuedAt: at, StartedAt: at}); err != nil {
				t.Fatal(err)
			}
			if err := p.FinishRun(ctx, rid, RunEnd{Status: status, Error: text, FinishedAt: at}); err != nil {
				t.Fatal(err)
			}
			return rid
		}
		if err := p.StartRun(ctx, Run{ID: rid, Pipeline: pipeline, Trigger: trigger, StartedBy: id.SourceApp, Status: status,
			Error: text, QueuedAt: at, StartedAt: at, FinishedAt: at}); err != nil {
			t.Fatal(err)
		}
		return rid
	}
	streak := func(pipeline string, except id.Run) int {
		t.Helper()
		n, err := p.FailureStreak(ctx, pipeline, except)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := streak("a", ""); n != 0 {
		t.Fatalf("no runs: %d", n)
	}
	add("a", "schedule", RunFailed, "x")
	add("a", "schedule", RunSuccess, "")
	add("a", "schedule", RunFailed, "boom")
	add("a", "catch_up", RunPartial, "step b failed")
	add("a", "schedule", RunSkipped, "skipped: the run from 08:00 was still running")
	add("a", "manual", RunFailed, "boom")
	add("a", "schedule", RunInterrupted, "the app stopped during the run")
	last := add("a", "schedule", RunFailed, NotStartedText+"p doesn't load: x"+SameFailures(7, "2026-09-27T08:00:00Z"))
	if n := streak("a", ""); n != 10 {
		t.Errorf("streak %d, want 10 (1 + 1 + 8)", n)
	}
	if n := streak("a", last); n != 2 {
		t.Errorf("streak without the last run %d, want 2", n)
	}
	add("a", "form", RunSuccess, "")
	if n := streak("a", ""); n != 0 {
		t.Errorf("streak after a form run's success %d, want 0", n)
	}
	add("b", "schedule", RunFailed, "x")
	all, err := p.FailureStreaks(ctx)
	if err != nil || len(all) != 1 || all["b"] != 1 {
		t.Errorf("streaks %v %v", all, err)
	}
}

// The project card flags a pipeline whose scheduled runs failed three
// times in a row, on its line and in the short card's list.
func TestCardFlag(t *testing.T) {
	ctx := context.Background()
	p, _ := openTestProject(t)
	savePipeline(t, p, ConfigSave{Title: "Daily BTC price", Source: msg("t1")})
	at := time.Date(2026, 9, 27, 8, 0, 0, 0, time.UTC)
	fail := func() {
		t.Helper()
		at = at.Add(time.Hour)
		if err := p.StartRun(ctx, Run{ID: id.Run(id.New()), Pipeline: "daily_btc", Trigger: "schedule", StartedBy: id.SourceApp,
			Status: RunFailed, Error: "boom", QueuedAt: at, StartedAt: at, FinishedAt: at}); err != nil {
			t.Fatal(err)
		}
	}
	card := func() string {
		t.Helper()
		c, err := p.Card(ctx, at)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	fail()
	fail()
	if c := card(); strings.Contains(c, "flagged") {
		t.Errorf("flagged after two failures:\n%s", c)
	}
	fail()
	want := "flagged: its scheduled runs failed 3 times in a row; the schedule keeps running, and the next success clears the flag"
	if c := card(); !strings.Contains(c, "- daily_btc: ") || !strings.Contains(c, want) {
		t.Errorf("card without the flag:\n%s", c)
	}
	cfg := &cardConfigs{pipelines: []Config{{ID: "daily_btc"}}, streaks: map[string]int{"daily_btc": 3}}
	if s := cfg.short(); !strings.Contains(s, "Flagged pipelines (their scheduled runs failed 3 or more times in a row; run_status shows a run): daily_btc.") {
		t.Errorf("short card %q", s)
	}
}

// The failure told last is read from the current streak only: one told
// before the newest success doesn't count, manual, form, skipped and
// interrupted rows are passed over, and the streak's failures after it
// are its repeats. It reads at most the streak's 200 rows, finds the
// notification on its index, and a project without notifications has
// none (P4-11 reviews 2 and 3).
func TestLastStreakTold(t *testing.T) {
	ctx := context.Background()
	p, _ := openTestProject(t)
	at := time.Date(2026, 9, 27, 8, 0, 0, 0, time.UTC)
	add := func(trigger string, status RunStatus, text string, told bool) id.Run {
		t.Helper()
		at = at.Add(time.Minute)
		rid := id.Run(id.New())
		if status == RunSuccess {
			if err := p.StartRun(ctx, Run{ID: rid, Pipeline: "p", Trigger: trigger, StartedBy: id.SourceApp, Status: RunRunning,
				QueuedAt: at, StartedAt: at}); err != nil {
				t.Fatal(err)
			}
			if err := p.FinishRun(ctx, rid, RunEnd{Status: status, FinishedAt: at}); err != nil {
				t.Fatal(err)
			}
			return rid
		}
		if err := p.StartRun(ctx, Run{ID: rid, Pipeline: "p", Trigger: trigger, StartedBy: id.SourceApp, Status: status,
			Error: text, QueuedAt: at, StartedAt: at, FinishedAt: at}); err != nil {
			t.Fatal(err)
		}
		if told {
			if _, err := p.AddNotification(ctx, Notification{Source: id.SourceOf("run", string(rid)), Pipeline: "p", Run: rid,
				Level: NotifyError, Title: "p failed", Message: text, Dedupe: "failed:" + string(rid), At: at}); err != nil {
				t.Fatal(err)
			}
		}
		return rid
	}
	if _, ok, err := p.LastStreakTold(ctx, "p", ""); err != nil || ok {
		t.Fatalf("no runs: ok %v, err %v", ok, err)
	}
	add("schedule", RunFailed, "old", true)
	add("manual", RunSuccess, "", false)
	add("schedule", RunFailed, "boom", false) // its notification wasn't written
	if _, ok, _ := p.LastStreakTold(ctx, "p", ""); ok {
		t.Error("a notification before the newest success was taken")
	}
	add("schedule", RunFailed, "boom", true)
	add("schedule", RunFailed, "boom", false)
	add("manual", RunFailed, "by hand", true) // not the schedule's: passed over
	add("form", RunFailed, "from a form", false)
	add("schedule", RunSkipped, "skipped: missed", false)
	add("schedule", RunInterrupted, "the app stopped", false)
	add("catch_up", RunFailed, NotStartedText+"x"+SameFailures(4, "2026-09-27T08:00:00Z"), false)
	cur := add("schedule", RunFailed, "boom", false)
	got, ok, err := p.LastStreakTold(ctx, "p", cur)
	if err != nil || !ok || got.Error != "boom" || got.Status != RunFailed || got.Repeats != 6 || got.Notification.Title != "p failed" {
		t.Errorf("told %+v ok %v err %v; want boom with 6 repeats (1 + 5)", got, ok, err)
	}

	// The lookup is a search on the dedupe index.
	plan, err := Query(ctx, p.DB, "EXPLAIN QUERY PLAN "+toldQuery, []any{"failed:x"}, func(r *sql.Rows) (string, error) {
		var a, b, c int
		var d string
		return d, r.Scan(&a, &b, &c, &d)
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan) != 1 || !strings.Contains(plan[0], "USING INDEX _jenab_notifications_dedupe") {
		t.Errorf("plan %q", plan)
	}

	// More than the streak's 200 rows since the one told: not found,
	// and the rows past them aren't read.
	for range 205 {
		add("schedule", RunFailed, "boom", false)
	}
	if _, ok, err := p.LastStreakTold(ctx, "p", ""); err != nil || ok {
		t.Errorf("past 200 rows: ok %v, err %v", ok, err)
	}

	// A project without the notifications table (before format step 11).
	add("schedule", RunFailed, "boom", false)
	mustExec(t, p.DB, `DROP TABLE _jenab_notifications`)
	if _, ok, err := p.LastStreakTold(ctx, "p", ""); err != nil || ok {
		t.Errorf("no notifications table: ok %v, err %v", ok, err)
	}
}

// A failure whose own text ends like a count is written with a count of
// 0, so it reads back as it is; a tail that isn't a count stays in the
// error (review 4, L4).
func TestNotStartedRow(t *testing.T) {
	const at = "2026-09-27T08:00:00Z"
	own := NotStartedText + "p: x; the same failure 5 more times since " + at
	row := NotStartedRow(own, 0, at)
	if n, _, ok := NotStartedRepeats(row); !ok || n != 0 || NotStartedError(row) != own {
		t.Errorf("row %q: %d repeats, error %q", row, n, NotStartedError(row))
	}
	if got := NotStartedRow(NotStartedText+"p: x", 0, at); got != NotStartedText+"p: x" {
		t.Errorf("a plain first row %q", got)
	}
	if n, _, _ := NotStartedRepeats(NotStartedRow(own, 3, at)); n != 3 {
		t.Errorf("%d repeats, want 3", n)
	}
	for _, s := range []string{
		NotStartedText + "p: x; the same failure seen before",
		NotStartedText + "p: x; the same failure 5 more times since then, twice",
		"step a failed: x; the same failure 5 more times since " + at,
	} {
		if got := NotStartedError(s); got != s {
			t.Errorf("%q cut to %q", s, got)
		}
	}
}
