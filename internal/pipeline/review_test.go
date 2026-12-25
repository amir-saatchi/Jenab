package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/store"
)

// A step that ignores its context can't hold the run: past the grace the
// runner gives up on it, the step fails (its timeout) or the run ends (a
// stop, the shutdown), the slot and the one-run lock are free, and what
// the step writes afterwards is refused.
func TestStepIgnoringContext(t *testing.T) {
	const src = `version: 1
id: p
trigger: {manual: true}
steps:
  - {id: s, use: test.stuck, timeout: 30s, with: {gate: s}}
  - {id: after, use: test.echo, with: {value: x}}
`
	late := func(e *env) {
		t.Helper()
		e.steps.gate("s").open()
		select {
		case err := <-e.steps.late:
			if !errors.Is(err, errGivenUp) {
				t.Errorf("the late write: %v", err)
			}
		case <-time.After(20 * time.Second):
			t.Fatal("the stuck step never wrote")
		}
		if n := queryOne[int](e, `SELECT count(*) FROM t WHERE k = 'late'`); n != 0 {
			t.Errorf("the late write is in the table")
		}
	}

	t.Run("timeout", func(t *testing.T) {
		e := newEnv(t, opts{})
		e.save(src)
		rid := e.start("p", TriggerManual, nil)
		e.entered("s")
		e.clock.Advance(30 * time.Second) // the step's timeout; the step goes on
		e.clock.WaitTimer(t, abandonGrace)
		e.clock.Advance(abandonGrace)
		row, steps := e.wait(rid)
		if row.Status != store.RunFailed || stepStatuses(steps) != "s:failed" ||
			steps[0].Error != "the step took longer than its timeout (30s) and didn't stop when asked, so it was given up" || steps[0].Attempts != 1 {
			t.Fatalf("run %+v steps %+v", row, steps)
		}
		if _, ok := e.r.Running(e.pid, "p"); ok || e.r.Slots().InUse != 0 {
			t.Errorf("the run still holds its lock or its slot: %+v", e.r.Slots())
		}
		if !strings.Contains(e.logs.String(), "given up on it") || e.r.Abandoned() != 1 {
			t.Errorf("no log line, or abandoned %d", e.r.Abandoned())
		}
		late(e)
		deadline := time.Now().Add(20 * time.Second)
		for e.r.Abandoned() != 0 && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond) // the given-up goroutine's watcher, not the clock
		}
		if e.r.Abandoned() != 0 {
			t.Errorf("abandoned %d after the step returned", e.r.Abandoned())
		}
	})

	t.Run("stop", func(t *testing.T) {
		e := newEnv(t, opts{})
		e.save(src)
		rid := e.start("p", TriggerManual, nil)
		e.entered("s")
		e.r.Stop(e.pid, rid)
		e.clock.WaitTimer(t, abandonGrace)
		e.clock.Advance(abandonGrace)
		row, steps := e.wait(rid)
		if row.Status != store.RunFailed || row.Error != "stopped by the user" || stepStatuses(steps) != "s:failed" {
			t.Fatalf("run %+v steps %+v", row, steps)
		}
		late(e)
	})

	t.Run("shutdown", func(t *testing.T) {
		e := newEnv(t, opts{})
		e.save(src)
		rid := e.start("p", TriggerManual, nil)
		e.entered("s")
		e.r.Refuse()
		e.cancel()
		e.clock.WaitTimer(t, abandonGrace)
		e.clock.Advance(abandonGrace)
		ctx, cancel := context.WithTimeout(e.ctx, 20*time.Second)
		defer cancel()
		if err := e.r.Wait(ctx); err != nil {
			t.Fatal(err)
		}
		row, _ := e.proj.DB.Run(e.ctx, rid)
		if row.Status != store.RunInterrupted {
			t.Fatalf("run %+v", row)
		}
		late(e)
	})
}

