package pipeline

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/store"
)

// ErrPaused refuses a scheduled or catch-up start of a pipeline whose
// schedule the user paused (SPEC 6.10); manual and form runs still work.
var ErrPaused = errors.New("pipeline: the schedule is paused")

// loadError is a pipeline whose saved YAML doesn't load any more.
type loadError struct {
	pipeline string
	err      error
}

func (e *loadError) Error() string {
	return fmt.Sprintf("pipeline: %s doesn't load: %v", e.pipeline, e.err)
}

func (e *loadError) Unwrap() error { return e.err }

// RecordSkipped records a scheduled time that didn't run as a skipped run,
// with why as its text: a time missed with catch_up: skip (SPEC 6.2). The
// row is stamped with the scheduled time at, so the run log keeps the
// missed times in their order. Its trigger is req.Trigger, schedule. It
// runs nothing and takes no slot; a paused pipeline is ErrPaused.
func (r *Runner) RecordSkipped(ctx context.Context, req Request, at time.Time, why string) (id.Run, error) {
	if !req.Trigger.scheduled() {
		return "", fmt.Errorf("pipeline: only a scheduled time is recorded skipped, not %q", req.Trigger)
	}
	if req.Source == "" {
		req.Source = id.SourceApp
	}
	if r.isClosed() {
		return "", ErrClosed
	}
	proj, err := r.d.Projects.OpenQuietly(ctx, req.Project)
	if err != nil {
		return "", err
	}
	defer proj.Release()
	if proj.ReadOnly() {
		return "", ErrReadOnly
	}
	cfg, err := proj.DB.Config(ctx, store.KindPipeline, req.Pipeline)
	if err != nil {
		return "", err
	}
	if cfg.Paused {
		return "", ErrPaused // paused between the scheduler's check and here (6.10)
	}
	return r.record(ctx, proj, cfg, req, store.RunSkipped, why, at)
}

// notStartedEvery is how often a failure that repeats gets a row: the
// first, then one an hour while the same failure (same text, same
// revision) goes on, saying how many it stands for. An every-minute
// schedule with a lasting input error writes 25 rows a day, not 1,440.
const notStartedEvery = time.Hour

// notStartedRun is a pipeline's streak of scheduled runs that failed
// before they started.
type notStartedRun struct {
	text     string    // the row's text without the count
	revision int       // the pipeline's revision it failed on
	rowAt    time.Time // when the last row was written
	n        int       // the same failure since that row, without rows of their own
	warned   bool      // a row that couldn't be written was warned about
}

// sameFailures is how a row says how many unrecorded failures it stands
// for besides itself; NotStartedFailures reads it back.
const sameFailures = "; the same failure %d more times since %s"

// NotStartedFailures is how many scheduled runs a failed-before-start row
// stands for: itself, and the same failures since the row before that
// weren't recorded each. A count of consecutive failures (SPEC 6.2's flag
// after three) adds these up over the newest failed rows.
func NotStartedFailures(text string) int {
	i := strings.LastIndex(text, "; the same failure ")
	if i < 0 || !strings.HasPrefix(text, "failed "+notStarted+": ") {
		return 1
	}
	var n int
	var since string
	if _, err := fmt.Sscanf(text[i:], sameFailures, &n, &since); err != nil {
		return 1
	}
	return n + 1
}

// recordNotStarted records a scheduled run that couldn't start, as a
// failed run with the reason (6.2): its inputs don't resolve, or the
// pipeline doesn't load. The user sees why in the run log, and the
// scheduler's next start counts from it. A failure that repeats gets a
// row at most every notStartedEvery, with the count of those between
// (kept here until then). Other errors (paused, gone, read-only, shutting
// down) leave no row.
func (r *Runner) recordNotStarted(ctx context.Context, proj *project.Project, req Request, cause error) {
	var in *InputError
	var ld *loadError
	if !req.Trigger.scheduled() || !(errors.As(cause, &in) || errors.As(cause, &ld)) {
		return
	}
	cfg, err := proj.DB.Config(ctx, store.KindPipeline, req.Pipeline)
	if err != nil {
		r.d.Log.Debug("pipeline: scheduled run that couldn't start not recorded", "project", req.Project, "pipeline", req.Pipeline, "err", err)
		return
	}
	text := "failed " + notStarted + ": " + strings.TrimPrefix(cause.Error(), "pipeline: ")
	now := r.clock.Now()
	k := runKey{req.Project, cfg.ID}
	r.mu.Lock()
	st := r.notStarted[k]
	same := st != nil && st.text == text && st.revision == cfg.Revision
	if same && now.Sub(st.rowAt) < notStartedEvery && !now.Before(st.rowAt) {
		st.n++
		r.mu.Unlock()
		return
	}
	why := text
	if same && st.n > 0 {
		why += fmt.Sprintf(sameFailures, st.n, timeText(st.rowAt.UTC()))
	}
	warned := same && st.warned
	r.notStarted[k] = &notStartedRun{text: text, revision: cfg.Revision, rowAt: now, warned: warned}
	r.mu.Unlock()
	if _, err := r.record(ctx, proj, cfg, req, store.RunFailed, why, now); err != nil {
		level := slog.LevelWarn
		r.mu.Lock()
		if st := r.notStarted[k]; st != nil {
			if st.warned {
				level = slog.LevelDebug
			}
			st.warned = true
		}
		r.mu.Unlock()
		r.d.Log.Log(ctx, level, "pipeline: scheduled run that couldn't start not recorded", "project", req.Project, "pipeline", req.Pipeline, "err", err)
	}
}

// record writes a run that is over before it started.
func (r *Runner) record(ctx context.Context, proj *project.Project, cfg store.Config, req Request, status store.RunStatus, why string, at time.Time) (id.Run, error) {
	schema, err := proj.DB.SchemaVersion(ctx)
	if err != nil {
		return "", err
	}
	if req.Source == "" {
		req.Source = id.SourceApp
	}
	rid := id.Run(id.New())
	err = proj.DB.StartRun(ctx, store.Run{ID: rid, Pipeline: cfg.ID, Revision: cfg.Revision, Trigger: string(req.Trigger),
		StartedBy: req.Source, SchemaVersion: schema, Status: status, Error: why,
		QueuedAt: at, StartedAt: at, FinishedAt: at})
	if err != nil {
		return "", err
	}
	return rid, nil
}

// timeText is a scheduled time as run texts show it: RFC 3339 in the
// pipeline's zone, so the offset says which of two repeated times it was.
func timeText(t time.Time) string { return t.Format(time.RFC3339) }
