package pipeline

import (
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/power"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/store"
)

// Pause all stops every scheduled and catch-up run, a sleep over a time
// included, while manual runs still work; Resume all counts from now, so
// nothing of the pause is caught up (P4-11).
func TestPauseAll(t *testing.T) {
	e := newSchedEnv(t, utc(2026, 9, 27, 7, 30), scheduled("p", "0 * * * *", ", manual: true"), scheduled("q", "30 * * * *", ""))
	if _, changed := e.s.SetPaused(true); !changed || !e.s.Paused() {
		t.Fatal("not paused")
	}
	if _, changed := e.s.SetPaused(true); changed {
		t.Error("paused twice")
	}
	e.to(utc(2026, 9, 27, 9, 40))
	setNow(e.clock, utc(2026, 9, 27, 11, 20)) // asleep over 10:00, 10:30 and 11:00
	e.power.send(power.Resume)
	e.checked()
	e.runs("p", 0)
	e.runs("q", 0)
	if row, _ := e.wait(e.start("p", TriggerManual, nil)); row.Status != store.RunSuccess {
		t.Errorf("manual run while paused: %+v", row)
	}
	resumed, changed := e.s.SetPaused(false)
	if !changed || !resumed.Equal(utc(2026, 9, 27, 11, 20)) {
		t.Fatalf("resume %s %v", resumed, changed)
	}
	e.checked() // the resume's check: nothing caught up
	e.runs("q", 0)
	up := e.s.Upcoming(0)
	if len(up) != 2 || up[0].Pipeline != "q" || !up[0].Next.Equal(utc(2026, 9, 27, 11, 30)) || up[1].Pipeline != "p" ||
		!up[1].Next.Equal(utc(2026, 9, 27, 12, 0)) {
		t.Fatalf("upcoming %+v", up)
	}
	e.to(utc(2026, 9, 27, 11, 31))
	if rs := e.runs("q", 1); rs[0].Trigger != string(TriggerSchedule) {
		t.Errorf("q after resume: %s", runList(rs))
	}
	if !strings.Contains(e.logs.String(), "every schedule paused") || !strings.Contains(e.logs.String(), "every schedule resumed") {
		t.Errorf("pause and resume not logged:\n%s", e.logs.String())
	}
}

// Pause all read at the start: missed times don't run, and none comes
// while it is on. A start after a resume counts missed times from the
// resume, not from the last run.
func TestPauseAllAtStart(t *testing.T) {
	e := newEnv(t, opts{})
	e.save(scheduled("p", "0 * * * *", ""))
	e.exec(`UPDATE _jenab_pipelines SET updated_at = ?`, "2026-09-27T05:00:00.000Z")
	start := func(at time.Time, d SchedulerDeps) *schedEnv {
		t.Helper()
		setNow(e.clock, at)
		se := &schedEnv{env: e, power: &fakePower{}}
		d.Context, d.Runs, d.Projects, d.Clock, d.Power = e.ctx, e.r, e.pm, e.clock, se.power.watch
		d.Location = func() *time.Location { return time.UTC }
		d.Log = slog.New(slog.NewTextHandler(e.logs, nil))
		se.s = NewScheduler(d)
		t.Cleanup(se.s.Stop)
		if err := se.s.Start(); err != nil {
			t.Fatal(err)
		}
		se.checked()
		return se
	}
	se := start(utc(2026, 9, 27, 8, 30), SchedulerDeps{Paused: true})
	se.to(utc(2026, 9, 27, 9, 1))
	se.runs("p", 0)
	if !strings.Contains(e.logs.String(), "every schedule is paused (scheduler.paused)") {
		t.Error("the pause at the start isn't logged")
	}
	se.s.Stop()
	// Resumed at 09:10, then the app closed; started again at 09:40.
	se = start(utc(2026, 9, 27, 9, 40), SchedulerDeps{Resumed: utc(2026, 9, 27, 9, 10)})
	se.runs("p", 0)
	if next, ok := se.s.NextRun(e.pid, "p"); !ok || !next.Equal(utc(2026, 9, 27, 10, 0)) {
		t.Errorf("next %s %v", next, ok)
	}
	se.s.Stop()

	// A stale resumed_at (older than the run log) changes nothing: missed
	// times count from the later of the two, here the run at 10:00.
	at := utc(2026, 9, 27, 10, 0)
	if err := e.proj.DB.StartRun(e.ctx, store.Run{ID: id.Run(id.New()), Pipeline: "p", Trigger: "schedule", StartedBy: "app",
		Status: store.RunFailed, Error: "boom", QueuedAt: at, StartedAt: at, FinishedAt: at}); err != nil {
		t.Fatal(err)
	}
	se = start(utc(2026, 9, 27, 10, 40), SchedulerDeps{Resumed: utc(2026, 9, 27, 6, 0)})
	se.runs("p", 1)
	if next, ok := se.s.NextRun(e.pid, "p"); !ok || !next.Equal(utc(2026, 9, 27, 11, 0)) {
		t.Errorf("stale resumed_at: next %s %v", next, ok)
	}
	se.s.Stop()

	// Pause all cleared by hand in config.yaml while the app was closed
	// (paused false, resumed_at missing or stale): the app can't tell
	// when, so the times missed since the run log's last run are caught
	// up as after any time it was closed (one catch-up run).
	se = start(utc(2026, 9, 27, 13, 40), SchedulerDeps{})
	rs := se.runs("p", 2)
	if rs[1].Trigger != string(TriggerCatchUp) {
		t.Errorf("a hand-cleared pause: %s", runList(rs))
	}
}

