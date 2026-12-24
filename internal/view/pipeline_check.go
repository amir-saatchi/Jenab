package view

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/amir-saatchi/jenab/internal/expr"
	"github.com/amir-saatchi/jenab/internal/store"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

// Pipelines go through every check of SPEC 10 but the dry run: the parse
// and the JSON Schema (1), the steps against the catalog (2), references
// (3), the project's tables (4), the SQL (5), the expressions (6), the
// trigger (7) and the network rules (8). As for views, every issue comes
// back at once.

// Connections is what step 3 reads of the user's connections (SPEC 6.9).
// They come with P4-07; until then a Validator has none, and a pipeline
// that names one fails with that.
type Connections interface {
	// Connection returns the connection id; false when there is none.
	Connection(ctx context.Context, id string) (Connection, bool, error)
	// IDs lists the connections, for "did you mean".
	IDs(ctx context.Context) ([]string, error)
}

// Connection is a saved API as validation sees it.
type Connection struct {
	ID     string
	Host   string // the host of its base_url
	HasKey bool   // its key is in the keychain; a keyless API needs none
	Keyed  bool   // it has auth, so it needs a key
}

// Pipeline checks a pipeline. The pipeline is nil when the config doesn't
// load; err is for a failure of the project, not of the config.
func (v *Validator) Pipeline(ctx context.Context, src []byte) (*Pipeline, Result, error) {
	r := v.newRun(ctx, store.KindPipeline)
	d, ok := r.load(src)
	if !ok {
		return nil, r.result(), nil
	}
	out := r.pipeline(d.value)
	return out, r.result(), r.err
}

var pipelineSchema = sync.OnceValue(func() *jsonschema.Schema {
	return mustCompile(PipelineDefsURL, schemaFile("pipeline.json"))
})

// pipeline checks the loaded pipeline v.
func (r *run) pipeline(v any) *Pipeline {
	if !r.old {
		r.noDollar(v)
	}
	r.schemaStep(pipelineSchema(), v, "", StepParse)
	// A schedule or a zone that isn't valid is step 7's. Too many steps
	// is fixed first: the issue cap may hide the steps' own errors.
	steps, _ := v.(map[string]any)["steps"].([]any)
	for i := range r.res.Issues {
		switch is := &r.res.Issues[i]; {
		case is.Path == "/trigger/schedule" || is.Path == "/trigger/timezone":
			is.Step = StepTrigger
		case is.Path == "/steps" && len(steps) > maxSteps && !is.Warning:
			is.Msg += "; fix this first, other errors may follow"
		}
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil // the schema reported it
	}
	out, _ := parsePipeline(v)
	r.checkID(out.ID)
	r.trigger(m)
	inputs := r.pipelineInputs(m)
	r.pipelineSteps(m, out, inputs)
	r.writtenHosts(out)
	return out
}

// maxSteps is the schema's maxItems of steps (SPEC 6.3).
const maxSteps = 50

// trigger checks what the schema can't: a trigger has a schedule or
// manual: true, and the schedule's fields go with a schedule.
func (r *run) trigger(m map[string]any) {
	t, ok := m["trigger"].(map[string]any)
	if !ok {
		return
	}
	manual, _ := t["manual"].(bool)
	_, given := t["schedule"]
	if !given && !manual {
		r.add(StepTrigger, "/trigger", true, false, "a trigger needs a schedule, manual: true, or both")
	}
	if !given {
		for _, f := range []string{"timezone", "catch_up"} {
			if _, ok := t[f]; ok {
				r.add(StepTrigger, "/trigger/"+f, true, true, f+" is for a schedule, and this trigger has none")
			}
		}
	}
}

// pipelineInputs checks the inputs' names and defaults, and returns the
// names, never nil.
func (r *run) pipelineInputs(m map[string]any) []string {
	names := []string{}
	ins, _ := m["inputs"].(map[string]any)
	for _, name := range slices.Sorted(maps.Keys(ins)) {
		names = append(names, name)
		p := Ptr("inputs", name)
		if !paramName(name) {
			r.add(StepParse, p, true, false, fmt.Sprintf("%q is not an input name: a letter, then letters, digits or _, so expressions can read it as inputs.%s", name, name))
		}
		in, _ := ins[name].(map[string]any)
		def, ok := in["default"]
		if !ok || def == nil {
			continue
		}
		typ, _ := in["type"].(string)
		if msg := inputValue(typ, def); msg != "" {
			r.add(StepParse, p+"/default", false, false, msg)
		}
	}
	return names
}

