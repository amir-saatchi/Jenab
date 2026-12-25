package view

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/amir-saatchi/jenab/internal/chat"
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
	cur, err := t.Config(store.KindPipeline, u.ID)
	if err != nil {
		return err
	}
	if cur == nil {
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
	// A migration asks for no hosts, so it can't bring one in (6.7): the
	// pipeline keeps the hosts it has, or takes ones approved already.
	was := sync.OnceValues(func() (Result, error) {
		v := &Validator{Env: v.Env, Saved: true}
		_, old, err := v.Pipeline(t.Context(), []byte(cur.YAML))
		return old, err
	})
	hosts, err := newHosts(t, res.Hosts, func() ([]string, error) {
		old, err := was()
		return old.Hosts, err
	})
	if err != nil {
		return err
	}
	if len(hosts) > 0 {
		return fail("config", fmt.Sprintf("the pipeline would call %s, not approved for this project, and a migration can't ask for it; keep the pipeline's hosts here and change them with save_pipeline, which asks the user", strings.Join(hosts, ", ")))
	}
	// Nor can it make the pipeline take websites from its data, or change
	// the text of one that does after the turn read outside data, unless
	// the user was asked for that text.
	if hash := store.TextHash(src); res.DataHosts && hash != store.TextHash(cur.YAML) {
		s, err := t.Standing(chat.DataHosts, p.ID)
		if err != nil {
			return err
		}
		if !s.Approved {
			old, err := was()
			if err != nil {
				return err
			}
			if !old.DataHosts {
				return fail("config", "the pipeline would open websites it finds in its data, not approved for this project, and a migration can't ask for it; keep the pipeline's URLs here and change them with save_pipeline, which asks the user")
			}
		}
		switch {
		case s.Covers(hash):
		case !t.Trusted(): // short: the schema agent's result shows 300 characters
			return fail("config", "the pipeline opens websites it finds in its data, so a migration can't change it once outside data was read, as it can't ask. "+
				"Leave it as it is and use save_pipeline in a chat, which asks, or tell the user: it works after their next message if tried before any rows are read")
		case s.Approved: // as a save without outside data
			if _, err := t.CoverText(chat.DataHosts, p.ID, hash); err != nil {
				return err
			}
		}
	}
	// Those the forms give it are checked after all updates (hostProblem),
	// as the forms may change with it.
	keepSaved(t, *cur)
	_, err = t.SaveConfig(store.ConfigSave{Kind: store.KindPipeline, ID: p.ID, Title: p.Description, YAML: src})
	return err
}

// memoSaved keeps each config a migration updates as it was before, by ID:
// views and pipelines share their IDs.
const memoSaved = DependentPipeline + ":saved"

func savedBefore(t *store.DependentTx) map[string]store.Config {
	m, _ := t.Memo()[memoSaved].(map[string]store.Config)
	if m == nil {
		m = map[string]store.Config{}
		t.Memo()[memoSaved] = m
	}
	return m
}

// keepSaved keeps c before its first update; a second one doesn't count,
// or it would find the first one's hosts already there.
func keepSaved(t *store.DependentTx, c store.Config) {
	if m := savedBefore(t); m[c.ID].ID == "" {
		m[c.ID] = c
	}
}

// beforeEnv is a TxEnv with the configs as they were before the
// migration's updates.
type beforeEnv struct {
	TxEnv
	saved map[string]store.Config
}

func (e beforeEnv) Config(ctx context.Context, kind store.ConfigKind, cid string) (store.Config, bool, error) {
	if c, ok := e.saved[store.NormConfigID(cid)]; ok && (kind == "" || kind == c.Kind) {
		return c, true, nil
	}
	return e.TxEnv.Config(ctx, kind, cid)
}

// before is v on the project as it was before the updates.
func (v Validator) before(t *store.DependentTx) *Validator {
	v.Env = beforeEnv{TxEnv: TxEnv{T: t}, saved: savedBefore(t)}
	return &v
}

