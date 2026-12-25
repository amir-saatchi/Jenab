// Package pipeline runs saved pipelines (SPEC 6): a run's queue, its steps
// in order with if, for_each, retry and timeouts, and the run log. The
// steps themselves are runtimes in the step catalog's slots (Step,
// Register).
package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/limit"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/store"
	"github.com/amir-saatchi/jenab/internal/view"
)

// Trigger is what started a run (SPEC 6.2).
type Trigger string

const (
	TriggerManual   Trigger = "manual"   // the user, or the agent's run_pipeline
	TriggerForm     Trigger = "form"     // a form, a page button or a row action
	TriggerSchedule Trigger = "schedule" // the pipeline's schedule
	TriggerCatchUp  Trigger = "catch_up" // missed scheduled times (catch_up: once)
)

// scheduled reports whether t comes from the schedule: such a run is
// recorded as skipped when the pipeline runs already, where a manual one
// is refused (6.2).
func (t Trigger) scheduled() bool { return t == TriggerSchedule || t == TriggerCatchUp }

func (t Trigger) valid() bool {
	return t == TriggerManual || t == TriggerForm || t.scheduled()
}

// Projects opens projects with a lease; project.Manager is one. A run
// holds its project's lease from its start to its end, so the project
// stays open while a run uses it (2.7).
type Projects interface {
	Open(ctx context.Context, p id.Project) (*project.Project, error)
	// OpenQuietly opens a project for a scheduled run: it doesn't reorder
	// the recent list or send an Activity (2.7).
	OpenQuietly(ctx context.Context, p id.Project) (*project.Project, error)
}

// Publisher gets a run's status whenever it changes: queued, started, at
// each step, and at its end. It must not block.
type Publisher interface{ RunStatus(Status) }

// Deps are the Runner's dependencies.
type Deps struct {
	// Context is the app's: cancelling it at shutdown ends every run as
	// interrupted (Q30 step 2). nil is context.Background.
	Context  context.Context
	Projects Projects
	// Steps is the step catalog, with the runtimes in its slots; nil is
	// view.Steps. Validation uses it too.
	Steps *view.Catalog
	// Validator returns the validator for a project, for the check at a
	// run's start and after a migration (6.6); nil is view.ForProject with
	// Steps.
	Validator func(db *store.ProjectDB) *view.Validator
	// MaxParallel is scheduler.max_parallel_runs (7.6); below 1 is 1.
	// SetMaxParallel changes it.
	MaxParallel int
	// Redactor returns the redaction of a project's secrets: the values of
	// its connections (6.7, P4-07). It is called once per run, and the
	// function it returns at every use: that function must read the
	// project's secrets as they are at that moment, so a secret added or
	// rotated during the run is covered from then on. nil redacts nothing
	// yet.
	Redactor func(p *project.Project) func(string) string
	// Location is the user's time zone, for pipelines without one (6.1);
	// nil is time.Local.
	Location func() *time.Location
	Clock    Clock     // nil is the real clock
	Events   Publisher // nil sends nothing
	// Alerts hears of the ends of scheduled and catch-up runs (SPEC 6.2,
	// P4-11); nil hears nothing, but failures are still stored in
	// _jenab_notifications.
	Alerts Alerts
	// Ended is told of the end of each run a chat started (Request.Source
	// is message:<id>), after its alert and before the run gives its
	// project back; it must not block. A run that ended because its
	// project or the app closes isn't told: the chat looks at the next
	// open. nil tells nothing.
	Ended func(p id.Project, rid id.Run)
	Log   *slog.Logger
}

// Request starts a run.
type Request struct {
	Project  id.Project
	Pipeline string
	Trigger  Trigger
	// Inputs are the run's inputs by name; missing ones take their
	// defaults (6.1).
	Inputs map[string]any
	// Revision is the revision the caller has checked, with its hosts: the
	// run doesn't start when another one is saved by then (ErrRevised). 0
	// is whichever is saved.
	Revision int
	// Source is who started it: message:<id>, form:<view>, user or app.
	// "" is app for a scheduled run and user otherwise.
	Source id.Source
	// Chat is the chat that started it, or "". Source names a message,
	// which Clear or a rewind can take away.
	Chat id.Chat
	// ID is the run's ID, a new one (id.New), for a caller that has to
	// write it down before the run starts, such as a chat's finish notice
	// (8.3); "" lets the runner make it.
	ID id.Run
	// Outside says the inputs may hold values from outside the project, as
	// a row of a table with such values (store.WithOutside): what the run
	// writes counts as such from its first step.
	Outside bool
}

