package pipeline

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/store"
)

// The shutdown's budget for runs starts when the app's context ends: a
// step given up on takes its grace out of it, and the final records get
// what is left, inside lifecycle's wait. Late in the budget, the grace
// shrinks so the fence and the records still fit.
func TestShutdownBudget(t *testing.T) {
	e := newEnv(t, opts{})
	e.save("version: 1\nid: p\ntrigger: {manual: true}\nsteps:\n  - {id: s, use: test.stuck, timeout: 30s, with: {gate: s}}\n")
	rid := e.start("p", TriggerManual, nil)
	e.entered("s")
	t0 := e.clock.Now()
	e.r.Refuse()
	e.cancel()
	e.clock.WaitTimer(t, abandonGrace) // min(2 s, half of the 4 s left)
	e.clock.Advance(abandonGrace)
	ctx, cancel := context.WithTimeout(e.ctx, 20*time.Second)
	defer cancel()
	if err := e.r.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	if row, _ := e.proj.DB.Run(e.ctx, rid); row.Status != store.RunInterrupted {
		t.Fatalf("run %+v", row)
	}
	// The deadline counts from the cancel, not from the first record after
	// the grace.
	if !e.r.downAt.Equal(t0.Add(shutdownRecord)) {
		t.Errorf("deadline %v after the cancel, want %v", e.r.downAt.Sub(t0), shutdownRecord)
	}
	if left, ok := e.r.downLeft(); !ok || left != shutdownRecord-abandonGrace {
		t.Errorf("left %v after the grace", left)
	}
	e.clock.Advance(time.Second)
	if g := e.r.grace(); g != 500*time.Millisecond {
		t.Errorf("grace %v with 1 s left", g)
	}
	e.clock.Advance(time.Hour)
	if left, _ := e.r.downLeft(); left != 0 || e.r.grace() != 0 {
		t.Errorf("left %v, grace %v past the budget", left, e.r.grace())
	}
	e.steps.gate("s").open()
	<-e.steps.late
}

// A try that wrote before a migration failed its next write doesn't run
// again for free: that would write its first row twice. The error counts
// like any other.
func TestSchemaMovedAfterWrite(t *testing.T) {
	e := newEnv(t, opts{})
	e.save("version: 1\nid: tw\ntrigger: {manual: true}\nsteps:\n  - {id: w, use: test.twowrites}\n")
	rid := e.start("tw", TriggerManual, nil)
	e.entered("tw") // row a is written
	if _, err := e.proj.DB.Migrate(e.ctx, id.SourceUser, migration(`{"op": "add_column", "table": "t", "column": {"name": "note", "type": "TEXT"}, "value": "NULL"}`), store.MigrateOptions{}); err != nil {
		t.Fatal(err)
	}
	e.steps.gate("tw").open()
	row, steps := e.wait(rid)
	if row.Status != store.RunFailed || steps[0].Attempts != 1 || !strings.Contains(steps[0].Error, "a migration changed the schema since the write was checked") {
		t.Fatalf("run %+v steps %+v", row, steps)
	}
	if got := queryOne[string](e, `SELECT group_concat(k, ',') FROM t`); got != "a" {
		t.Errorf("rows %q, want a once", got)
	}
	if strings.Contains(e.logs.String(), "a migration landed before a step's write") {
		t.Error("the try ran again for free")
	}
}

// A step's panic is logged redacted, value and stack.
func TestPanicLogRedacted(t *testing.T) {
	e := newEnv(t, opts{})
	e.save("version: 1\nid: p\ntrigger: {manual: true}\nsteps:\n  - {id: x, use: test.panic}\n")
	row, steps := e.wait(e.start("p", TriggerManual, nil))
	if row.Status != store.RunFailed || steps[0].Error != "the step failed: boom [secret:conn]" {
		t.Fatalf("run %+v steps %+v", row, steps)
	}
	if logs := e.logs.String(); strings.Contains(logs, testSecret) || !strings.Contains(logs, "boom [secret:conn]") {
		t.Errorf("the log:\n%s", logs)
	}
}

// A map's preview sorts only the keys that can show, and gives what a full
// sort would.
func TestMapPreview(t *testing.T) {
	m := map[string]any{}
	for i := range 3000 {
		m[fmt.Sprintf("k%05d", i)] = int64(i)
	}
	want := cut(redactedJSON(m, noRedact, 0), PreviewMax)
	if got := preview(Output{Values: m}, noRedact); got != want {
		t.Errorf("preview\n%s\nwant\n%s", got, want)
	}
	big := make(map[string]any, 200_000)
	for i := range 200_000 {
		big[fmt.Sprintf("k%07d", i)] = int64(i)
	}
	if got := preview(Output{Values: map[string]any{"m": big}}, noRedact); len(got) > PreviewMax || !strings.HasPrefix(got, `{"m":{"k0000000":0,"k0000001":1,`) {
		t.Errorf("preview %.80s… (%d bytes)", got, len(got))
	}
	if got := preview(Output{Values: map[string]any{"x": struct{ A int }{1}}}, noRedact); got != `{"x":"(struct { A int })"}` {
		t.Errorf("a value that isn't JSON-like: %s", got)
	}
}