// inputValue says what is wrong with v as a value of an input of type
// typ; "" when it fits.
func inputValue(typ string, v any) string {
	switch typ {
	case "string":
		if _, ok := v.(string); !ok {
			return "must be text, as the input's type is string"
		}
	case "number":
		switch v.(type) {
		case int64, float64:
		default:
			return "must be a number, as the input's type is number"
		}
	case "boolean":
		if _, ok := v.(bool); !ok {
			return "must be true or false, as the input's type is boolean"
		}
	case "date":
		if s, ok := v.(string); !ok || !DateDefault(s) {
			return "is not a date: use an ISO date (2026-11-20) or today, today-7d, today-3m, today-1y, start_of_month or start_of_year"
		}
	}
	return ""
}

// stepID reports whether s can be a step's ID: expressions read a step
// as steps.<id>, so it is a name, ASCII letters, digits and _, starting
// with a letter or _.
func stepID(s string) bool {
	for i, c := range s {
		switch {
		case c == '_', c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z':
		case i > 0 && c >= '0' && c <= '9':
		default:
			return false
		}
	}
	return s != ""
}

// pipelineSteps checks each step against the catalog, its expressions
// against the steps before it and the inputs, and its own rules.
func (r *run) pipelineSteps(m map[string]any, p *Pipeline, inputs []string) {
	raw, _ := m["steps"].([]any)
	scope := &expr.Scope{Steps: map[string][]string{}, Inputs: inputs}
	seen := map[string]int{}
	for i, x := range raw {
		sm, ok := x.(map[string]any)
		if !ok {
			continue // the schema reported it
		}
		base := Ptr("steps", i)
		sid, _ := sm["id"].(string)
		use, _ := sm["use"].(string)
		fresh := false
		switch j, dup := seen[sid]; {
		case sid == "":
		case strings.HasPrefix(sid, "__"):
			r.add(StepParse, base+"/id", false, false, fmt.Sprintf("%q starts with __, which expressions keep for their own names, so steps.%s can't be read; start it with a letter", sid, sid))
		case !stepID(sid):
			r.add(StepParse, base+"/id", false, false, fmt.Sprintf("%q is not a step ID: ASCII letters, digits and _, starting with a letter or _, so expressions can read it as steps.<id>", sid))
		case dup:
			r.add(StepParse, base+"/id", false, false, fmt.Sprintf("steps[%d] has this ID already; step IDs are unique", j))
		default:
			seen[sid] = i
			fresh = true
		}
		t := r.cat.get(use)
		switch {
		case use == "":
		case t == nil:
			r.add(StepSteps, base+"/use", false, false, fmt.Sprintf("there is no step %s; the steps are %s%s", use, strings.Join(r.cat.Names(), ", "), suggest(use, r.cat.Names())))
		case t.Later != "":
			r.add(StepSteps, base+"/use", false, false, t.Later)
			t = nil
		}
		_, forEach := sm["for_each"]
		if fe, ok := sm["for_each"]; ok {
			r.whole(base+"/for_each", "for_each", "a list", fe)
			r.expressions(base+"/for_each", fe, scope, false)
		}
		if cond, ok := sm["if"]; ok {
			r.whole(base+"/if", "if", "true, false", cond)
			r.expressions(base+"/if", cond, scope, forEach)
		}
		with, _ := sm["with"].(map[string]any)
		if t != nil {
			w := with
			if w == nil {
				w = map[string]any{}
			}
			r.schemaStep(t.schema, w, base+"/with", StepSteps)
			for _, f := range t.Literal {
				s, ok := w[f].(string)
				if !ok || !hasExpr(s) && (r.old || len(expr.NoDollar(s)) == 0) {
					continue
				}
				msg := f + " is written out: an expression can't give it"
				if f == "sql" || f == "where" {
					msg += "; write :name in the SQL and give name its value in params"
				}
				r.add(StepSteps, base+"/with/"+escape(f), false, false, msg)
			}
			for _, k := range slices.Sorted(maps.Keys(w)) {
				if slices.Contains(t.Literal, k) {
					continue
				}
				if t.typed(k) {
					r.whole(base+"/with/"+escape(k), k, "a value", w[k])
				}
				r.expressions(base+"/with/"+escape(k), w[k], scope, forEach || slices.Contains(t.PerItem, k))
			}
			if t.Check != nil {
				var step *PipelineStep
				if i < len(p.Steps) {
					step = &p.Steps[i]
				}
				t.Check(&StepCheck{Check: Check{r: r, base: base + "/with"}, With: w, Step: step, Pipeline: p, index: i, raw: raw})
			}
		} else if with != nil {
			for _, k := range slices.Sorted(maps.Keys(with)) {
				r.expressions(base+"/with/"+escape(k), with[k], scope, true)
			}
		}
		if fresh {
			var outs []string
			if t != nil {
				outs = t.Outputs
			}
			if forEach {
				outs = []string{"each", "count"}
			}
			scope.Steps[sid] = outs
		}
	}
}