var (
	// ErrClosed is a start after the app began to shut down.
	ErrClosed = errors.New("pipeline: the app is shutting down")
	// ErrReadOnly is a start in a project that is open read-only after
	// damage (2.7).
	ErrReadOnly = errors.New("pipeline: the project is open read-only")
	// ErrRevised is a start of a revision that isn't the saved one any
	// more (Request.Revision).
	ErrRevised = errors.New("pipeline: the pipeline was saved again meanwhile")
)

// RunningError refuses a manual or form run of a pipeline that runs
// already, or waits in the queue (6.2); nothing is queued.
type RunningError struct {
	Pipeline string
	Run      id.Run
	Since    time.Time // when it started, or was queued
}

func (e *RunningError) Error() string {
	return fmt.Sprintf("pipeline: %s is already running since %s", e.Pipeline, e.Since.Format(time.RFC3339))
}

// InputError is a run's input that is missing, unknown or of the wrong
// type.
type InputError struct{ Msg string }

func (e *InputError) Error() string { return "pipeline: " + e.Msg }

// Runner runs pipelines. Its methods are safe for concurrent use.
type Runner struct {
	d     Deps
	clock Clock
	gate  *limit.Gate // max_parallel_runs, first come first served (7.6)

	mu     sync.Mutex
	closed bool
	active map[runKey]*run // queued or running, one per pipeline (6.2)
	byID   map[id.Run]*run
	// past are the last pastMax runs that ended, the oldest first in
	// pastIDs: the run log doesn't have all of Status (Outside).
	past    map[id.Run]Status
	pastIDs []id.Run
	// notStarted is the failure streak of each pipeline whose scheduled
	// runs fail before they start (recordNotStarted). notStartedKeys
	// holds each pipeline's lock for recording one, and the generation
	// a start that ends the streak moves on.
	notStarted     map[runKey]*notStartedRun
	notStartedKeys map[runKey]*notStartedKey
	// recordFails, set by tests, makes the writes of rows of runs that
	// didn't start fail.
	recordFails func() error
	// copyDB makes a dry run's copy; tests replace it.
	copyDB func(context.Context, *store.ProjectDB) (*store.DryCopy, error)
	// tidy counts the dry runs' copies that wait for a step given up on to
	// return, to be removed again (run.discard).
	tidy sync.WaitGroup
	// alerted is the failure last told for each pipeline (alert).
	alerted map[runKey]*alerted
	live    int           // runs started and not yet ended
	idle    chan struct{} // closed when live drops to 0; nil while it is 0

	downOnce sync.Once
	downAt   time.Time // on the runner's clock: shutdownRecord after the app's context ended

	abandoned atomic.Int64 // tries given up on whose goroutines haven't returned
}

type runKey struct {
	project  id.Project
	pipeline string
}

// New returns a Runner.
func New(d Deps) *Runner {
	if d.Context == nil {
		d.Context = context.Background()
	}
	if d.Steps == nil {
		d.Steps = view.Steps
	}
	if d.Location == nil {
		d.Location = func() *time.Location { return time.Local }
	}
	if d.Log == nil {
		d.Log = slog.New(slog.DiscardHandler)
	}
	clock := d.Clock
	if clock == nil {
		clock = realClock{}
	}
	r := &Runner{d: d, clock: clock, gate: limit.NewGate(d.MaxParallel),
		active: map[runKey]*run{}, byID: map[id.Run]*run{}, past: map[id.Run]Status{}, notStarted: map[runKey]*notStartedRun{}, notStartedKeys: map[runKey]*notStartedKey{}, alerted: map[runKey]*alerted{},
		copyDB: func(ctx context.Context, db *store.ProjectDB) (*store.DryCopy, error) { return db.DryCopy(ctx) }}
	// The shutdown's budget for runs starts when the app's context ends,
	// not when a run first records afterwards: a step's grace comes out of
	// it too.
	context.AfterFunc(d.Context, r.markDown)
	return r
}

