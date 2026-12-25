package pipeline

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/expr"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/limit"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/store"
	"github.com/amir-saatchi/jenab/internal/view"
)

// Why a run's context ended (context.Cause).
var (
	errStopped       = errors.New("stopped by the user")
	errRunTimeout    = errors.New("the run timed out")
	errQueueTimeout  = errors.New("the run waited too long for a slot")
	errStepTimeout   = errors.New("the step timed out")
	errProjectClosed = errors.New("the project closed")
)

// ErrSchemaChanged is a write step's error when a migration during the run
// left the remaining steps invalid (6.6); its text starts schema_changed.
var ErrSchemaChanged = errors.New("schema_changed")

// SchemaChangedError is ErrSchemaChanged with the validation errors.
type SchemaChangedError struct {
	From, To int      // the schema versions
	Issues   []string // the errors in the remaining steps, as SPEC 10 writes them
	More     int      // errors left out of Issues
}

func (e *SchemaChangedError) Error() string {
	s := fmt.Sprintf("schema_changed: a migration changed the schema during the run (version %d to %d), and the steps left don't pass validation: %s",
		e.From, e.To, strings.Join(e.Issues, "; "))
	if e.More > 0 {
		s += fmt.Sprintf(" (and %d more)", e.More)
	}
	return s
}

func (e *SchemaChangedError) Is(target error) bool { return target == ErrSchemaChanged }

// DefaultBackoff is a retry's first wait when the step names none.
const DefaultBackoff = 10 * time.Second

// maxBackoff caps a retry's wait, the first one included: it doubles with
// each retry. The wait counts toward the run's timeout, so a backoff
// longer than what is left of it ends the run with the run's timeout.
const maxBackoff = time.Hour

// recordTimeout bounds a write to the run log, which goes on after the
// run's context ended, so a stopped or interrupted run is still recorded.
const recordTimeout = 30 * time.Second

// shutdownRecord bounds a run's last work once the app shuts down: the
// grace its step gets, the fence and the final records all end within it,
// inside the shutdown's wait for runs (lifecycle.WaitTimeout, 5 s). A run
// that doesn't make it is marked interrupted at the next open (2.7).
const shutdownRecord = 4 * time.Second

// abandonGrace is how long a try may take to return once its context
// ended. Past it the runner gives up on the try: see Step.Run.
const abandonGrace = 2 * time.Second

// maxSchemaMoves bounds the tries a write step gets again, without using
// a retry, when a migration that leaves it valid lands between its check
// and its first write. The try's work before that write (an HTTP or LLM
// call) runs again too, so it is once.
const maxSchemaMoves = 1

// run is one run, from Start to its end.
type run struct {
	r    *Runner
	id   id.Run
	proj *project.Project
	// db is what the run reads, writes and logs to: proj.DB, or for a dry
	// run (6.8) a copy of it, which the run's steps get as Input.DB. temp
	// is Input.Temp.
	db         *store.ProjectDB
	temp       string
	dry        bool // a dry run (DryRun): no events, no alert
	cfg        store.Config
	pl         *view.Pipeline
	loc        *time.Location
	trigger    Trigger
	src        id.Source
	chat       id.Chat
	inputs     map[string]any
	schema     int // the schema version the steps were last checked against
	redact     func(string) string
	runTimeout time.Duration
	// hosts and names are Input.Hosts and Input.Names.
	hosts, names []string

	ctx         context.Context
	cancel      context.CancelCauseFunc
	stopOnClose func() bool
	unreport    func()
	done        chan struct{}
	seq         int // step rows written
	// outside: the run has values from outside the project, so what it
	// writes marks its tables (Step.Inside, Request.Outside).
	outside atomic.Bool
	logged  bool // the run's row was written (or tried)
	// late are the tries given up on that haven't returned.
	late   sync.WaitGroup
	gaveUp bool // there was one; only the run's goroutine uses it

	mu           sync.Mutex
	state        string // queued, running, or how it ended
	queuedAt     time.Time
	startedAt    time.Time
	finishedAt   time.Time
	lastActivity time.Time
	stepID       string
	stepN        int
	stepLimit    time.Duration
	tokens       store.Usage
	errText      string
}

// stepResult is how a step ended.
type stepResult struct {
	status   store.RunStatus // success, failed or skipped
	out      Output
	err      error
	attempts int
	items    *int
	tokens   store.Usage
	started  time.Time
	// keep says a failed step's out holds what it did: the items of a
	// for_each before the one that failed.
	keep bool
}

