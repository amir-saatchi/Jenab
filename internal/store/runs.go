package store

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/limit"
)

// runTables is project.db format step 10: the run log (SPEC 6.2, 6.6,
// P4-03).
//   - _jenab_runs has one row per run: the pipeline and its revision, the
//     trigger and who started it, the schema version when it started, its
//     status, times and token usage. A run is written when it leaves the
//     queue (started, or skipped for waiting too long), so a row always
//     has a start; a queued run lives only in the runner.
//   - _jenab_run_steps has one row per step that ended, in the order the
//     steps ran (seq), with a preview of its outputs of at most 2 KB.
//
// The run log is a log, not project state: its writes have no change-log
// entry and no undo (2.5).
var runTables = execAll(
	`CREATE TABLE _jenab_runs (
		id             TEXT PRIMARY KEY,
		pipeline       TEXT NOT NULL,
		revision       INTEGER NOT NULL,
		trigger        TEXT NOT NULL,
		started_by     TEXT NOT NULL,
		schema_version INTEGER NOT NULL,
		status         TEXT NOT NULL,
		inputs         TEXT,
		error          TEXT,
		queued_at      TEXT NOT NULL,
		started_at     TEXT NOT NULL,
		finished_at    TEXT,
		input_tokens   INTEGER NOT NULL DEFAULT 0,
		output_tokens  INTEGER NOT NULL DEFAULT 0
	) WITHOUT ROWID`,
	`CREATE INDEX _jenab_runs_pipeline ON _jenab_runs (pipeline, started_at)`,
	`CREATE INDEX _jenab_runs_running ON _jenab_runs (status) WHERE status = 'running'`,
	`CREATE INDEX _jenab_runs_started ON _jenab_runs (started_at)`,
	`CREATE TABLE _jenab_run_steps (
		run_id        TEXT NOT NULL,
		seq           INTEGER NOT NULL,
		step_id       TEXT NOT NULL,
		status        TEXT NOT NULL,
		attempts      INTEGER NOT NULL DEFAULT 0,
		items         INTEGER,
		started_at    TEXT NOT NULL,
		finished_at   TEXT NOT NULL,
		error         TEXT,
		preview       TEXT,
		input_tokens  INTEGER NOT NULL DEFAULT 0,
		output_tokens INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY (run_id, seq)
	) WITHOUT ROWID`,
	`CREATE INDEX _jenab_run_steps_finished ON _jenab_run_steps (finished_at) WHERE preview IS NOT NULL`,
)

// RunStatus is a run's or a step's status (SPEC 6.2).
type RunStatus string

const (
	RunRunning     RunStatus = "running"
	RunSuccess     RunStatus = "success"
	RunFailed      RunStatus = "failed"
	RunPartial     RunStatus = "partial" // some steps failed with continue_on_error or on_error: continue
	RunSkipped     RunStatus = "skipped"
	RunInterrupted RunStatus = "interrupted" // the app stopped during the run (2.7)
)

// Usage is the tokens a run or a step used.
type Usage struct {
	Input  int64 `json:"input"`
	Output int64 `json:"output"`
}

// Add adds o to u.
func (u *Usage) Add(o Usage) { u.Input += o.Input; u.Output += o.Output }

// Run is one row of _jenab_runs.
type Run struct {
	ID            id.Run    `json:"id"`
	Pipeline      string    `json:"pipeline"`
	Revision      int       `json:"revision"`
	Trigger       string    `json:"trigger"`    // manual, form, schedule, catch_up
	StartedBy     id.Source `json:"started_by"` // message:<id>, form:<view>, user, app
	SchemaVersion int       `json:"schema_version"`
	Status        RunStatus `json:"status"`
	Inputs        string    `json:"inputs,omitempty"` // JSON, redacted
	Error         string    `json:"error,omitempty"`  // redacted
	QueuedAt      time.Time `json:"queued_at"`
	StartedAt     time.Time `json:"started_at"`
	FinishedAt    time.Time `json:"finished_at,omitzero"` // zero while it runs
	Tokens        Usage     `json:"tokens"`
}

// RunStep is one row of _jenab_run_steps.
type RunStep struct {
	Run        id.Run    `json:"run"`
	Seq        int       `json:"seq"` // the order the steps ended in, from 1
	Step       string    `json:"step"`
	Status     RunStatus `json:"status"` // success, failed or skipped
	Attempts   int       `json:"attempts"`
	Items      *int      `json:"items,omitempty"` // for_each: the items it ran for
	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at"`
	Error      string    `json:"error,omitempty"`   // redacted
	Preview    string    `json:"preview,omitempty"` // redacted, at most 2 KB; "" after the retention
	Tokens     Usage     `json:"tokens"`
}

