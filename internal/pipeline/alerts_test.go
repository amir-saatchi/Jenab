package pipeline

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/store"
)

// failing is an every-minute pipeline whose step fails with "bad value
// <value>", or works when fail is false.
func failing(value int, fail bool) string {
	return fmt.Sprintf("version: 1\nid: p\ntrigger: {schedule: \"* * * * *\"}\nsteps:\n  - {id: e, use: test.echo, with: {value: %d, fail: %v}}\n", value, fail)
}

// settled waits until no run is going.
func (e *schedEnv) settled() {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := e.r.Wait(ctx); err != nil {
		e.t.Fatal(err)
	}
}

// toEach moves the clock on to t a minute at a time, and lets each
// minute's runs end before the next.
func (e *schedEnv) toEach(t time.Time) {
	e.t.Helper()
	for e.clock.Now().Before(t) {
		e.tick()
		e.settled()
	}
}

func (e *schedEnv) notifications() []store.Notification {
	e.t.Helper()
	ns, err := e.proj.DB.Notifications(e.ctx, 0)
	if err != nil {
		e.t.Fatal(err)
	}
	return ns
}

func (e *schedEnv) streak() int {
	e.t.Helper()
	n, err := e.proj.DB.FailureStreak(e.ctx, "p", "")
	if err != nil {
		e.t.Fatal(err)
	}
	return n
}

// An every-minute schedule that keeps failing: the first failure and the
// one that flags the pipeline are told at once, each with a notification
// entry; the same failure again is told once an hour, with how many times
// it happened since; another failure is told at once; a success clears
// the flag and is told. Every failure counts toward the flag.
func TestFailureAlerts(t *testing.T) {
	e := newSchedEnv(t, utc(2026, 9, 27, 7, 59), failing(1, true))
	e.toEach(utc(2026, 9, 27, 8, 5)) // runs 08:00 to 08:05: six failures
	e.settled()
	as := e.alerts.all()
	if len(as) != 2 || as[0].Failures != 1 || as[0].Flagged() || as[1].Failures != 3 || !as[1].Flagged() {
		t.Fatalf("alerts %+v, want the first failure and the flag", as)
	}
	if as[0].Notification.ID == "" || as[0].Notification.Level != store.NotifyError || as[0].Notification.Run != as[0].Run ||
		as[0].Notification.Title != "p failed" || !strings.Contains(as[0].Notification.Message, "bad value 1") {
		t.Errorf("first notification %+v", as[0].Notification)
	}
	if !strings.Contains(as[1].Message(), "It failed 3 times in a row; its schedule keeps running.") {
		t.Errorf("flag message %q", as[1].Message())
	}
	if n := len(e.notifications()); n != 2 {
		t.Errorf("%d notification entries, want 2", n)
	}
	if n := e.streak(); n != 6 {
		t.Errorf("streak %d, want 6", n)
	}

	// The same failure, an hour after it was last told (08:02): told
	// again at 09:02, with the 59 failures between.
	e.toEach(utc(2026, 9, 27, 9, 3))
	e.settled()
	as = e.alerts.all()
	if len(as) != 3 {
		t.Fatalf("%d alerts, want 3", len(as))
	}
	if a := as[2]; a.Repeats != 59 || !a.Since.Truncate(time.Minute).Equal(utc(2026, 9, 27, 8, 2)) || a.Failures != 63 ||
		!strings.Contains(a.Message(), "The same failure happened 59 more times since") {
		t.Errorf("hourly alert: repeats %d since %s, failures %d: %q", a.Repeats, a.Since, a.Failures, a.Message())
	}

	// Another failure is told at the next run.
	e.save(failing(2, true))
	e.toEach(e.clock.Now().Add(time.Second))
	as = e.alerts.all()
	if len(as) != 4 || !strings.Contains(as[3].Error, "bad value 2") || as[3].Repeats != 0 {
		t.Fatalf("alerts %d, last %+v; want another failure told at once", len(as), as[len(as)-1])
	}

	// A success clears the flag, and is told.
	e.save(failing(2, false))
	e.toEach(e.clock.Now().Add(time.Second))
	as = e.alerts.all()
	last := as[len(as)-1]
	if len(as) != 5 || last.State != store.RunSuccess || !last.Cleared() || last.Failures != 0 || last.Before < store.FlagAfter ||
		last.Notification.ID != "" || last.Title() != "p ran again" {
		t.Fatalf("alerts %d, last %+v; want the success that cleared the flag", len(as), last)
	}
	if n := e.streak(); n != 0 {
		t.Errorf("streak %d after a success", n)
	}
	if n := len(e.notifications()); n != 4 {
		t.Errorf("%d notification entries, want 4 (one per failure told)", n)
	}

	// The next failure starts a new streak: told at once, not flagged.
	e.save(failing(2, true))
	e.toEach(e.clock.Now().Add(time.Second))
	as = e.alerts.all()
	if last := as[len(as)-1]; len(as) != 6 || last.Failures != 1 || last.Flagged() {
		t.Errorf("alerts %d, last %+v; want a new streak's first failure", len(as), last)
	}
}