// main runs the run: the queue, then the steps, then the record. It holds
// the project's lease until the end.
func (ru *run) main() {
	r := ru.r
	ru.unreport = ru.proj.Report(ru)
	defer func() {
		if p := recover(); p != nil {
			r.d.Log.Error("pipeline: the runner panicked", "run", ru.id,
				"panic", ru.redact(fmt.Sprint(p)), "stack", ru.redact(string(debug.Stack())))
			ru.recordPanic(fmt.Sprintf("the runner failed: %v", p))
		}
		ru.stopOnClose()
		ru.cancel(context.Canceled)
		r.ended(ru)
		ru.unreport()
		if ru.logged {
			func() {
				rec, done := ru.record()
				defer done()
				r.alert(rec, ru.proj, ru.db, ru.status())
			}()
		}
		if r.d.Ended != nil && ru.src.Kind() == "message" && ru.proj.Context().Err() == nil && r.d.Context.Err() == nil {
			r.d.Ended(ru.proj.ID, ru.id)
		}
		ru.proj.Release()
		close(ru.done)
		ru.publish()
		r.done()
	}()
	release, ok := ru.queue()
	if !ok {
		return
	}
	defer release()
	ru.execute()
}

// record is the context of a write to the run log: recordTimeout, or once
// the app shuts down what is left of shutdownRecord.
func (ru *run) record() (context.Context, context.CancelFunc) {
	if left, ok := ru.r.downLeft(); ok {
		return context.WithTimeout(context.Background(), left)
	}
	return context.WithTimeout(context.Background(), recordTimeout)
}

// notStarted ends the texts of runs that ended before their steps began.
const notStarted = "before the run started"

// queue waits for a run slot (7.6). A run that waits longer than its
// pipeline's timeout is recorded as skipped (6.2).
func (ru *run) queue() (release func(), ok bool) {
	r := ru.r
	qctx, cancel := timeout(ru.ctx, r.clock, ru.runTimeout, errQueueTimeout)
	defer cancel()
	release, err := r.gate.Acquire(qctx, limit.Background)
	if err == nil {
		return release, true
	}
	status, msg := store.RunInterrupted, "the app stopped "+notStarted
	switch cause := context.Cause(qctx); {
	case errors.Is(cause, errQueueTimeout):
		status = store.RunSkipped
		msg = fmt.Sprintf("skipped %s: it waited longer than its timeout (%s) for a free run slot, and at most %d runs run at once (scheduler.max_parallel_runs)",
			notStarted, ru.runTimeout, r.gate.Stats().Size)
	case errors.Is(cause, errStopped):
		status, msg = store.RunSkipped, "stopped by the user "+notStarted
	case errors.Is(cause, errProjectClosed):
		msg = "the project closed " + notStarted
	}
	ru.recordOnce(status, msg)
	return nil, false
}

// recordOnce writes the row of a run that ends without having run its
// steps: it never left the queue, or failed before its first step.
func (ru *run) recordOnce(status store.RunStatus, msg string) {
	r := ru.r
	now := r.clock.Now()
	ru.mu.Lock()
	if ru.startedAt.IsZero() {
		ru.startedAt = now
	}
	ru.mu.Unlock()
	row := ru.row(status, msg, now)
	rec, done := ru.record()
	defer done()
	err := ru.db.StartRun(rec, row)
	// Set only once the row is written: a panic before it leaves logged
	// false, so recordPanic writes the row itself.
	ru.logged = err == nil
	ru.logWrite("the run", "", err)
	ru.ended(status, msg)
}

// recordPanic records a run whose runner panicked: its end if its row is
// written, else the row itself, failed. A second panic while it records
// is logged and dropped, so the deferred cleanup in main still runs.
func (ru *run) recordPanic(msg string) {
	defer func() {
		if p := recover(); p != nil {
			ru.r.d.Log.Error("pipeline: the runner panicked again while recording a panic", "run", ru.id, "panic", ru.redact(fmt.Sprint(p)))
		}
	}()
	if ru.logged {
		ru.recordEnd(store.RunFailed, msg)
	} else {
		ru.recordOnce(store.RunFailed, msg)
	}
}

// row is the run's _jenab_runs row.
func (ru *run) row(status store.RunStatus, msg string, finished time.Time) store.Run {
	ru.mu.Lock()
	defer ru.mu.Unlock()
	x := store.Run{ID: ru.id, Pipeline: ru.pl.ID, Revision: ru.cfg.Revision, Trigger: string(ru.trigger), StartedBy: ru.src,
		SchemaVersion: ru.schema, Status: status, Inputs: ru.inputsJSON(), Error: cut(ru.redact(msg), MaxError),
		QueuedAt: ru.queuedAt, StartedAt: ru.startedAt, Tokens: ru.tokens}
	if status != store.RunRunning {
		x.FinishedAt = finished
	}
	return x
}