// RunEnd is how a run ended.
type RunEnd struct {
	Status     RunStatus
	Error      string
	FinishedAt time.Time
	Tokens     Usage
}

func checkRun(r Run) error {
	switch {
	case r.ID == "" || r.Pipeline == "" || r.Trigger == "":
		return fault("store: a run needs an ID, a pipeline and a trigger")
	case r.StartedBy.Kind() == "":
		return fault("store: a run needs a source (SPEC 2.5)")
	case r.Status != RunRunning && r.Status != RunSkipped && r.Status != RunFailed && r.Status != RunInterrupted:
		return fault("store: a run starts running, or is recorded skipped, failed or interrupted, not %q", r.Status)
	case r.Status != RunRunning && r.FinishedAt.IsZero():
		return fault("store: a run recorded as %s needs its end", r.Status)
	}
	return nil
}

// StartRun writes a run as it leaves the queue: running, or already over
// (skipped for waiting too long, failed before its first step). It is a
// background request, as all of a run's writes (SPEC 6.6, 7.3).
func (p *ProjectDB) StartRun(ctx context.Context, r Run) error {
	if err := checkRun(r); err != nil {
		return err
	}
	_, err := Do(ctx, p.DB, limit.Background, func(tx *sql.Tx) (struct{}, error) {
		_, err := tx.Exec(`INSERT INTO _jenab_runs (id, pipeline, revision, trigger, started_by, schema_version, status,
			inputs, error, queued_at, started_at, finished_at, input_tokens, output_tokens)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			string(r.ID), r.Pipeline, r.Revision, r.Trigger, string(r.StartedBy), r.SchemaVersion, string(r.Status),
			nullText(r.Inputs), nullText(r.Error), formatTime(r.QueuedAt), formatTime(r.StartedAt), timeOrNull(r.FinishedAt),
			r.Tokens.Input, r.Tokens.Output)
		return struct{}{}, err
	})
	return err
}

// FinishStep writes a step that ended, of a run that is running. A run
// that isn't running any more (marked interrupted when its project was
// opened again) gets no more steps: ErrNotFound.
func (p *ProjectDB) FinishStep(ctx context.Context, s RunStep) error {
	if s.Run == "" || s.Step == "" || s.Seq < 1 {
		return fault("store: a step result needs its run, its step and its place")
	}
	var items any
	if s.Items != nil {
		items = *s.Items
	}
	_, err := Do(ctx, p.DB, limit.Background, func(tx *sql.Tx) (struct{}, error) {
		res, err := tx.Exec(`INSERT INTO _jenab_run_steps (run_id, seq, step_id, status, attempts, items, started_at,
			finished_at, error, preview, input_tokens, output_tokens)
			SELECT ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ? WHERE EXISTS (SELECT 1 FROM _jenab_runs WHERE id = ? AND status = 'running')`,
			string(s.Run), s.Seq, s.Step, string(s.Status), s.Attempts, items, formatTime(s.StartedAt),
			formatTime(s.FinishedAt), nullText(s.Error), nullText(s.Preview), s.Tokens.Input, s.Tokens.Output, string(s.Run))
		if err != nil {
			return struct{}{}, err
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 {
			return struct{}{}, cmp.Or(err, ErrNotFound)
		}
		return struct{}{}, nil
	})
	return err
}

// FinishRun writes how a running run ended. A run that isn't running any
// more (marked interrupted by a recovery meanwhile) is left as it is, and
// so is one that isn't there: ErrNotFound.
func (p *ProjectDB) FinishRun(ctx context.Context, rid id.Run, e RunEnd) error {
	switch e.Status {
	case RunSuccess, RunFailed, RunPartial, RunInterrupted:
	default:
		return fault("store: a run can't end %q", e.Status)
	}
	_, err := Do(ctx, p.DB, limit.Background, func(tx *sql.Tx) (struct{}, error) {
		res, err := tx.Exec(`UPDATE _jenab_runs SET status = ?, error = ?, finished_at = ?, input_tokens = ?, output_tokens = ?
			WHERE id = ? AND status = 'running'`,
			string(e.Status), nullText(e.Error), formatTime(e.FinishedAt), e.Tokens.Input, e.Tokens.Output, string(rid))
		if err != nil {
			return struct{}{}, err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return struct{}{}, fmt.Errorf("%w: no running run %s", ErrNotFound, rid)
		}
		return struct{}{}, nil
	})
	return err
}

// InterruptRuns marks every run still running as interrupted: recovery
// step 2 (SPEC 2.7). The project runs it when it opens, before any run can
// start in it, so a run marked running then belongs to a session that
// ended. Its end is its last step's, or its start. What its steps
// committed stays; Revert run removes it (2.6).
func (p *ProjectDB) InterruptRuns(ctx context.Context) (int, error) {
	return Do(ctx, p.DB, limit.Interactive, func(tx *sql.Tx) (int, error) {
		res, err := tx.Exec(`UPDATE _jenab_runs SET status = 'interrupted',
			error = coalesce(error, 'the app stopped during the run'),
			finished_at = coalesce((SELECT max(s.finished_at) FROM _jenab_run_steps s WHERE s.run_id = _jenab_runs.id), started_at)
			WHERE status = 'running'`)
		if err != nil {
			return 0, err
		}
		n, err := res.RowsAffected()
		return int(n), err
	})
}

const runColumns = `id, pipeline, revision, trigger, started_by, schema_version, status, inputs, error,
	queued_at, started_at, finished_at, input_tokens, output_tokens`

func scanRun(r *sql.Rows) (Run, error) {
	var x Run
	var rid, src, status, queued, started string
	var inputs, errText, finished sql.NullString
	if err := r.Scan(&rid, &x.Pipeline, &x.Revision, &x.Trigger, &src, &x.SchemaVersion, &status, &inputs, &errText,
		&queued, &started, &finished, &x.Tokens.Input, &x.Tokens.Output); err != nil {
		return x, err
	}
	x.ID, x.StartedBy, x.Status, x.Inputs, x.Error = id.Run(rid), id.Source(src), RunStatus(status), inputs.String, errText.String
	var err error
	if x.QueuedAt, err = parseTime(queued); err != nil {
		return x, err
	}
	if x.StartedAt, err = parseTime(started); err != nil {
		return x, err
	}
	if finished.Valid {
		x.FinishedAt, err = parseTime(finished.String)
	}
	return x, err
}

// Run reads one run; ErrNotFound if there is none.
func (p *ProjectDB) Run(ctx context.Context, rid id.Run) (Run, error) {
	rs, err := Query(ctx, p.DB, "SELECT "+runColumns+" FROM _jenab_runs WHERE id = ?", []any{string(rid)}, scanRun)
	if err != nil {
		return Run{}, err
	}
	if len(rs) == 0 {
		return Run{}, fmt.Errorf("%w: no run %s", ErrNotFound, rid)
	}
	return rs[0], nil
}

// Runs lists the newest runs of a pipeline, at most max (all for 0);
// pipeline "" lists every pipeline's.
func (p *ProjectDB) Runs(ctx context.Context, pipeline string, max int) ([]Run, error) {
	q := "SELECT " + runColumns + " FROM _jenab_runs"
	var args []any
	if pipeline != "" {
		q += " WHERE pipeline = ?"
		args = append(args, NormConfigID(pipeline))
	}
	q += " ORDER BY started_at DESC, id DESC"
	if max > 0 {
		q += fmt.Sprintf(" LIMIT %d", max)
	}
	return Query(ctx, p.DB, q, args, scanRun)
}

// RunSteps lists a run's step results in the order they ended.
func (p *ProjectDB) RunSteps(ctx context.Context, rid id.Run) ([]RunStep, error) {
	return Query(ctx, p.DB, `SELECT run_id, seq, step_id, status, attempts, items, started_at, finished_at, error, preview,
		input_tokens, output_tokens FROM _jenab_run_steps WHERE run_id = ? ORDER BY seq`, []any{string(rid)},
		func(r *sql.Rows) (RunStep, error) {
			var s RunStep
			var rid, status, started, finished string
			var items sql.NullInt64
			var errText, preview sql.NullString
			if err := r.Scan(&rid, &s.Seq, &s.Step, &status, &s.Attempts, &items, &started, &finished, &errText, &preview,
				&s.Tokens.Input, &s.Tokens.Output); err != nil {
				return s, err
			}
			s.Run, s.Status, s.Error, s.Preview = id.Run(rid), RunStatus(status), errText.String, preview.String
			if items.Valid {
				n := int(items.Int64)
				s.Items = &n
			}
			var err error
			if s.StartedAt, err = parseTime(started); err != nil {
				return s, err
			}
			s.FinishedAt, err = parseTime(finished)
			return s, err
		})
}

// Retention of the run log (SPEC 6.6): step previews 90 days, runs a year.
// Both are settings (scheduler.run_preview_days, scheduler.run_keep_days).
const (
	RunPreviewKeep = 90 * 24 * time.Hour
	RunKeep        = 365 * 24 * time.Hour
)

// RunCleanReport is what CleanRuns dropped.
type RunCleanReport struct {
	Previews int // step previews cleared
	Runs     int // runs deleted, with their steps
}

// StartedRuns are the pipelines whose runs srcs, messages of a chat,
// started, each once. A run's ID is newer than its message's, so only the
// runs since the first of them are read.
func (p *ProjectDB) StartedRuns(ctx context.Context, srcs []id.Source) ([]string, error) {
	if len(srcs) == 0 {
		return nil, nil
	}
	first := srcs[0].ID()
	for _, s := range srcs {
		first = min(first, s.ID())
	}
	b, err := json.Marshal(srcs)
	if err != nil {
		return nil, err
	}
	return Query(ctx, p.DB, `SELECT DISTINCT pipeline FROM _jenab_runs WHERE id > ? AND started_by IN (SELECT value FROM json_each(?)) ORDER BY pipeline`,
		[]any{first, string(b)}, func(r *sql.Rows) (string, error) {
			var s string
			return s, r.Scan(&s)
		})
}

// CleanRuns clears the step previews of runs that started before
// previewKeep and deletes the runs that started before runKeep, with
// their steps: both go by the run's start, so a run's previews go
// together and a run never outlives its previews' rule by its length. A
// running run is never deleted. 0 means the default. It works in batches,
// so it never holds the writer long (7.4).
func (p *ProjectDB) CleanRuns(ctx context.Context, now time.Time, previewKeep, runKeep time.Duration) (RunCleanReport, error) {
	if previewKeep <= 0 {
		previewKeep = RunPreviewKeep
	}
	if runKeep <= 0 {
		runKeep = RunKeep
	}
	previewCut, runCut := formatTime(now.Add(-previewKeep)), formatTime(now.Add(-runKeep))
	var rep RunCleanReport
	const batch = 500
	for {
		n, err := p.clearPreviews(ctx, previewCut, batch)
		if err != nil {
			return rep, err
		}
		rep.Previews += n
		if n < batch {
			break
		}
	}
	for {
		n, err := Do(ctx, p.DB, limit.Background, func(tx *sql.Tx) (int, error) {
			ids, err := queryTx(tx, `SELECT id FROM _jenab_runs WHERE started_at < ? AND status <> 'running' LIMIT ?`,
				[]any{runCut, batch}, func(r *sql.Rows) (string, error) {
					var s string
					return s, r.Scan(&s)
				})
			if err != nil {
				return 0, err
			}
			for _, rid := range ids {
				if _, err := tx.Exec(`DELETE FROM _jenab_run_steps WHERE run_id = ?`, rid); err != nil {
					return 0, err
				}
				if _, err := tx.Exec(`DELETE FROM _jenab_runs WHERE id = ?`, rid); err != nil {
					return 0, err
				}
			}
			return len(ids), nil
		})
		if err != nil {
			return rep, err
		}
		rep.Runs += n
		if n < batch {
			break
		}
	}
	return rep, nil
}

// clearPreviews clears at most batch step previews of runs that started
// before cut.
func (p *ProjectDB) clearPreviews(ctx context.Context, cut string, batch int) (int, error) {
	return Do(ctx, p.DB, limit.Background, func(tx *sql.Tx) (int, error) {
		res, err := tx.Exec(`UPDATE _jenab_run_steps SET preview = NULL WHERE (run_id, seq) IN (
			SELECT s.run_id, s.seq FROM _jenab_runs r JOIN _jenab_run_steps s ON s.run_id = r.id
			WHERE r.started_at < ? AND s.preview IS NOT NULL LIMIT ?)`, cut, batch)
		if err != nil {
			return 0, err
		}
		n, err := res.RowsAffected()
		return int(n), err
	})
}

func nullText(s string) any {
	if s == "" {
		return nil
	}
	return s
}
