package pipeline

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/store"
)

const dryPut = `version: 1
id: put
trigger: {manual: true}
inputs:
  v: {type: string, default: x}
steps:
  - {id: put, use: test.write, with: {table: t, key: a, value: "${{ inputs.v }}"}}
  - {id: said, use: test.echo, with: {value: "${{ inputs.v }}"}}
`

// leftIn lists what is in the project's tmp folder.
func (e *env) leftIn() []string {
	e.t.Helper()
	ents, err := os.ReadDir(filepath.Join(e.proj.Dir, "tmp"))
	if err != nil {
		e.t.Fatal(err)
	}
	var out []string
	for _, x := range ents {
		out = append(out, x.Name())
	}
	return out
}

// untouched checks that a dry run left nothing in the project.
func (e *env) untouched() {
	e.t.Helper()
	if n := queryOne[int](e, `SELECT count(*) FROM t`); n != 0 {
		e.t.Errorf("the project's table has %d rows", n)
	}
	if n := queryOne[int](e, `SELECT count(*) FROM _jenab_runs`); n != 0 {
		e.t.Errorf("the project's run log has %d runs", n)
	}
	if left := e.leftIn(); len(left) != 0 {
		e.t.Errorf("left in tmp: %v", left)
	}
	if act := e.r.Active(); len(act) != 0 {
		e.t.Errorf("active: %+v", act)
	}
	e.events.mu.Lock()
	defer e.events.mu.Unlock()
	if len(e.events.st) != 0 {
		e.t.Errorf("events: %+v", e.events.st)
	}
	if a, q := e.alerts.all(), e.alerts.quiets(); len(a)+len(q) != 0 {
		e.t.Errorf("alerts: %+v %+v", a, q)
	}
}

// A dry run of a pipeline given as YAML, saved or not, runs its steps on a
// copy and tells them; the project has none of it (6.8).
func TestDryRun(t *testing.T) {
	e := newEnv(t, opts{})
	res, err := e.r.DryRun(e.ctx, DryRequest{Project: e.pid, YAML: dryPut, Inputs: map[string]any{"v": "y"}})
	if err != nil {
		t.Fatal(err)
	}
	if res.State != string(store.RunSuccess) || res.Pipeline != "put" {
		t.Errorf("status: %+v", res.Status)
	}
	if len(res.Steps) != 2 || res.Steps[0].Step != "put" || res.Steps[0].Status != store.RunSuccess || !strings.Contains(res.Steps[1].Preview, `"y"`) {
		t.Errorf("steps: %+v", res.Steps)
	}
	e.untouched()
}

// A saved pipeline runs by its ID, also while a real run of it goes on:
// the one-run rule is for runs that write to the project.
func TestDryRunSaved(t *testing.T) {
	e := newEnv(t, opts{})
	e.save(`version: 1
id: hold
trigger: {manual: true}
steps:
  - {id: w, use: test.wait, with: {gate: g}}
`)
	rid := e.start("hold", TriggerManual, nil)
	e.entered("g")
	done := make(chan DryResult, 1)
	go func() {
		res, err := e.r.DryRun(e.ctx, DryRequest{Project: e.pid, Pipeline: "hold"})
		if err != nil {
			t.Error(err)
		}
		done <- res
	}()
	e.entered("g")
	if act := e.r.Active(); len(act) != 1 || act[0].Run != rid {
		t.Errorf("active: %+v", act)
	}
	e.steps.gate("g").open()
	if res := <-done; res.State != string(store.RunSuccess) || res.Run == rid {
		t.Errorf("status: %+v", res.Status)
	}
	e.wait(rid)
	if _, err := e.r.DryRun(e.ctx, DryRequest{Project: e.pid, Pipeline: "nope"}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("no such pipeline: %v", err)
	}
	if left := e.leftIn(); len(left) != 0 {
		t.Errorf("left in tmp: %v", left)
	}
}

