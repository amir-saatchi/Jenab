package pipeline

import (
	gocmp "cmp" // the package has a cmp of its own (steps_data.go)
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/power"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/store"
)

// fakePower is a power source the test drives.
type fakePower struct {
	mu sync.Mutex
	f  func(power.Event)
}

func (p *fakePower) watch(f func(power.Event)) (func(), error) {
	p.mu.Lock()
	p.f = f
	p.mu.Unlock()
	return func() { p.mu.Lock(); p.f = nil; p.mu.Unlock() }, nil
}

func (p *fakePower) send(e power.Event) {
	p.mu.Lock()
	f := p.f
	p.mu.Unlock()
	f(e)
}

type schedEnv struct {
	*env
	s     *Scheduler
	power *fakePower
	n     int64 // checks the test has waited for
}

// setNow sets the fake clock without firing its timers: a jump of the
// wall clock, or a sleep the process didn't see.
func setNow(c *fakeClock, t time.Time) {
	c.mu.Lock()
	c.now = t
	c.mu.Unlock()
}

// newSchedEnv starts a scheduler at the time at, just after the pipelines
// in srcs were saved (their updated_at is set to the fake clock's time,
// since the store stamps saves with the real one).
func newSchedEnv(t *testing.T, at time.Time, srcs ...string) *schedEnv {
	t.Helper()
	return newSchedEnvWith(t, at, schedOpts{}, srcs...)
}

// schedOpts change what newSchedEnvWith builds.
type schedOpts struct {
	projects    func(*project.Manager) ScheduleProjects // nil: the manager itself
	refreshWait time.Duration                           // 0: refreshWait
	before      func(*schedEnv)                         // runs before Start
}

func newSchedEnvWith(t *testing.T, at time.Time, o schedOpts, srcs ...string) *schedEnv {
	t.Helper()
	e := &schedEnv{env: newEnv(t, opts{}), power: &fakePower{}}
	for _, src := range srcs {
		e.save(src)
	}
	e.setUpdated(at)
	setNow(e.clock, at)
	var projects ScheduleProjects = e.pm
	if o.projects != nil {
		projects = o.projects(e.pm)
	}
	e.s = NewScheduler(SchedulerDeps{Context: e.ctx, Runs: e.r, Projects: projects, Clock: e.clock, Power: e.power.watch,
		Location: func() *time.Location { return time.UTC },
		Log:      slog.New(slog.NewTextHandler(e.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))})
	if o.refreshWait > 0 {
		e.s.refreshWait = o.refreshWait
	}
	if o.before != nil {
		o.before(e)
	}
	t.Cleanup(e.s.Stop)
	if err := e.s.Start(); err != nil {
		t.Fatal(err)
	}
	e.checked()
	return e
}

// setUpdated sets every pipeline's last change to at.
func (e *schedEnv) setUpdated(at time.Time) {
	e.exec(`UPDATE _jenab_pipelines SET updated_at = ?`, at.UTC().Format("2006-01-02T15:04:05.000Z"))
}

// checked waits for the next check and for the starts it made.
func (e *schedEnv) checked() {
	e.t.Helper()
	e.n++
	waitFor(e.t, func() bool { return e.s.checks.Load() >= e.n && e.s.armed.Load() >= e.n+1 })
	e.s.wg.Wait()
}

// advance moves the clock on by d, which fires the minute's timer once,
// and waits for that check.
func (e *schedEnv) advance(d time.Duration) {
	e.t.Helper()
	e.clock.Advance(d)
	e.checked()
}

// tick moves the clock on to the minute's timer and waits for its check.
func (e *schedEnv) tick() {
	e.t.Helper()
	now := e.clock.Now()
	e.advance(now.Truncate(time.Minute).Add(time.Minute).Add(checkMargin).Sub(now))
}

// to moves the clock on to t, a check each minute.
func (e *schedEnv) to(t time.Time) {
	e.t.Helper()
	for e.clock.Now().Before(t) {
		e.tick()
	}
}

// jump moves the wall clock by d, and the timers with it, as a set clock
// leaves Go's timers (they run on the monotonic clock), then waits for
// the timer's check.
func (e *schedEnv) jump(d time.Duration) {
	e.t.Helper()
	c := e.clock
	c.mu.Lock()
	c.now = c.now.Add(d)
	for _, x := range c.timers {
		x.at = x.at.Add(d)
	}
	c.mu.Unlock()
	e.tick()
}