// markDown sets the shutdown's deadline for the runs' last work, once.
func (r *Runner) markDown() {
	r.downOnce.Do(func() { r.downAt = r.clock.Now().Add(shutdownRecord) })
}

// SetMaxParallel changes max_parallel_runs; it applies at once (7.6).
func (r *Runner) SetMaxParallel(n int) { r.gate.SetSize(n) }

// Slots reports the run slots in use and the runs waiting for one.
func (r *Runner) Slots() limit.GateStats { return r.gate.Stats() }

// validator checks a pipeline before it runs: a saved one, so a rule that
// came after its save doesn't stop it.
func (r *Runner) validator(db *store.ProjectDB) *view.Validator {
	var v *view.Validator
	if r.d.Validator != nil {
		v = r.d.Validator(db)
	} else {
		v = view.ForProject(db)
		v.Steps = r.d.Steps
	}
	v.Saved = true
	return v
}

// Start starts a run and returns its ID at once; the run waits for a slot
// in the queue, then runs in the background.
//   - A pipeline that isn't there is store.ErrNotFound; bad inputs are an
//     *InputError.
//   - When the pipeline runs already, a scheduled or catch-up run is
//     recorded as skipped and its ID returned; a manual or form run is
//     refused with a *RunningError (6.2).
func (r *Runner) Start(ctx context.Context, req Request) (id.Run, error) {
	if !req.Trigger.valid() {
		return "", fmt.Errorf("pipeline: unknown trigger %q", req.Trigger)
	}
	if req.Source == "" {
		req.Source = id.SourceUser
		if req.Trigger.scheduled() {
			req.Source = id.SourceApp
		}
	}
	if r.isClosed() {
		return "", ErrClosed
	}
	proj, err := r.open(ctx, req)
	if err != nil {
		return "", err
	}
	ru, err := r.prepare(ctx, proj, req)
	if err != nil {
		r.recordNotStarted(ctx, proj, req, err)
		proj.Release()
		return "", err
	}
	rid, err := r.launch(ctx, ru, req)
	if err == nil && req.Trigger.scheduled() {
		// It starts again: a streak ends, and a record of a failure
		// under way doesn't put it back.
		k := runKey{req.Project, ru.pl.ID}
		r.mu.Lock()
		delete(r.notStarted, k)
		if nk := r.notStartedKeys[k]; nk != nil {
			nk.gen++
		}
		r.mu.Unlock()
	}
	return rid, err
}

// open opens the request's project: quietly for a scheduled run, which
// the user didn't start (2.7).
func (r *Runner) open(ctx context.Context, req Request) (*project.Project, error) {
	if req.Trigger.scheduled() {
		return r.d.Projects.OpenQuietly(ctx, req.Project)
	}
	return r.d.Projects.Open(ctx, req.Project)
}

// launch starts a prepared run, which holds its project's lease; the
// lease goes back when the run ends, or at once if it doesn't start. A
// dry run doesn't come here: see DryRun.
func (r *Runner) launch(ctx context.Context, ru *run, req Request) (id.Run, error) {
	proj := ru.proj
	k := runKey{req.Project, ru.pl.ID}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		proj.Release()
		return "", ErrClosed
	}
	if a := r.active[k]; a != nil {
		r.mu.Unlock()
		defer proj.Release()
		if !req.Trigger.scheduled() {
			return "", &RunningError{Pipeline: ru.pl.ID, Run: a.id, Since: a.since()}
		}
		// A scheduled run while one runs is recorded, not queued.
		now := r.clock.Now()
		err := ru.db.StartRun(ctx, store.Run{ID: ru.id, Pipeline: ru.pl.ID, Revision: ru.cfg.Revision, Trigger: string(req.Trigger),
			StartedBy: req.Source, SchemaVersion: ru.schema, Status: store.RunSkipped, Inputs: ru.inputsJSON(),
			Error:    fmt.Sprintf("skipped %s: the run from %s was still running", notStarted, a.since().UTC().Format(time.RFC3339)),
			QueuedAt: now, StartedAt: now, FinishedAt: now})
		if err != nil {
			return "", err
		}
		r.d.Log.Info("pipeline: scheduled run skipped, the last one still runs", "project", req.Project, "pipeline", ru.pl.ID, "run", ru.id)
		return ru.id, nil
	}
	ctx2, cancel := context.WithCancelCause(r.d.Context)
	ru.ctx, ru.cancel = ctx2, cancel
	// The project closing ends the run too, as interrupted.
	ru.stopOnClose = context.AfterFunc(proj.Context(), func() { cancel(errProjectClosed) })
	r.active[k], r.byID[ru.id] = ru, ru
	if r.live++; r.idle == nil {
		r.idle = make(chan struct{})
	}
	r.mu.Unlock()
	ru.publish()
	go ru.main()
	return ru.id, nil
}