// However a dry run ends, its copy goes: a step that fails, a stop, the
// run's timeout, a step that ignores its context, a project that closes.
func TestDryRunEnds(t *testing.T) {
	const wait = `version: 1
id: w
timeout: 30s
trigger: {manual: true}
steps:
  - {id: put, use: test.write, with: {table: t, key: a, value: x}}
  - {id: w, use: test.wait, with: {gate: g}}
`
	t.Run("failed step", func(t *testing.T) {
		e := newEnv(t, opts{})
		res, err := e.r.DryRun(e.ctx, DryRequest{Project: e.pid, YAML: `version: 1
id: bad
trigger: {manual: true}
steps:
  - {id: put, use: test.write, with: {table: t, key: a, value: x}}
  - {id: key, use: test.secret, with: {fail: true}}
  - {id: after, use: test.echo, with: {value: 1}}
`})
		if err != nil {
			t.Fatal(err)
		}
		if res.State != string(store.RunFailed) || len(res.Steps) != 2 || !strings.Contains(res.Steps[1].Error, "[secret:conn]") || strings.Contains(res.Error, testSecret) {
			t.Errorf("%+v", res)
		}
		e.untouched()
	})
	t.Run("panic", func(t *testing.T) {
		e := newEnv(t, opts{})
		res, err := e.r.DryRun(e.ctx, DryRequest{Project: e.pid, YAML: "version: 1\nid: p\ntrigger: {manual: true}\nsteps:\n  - {id: p, use: test.panic}\n"})
		if err != nil || res.State != string(store.RunFailed) {
			t.Errorf("%+v, %v", res, err)
		}
		e.untouched()
	})
	t.Run("stopped", func(t *testing.T) {
		e := newEnv(t, opts{})
		ctx, cancel := context.WithCancel(e.ctx)
		go func() { e.entered("g"); cancel() }()
		if res, err := e.r.DryRun(ctx, DryRequest{Project: e.pid, YAML: wait}); !errors.Is(err, context.Canceled) {
			t.Errorf("%+v, %v", res, err)
		}
		e.untouched()
	})
	t.Run("timed out", func(t *testing.T) {
		e := newEnv(t, opts{})
		go func() { e.entered("g"); e.clock.Advance(31 * time.Second) }()
		res, err := e.r.DryRun(e.ctx, DryRequest{Project: e.pid, YAML: wait})
		if err != nil || res.State != string(store.RunFailed) || !strings.Contains(res.Error, "timeout") {
			t.Errorf("%+v, %v", res, err)
		}
		e.untouched()
	})
	t.Run("project closed", func(t *testing.T) {
		e := newEnv(t, opts{})
		dir := filepath.Join(e.proj.Dir, "tmp")
		done := make(chan error, 1)
		go func() {
			_, err := e.r.DryRun(e.ctx, DryRequest{Project: e.pid, YAML: wait})
			done <- err
		}()
		e.entered("g")
		if err := e.pm.CloseAll(e.ctx); err != nil {
			t.Error(err)
		}
		if err := <-done; err == nil {
			t.Error("no error")
		}
		if ents, err := os.ReadDir(dir); err != nil || len(ents) != 0 {
			t.Errorf("left in tmp: %v, %v", ents, err)
		}
	})
	t.Run("app stops", func(t *testing.T) {
		e := newEnv(t, opts{})
		done := make(chan error, 1)
		go func() {
			_, err := e.r.DryRun(e.ctx, DryRequest{Project: e.pid, YAML: wait})
			done <- err
		}()
		e.entered("g")
		e.r.Refuse()
		e.cancel()
		if err := e.r.Wait(e.ctx); err != nil { // the shutdown waits for the copy to go
			t.Error(err)
		}
		e.untouched()
		if err := <-done; err == nil {
			t.Error("no error")
		}
		if _, err := e.r.DryRun(e.ctx, DryRequest{Project: e.pid, YAML: wait}); !errors.Is(err, ErrClosed) {
			t.Errorf("a dry run after the shutdown began: %v", err)
		}
	})
}

// A step given up on writes to nothing once it comes back, and the copy is
// gone then at the latest.
func TestDryRunStuck(t *testing.T) {
	e := newEnv(t, opts{})
	done := make(chan DryResult, 1)
	go func() {
		res, err := e.r.DryRun(e.ctx, DryRequest{Project: e.pid, YAML: `version: 1
id: stuck
trigger: {manual: true}
steps:
  - {id: s, use: test.stuck, timeout: 10s, with: {gate: g}}
`})
		if err != nil {
			t.Error(err)
		}
		done <- res
	}()
	e.entered("g")
	e.clock.Advance(10 * time.Second)
	e.clock.WaitTimer(t, abandonGrace)
	e.clock.Advance(abandonGrace)
	if res := <-done; res.State != string(store.RunFailed) || !strings.Contains(res.Error, "given up") {
		t.Errorf("%+v", res)
	}
	e.steps.gate("g").open()
	if err := <-e.steps.late; err == nil {
		t.Error("the late write went through")
	}
	e.untouched()
}

// What a step given up on puts in the copy's folder after the copy is gone
// goes too, once the step returns.
func TestDryRunLateFiles(t *testing.T) {
	e := newEnv(t, opts{})
	in, out, wrote := make(chan struct{}), make(chan struct{}), make(chan struct{})
	if err := Register(e.cat, "http.get", Step{Run: func(_ context.Context, x *Input) (Output, error) {
		close(in)
		<-out
		defer close(wrote)
		if err := os.MkdirAll(filepath.Join(x.Temp, "objects"), 0o755); err != nil {
			t.Error(err)
		}
		return Output{}, os.WriteFile(filepath.Join(x.Temp, "objects", "a"), []byte("x"), 0o644)
	}}); err != nil {
		t.Fatal(err)
	}
	if err := e.proj.DB.RecordApproval(e.ctx, store.Approval{ID: "x", Kind: "host", Target: "a.example", Answer: "always", Source: "user"}); err != nil {
		t.Fatal(err)
	}
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		res, err := e.r.DryRun(e.ctx, DryRequest{Project: e.pid, YAML: "version: 1\nid: l\ntrigger: {manual: true}\nsteps:\n  - {id: g, use: http.get, timeout: 10s, with: {url: \"https://a.example/\"}}\n"})
		if err != nil || !strings.Contains(res.Error, "given up") {
			t.Errorf("%+v, %v", res, err)
		}
	}()
	select {
	case <-in:
	case <-ended:
		t.Fatal("the step didn't run")
	}
	e.clock.Advance(10 * time.Second)
	e.clock.WaitTimer(t, abandonGrace)
	e.clock.Advance(abandonGrace)
	<-ended
	close(out)
	<-wrote
	e.r.tidy.Wait()
	e.untouched()
}