// byText sorts runs that were recorded at the same time by their text.
func byText(rs []store.Run) []store.Run {
	slices.SortStableFunc(rs, func(a, b store.Run) int {
		return gocmp.Or(a.QueuedAt.Compare(b.QueuedAt), strings.Compare(a.Error, b.Error))
	})
	return rs
}

// runs waits until the pipeline has n runs in the run log, all ended, and
// returns them oldest first.
func (e *schedEnv) runs(pipeline string, n int) []store.Run {
	e.t.Helper()
	var rs []store.Run
	waitFor(e.t, func() bool {
		var err error
		rs, err = e.proj.DB.Runs(e.ctx, pipeline, 0)
		if err != nil {
			e.t.Fatal(err)
		}
		return len(rs) >= n && !slices.ContainsFunc(rs, func(r store.Run) bool { return r.FinishedAt.IsZero() })
	})
	if len(rs) != n {
		e.t.Fatalf("%s: %d runs, want %d: %s", pipeline, len(rs), n, runList(rs))
	}
	slices.Reverse(rs)
	return rs
}

func runList(rs []store.Run) string {
	var b strings.Builder
	for _, r := range rs {
		fmt.Fprintf(&b, "\n  %s %s %s %s", r.QueuedAt.Format(time.RFC3339), r.Trigger, r.Status, r.Error)
	}
	return b.String()
}

// scheduled is a pipeline that runs on schedule, with more trigger fields
// in extra (", catch_up: skip").
func scheduled(pid, schedule, extra string) string {
	return fmt.Sprintf("version: 1\nid: %s\ntrigger: {schedule: %q%s}\nsteps:\n  - {id: e, use: test.echo, with: {value: 1}}\n", pid, schedule, extra)
}

func utc(y int, m time.Month, d, h, mi int) time.Time {
	return time.Date(y, m, d, h, mi, 0, 0, time.UTC)
}

// A pipeline runs at its time, with trigger schedule, and the page's
// header gets its next time.
func TestScheduledRun(t *testing.T) {
	e := newSchedEnv(t, utc(2026, 9, 27, 7, 58), scheduled("p", "0 8 * * *", ""))
	if next, ok := e.s.NextRun(e.pid, "p"); !ok || !next.Equal(utc(2026, 9, 27, 8, 0)) {
		t.Fatalf("next %s %v", next, ok)
	}
	e.tick()
	e.runs("p", 0)
	e.tick() // 08:00:00.25
	rs := e.runs("p", 1)
	if r := rs[0]; r.Trigger != string(TriggerSchedule) || r.Status != store.RunSuccess || r.StartedBy != id.SourceApp {
		t.Fatalf("run %+v", r)
	}
	if next, _ := e.s.NextRun(e.pid, "p"); !next.Equal(utc(2026, 9, 28, 8, 0)) {
		t.Errorf("next %s", next)
	}
	e.to(utc(2026, 9, 27, 8, 10))
	e.runs("p", 1)
}

// A missed 08:00 is caught up once after a 3-hour sleep, with trigger
// catch_up, as soon as the resume event comes, before any timer fires;
// the log has the suspend and resume times (P4-10, done when).
func TestCatchUpAfterSleep(t *testing.T) {
	e := newSchedEnv(t, utc(2026, 9, 27, 7, 54), scheduled("p", "0 8 * * *", ""))
	e.power.send(power.Suspend)
	setNow(e.clock, utc(2026, 9, 27, 10, 54))
	e.power.send(power.Resume)
	e.checked()
	rs := e.runs("p", 1)
	if rs[0].Trigger != string(TriggerCatchUp) || rs[0].Status != store.RunSuccess || !rs[0].QueuedAt.Equal(utc(2026, 9, 27, 10, 54)) {
		t.Fatalf("run %s", runList(rs))
	}
	logs := e.logs.String()
	for _, want := range []string{"the computer is going to sleep", "asleep_from=2026-09-27T07:54:00Z", "asleep_to=2026-09-27T10:54:00Z",
		"asleep_for=3h0m0s", `why="the computer was asleep 2026-09-27 07:54–2026-09-27 10:54"`, "missed=1"} {
		if !strings.Contains(logs, want) {
			t.Errorf("the log has no %q:\n%s", want, logs)
		}
	}
	// The minute check goes on: the next day's 08:00 runs once, on time.
	e.jump(utc(2026, 9, 28, 7, 58).Sub(e.clock.Now()))
	e.to(utc(2026, 9, 28, 8, 1))
	rs = e.runs("p", 2)
	if rs[1].Trigger != string(TriggerSchedule) {
		t.Errorf("runs %s", runList(rs))
	}
}

