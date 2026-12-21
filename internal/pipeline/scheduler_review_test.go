package pipeline

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/power"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/store"
)

// stepBack sets the wall clock back by d and has the scheduler check at
// once (a save or a wake can bring a check at any moment); the minute's
// timer stays where it was, as Go's timers don't follow the wall clock.
func (e *schedEnv) stepBack(d time.Duration) {
	e.t.Helper()
	setNow(e.clock, e.clock.Now().Add(-d))
	e.s.poke()
	e.checked()
}

// restart stops the scheduler and starts a new one at the time at, as
// the next start of the app.
func (e *schedEnv) restart(at time.Time) {
	e.t.Helper()
	e.s.Stop()
	setNow(e.clock, at)
	e.s = NewScheduler(SchedulerDeps{Context: e.ctx, Runs: e.r, Projects: e.pm, Clock: e.clock, Power: e.power.watch,
		Location: func() *time.Location { return time.UTC },
		Log:      slog.New(slog.NewTextHandler(e.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))})
	e.t.Cleanup(e.s.Stop)
	if err := e.s.Start(); err != nil {
		e.t.Fatal(err)
	}
	e.n = 0
	e.checked()
}

// A small step back of the clock (a time sync's correction) doesn't run a
// * job's minute again; a step of an hour does, as on the day DST ends.
func TestClockSmallStepBack(t *testing.T) {
	e := newSchedEnv(t, utc(2026, 9, 27, 9, 59), scheduled("each", "* * * * *", ""), scheduled("fixed", "1 10 * * *", ""))
	// Each minute's runs end before the clock moves on: a start that a
	// loaded machine holds back would otherwise begin after the next
	// minute's run, or still be running at the next check and skip it.
	ran := func(pipeline string, n int) {
		t.Helper()
		e.runs(pipeline, n)
		e.settled()
	}
	e.tick() // 10:00
	ran("each", 1)
	e.tick() // 10:01
	ran("each", 2)
	ran("fixed", 1)
	for i, d := range []time.Duration{5 * time.Second, 30 * time.Second} {
		e.stepBack(d) // a check at 10:00:55, then 10:01:30
		e.tick()      // the minute that ran: nothing
		e.tick()      // the next minute: runs
		ran("each", 3+i)
	}
	rs := e.runs("each", 4)
	for i, r := range rs {
		if want := utc(2026, 9, 27, 10, i).Add(checkMargin); !r.QueuedAt.Equal(want) || r.Trigger != string(TriggerSchedule) {
			t.Errorf("run %d: %s", i, runList(rs))
		}
	}
	e.runs("fixed", 1)
	if !strings.Contains(e.logs.String(), "the clock went back") {
		t.Error("no log line for the clock going back")
	}
	// An hour back: 09:04 runs, though 10:04 will run again too.
	e.stepBack(time.Hour) // 09:03:00.25
	e.tick()
	rs = e.runs("each", 5)
	if !rs[0].QueuedAt.Equal(utc(2026, 9, 27, 9, 4).Add(checkMargin)) { // sorted by time
		t.Errorf("after an hour back: %s", runList(rs))
	}
	e.runs("fixed", 1)
}