// A stop, the run's timeout or the shutdown that comes after the last
// step finished leaves the run a success: nothing was cut short. So does
// one after a for_each's last item.
func TestEndAfterLastStep(t *testing.T) {
	const last = `version: 1
id: p
trigger: {manual: true}
timeout: 1m
steps:
  - {id: a, use: test.echo, with: {value: x}}
  - {id: b, use: test.finish, with: {wait: true, gate: f}}
`
	const each = `version: 1
id: p
trigger: {manual: true}
timeout: 1m
steps:
  - id: b
    use: test.finish
    for_each: "${{ [1, 2] }}"
    with: {wait: "${{ item == 2 }}", gate: f}
`
	causes := map[string]func(e *env, rid id.Run){
		"stop":    func(e *env, rid id.Run) { e.r.Stop(e.pid, rid) },
		"timeout": func(e *env, rid id.Run) { e.clock.Advance(time.Minute) },
		"shutdown": func(e *env, rid id.Run) {
			e.r.Refuse()
			e.cancel()
		},
	}
	for _, src := range []string{last, each} {
		for name, cause := range causes {
			t.Run(name, func(t *testing.T) {
				e := newEnv(t, opts{})
				e.save(src)
				rid := e.start("p", TriggerManual, nil)
				e.entered("f")
				cause(e, rid)
				ctx, cancel := context.WithTimeout(e.ctx, 20*time.Second)
				defer cancel()
				if err := e.r.Wait(ctx); err != nil {
					t.Fatal(err)
				}
				row, _ := e.proj.DB.Run(e.ctx, rid)
				ss, _ := e.proj.DB.RunSteps(e.ctx, rid)
				if row.Status != store.RunSuccess || row.Error != "" || ss[len(ss)-1].Status != store.RunSuccess {
					t.Fatalf("run %+v steps %+v", row, ss)
				}
				if src == each && (ss[0].Items == nil || *ss[0].Items != 2) {
					t.Errorf("items %v", ss[0].Items)
				}
			})
		}
	}
}

// A for_each fails on its first failing item: the items after it don't
// run, and the step keeps each and count for the items before it, which a
// later step reads when the step continues on error.
func TestForEachItemFails(t *testing.T) {
	const src = `version: 1
id: p
trigger: {manual: true}
steps:
  - id: each
    use: test.echo
    for_each: "${{ [1, 2, 3] }}"
    with: {value: "${{ item }}", fail: "${{ item == 2 }}"}
  - {id: after, use: test.echo, with: {value: "${{ steps.each.count }}"}}
`
	e := newEnv(t, opts{})
	e.save(src)
	row, steps := e.wait(e.start("p", TriggerManual, nil))
	if row.Status != store.RunFailed || row.Error != "step each failed: item 2: bad value 2" || stepStatuses(steps) != "each:failed" {
		t.Fatalf("run %+v steps %+v", row, steps)
	}
	if s := steps[0]; s.Error != "item 2: bad value 2" || s.Items == nil || *s.Items != 1 || s.Preview != `{"count":1,"each":[{"item":1,"value":1}]}` {
		t.Errorf("step %+v", s)
	}

	e.save(strings.Replace(strings.Replace(src, "id: p", "id: q", 1), "    use: test.echo\n    for_each", "    use: test.echo\n    continue_on_error: true\n    for_each", 1))
	row, steps = e.wait(e.start("q", TriggerManual, nil))
	if row.Status != store.RunPartial || stepStatuses(steps) != "each:failed after:success" || steps[1].Preview != `{"value":1}` {
		t.Fatalf("run %+v steps %+v", row, steps)
	}
}

// The items of a for_each keep only so much output together; past it the
// step fails and keeps the items before.
func TestForEachOutputLimit(t *testing.T) {
	old := maxEachSize
	maxEachSize = 100 << 10
	defer func() { maxEachSize = old }()
	e := newEnv(t, opts{})
	e.save(`version: 1
id: p
trigger: {manual: true}
steps:
  - id: each
    use: test.echo
    for_each: "${{ [1, 2, 3, 4] }}"
    with: {value: "` + strings.Repeat("x", 40<<10) + `"}
`)
	row, steps := e.wait(e.start("p", TriggerManual, nil))
	if row.Status != store.RunFailed || !strings.Contains(row.Error, "item 3: the outputs of the items so far are over") ||
		len(steps) != 1 || steps[0].Items == nil || *steps[0].Items != 2 {
		t.Errorf("run %s, steps %+v", row.Error, steps)
	}
}