// inputsJSON is the inputs as the run log keeps them: each text redacted
// before it is encoded, so a secret JSON would escape is still found.
func (ru *run) inputsJSON() string {
	if len(ru.inputs) == 0 {
		return ""
	}
	return redactedJSON(ru.inputs, ru.redact, 0)
}

// execute runs the steps of a run that has its slot.
//
// It runs the revision that was saved when the run was started (Start
// read it, and checked the inputs against it), even if the pipeline was
// saved again while the run waited in the queue; the run log names that
// revision. A migration while it waited is caught here: the schema
// version is read again and the revision validated against the schema as
// it is now.
func (ru *run) execute() {
	r := ru.r
	db := ru.db
	now := r.clock.Now()
	ru.mu.Lock()
	ru.state, ru.startedAt, ru.lastActivity = string(store.RunRunning), now, now
	ru.mu.Unlock()
	if v, err := db.SchemaVersion(ru.ctx); err == nil {
		ru.schema = v
	}
	_, res, err := r.validator(db).Pipeline(ru.ctx, []byte(ru.cfg.YAML))
	if err == nil && res.OK() && ru.ctx.Err() != nil {
		err = context.Cause(ru.ctx) // stopped while it was checked
	}
	if err != nil || !res.OK() {
		status, msg := store.RunFailed, ""
		switch {
		case ru.ctx.Err() != nil:
			status, msg = ru.endOf(context.Cause(ru.ctx))
		case err != nil:
			msg = "the pipeline can't be checked: " + err.Error()
		default:
			msg = "the pipeline doesn't pass validation: " + issues(res.Errors(), res.MoreErrors)
		}
		ru.recordOnce(status, msg)
		return
	}
	ru.hosts, ru.names = res.Hosts, res.Names
	// Every host the pipeline writes out is still approved, before a step
	// has written anything (6.7): an approval can be taken back, and an
	// undo can bring back a config whose hosts were never asked for.
	if hosts, err := db.Unapproved(ru.ctx, "host", res.Hosts); err != nil || len(hosts) > 0 {
		status, msg := store.RunFailed, "the pipeline calls "+strings.Join(hosts, ", ")+
			", not approved for this project; a run can't ask for it: save the pipeline again in a chat to ask"
		switch {
		case ru.ctx.Err() != nil:
			status, msg = ru.endOf(context.Cause(ru.ctx))
		case err != nil:
			msg = "the pipeline's hosts can't be checked: " + err.Error()
		}
		ru.recordOnce(status, msg)
		return
	}
	// So does a pipeline that takes websites from its data, unless no one
	// was ever asked: it was saved before the app asked for that.
	if res.DataHosts {
		a, asked, err := db.LatestApproval(ru.ctx, chat.DataHosts, store.NormConfigID(ru.pl.ID))
		if err != nil || asked && a.Answer != chat.GrantAlways {
			status, msg := store.RunFailed, "the pipeline opens websites it finds in its data, and the user denied that. "+
				"To allow it, save or run it in a chat, which asks"
			switch {
			case ru.ctx.Err() != nil:
				status, msg = ru.endOf(context.Cause(ru.ctx))
			case err != nil:
				msg = "the pipeline's approval can't be checked: " + err.Error()
			}
			ru.recordOnce(status, msg)
			return
		}
	}
	rec, done := ru.record()
	err = db.StartRun(rec, ru.row(store.RunRunning, "", time.Time{}))
	done()
	ru.logged = err == nil
	if err != nil {
		ru.logWrite("the run", "", err)
		ru.ended(store.RunFailed, "the run log can't be written: "+err.Error())
		return
	}
	ru.publish()
	ctx, cancel := timeout(ru.ctx, r.clock, ru.runTimeout, errRunTimeout)
	defer cancel()
	status, msg := ru.steps(ctx)
	ru.recordEnd(status, msg)
}

// recordEnd writes how a running run ended.
func (ru *run) recordEnd(status store.RunStatus, msg string) {
	r := ru.r
	ru.mu.Lock()
	tokens := ru.tokens
	ru.mu.Unlock()
	rec, done := ru.record()
	defer done()
	err := ru.db.FinishRun(rec, ru.id, store.RunEnd{Status: status, Error: cut(ru.redact(msg), MaxError),
		FinishedAt: r.clock.Now(), Tokens: tokens})
	ru.logWrite("the run's end", "", err)
	ru.ended(status, msg)
}

// logWrite logs a run-log write that failed. ErrNotFound means the run
// isn't running in the log any more: its project was opened again and
// marked it interrupted (2.7), which is expected, not an error.
func (ru *run) logWrite(what, step string, err error) {
	switch {
	case err == nil:
	case errors.Is(err, store.ErrNotFound):
		ru.r.d.Log.Debug("pipeline: the run log no longer has the run as running", "run", ru.id, "write", what, "step", step)
	default:
		ru.r.d.Log.Warn("pipeline: the run log can't be written", "run", ru.id, "write", what, "step", step, "err", ru.redact(err.Error()))
	}
}

