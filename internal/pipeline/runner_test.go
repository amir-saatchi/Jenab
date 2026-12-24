package pipeline

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/store"
)

// Steps run in order, later ones read earlier outputs and the inputs, and
// the run log has the run with its revision, trigger, schema version and
// source, and each step with its preview (SPEC 6.3, 6.6).
func TestStepsRunInOrder(t *testing.T) {
	e := newEnv(t, opts{})
	e.save(`version: 1
id: daily
trigger: {manual: true}
inputs:
  coin: {type: string, default: BTC}
  since: {type: date, default: today-7d}
steps:
  - id: a
    use: test.echo
    with: {value: "${{ inputs.coin }}"}
  - id: b
    use: test.echo
    with: {value: "${{ steps.a.value }} since ${{ inputs.since }}"}
`)
	rid, err := e.r.Start(e.ctx, Request{Project: e.pid, Pipeline: "daily", Trigger: TriggerManual, Source: id.SourceOf("message", "m1")})
	if err != nil {
		t.Fatal(err)
	}
	row, steps := e.wait(rid)
	if row.Status != store.RunSuccess || row.Error != "" || row.Pipeline != "daily" || row.Revision != 1 || row.Trigger != "manual" ||
		row.StartedBy != "message:m1" || row.SchemaVersion != 0 || row.FinishedAt.IsZero() {
		t.Fatalf("run %+v", row)
	}
	if row.Inputs != `{"coin":"BTC","since":"2026-09-20"}` {
		t.Errorf("inputs %s", row.Inputs)
	}
	if stepStatuses(steps) != "a:success b:success" || steps[0].Seq != 1 || steps[1].Seq != 2 || steps[1].Attempts != 1 {
		t.Fatalf("steps %+v", steps)
	}
	if steps[1].Preview != `{"value":"BTC since 2026-09-20"}` {
		t.Errorf("preview %s", steps[1].Preview)
	}
	if st, err := e.r.Status(e.ctx, e.pid, rid); err != nil || st.State != "success" || !st.Done() {
		t.Errorf("status %+v, %v", st, err)
	}
	// The Publisher saw it queued, running and ended.
	e.events.mu.Lock()
	var states []string
	for _, s := range e.events.st {
		if len(states) == 0 || states[len(states)-1] != s.State {
			states = append(states, s.State)
		}
	}
	e.events.mu.Unlock()
	if strings.Join(states, ",") != "queued,running,success" {
		t.Errorf("published %v", states)
	}
}

// A step whose if is false is skipped and has no outputs; ?? reads past
// it (6.3, 6.4).
func TestIfSkips(t *testing.T) {
	e := newEnv(t, opts{})
	e.save(`version: 1
id: p
trigger: {manual: true}
inputs:
  go: {type: boolean, default: false}
steps:
  - id: a
    use: test.echo
    if: "${{ inputs.go }}"
    with: {value: yes}
  - id: b
    use: test.echo
    with: {value: "${{ steps.a.value ?? 'none' }}"}
`)
	row, steps := e.wait(e.start("p", TriggerManual, nil))
	if row.Status != store.RunSuccess || stepStatuses(steps) != "a:skipped b:success" || steps[1].Preview != `{"value":"none"}` {
		t.Fatalf("run %+v steps %+v", row, steps)
	}
	row, steps = e.wait(e.start("p", TriggerManual, map[string]any{"go": true}))
	if row.Status != store.RunSuccess || stepStatuses(steps) != "a:success b:success" || steps[1].Preview != `{"value":"yes"}` {
		t.Fatalf("run %+v steps %+v", row, steps)
	}
}

// for_each runs the step once per item, if checked per item; the output is
// each, in item order, and count (6.3).
func TestForEach(t *testing.T) {
	e := newEnv(t, opts{})
	e.save(`version: 1
id: p
trigger: {manual: true}
steps:
  - id: coins
    use: test.echo
    for_each: "${{ ['btc', 'eth', 'sol'] }}"
    if: "${{ item != 'eth' }}"
    with: {value: "${{ upper(item) }}"}
  - id: sum
    use: test.echo
    with: {value: "${{ steps.coins.count }}: ${{ steps.coins.each[1].item }}=${{ steps.coins.each[1].value }}"}
`)
	row, steps := e.wait(e.start("p", TriggerManual, nil))
	if row.Status != store.RunSuccess || len(steps) != 2 {
		t.Fatalf("run %+v steps %+v", row, steps)
	}
	if want := `{"count":2,"each":[{"item":"btc","value":"BTC"},{"item":"sol","value":"SOL"}]}`; steps[0].Preview != want {
		t.Errorf("each %s, want %s", steps[0].Preview, want)
	}
	if steps[0].Items == nil || *steps[0].Items != 2 || steps[0].Attempts != 2 {
		t.Errorf("items %v, attempts %d", steps[0].Items, steps[0].Attempts)
	}
	if steps[1].Preview != `{"value":"2: sol=SOL"}` {
		t.Errorf("sum %s", steps[1].Preview)
	}
}