// prepare reads the pipeline and its inputs for a run that starts. The
// revision read here is the one the run runs, also after waiting in the
// queue: the inputs were checked against it (see run.execute).
func (r *Runner) prepare(ctx context.Context, proj *project.Project, req Request) (*run, error) {
	if proj.ReadOnly() {
		return nil, ErrReadOnly
	}
	cfg, err := proj.DB.Config(ctx, store.KindPipeline, req.Pipeline)
	if err != nil {
		return nil, err
	}
	if req.Revision != 0 && cfg.Revision != req.Revision {
		return nil, ErrRevised
	}
	if cfg.Paused && req.Trigger.scheduled() {
		return nil, ErrPaused // paused between the scheduler's check and here (6.10)
	}
	return r.newRun(ctx, proj, cfg, req)
}

// newRun makes the run of cfg, with its inputs checked. Its db is the
// project's; DryRun swaps it for a copy.
func (r *Runner) newRun(ctx context.Context, proj *project.Project, cfg store.Config, req Request) (*run, error) {
	pl, err := view.ParsePipeline([]byte(cfg.YAML))
	if err != nil || pl == nil {
		return nil, &loadError{pipeline: cfg.ID, err: err}
	}
	loc := r.location(pl)
	now := r.clock.Now()
	inputs, err := resolveInputs(pl, req.Inputs, now.In(loc))
	if err != nil {
		return nil, err
	}
	schema, err := proj.DB.SchemaVersion(ctx)
	if err != nil {
		return nil, err
	}
	redact := noRedact
	if r.d.Redactor != nil {
		if f := r.d.Redactor(proj); f != nil {
			redact = f
		}
	}
	rid := req.ID
	if rid == "" {
		rid = id.Run(id.New())
	}
	ru := &run{r: r, id: rid, proj: proj, db: proj.DB, temp: filepath.Join(proj.Dir, "tmp"), cfg: cfg, pl: pl, loc: loc, trigger: req.Trigger, src: req.Source, chat: req.Chat,
		inputs: inputs, schema: schema, redact: redact, state: stateQueued, queuedAt: now, done: make(chan struct{})}
	ru.runTimeout = durationOr(pl.Timeout, view.DefaultPipelineTimeout)
	ru.outside.Store(req.Outside)
	return ru, nil
}

// location is the pipeline's time zone, or the user's (6.1).
func (r *Runner) location(pl *view.Pipeline) *time.Location {
	if pl.Trigger.Timezone != "" {
		if loc, err := time.LoadLocation(pl.Trigger.Timezone); err == nil {
			return loc
		}
	}
	return r.d.Location()
}

// Stop stops a queued or running run of project p. A queued run ends
// skipped, a running one failed, with "stopped". It reports whether the
// run was found.
func (r *Runner) Stop(p id.Project, rid id.Run) bool {
	r.mu.Lock()
	ru := r.byID[rid]
	r.mu.Unlock()
	if ru == nil || ru.proj.ID != p {
		return false
	}
	ru.cancel(errStopped)
	return true
}

// Running returns the run of a pipeline that is queued or running, if
// there is one.
func (r *Runner) Running(p id.Project, pipeline string) (id.Run, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	ru := r.active[runKey{p, store.NormConfigID(pipeline)}]
	if ru == nil {
		return "", false
	}
	return ru.id, true
}

// Active returns the runs that are queued or running, in every project,
// the oldest first: the bottom bar's running pipelines (P4-11).
func (r *Runner) Active() []Status {
	r.mu.Lock()
	runs := slices.Collect(maps.Values(r.byID))
	r.mu.Unlock()
	out := make([]Status, 0, len(runs))
	for _, ru := range runs {
		if st := ru.status(); !st.Done() {
			out = append(out, st)
		}
	}
	slices.SortFunc(out, func(a, b Status) int {
		if c := a.QueuedAt.Compare(b.QueuedAt); c != 0 {
			return c
		}
		return strings.Compare(string(a.Run), string(b.Run))
	})
	return out
}