// Projects that come and go after the start: one added to the projects
// folder is read at the next look at the project list, a renamed one
// keeps its schedules, one whose folder went away is dropped when its run
// can't start, a deleted one when it leaves the list; one the app opens
// is read at once. Each with one log line, and no warning each minute.
func TestProjectsComeAndGo(t *testing.T) {
	e := newSchedEnv(t, utc(2026, 9, 27, 7, 58), scheduled("p", "0 9 * * *", ""))
	ctx := e.ctx
	// newProjects makes a project for each schedule, with its pipeline p,
	// through a manager of its own that the scheduler doesn't hear from.
	newProjects := func(scheds ...string) []id.Project {
		t.Helper()
		maker := project.NewManager(project.Deps{Paths: testPaths(e.root), Registry: e.reg})
		var pids []id.Project
		for _, sched := range scheds {
			pid, err := maker.Create(ctx, "P")
			if err != nil {
				t.Fatal(err)
			}
			p, err := maker.Open(ctx, pid)
			if err != nil {
				t.Fatal(err)
			}
			pe := &env{t: t, ctx: ctx, proj: p, cat: e.cat}
			pe.save(scheduled("p", sched, ""))
			pe.exec(`UPDATE _jenab_pipelines SET updated_at = ?`, "2026-09-27T08:03:00.000Z")
			p.Release()
			pids = append(pids, pid)
		}
		if err := maker.CloseAll(ctx); err != nil {
			t.Fatal(err)
		}
		return pids
	}
	pids := newProjects("30 9 * * *", "*/5 * * * *")
	b, c := pids[0], pids[1]
	folder := func(pid id.Project) string { return filepath.Join(testPaths(e.root).Projects, string(pid)) }

	// Added: read at the next look at the list (08:03).
	e.to(utc(2026, 9, 27, 8, 4))
	if next, ok := e.s.NextRun(b, "p"); !ok || !next.Equal(utc(2026, 9, 27, 9, 30)) {
		t.Fatalf("B: next %s %v", next, ok)
	}
	if next, ok := e.s.NextRun(c, "p"); !ok || !next.Equal(utc(2026, 9, 27, 8, 5)) {
		t.Fatalf("C: next %s %v", next, ok)
	}

	// Moved away: C's 08:05 can't start; its schedules go, with one line.
	if err := os.Rename(folder(c), filepath.Join(e.root, "moved-away")); err != nil {
		t.Fatal(err)
	}
	e.to(utc(2026, 9, 27, 8, 20))
	if _, ok := e.s.NextRun(c, "p"); ok {
		t.Error("C moved away still has a next run")
	}
	logs := e.logs.String()
	if n := strings.Count(logs, `msg="pipeline: scheduler: project gone; its schedules are removed" project=`+string(c)); n != 1 {
		t.Errorf("%d lines for C gone:\n%s", n, logs)
	}
	for _, l := range strings.Split(logs, "\n") {
		if strings.Contains(l, string(c)) && strings.Contains(l, "level=WARN") {
			t.Errorf("a warning for C: %s", l)
		}
	}

	// Renamed: B keeps its schedule.
	be, err := e.reg.Project(ctx, b)
	if err != nil {
		t.Fatal(err)
	}
	be.Name = "B renamed"
	if err := e.reg.SaveProject(ctx, be); err != nil {
		t.Fatal(err)
	}
	e.to(utc(2026, 9, 27, 8, 26))
	if _, ok := e.s.NextRun(b, "p"); !ok {
		t.Error("B lost its schedule when renamed")
	}

	// Deleted: its folder and its entry gone, it leaves the list.
	if err := os.Rename(folder(b), filepath.Join(e.root, "deleted")); err != nil {
		t.Fatal(err)
	}
	if err := e.reg.DeleteProject(ctx, b); err != nil {
		t.Fatal(err)
	}
	e.to(utc(2026, 9, 27, 8, 32))
	if _, ok := e.s.NextRun(b, "p"); ok {
		t.Error("B deleted still has a next run")
	}
	if !strings.Contains(e.logs.String(), `project=`+string(b)+` schedules=1 why="it is no longer in the project list"`) {
		t.Errorf("no line for B gone:\n%s", e.logs.String())
	}

	// A new project the app opens is read at once, through the manager's
	// events, before the next look at the list.
	d := newProjects("30 9 * * *")[0]
	events := &SchedulerEvents{Publisher: nopPublisher{}}
	events.Set(e.s)
	events.Activity(project.Activity{Project: d, Open: true})
	e.checked()
	waitFor(t, func() bool { next, ok := e.s.NextRun(d, "p"); return ok && next.Equal(utc(2026, 9, 27, 9, 30)) })
	if _, ok := e.s.NextRun(e.pid, "p"); !ok {
		t.Error("the first project lost its schedule")
	}
}

// flakyProjects opens projects slowly or not at all, as the test says.
type flakyProjects struct {
	*project.Manager
	mu   sync.Mutex
	fail int           // the next opens that fail
	gate chan struct{} // non-nil: opens wait for it
}

func (p *flakyProjects) OpenQuietly(ctx context.Context, pid id.Project) (*project.Project, error) {
	p.mu.Lock()
	gate, fail := p.gate, p.fail > 0
	if fail {
		p.fail--
	}
	p.mu.Unlock()
	if fail {
		return nil, errors.New("the disk is busy")
	}
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return p.Manager.OpenQuietly(ctx, pid)
}

