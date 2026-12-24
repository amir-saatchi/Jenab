package expr

import (
	"context"
	"errors"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
)

// Template is a config value with expressions in its strings, compiled:
// a step's with, if, for_each or a per-item field (SPEC 6.4). The value
// is what the YAML loader gives: map[string]any, []any, text, numbers,
// booleans and null.
//   - A string that is only an expression, "${{ x }}" (spaces and line
//     breaks around it don't count), becomes the expression's result,
//     with its type.
//   - A string with expressions inside becomes text: each result is
//     written as string() writes it.
//   - $${{ writes a literal ${{. A literal $ just before an expression
//     is written as an expression: ${{ "$" }}${{ x }}.
//   - Everything else stays as it is, with whole numbers as int64.
//
// The runner (P4-03) evaluates it; validation (P4-02) compiles it and
// reports every error with the path of its string.
type Template struct {
	root part
	refs []Ref
}

// part is one node of a compiled value.
type part interface {
	eval(b *budget) (any, error)
}

type literal struct{ v any }

func (l literal) eval(*budget) (any, error) { return l.v, nil }

// wholeExpr is a string that is only an expression.
type wholeExpr struct {
	p    *Program
	path string
	off  int
}

func (w wholeExpr) eval(b *budget) (any, error) {
	v, err := w.p.run(b)
	return v, placed(w.p.src, w.path, w.off, err)
}

// mixed is a string with expressions inside it.
type mixed struct {
	pieces []string // literal text before each expression, and after the last
	exprs  []*Program
	offs   []int
	path   string
}

func (t mixed) eval(b *budget) (any, error) {
	texts := make([]string, len(t.exprs))
	size := len(t.pieces[len(t.exprs)])
	for i, p := range t.exprs {
		v, err := p.run(b)
		if err == nil {
			texts[i], err = textOf(b, v)
		}
		if err == nil {
			size += len(t.pieces[i]) + len(texts[i])
			err = b.room(size)
		}
		if err != nil {
			return nil, placed(p.src, t.path, t.offs[i], err)
		}
	}
	if err := b.build(size); err != nil {
		return nil, placed(t.exprs[0].src, t.path, t.offs[0], err)
	}
	var sb strings.Builder
	sb.Grow(size)
	for i := range t.exprs {
		sb.WriteString(t.pieces[i])
		sb.WriteString(texts[i])
	}
	sb.WriteString(t.pieces[len(t.exprs)])
	return sb.String(), nil
}

type list []part

func (l list) eval(b *budget) (any, error) {
	out := make([]any, len(l))
	for i, p := range l {
		v, err := p.eval(b)
		if err != nil {
			return nil, err
		}
		out[i] = v
	}
	return out, nil
}

// object keeps its keys sorted from compile, so the first error is the
// same every time.
type object struct {
	keys  []string
	parts []part
}