// The first retry's wait is capped too: a backoff of 2h waits an hour.
func TestBackoffCap(t *testing.T) {
	e := newEnv(t, opts{})
	e.save(`version: 1
id: p
trigger: {manual: true}
timeout: 3h
steps:
  - id: f
    use: test.flaky
    timeout: 10m
    with: {key: b, fails: 1}
    retry: {max: 1, backoff: 2h}
`)
	rid := e.start("p", TriggerManual, nil)
	e.clock.WaitTimer(t, time.Hour)
	e.clock.Advance(time.Hour)
	if row, steps := e.wait(rid); row.Status != store.RunSuccess || steps[0].Attempts != 2 {
		t.Fatalf("run %+v steps %+v", row, steps)
	}
}

// The schema is checked before each try of a write step: a migration
// during the backoff that breaks the step fails the retry with
// schema_changed, before it writes.
func TestSchemaChangedDuringBackoff(t *testing.T) {
	e := newEnv(t, opts{})
	src := strings.Replace(strings.Replace(insertPipeline, "id: ins", "id: bk", 1),
		"    use: db.insert\n", "    use: db.insert\n    retry: {max: 2, backoff: 10s}\n", 1)
	src = strings.Replace(src, "    use: test.wait\n    timeout: 10m\n    with: {gate: ins}\n", "    use: test.echo\n    with: {value: x}\n", 1)
	e.save(src)
	e.steps.first["bk"] = "fail"
	rid := e.start("bk", TriggerManual, nil)
	e.clock.WaitTimer(t, 10*time.Second) // the first try failed
	updated, _ := json.Marshal(strings.Replace(src, `v: "1"`, `w: "1"`, 1))
	if _, err := e.proj.DB.Migrate(e.ctx, id.SourceUser, migration(`{"op": "rename_column", "table": "t", "from": "v", "to": "w"}`,
		store.DependentUpdate{Kind: "pipeline", ID: "bk", Config: updated}), store.MigrateOptions{}); err != nil {
		t.Fatal(err)
	}
	e.clock.Advance(10 * time.Second)
	row, steps := e.wait(rid)
	if row.Status != store.RunFailed || stepStatuses(steps) != "w:success put:failed" || steps[1].Attempts != 1 ||
		!strings.HasPrefix(steps[1].Error, "schema_changed:") {
		t.Fatalf("run %+v steps %+v", row, steps)
	}
	if n := queryOne[int](e, `SELECT count(*) FROM t`); n != 0 {
		t.Errorf("rows %d", n)
	}
}

// A migration that lands between a write step's check and its write fails
// that write in its own transaction; still valid, the step tries again
// without using a retry, and writes once.
func TestSchemaMovedBeforeWrite(t *testing.T) {
	e := newEnv(t, opts{})
	src := strings.Replace(strings.Replace(insertPipeline, "id: ins", "id: mv", 1),
		"    use: test.wait\n    timeout: 10m\n    with: {gate: ins}\n", "    use: test.echo\n    with: {value: x}\n", 1)
	e.save(src)
	e.steps.first["mv"] = "gate"
	rid := e.start("mv", TriggerManual, nil)
	e.entered("mv") // checked, about to write
	if _, err := e.proj.DB.Migrate(e.ctx, id.SourceUser, migration(`{"op": "add_column", "table": "t", "column": {"name": "note", "type": "TEXT"}}`), store.MigrateOptions{}); err != nil {
		t.Fatal(err)
	}
	e.steps.gate("mv").open()
	row, steps := e.wait(rid)
	if row.Status != store.RunSuccess || stepStatuses(steps) != "w:success put:success" || steps[1].Attempts != 2 {
		t.Fatalf("run %+v steps %+v", row, steps)
	}
	if n := queryOne[int](e, `SELECT count(*) FROM t`); n != 1 {
		t.Errorf("rows %d", n)
	}
	if !strings.Contains(e.logs.String(), "a migration landed before a step's write") {
		t.Error("no log line")
	}
}