// A changed pipeline whose project is slow to open doesn't hold up the
// checks: another pipeline's time runs on time, and the change applies
// when the open is done. One that fails to open is read at the next check.
func TestRefreshSlowOrFailingOpen(t *testing.T) {
	fp := &flakyProjects{}
	e := newSchedEnvWith(t, utc(2026, 9, 27, 7, 58), schedOpts{
		projects:    func(m *project.Manager) ScheduleProjects { fp.Manager = m; return fp },
		refreshWait: 50 * time.Millisecond,
	}, scheduled("p", "0 8 * * *", ""))
	e.proj.DB.OnConfigs(func(cs []store.ConfigChange) { e.s.Changed(project.ConfigsChanged{Project: e.pid, Changes: cs}) })

	gate := make(chan struct{})
	fp.mu.Lock()
	fp.gate = gate
	fp.mu.Unlock()
	e.save(scheduled("q", "30 8 * * *", ""))
	e.checked()
	e.to(utc(2026, 9, 27, 8, 1))
	rs := e.runs("p", 1)
	if r := rs[0]; r.Trigger != string(TriggerSchedule) || !r.QueuedAt.Equal(utc(2026, 9, 27, 8, 0).Add(checkMargin)) {
		t.Errorf("p while q's project opens: %s", runList(rs))
	}
	if _, ok := e.s.NextRun(e.pid, "q"); ok {
		t.Error("q registered before its project opened")
	}
	close(gate)
	e.checked() // the check the late read asks for
	if next, ok := e.s.NextRun(e.pid, "q"); !ok || !next.Equal(utc(2026, 9, 27, 8, 30)) {
		t.Errorf("q after the slow open: %s %v", next, ok)
	}

	fp.mu.Lock()
	fp.gate, fp.fail = nil, 1
	fp.mu.Unlock()
	e.save(scheduled("q", "45 8 * * *", ""))
	e.checked()
	if next, _ := e.s.NextRun(e.pid, "q"); !next.Equal(utc(2026, 9, 27, 8, 30)) {
		t.Errorf("q after a failed open: %s", next)
	}
	if !strings.Contains(e.logs.String(), "tried again at the next check") {
		t.Errorf("no log line for the failed open:\n%s", e.logs.String())
	}
	e.tick()
	waitFor(t, func() bool { next, _ := e.s.NextRun(e.pid, "q"); return next.Equal(utc(2026, 9, 27, 8, 45)) })
}

// Stop while Start registers the power watch: the watch is stopped, not
// left registered.
func TestStopWhileStarting(t *testing.T) {
	e := newEnv(t, opts{})
	var s *Scheduler
	var stopped atomic.Bool
	stopDone := make(chan struct{})
	s = NewScheduler(SchedulerDeps{Context: e.ctx, Runs: e.r, Projects: e.pm, Clock: e.clock,
		Power: func(func(power.Event)) (func(), error) {
			go func() { s.Stop(); close(stopDone) }()
			<-s.ctx.Done() // Stop has begun
			return func() { stopped.Store(true) }, nil
		}})
	if err := s.Start(); !errors.Is(err, context.Canceled) {
		t.Errorf("start: %v", err)
	}
	select {
	case <-stopDone:
	case <-time.After(20 * time.Second):
		t.Fatal("Stop didn't return")
	}
	if !stopped.Load() {
		t.Error("the power watch was left registered")
	}
}

// A scheduled start that fails before the run (here the saved YAML
// doesn't load) leaves a failed row with the reason, which the next start
// counts from; the log warns once, not at every time.
func TestScheduledStartFails(t *testing.T) {
	e := newSchedEnv(t, utc(2026, 9, 27, 7, 59), scheduled("p", "0 8 * * *", ""))
	e.exec(`UPDATE _jenab_pipelines SET config = ? WHERE id = 'p'`, "version: 1\nid: p\nsteps: [")
	e.tick()
	rs := e.runs("p", 1)
	if r := rs[0]; r.Status != store.RunFailed || r.Trigger != string(TriggerSchedule) || r.StartedBy != id.SourceApp ||
		!strings.HasPrefix(r.Error, "failed before the run started: p doesn't load: ") {
		t.Fatalf("row %+v", r)
	}
	last, err := e.proj.DB.LastScheduled(e.ctx)
	if err != nil || !last["p"].Equal(rs[0].QueuedAt) {
		t.Errorf("last scheduled %v %v", last, err)
	}
	e.jump(utc(2026, 9, 28, 7, 59).Sub(e.clock.Now()))
	e.tick()
	e.runs("p", 2)
	logs := e.logs.String()
	if n := strings.Count(logs, `level=WARN msg="pipeline: scheduled run: not started"`); n != 1 {
		t.Errorf("%d warnings:\n%s", n, logs)
	}
	if !strings.Contains(logs, `level=DEBUG msg="pipeline: scheduled run: not started"`) {
		t.Errorf("no debug line for the second failure:\n%s", logs)
	}
}