// A partial run is a failure: it is told and counts toward the flag. A
// manual run that fails doesn't count and isn't told; a manual success
// ends the streak and is told then, and only then.
func TestFailureStreakTriggers(t *testing.T) {
	src := "version: 1\nid: p\ntrigger: {schedule: \"0 * * * *\", manual: true}\non_error: continue\nsteps:\n" +
		"  - {id: a, use: test.echo, with: {value: 1, fail: true}}\n  - {id: b, use: test.echo, with: {value: 2}}\n"
	e := newSchedEnv(t, utc(2026, 9, 27, 7, 59), src)
	e.toEach(utc(2026, 9, 27, 10, 1)) // 08:00, 09:00, 10:00: partial
	e.settled()
	as := e.alerts.all()
	// An hour apart, each is told.
	if len(as) != 3 || as[0].State != store.RunPartial || as[0].Title() != "p partly failed" || as[1].Flagged() || !as[2].Flagged() {
		t.Fatalf("alerts %+v", as)
	}
	if !strings.Contains(as[0].Message(), "ended with failed steps") {
		t.Errorf("partial message %q", as[0].Message())
	}
	e.save(strings.Replace(src, "on_error: continue\n", "", 1))
	rid := e.start("p", TriggerManual, nil)
	if r, _ := e.wait(rid); r.Status != store.RunFailed {
		t.Fatalf("manual run %s", r.Status)
	}
	if n := e.streak(); n != 3 {
		t.Errorf("streak %d after a manual failure, want 3", n)
	}
	if n := len(e.alerts.all()); n != 3 {
		t.Errorf("a manual run was told: %d alerts", n)
	}
	e.save(strings.Replace(src, "fail: true", "fail: false", 1))
	rid = e.start("p", TriggerManual, nil)
	if r, _ := e.wait(rid); r.Status != store.RunSuccess {
		t.Fatalf("manual run %s", r.Status)
	}
	if n := e.streak(); n != 0 {
		t.Errorf("streak %d after a manual success", n)
	}
	as = e.alerts.all()
	if last := as[len(as)-1]; len(as) != 4 || last.Trigger != TriggerManual || last.State != store.RunSuccess ||
		last.Before != 3 || !last.Cleared() {
		t.Fatalf("the manual success that ends the streak: %+v", as)
	}
	// A manual success with no streak before it isn't told.
	rid = e.start("p", TriggerManual, nil)
	if r, _ := e.wait(rid); r.Status != store.RunSuccess {
		t.Fatalf("manual run %s", r.Status)
	}
	if n := len(e.alerts.all()); n != 4 {
		t.Errorf("a manual success with no streak was told: %d alerts", n)
	}
}

