package view

import (
	"context"
	"errors"
	"sync/atomic"

	"github.com/amir-saatchi/jenab/internal/store"
)

// Env is what the checks of steps 3 to 5 read from a project: its saved
// configs, its tables, its files, and the prepared form of a query. A nil
// Env skips those steps, so only the config itself is checked.
type Env interface {
	// Config returns the live config id of kind ("" for either); false
	// when there is none.
	Config(ctx context.Context, kind store.ConfigKind, id string) (store.Config, bool, error)
	// IDs lists the live configs of kind, for "did you mean".
	IDs(ctx context.Context, kind store.ConfigKind) ([]string, error)
	// Tables lists the agent tables.
	Tables(ctx context.Context) ([]string, error)
	// Table describes the agent table name, without its row count; false
	// when there is none.
	Table(ctx context.Context, name string) (store.Table, bool, error)
	// QueryColumns runs the SQL check on q and returns its result columns
	// (store.ProjectDB.QueryColumns).
	QueryColumns(ctx context.Context, q string) ([]store.QueryColumn, error)
	// Object reports whether the bucket has a file at key.
	Object(ctx context.Context, key string) (bool, error)
}

// ProjectEnv is the Env of an open project.
type ProjectEnv struct{ DB *store.ProjectDB }

var _ Env = ProjectEnv{}

func (e ProjectEnv) Config(ctx context.Context, kind store.ConfigKind, id string) (store.Config, bool, error) {
	c, err := e.DB.Config(ctx, kind, id)
	if errors.Is(err, store.ErrNotFound) {
		return store.Config{}, false, nil
	}
	return c, err == nil, err
}

func (e ProjectEnv) IDs(ctx context.Context, kind store.ConfigKind) ([]string, error) {
	cs, err := e.DB.Configs(ctx, kind)
	if err != nil {
		return nil, err
	}
	out := make([]string, len(cs))
	for i, c := range cs {
		out[i] = c.ID
	}
	return out, nil
}

func (e ProjectEnv) Tables(ctx context.Context) ([]string, error) { return e.DB.Tables(ctx) }

func (e ProjectEnv) Table(ctx context.Context, name string) (store.Table, bool, error) {
	t, err := e.DB.TableShape(ctx, name)
	if errors.Is(err, store.ErrNotFound) {
		return store.Table{}, false, nil
	}
	return t, err == nil, err
}

func (e ProjectEnv) QueryColumns(ctx context.Context, q string) ([]store.QueryColumn, error) {
	return e.DB.QueryColumns(ctx, q)
}

func (e ProjectEnv) Object(ctx context.Context, key string) (bool, error) {
	_, err := e.DB.HeadObject(ctx, key)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

// WritePreparer is an Env that can prepare a write a pipeline step runs,
// without running it, so SQLite checks it as it will run (P4-02). An Env
// without it checks the step's condition as a SELECT's only.
type WritePreparer interface {
	PrepareWrite(ctx context.Context, q string) error
}

func (e ProjectEnv) PrepareWrite(ctx context.Context, q string) error {
	return e.DB.PrepareWrite(ctx, q)
}

// ForProject is the validator of the open project db: the one the config
// tools save with and the project card marks broken configs with, so they
// agree. P4-07 sets its connections here, once (Validator.Conns); until
// then it has none. Its model check is the app's Models (SetModels,
// P4-08), and whether a search provider is set up is the app's
// SetSearchProvider (P4-06).
func ForProject(db *store.ProjectDB) *Validator {
	v := &Validator{Env: ProjectEnv{DB: db}}
	if m := models.Load(); m != nil {
		v.Model = (*m).Check
	}
	if f := searchProvider.Load(); f != nil {
		v.SearchProvider = *f
	}
	return v
}

// Models are the model aliases llm steps may name (config.yaml's
// llm.models, SPEC 3.9, 6.5).
type Models interface {
	// Check is "" when the alias name can be used, else why not, in
	// words for the model that wrote the pipeline.
	Check(name string) string
	// Stamp changes whenever what Check says may change, so the broken
	// marks are checked again.
	Stamp() string
}

// models is the app's Models; nil checks no model.
var models atomic.Pointer[Models]

// SetModels makes m the model check of ForProject's validators, once at
// the app's start (P4-08); nil turns it off.
func SetModels(m Models) {
	if m == nil {
		models.Store(nil)
		return
	}
	models.Store(&m)
}

// searchProvider is SetSearchProvider's; nil doesn't check web.search's
// source.
var searchProvider atomic.Pointer[func() bool]

// SetSearchProvider makes f say whether a search provider is set up now,
// for ForProject's validators, once at the app's start: without one, a
// web.search with source web fails validation (SPEC 6.5). nil turns the
// check off.
func SetSearchProvider(f func() bool) {
	if f == nil {
		searchProvider.Store(nil)
		return
	}
	searchProvider.Store(&f)
}

// hasSearch is what the check says now; true without one.
func hasSearch() bool {
	f := searchProvider.Load()
	return f == nil || (*f)()
}

// modelStamp is the app's Models' stamp, "" without one.
func modelStamp() string {
	if m := models.Load(); m != nil {
		return (*m).Stamp()
	}
	return ""
}