// ended sets the run's final state and logs it.
func (ru *run) ended(status store.RunStatus, msg string) {
	ru.mu.Lock()
	ru.state, ru.finishedAt, ru.errText = string(status), ru.r.clock.Now(), cut(ru.redact(msg), MaxError)
	ru.stepID, ru.stepN = "", 0
	ru.mu.Unlock()
	ru.r.d.Log.Info("pipeline: run ended", "project", ru.proj.ID, "pipeline", ru.pl.ID, "run", ru.id,
		"trigger", ru.trigger, "status", status, "err", ru.redact(msg))
}

// endOf is how a run ends when its context ended with cause.
func (ru *run) endOf(cause error) (store.RunStatus, string) {
	switch {
	case errors.Is(cause, errStopped):
		return store.RunFailed, "stopped by the user"
	case errors.Is(cause, errRunTimeout):
		return store.RunFailed, fmt.Sprintf("the run took longer than its timeout (%s)", ru.runTimeout)
	case errors.Is(cause, errProjectClosed):
		return store.RunInterrupted, "the project closed during the run"
	}
	return store.RunInterrupted, "the app stopped during the run"
}

// steps runs the steps in order (6.3) and says how the run ended.
func (ru *run) steps(ctx context.Context) (store.RunStatus, string) {
	r := ru.r
	outputs := map[string]any{}
	var failed []string
	for i := range ru.pl.Steps {
		st := &ru.pl.Steps[i]
		if ctx.Err() != nil {
			return ru.endOf(context.Cause(ctx))
		}
		ru.setStep(i, st)
		res := ru.step(ctx, i, st, outputs)
		ru.mu.Lock()
		ru.tokens.Add(res.tokens)
		ru.mu.Unlock()
		// A stop, the run's timeout or the shutdown ends the run only when
		// it cut a step short: a step that finished counts, the last one
		// too, and the loop's check ends the run before the next step.
		cutShort := res.status == store.RunFailed && ctx.Err() != nil
		ru.seq++
		row := store.RunStep{Run: ru.id, Seq: ru.seq, Step: st.ID, Status: res.status, Attempts: res.attempts, Items: res.items,
			StartedAt: res.started, FinishedAt: r.clock.Now(), Tokens: res.tokens}
		switch {
		case cutShort:
			_, msg := ru.endOf(context.Cause(ctx))
			row.Error = msg
		case res.err != nil:
			row.Error = cut(ru.redact(res.err.Error()), MaxError)
		}
		if res.status == store.RunSuccess || res.keep {
			row.Preview = preview(res.out, ru.redact)
		}
		rec, done := ru.record()
		ru.logWrite("a step", st.ID, ru.db.FinishStep(rec, row))
		done()
		if cutShort {
			return ru.endOf(context.Cause(ctx))
		}
		switch res.status {
		case store.RunSuccess:
			outputs[st.ID] = res.out.Values
		case store.RunFailed:
			if res.keep {
				// A for_each that failed on an item keeps the items before
				// it, which later steps can read with continue_on_error.
				outputs[st.ID] = res.out.Values
			}
			if st.ContinueOnError || ru.pl.OnError == "continue" {
				failed = append(failed, st.ID)
				continue
			}
			return store.RunFailed, fmt.Sprintf("step %s failed: %s", st.ID, res.err)
		}
		ru.publish()
	}
	switch len(failed) {
	case 0:
		return store.RunSuccess, ""
	case 1:
		return store.RunPartial, "step " + failed[0] + " failed"
	}
	return store.RunPartial, "steps " + strings.Join(failed, ", ") + " failed"
}