// A sleep with no power events (another platform, or a missed event):
// the minute timer fires late, the check sees the gap and catches up.
func TestCatchUpWithoutPowerEvents(t *testing.T) {
	e := newSchedEnv(t, utc(2026, 9, 27, 7, 54), scheduled("p", "*/15 * * * *", ""))
	e.advance(3 * time.Hour) // 10:54:00.25: one late timer
	rs := e.runs("p", 1)
	if rs[0].Trigger != string(TriggerCatchUp) {
		t.Fatalf("runs %s", runList(rs))
	}
	if logs := e.logs.String(); !strings.Contains(logs, "no check ran in between") || !strings.Contains(logs, "missed=12") ||
		!strings.Contains(logs, "the app wasn't checking 2026-09-27 07:54–2026-09-27 10:54") {
		t.Errorf("log:\n%s", logs)
	}
	e.to(utc(2026, 9, 27, 11, 1))
	if rs := e.runs("p", 2); rs[1].Trigger != string(TriggerSchedule) || !rs[1].QueuedAt.Equal(utc(2026, 9, 27, 11, 0).Add(checkMargin)) {
		t.Errorf("runs %s", runList(rs))
	}
}

// Three days with the app closed give one run at the start, for the times
// of the last 24 hours (P4-10, done when); older ones aren't counted.
func TestCatchUpAfterDaysClosed(t *testing.T) {
	e := newEnv(t, opts{})
	e.save(scheduled("daily", "0 8 * * *", ""))
	e.save(scheduled("six", "0 */6 * * *", ""))
	e.save(scheduled("weekly", "0 8 * * 3", "")) // Wednesday 23 September: 4 days ago
	// The last scheduled run, three days ago.
	e.exec(`UPDATE _jenab_pipelines SET updated_at = ?`, "2026-09-01T00:00:00.000Z")
	setNow(e.clock, utc(2026, 9, 24, 8, 0))
	for _, p := range []string{"daily", "six", "weekly"} {
		if _, err := e.r.Start(e.ctx, Request{Project: e.pid, Pipeline: p, Trigger: TriggerSchedule}); err != nil {
			t.Fatal(err)
		}
	}
	se := &schedEnv{env: e, power: &fakePower{}}
	se.runs("daily", 1)
	se.runs("six", 1)
	se.runs("weekly", 1)
	setNow(e.clock, utc(2026, 9, 27, 8, 30))
	se.s = NewScheduler(SchedulerDeps{Context: e.ctx, Runs: e.r, Projects: e.pm, Clock: e.clock,
		Location: func() *time.Location { return time.UTC },
		Log:      slog.New(slog.NewTextHandler(e.logs, nil))})
	t.Cleanup(se.s.Stop)
	if err := se.s.Start(); err != nil {
		t.Fatal(err)
	}
	se.checked()
	for _, p := range []string{"daily", "six"} {
		rs := se.runs(p, 2)
		if rs[1].Trigger != string(TriggerCatchUp) || !rs[1].QueuedAt.Equal(utc(2026, 9, 27, 8, 30)) {
			t.Errorf("%s: %s", p, runList(rs))
		}
	}
	se.runs("weekly", 1)
	logs := e.logs.String()
	for _, want := range []string{"pipeline=six", "missed=4", "first=2026-09-26T12:00:00Z", "last=2026-09-27T06:00:00Z", `why="the app was closed"`} {
		if !strings.Contains(logs, want) {
			t.Errorf("the log has no %q:\n%s", want, logs)
		}
	}
	// No second catch-up from the later checks.
	se.to(utc(2026, 9, 27, 8, 40))
	se.runs("daily", 2)
}