// A failing try is retried after the backoff, which doubles; the waits run
// on the clock (6.3).
func TestRetryBackoff(t *testing.T) {
	e := newEnv(t, opts{})
	e.save(`version: 1
id: p
trigger: {manual: true}
steps:
  - id: f
    use: test.flaky
    with: {key: a, fails: 2}
    retry: {max: 3, backoff: 10s}
`)
	rid := e.start("p", TriggerManual, nil)
	tries := func() int {
		e.steps.mu.Lock()
		defer e.steps.mu.Unlock()
		return e.steps.tries["a"]
	}
	e.clock.WaitTimer(t, 10*time.Second) // the first backoff
	if tries() != 1 {
		t.Fatalf("tries %d before the first backoff", tries())
	}
	e.clock.Advance(9 * time.Second)
	if tries() != 1 {
		t.Fatal("retried before the backoff")
	}
	e.clock.Advance(time.Second)
	e.clock.WaitTimer(t, 20*time.Second) // the second, doubled
	if tries() != 2 {
		t.Fatalf("tries %d after the first backoff", tries())
	}
	e.clock.Advance(19 * time.Second)
	if tries() != 2 {
		t.Fatal("the second backoff didn't double")
	}
	e.clock.Advance(time.Second)
	row, steps := e.wait(rid)
	if row.Status != store.RunSuccess || steps[0].Attempts != 3 || steps[0].Preview != `{"tries":3}` {
		t.Fatalf("run %+v steps %+v", row, steps)
	}

	// Out of retries, the step fails with its last error.
	e.save(`version: 1
id: q
trigger: {manual: true}
steps:
  - id: f
    use: test.flaky
    with: {key: b, fails: 5}
    retry: {max: 1, backoff: 1s}
`)
	rid = e.start("q", TriggerManual, nil)
	e.clock.WaitTimer(t, time.Second)
	e.clock.Advance(time.Second)
	row, steps = e.wait(rid)
	if row.Status != store.RunFailed || steps[0].Attempts != 2 || steps[0].Error != "try 2 failed" || row.Error != "step f failed: try 2 failed" {
		t.Fatalf("run %+v steps %+v", row, steps)
	}

	// A permanent error isn't retried.
	e.save(`version: 1
id: r
trigger: {manual: true}
steps:
  - id: f
    use: test.fail
    with: {message: bad input}
    retry: {max: 3}
`)
	row, steps = e.wait(e.start("r", TriggerManual, nil))
	if row.Status != store.RunFailed || steps[0].Attempts != 1 || steps[0].Error != "bad input" {
		t.Fatalf("run %+v steps %+v", row, steps)
	}
}

// A step that runs past its timeout (default 60 s) fails; a held step
// clock doesn't run (6.3, 7.5).
func TestStepTimeout(t *testing.T) {
	e := newEnv(t, opts{})
	e.save(`version: 1
id: p
trigger: {manual: true}
steps:
  - id: slow
    use: test.wait
    with: {gate: slow}
  - id: after
    use: test.echo
    with: {value: 1}
`)
	rid := e.start("p", TriggerManual, nil)
	e.entered("slow")
	e.clock.WaitTimers(t, 2) // the run's 5 m and the step's 60 s
	e.clock.Advance(59 * time.Second)
	if st, _ := e.r.Status(e.ctx, e.pid, rid); st.Done() {
		t.Fatal("timed out before 60 s")
	}
	e.clock.Advance(time.Second)
	row, steps := e.wait(rid)
	if row.Status != store.RunFailed || stepStatuses(steps) != "slow:failed" ||
		steps[0].Error != "the step took longer than its timeout (1m0s)" || row.Error != "step slow failed: the step took longer than its timeout (1m0s)" {
		t.Fatalf("run %+v steps %+v", row, steps)
	}

	// Held, the clock stops.
	e.save(`version: 1
id: q
trigger: {manual: true}
steps:
  - id: held
    use: test.hold
    timeout: 5s
    with: {gate: held}
`)
	rid = e.start("q", TriggerManual, nil)
	e.entered("held")
	e.clock.Advance(4 * time.Minute) // under the run's 5 m
	if st, _ := e.r.Status(e.ctx, e.pid, rid); st.Done() {
		t.Fatalf("a held step timed out: %+v", st)
	}
	e.steps.gate("held").open()
	if row, _ := e.wait(rid); row.Status != store.RunSuccess {
		t.Fatalf("run %+v", row)
	}
}