// A scheduled run that can't start is a failure too: its rows are told
// as they are written, and the hourly row's count flags the pipeline.
func TestNotStartedAlerts(t *testing.T) {
	src := "version: 1\nid: p\ninputs: {n: {type: number}}\ntrigger: {schedule: \"* * * * *\"}\nsteps:\n  - {id: e, use: test.echo, with: {value: \"${{ inputs.n }}\"}}\n"
	e := newSchedEnv(t, utc(2026, 9, 27, 7, 59), src)
	e.toEach(utc(2026, 9, 27, 9, 1))
	e.settled()
	as := e.alerts.all()
	if len(as) != 2 || as[0].Failures != 1 || !strings.HasPrefix(as[0].Error, store.NotStartedText) ||
		as[1].Failures != 3 || !as[1].Flagged() || !as[1].At.Truncate(time.Minute).Equal(utc(2026, 9, 27, 8, 2)) {
		t.Fatalf("alerts %+v, want the first failure and the flag at 08:02", as)
	}
	// The runs without a row of their own reach the rail at once, as
	// quiet alerts with the count (review 2, L1).
	qs := e.alerts.quiets()
	if len(qs) == 0 || qs[0].Failures != 2 || qs[len(qs)-1].Failures != 62 {
		t.Errorf("quiet alerts %d, first %+v, last %+v; want counts 2 to 62", len(qs), qs[0], qs[len(qs)-1])
	}
	// The rows' counts are said as other repeats are, not as the row's
	// raw text (review 3, L3).
	if m := as[1].Message(); !strings.Contains(m, "The same failure happened 1 more time since") || strings.Contains(m, "; the same failure") {
		t.Errorf("the flag's message %q", m)
	}
	// The hourly row at 09:02 is told, flagged.
	e.toEach(utc(2026, 9, 27, 9, 3))
	e.settled()
	if as = e.alerts.all(); len(as) != 3 || as[2].Failures != 63 || as[2].Repeats != 59 ||
		!strings.Contains(as[2].Message(), "The same failure happened 59 more times since") {
		t.Errorf("alerts %d, last %+v (%q); want the hourly one at 63 with 59 repeats", len(as), as[len(as)-1], as[len(as)-1].Message())
	}
	if ns := e.notifications(); len(ns) == 0 || !strings.Contains(ns[0].Message, "59 more times since") {
		t.Errorf("the newest notification %+v", ns)
	}
}

// A row that can't be written at the flag keeps the count: the next run
// writes the flag's row, standing for every run since the last row
// (review 3, L4).
func TestNotStartedFlagRowWriteFails(t *testing.T) {
	src := "version: 1\nid: p\ninputs: {n: {type: number}}\ntrigger: {schedule: \"* * * * *\"}\nsteps:\n  - {id: e, use: test.echo, with: {value: \"${{ inputs.n }}\"}}\n"
	e := newSchedEnv(t, utc(2026, 9, 27, 7, 59), src)
	e.toEach(utc(2026, 9, 27, 8, 1))
	e.settled()
	e.r.mu.Lock()
	e.r.recordFails = func() error { return errors.New("disk full") }
	e.r.mu.Unlock()
	e.toEach(utc(2026, 9, 27, 8, 2)) // the flag's row fails
	e.settled()
	e.r.mu.Lock()
	e.r.recordFails = nil
	e.r.mu.Unlock()
	e.toEach(utc(2026, 9, 27, 8, 3))
	e.settled()
	rs := e.runs("p", 2)
	if n := NotStartedFailures(rs[1].Error); n != 3 || !rs[1].QueuedAt.Truncate(time.Minute).Equal(utc(2026, 9, 27, 8, 3)) {
		t.Fatalf("rows %s; want the flag's row at 08:03 standing for 3", runList(rs))
	}
	as := e.alerts.all()
	if len(as) != 2 || !as[1].Flagged() || as[1].Failures != 4 || as[1].Repeats != 2 {
		t.Errorf("alerts %+v; want the flag told at 4 with 2 repeats", as)
	}
}