// The copy is made within the pipeline's timeout, as it holds a run slot.
func TestDryRunCopyTimeout(t *testing.T) {
	e := newEnv(t, opts{})
	e.r.copyDB = func(ctx context.Context, _ *store.ProjectDB) (*store.DryCopy, error) {
		e.clock.Advance(31 * time.Second)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	_, err := e.r.DryRun(e.ctx, DryRequest{Project: e.pid, YAML: "timeout: 30s\n" + dryPut})
	if !errors.Is(err, ErrDryCopySlow) {
		t.Errorf("%v", err)
	}
	if n := e.r.Slots().InUse; n != 0 {
		t.Errorf("%d slots in use", n)
	}
	e.untouched()
}

// A run asked for with the revision that was checked doesn't start another
// one, saved meanwhile.
func TestStartRevision(t *testing.T) {
	e := newEnv(t, opts{})
	e.save(dryPut)
	e.save(strings.Replace(dryPut, "key: a", "key: b", 1))
	if _, err := e.r.Start(e.ctx, Request{Project: e.pid, Pipeline: "put", Trigger: TriggerManual, Revision: 1}); !errors.Is(err, ErrRevised) {
		t.Errorf("the old revision: %v", err)
	}
	rid, err := e.r.Start(e.ctx, Request{Project: e.pid, Pipeline: "put", Trigger: TriggerManual, Revision: 2})
	if err != nil {
		t.Fatal(err)
	}
	e.wait(rid)
}

// Dry runs wait for a run slot before they copy, so there are never more
// copies than slots, and each has a copy of its own.
func TestDryRunsAtOnce(t *testing.T) {
	e := newEnv(t, opts{maxParallel: 2})
	const src = `version: 1
id: w
trigger: {manual: true}
steps:
  - {id: put, use: test.write, with: {table: t, key: a, value: x}}
  - {id: w, use: test.wait, with: {gate: g}}
`
	done := make(chan DryResult, 3)
	for range 3 {
		go func() {
			res, err := e.r.DryRun(e.ctx, DryRequest{Project: e.pid, YAML: src})
			if err != nil {
				t.Error(err)
			}
			done <- res
		}()
	}
	e.entered("g")
	e.entered("g")
	for e.r.Slots().Waiting != 1 {
		select {
		case <-e.steps.gate("g").entered:
			t.Fatal("a third dry run started beside two")
		case res := <-done:
			t.Fatalf("a dry run ended before the gate opened: %+v", res)
		default:
			time.Sleep(time.Millisecond)
		}
	}
	if left := e.leftIn(); len(left) != 2 {
		t.Errorf("copies: %v", left)
	}
	e.steps.gate("g").open()
	for range 3 {
		if res := <-done; res.State != string(store.RunSuccess) {
			t.Errorf("%+v", res)
		}
	}
	e.untouched()
}

// What the turn read from outside marks the dry run's result, and so does
// a step that fetches (TASK-093).
func TestDryRunOutside(t *testing.T) {
	e := newEnv(t, opts{})
	const inside = "version: 1\nid: i\ntrigger: {manual: true}\nsteps:\n  - {id: n, use: app.notify, with: {title: a, message: b}}\n"
	var notified int
	d := DataSteps{Notify: func(*project.Project, store.Notification) { notified++ }}
	if err := Register(e.cat, "app.notify", Step{Run: d.runNotify, Inside: true}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		src     string
		outside bool
		want    bool
	}{{inside, false, false}, {inside, true, true}, {dryPut, false, true}} {
		res, err := e.r.DryRun(e.ctx, DryRequest{Project: e.pid, YAML: c.src, Outside: c.outside, Source: id.SourceUser})
		if err != nil || res.State != string(store.RunSuccess) || res.Outside != c.want {
			t.Errorf("%s outside=%v: %+v, %v", res.Pipeline, c.outside, res, err)
		}
		if strings.HasPrefix(res.Pipeline, "i") && !strings.Contains(res.Steps[0].Preview, "not sent") {
			t.Errorf("the notification's preview: %q", res.Steps[0].Preview)
		}
	}
	if notified != 0 {
		t.Errorf("%d notifications reached the desktop", notified)
	}
	if n := queryOne[int](e, `SELECT count(*) FROM _jenab_notifications`); n != 0 {
		t.Errorf("%d notifications are stored", n)
	}
	e.untouched()
}