// Status reports a run: from the runner while it is queued or runs and for
// a while after, else from the run log. A run that ended before the app
// started counts as one with values from outside, as nobody knows.
func (r *Runner) Status(ctx context.Context, p id.Project, rid id.Run) (Status, error) {
	r.mu.Lock()
	ru := r.byID[rid]
	past, ended := r.past[rid]
	r.mu.Unlock()
	if ru != nil && ru.proj.ID == p {
		return ru.status(), nil
	}
	if ended && past.Project == p {
		return past, nil
	}
	proj, err := r.d.Projects.OpenQuietly(ctx, p) // a look isn't the user opening it
	if err != nil {
		return Status{}, err
	}
	defer proj.Release()
	row, err := proj.DB.Run(ctx, rid)
	if err != nil {
		return Status{}, err
	}
	st := Status{Project: p, Run: row.ID, Pipeline: row.Pipeline, Trigger: Trigger(row.Trigger), StartedBy: row.StartedBy,
		State: string(row.Status), QueuedAt: row.QueuedAt, StartedAt: row.StartedAt, FinishedAt: row.FinishedAt,
		Error: row.Error, Tokens: row.Tokens, Outside: true}
	return st, nil
}

// WaitRun waits until a run has ended, or ctx ends, and returns its
// status.
func (r *Runner) WaitRun(ctx context.Context, p id.Project, rid id.Run) (Status, error) {
	r.mu.Lock()
	ru := r.byID[rid]
	r.mu.Unlock()
	if ru != nil && ru.proj.ID == p {
		select {
		case <-ru.done:
			return ru.status(), nil
		case <-ctx.Done():
			return ru.status(), ctx.Err()
		}
	}
	return r.Status(ctx, p, rid)
}

// Wait returns once every run has ended, or when ctx ends.
func (r *Runner) Wait(ctx context.Context) error {
	r.mu.Lock()
	idle := r.idle
	r.mu.Unlock()
	if idle == nil {
		return nil
	}
	select {
	case <-idle:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// done counts a run's end, for Wait.
func (r *Runner) done() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.live--; r.live == 0 {
		close(r.idle)
		r.idle = nil
	}
}

// downLeft is what is left of the shutdown's budget for the runs' last
// work (shutdownRecord from when the app's context ended, on the runner's
// clock); ok is false while the app runs. The AfterFunc in New sets the
// start; a call that comes first, right after the cancel, sets it here.
func (r *Runner) downLeft() (time.Duration, bool) {
	if r.d.Context.Err() == nil {
		return 0, false
	}
	r.markDown()
	return max(r.downAt.Sub(r.clock.Now()), 0), true
}

// grace is how long a try may take to return once its context ended:
// abandonGrace, or less once the app shuts down, so the fence and the
// final records still fit in the shutdown's budget. It leaves them at
// least half of what is left.
func (r *Runner) grace() time.Duration {
	if left, ok := r.downLeft(); ok {
		return min(abandonGrace, left/2)
	}
	return abandonGrace
}

// Abandoned reports the tries given up on whose goroutines are still
// running, for the runtime panel. Nothing bounds it: a step that never
// returns keeps its goroutine until the app exits.
func (r *Runner) Abandoned() int { return int(r.abandoned.Load()) }

// Refuse stops new runs from starting, for the shutdown (Q30 step 1).
// Runs already queued or running go on until the app's context ends.
func (r *Runner) Refuse() {
	r.mu.Lock()
	r.closed = true
	r.mu.Unlock()
}

func (r *Runner) isClosed() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.closed
}

// pastMax is how many ended runs the runner remembers.
const pastMax = 200

// ended takes a run out of the runner.
func (r *Runner) ended(ru *run) {
	r.mu.Lock()
	k := runKey{ru.proj.ID, ru.pl.ID}
	if r.active[k] == ru {
		delete(r.active, k)
	}
	delete(r.byID, ru.id)
	if st := ru.status(); st.Done() {
		r.past[ru.id] = st
		if r.pastIDs = append(r.pastIDs, ru.id); len(r.pastIDs) > pastMax {
			delete(r.past, r.pastIDs[0])
			r.pastIDs = r.pastIDs[1:]
		}
	}
	r.mu.Unlock()
}