// A start that works while a failure is being recorded ends the streak:
// the record doesn't put it back (review 4, L1).
func TestNotStartedRecordAfterStart(t *testing.T) {
	src := "version: 1\nid: p\ninputs: {n: {type: number}}\ntrigger: {schedule: \"* * * * *\"}\nsteps:\n  - {id: e, use: test.echo, with: {value: \"${{ inputs.n }}\"}}\n"
	e := newSchedEnv(t, utc(2026, 9, 27, 7, 59), src)
	e.toEach(utc(2026, 9, 27, 8, 1))
	e.settled()
	e.r.mu.Lock()
	if len(e.r.notStarted) != 1 {
		t.Fatalf("%d streaks after the first failure", len(e.r.notStarted))
	}
	e.r.recordFails = func() error {
		// What Start does when a run of the pipeline starts.
		e.r.mu.Lock()
		for k, nk := range e.r.notStartedKeys {
			delete(e.r.notStarted, k)
			nk.gen++
		}
		e.r.mu.Unlock()
		return nil
	}
	e.r.mu.Unlock()
	e.toEach(utc(2026, 9, 27, 8, 2)) // the flag's row, written while it starts
	e.settled()
	e.r.mu.Lock()
	n := len(e.r.notStarted)
	e.r.recordFails = nil
	e.r.mu.Unlock()
	if n != 0 {
		t.Errorf("%d streaks after a start ended it", n)
	}
}

// A schedule that is taken out, or a project that goes, drops the
// runner's entries for runs that couldn't start (review 5, L1).
func TestNotStartedForgotten(t *testing.T) {
	src := "version: 1\nid: p\ninputs: {n: {type: number}}\ntrigger: {schedule: \"* * * * *\"}\nsteps:\n  - {id: e, use: test.echo, with: {value: \"${{ inputs.n }}\"}}\n"
	e := newSchedEnv(t, utc(2026, 9, 27, 7, 59), src)
	e.toEach(utc(2026, 9, 27, 8, 1))
	e.settled()
	count := func() (int, int) {
		e.r.mu.Lock()
		defer e.r.mu.Unlock()
		return len(e.r.notStarted), len(e.r.notStartedKeys)
	}
	if a, b := count(); a != 1 || b != 1 {
		t.Fatalf("%d streaks, %d keys after a failure", a, b)
	}
	e.s.update(runKey{e.pid, "p"}, nil)
	if a, b := count(); a != 0 || b != 0 {
		t.Errorf("schedule taken out: %d streaks, %d keys", a, b)
	}
	e.r.mu.Lock()
	e.r.notStarted[runKey{e.pid, "p"}] = &notStartedRun{}
	e.r.mu.Unlock()
	e.s.dropProject(e.pid, "a test")
	if a, _ := count(); a != 0 {
		t.Errorf("project gone: %d streaks", a)
	}
}

