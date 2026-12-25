package pipeline

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/amir-saatchi/jenab/internal/expr"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/limit"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/store"
	"github.com/amir-saatchi/jenab/internal/view"
)

// Step is a step's runtime (SPEC 6.5). It lives in the slot of its step
// type in the catalog (view.Catalog.SetRuntime); Register puts it there.
// The steps themselves come with P4-04 to P4-08.
type Step struct {
	// Run runs the step once: for one item of a for_each, and once per
	// try. ctx ends at the step's timeout, the run's timeout, a stop or the
	// app's shutdown, and Run must honour it: return soon after it ends,
	// and pass it to every call that can wait. A try that hasn't returned
	// within its grace after ctx ended (2 s, less at the shutdown) is given
	// up on: the step fails (or the run ends, for a stop, the run's timeout
	// or the shutdown), the try's writes through ctx are refused from then
	// on, and whatever it returns later is dropped. Its goroutine stays
	// until Run returns. A try that returns within the grace keeps the
	// writes it made until then, a partial write included: the run log
	// records the step as failed, and its writes carry run:<id>, so Revert
	// run undoes them.
	//
	// Run must not hold a transaction across a network call, an LLM call
	// or any wait: each write is its own request to the project's writer
	// (SPEC 6.6, 7.4), made with ctx, through Input.DB.
	Run func(ctx context.Context, in *Input) (Output, error)
	// Writes marks a step that writes to the project (the db.* steps).
	// Before each try the runner reads the schema version and, if a
	// migration ran meanwhile, validates the remaining steps again; errors
	// fail the step with schema_changed (6.6). The try's writes through
	// ctx carry the version it was checked against, and a write after a
	// migration fails in its own transaction with store.ErrSchemaMoved,
	// writing nothing. If the try had written nothing yet, the runner
	// checks again and runs it once more without using a retry (its work
	// before the write, such as an HTTP call, runs again); if it had, the
	// error counts like any other. A write of many chunks can still be cut
	// between two chunks, as any request can (store.ProjectDB.Insert).
	//
	// A write step with retries must be safe to run again after a try that
	// wrote part of its work: insert with on_conflict, or write what is
	// missing, so a retry doesn't write twice.
	Writes bool
	// Inside says that all the step gives comes from its input and the
	// project's tables: it fetches nothing and reads no file. Once a step
	// without it has started, whatever the run writes counts as rows from
	// outside the project, and marks its table (store.WithOutside,
	// TASK-093). A step that isn't sure leaves it out.
	Inside bool
}

// Register puts s in the slot of the step name in cat.
func Register(cat *view.Catalog, name string, s Step) error {
	if s.Run == nil {
		return fmt.Errorf("pipeline: the step %s needs a Run", name)
	}
	return cat.SetRuntime(name, s)
}

// Input is what a step gets for one try.
type Input struct {
	Project *project.Project
	// DB is the database the step reads and writes. Steps use it, never
	// Project.DB: for a dry run it is a copy of the project's (6.8).
	DB *store.ProjectDB
	// Temp is the folder for a step's own temporary files: the project's
	// tmp/, or for a dry run the copy's folder, which goes after it.
	Temp string
	// Dry: the run is a dry run (6.8). What a step writes through DB goes
	// away with the copy; a step that reaches anything else in the app,
	// such as the desktop's notifications, must leave it out.
	Dry      bool
	Run      id.Run
	Pipeline string
	Step     string // the step's ID
	Use      string // its step type, as http.get
	// Source is run:<id>: every write the step makes carries it, so
	// Revert run can undo it (SPEC 2.5, 2.6).
	Source id.Source
	// Priority is Background: a run's writes wait behind interactive ones
	// (7.3).
	Priority limit.Priority
	// With is the step's with, evaluated, but for its per-item fields.
	With map[string]any
	// Written is the step's with as the pipeline writes it, its
	// expressions not evaluated: a URL's host needs approval when it is
	// written out, and only then (6.7). It is read, never changed.
	Written map[string]any
	// Hosts are the hosts the pipeline writes out, and Names those it
	// writes without a URL (view.Result): a request that gets one of them
	// from an expression needs its approval too.
	Hosts, Names []string
	// PerItem are the per-item fields (transform.map's fields,
	// transform.filter's condition), compiled; the step evaluates them with
	// Template.EvalEach and Env.
	PerItem map[string]*expr.Template
	// Env is what the step's expressions read: earlier steps' outputs, the
	// inputs and, in a for_each, the item.
	Env *expr.Env
	// Item is the item of a for_each; HasItem says there is one, and
	// ItemIndex is its place in the list, from 0.
	Item      any
	HasItem   bool
	ItemIndex int
	// Attempt is the try, from 1.
	Attempt int
	// Hold stops the step's timeout until release is called, for a wait
	// that isn't the step's work: the writer's queue behind a long
	// migration, an LLM slot (7.5, 7.6).
	Hold func() (release func())
	// Redact replaces secret values with [secret:NAME] (6.7). The runner
	// redacts what it records; a step uses it for text it logs.
	Redact func(string) string
	Now    func() time.Time
	Log    *slog.Logger
}

// Output is what a step gives.
type Output struct {
	// Values are the step's outputs, which later steps read as
	// steps.<id>.<name>. They must be JSON-like (expr.Vars).
	Values map[string]any
	// Tokens are the tokens the step's LLM calls used.
	Tokens store.Usage
	// Preview, when set, is what the run log shows for the step; else the
	// runner writes Values as JSON. Either way it is redacted and cut to
	// PreviewMax.
	Preview string
}

// Permanent marks a step error that a retry can't fix, such as a bad
// input: the step fails without its retries.
func Permanent(err error) error {
	if err == nil {
		return nil
	}
	return &permanent{err}
}

type permanent struct{ error }

func (p *permanent) Unwrap() error { return p.error }

// IsPermanent reports whether err was marked with Permanent.
func IsPermanent(err error) bool {
	var p *permanent
	return errors.As(err, &p)
}
