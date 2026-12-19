// Package expr is the sandboxed expression language of pipelines, the
// ${{ … }} in a step's fields (SPEC 6.4, SPIKE-005). An expression is
// compiled once and evaluated many times against an Env of JSON-like
// values.
//
// The engine is expr-lang/expr. The sandbox around it:
//   - allows only the syntax 6.4 lists, checked on the parsed tree;
//   - rewrites every field and index access into a strict lookup, so a
//     missing field is an error except on the left of ??;
//   - rewrites +, - and * into functions that check integer overflow and
//     count the text they build;
//   - turns off the engine's builtins but map, filter, all, any, len and
//     round, and adds its own text, number and date functions;
//   - limits each expression to 4 KB of source and 500 syntax nodes, with
//     no list function inside another's predicate and no slicing;
//   - limits each evaluation: texts of at most 1 MB and 8 MB of text
//     built in all, 10 million units of comparison work, a million new
//     list elements, no division by zero, and finite numbers.
//
// The sandbox depends on the engine's syntax tree types: the tests keep
// SPIKE-005's cases so an engine upgrade that changes them fails here.
package expr

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	engine "github.com/expr-lang/expr"
	"github.com/expr-lang/expr/ast"
	"github.com/expr-lang/expr/parser"
	"github.com/expr-lang/expr/vm"
)

// StartTimeout is the watchdog for an expression evaluated when its step
// starts (6.4). Per-item expressions run inside the caller's deadline.
const StartTimeout = time.Second

// startTimeout is StartTimeout; tests shorten it.
var startTimeout = StartTimeout

// Config is what every expression of one pipeline shares.
type Config struct {
	// Location is the pipeline's time zone, for today() and the date
	// helpers; nil is UTC.
	Location *time.Location
	// Now is the clock; nil is time.Now.
	Now func() time.Time
	// Scope, when set, checks the names the expression reads (SPEC 10,
	// step 6). Nil checks only that they are steps, inputs or item.
	Scope *Scope
}

// Program is a compiled expression. It is safe for concurrent use.
type Program struct {
	src  string
	prog *vm.Program
	refs []Ref
}

// Source is the expression as written.
func (p *Program) Source() string { return p.src }

// Refs are the steps, inputs and item the expression reads, in source
// order.
func (p *Program) Refs() []Ref { return p.refs }

// Compile checks and compiles one expression, the text inside ${{ }}.
// Every problem found before the engine compiles is returned, joined; an
// *Error each.
func Compile(src string, c Config) (*Program, error) {
	if len(src) > MaxSource {
		return nil, &Error{Msg: fmt.Sprintf("the expression is longer than %d bytes", MaxSource),
			Hint: "split it into smaller expressions or steps"}
	}
	if strings.TrimSpace(src) == "" {
		return nil, &Error{Msg: "the expression is empty"}
	}
	// The whitelist runs on the tree as written, with the engine's
	// default parser, so a builtin that is off still parses as one and
	// is reported by name.
	tree, err := parser.Parse(src)
	if err != nil {
		return nil, fromEngine(src, err)
	}
	ch := &checker{src: src, scope: c.Scope}
	ch.walk(tree.Node, 0)
	if len(ch.errs) > 0 {
		return nil, joined(ch.errs)
	}

	loc := c.Location
	if loc == nil {
		loc = time.UTC
	}
	now := c.Now
	if now == nil {
		now = time.Now
	}
	opts := []engine.Option{
		engine.Env(compileEnv),
		engine.DisableAllBuiltins(),
		// The checker counted the nodes as written; the rewrite adds
		// some, and the engine's own count is only a backstop.
		engine.MaxNodes(4 * MaxNodes),
		engine.Patch(rewrite{}),
	}
	for _, b := range builtins {
		opts = append(opts, engine.EnableBuiltin(b))
	}
	for _, f := range functions(loc, now) {
		call := f.call
		opts = append(opts, engine.Function(f.name, func(params ...any) (any, error) {
			b, _ := params[0].(*budget)
			if b == nil {
				return nil, fmt.Errorf("internal: %s called without a budget", f.name)
			}
			return call(b, params[1:])
		}, f.types...))
	}
	prog, err := engine.Compile(src, opts...)
	if err != nil {
		return nil, fromEngine(src, err)
	}
	return &Program{src: src, prog: prog, refs: ch.refs}, nil
}

// joined returns one error for several.
func joined(errs []*Error) error {
	if len(errs) == 1 {
		return errs[0]
	}
	return Errors(errs)
}

// Errors are several problems in one expression or value.
type Errors []*Error

func (es Errors) Error() string {
	parts := make([]string, len(es))
	for i, e := range es {
		parts[i] = e.Error()
	}
	return strings.Join(parts, "; ")
}

// List returns err's Errors: one for an *Error, all of them for Errors,
// none for nil.
func List(err error) []*Error {
	switch e := err.(type) {
	case nil:
		return nil
	case *Error:
		return []*Error{e}
	case Errors:
		return e
	}
	return []*Error{{Msg: err.Error()}}
}

// compileEnv is the shape of every environment, for the compile check.
var compileEnv = map[string]any{
	"steps":    map[string]any{},
	"inputs":   map[string]any{},
	"item":     nil,
	"__budget": (*budget)(nil),
}