// Each pipeline has its own lock for recording runs that couldn't start,
// and waiting for one gives up with its context (review 4, M3). The
// generation is read before the wait, so a start that works while a
// record waits ends the streak; a pipeline forgotten meanwhile keeps
// nothing (review 5, L1 and L2).
func TestNotStartedLock(t *testing.T) {
	r := &Runner{notStartedKeys: map[runKey]*notStartedKey{}, notStarted: map[runKey]*notStartedRun{}}
	a, b := runKey{"p1", "x"}, runKey{"p2", "x"}
	na, _ := r.notStartedSlot(a)
	unlockA, ok := lockNotStarted(context.Background(), na)
	if !ok {
		t.Fatal("a not locked")
	}
	nb, _ := r.notStartedSlot(b)
	unlockB, ok := lockNotStarted(context.Background(), nb)
	if !ok {
		t.Fatal("another project's pipeline waits for a")
	}
	unlockB()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	na2, gen := r.notStartedSlot(a)
	if _, ok := lockNotStarted(ctx, na2); ok {
		t.Fatal("a locked twice")
	}
	r.mu.Lock()
	na.gen++ // a start that works while the record waits
	r.mu.Unlock()
	unlockA()
	unlockA, ok = lockNotStarted(context.Background(), na2)
	if !ok {
		t.Fatal("a not locked after its unlock")
	}
	r.mu.Lock()
	current := r.notStartedCurrent(a, na2, gen)
	r.mu.Unlock()
	if current {
		t.Error("a start while the record waited isn't seen")
	}
	unlockA()

	// Forgotten: the entries go, and a record that held the old slot
	// keeps nothing.
	r.notStarted[a], r.notStarted[b] = &notStartedRun{}, &notStartedRun{}
	nb, gen = r.notStartedSlot(b)
	r.ForgetPipeline("p2", "")
	r.ForgetPipeline("p1", "y")
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.notStartedKeys[b]; ok || r.notStarted[b] != nil || r.notStartedCurrent(b, nb, gen) {
		t.Error("p2 not forgotten")
	}
	if r.notStartedKeys[a] == nil || r.notStarted[a] == nil {
		t.Error("another pipeline forgotten")
	}
}

// An error that names a duration, a time or a request ID that changes on
// every run is still the same failure: told once an hour, and the
// failures between still update the counts (review 1, M2 and L1).
func TestVaryingFailureThrottled(t *testing.T) {
	src := "version: 1\nid: p\ntrigger: {schedule: \"* * * * *\"}\nsteps:\n  - {id: e, use: test.echo, with: {value: 1, fail: true, vary: true}}\n"
	e := newSchedEnv(t, utc(2026, 9, 27, 7, 59), src)
	e.toEach(utc(2026, 9, 27, 8, 10)) // 11 failures
	e.settled()
	as := e.alerts.all()
	if len(as) != 2 || as[0].Error == as[1].Error || !as[1].Flagged() {
		t.Fatalf("alerts %+v, want the first failure and the flag", as)
	}
	if n := len(e.notifications()); n != 2 {
		t.Errorf("%d notification entries, want 2", n)
	}
	qs := e.alerts.quiets()
	if len(qs) != 9 || qs[len(qs)-1].Failures != 11 || qs[len(qs)-1].Notification.ID != "" {
		t.Errorf("%d quiet alerts, last %+v; want 9, the last at 11 failures without an entry", len(qs), qs[len(qs)-1])
	}
}

// After a restart, the failure told last is read back from the current
// streak's newest failure notification: the same failure within the hour
// isn't told again, and the repeats since are counted from the run log
// (review 1, L9; review 2, L5).
func TestAlertThrottleAfterRestart(t *testing.T) {
	e := newSchedEnv(t, utc(2026, 9, 27, 7, 59), failing(1, true))
	e.toEach(utc(2026, 9, 27, 8, 0))
	e.settled()
	if n := len(e.alerts.all()); n != 1 {
		t.Fatalf("%d alerts, want 1", n)
	}
	restart := func() {
		e.r.mu.Lock()
		clear(e.r.alerted) // what a new runner knows
		e.r.mu.Unlock()
	}
	restart()
	e.toEach(utc(2026, 9, 27, 8, 1))
	e.settled()
	if as := e.alerts.all(); len(as) != 1 {
		t.Fatalf("told again after a restart: %+v", as[len(as)-1])
	}
	// An hour after it was told, it is told again.
	restart()
	setNow(e.clock, utc(2026, 9, 27, 9, 0))
	e.toEach(utc(2026, 9, 27, 9, 1))
	e.settled()
	// It says how many times it happened since, counted from the run
	// log, though the runner that counted them is gone.
	if as := e.alerts.all(); len(as) < 2 || !as[len(as)-1].Since.Truncate(time.Minute).Equal(utc(2026, 9, 27, 8, 0)) || as[len(as)-1].Repeats < 1 {
		t.Errorf("an hour on: alerts %+v", as)
	}
}