// step runs one step: its if, its for_each, and its tries.
func (ru *run) step(ctx context.Context, i int, st *view.PipelineStep, outputs map[string]any) (res stepResult) {
	r := ru.r
	res.started = r.clock.Now()
	fail := func(err error) stepResult {
		res.status, res.err = store.RunFailed, err
		return res
	}
	rt, ok := r.d.Steps.Runtime(st.Use).(Step)
	if !ok || rt.Run == nil {
		return fail(fmt.Errorf("the step %s can't run in this version yet", st.Use))
	}
	// outputs grows after this step; an evaluation that timed out may still
	// read its Env, so each step gets a map of its own (expr.Env).
	env, err := expr.NewEnv(expr.Vars{Steps: maps.Clone(outputs), Inputs: ru.inputs})
	if err != nil {
		return fail(err)
	}
	cfg := expr.Config{Location: ru.loc, Now: r.clock.Now}
	perKeys := r.d.Steps.PerItem(st.Use)
	with := map[string]any{}
	per := map[string]*expr.Template{}
	for k, v := range st.With {
		if !slices.Contains(perKeys, k) {
			with[k] = v
			continue
		}
		t, err := expr.CompileTemplate(v, cfg)
		if err != nil {
			return fail(err)
		}
		per[k] = t
	}
	withT, err := expr.CompileTemplate(with, cfg)
	if err != nil {
		return fail(err)
	}
	var ifT, eachT *expr.Template
	if st.If != nil {
		if ifT, err = expr.CompileTemplate(st.If, cfg); err != nil {
			return fail(err)
		}
	}
	if st.ForEach != nil {
		if eachT, err = expr.CompileTemplate(st.ForEach, cfg); err != nil {
			return fail(err)
		}
	}
	stepLimit := durationOr(st.Timeout, view.DefaultStepTimeout)
	once := func(env *expr.Env, item any, hasItem bool, index int) (Output, error) {
		v, err := withT.EvalStart(ctx, env)
		if err != nil {
			return Output{}, err
		}
		w, _ := v.(map[string]any)
		in := Input{Project: ru.proj, DB: ru.db, Temp: ru.temp, Dry: ru.dry, Run: ru.id, Pipeline: ru.pl.ID, Step: st.ID, Use: st.Use,
			Source: id.SourceOf("run", string(ru.id)), Priority: limit.Background, With: w, Written: st.With, Hosts: ru.hosts, Names: ru.names, PerItem: per, Env: env,
			Item: item, HasItem: hasItem, ItemIndex: index, Redact: ru.redact, Now: r.clock.Now, Log: r.d.Log}
		out, attempts, tokens, err := ru.tries(ctx, i, st, rt, in, stepLimit)
		res.attempts += attempts
		res.tokens.Add(tokens)
		if err != nil {
			return out, err
		}
		// Outputs must be JSON-like, for later steps' expressions.
		if _, err := expr.NewEnv(expr.Vars{Steps: map[string]any{st.ID: out.Values}}); err != nil {
			return out, fmt.Errorf("the step gave an output expressions can't read: %w", err)
		}
		return out, nil
	}

	if eachT == nil {
		if ifT != nil {
			run, err := evalIf(ctx, ifT, env)
			if err != nil {
				return fail(err)
			}
			if !run {
				res.status = store.RunSkipped
				return res
			}
		}
		out, err := once(env, nil, false, 0)
		if err != nil {
			return fail(err)
		}
		out.Tokens = res.tokens
		res.status, res.out = store.RunSuccess, out
		return res
	}

	v, err := eachT.EvalStart(ctx, env)
	if err != nil {
		return fail(err)
	}
	list, ok := v.([]any)
	if !ok {
		return fail(fmt.Errorf("for_each gave %s, not a list", kindOf(v)))
	}
	// The items run in order; the first one that fails fails the step, and
	// the items after it don't run. The step's output then keeps each and
	// count for the items before it: their writes are committed, and a
	// later step can read them when the step continues on error (6.3).
	each := make([]any, 0, len(list))
	var previews []string
	previewLen := 0
	done := func(status store.RunStatus, err error) stepResult {
		count := len(each)
		res.items = &count
		res.status, res.err, res.keep = status, err, status == store.RunFailed
		res.out = Output{Values: map[string]any{"each": each, "count": int64(count)}, Tokens: res.tokens,
			Preview: strings.Join(previews, "\n")}
		return res
	}
	size := 0 // of the items' outputs, about
	for n, item := range list {
		if ctx.Err() != nil {
			return done(store.RunFailed, context.Cause(ctx))
		}
		itemErr := func(err error) stepResult { return done(store.RunFailed, fmt.Errorf("item %d: %w", n+1, err)) }
		ienv, err := env.WithItem(item)
		if err != nil {
			return itemErr(err)
		}
		if ifT != nil {
			run, err := evalIf(ctx, ifT, ienv)
			if err != nil {
				return itemErr(err)
			}
			if !run {
				continue // a skipped item has no entry in each (6.3)
			}
		}
		out, err := once(ienv, item, true, n)
		if err != nil {
			return itemErr(err)
		}
		if size += sizeOf(out.Values); size > maxEachSize {
			return itemErr(fmt.Errorf("the outputs of the items so far are over %d MB, the most a for_each keeps; use fewer items", maxEachSize>>20))
		}
		entry := make(map[string]any, len(out.Values)+1)
		maps.Copy(entry, out.Values)
		entry["item"] = item
		each = append(each, entry)
		// The items' own previews make the step's, as far as one shows.
		if out.Preview != "" && previewLen <= PreviewMax {
			p := truncate(out.Preview, leafMax)
			previews = append(previews, p)
			previewLen += len(p) + 1
		}
	}
	return done(store.RunSuccess, nil)
}