// The run's timeout (default 5 m) ends the run as failed, with the step
// that ran recorded (6.1).
func TestRunTimeout(t *testing.T) {
	e := newEnv(t, opts{})
	e.save(`version: 1
id: p
trigger: {manual: true}
timeout: 90s
steps:
  - id: a
    use: test.echo
    with: {value: 1}
  - id: slow
    use: test.wait
    timeout: 10m
    with: {gate: slow}
  - id: never
    use: test.echo
    with: {value: 2}
`)
	rid := e.start("p", TriggerManual, nil)
	e.entered("slow")
	e.clock.WaitTimers(t, 2)
	e.clock.Advance(90 * time.Second)
	row, steps := e.wait(rid)
	if row.Status != store.RunFailed || row.Error != "the run took longer than its timeout (1m30s)" ||
		stepStatuses(steps) != "a:success slow:failed" || steps[1].Error != row.Error {
		t.Fatalf("run %+v steps %+v", row, steps)
	}
}

// continue_on_error and on_error: continue make a failed step partial;
// without them the run stops failed (6.1, 6.2, 6.3).
func TestOnError(t *testing.T) {
	e := newEnv(t, opts{})
	e.save(`version: 1
id: coe
trigger: {manual: true}
steps:
  - id: bad
    use: test.flaky
    with: {key: coe, fails: 9}
    continue_on_error: true
  - id: good
    use: test.echo
    with: {value: "${{ steps.bad.tries ?? 'went on' }}"}
`)
	row, steps := e.wait(e.start("coe", TriggerManual, nil))
	if row.Status != store.RunPartial || row.Error != "step bad failed" || stepStatuses(steps) != "bad:failed good:success" || steps[1].Preview != `{"value":"went on"}` {
		t.Fatalf("run %+v steps %+v", row, steps)
	}

	e.save(`version: 1
id: cont
trigger: {manual: true}
on_error: continue
steps:
  - {id: x, use: test.fail, with: {message: one}}
  - {id: y, use: test.fail, with: {message: two}}
  - {id: z, use: test.echo, with: {value: 1}}
`)
	row, steps = e.wait(e.start("cont", TriggerManual, nil))
	if row.Status != store.RunPartial || row.Error != "steps x, y failed" || stepStatuses(steps) != "x:failed y:failed z:success" {
		t.Fatalf("run %+v steps %+v", row, steps)
	}

	e.save(`version: 1
id: stop
trigger: {manual: true}
steps:
  - {id: x, use: test.fail, with: {message: one}}
  - {id: z, use: test.echo, with: {value: 1}}
`)
	row, steps = e.wait(e.start("stop", TriggerManual, nil))
	if row.Status != store.RunFailed || row.Error != "step x failed: one" || stepStatuses(steps) != "x:failed" {
		t.Fatalf("run %+v steps %+v", row, steps)
	}
}

const waitPipeline = `version: 1
id: %s
trigger: {manual: true, schedule: "0 8 * * *"}
steps:
  - id: w
    use: test.wait
    timeout: 10m
    with: {gate: %s}
`

func waiting(pid, g string) string { return fmt.Sprintf(waitPipeline, pid, g) }

