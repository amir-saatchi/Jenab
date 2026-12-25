package store

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/limit"
)

// The run log's requests (SPEC 6.2, 6.6, 2.7): a run is written when it
// leaves the queue, its steps as they end, and its end once; a run still
// running is interrupted at the next open. None of it is in the change
// log.
func TestRunLog(t *testing.T) {
	ctx := context.Background()
	p, err := OpenProject(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(ctx)
	at := time.Date(2026, 9, 27, 8, 0, 0, 0, time.UTC)
	base := Run{ID: id.Run(id.New()), Pipeline: "daily", Revision: 3, Trigger: "schedule", StartedBy: id.SourceApp,
		SchemaVersion: 2, Status: RunRunning, Inputs: `{"coin":"BTC"}`, QueuedAt: at, StartedAt: at.Add(time.Second)}

	for _, bad := range []func(r *Run){
		func(r *Run) { r.ID = "" },
		func(r *Run) { r.StartedBy = "" },
		func(r *Run) { r.Status = RunSuccess },
		func(r *Run) { r.Status = RunSkipped }, // over, with no end
	} {
		r := base
		bad(&r)
		if err := p.StartRun(ctx, r); !errors.Is(err, ErrInvalid) {
			t.Errorf("%+v: %v", r, err)
		}
	}
	if err := p.StartRun(ctx, base); err != nil {
		t.Fatal(err)
	}
	if err := p.FinishStep(ctx, RunStep{Run: base.ID, Seq: 1, Step: "a", Status: RunSuccess, Attempts: 2, StartedAt: at, FinishedAt: at.Add(time.Minute),
		Preview: "{}", Tokens: Usage{Input: 10, Output: 5}}); err != nil {
		t.Fatal(err)
	}
	if err := p.FinishStep(ctx, RunStep{Run: base.ID, Step: "b"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("a step without its place: %v", err)
	}
	end := RunEnd{Status: RunPartial, Error: "step b failed", FinishedAt: at.Add(2 * time.Minute), Tokens: Usage{Input: 10, Output: 5}}
	if err := p.FinishRun(ctx, base.ID, end); err != nil {
		t.Fatal(err)
	}
	if err := p.FinishRun(ctx, base.ID, end); !errors.Is(err, ErrNotFound) {
		t.Errorf("a second end: %v", err)
	}
	if err := p.FinishStep(ctx, RunStep{Run: base.ID, Seq: 2, Step: "late", Status: RunSuccess, StartedAt: at, FinishedAt: at}); !errors.Is(err, ErrNotFound) {
		t.Errorf("a step of a run that ended: %v", err)
	}
	if err := p.FinishRun(ctx, base.ID, RunEnd{Status: RunRunning}); !errors.Is(err, ErrInvalid) {
		t.Errorf("an end that is running: %v", err)
	}
	got, err := p.Run(ctx, base.ID)
	want := base
	want.Status, want.Error, want.FinishedAt, want.Tokens = end.Status, end.Error, end.FinishedAt, end.Tokens
	if err != nil || got != want {
		t.Fatalf("run %+v, %v\nwant %+v", got, err, want)
	}
	steps, err := p.RunSteps(ctx, base.ID)
	if err != nil || len(steps) != 1 || steps[0].Attempts != 2 || steps[0].Tokens.Input != 10 || steps[0].Items != nil {
		t.Fatalf("steps %+v, %v", steps, err)
	}

	// Interrupted: its end is its last step's, or its start.
	r2, r3 := base, base
	r2.ID, r3.ID = id.Run(id.New()), id.Run(id.New())
	for _, r := range []Run{r2, r3} {
		if err := p.StartRun(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	if err := p.FinishStep(ctx, RunStep{Run: r2.ID, Seq: 1, Step: "a", Status: RunSuccess, StartedAt: at, FinishedAt: at.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if n, err := p.InterruptRuns(ctx); err != nil || n != 2 {
		t.Fatalf("interrupted %d, %v", n, err)
	}
	g2, _ := p.Run(ctx, r2.ID)
	g3, _ := p.Run(ctx, r3.ID)
	if g2.Status != RunInterrupted || !g2.FinishedAt.Equal(at.Add(time.Hour)) || g3.Status != RunInterrupted || !g3.FinishedAt.Equal(r3.StartedAt) ||
		g3.Error != "the app stopped during the run" {
		t.Errorf("interrupted %+v / %+v", g2, g3)
	}
	if rs, err := p.Runs(ctx, "daily", 2); err != nil || len(rs) != 2 {
		t.Errorf("runs %d, %v", len(rs), err)
	}
	if n := one[int](t, p.DB, `SELECT count(*) FROM _jenab_changes`); n != 0 {
		t.Errorf("the run log wrote %d change-log entries", n)
	}
}

// A write guard runs in the write's transaction: an error fails the
// write and nothing of it is written. SchemaGuard fails a write once the
// schema version moved (SPEC 6.6).
func TestWriteGuard(t *testing.T) {
	ctx := context.Background()
	p, err := OpenProject(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(ctx)
	if _, err := Do(ctx, p.DB, limit.Interactive, func(tx *sql.Tx) (struct{}, error) {
		_, err := tx.Exec(`CREATE TABLE t (k TEXT PRIMARY KEY, v TEXT) WITHOUT ROWID`)
		return struct{}{}, err
	}); err != nil {
		t.Fatal(err)
	}
	v, err := p.SchemaVersion(ctx)
	if err != nil {
		t.Fatal(err)
	}
	stop := errors.New("given up")
	calls := 0
	guarded := WithWriteGuard(ctx, func(*sql.Tx) error { calls++; return nil })
	guarded = WithWriteGuard(guarded, SchemaGuard(v))
	if _, err := p.Insert(guarded, limit.Background, id.SourceUser, "t", []Row{{"k": "a"}}, ConflictFail); err != nil || calls != 1 {
		t.Fatalf("a guarded write that passes: %v (%d calls)", err, calls)
	}
	if _, err := p.Insert(WithWriteGuard(ctx, SchemaGuard(v+1)), limit.Background, id.SourceUser, "t", []Row{{"k": "b"}}, ConflictFail); !errors.Is(err, ErrSchemaMoved) {
		t.Errorf("a write after the schema moved: %v", err)
	}
	if _, err := p.Insert(WithWriteGuard(guarded, func(*sql.Tx) error { return stop }), limit.Background, id.SourceUser, "t", []Row{{"k": "c"}}, ConflictFail); !errors.Is(err, stop) {
		t.Errorf("a write the guard stops: %v", err)
	}
	if n := one[int](t, p.DB, `SELECT count(*) FROM t`); n != 1 {
		t.Errorf("%d rows, want only the first", n)
	}
	// A commit hook runs for a write that committed, not for one a guard
	// refused.
	commits := 0
	hooked := WithCommitHook(ctx, func() { commits++ })
	if _, err := p.Insert(WithWriteGuard(hooked, func(*sql.Tx) error { return stop }), limit.Background, id.SourceUser, "t", []Row{{"k": "d"}}, ConflictFail); !errors.Is(err, stop) || commits != 0 {
		t.Errorf("a refused write: %v, %d commits", err, commits)
	}
	if _, err := p.Insert(hooked, limit.Background, id.SourceUser, "t", []Row{{"k": "e"}}, ConflictFail); err != nil || commits != 1 {
		t.Errorf("a write: %v, %d commits", err, commits)
	}
	if n := one[int](t, p.DB, `SELECT count(*) FROM _jenab_changes`); n != 2 {
		t.Errorf("%d change-log entries, want 2", n)
	}
}

// StartedRuns names the pipelines that messages started, each once.
func TestStartedRuns(t *testing.T) {
	ctx := context.Background()
	p, err := OpenProject(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(ctx)
	at := time.Date(2026, 9, 27, 8, 0, 0, 0, time.UTC)
	start := func(pipeline string, by id.Source) {
		t.Helper()
		if err := p.StartRun(ctx, Run{ID: id.Run(id.New()), Pipeline: pipeline, Revision: 1, Trigger: "manual", StartedBy: by,
			Status: RunRunning, QueuedAt: at, StartedAt: at}); err != nil {
			t.Fatal(err)
		}
	}
	m1, m2, m3 := id.SourceOf("message", id.New()), id.SourceOf("message", id.New()), id.SourceOf("message", id.New())
	start("other", m1)
	start("news", m3)
	start("daily", m2)
	start("daily", m2)
	start("daily", id.SourceApp)
	got, err := p.StartedRuns(ctx, []id.Source{m3, m2})
	if err != nil || !slices.Equal(got, []string{"daily", "news"}) {
		t.Errorf("started by the turn: %v, %v", got, err)
	}
	if got, err = p.StartedRuns(ctx, nil); err != nil || len(got) != 0 {
		t.Errorf("by no message: %v, %v", got, err)
	}
}