// EvalStart evaluates p for a step that starts, with the 1 s watchdog
// (6.4) inside ctx's own deadline.
func (p *Program) EvalStart(ctx context.Context, env *Env) (any, error) {
	ctx, cancel := context.WithTimeout(ctx, startTimeout)
	defer cancel()
	return p.Eval(ctx, env)
}

// Eval evaluates p against env until ctx is done. The engine can't be
// cancelled, so a timeout only stops waiting: the evaluation goes on in
// its goroutine until it next reads a value or calls a function, which
// then ends it.
func (p *Program) Eval(ctx context.Context, env *Env) (any, error) {
	stop := new(atomic.Bool)
	v, err := watch(ctx, stop, func() (any, error) {
		return p.run(newBudget(env, stop))
	})
	if err != nil {
		return nil, fromEngine(p.src, err)
	}
	return v, nil
}

// run evaluates p on the calling goroutine.
func (p *Program) run(b *budget) (any, error) {
	if err := b.live(); err != nil {
		return nil, err
	}
	v, err := engine.Run(p.prog, b.vars)
	if err != nil {
		return nil, err
	}
	return result(v)
}

// watch runs f on a goroutine of its own and waits for it until ctx is
// done. Then it sets stop, which f's evaluation checks each time it
// reads a value or calls a function, and returns at once.
func watch(ctx context.Context, stop *atomic.Bool, f func() (any, error)) (any, error) {
	if ctx.Err() != nil {
		return nil, timeoutError(ctx)
	}
	type outcome struct {
		v   any
		err error
	}
	done := make(chan outcome, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				done <- outcome{nil, fmt.Errorf("the expression failed: %v", r)}
			}
		}()
		v, err := f()
		done <- outcome{v, err}
	}()
	select {
	case o := <-done:
		return o.v, o.err
	case <-ctx.Done():
		stop.Store(true)
		return nil, timeoutError(ctx)
	}
}

func timeoutError(ctx context.Context) error {
	if ctx.Err() == context.DeadlineExceeded {
		return &Error{Msg: "the expression took too long", Hint: "work on fewer items, or split it into steps"}
	}
	return &Error{Msg: "the evaluation was stopped"}
}

// rewrite changes the tree before the engine checks it:
//   - steps, inputs and item become __var(budget, "steps"), so every
//     read of a value checks whether the evaluation should stop;
//   - a.b and a[i] become __get(budget, a, "b"), strict; on the left of
//     ??, the access chain becomes __try, which gives nil for a missing
//     field or index;
//   - a + b, a - b, a * b, a / b and -a become functions that check
//     integer overflow, division by zero and finite floats, and count
//     text;
//   - comparisons, in, contains, startsWith and endsWith become functions
//     that count their work against the comparison budget;
//   - the sandbox's own functions get the evaluation's budget as their
//     first argument.
type rewrite struct{}

func (rewrite) Visit(node *ast.Node) {
	budget := func() ast.Node { return &ast.IdentifierNode{Value: "__budget"} }
	call := func(name string, args ...ast.Node) {
		ast.Patch(node, &ast.CallNode{Callee: &ast.IdentifierNode{Value: name}, Arguments: append([]ast.Node{budget()}, args...)})
	}
	switch n := (*node).(type) {
	case *ast.IdentifierNode:
		if n.Value == "steps" || n.Value == "inputs" || n.Value == "item" {
			call("__var", &ast.StringNode{Value: n.Value})
		}
	case *ast.MemberNode:
		call("__get", n.Node, n.Property)
	case *ast.BinaryNode:
		switch n.Operator {
		case "??":
			lenient(n.Left)
		case "+":
			call("__add", n.Left, n.Right)
		case "-":
			call("__sub", n.Left, n.Right)
		case "*":
			call("__mul", n.Left, n.Right)
		case "/":
			call("__div", n.Left, n.Right)
		case "==", "!=", "<", ">", "<=", ">=", "contains", "startsWith", "endsWith":
			call("__cmp", &ast.StringNode{Value: n.Operator}, n.Left, n.Right)
		case "in":
			call("__in", n.Left, n.Right)
		}
	case *ast.UnaryNode:
		if n.Operator == "-" {
			call("__neg", n.Node)
		}
	case *ast.CallNode:
		if id, ok := n.Callee.(*ast.IdentifierNode); ok && ownNames[id.Value] && !strings.HasPrefix(id.Value, "__") {
			n.Arguments = append([]ast.Node{budget()}, n.Arguments...)
		}
	}
}

// lenient makes the access chain on the left of ?? give nil for a
// missing field or index, instead of an error. In a ?? b ?? c, which
// parses as (a ?? b) ?? c, that is both a and b. Only access chains are
// lenient: a function or operator on the left of ?? still fails.
func lenient(n ast.Node) {
	for {
		if b, ok := n.(*ast.BinaryNode); ok && b.Operator == "??" {
			lenient(b.Left)
			n = b.Right
			continue
		}
		if ch, ok := n.(*ast.ChainNode); ok {
			n = ch.Node
			continue
		}
		call, ok := n.(*ast.CallNode)
		if !ok {
			return
		}
		id, ok := call.Callee.(*ast.IdentifierNode)
		if !ok || id.Value != "__get" {
			return
		}
		id.Value = "__try"
		n = call.Arguments[1]
	}
}
