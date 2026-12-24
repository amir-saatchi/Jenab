// Package llmstep is the runtime of the llm.* pipeline steps (SPEC 6.5,
// P4-08): llm.select and llm.extract, the only steps where a model
// judges. The data still moves in Go: llm.select's model gives only the
// indexes of the items it chose, with the fields it adds, and the step
// returns the original items, so a model can't change a URL or a title.
//
// The prompts, the answer schemas and the checks are the same for every
// model (SPEC 1). Items and inputs are data, which the prompt frame says
// in the same words for every model. Each answer is checked against its
// schema in Go; an answer that doesn't fit gets one more try, listing what
// was wrong, and then the step fails.
//
// Calls are background calls (limit.Background): they share
// max_parallel_calls and their provider's limit (SPEC 7.6), and wait out
// a provider's pause (3.8). That wait, and the wait for a slot, are held
// off the step's timeout (pipeline.Input.Hold); the run's timeout still
// counts them.
package llmstep

import (
	"context"
	"fmt"
	"iter"
	"maps"
	"slices"
	"strings"

	"github.com/amir-saatchi/jenab/internal/limit"
	"github.com/amir-saatchi/jenab/internal/pipeline"
	"github.com/amir-saatchi/jenab/internal/provider"
	"github.com/amir-saatchi/jenab/internal/store"
	"github.com/amir-saatchi/jenab/internal/view"
)

// Models is what the steps need of the provider layer: the Registry,
// which resolves the model aliases and keeps the limits and pauses.
type Models interface {
	Stream(ctx context.Context, p limit.Priority, req provider.Request) iter.Seq2[provider.Event, error]
}

// Register puts llm.select and llm.extract's runtimes in cat, calling
// models.
func Register(cat *view.Catalog, models Models) error {
	if models == nil {
		return fmt.Errorf("llmstep: no models")
	}
	s := &steps{models: models}
	if err := pipeline.Register(cat, "llm.select", pipeline.Step{Run: s.choose, Inside: true}); err != nil {
		return err
	}
	return pipeline.Register(cat, "llm.extract", pipeline.Step{Run: s.extract, Inside: true})
}

type steps struct {
	models Models
}

// Aliases checks the model aliases llm steps name (view.Models): those of
// config.yaml's llm.models (SPEC 3.9, 6.5). A step that names none uses
// view.DefaultModel. A provider's model written out, as gemini/x, is not
// an alias and is refused, so a pipeline keeps working when the user
// points the alias at another model.
type Aliases struct {
	// Get gives llm.models, alias to "provider/model", read at each check.
	Get func() map[string]string
	// Resolve, when set, is the Registry's: an alias whose provider isn't
	// connected fails too.
	Resolve func(model string) (provider, id string, err error)
}

// appAliases are the aliases the app sets up with the first provider
// (SPEC 3.9): one of them without a model is the user's to fix in
// Settings, not the pipeline's.
var appAliases = []string{"default", view.DefaultModel}

// Check is "" when the alias name can be used, else why not. A missing
// app alias, or an alias whose provider isn't connected, is a Settings
// issue (store.SettingsIssue); an alias the app doesn't know is the
// pipeline's.
func (a Aliases) Check(name string) string {
	m := a.Get()
	note := ""
	if name == view.DefaultModel {
		note = ", the default for pipeline steps"
	}
	target, ok := m[name]
	if !ok {
		if len(m) == 0 || slices.Contains(appAliases, name) {
			return fmt.Sprintf("%sno model is connected for the alias %s%s; the user connects one there", store.SettingsIssue, name, note)
		}
		return fmt.Sprintf("there is no model alias %s; model takes an alias from Settings → Models: %s", name, strings.Join(slices.Sorted(maps.Keys(m)), ", "))
	}
	if a.Resolve != nil {
		if _, _, err := a.Resolve(name); err != nil {
			return fmt.Sprintf("%sthe alias %s%s names %s, whose provider isn't connected; the user connects a model for %s there", store.SettingsIssue, name, note, target, name)
		}
	}
	return ""
}

// Stamp changes whenever an alias, or whether it can be used, changes.
func (a Aliases) Stamp() string {
	m := a.Get()
	var b strings.Builder
	for _, k := range slices.Sorted(maps.Keys(m)) {
		ok := a.Resolve == nil
		if !ok {
			_, _, err := a.Resolve(k)
			ok = err == nil
		}
		fmt.Fprintf(&b, "%q=%q:%t;", k, m[k], ok)
	}
	return b.String()
}
