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
// first, then one an hour while the same failure (the same failureKey,
// so its times and IDs may differ, on the same revision) goes on,
// saying how many it stands for. An every-minute schedule with a lasting
// input error writes 25 rows a day, not 1,440.
const notStartedEvery = time.Hour

// notStartedRun is a pipeline's streak of scheduled runs that failed
// before they started.
type notStartedRun struct {
	key      string    // failureKey of the failure
	revision int       // the pipeline's revision it failed on
	rowAt    time.Time // when the last row was written; zero before one was
	since    time.Time // the first failure without a row, while rowAt is zero
	n        int       // the same failures since rowAt (or since), without rows of their own
	warned   bool      // a row that couldn't be written was warned about
}

// notStartedKey is a pipeline's lock for recording a run that couldn't
// start (one at a time per pipeline, so a slow project doesn't hold up
// another's), and the generation a start that ends its streak moves on.
// r.mu guards gen.
type notStartedKey struct {
	lock chan struct{}
	gen  uint64
}

// notStartedSlot is k's lock and generation, made if it has none. The
// generation is read here, when the failure begins to be recorded: a
// start that works after that, while the record waits for the lock or
// reads the pipeline, ends the streak too.
func (r *Runner) notStartedSlot(k runKey) (*notStartedKey, uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	nk := r.notStartedKeys[k]
	if nk == nil {
		nk = &notStartedKey{lock: make(chan struct{}, 1)}
		r.notStartedKeys[k] = nk
	}
	return nk, nk.gen
}

// lockNotStarted takes nk's lock, or gives up when ctx ends. It returns
// the unlock.
func lockNotStarted(ctx context.Context, nk *notStartedKey) (func(), bool) {
	select {
	case nk.lock <- struct{}{}:
		return func() { <-nk.lock }, true
	case <-ctx.Done():
		return nil, false
	}
}

// notStartedCurrent reports whether no start ended k's streak since gen,
// and the pipeline wasn't forgotten (ForgetPipeline). r.mu is held.
func (r *Runner) notStartedCurrent(k runKey, nk *notStartedKey, gen uint64) bool {
	return r.notStartedKeys[k] == nk && nk.gen == gen
}

// ForgetPipeline drops what the runner keeps of a pipeline's runs that
// couldn't start, once the pipeline is deleted or unscheduled; an empty
// pipeline drops the whole project's (the scheduler's dropProject). A
// record under way finishes, and keeps nothing.
func (r *Runner) ForgetPipeline(p id.Project, pipeline string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for k := range r.notStartedKeys {
		if k.project == p && (pipeline == "" || k.pipeline == pipeline) {
			delete(r.notStartedKeys, k)
		}
	}
	for k := range r.notStarted {
		if k.project == p && (pipeline == "" || k.pipeline == pipeline) {
			delete(r.notStarted, k)
		}
	}
}

// from is when the failures without a row began to count.
func (st *notStartedRun) from() time.Time {
	if st.rowAt.IsZero() {
		return st.since
	}
	return st.rowAt
}

// NotStartedFailures is how many scheduled runs a failed-before-start row
// stands for: itself, and the same failures since the row before that
// weren't recorded each. store.FailureStreak adds these up over the
// newest failed rows for SPEC 6.2's flag after three failures.
func NotStartedFailures(text string) int { return store.NotStartedFailures(text) }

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
	// A scheduled and a catch-up start of one pipeline can come from
	// different goroutines: the count, the streak read and the row are
	// one step, so two of them don't both write the flag's row. A start
	// that works from here on moves the generation on, and this record
	// then leaves no streak behind.
	k := runKey{req.Project, req.Pipeline}
	nk, gen := r.notStartedSlot(k)
	cfg, err := proj.DB.Config(ctx, store.KindPipeline, req.Pipeline)
	if err != nil {
		r.d.Log.Debug("pipeline: scheduled run that couldn't start not recorded", "project", req.Project, "pipeline", req.Pipeline, "err", err)
		return
	}
	text := store.NotStartedText + strings.TrimPrefix(cause.Error(), "pipeline: ")
	key := failureKey(store.RunFailed, text)
	unlock, ok := lockNotStarted(ctx, nk)
	if !ok {
		return
	}
	defer unlock()
	now := r.clock.Now()
	r.mu.Lock()
	st := r.notStarted[k]
	r.mu.Unlock()
	same := st != nil && st.key == key && st.revision == cfg.Revision
	if same && !st.rowAt.IsZero() && now.Sub(st.rowAt) < notStartedEvery && !now.Before(st.rowAt) {
		// The runs without a row of their own still count toward the
		// flag: the rail hears the count at once (a quiet alert), and
		// the run that reaches the flag gets its row now, so the flag
		// is told when it happens.
		pending := st.n + 1
		recorded, err := proj.DB.FailureStreak(ctx, cfg.ID, "")
		if err != nil || recorded >= store.FlagAfter || recorded+pending < store.FlagAfter {
			r.mu.Lock()
			st.n = pending
			r.mu.Unlock()
			if err == nil && r.d.Alerts != nil {
				r.d.Alerts.RunAlert(Alert{Project: req.Project, ProjectName: proj.Name, Pipeline: cfg.ID, Trigger: req.Trigger,
					State: store.RunFailed, At: now, Error: text, Failures: recorded + pending, Before: recorded + pending - 1, Quiet: true})
			}
			return
		}
	}
	n, from := 0, now
	if same {
		n, from = st.n, st.from()
	}
	why := store.NotStartedRow(text, n, timeText(from.UTC()))
	rid, err := r.record(ctx, proj, cfg, req, store.RunFailed, why, now)
	if err != nil {
		// No row: this run is one more without one, and the next
		// tries again; the streak so far stays.
		r.mu.Lock()
		if !same {
			st = &notStartedRun{key: key, revision: cfg.Revision, since: now}
		}
		if r.notStartedCurrent(k, nk, gen) {
			r.notStarted[k] = st
		}
		st.n++
		level := slog.LevelWarn
		if st.warned {
			level = slog.LevelDebug
		}
		st.warned = true
		r.mu.Unlock()
		r.d.Log.Log(ctx, level, "pipeline: scheduled run that couldn't start not recorded", "project", req.Project, "pipeline", req.Pipeline, "err", err)
		return
	}
	r.mu.Lock()
	if r.notStartedCurrent(k, nk, gen) {
		r.notStarted[k] = &notStartedRun{key: key, revision: cfg.Revision, rowAt: now, warned: same && st.warned}
	}
	r.mu.Unlock()
	r.alert(ctx, proj, proj.DB, Status{Project: req.Project, Run: rid, Pipeline: cfg.ID, Trigger: req.Trigger,
		StartedBy: req.Source, State: string(store.RunFailed), QueuedAt: now, StartedAt: now, FinishedAt: now, Error: why})
}

// record writes a run that is over before it started.
func (r *Runner) record(ctx context.Context, proj *project.Project, cfg store.Config, req Request, status store.RunStatus, why string, at time.Time) (id.Run, error) {
	r.mu.Lock()
	fails := r.recordFails
	r.mu.Unlock()
	if f := fails; f != nil && status == store.RunFailed {
		if err := f(); err != nil {
			return "", err
		}
	}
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