// The rail's list: soonest first, a paused pipeline left out, the
// failures read at the start and kept by SetFailures. Flagged lists every
// flagged pipeline, a paused one too.
func TestUpcoming(t *testing.T) {
	e := newEnv(t, opts{})
	e.save(scheduled("a", "0 9 * * *", ""))
	e.save(scheduled("b", "0 8 * * *", ""))
	e.save(scheduled("c", "0 7 * * *", ""))
	if _, err := e.proj.DB.SetPipelinePaused(e.ctx, store.PipelinePause{ID: "c", Paused: true, Source: "user"}); err != nil {
		t.Fatal(err)
	}
	for _, pl := range []string{"a", "c"} {
		for i := range 3 {
			at := utc(2026, 9, 26, 8, i)
			if err := e.proj.DB.StartRun(e.ctx, store.Run{ID: id.Run(id.New()), Pipeline: pl, Trigger: "schedule", StartedBy: "app",
				Status: store.RunFailed, Error: "boom", QueuedAt: at, StartedAt: at, FinishedAt: at}); err != nil {
				t.Fatal(err)
			}
		}
	}
	e.exec(`UPDATE _jenab_pipelines SET updated_at = ?`, "2026-09-27T06:00:00.000Z")
	setNow(e.clock, utc(2026, 9, 27, 6, 30))
	s := NewScheduler(SchedulerDeps{Context: e.ctx, Runs: e.r, Projects: e.pm, Clock: e.clock,
		Location: func() *time.Location { return time.UTC }})
	t.Cleanup(s.Stop)
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
	up := s.Upcoming(0)
	if len(up) != 2 || up[0].Pipeline != "b" || up[1].Pipeline != "a" || up[1].Failures != 3 || !up[1].Flagged() || up[0].Flagged() {
		t.Fatalf("upcoming %+v", up)
	}
	if one := s.Upcoming(1); len(one) != 1 || one[0].Pipeline != "b" {
		t.Errorf("upcoming(1) %+v", one)
	}
	if fl := s.Flagged(); len(fl) != 2 || fl[0].Pipeline != "a" || fl[0].Next.IsZero() || fl[0].Paused ||
		fl[1].Pipeline != "c" || !fl[1].Next.IsZero() || !fl[1].Paused {
		t.Errorf("flagged %+v", fl)
	}
	s.SetFailures(e.pid, "a", 0)
	if up := s.Upcoming(0); up[1].Failures != 0 {
		t.Errorf("failures kept %+v", up[1])
	}
	if fl := s.Flagged(); len(fl) != 1 || fl[0].Pipeline != "c" {
		t.Errorf("flagged after a success %+v", fl)
	}
}

// Scheduled hears of a save that gives a pipeline a schedule, or
// unpauses it; a save that keeps the schedule, or pauses it, isn't heard.
func TestScheduledHook(t *testing.T) {
	heard := make(chan string, 8)
	e := newSchedEnvWith(t, utc(2026, 9, 27, 7, 30), schedOpts{before: func(e *schedEnv) {
		e.s.d.Scheduled = func(p id.Project, pl string) { heard <- pl }
	}}, scheduled("old", "0 8 * * *", ""))
	e.proj.DB.OnConfigs(func(cs []store.ConfigChange) { e.s.Changed(project.ConfigsChanged{Project: e.pid, Changes: cs}) })
	took := func() string {
		select {
		case pl := <-heard:
			return pl
		default:
			return ""
		}
	}
	next := func() string {
		t.Helper()
		e.checked()
		return took()
	}
	if pl := took(); pl != "" {
		t.Errorf("a schedule read at the start was heard: %s", pl)
	}
	e.save(scheduled("p", "0 8 * * *", ""))
	if pl := next(); pl != "p" {
		t.Errorf("the new schedule: %q", pl)
	}
	e.save(scheduled("p", "0 9 * * *", ""))
	if pl := next(); pl != "" {
		t.Errorf("a changed schedule was heard: %s", pl)
	}
	pause := func(on bool) {
		t.Helper()
		if _, err := e.proj.DB.SetPipelinePaused(e.ctx, store.PipelinePause{ID: "p", Paused: on, Source: id.SourceUser}); err != nil {
			t.Fatal(err)
		}
	}
	pause(true)
	if pl := next(); pl != "" {
		t.Errorf("a pause was heard: %s", pl)
	}
	pause(false)
	if pl := next(); pl != "p" {
		t.Errorf("the unpause: %q", pl)
	}
}
