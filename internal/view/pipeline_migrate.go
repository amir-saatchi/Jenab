package view

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/sqlguard"
	"github.com/amir-saatchi/jenab/internal/store"
)

// Pipelines as a migration's dependents (SPEC 7.5, 8.2, P4-02): as views,
// the schema agent gets each saved pipeline with the columns its db.*
// steps use, sends the pipelines a migration breaks with their whole new
// YAML, and the migration saves and checks them against the new schema.

// DependentPipeline is the kind of a migration's dependents that are
// pipelines.
const DependentPipeline = "pipeline"

// pipelineDependent is the saved pipelines as a store.Dependent.
type pipelineDependent struct{}

var (
	_ store.Dependent       = (*pipelineDependent)(nil)
	_ store.DependentLister = (*pipelineDependent)(nil)
)

func (*pipelineDependent) Kind() string { return DependentPipeline }

// Update validates u's config against the schema after the migration's
// steps and saves it as the pipeline u.ID, as dependent.Update does for
// views. The pause flag stays as it was.
func (*pipelineDependent) Update(t *store.DependentTx, _ id.Source, u store.DependentUpdate) error {
	fail := func(path, msg string) error {
		return &store.MigrationError{Problems: []store.Problem{{Path: path, Msg: msg}}}
	}
	if cur, err := t.Config(store.KindPipeline, u.ID); err != nil {
		return err
	} else if cur == nil {
		msg := fmt.Sprintf("there is no pipeline %s to update; a migration only updates saved views and pipelines", u.ID)
		for _, k := range []store.ConfigKind{store.KindView, store.KindPage} {
			if c, err := t.Config(k, u.ID); err != nil {
				return err
			} else if c != nil {
				msg = fmt.Sprintf("%s is a %s, not a pipeline", u.ID, k)
				if k == store.KindView {
					msg += "; send it as kind view"
				}
			}
		}
		return fail("id", msg)
	}
	src, err := configText(u.Config, "pipeline")
	if err != nil {
		return fail("config", err.Error())
	}
	v := &Validator{Env: TxEnv{T: t}}
	p, res, err := v.Pipeline(t.Context(), []byte(src))
	if err != nil {
		return err
	}
	var probs []store.Problem
	if p != nil && p.ID != store.NormConfigID(u.ID) {
		probs = append(probs, store.Problem{Path: "id", Msg: fmt.Sprintf("the config's id is %q, not %q; an update keeps the pipeline's id", p.ID, u.ID)})
	}
	for _, is := range res.Errors() {
		probs = append(probs, store.Problem{Path: "config", Msg: is.String()})
	}
	if res.MoreErrors > 0 {
		probs = append(probs, store.Problem{Path: "config", Msg: fmt.Sprintf("and %d more errors; fix these first", res.MoreErrors)})
	}
	if p == nil && len(probs) == 0 {
		probs = append(probs, store.Problem{Path: "config", Msg: "the config doesn't load as a pipeline"})
	}
	if len(probs) > 0 {
		return &store.MigrationError{Problems: probs}
	}
	_, err = t.SaveConfig(store.ConfigSave{Kind: store.KindPipeline, ID: p.ID, Title: p.Description, YAML: src})
	return err
}

// Reached lists the saved pipelines whose db.* steps use any of tables,
// or have SQL whose tables can't be read, as they may use any.
func (*pipelineDependent) Reached(t *store.DependentTx, tables []string) ([]string, error) {
	ps, err := t.Configs(store.KindPipeline)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, c := range ps {
		if tables == nil || pipelineReaches(c, tables) {
			out = append(out, c.Target())
		}
	}
	return out, nil
}

func pipelineReaches(c store.Config, tables []string) bool {
	if len(UsesOf(Default, c, tables).Tables) > 0 {
		return true
	}
	p, _ := ParsePipeline([]byte(c.YAML))
	if p == nil {
		return false
	}
	for _, s := range pipelineDBSteps(p) {
		for _, q := range s.queries {
			if _, err := sqlguard.Names(q); err != nil {
				return true
			}
		}
	}
	return false
}

const memoPipelinesUsed = DependentPipeline + ":used"