// Status is a run's state for the tools, the scheduler and the page.
type Status struct {
	Project   id.Project `json:"project"`
	Run       id.Run     `json:"run"`
	Pipeline  string     `json:"pipeline"`
	Trigger   Trigger    `json:"trigger"`
	StartedBy id.Source  `json:"started_by"`
	Chat      id.Chat    `json:"-"` // Request.Chat; the run log doesn't have it
	// State is queued, running, or how it ended: success, failed, partial,
	// skipped or interrupted.
	State string `json:"state"`
	// Step is the step that runs, its place from 1 and the pipeline's
	// steps, while it runs.
	Step       string      `json:"step,omitempty"`
	StepN      int         `json:"step_n,omitempty"`
	Steps      int         `json:"steps,omitempty"`
	QueuedAt   time.Time   `json:"queued_at"`
	StartedAt  time.Time   `json:"started_at,omitzero"`
	FinishedAt time.Time   `json:"finished_at,omitzero"`
	Error      string      `json:"error,omitempty"`
	Tokens     store.Usage `json:"tokens"`
	// Outside: the run had values from outside the project, which Error can
	// quote. The run log doesn't have it (see Runner.Status).
	Outside bool `json:"-"`
}

// Done reports whether the run has ended.
func (s Status) Done() bool { return s.State != stateQueued && s.State != string(store.RunRunning) }

const stateQueued = "queued"

// resolveInputs checks the given inputs against the pipeline's and fills
// in the defaults; a date takes the filters' forms (today-7d) and becomes
// an ISO date in the pipeline's zone, as of now.
func resolveInputs(pl *view.Pipeline, given map[string]any, now time.Time) (map[string]any, error) {
	for _, name := range slices.Sorted(maps.Keys(given)) {
		if _, ok := pl.Inputs[name]; !ok {
			return nil, &InputError{fmt.Sprintf("%s has no input %q", pl.ID, name)}
		}
	}
	out := make(map[string]any, len(pl.Inputs))
	for _, name := range slices.Sorted(maps.Keys(pl.Inputs)) {
		in := pl.Inputs[name]
		v, ok := given[name]
		if !ok || v == nil {
			if in.Default == nil {
				return nil, &InputError{fmt.Sprintf("%s needs the input %s", pl.ID, name)}
			}
			v = in.Default
		}
		bad := func() error {
			return &InputError{fmt.Sprintf("the input %s is a %s; %v is not", name, in.Type, v)}
		}
		switch in.Type {
		case "string":
			if _, ok := v.(string); !ok {
				return nil, bad()
			}
		case "number":
			switch n := v.(type) {
			case int:
				v = int64(n)
			case int64, float64:
			case json.Number:
				if i, err := n.Int64(); err == nil {
					v = i
				} else if f, err := n.Float64(); err == nil {
					v = f
				} else {
					return nil, bad()
				}
			default:
				return nil, bad()
			}
		case "boolean":
			if _, ok := v.(bool); !ok {
				return nil, bad()
			}
		case "date":
			switch d := v.(type) {
			case string:
				t, ok := view.RelativeDate(d, now)
				if !ok {
					return nil, bad()
				}
				v = t.Format(time.DateOnly)
			case time.Time:
				v = d.In(now.Location()).Format(time.DateOnly)
			default:
				return nil, bad()
			}
		}
		out[name] = v
	}
	return out, nil
}

// CheckInputs checks inputs given for a run of pl as its start will: their
// names and types, and that none is missing. The error is an *InputError.
func (r *Runner) CheckInputs(pl *view.Pipeline, given map[string]any) error {
	_, err := resolveInputs(pl, given, r.clock.Now().In(r.location(pl)))
	return err
}

// durationOr parses a Go duration, or def when s is "" or doesn't parse.
func durationOr(s, def string) time.Duration {
	if s != "" {
		if d, err := time.ParseDuration(s); err == nil && d > 0 {
			return d
		}
	}
	d, _ := time.ParseDuration(def)
	return d
}