// A secret with characters JSON escapes is redacted in the inputs, the
// previews (values and a step's own) and the errors.
func TestSecretsJSONEscaped(t *testing.T) {
	e := newEnv(t, opts{})
	e.save(`version: 1
id: p
trigger: {manual: true}
inputs:
  pw: {type: string}
steps:
  - {id: v, use: test.echo, with: {value: "${{ inputs.pw }}"}}
  - {id: own, use: test.preview, with: {n: "${{ inputs.pw }}"}}
  - {id: bad, use: test.echo, with: {value: "${{ inputs.pw }}", fail: true}}
`)
	row, steps := e.wait(e.start("p", TriggerManual, map[string]any{"pw": "x " + testSecret2 + " y"}))
	if row.Inputs != `{"pw":"x [secret:pw] y"}` || steps[0].Preview != `{"value":"x [secret:pw] y"}` ||
		steps[1].Preview != "n=x [secret:pw] y" || steps[2].Error != "bad value x [secret:pw] y" {
		t.Fatalf("run %+v steps %+v", row, steps)
	}
	all := queryOne[string](e, `SELECT (SELECT group_concat(coalesce(inputs, '') || coalesce(error, ''), '') FROM _jenab_runs) ||
		(SELECT group_concat(coalesce(error, '') || coalesce(preview, ''), '') FROM _jenab_run_steps)`)
	for _, part := range []string{"p&ss", `p\u0026ss`, `w\\rd`, `w\rd`, "rd<", `rd\u003c`} {
		if strings.Contains(all, part) {
			t.Errorf("the run log holds %q: %s", part, all)
		}
	}
}

// A for_each's preview is bounded however many and large its items are,
// and keeps the items' own previews.
func TestForEachPreview(t *testing.T) {
	e := newEnv(t, opts{})
	e.save(`version: 1
id: p
trigger: {manual: true}
steps:
  - {id: list, use: test.list, with: {n: 2000}}
  - id: big
    use: test.big
    for_each: "${{ steps.list.items }}"
  - id: own
    use: test.preview
    for_each: "${{ [1, 2, 3] }}"
    with: {n: "${{ item }}"}
`)
	row, steps := e.wait(e.start("p", TriggerManual, nil))
	if row.Status != store.RunSuccess || *steps[1].Items != 2000 || len(steps[1].Preview) > PreviewMax ||
		!strings.HasSuffix(steps[1].Preview, cutMark) || steps[2].Preview != "n=1\nn=2\nn=3" {
		t.Fatalf("run %+v steps %+v", row, steps)
	}
}

// A panic before the run's row is written still leaves one, failed.
func TestPanicBeforeRow(t *testing.T) {
	var armed atomic.Bool
	e := newEnv(t, opts{validator: func() {
		if armed.Load() {
			panic("boom")
		}
	}})
	e.save("version: 1\nid: p\ntrigger: {manual: true}\nsteps:\n  - {id: a, use: test.echo, with: {value: x}}\n")
	armed.Store(true)
	row, steps := e.wait(e.start("p", TriggerManual, nil))
	if row.Status != store.RunFailed || row.Error != "the runner failed: boom" || len(steps) != 0 {
		t.Fatalf("run %+v steps %+v", row, steps)
	}
}

// A stop while the run is checked at its start ends it failed, before
// any step runs.
func TestStopWhileChecked(t *testing.T) {
	entered, release := make(chan struct{}, 1), make(chan struct{})
	var armed atomic.Bool
	e := newEnv(t, opts{validator: func() {
		if armed.Load() {
			entered <- struct{}{}
			<-release
		}
	}})
	e.save("version: 1\nid: p\ntrigger: {manual: true}\nsteps:\n  - {id: a, use: test.echo, with: {value: x}}\n")
	armed.Store(true)
	rid := e.start("p", TriggerManual, nil)
	<-entered
	e.r.Stop(e.pid, rid)
	close(release)
	row, steps := e.wait(rid)
	if row.Status != store.RunFailed || row.Error != "stopped by the user" || len(steps) != 0 {
		t.Fatalf("run %+v steps %+v", row, steps)
	}
}

// A manual start racing a scheduled one: exactly one runs; the other is
// refused (manual) or recorded skipped (scheduled).
func TestManualRacesScheduled(t *testing.T) {
	e := newEnv(t, opts{})
	e.save("version: 1\nid: p\ntrigger: {manual: true}\nsteps:\n  - {id: w, use: test.wait, timeout: 10m, with: {gate: race}}\n")
	for range 10 {
		e.steps.reset("race")
		var wg sync.WaitGroup
		var mid, sid id.Run
		var merr, serr error
		wg.Go(func() {
			mid, merr = e.r.Start(e.ctx, Request{Project: e.pid, Pipeline: "p", Trigger: TriggerManual})
		})
		wg.Go(func() {
			sid, serr = e.r.Start(e.ctx, Request{Project: e.pid, Pipeline: "p", Trigger: TriggerSchedule})
		})
		wg.Wait()
		running, ok := e.r.Running(e.pid, "p")
		var re *RunningError
		switch {
		case !ok || serr != nil:
			t.Fatalf("running %v, manual %v, scheduled %v", ok, merr, serr)
		case merr == nil && running == mid:
			if row, err := e.proj.DB.Run(e.ctx, sid); err != nil || row.Status != store.RunSkipped {
				t.Fatalf("the scheduled one: %+v, %v", row, err)
			}
		case errors.As(merr, &re) && running == sid && re.Run == sid:
		default:
			t.Fatalf("running %s, manual %s %v, scheduled %s", running, mid, merr, sid)
		}
		e.entered("race")
		e.steps.gate("race").open()
		if row, _ := e.wait(running); row.Status != store.RunSuccess {
			t.Fatalf("run %+v", row)
		}
	}
}