// maxEachSize is the most memory the items of one for_each may keep in
// their outputs, about: an http.get can give 5 MB for each item.
var maxEachSize = 100 << 20

// sizeOf is about how many bytes of memory the JSON-like v takes, beside
// the interface that holds it: rather more than less. Measured with Go
// 1.27 on 64 bits, a map[string]any takes 48 bytes when empty, 336 with 1
// to 8 entries, and then 41 to 92 for each entry, their keys' text not
// counted. A slice that grew has room for up to twice its values.
func sizeOf(v any) int {
	n := 8
	switch v := v.(type) {
	case string:
		n += 16 + len(v)
	case []any:
		n += 24 + 32*len(v)
		for _, x := range v {
			n += sizeOf(x)
		}
	case map[string]any:
		n += 48
		switch {
		case len(v) > 8:
			n += 92 * len(v)
		case len(v) > 0:
			n += 288
		}
		for k, x := range v {
			n += 8 + len(k) + sizeOf(x)
		}
	}
	return n
}

// evalIf evaluates an if: it must give true or false.
func evalIf(ctx context.Context, t *expr.Template, env *expr.Env) (bool, error) {
	v, err := t.EvalStart(ctx, env)
	if err != nil {
		return false, fmt.Errorf("if: %w", err)
	}
	b, ok := v.(bool)
	if !ok {
		return false, fmt.Errorf("if gave %s, not true or false", kindOf(v))
	}
	return b, nil
}

// tries runs step i until it succeeds, up to its retries, waiting the
// backoff between tries; the wait doubles with each retry, up to
// maxBackoff. Each try has the step's timeout of its own.
//
// Before each try of a write step the schema version is read: if a
// migration ran, the steps left are validated again, and errors fail the
// step with schema_changed (6.6). The try's writes then carry the version
// it was checked against (store.SchemaGuard), so a migration that lands
// between the check and a write fails that write, in the write's own
// transaction, with nothing written. If the steps are still valid after
// it and the try had written nothing yet, the try runs once more without
// using a retry; if it had written (a write of many chunks cut between
// two, or an earlier write of the same try), running it again could write
// that twice, so the error is a failure like any other, under the step's
// retries.
func (ru *run) tries(ctx context.Context, i int, st *view.PipelineStep, rt Step, in Input, stepLimit time.Duration) (Output, int, store.Usage, error) {
	r := ru.r
	retries, backoff := 0, DefaultBackoff
	if st.Retry != nil {
		retries = st.Retry.Max
		backoff = durationOr(st.Retry.Backoff, DefaultBackoff.String())
	}
	var tokens store.Usage
	used, moves := 0, 0 // retries used; tries again after a migration
	for a := 1; ; a++ {
		if rt.Writes {
			if err := ru.checkSchema(ctx, i); err != nil {
				return Output{}, a - 1, tokens, err
			}
		}
		sctx, sc := newStepClock(ctx, r.clock, stepLimit, errStepTimeout)
		// Each try gets an Input of its own: a try given up on may still
		// read the one it has.
		tin := in
		tin.Attempt, tin.Hold = a, sc.hold
		ru.tryStarted(stepLimit)
		res := ru.try(sctx, rt, &tin, rt.Writes)
		out, err := res.out, res.err
		timedOut := errors.Is(context.Cause(sctx), errStepTimeout)
		sc.stop()
		tokens.Add(out.Tokens)
		if err == nil {
			return out, a, tokens, nil
		}
		if ctx.Err() != nil {
			return out, a, tokens, err
		}
		switch {
		case res.abandoned:
			return out, a, tokens, Permanent(fmt.Errorf("the step took longer than its timeout (%s) and didn't stop when asked, so it was given up", stepLimit))
		case timedOut:
			msg := fmt.Sprintf("the step took longer than its timeout (%s)", stepLimit)
			// A page may have waited for others to be read (web.PageWaitError).
			var w interface {
				error
				Waited() string
			}
			if errors.As(err, &w) {
				msg += ": " + w.Waited()
			}
			err = errors.New(msg)
		case errors.Is(err, store.ErrSchemaMoved) && !res.wrote && moves < maxSchemaMoves:
			moves++
			r.d.Log.Info("pipeline: a migration landed before a step's write; checking again", "run", ru.id, "step", st.ID)
			continue
		}
		if IsPermanent(err) || used >= retries {
			return out, a, tokens, err
		}
		wait := min(backoff, maxBackoff)
		for range used {
			wait = min(wait*2, maxBackoff)
		}
		used++
		r.d.Log.Info("pipeline: step failed, retrying", "run", ru.id, "step", st.ID, "try", a, "wait", wait, "err", ru.redact(err.Error()))
		ru.waiting()
		if err := sleep(ctx, r.clock, wait); err != nil {
			return out, a, tokens, context.Cause(ctx)
		}
	}
}