// A skipped row for a pipeline paused meanwhile is refused, as a start is.
func TestRecordSkippedPaused(t *testing.T) {
	e := newEnv(t, opts{})
	e.save(scheduled("p", "0 8 * * *", ""))
	if _, err := e.proj.DB.SetPipelinePaused(e.ctx, store.PipelinePause{ID: "p", Paused: true, Source: id.SourceUser}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.r.RecordSkipped(e.ctx, Request{Project: e.pid, Pipeline: "p", Trigger: TriggerSchedule}, utc(2026, 9, 27, 8, 0), "why"); !errors.Is(err, ErrPaused) {
		t.Errorf("record while paused: %v", err)
	}
}

// Skipped rows carry their missed times; the next start counts from the
// newest, so nothing is recorded twice.
func TestSkipRowsBase(t *testing.T) {
	e := newSchedEnv(t, utc(2026, 9, 27, 7, 50), scheduled("p", "0 * * * *", ", catch_up: skip"))
	e.power.send(power.Suspend)
	setNow(e.clock, utc(2026, 9, 27, 10, 30))
	e.power.send(power.Resume)
	e.checked()
	rs := byText(e.runs("p", 3))
	for i, r := range rs {
		if r.Status != store.RunSkipped || !r.QueuedAt.Equal(utc(2026, 9, 27, 8+i, 0)) {
			t.Errorf("rows %s", runList(rs))
		}
	}
	if last, _ := e.proj.DB.LastScheduled(e.ctx); !last["p"].Equal(utc(2026, 9, 27, 10, 0)) {
		t.Errorf("last scheduled %v", last)
	}
	e.restart(utc(2026, 9, 27, 10, 40))
	e.runs("p", 3)
	if next, _ := e.s.NextRun(e.pid, "p"); !next.Equal(utc(2026, 9, 27, 11, 0)) {
		t.Errorf("next %s", next)
	}
}

// catch_up: skip with missed times and one on time in the same check:
// the missed ones are recorded, the one on time runs.
func TestSkipLateAndOnTime(t *testing.T) {
	e := newSchedEnv(t, utc(2026, 9, 27, 7, 55), scheduled("p", "*/10 * * * *", ", catch_up: skip"))
	e.power.send(power.Suspend)
	setNow(e.clock, utc(2026, 9, 27, 8, 21).Add(30*time.Second))
	e.power.send(power.Resume)
	e.checked()
	rs := byText(e.runs("p", 3))
	if rs[0].Status != store.RunSkipped || !rs[0].QueuedAt.Equal(utc(2026, 9, 27, 8, 0)) ||
		rs[1].Status != store.RunSkipped || !rs[1].QueuedAt.Equal(utc(2026, 9, 27, 8, 10)) ||
		rs[2].Status != store.RunSuccess || rs[2].Trigger != string(TriggerSchedule) {
		t.Errorf("rows %s", runList(rs))
	}
}

// A saved pipeline with a time zone that isn't known: not registered at
// the start, and a change to such a zone takes the trigger out; the log
// says why.
func TestUnknownTimeZone(t *testing.T) {
	bad := func(e *schedEnv, pid string) {
		e.exec(`UPDATE _jenab_pipelines SET config = ? WHERE id = ?`, scheduled(pid, "0 9 * * *", ", timezone: Mars/Olympus"), pid)
	}
	e := newSchedEnvWith(t, utc(2026, 9, 27, 7, 58), schedOpts{before: func(e *schedEnv) { bad(e, "z") }},
		scheduled("z", "0 9 * * *", ""), scheduled("ok", "0 9 * * *", ""))
	if _, ok := e.s.NextRun(e.pid, "z"); ok {
		t.Error("z with an unknown zone is registered")
	}
	if _, ok := e.s.NextRun(e.pid, "ok"); !ok {
		t.Fatal("ok isn't registered")
	}
	bad(e, "ok")
	e.s.Changed(project.ConfigsChanged{Project: e.pid, Changes: []store.ConfigChange{{Kind: store.KindPipeline, ID: "ok", Op: "save"}}})
	e.checked()
	if _, ok := e.s.NextRun(e.pid, "ok"); ok {
		t.Error("ok with an unknown zone keeps its trigger")
	}
	if n := strings.Count(e.logs.String(), "unknown time zone; its schedule is not registered"); n != 2 {
		t.Errorf("%d lines for the unknown zones:\n%s", n, e.logs.String())
	}
}

// A project from before pipelines (no _jenab_pipelines yet) reads with no
// schedules and no warning; once it is migrated, a saved pipeline is
// registered through the change events.
func TestPreMigrationProject(t *testing.T) {
	e := newSchedEnvWith(t, utc(2026, 9, 27, 7, 58), schedOpts{before: func(e *schedEnv) {
		e.exec(`ALTER TABLE _jenab_pipelines RENAME TO pipelines_later`)
	}})
	if strings.Contains(e.logs.String(), "level=WARN") {
		t.Errorf("a warning for a project from before pipelines:\n%s", e.logs.String())
	}
	e.exec(`ALTER TABLE pipelines_later RENAME TO _jenab_pipelines`) // the migration, when it opens
	e.proj.DB.OnConfigs(func(cs []store.ConfigChange) { e.s.Changed(project.ConfigsChanged{Project: e.pid, Changes: cs}) })
	e.save(scheduled("p", "0 9 * * *", ""))
	e.checked()
	if next, ok := e.s.NextRun(e.pid, "p"); !ok || !next.Equal(utc(2026, 9, 27, 9, 0)) {
		t.Errorf("next %s %v", next, ok)
	}
}

// At the start, a project whose registered folder is stale but which is
// in the projects folder is found there (the list points the registry at
// it); one whose folder is nowhere is logged clearly.
func TestStartupMovedFolder(t *testing.T) {
	lost := id.Project(id.New())
	e := newSchedEnvWith(t, utc(2026, 9, 27, 7, 58), schedOpts{before: func(e *schedEnv) {
		pe, err := e.reg.Project(e.ctx, e.pid)
		if err != nil {
			t.Fatal(err)
		}
		pe.Folder = filepath.Join(e.root, "old-place")
		if err := e.reg.SaveProject(e.ctx, pe); err != nil {
			t.Fatal(err)
		}
		if err := e.reg.SaveProject(e.ctx, store.ProjectEntry{ID: lost, Name: "Lost", Folder: filepath.Join(e.root, "nowhere"), CreatedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}}, scheduled("p", "0 9 * * *", ""))
	if _, ok := e.s.NextRun(e.pid, "p"); !ok {
		t.Errorf("the moved project isn't registered:\n%s", e.logs.String())
	}
	if logs := e.logs.String(); !strings.Contains(logs, `the project's folder isn't there; its schedules aren't registered" folder=`) ||
		!strings.Contains(logs, "project="+string(lost)) {
		t.Errorf("no clear line for the lost folder:\n%s", logs)
	}
}

// Scheduled runs open their project quietly (2.7): it isn't marked
// opened, so the recent list keeps its order and the UI gets no Activity.
func TestScheduledRunQuiet(t *testing.T) {
	e := newSchedEnv(t, utc(2026, 9, 27, 7, 58))
	ctx := e.ctx
	maker := project.NewManager(project.Deps{Paths: testPaths(e.root), Registry: e.reg})
	q, err := maker.Create(ctx, "Q")
	if err != nil {
		t.Fatal(err)
	}
	p, err := maker.Open(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	pe := &env{t: t, ctx: ctx, proj: p, cat: e.cat}
	pe.save(scheduled("p", "0 8 * * *", ""))
	pe.exec(`UPDATE _jenab_pipelines SET updated_at = ?`, "2026-09-27T07:58:00.000Z")
	p.Release()
	if err := maker.CloseAll(ctx); err != nil {
		t.Fatal(err)
	}
	before, err := e.reg.Project(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	e.s.Opened(q) // registers it now
	e.checked()
	waitFor(t, func() bool { _, ok := e.s.NextRun(q, "p"); return ok })
	e.to(utc(2026, 9, 27, 8, 1))
	qp, err := e.pm.OpenQuietly(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	defer qp.Release()
	waitFor(t, func() bool {
		rs, _ := qp.DB.Runs(ctx, "p", 0)
		return len(rs) == 1 && !rs[0].FinishedAt.IsZero()
	})
	after, err := e.reg.Project(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if !after.LastOpened.Equal(before.LastOpened) {
		t.Errorf("the scheduled run marked the project opened: %s, was %s", after.LastOpened, before.LastOpened)
	}
}