// formHostProblem is what is wrong with the hosts that the updated form c
// makes its pipeline call (6.7); "" for nothing, and for a config that
// wasn't updated. As the state after all updates counts, the updates'
// order doesn't matter. While the form runs the same pipeline it keeps the
// hosts it had; any others must be approved already, as a migration asks
// for none.
func formHostProblem(t *store.DependentTx, v *Validator, c store.Config) (string, error) {
	saved := savedBefore(t)
	old, ok := saved[c.ID]
	if !ok || c.Type != "form" { // other views have no hosts
		return "", nil
	}
	pv, res, err := v.View(t.Context(), []byte(c.YAML))
	if err != nil {
		return "", err
	}
	now, moved := "", false
	if f, ok := formOf(pv); ok {
		now = f.Submit.Pipeline
		ov, _ := ParseView(Default, []byte(old.YAML)) // one that broke is still read
		was, ok := formOf(ov)                         // another view had no hosts to keep
		moved = ok && was.Submit.Pipeline != now
	}
	hosts, err := newHosts(t, res.Hosts, func() ([]string, error) {
		if moved {
			return nil, nil
		}
		_, was, err := v.before(t).View(t.Context(), []byte(old.YAML))
		return was.Hosts, err
	})
	if err != nil || len(hosts) == 0 {
		return "", err
	}
	what, tool := "the form's addresses", "save_view, which asks"
	if moved {
		what += " and pipeline"
	}
	if saved[store.NormConfigID(now)].ID != "" {
		what, tool = what+" and the URLs of the pipeline "+now, "save_view and save_pipeline, which ask"
	}
	return fmt.Sprintf("the form %s would make its pipeline call %s, not approved for this project, and a migration can't ask for it; keep %s as they are here and change them with %s the user", c.ID, strings.Join(hosts, ", "), what, tool), nil
}

// formOf is the form v is, if it is one; v may be nil.
func formOf(v *View) (*Form, bool) {
	if v == nil {
		return nil, false
	}
	f, ok := v.Spec.(*Form)
	return f, ok && f != nil
}

// hostProblem is what is wrong with the hosts that forms give the updated
// pipeline c, as formHostProblem is for a form. An updated form has its
// own check.
func (*pipelineDependent) hostProblem(t *store.DependentTx, v *Validator, c store.Config) (string, error) {
	saved := savedBefore(t)
	old, ok := saved[c.ID]
	if !ok {
		return "", nil
	}
	_, given, err := v.PipelineUsers(t.Context(), c.YAML)
	if err != nil {
		return "", err
	}
	for h, forms := range given {
		if given[h] = slices.DeleteFunc(forms, func(f string) bool { return saved[f].ID != "" }); len(given[h]) == 0 {
			delete(given, h)
		}
	}
	hosts, err := newHosts(t, slices.Sorted(maps.Keys(given)), func() ([]string, error) {
		_, was, err := v.before(t).PipelineUsers(t.Context(), old.YAML)
		return slices.Collect(maps.Keys(was)), err
	})
	if err != nil || len(hosts) == 0 {
		return "", err
	}
	for i, h := range hosts {
		hosts[i] += " (from the form " + strings.Join(given[h], " and the form ") + ")"
	}
	return fmt.Sprintf("the pipeline would call %s, not approved for this project, and a migration can't ask for it; keep its URLs as they are here and change them with save_pipeline, which asks the user", strings.Join(hosts, ", ")), nil
}

// newHosts are those of hosts that are neither approved for the project
// nor among saved, the hosts of the config as it is saved. A config that
// keeps its hosts saves also once an approval was taken back.
func newHosts(t *store.DependentTx, hosts []string, saved func() ([]string, error)) ([]string, error) {
	if len(hosts) == 0 {
		return nil, nil
	}
	old, err := saved()
	if err != nil {
		return nil, err
	}
	var out []string
	for _, h := range hosts {
		if slices.Contains(old, h) {
			continue
		}
		ok, err := t.Approved("host", h)
		if err != nil {
			return nil, err
		}
		if !ok {
			out = append(out, h)
		}
	}
	return out, nil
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
func (d *pipelineDependent) Check(t *store.DependentTx, targets []string) ([]store.Problem, error) {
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
		if t.AfterSteps() {
			msg, err := d.hostProblem(t, v, *c)
			if err != nil {
				return nil, err
			}
			if msg != "" {
				issues = append(issues, msg)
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