func (o object) eval(b *budget) (any, error) {
	out := make(map[string]any, len(o.keys))
	for i, k := range o.keys {
		v, err := o.parts[i].eval(b)
		if err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, nil
}

// placed turns err into an *Error with the path of its string and the
// offset of its expression.
func placed(src, path string, off int, err error) error {
	if err == nil {
		return nil
	}
	e := *fromEngine(src, err)
	e.Path, e.Offset = path, off
	return &e
}

// CompileTemplate compiles every expression in v. All errors come back
// together, each an *Error with its Path (a JSON pointer relative to v)
// and Offset.
func CompileTemplate(v any, c Config) (*Template, error) {
	t := &Template{}
	var errs Errors
	t.root = t.compile(v, "", c, &errs)
	if len(errs) > 0 {
		return nil, errs
	}
	return t, nil
}

func (t *Template) compile(v any, path string, c Config, errs *Errors) part {
	switch x := v.(type) {
	case string:
		return t.compileString(x, path, c, errs)
	case []any:
		out := make(list, len(x))
		for i, y := range x {
			out[i] = t.compile(y, path+"/"+strconv.Itoa(i), c, errs)
		}
		return out
	case map[string]any:
		out := object{keys: make([]string, 0, len(x))}
		for k := range x {
			out.keys = append(out.keys, k)
		}
		sort.Strings(out.keys)
		for _, k := range out.keys {
			p := path + "/" + escape(k)
			if strings.Contains(k, "${{") {
				*errs = append(*errs, &Error{Path: p, Msg: "expressions are not allowed in keys"})
			}
			out.parts = append(out.parts, t.compile(x[k], p, c, errs))
		}
		return out
	}
	n, _, err := norm(v, 0, false)
	if err != nil {
		*errs = append(*errs, &Error{Path: path, Msg: err.Error()})
	}
	return literal{n}
}

func (t *Template) compileString(s, path string, c Config, errs *Errors) part {
	pieces, spans, err := scan(s)
	if err != nil {
		err.Path = path
		*errs = append(*errs, err)
		return literal{s}
	}
	if len(spans) == 0 {
		return literal{pieces[0]}
	}
	progs := make([]*Program, len(spans))
	bad := false
	for i, sp := range spans {
		p, err := Compile(s[sp.from:sp.to], c)
		if err != nil {
			for _, e := range List(err) {
				e.Path, e.Offset = path, sp.from
				*errs = append(*errs, e)
			}
			bad = true
			continue
		}
		progs[i] = p
		t.refs = append(t.refs, p.refs...)
	}
	if bad {
		return literal{s}
	}
	if len(spans) == 1 && strings.TrimSpace(pieces[0]) == "" && strings.TrimSpace(pieces[1]) == "" {
		return wholeExpr{progs[0], path, spans[0].from}
	}
	out := mixed{exprs: progs, path: path, pieces: pieces}
	for _, sp := range spans {
		out.offs = append(out.offs, sp.from)
	}
	return out
}

// Refs are the steps, inputs and item that the template's expressions
// read.
func (t *Template) Refs() []Ref { return t.refs }

// Eval evaluates the template until ctx is done. One evaluation of a
// template is one evaluation for the limits: its expressions share the
// text and comparison budgets.
func (t *Template) Eval(ctx context.Context, env *Env) (any, error) {
	stop := new(atomic.Bool)
	return watch(ctx, stop, func() (any, error) {
		return t.root.eval(newBudget(env, stop))
	})
}

// EvalStart evaluates the template for a step that starts, with the 1 s
// watchdog (6.4) for all of it.
func (t *Template) EvalStart(ctx context.Context, env *Env) (any, error) {
	ctx, cancel := context.WithTimeout(ctx, startTimeout)
	defer cancel()
	return t.Eval(ctx, env)
}

// EvalEach evaluates the template once for each item, with item set to
// it, until ctx is done: transform.map fields, transform.filter
// conditions. Each item has budgets of its own; one watchdog covers the
// whole list, so the cost per item is the evaluation alone. An error
// names the item, counted from 1.
func (t *Template) EvalEach(ctx context.Context, env *Env, items []any) ([]any, error) {
	stop := new(atomic.Bool)
	v, err := watch(ctx, stop, func() (any, error) {
		out := make([]any, len(items))
		for i, item := range items {
			if stop.Load() {
				return nil, errStopped
			}
			e, err := env.WithItem(item)
			if err == nil {
				out[i], err = t.root.eval(newBudget(e, stop))
			}
			if err != nil {
				return nil, numbered(err, i+1)
			}
		}
		return out, nil
	})
	if err != nil {
		return nil, err
	}
	return v.([]any), nil
}

// numbered sets the item an error belongs to.
func numbered(err error, item int) error {
	var e *Error
	if errors.As(err, &e) {
		c := *e
		c.Item = item
		return &c
	}
	return &Error{Msg: err.Error(), Item: item}
}

// Whole reports whether s is one expression and nothing else, spaces and
// line breaks around it aside: the string a Template turns into the
// expression's result, with its type, and not into text. Validation
// (P4-02) needs it of a field that takes a value or an expression, such
// as if or count.
func Whole(s string) bool {
	pieces, spans, err := scan(s)
	return err == nil && len(spans) == 1 && strings.TrimSpace(pieces[0]) == "" && strings.TrimSpace(pieces[1]) == ""
}

// Literals is the text of s around its expressions, one piece more than
// there are expressions, with $${{ written as ${{: what a Template writes
// as it is. Expressions are found as a Template finds them, so a "}}" in
// a quoted string doesn't end one. ok is false when an expression isn't
// closed; compiling s reports it.
func Literals(s string) (pieces []string, ok bool) {
	pieces, _, err := scan(s)
	return pieces, err == nil
}

// NoDollar finds the {{ … }} in s written without the $: the byte offsets
// of each {{ and just after the first }} that follows it. To a Template
// they are text, and most often a slip for ${{ … }}; validation refuses
// them (TASK-094). One inside an expression doesn't count, so ${{ '{{' }}
// writes a literal {{; nor does a {{ with no }} before the next expression.
func NoDollar(s string) [][2]int {
	var out [][2]int
	for i := 0; ; {
		j := strings.Index(s[i:], "{{")
		if j < 0 {
			return out
		}
		open := i + j
		if open > 0 && s[open-1] == '$' {
			i = open + 2
			if open > 1 && s[open-2] == '$' {
				continue // the escape $${{
			}
			end, err := closing(s, open-1, i)
			if err != nil {
				return out // compiling s reports it
			}
			i = end + 2
			continue
		}
		n := strings.Index(s[open:], "}}")
		if n < 0 {
			return out
		}
		end := open + n + 2
		if e := strings.Index(s[open:end], "${{"); e >= 0 {
			i = open + e // past the {{ that isn't closed, to the expression
			continue
		}
		out = append(out, [2]int{open, end})
		i = end
	}
}

// span is one ${{ … }} in a string: open and close are the byte offsets
// of "${{" and just after "}}", from and to those of the source inside.
type span struct{ open, from, to, close int }

// scan finds the ${{ … }} in s and the literal text around them, pieces
// (one more than the spans). An expression ends at the first }} that is
// outside a quoted string and outside braces it opened, so a map literal
// such as {a: {b: 1}} fits inside one. $${{ is a literal ${{.
func scan(s string) (pieces []string, spans []span, err *Error) {
	var lit strings.Builder
	last := 0
	for i := 0; ; {
		j := strings.Index(s[i:], "${{")
		if j < 0 {
			lit.WriteString(s[last:])
			return append(pieces, lit.String()), spans, nil
		}
		open := i + j
		if open > 0 && s[open-1] == '$' {
			lit.WriteString(s[last : open-1])
			lit.WriteString("${{")
			last = open + 3
			i = last
			continue
		}
		from := open + 3
		end, err := closing(s, open, from)
		if err != nil {
			return nil, nil, err
		}
		lit.WriteString(s[last:open])
		pieces = append(pieces, lit.String())
		lit.Reset()
		spans = append(spans, span{open: open, from: from, to: end, close: end + 2})
		last = end + 2
		i = last
	}
}

// closing returns where the }} that ends the expression starting at from
// is. An error points into the whole string, Offset 0: at the quote that
// isn't closed, or at the ${{ that isn't.
func closing(s string, open, from int) (int, *Error) {
	depth := 0
	for k := from; k < len(s); k++ {
		switch c := s[k]; c {
		case '"', '\'', '`':
			q := k
			for k++; k < len(s) && s[k] != c; k++ {
				if s[k] == '\\' && c != '`' {
					k++
				}
			}
			if k >= len(s) {
				return 0, at(s, len([]rune(s[:q])), "a quoted string in the expression is not closed", "")
			}
		case '{':
			depth++
		case '}':
			if depth > 0 {
				depth--
			} else if k+1 < len(s) && s[k+1] == '}' {
				return k, nil
			}
		}
	}
	return 0, at(s, len([]rune(s[:open])), "${{ is not closed with }}",
		"end the expression with }}; write $${{ for a literal ${{")
}

// escape escapes a key for a JSON pointer.
func escape(k string) string {
	return strings.ReplaceAll(strings.ReplaceAll(k, "~", "~0"), "/", "~1")
}