// errGivenUp fails the writes of a try the runner gave up on.
var errGivenUp = errors.New("pipeline: the step was given up, so its writes are refused")

// tryResult is how one try ended.
type tryResult struct {
	out       Output
	err       error
	abandoned bool // given up on: see try
	wrote     bool // a write of the try committed
}

// try runs one try in a goroutine of its own, so a step that ignores its
// context can't hold the run: once sctx ends, the try has its grace
// (Runner.grace: abandonGrace, less at the shutdown) to return. Past it
// the runner gives up on it: it refuses the try's writes from then on,
// waits on the writer until the writes it had already started have ended,
// and returns. The try's goroutine is left to end on its own; its result,
// if it ever comes, is dropped and only logged, and nothing it writes
// afterwards reaches the database (the guard below fails it in the write's
// own transaction). A result within the grace is the try's result, as if
// it had come in time, with the writes it made until then.
//
// The guard and the fence are on the run's db: for a dry run (6.8), the
// copy. If the fence times out (the writer is stuck behind a long
// request), a write the writer had already taken can still commit after
// the try was given up on; the log line says so.
func (ru *run) try(sctx context.Context, rt Step, in *Input, writes bool) tryResult {
	r := ru.r
	var off, wrote atomic.Bool
	wctx := store.WithWriteGuard(sctx, func(*sql.Tx) error {
		if off.Load() {
			return errGivenUp
		}
		return nil
	})
	if writes {
		wctx = store.WithWriteGuard(wctx, store.SchemaGuard(ru.schema))
	}
	wctx = store.WithCommitHook(wctx, func() { wrote.Store(true) })
	if !rt.Inside {
		ru.outside.Store(true)
	}
	if ru.outside.Load() {
		wctx = store.WithOutside(wctx)
	}
	wctx, reads := store.WatchReads(wctx)
	resc := make(chan tryResult, 1)
	go func() {
		out, err := call(wctx, rt, in)
		if reads.Outside() {
			// Before the result is out: a later step has its values, and an
			// error's text can quote a row.
			ru.outside.Store(true)
		}
		resc <- tryResult{out: out, err: err}
	}()
	ended := func(res tryResult) tryResult {
		res.wrote = wrote.Load()
		return res
	}
	select {
	case res := <-resc:
		return ended(res)
	case <-sctx.Done():
	}
	grace := r.grace()
	graceUp := make(chan struct{})
	t := r.clock.AfterFunc(grace, func() { close(graceUp) })
	defer t.Stop()
	select {
	case res := <-resc:
		return ended(res)
	case <-graceUp:
	}
	off.Store(true)
	rec, done := ru.record()
	defer done()
	// The fence runs on the writer after every write it had taken, so once
	// it returns no write of the try can commit any more.
	if err := ru.db.Fence(rec); err != nil {
		r.d.Log.Warn("pipeline: a step given up on can't be fenced off the writer; a write it had started may still commit",
			"run", ru.id, "step", in.Step, "err", ru.redact(err.Error()))
	}
	n := r.abandoned.Add(1)
	ru.late.Add(1)
	ru.gaveUp = true
	r.d.Log.Warn("pipeline: a step didn't stop within its grace after its context ended; given up on it",
		"run", ru.id, "step", in.Step, "try", in.Attempt, "cause", context.Cause(sctx), "grace", grace, "abandoned", n)
	go func() {
		defer ru.late.Done()
		res := <-resc
		n := r.abandoned.Add(-1)
		r.d.Log.Info("pipeline: a step given up on has returned; its result is dropped", "run", ru.id, "step", in.Step,
			"try", in.Attempt, "err", res.err != nil, "abandoned", n)
	}()
	return tryResult{abandoned: true, err: context.Cause(sctx), wrote: wrote.Load()}
}

// call runs one try, turning a panic into a permanent error. The panic's
// value and stack are redacted in the log, as everything the run records.
func call(ctx context.Context, rt Step, in *Input) (out Output, err error) {
	defer func() {
		if p := recover(); p != nil {
			in.Log.Error("pipeline: a step panicked", "run", in.Run, "step", in.Step,
				"panic", in.Redact(fmt.Sprint(p)), "stack", in.Redact(string(debug.Stack())))
			out, err = Output{}, Permanent(fmt.Errorf("the step failed: %v", p))
		}
	}()
	return rt.Run(ctx, in)
}

