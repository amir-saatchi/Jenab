package pipeline

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"

	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/limit"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/store"
	"github.com/amir-saatchi/jenab/internal/view"
)

// DryRequest asks for a dry run (SPEC 6.8).
type DryRequest struct {
	Project id.Project
	// YAML is the pipeline to try, saved or not. Without it, Pipeline is
	// the ID of a saved one.
	YAML     string
	Pipeline string
	Inputs   map[string]any
	Source   id.Source // who asked; "" is the user
	Outside  bool      // as Request.Outside
}

// DryResult is how a dry run ended, with its steps as the run log has
// them: redacted previews, errors and tokens.
type DryResult struct {
	Status
	Steps []store.RunStep
}

// DryRun runs a pipeline on a copy of the project's database and returns
// when it has ended and the copy is gone. The network and the LLM calls
// are real; what the steps write, put in the bucket or notify stays in the
// copy. The run is in no list, sends no events, tells no alert and has no
// row in the project's run log, and it may go on beside a real run of the
// same pipeline. It waits for a run slot like any run (7.6), and copies
// only then, so there are never more copies than slots.
//
// The caller has validated the YAML and asked for its hosts: a run can't
// ask. A run that failed is a result, not an error; an error is a dry run
// that didn't start, or that ctx, the project or the app ended.
func (r *Runner) DryRun(ctx context.Context, req DryRequest) (DryResult, error) {
	if req.Source == "" {
		req.Source = id.SourceUser
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return DryResult{}, ErrClosed
	}
	// Counted like a run, so the shutdown waits until the copy is gone.
	if r.live++; r.idle == nil {
		r.idle = make(chan struct{})
	}
	r.mu.Unlock()
	defer r.done()
	proj, err := r.d.Projects.Open(ctx, req.Project)
	if err != nil {
		return DryResult{}, err
	}
	defer proj.Release()
	if proj.ReadOnly() {
		return DryResult{}, ErrReadOnly
	}
	ru, err := r.prepareDry(ctx, proj, req)
	if err != nil {
		return DryResult{}, err
	}
	var cancel context.CancelCauseFunc
	ru.ctx, cancel = context.WithCancelCause(r.d.Context)
	ru.cancel = cancel
	defer cancel(context.Canceled)
	defer context.AfterFunc(proj.Context(), func() { cancel(errProjectClosed) })()
	defer context.AfterFunc(ctx, func() { cancel(context.Cause(ctx)) })()
	return ru.dryRun()
}

// prepareDry makes the run of a dry run, on the project's db until it has
// its copy: a wrong input or a missing pipeline shows before that.
func (r *Runner) prepareDry(ctx context.Context, proj *project.Project, req DryRequest) (*run, error) {
	var cfg store.Config
	if req.YAML == "" {
		var err error
		if cfg, err = proj.DB.Config(ctx, store.KindPipeline, req.Pipeline); err != nil {
			return nil, err
		}
	} else {
		pl, err := view.ParsePipeline([]byte(req.YAML))
		if err != nil || pl == nil {
			return nil, &loadError{pipeline: "the pipeline", err: err}
		}
		cfg = store.Config{Kind: store.KindPipeline, ID: pl.ID, Title: pl.Description, YAML: req.YAML}
	}
	ru, err := r.newRun(ctx, proj, cfg, Request{Project: req.Project, Pipeline: cfg.ID, Trigger: TriggerManual, Inputs: req.Inputs, Source: req.Source, Outside: req.Outside})
	if err != nil {
		return nil, err
	}
	ru.dry = true
	return ru, nil
}

// dryRun is main for a dry run, in the caller's goroutine.
func (ru *run) dryRun() (res DryResult, err error) {
	r := ru.r
	defer ru.proj.Report(ru)()
	defer close(ru.done)
	qctx, stop := timeout(ru.ctx, r.clock, ru.runTimeout, errQueueTimeout)
	release, err := r.gate.Acquire(qctx, limit.Background)
	cause := context.Cause(qctx)
	stop()
	if err != nil {
		if errors.Is(cause, errQueueTimeout) {
			return res, fmt.Errorf("pipeline: the dry run %w (%s): at most %d runs run at once", ErrDryWaited, ru.runTimeout, r.gate.Stats().Size)
		}
		return res, cause
	}
	defer release()
	// The copy holds the slot, so it gets no longer than the run itself.
	cctx, stop := timeout(ru.ctx, r.clock, ru.runTimeout, ErrDryCopySlow)
	cp, err := r.copyDB(cctx, ru.proj.DB)
	cause = context.Cause(cctx)
	stop()
	if err != nil {
		switch {
		case errors.Is(cause, ErrDryCopySlow):
			return res, fmt.Errorf("pipeline: %w (%s)", ErrDryCopySlow, ru.runTimeout)
		case cause != nil:
			return res, cause
		}
		return res, err
	}
	defer ru.discard(cp)
	ru.db, ru.temp = cp.ProjectDB, cp.Dir
	ru.executeSafely()
	res.Status = ru.status()
	r.d.Log.Info("pipeline: dry run ended", "project", ru.proj.ID, "pipeline", ru.pl.ID, "run", ru.id, "status", res.State,
		"input_tokens", res.Tokens.Input, "output_tokens", res.Tokens.Output)
	if ru.ctx.Err() != nil && res.State != string(store.RunSuccess) {
		return res, context.Cause(ru.ctx)
	}
	rec, done := ru.record()
	defer done()
	if res.Steps, err = cp.RunSteps(rec, ru.id); err != nil {
		return res, fmt.Errorf("pipeline: the dry run's steps can't be read: %w", err)
	}
	return res, nil
}

// ErrDryCopySlow is a dry run whose copy took longer than the pipeline's
// timeout.
var ErrDryCopySlow = errors.New("the copy of the project took longer than the pipeline's timeout")

// ErrDryWaited is a dry run that got no run slot within the pipeline's
// timeout.
var ErrDryWaited = errors.New("waited too long for a free run slot")

// executeSafely is execute, with a panic of the runner's recorded.
func (ru *run) executeSafely() {
	defer func() {
		if p := recover(); p != nil {
			ru.r.d.Log.Error("pipeline: the runner panicked", "run", ru.id,
				"panic", ru.redact(fmt.Sprint(p)), "stack", ru.redact(string(debug.Stack())))
			ru.recordPanic(fmt.Sprintf("the runner failed: %v", p))
		}
	}()
	ru.execute()
}

// discard removes the copy. A step given up on may still have a file in it
// open, or put one there later, so then the folder is removed again once
// that step has returned; what is left then goes at the project's next
// open.
func (ru *run) discard(cp *store.DryCopy) {
	rec, done := ru.record()
	defer done()
	err := cp.Discard(rec)
	if err != nil {
		ru.r.d.Log.Warn("pipeline: a dry run's copy can't be removed yet", "run", ru.id, "err", err)
	} else if !ru.gaveUp {
		return
	}
	ru.r.tidy.Add(1)
	go func() {
		defer ru.r.tidy.Done()
		ru.late.Wait()
		if err := cp.Discard(context.Background()); err != nil {
			ru.r.d.Log.Warn("pipeline: a dry run's copy stays until the project's next open", "run", ru.id, "err", err)
		}
	}()
}