// A project closed under a live run ends the run interrupted; opened
// again in the same process, the run reads interrupted and nothing fails
// on the old run's late writes.
func TestProjectClosedUnderRun(t *testing.T) {
	e := newEnv(t, opts{})
	e.save("version: 1\nid: p\ntrigger: {manual: true}\nsteps:\n  - {id: w, use: test.wait, timeout: 10m, with: {gate: fc}}\n  - {id: b, use: test.echo, with: {value: x}}\n")
	rid := e.start("p", TriggerManual, nil)
	e.entered("fc")
	if err := e.pm.CloseAll(e.ctx); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(e.ctx, 20*time.Second)
	defer cancel()
	if err := e.r.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	pm := project.NewManager(project.Deps{Paths: testPaths(e.root), Registry: e.reg})
	p, err := pm.Open(e.ctx, e.pid)
	if err != nil {
		t.Fatal(err)
	}
	defer pm.CloseAll(e.ctx)
	defer p.Release()
	row, err := p.DB.Run(e.ctx, rid)
	if err != nil || row.Status != store.RunInterrupted {
		t.Fatalf("run %+v, %v", row, err)
	}
	if ss, _ := p.DB.RunSteps(e.ctx, rid); len(ss) > 1 {
		t.Errorf("steps %+v", ss)
	}
}

// The end of a run a chat started is told once, when its status says it
// ended, however it ended. A scheduled run's and the user's own aren't,
// nor one the closing project stopped: its chat looks at the next open
// (SPEC 8.3, P4-09).
func TestEndedTellsChats(t *testing.T) {
	e := newEnv(t, opts{})
	e.save("version: 1\nid: ok\ntrigger: {manual: true}\nsteps:\n  - {id: a, use: test.echo, with: {value: x}}\n")
	e.save("version: 1\nid: bad\ntrigger: {manual: true}\nsteps:\n  - {id: a, use: test.fail, with: {}}\n")
	e.save("version: 1\nid: p\ntrigger: {manual: true}\nsteps:\n  - {id: w, use: test.wait, timeout: 10m, with: {gate: g}}\n")
	chat := func(pl string) id.Run {
		t.Helper()
		rid, err := e.r.Start(e.ctx, Request{Project: e.pid, Pipeline: pl, Trigger: TriggerManual, Source: id.SourceOf("message", "m1")})
		if err != nil {
			t.Fatal(err)
		}
		return rid
	}
	told := func(want id.Run, state store.RunStatus) {
		t.Helper()
		select {
		case rid := <-e.ended:
			if st, err := e.r.Status(e.ctx, e.pid, rid); rid != want || err != nil || !st.Done() || st.State != string(state) {
				t.Errorf("told %s, %+v, %v; want %s, %s", rid, st, err, want, state)
			}
		case <-time.After(20 * time.Second):
			t.Fatalf("the end of %s wasn't told", want)
		}
	}
	e.wait(e.start("ok", TriggerManual, nil))
	e.wait(e.start("ok", TriggerSchedule, nil))
	told(chat("ok"), store.RunSuccess)
	told(chat("bad"), store.RunFailed)
	rid := chat("p")
	e.entered("g")
	e.r.Stop(e.pid, rid)
	told(rid, store.RunFailed)

	chat("p")
	e.entered("g")
	if err := e.pm.CloseAll(e.ctx); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(e.ctx, 20*time.Second)
	defer cancel()
	if err := e.r.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	if n := len(e.ended); n != 0 {
		t.Errorf("%d more ends told", n)
	}
}