// Check validates the pipelines targets against the schema as t has it,
// and after the steps names what they took away from a pipeline that
// failed before them too, as dependent.Check does for views.
func (*pipelineDependent) Check(t *store.DependentTx, targets []string) ([]store.Problem, error) {
	used, _ := t.Memo()[memoPipelinesUsed].(map[string]usedBefore)
	if used == nil {
		used = map[string]usedBefore{}
		t.Memo()[memoPipelinesUsed] = used
	}
	var tables []string
	cols := txColumns(t)
	v := &Validator{Env: TxEnv{T: t}}
	var out []store.Problem
	for _, target := range targets {
		kind, pid, _ := strings.Cut(target, ":")
		if kind != DependentPipeline {
			continue
		}
		c, err := t.Config(store.KindPipeline, pid)
		if err != nil {
			return nil, err
		}
		if c == nil {
			continue
		}
		issues, err := configIssues(t.Context(), v, *c)
		if err != nil {
			return nil, err
		}
		if len(issues) > 0 && tables == nil {
			if tables, err = t.Tables(); err != nil {
				return nil, err
			}
		}
		switch {
		case len(issues) == 0:
		case !t.AfterSteps():
			uses, err := ColumnsUsed(nil, *c, tables, cols)
			if err != nil {
				return nil, err
			}
			used[target] = usedBefore{yaml: c.YAML, uses: uses}
		default:
			b, ok := used[target]
			if !ok || b.yaml != c.YAML {
				break
			}
			gone, err := goneUses(t, b.uses)
			if err != nil {
				return nil, err
			}
			for _, g := range gone {
				issues = append(issues, fmt.Sprintf("uses %s, which the migration renamed or dropped", g))
			}
		}
		for _, is := range issues {
			out = append(out, store.Problem{Path: c.Target(), Msg: is})
		}
	}
	return out, nil
}

// List gives every saved pipeline with the table columns it uses, for the
// schema agent's input and the approval card (SPEC 8.2).
func (*pipelineDependent) List(t *store.DependentTx) ([]store.DependentInfo, error) {
	ps, err := t.Configs(store.KindPipeline)
	if err != nil {
		return nil, err
	}
	tables, err := t.Tables()
	if err != nil {
		return nil, err
	}
	cols := txColumns(t)
	out := make([]store.DependentInfo, 0, len(ps))
	for _, c := range ps {
		uses, err := ColumnsUsed(nil, c, tables, cols)
		if err != nil {
			return nil, err
		}
		out = append(out, store.DependentInfo{Kind: DependentPipeline, ID: c.ID, Title: c.Title, Uses: uses})
	}
	return out, nil
}

// dbStepUse is what one db.* step uses: its table and the columns of it
// that it names, and its SQL as queries.
type dbStepUse struct {
	table   string
	columns []string
	queries []string
}

// pipelineDBSteps gives what each db.* step of p uses, leaving out what an
// expression writes: a db.query's SQL, a db.insert's row keys (written
// out, or the fields of the transform.map step whose items it writes) and
// conflict key, and a db.update's set columns and where.
func pipelineDBSteps(p *Pipeline) []dbStepUse {
	text := func(v any) string {
		s, _ := v.(string)
		if hasExpr(s) {
			return ""
		}
		return s
	}
	var out []dbStepUse
	for i, s := range p.Steps {
		var u dbStepUse
		switch s.Use {
		case "db.query":
			if q := text(s.With["sql"]); q != "" {
				u.queries = append(u.queries, q)
			}
		case "db.insert", "db.insert_many":
			u.table = text(s.With["table"])
			for _, f := range []string{"row", "rows"} {
				u.columns = append(u.columns, rowKeys(p.Steps[:i], s.With[f])...)
			}
			if ks, ok := s.With["conflict_key"].([]any); ok {
				for _, k := range ks {
					if k, ok := k.(string); ok {
						u.columns = append(u.columns, k)
					}
				}
			}
		case "db.update":
			u.table = text(s.With["table"])
			if set, ok := s.With["set"].(map[string]any); ok {
				u.columns = slices.Sorted(maps.Keys(set))
			}
			if w := text(s.With["where"]); w != "" && u.table != "" {
				u.queries = append(u.queries, "SELECT 1 FROM \""+strings.ReplaceAll(u.table, `"`, `""`)+"\" WHERE ("+w+"\n)")
			}
		default:
			continue
		}
		out = append(out, u)
	}
	return out
}

// rowKeys are the column names of a row or rows value: a written-out
// object, a list of them, or the items of an earlier transform.map step.
func rowKeys(earlier []PipelineStep, v any) []string {
	switch v := v.(type) {
	case map[string]any:
		return slices.Sorted(maps.Keys(v))
	case []any:
		var out []string
		for _, x := range v {
			if m, ok := x.(map[string]any); ok {
				for _, k := range slices.Sorted(maps.Keys(m)) {
					add(&out, k)
				}
			}
		}
		return out
	case string:
		m := itemsRef.FindStringSubmatch(v)
		if m == nil {
			return nil
		}
		for _, s := range earlier {
			if s.ID == m[1] && s.Use == "transform.map" && s.ForEach == nil {
				if f, ok := s.With["fields"].(map[string]any); ok {
					return slices.Sorted(maps.Keys(f))
				}
			}
		}
	}
	return nil
}
