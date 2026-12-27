package pipeline

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/amir-saatchi/jenab/internal/config"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/limit"
	"github.com/amir-saatchi/jenab/internal/store"
)

// migration is a structured migration of one step.
func migration(step string, updates ...store.DependentUpdate) store.Migration {
	return store.Migration{Steps: []json.RawMessage{json.RawMessage(step)}, Updates: updates}
}

const insertPipeline = `version: 1
id: ins
trigger: {manual: true}
steps:
  - id: w
    use: test.wait
    timeout: 10m
    with: {gate: ins}
  - id: put
    use: db.insert
    with:
      table: t
      row: {k: a, v: "1"}
`

// A run records the schema version when it starts. A migration during the
// run is checked at the next write step: if the steps left still pass, the
// run goes on; if not, the step fails with schema_changed and the errors
// (6.6).
func TestSchemaChangedDuringRun(t *testing.T) {
	e := newEnv(t, opts{})
	e.save(insertPipeline)

	// Adding a column leaves the insert valid: the run goes on.
	rid := e.start("ins", TriggerManual, nil)
	e.entered("ins")
	if _, err := e.proj.DB.Migrate(e.ctx, id.SourceUser, migration(`{"op": "add_column", "table": "t", "column": {"name": "note", "type": "TEXT"}}`), store.MigrateOptions{}); err != nil {
		t.Fatal(err)
	}
	e.steps.gate("ins").open()
	row, steps := e.wait(rid)
	if row.Status != store.RunSuccess || row.SchemaVersion != 0 || stepStatuses(steps) != "w:success put:success" {
		t.Fatalf("run %+v steps %+v", row, steps)
	}
	if n := queryOne[int](e, `SELECT count(*) FROM t`); n != 1 {
		t.Fatalf("rows %d", n)
	}

	// Renaming v breaks the run's own revision (the migration rewrites the
	// saved pipeline, not the running copy): the insert fails.
	e.exec(`DELETE FROM t`)
	e.steps.reset("ins")
	rid = e.start("ins", TriggerManual, nil)
	e.entered("ins")
	updated, _ := json.Marshal(strings.Replace(insertPipeline, `v: "1"`, `w: "1"`, 1))
	if _, err := e.proj.DB.Migrate(e.ctx, id.SourceUser, migration(`{"op": "rename_column", "table": "t", "from": "v", "to": "w"}`,
		store.DependentUpdate{Kind: "pipeline", ID: "ins", Config: updated}), store.MigrateOptions{}); err != nil {
		t.Fatal(err)
	}
	e.steps.gate("ins").open()
	row, steps = e.wait(rid)
	if row.Status != store.RunFailed || row.SchemaVersion != 1 || stepStatuses(steps) != "w:success put:failed" {
		t.Fatalf("run %+v steps %+v", row, steps)
	}
	if !strings.HasPrefix(steps[1].Error, "schema_changed: a migration changed the schema during the run (version 1 to 2)") ||
		!strings.Contains(steps[1].Error, "steps[1].with.row.v: v is not a column of t") || steps[1].Attempts != 0 {
		t.Errorf("error %q (attempts %d)", steps[1].Error, steps[1].Attempts)
	}
	if n := queryOne[int](e, `SELECT count(*) FROM t`); n != 0 {
		t.Errorf("the insert wrote %d rows", n)
	}
	// The saved pipeline, rewritten by the migration, runs.
	if row, _ := e.wait(e.start("ins", TriggerManual, nil)); row.Status != store.RunSuccess || row.Revision != 2 {
		t.Errorf("rewritten pipeline: %+v", row)
	}
}

