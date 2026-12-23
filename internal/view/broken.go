package view

import (
	"context"
	"fmt"
	"sync"

	"github.com/amir-saatchi/jenab/internal/store"
)

// Broken views and pipelines (SPEC 5.7, 7.5, P3-04, P4-02): a saved view
// or pipeline that no longer passes validation against the project, as
// one a migration left as it was because it failed before it too, or one
// an undo or a change of the app broke. The project card marks it, and a
// view gives an error on its next load in place of its data.

// InvalidError is a saved view that fails validation now, with the
// issues as validation words them.
type InvalidError struct {
	ID, Type, Title string
	Issues          []string
}

func (e *InvalidError) Error() string {
	s := fmt.Sprintf("The view %s no longer works with the project", e.ID)
	if len(e.Issues) > 0 {
		s += ": " + e.Issues[0]
		if n := len(e.Issues) - 1; n > 0 {
			s += fmt.Sprintf(" (and %d more)", n)
		}
	}
	return s + ". Ask the agent to fix it."
}

// brokenCache holds each project's broken configs as of its schema version
// and config stamp, which a migration and every config save raise, its
// objects stamp, as a view may name a file in the bucket, the model
// aliases' stamp, as a pipeline's llm step names one, and whether a search
// provider is set up, as a web.search may need one; a change to any of
// them validates the configs again. It forgets every project when it
// holds too many, as closed projects stay in it.
var brokenCache struct {
	mu sync.Mutex
	m  map[*store.ProjectDB]brokenEntry
}

type brokenEntry struct {
	schema    int
	stamp     int64
	objects   string
	models    string
	search    bool
	views     map[string][]string
	pipelines map[string][]string
}

const brokenProjects = 16

// BrokenViews validates db's saved views against the project as it is now
// and gives the issues of each that fails, by view ID; none when every
// view passes. The map is shared: callers don't change it.
func BrokenViews(ctx context.Context, db *store.ProjectDB) (map[string][]string, error) {
	e, err := broken(ctx, db)
	return e.views, err
}

// BrokenPipelines is BrokenViews for db's saved pipelines.
func BrokenPipelines(ctx context.Context, db *store.ProjectDB) (map[string][]string, error) {
	e, err := broken(ctx, db)
	return e.pipelines, err
}

// broken validates db's saved views and pipelines, or gives them from the
// cache while the project hasn't changed.
func broken(ctx context.Context, db *store.ProjectDB) (brokenEntry, error) {
	schema, err := db.SchemaVersion(ctx)
	if err != nil {
		return brokenEntry{}, err
	}
	stamp, err := db.ConfigStamp(ctx)
	if err != nil {
		return brokenEntry{}, err
	}
	objects, err := db.ObjectStamp(ctx)
	if err != nil {
		return brokenEntry{}, err
	}
	brokenCache.mu.Lock()
	e, ok := brokenCache.m[db]
	brokenCache.mu.Unlock()
	aliases, search := modelStamp(), hasSearch()
	if ok && e.schema == schema && e.stamp == stamp && e.objects == objects && e.models == aliases && e.search == search {
		return e, nil
	}
	e = brokenEntry{schema: schema, stamp: stamp, objects: objects, models: aliases, search: search}
	v := ForProject(db)
	for _, k := range []store.ConfigKind{store.KindView, store.KindPipeline} {
		cs, err := db.Configs(ctx, k)
		if err != nil {
			return brokenEntry{}, err
		}
		out := map[string][]string{}
		for _, c := range cs {
			issues, err := configIssues(ctx, v, c)
			if err != nil {
				return brokenEntry{}, err
			}
			if len(issues) > 0 {
				out[c.ID] = issues
			}
		}
		if k == store.KindView {
			e.views = out
		} else {
			e.pipelines = out
		}
	}
	brokenCache.mu.Lock()
	if brokenCache.m == nil || len(brokenCache.m) >= brokenProjects {
		brokenCache.m = map[*store.ProjectDB]brokenEntry{}
	}
	brokenCache.m[db] = e
	brokenCache.mu.Unlock()
	return e, nil
}

// Invalid is an *InvalidError for the saved view c when it fails
// validation now, and nil when it passes.
func Invalid(ctx context.Context, db *store.ProjectDB, c store.Config) error {
	broken, err := BrokenViews(ctx, db)
	if err != nil {
		return err
	}
	if issues := broken[c.ID]; len(issues) > 0 {
		return &InvalidError{ID: c.ID, Type: c.Type, Title: c.Title, Issues: issues}
	}
	return nil
}