// With catch_up: skip, missed times are recorded as skipped, one row
// each, and a time on time still runs (P4-10, done when).
func TestCatchUpSkip(t *testing.T) {
	e := newSchedEnv(t, utc(2026, 9, 27, 7, 50), scheduled("p", "0 * * * *", ", catch_up: skip"))
	e.power.send(power.Suspend)
	setNow(e.clock, utc(2026, 9, 27, 11, 0).Add(30*time.Second))
	e.power.send(power.Resume)
	e.checked()
	rs := byText(e.runs("p", 4))
	if r := rs[3]; r.Status != store.RunSuccess || r.Trigger != string(TriggerSchedule) {
		t.Errorf("11:00: %+v", r)
	}
	// Each skipped row is stamped with its missed time.
	for i, h := range []int{8, 9, 10} {
		r := rs[i]
		want := fmt.Sprintf("skipped: the scheduled time 2026-09-27T%02d:00:00Z was missed (the computer was asleep 2026-09-27 07:50–2026-09-27 11:00), and catch_up is skip", h)
		if r.Status != store.RunSkipped || r.Trigger != string(TriggerSchedule) || r.Error != want || r.StartedBy != id.SourceApp ||
			!r.QueuedAt.Equal(utc(2026, 9, 27, h, 0)) || !r.StartedAt.Equal(r.QueuedAt) {
			t.Errorf("row %d: %+v\nwant %s", i, r, want)
		}
	}
}

// More missed times than maxSkipRows: the newest get rows, the oldest row
// says how many it stands for.
func TestCatchUpSkipCapped(t *testing.T) {
	e := newSchedEnv(t, utc(2026, 9, 27, 7, 0), scheduled("p", "* * * * *", ", catch_up: skip"))
	setNow(e.clock, utc(2026, 9, 27, 10, 0))
	e.power.send(power.Resume)
	e.checked()
	// 07:01 to 09:57 were missed; 09:58 to 10:00 are within the 2 minutes
	// a check may be late, and give the one run.
	rs := byText(e.runs("p", maxSkipRows+1))
	if rs[maxSkipRows].Status != store.RunSuccess {
		t.Errorf("rows %s", runList(rs))
	}
	if !strings.Contains(rs[0].Error, "time 2026-09-27T09:34:00Z was missed") || !strings.HasSuffix(rs[0].Error, "; 153 earlier missed times in the last 24 hours aren't listed") ||
		!strings.Contains(rs[maxSkipRows-1].Error, "time 2026-09-27T09:57:00Z was missed") || strings.Contains(rs[1].Error, "earlier") {
		t.Errorf("rows %s", runList(rs))
	}
}

// A scheduled time that comes while the last run still runs is recorded
// skipped (P4-10, done when; the one-run rule is P4-03's).
func TestScheduledWhileRunning(t *testing.T) {
	src := "version: 1\nid: p\ntimeout: 2h\ntrigger: {schedule: \"*/5 * * * *\"}\nsteps:\n  - {id: w, use: test.wait, timeout: 1h, with: {gate: p}}\n"
	e := newSchedEnv(t, utc(2026, 9, 27, 7, 59), src)
	e.tick()
	e.entered("p")
	e.to(utc(2026, 9, 27, 8, 5))
	waitFor(t, func() bool { rs, _ := e.proj.DB.Runs(e.ctx, "p", 0); return len(rs) == 2 })
	e.steps.gate("p").open()
	rs := e.runs("p", 2)
	if rs[0].Status != store.RunSuccess || rs[1].Status != store.RunSkipped ||
		rs[1].Error != "skipped before the run started: the run from 2026-09-27T08:00:00Z was still running" {
		t.Errorf("runs %s", runList(rs))
	}
}

// Pause stops scheduled and catch-up runs until resumed; manual runs still
// work; resuming catches nothing up from the pause (6.10). The change
// reaches the scheduler through the project's config events.
func TestPauseResume(t *testing.T) {
	e := newSchedEnv(t, utc(2026, 9, 27, 7, 30), scheduled("p", "0 * * * *", ", manual: true"))
	e.proj.DB.OnConfigs(func(cs []store.ConfigChange) { e.s.Changed(project.ConfigsChanged{Project: e.pid, Changes: cs}) })
	pause := func(paused bool) {
		t.Helper()
		if _, err := e.proj.DB.SetPipelinePaused(e.ctx, store.PipelinePause{ID: "p", Paused: paused, Source: id.SourceUser}); err != nil {
			t.Fatal(err)
		}
		e.checked()
	}
	pause(true)
	if _, ok := e.s.NextRun(e.pid, "p"); ok {
		t.Error("a paused pipeline has a next run")
	}
	e.to(utc(2026, 9, 27, 9, 30))
	e.runs("p", 0)
	// A sleep over 10:00 while paused: no catch-up either.
	setNow(e.clock, utc(2026, 9, 27, 10, 20))
	e.power.send(power.Resume)
	e.checked()
	e.runs("p", 0)
	// The runner refuses a scheduled start that comes after the pause.
	if _, err := e.r.Start(e.ctx, Request{Project: e.pid, Pipeline: "p", Trigger: TriggerCatchUp}); err != ErrPaused {
		t.Errorf("scheduled start while paused: %v", err)
	}
	if row, _ := e.wait(e.start("p", TriggerManual, nil)); row.Status != store.RunSuccess {
		t.Errorf("manual run while paused: %+v", row)
	}
	pause(false)
	if next, ok := e.s.NextRun(e.pid, "p"); !ok || !next.Equal(utc(2026, 9, 27, 11, 0)) {
		t.Errorf("next after resume %s %v", next, ok)
	}
	e.to(utc(2026, 9, 27, 11, 1))
	rs := e.runs("p", 2)
	if rs[1].Trigger != string(TriggerSchedule) || !rs[1].QueuedAt.Equal(utc(2026, 9, 27, 11, 0).Add(checkMargin)) {
		t.Errorf("runs %s", runList(rs))
	}
}