// A write step that its if skips doesn't fail on a schema change.
func TestSchemaChangedSkippedStep(t *testing.T) {
	e := newEnv(t, opts{})
	src := strings.Replace(insertPipeline, "    use: db.insert\n", "    use: db.insert\n    if: \"${{ inputs.go }}\"\n", 1)
	src = strings.Replace(src, "trigger: {manual: true}\n", "trigger: {manual: true}\ninputs:\n  go: {type: boolean, default: false}\n", 1)
	e.save(src)
	rid := e.start("ins", TriggerManual, nil)
	e.entered("ins")
	updated, _ := json.Marshal(strings.Replace(src, `v: "1"`, `w: "1"`, 1))
	if _, err := e.proj.DB.Migrate(e.ctx, id.SourceUser, migration(`{"op": "rename_column", "table": "t", "from": "v", "to": "w"}`,
		store.DependentUpdate{Kind: "pipeline", ID: "ins", Config: updated}), store.MigrateOptions{}); err != nil {
		t.Fatal(err)
	}
	e.steps.gate("ins").open()
	if row, steps := e.wait(rid); row.Status != store.RunSuccess || stepStatuses(steps) != "w:success put:skipped" {
		t.Fatalf("run %+v steps %+v", row, steps)
	}
}

// No transaction is open while a step waits: the writer is free, and an
// interactive write goes through at once (6.6, 7.4). The step's write
// carries run:<id> in the change log (2.5).
func TestWriterFreeWhileStepWaits(t *testing.T) {
	e := newEnv(t, opts{})
	e.save(`version: 1
id: p
trigger: {manual: true}
steps:
  - {id: put, use: test.write, with: {table: t, key: a, value: x}}
  - {id: w, use: test.wait, with: {gate: p}}
`)
	rid := e.start("p", TriggerManual, nil)
	e.entered("p")
	if st := e.proj.DB.Stats(); st.Busy || st.Interactive != 0 || st.Background != 0 {
		t.Fatalf("the writer is busy while the step waits: %+v", st)
	}
	ctx, cancel := context.WithTimeout(e.ctx, 5*time.Second)
	defer cancel()
	if _, err := e.proj.DB.Insert(ctx, limit.Interactive, id.SourceUser, "t", []store.Row{{"k": "b", "v": "y"}}, store.ConflictFail); err != nil {
		t.Fatalf("an interactive write while the step waits: %v", err)
	}
	e.steps.gate("p").open()
	if row, _ := e.wait(rid); row.Status != store.RunSuccess {
		t.Fatalf("run %+v", row)
	}
	if src := queryOne[string](e, `SELECT source FROM _jenab_changes WHERE target = 'table:t' ORDER BY id LIMIT 1`); src != "run:"+string(rid) {
		t.Errorf("the run's write has source %q", src)
	}
}

// A preview over 2 KB is cut on a whole character (6.6).
func TestPreviewCut(t *testing.T) {
	e := newEnv(t, opts{})
	e.save(`version: 1
id: p
trigger: {manual: true}
steps:
  - {id: big, use: test.big}
`)
	_, steps := e.wait(e.start("p", TriggerManual, nil))
	p := steps[0].Preview
	if len(p) > PreviewMax || len(p) < PreviewMax-4 || !strings.HasSuffix(p, "…") || !utf8.ValidString(p) || !strings.HasPrefix(p, `{"text":"éé`) {
		t.Fatalf("preview of %d bytes: %.40q…%q", len(p), p, p[max(0, len(p)-10):])
	}
}

// The error for a missing field names the fields that are there, and a
// secret among them, or in one's name, is redacted as in any step's text
// (TASK-099).
func TestSecretFieldNameRedacted(t *testing.T) {
	e := newEnv(t, opts{})
	e.save(`version: 1
id: p
trigger: {manual: true}
steps:
  - {id: get, use: test.echo, with: {value: {price: 1, "` + testSecret + `": 2, "the ` + testSecret + ` key": 3}}}
  - {id: save, use: test.echo, with: {value: "${{ steps.get.value.close }}"}}
`)
	rid := e.start("p", TriggerManual, nil)
	row, steps := e.wait(rid)
	if row.Status != store.RunFailed || len(steps) != 2 {
		t.Fatalf("run %+v steps %+v", row, steps)
	}
	st, _ := e.r.Status(e.ctx, e.pid, rid)
	for _, s := range []string{steps[1].Error, st.Error} {
		if strings.Contains(s, testSecret) || !strings.Contains(s, `missing field "close"; there are `) || !strings.Contains(s, `"price"`) ||
			!strings.Contains(s, `"[secret:conn]"`) || !strings.Contains(s, `"the [secret:conn] key"`) {
			t.Errorf("error %q", s)
		}
	}
	if logs := e.logs.String(); strings.Contains(logs, testSecret) {
		t.Errorf("the log holds the secret:\n%s", logs)
	}
}