// whole reports a field that takes a value or an expression (if, count)
// written as text with an expression in it: it is one expression, or the
// value, as text around it would make it text (step 6). A schema says so
// too, but not why; where a $ is missing as well, both are said at once.
func (r *run) whole(ptr, field, value string, v any) {
	s, ok := v.(string)
	if !ok || !hasExpr(s) || expr.Whole(s) {
		return
	}
	at := r.doc.at(ptr, false)
	r.res.Issues = append(r.res.Issues, Issue{Step: StepExpressions, Path: ptr, Line: at.line, Col: at.col, keep: r.dollars[ptr] != nil,
		Msg: fmt.Sprintf("%s takes %s or one expression ${{ … }} and nothing else: text around an expression, or two expressions, make it text", field, value)})
}

// noDollar reports each text of the steps with {{ … }} that has no $
// before it: to a template it is only text, so the step would store or
// send it as it is written (TASK-094). It then writes the $ into the
// loaded config, so the other checks see what the next try will be and
// every error comes back at once. A field that takes no expression is
// pipelineSteps' to report, in the words it has for ${{ … }}.
func (r *run) noDollar(v any) {
	m, _ := v.(map[string]any)
	steps, _ := m["steps"].([]any)
	for i, x := range steps {
		sm, ok := x.(map[string]any)
		if !ok {
			continue
		}
		base := Ptr("steps", i)
		for _, f := range []string{"for_each", "if"} {
			if y, ok := sm[f]; ok {
				sm[f] = r.addDollars(Ptr("steps", i, f), y)
			}
		}
		with, _ := sm["with"].(map[string]any)
		use, _ := sm["use"].(string)
		t := r.cat.get(use)
		for _, k := range slices.Sorted(maps.Keys(with)) {
			if t == nil || !slices.Contains(t.Literal, k) {
				with[k] = r.addDollars(base+Ptr("with", k), with[k])
			}
		}
	}
}

// addDollars is noDollar for v, at ptr. It returns v with the $ written.
func (r *run) addDollars(ptr string, v any) any {
	switch x := v.(type) {
	case []any:
		for i := range x {
			x[i] = r.addDollars(ptr+Ptr(i), x[i])
		}
	case map[string]any:
		for _, k := range slices.Sorted(maps.Keys(x)) {
			p := ptr + Ptr(k)
			if len(expr.NoDollar(k)) > 0 {
				r.add(StepExpressions, p, true, false, "expressions are not allowed in keys")
			}
			x[k] = r.addDollars(p, x[k])
		}
	case string:
		found := expr.NoDollar(x)
		if len(found) == 0 {
			return v
		}
		var sb strings.Builder
		opens := make([]int, len(found))
		last := 0
		for i, f := range found {
			opens[i] = f[0]
			sb.WriteString(x[last:f[0]])
			sb.WriteByte('$')
			last = f[0]
		}
		sb.WriteString(x[last:])
		// The first one is quoted, unless it is long, or is no expression on
		// its own: with braces inside, or a }} in quotes, it goes on past
		// its first }}.
		first := x[found[0][0]:found[0][1]]
		if len(first) > 80 || strings.ContainsAny(first, "\r\n") || !expr.Whole("$"+first) {
			first = "{{ … }}"
		}
		msg := fmt.Sprintf("%s has no $ before it, so it is only text; write $%s", first, first)
		if n := len(found) - 1; n > 0 {
			msg += fmt.Sprintf(", and so for the %d more after it", n)
		}
		at := r.textAt(ptr, x, found[0][0])
		r.res.Issues = append(r.res.Issues, Issue{Step: StepExpressions, Path: ptr, Line: at.line, Col: at.col, keep: true,
			Msg: msg + " (for a literal {{ write ${{ '{{' }})"})
		// Text that the $ doesn't make a template, as {{ user's name }},
		// stays: that it doesn't compile would say nothing new.
		if _, ok := expr.Literals(sb.String()); ok {
			r.dollars[ptr] = opens
			return sb.String()
		}
	}
	return v
}