// checkSchema checks, before step i writes, whether a migration ran since
// the steps were last checked. If one did, the steps from i on are
// validated again: still valid, the run goes on; else the step fails with
// schema_changed (6.6).
func (ru *run) checkSchema(ctx context.Context, i int) error {
	db := ru.db
	v, err := db.SchemaVersion(ctx)
	if err != nil {
		return err
	}
	if v == ru.schema {
		return nil
	}
	_, res, err := ru.r.validator(db).Pipeline(ctx, []byte(ru.cfg.YAML))
	if err != nil {
		return err
	}
	var left []string
	for _, is := range res.Errors() {
		if stepIndex(is.Path) >= i {
			left = append(left, is.String())
		}
	}
	if len(left) == 0 {
		ru.r.d.Log.Info("pipeline: the schema changed during the run; the steps left still pass", "run", ru.id, "from", ru.schema, "to", v)
		ru.schema = v
		return nil
	}
	e := &SchemaChangedError{From: ru.schema, To: v, Issues: left}
	const show = 10
	if len(e.Issues) > show {
		e.More, e.Issues = len(e.Issues)-show, e.Issues[:show]
	}
	return Permanent(e)
}

// stepIndex is the step an issue's path is in (/steps/2/with/table is 2);
// -1 for one outside the steps.
func stepIndex(path string) int {
	rest, ok := strings.CutPrefix(path, "/steps/")
	if !ok {
		return -1
	}
	n, _, _ := strings.Cut(rest, "/")
	i, err := strconv.Atoi(n)
	if err != nil {
		return -1
	}
	return i
}

// issues writes validation errors on one line.
func issues(is []view.Issue, more int) string {
	const show = 10
	var parts []string
	for n, i := range is {
		if n == show {
			more += len(is) - show
			break
		}
		parts = append(parts, i.String())
	}
	s := strings.Join(parts, "; ")
	if more > 0 {
		s += fmt.Sprintf(" (and %d more)", more)
	}
	return s
}

// kindOf names a value's kind for an error.
func kindOf(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case bool:
		return "a boolean"
	case string:
		return "text"
	case int64, float64, int:
		return "a number"
	case []any:
		return "a list"
	case map[string]any:
		return "an object"
	}
	return fmt.Sprintf("%T", v)
}

// ---- state, for Status, the runtime panel and the Publisher ----

func (ru *run) since() time.Time {
	ru.mu.Lock()
	defer ru.mu.Unlock()
	if !ru.startedAt.IsZero() {
		return ru.startedAt
	}
	return ru.queuedAt
}

func (ru *run) setStep(i int, st *view.PipelineStep) {
	ru.mu.Lock()
	ru.stepID, ru.stepN, ru.lastActivity = st.ID, i+1, ru.r.clock.Now()
	ru.mu.Unlock()
	ru.publish()
}

func (ru *run) tryStarted(d time.Duration) {
	ru.mu.Lock()
	ru.stepLimit, ru.lastActivity = d, ru.r.clock.Now()
	ru.mu.Unlock()
}

func (ru *run) waiting() {
	ru.mu.Lock()
	ru.stepLimit, ru.lastActivity = 0, ru.r.clock.Now()
	ru.mu.Unlock()
}

func (ru *run) status() Status {
	ru.mu.Lock()
	defer ru.mu.Unlock()
	return Status{Project: ru.proj.ID, Run: ru.id, Pipeline: ru.pl.ID, Trigger: ru.trigger, StartedBy: ru.src, Chat: ru.chat, State: ru.state,
		Step: ru.stepID, StepN: ru.stepN, Steps: len(ru.pl.Steps), QueuedAt: ru.queuedAt, StartedAt: ru.startedAt,
		FinishedAt: ru.finishedAt, Error: ru.errText, Tokens: ru.tokens, Outside: ru.outside.Load()}
}

// Status is the run as project.Reporter: the runtime panel's line (8.4).
func (ru *run) Status() []project.Status {
	ru.mu.Lock()
	defer ru.mu.Unlock()
	title := ru.pl.ID
	if ru.dry {
		title += " (dry run)"
	}
	st := project.Status{ID: string(ru.id), Kind: "run", Title: title, State: ru.state, Started: ru.queuedAt,
		LastActivity: ru.lastActivity, Err: ru.errText}
	if ru.state == string(store.RunRunning) {
		st.Started, st.Limit = ru.startedAt, ru.stepLimit
		if ru.stepN > 0 {
			st.Progress = fmt.Sprintf("step %d of %d: %s", ru.stepN, len(ru.pl.Steps), ru.stepID)
		}
	}
	if st.LastActivity.IsZero() {
		st.LastActivity = st.Started
	}
	return []project.Status{st}
}

func (ru *run) publish() {
	if ru.r.d.Events != nil && !ru.dry {
		ru.r.d.Events.RunStatus(ru.status())
	}
}