// Saving a pipeline updates its trigger at once, a new time zone too;
// deleting it takes the trigger out.
func TestSaveAndDelete(t *testing.T) {
	e := newSchedEnv(t, utc(2026, 9, 27, 7, 30))
	e.proj.DB.OnConfigs(func(cs []store.ConfigChange) { e.s.Changed(project.ConfigsChanged{Project: e.pid, Changes: cs}) })
	e.save(scheduled("p", "0 8 * * *", ""))
	e.checked()
	if next, ok := e.s.NextRun(e.pid, "p"); !ok || !next.Equal(utc(2026, 9, 27, 8, 0)) {
		t.Fatalf("next %s %v", next, ok)
	}
	e.save(scheduled("p", "45 7 * * *", ", timezone: Asia/Tehran"))
	e.checked()
	if next, _ := e.s.NextRun(e.pid, "p"); !next.Equal(time.Date(2026, 9, 28, 7, 45, 0, 0, mustZone(t, "Asia/Tehran"))) {
		t.Errorf("next in Tehran %s", next)
	}
	if _, err := e.proj.DB.DeleteConfig(e.ctx, store.ConfigDelete{Kind: store.KindPipeline, ID: "p", Source: id.SourceUser}); err != nil {
		t.Fatal(err)
	}
	e.checked()
	if _, ok := e.s.NextRun(e.pid, "p"); ok {
		t.Error("a deleted pipeline has a next run")
	}
}