// textAt is the place of the byte off of s, the text at ptr: past its
// opening quote when it is on one line, else where it starts.
func (r *run) textAt(ptr, s string, off int) pos {
	at := r.doc.at(ptr, false)
	if strings.Contains(s, "\n") || at.line <= 0 || at.col <= 0 {
		return at
	}
	if r.doc.quoted[ptr] {
		at.col++
	}
	at.col += utf8.RuneCountInString(s[:min(off, len(s))])
	return at
}

// hasExpr reports whether s holds an expression: a ${{ that isn't the
// escape $${{.
func hasExpr(s string) bool {
	return strings.Contains(strings.ReplaceAll(s, "$${{", ""), "${{")
}

// literalText is s with the escape $${{ written as ${{.
func literalText(s string) string { return strings.ReplaceAll(s, "$${{", "${{") }

// expressions compiles every expression in v, at ptr, with what the step
// may read: the steps before it, the inputs, and item when item is set
// (SPEC 6.3). A name it can't read is step 3's issue, any other step 6's.
func (r *run) expressions(ptr string, v any, scope *expr.Scope, item bool) {
	sc := *scope
	sc.Item = item
	_, err := expr.CompileTemplate(v, expr.Config{Scope: &sc})
	for _, e := range expr.List(err) {
		step := StepExpressions
		if referenceError(e.Msg) {
			step = StepReferences
		}
		p := ptr + e.Path
		at := r.doc.at(p, false)
		// On one line, the place is the expression's own, with its column
		// in the expression.
		if s, ok := valueAt(v, e.Path).(string); ok && e.Line <= 1 && !strings.Contains(s, "\n") && at.line > 0 && at.col > 0 {
			at = r.textAt(p, s, e.Offset)
			at.col += max(e.Column-1, 0)
			for i, open := range r.dollars[p] {
				if open+i < e.Offset { // a $ that isn't in the source
					at.col--
				}
			}
		}
		msg := e.Msg
		if e.Hint != "" {
			msg += " (" + e.Hint + ")"
		}
		r.res.Issues = append(r.res.Issues, Issue{Step: step, Path: p, Line: at.line, Col: at.col, Msg: msg})
	}
}

// referenceError reports whether an expression's error is about a name it
// can't read (SPEC 10, step 3).
func referenceError(msg string) bool {
	for _, s := range []string{"is not an earlier step", "is not declared", "item is not available here", "has no output"} {
		if strings.Contains(msg, s) {
			return true
		}
	}
	return false
}

// valueAt is the part of v at the JSON pointer ptr; nil when there is
// none.
func valueAt(v any, ptr string) any {
	if ptr == "" {
		return v
	}
	for _, t := range strings.Split(ptr[1:], "/") {
		t = unescape(t)
		switch c := v.(type) {
		case map[string]any:
			v = c[t]
		case []any:
			i := -1
			fmt.Sscan(t, &i)
			if i < 0 || i >= len(c) {
				return nil
			}
			v = c[i]
		default:
			return nil
		}
	}
	return v
}

// StepCheck is what a step type's validator reports through: a Check
// whose paths are relative to the step's with, and the step itself.
type StepCheck struct {
	Check
	With     map[string]any // the step's with, {} when it has none
	Step     *PipelineStep  // the step as parsed; nil when it doesn't parse
	Pipeline *Pipeline

	index int
	raw   []any // the loaded steps
}

// Text returns the field of with as text, and whether it is written out,
// without an expression; ok is false when it isn't text.
func (c *StepCheck) Text(field string) (s string, literal, ok bool) {
	s, ok = c.With[field].(string)
	if !ok {
		return "", false, false
	}
	if hasExpr(s) {
		return s, false, true
	}
	return literalText(s), true, true
}

// Has reports whether with gives field, null too.
func (c *StepCheck) Has(field string) bool {
	_, ok := c.With[field]
	return ok
}

// earlier returns the loaded step before this one with the ID id; nil
// for none.
func (c *StepCheck) earlier(id string) map[string]any {
	for _, x := range c.raw[:c.index] {
		if m, ok := x.(map[string]any); ok && m["id"] == id {
			return m
		}
	}
	return nil
}