// A secret value the redactor knows never reaches the run log: not in
// previews, errors or inputs, nor in the app's log (6.7).
func TestSecretsRedacted(t *testing.T) {
	e := newEnv(t, opts{})
	e.save(`version: 1
id: p
trigger: {manual: true}
inputs:
  note: {type: string, default: x}
steps:
  - {id: ok, use: test.secret}
  - {id: bad, use: test.secret, with: {fail: true}}
`)
	rid := e.start("p", TriggerManual, map[string]any{"note": "key " + testSecret})
	row, steps := e.wait(rid)
	if row.Status != store.RunFailed || steps[0].Preview != `{"text":"the key is [secret:conn]"}` ||
		steps[1].Error != "the server said: bad key [secret:conn]" || row.Inputs != `{"note":"key [secret:conn]"}` {
		t.Fatalf("run %+v steps %+v", row, steps)
	}
	all := queryOne[string](e, `SELECT (SELECT group_concat(coalesce(inputs, '') || coalesce(error, ''), '') FROM _jenab_runs) ||
		(SELECT group_concat(coalesce(error, '') || coalesce(preview, ''), '') FROM _jenab_run_steps)`)
	if strings.Contains(all, testSecret) || !strings.Contains(all, "[secret:conn]") {
		t.Errorf("the run log holds %q", all)
	}
	if st, _ := e.r.Status(e.ctx, e.pid, rid); strings.Contains(st.Error, testSecret) {
		t.Errorf("status %q", st.Error)
	}
	if logs := e.logs.String(); strings.Contains(logs, testSecret) || !strings.Contains(logs, "[secret:conn]") {
		t.Errorf("the log holds the secret, or no run line:\n%s", logs)
	}
}

// Stop ends a running run failed, and a queued one skipped.
func TestStop(t *testing.T) {
	e := newEnv(t, opts{maxParallel: 1})
	e.save(waiting("p", "p"))
	e.save(waiting("q", "q"))
	running := e.start("p", TriggerManual, nil)
	e.entered("p")
	queued := e.start("q", TriggerManual, nil)
	if e.r.Stop("other", running) {
		t.Error("stopped a run of another project")
	}
	if !e.r.Stop(e.pid, queued) || !e.r.Stop(e.pid, running) {
		t.Fatal("not found")
	}
	row, steps := e.wait(running)
	if row.Status != store.RunFailed || row.Error != "stopped by the user" || stepStatuses(steps) != "w:failed" || steps[0].Error != "stopped by the user" {
		t.Errorf("running %+v steps %+v", row, steps)
	}
	if row, _ := e.wait(queued); row.Status != store.RunSkipped || row.Error != "stopped by the user before the run started" {
		t.Errorf("queued %+v", row)
	}
	if e.r.Stop(e.pid, running) {
		t.Error("stopped a run that ended")
	}
}