func mustZone(t *testing.T, z string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(z)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

// A clock set back an hour: a fixed-time job doesn't run its time again,
// a * job follows the real clock (P4-10, done when).
func TestClockSetBack(t *testing.T) {
	e := newSchedEnv(t, utc(2026, 9, 27, 7, 59), scheduled("fixed", "0 8 * * *", ""), scheduled("hourly", "0 * * * *", ""))
	e.to(utc(2026, 9, 27, 8, 30))
	e.runs("fixed", 1)
	e.runs("hourly", 1)
	e.jump(-time.Hour) // a check at 07:31
	if !strings.Contains(e.logs.String(), "the clock went back") {
		t.Error("no log line for the clock going back")
	}
	e.to(utc(2026, 9, 27, 8, 30))
	e.runs("fixed", 1)
	rs := e.runs("hourly", 2)
	if !rs[1].QueuedAt.Equal(utc(2026, 9, 27, 8, 0).Add(checkMargin)) {
		t.Errorf("hourly %s", runList(rs))
	}
	if next, _ := e.s.NextRun(e.pid, "fixed"); !next.Equal(utc(2026, 9, 28, 8, 0)) {
		t.Errorf("fixed next %s", next)
	}
}

// The DST days, walked minute by minute: in Berlin a skipped 02:30 runs
// once at 03:00 and a repeated one only the first time; a * job runs in
// both passes of the repeated hour.
func TestDSTOnTheClock(t *testing.T) {
	berlin := mustZone(t, "Europe/Berlin")
	tz := ", timezone: Europe/Berlin"
	// Spring: 02:00 becomes 03:00 on 29 March 2026.
	e := newSchedEnv(t, time.Date(2026, 3, 29, 1, 50, 0, 0, berlin), scheduled("fixed", "30 2 * * *", tz), scheduled("each", "*/30 * * * *", tz))
	e.to(time.Date(2026, 3, 29, 3, 45, 0, 0, berlin))
	rs := e.runs("fixed", 1)
	if !rs[0].QueuedAt.Equal(time.Date(2026, 3, 29, 3, 0, 0, 0, berlin).Add(checkMargin)) || rs[0].Trigger != string(TriggerSchedule) {
		t.Errorf("spring fixed %s", runList(rs))
	}
	e.runs("each", 2) // 02:00 and 02:30 don't exist: 03:00 and 03:30
	e.s.Stop()

	// Autumn: 03:00 goes back to 02:00 on 25 October 2026.
	e = newSchedEnv(t, time.Date(2026, 10, 25, 1, 50, 0, 0, berlin), scheduled("fixed", "30 2 * * *", tz), scheduled("each", "*/30 * * * *", tz))
	e.to(time.Date(2026, 10, 25, 3, 5, 0, 0, berlin))
	rs = e.runs("fixed", 1)
	if !rs[0].QueuedAt.Equal(time.Date(2026, 10, 25, 0, 30, 0, 0, time.UTC).Add(checkMargin)) {
		t.Errorf("autumn fixed %s", runList(rs))
	}
	rs = e.runs("each", 5) // 02:00, 02:30, 02:00, 02:30 again, 03:00
	if !rs[2].QueuedAt.Equal(time.Date(2026, 10, 25, 1, 0, 0, 0, time.UTC).Add(checkMargin)) {
		t.Errorf("autumn each %s", runList(rs))
	}
}

// Startup with 20 projects registers their triggers from read-only
// connections and leaves no project open (P4-10, done when). A save in a
// project opened later reaches the scheduler through the manager's events.
func TestStartupTwentyProjects(t *testing.T) {
	root := t.TempDir()
	ctx := t.Context()
	reg, err := store.OpenRegistry(ctx, testPaths(root).Registry)
	if err != nil {
		t.Fatal(err)
	}
	defer reg.Close()
	st := &steps{gates: map[string]*gate{}, tries: map[string]int{}, late: make(chan error, 10), first: map[string]string{}}
	cat := testCatalog(st)
	maker := project.NewManager(project.Deps{Paths: testPaths(root), Registry: reg})
	var pids []id.Project
	for i := range 20 {
		pid, err := maker.Create(ctx, fmt.Sprintf("P%d", i))
		if err != nil {
			t.Fatal(err)
		}
		p, err := maker.Open(ctx, pid)
		if err != nil {
			t.Fatal(err)
		}
		e := &env{t: t, ctx: ctx, proj: p, cat: cat}
		e.save(scheduled("p", fmt.Sprintf("%d 9 * * *", i), ""))
		e.exec(`UPDATE _jenab_pipelines SET updated_at = ?`, "2026-09-27T07:00:00.000Z")
		p.Release()
		pids = append(pids, pid)
	}
	if err := maker.CloseAll(ctx); err != nil {
		t.Fatal(err)
	}

	clock := newFakeClock()
	events := &SchedulerEvents{Publisher: nopPublisher{}}
	pm := project.NewManager(project.Deps{Paths: testPaths(root), Registry: reg, Events: events})
	defer pm.CloseAll(ctx)
	r := New(Deps{Context: ctx, Projects: pm, Steps: cat, Clock: clock, Location: func() *time.Location { return time.UTC }})
	s := NewScheduler(SchedulerDeps{Context: ctx, Runs: r, Projects: pm, Clock: clock, Location: func() *time.Location { return time.UTC }})
	events.Set(s)
	defer s.Stop()
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return s.checks.Load() >= 1 })
	if open := pm.Activities(); len(open) != 0 {
		t.Errorf("%d projects open after the start", len(open))
	}
	for i, pid := range pids {
		if next, ok := s.NextRun(pid, "p"); !ok || !next.Equal(utc(2026, 9, 27, 9, i)) {
			t.Errorf("project %d: next %s %v", i, next, ok)
		}
	}
	// A save through the manager's project updates the trigger at once.
	p, err := pm.Open(ctx, pids[3])
	if err != nil {
		t.Fatal(err)
	}
	(&env{t: t, ctx: ctx, proj: p, cat: cat}).save(scheduled("p", "15 8 * * *", ""))
	waitFor(t, func() bool { next, _ := s.NextRun(pids[3], "p"); return next.Equal(utc(2026, 9, 27, 8, 15)) })
	p.Release()
}

type nopPublisher struct{}

func (nopPublisher) Notice(project.Notice)          {}
func (nopPublisher) Activity(project.Activity)      {}
func (nopPublisher) Configs(project.ConfigsChanged) {}
func (nopPublisher) Links(project.LinksChanged)     {}
func (nopPublisher) Tables(project.TablesChanged)   {}