// One run per pipeline: a scheduled or catch-up run while one runs is
// recorded as skipped; a manual or form run is refused with "already
// running since" and not queued (6.2). Another pipeline runs alongside.
func TestOneRunPerPipeline(t *testing.T) {
	e := newEnv(t, opts{})
	e.save(waiting("p", "p"))
	e.save(waiting("other", "other"))
	first := e.start("p", TriggerManual, nil)
	e.entered("p")

	_, err := e.r.Start(e.ctx, Request{Project: e.pid, Pipeline: "p", Trigger: TriggerManual})
	var re *RunningError
	if !errors.As(err, &re) || re.Run != first || !re.Since.Equal(e.clock.Now()) || re.Pipeline != "p" {
		t.Fatalf("second manual run: %v", err)
	}
	if _, err := e.r.Start(e.ctx, Request{Project: e.pid, Pipeline: "p", Trigger: TriggerForm}); !errors.As(err, &re) {
		t.Fatalf("form run: %v", err)
	}
	for _, trig := range []Trigger{TriggerSchedule, TriggerCatchUp} {
		skipped := e.start("p", trig, nil)
		row, err := e.proj.DB.Run(e.ctx, skipped)
		if err != nil || row.Status != store.RunSkipped || row.Trigger != string(trig) || row.StartedBy != id.SourceApp ||
			row.Error != "skipped before the run started: the run from 2026-09-27T08:00:00Z was still running" {
			t.Fatalf("%s run: %+v, %v", trig, row, err)
		}
	}
	other := e.start("other", TriggerManual, nil)
	e.entered("other")
	if got, ok := e.r.Running(e.pid, "p"); !ok || got != first {
		t.Errorf("running %v %v", got, ok)
	}
	// The bottom bar's list: both runs, the older first.
	if act := e.r.Active(); len(act) != 2 || act[0].Run != first || act[1].Run != other || act[0].State != string(store.RunRunning) ||
		act[0].StartedAt.IsZero() {
		t.Errorf("active %+v", act)
	}
	e.steps.gate("p").open()
	e.steps.gate("other").open()
	for _, rid := range []id.Run{first, other} {
		if row, _ := e.wait(rid); row.Status != store.RunSuccess {
			t.Errorf("run %+v", row)
		}
	}
	if act := e.r.Active(); len(act) != 0 {
		t.Errorf("active after the runs ended: %+v", act)
	}
	// Once it ended, the pipeline runs again.
	if row, _ := e.wait(e.start("p", TriggerManual, nil)); row.Status != store.RunSuccess {
		t.Errorf("run after %+v", row)
	}
}

// max_parallel_runs: runs wait first come, first served; a run that waits
// longer than its timeout is skipped (6.2, 7.6).
func TestQueue(t *testing.T) {
	e := newEnv(t, opts{maxParallel: 1})
	for _, p := range []string{"a", "b", "c"} {
		e.save(waiting(p, "q"))
	}
	e.save(`version: 1
id: d
trigger: {manual: true}
timeout: 1m
steps:
  - {id: x, use: test.echo, with: {value: 1}}
`)
	a := e.start("a", TriggerManual, nil)
	e.entered("q")
	e.clock.WaitTimers(t, 2) // a's run and step
	// A run joins the queue in its own goroutine, after its queue timeout
	// is set: the next one starts once this one waits, so the order is known.
	queued := func(p string) id.Run {
		n := e.r.Slots().Waiting
		rid := e.start(p, TriggerManual, nil)
		waitFor(t, func() bool { return e.r.Slots().Waiting == n+1 })
		return rid
	}
	b, c, d := queued("b"), queued("c"), queued("d")
	e.clock.WaitTimers(t, 5) // and b's, c's and d's queue timeouts
	if st := e.r.Slots(); st.InUse != 1 || st.Waiting != 3 {
		t.Fatalf("slots %+v", st)
	}
	if st, _ := e.r.Status(e.ctx, e.pid, b); st.State != "queued" {
		t.Fatalf("b %+v", st)
	}
	// A queued run counts as the pipeline's run.
	if _, err := e.r.Start(e.ctx, Request{Project: e.pid, Pipeline: "b", Trigger: TriggerManual}); err == nil {
		t.Fatal("a second run of a queued pipeline started")
	}
	e.clock.Advance(time.Minute)
	row, _ := e.wait(d)
	if row.Status != store.RunSkipped || row.Error != "skipped before the run started: it waited longer than its timeout (1m0s) for a free run slot, and at most 1 runs run at once (scheduler.max_parallel_runs)" {
		t.Fatalf("d %+v", row)
	}
	// a ends: b takes the slot before c.
	e.steps.gate("q").open()
	if got := e.entered("q") + "," + e.entered("q"); got != "b,c" {
		t.Errorf("took the slot in the order %s, want b,c", got)
	}
	for _, rid := range []id.Run{a, b, c} {
		if row, _ := e.wait(rid); row.Status != store.RunSuccess {
			t.Errorf("run %+v", row)
		}
	}
}