// The app's shutdown cancels its context: a running run ends interrupted
// and is recorded so before the project closes (Q30 step 2, 6.2).
func TestShutdownInterrupts(t *testing.T) {
	e := newEnv(t, opts{})
	e.save(waiting("p", "p"))
	rid := e.start("p", TriggerManual, nil)
	e.entered("p")
	e.r.Refuse()
	if _, err := e.r.Start(e.ctx, Request{Project: e.pid, Pipeline: "p", Trigger: TriggerManual}); !errors.Is(err, ErrClosed) {
		t.Errorf("start after Refuse: %v", err)
	}
	e.cancel()
	ctx, cancel := context.WithTimeout(e.ctx, 20*time.Second)
	defer cancel()
	if err := e.r.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	row, err := e.proj.DB.Run(e.ctx, rid)
	if err != nil || row.Status != store.RunInterrupted || row.Error != "the app stopped during the run" {
		t.Fatalf("run %+v, %v", row, err)
	}
}

// A run still marked running when the project opens is interrupted: what
// it committed stays (2.7 step 2). Here the session "ended" without the
// runner: the row is left running, as a crash leaves it.
func TestInterruptedAtOpen(t *testing.T) {
	root := t.TempDir()
	e := newEnv(t, opts{root: root})
	pid := e.pid
	now := e.clock.Now()
	rid := id.Run(id.New())
	if err := e.proj.DB.StartRun(e.ctx, store.Run{ID: rid, Pipeline: "p", Revision: 1, Trigger: "manual", StartedBy: id.SourceUser,
		Status: store.RunRunning, QueuedAt: now, StartedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := e.proj.DB.FinishStep(e.ctx, store.RunStep{Run: rid, Seq: 1, Step: "a", Status: store.RunSuccess,
		StartedAt: now, FinishedAt: now.Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
	e.stop()

	e2 := newEnv(t, opts{root: root, pid: pid})
	row, err := e2.proj.DB.Run(e2.ctx, rid)
	if err != nil || row.Status != store.RunInterrupted || row.Error != "the app stopped during the run" || !row.FinishedAt.Equal(now.Add(time.Minute)) {
		t.Fatalf("run %+v, %v", row, err)
	}
}

// Inputs: defaults, dates, types; unknown or missing ones are refused.
func TestInputs(t *testing.T) {
	e := newEnv(t, opts{})
	e.save(`version: 1
id: p
trigger: {manual: true}
inputs:
  coin: {type: string}
  n: {type: number, default: 3}
  on: {type: boolean, default: true}
  day: {type: date, default: start_of_month}
steps:
  - {id: a, use: test.echo, with: {value: "${{ inputs.coin }} ${{ inputs.n * 2 }} ${{ inputs.on }} ${{ inputs.day }}"}}
`)
	for _, c := range []struct {
		in   map[string]any
		want string
	}{
		{nil, "p needs the input coin"},
		{map[string]any{"coin": "BTC", "x": 1}, `p has no input "x"`},
		{map[string]any{"coin": 1}, "the input coin is a string; 1 is not"},
		{map[string]any{"coin": "BTC", "n": "3"}, "the input n is a number; 3 is not"},
		{map[string]any{"coin": "BTC", "day": "someday"}, "the input day is a date; someday is not"},
	} {
		_, err := e.r.Start(e.ctx, Request{Project: e.pid, Pipeline: "p", Trigger: TriggerManual, Inputs: c.in})
		var ie *InputError
		if !errors.As(err, &ie) || ie.Msg != c.want {
			t.Errorf("%v: %v, want %q", c.in, err, c.want)
		}
	}
	_, steps := e.wait(e.start("p", TriggerManual, map[string]any{"coin": "BTC", "n": 2.5, "day": "today-1d"}))
	if steps[0].Preview != `{"value":"BTC 5 true 2026-09-26"}` {
		t.Errorf("preview %s", steps[0].Preview)
	}
	if _, err := e.r.Start(e.ctx, Request{Project: e.pid, Pipeline: "nope", Trigger: TriggerManual}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown pipeline: %v", err)
	}
	if _, err := e.r.Start(e.ctx, Request{Project: e.pid, Pipeline: "p", Trigger: "cron"}); err == nil {
		t.Error("an unknown trigger started")
	}
}

// A step whose runtime isn't built yet fails saying so; a pipeline that no
// longer validates fails at its start, naming the errors.
func TestMissingRuntimeAndBrokenPipeline(t *testing.T) {
	e := newEnv(t, opts{})
	e.save(`version: 1
id: p
trigger: {manual: true}
steps:
  - {id: s, use: web.search, with: {query: bitcoin}}
`)
	row, steps := e.wait(e.start("p", TriggerManual, nil))
	if row.Status != store.RunFailed || steps[0].Error != "the step web.search can't run in this version yet" {
		t.Fatalf("run %+v steps %+v", row, steps)
	}

	e.save(`version: 1
id: q
trigger: {manual: true}
steps:
  - {id: put, use: db.insert, with: {table: t, row: {k: a}}}
`)
	e.exec(`DROP TABLE t`) // outside a migration, as only a test can
	row, steps = e.wait(e.start("q", TriggerManual, nil))
	if row.Status != store.RunFailed || len(steps) != 0 || !strings.HasPrefix(row.Error, "the pipeline doesn't pass validation: ") ||
		!strings.Contains(row.Error, "steps[0].with.table") {
		t.Fatalf("run %+v steps %+v", row, steps)
	}
}

// A run is on the project's runtime panel while it runs, and holds the
// project's lease.
func TestActivity(t *testing.T) {
	e := newEnv(t, opts{})
	e.save(waiting("p", "p"))
	rid := e.start("p", TriggerManual, nil)
	e.entered("p")
	a := e.proj.Activity()
	var found bool
	for _, w := range a.Work {
		if w.ID == string(rid) {
			found = w.Kind == "run" && w.State == "running" && w.Progress == "step 1 of 1: w" && w.Limit == 10*time.Minute && w.Title == "p"
		}
	}
	if !found || a.Leases != 2 {
		t.Errorf("activity %+v", a)
	}
	e.steps.gate("p").open()
	e.wait(rid)
	if a := e.proj.Activity(); len(a.Work) != 0 || a.Leases != 1 {
		t.Errorf("after the run: %+v", a)
	}
}

// The run log's retention: previews after 90 days, runs after a year,
// both by the run's start; never a running run (6.6).
func TestCleanRuns(t *testing.T) {
	e := newEnv(t, opts{})
	db := e.proj.DB
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	day := 24 * time.Hour
	// add logs a run that started age ago, with one step that ended at
	// stepAge ago.
	add := func(age, stepAge time.Duration, running bool) id.Run {
		rid := id.Run(id.New())
		at := now.Add(-age)
		r := store.Run{ID: rid, Pipeline: "p", Revision: 1, Trigger: "manual", StartedBy: id.SourceUser, Status: store.RunRunning, QueuedAt: at, StartedAt: at}
		if err := db.StartRun(e.ctx, r); err != nil {
			t.Fatal(err)
		}
		end := now.Add(-stepAge)
		if err := db.FinishStep(e.ctx, store.RunStep{Run: rid, Seq: 1, Step: "a", Status: store.RunSuccess, StartedAt: at, FinishedAt: end, Preview: "{}"}); err != nil {
			t.Fatal(err)
		}
		if !running {
			if err := db.FinishRun(e.ctx, rid, store.RunEnd{Status: store.RunFailed, FinishedAt: end}); err != nil {
				t.Fatal(err)
			}
		}
		return rid
	}
	// The most config.yaml takes, and values above it that would overflow,
	// delete nothing (TASK-102).
	ancient := add(3650*day, 3650*day, false)
	for _, days := range []int{config.MaxKeepDays, 200000, 213504} {
		previews, runs := config.SchedulerSettings{RunPreviewDays: days, RunKeepDays: days}.Keep()
		if rep, err := db.CleanRuns(e.ctx, now, previews, runs); err != nil || rep.Runs != 0 || rep.Previews != 0 {
			t.Errorf("%d days: %+v, %v", days, rep, err)
		}
	}
	if rep, err := db.CleanRuns(e.ctx, now, 0, 0); err != nil || rep.Runs != 1 {
		t.Fatalf("%s: %+v, %v", ancient, rep, err)
	}
	fresh, old, oldRunning := add(day, day, false), add(400*day, 400*day, false), add(400*day, 400*day, true)
	// A run that started 4 months ago and ended a day ago: its previews go
	// by its start.
	month4 := add(120*day, day, false)
	rep, err := db.CleanRuns(e.ctx, now, 0, 0)
	if err != nil || rep.Runs != 1 || rep.Previews != 3 {
		t.Fatalf("report %+v, %v", rep, err)
	}
	for rid, want := range map[id.Run]string{fresh: "{}", month4: "", oldRunning: ""} {
		ss, err := db.RunSteps(e.ctx, rid)
		if err != nil || len(ss) != 1 || ss[0].Preview != want {
			t.Errorf("%s: %+v, %v", rid, ss, err)
		}
	}
	if _, err := db.Run(e.ctx, old); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the old run is still there: %v", err)
	}
	if ss, _ := db.RunSteps(e.ctx, old); len(ss) != 0 {
		t.Errorf("its steps are still there: %+v", ss)
	}
	// Shorter settings drop more.
	if rep, err := db.CleanRuns(e.ctx, now, 12*time.Hour, 2*day); err != nil || rep.Runs != 1 || rep.Previews != 1 {
		t.Errorf("report %+v, %v", rep, err)
	}
	if rs, _ := db.Runs(e.ctx, "p", 0); len(rs) != 2 {
		t.Errorf("runs left %+v", rs)
	}
}

// A run whose database is swapped between prepare and launch reads,
// writes and logs to that database only: the seam a dry run on a copy
// (6.8, P4-09) uses.
func TestRunOnCopy(t *testing.T) {
	e := newEnv(t, opts{})
	e.save(`version: 1
id: put
trigger: {manual: true}
steps:
  - {id: put, use: test.write, with: {table: t, key: a, value: x}}
`)
	cp, err := store.OpenProject(e.ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer cp.Close(context.Background())
	_, err = store.Do(e.ctx, cp.DB, limit.Interactive, func(tx *sql.Tx) (struct{}, error) {
		_, err := tx.Exec(`CREATE TABLE t (k TEXT PRIMARY KEY, v TEXT) WITHOUT ROWID`)
		return struct{}{}, err
	})
	if err != nil {
		t.Fatal(err)
	}
	proj, err := e.pm.Open(e.ctx, e.pid)
	if err != nil {
		t.Fatal(err)
	}
	req := Request{Project: e.pid, Pipeline: "put", Trigger: TriggerManual, Source: id.SourceUser}
	ru, err := e.r.prepare(e.ctx, proj, req)
	if err != nil {
		proj.Release()
		t.Fatal(err)
	}
	ru.db = cp
	rid, err := e.r.launch(e.ctx, ru, req)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.r.WaitRun(e.ctx, e.pid, rid); err != nil {
		t.Fatal(err)
	}
	if row, err := cp.Run(e.ctx, rid); err != nil || row.Status != store.RunSuccess {
		t.Fatalf("the copy's run log: %+v, %v", row, err)
	}
	if ss, err := cp.RunSteps(e.ctx, rid); err != nil || len(ss) != 1 || ss[0].Status != store.RunSuccess {
		t.Errorf("the copy's steps: %+v, %v", ss, err)
	}
	if n := queryOne[int](e, `SELECT count(*) FROM t`); n != 0 {
		t.Errorf("the project's table has %d rows", n)
	}
	if _, err := e.proj.DB.Run(e.ctx, rid); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the project's run log has the run: %v", err)
	}
	rows, err := store.Query(e.ctx, cp.DB, `SELECT v FROM t WHERE k = 'a'`, nil, func(r *sql.Rows) (string, error) {
		var v string
		return v, r.Scan(&v)
	})
	if err != nil || len(rows) != 1 || rows[0] != "x" {
		t.Errorf("the copy's table: %v, %v", rows, err)
	}
}
