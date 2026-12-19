package expr

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/expr-lang/expr/ast"
)

// Limits per expression (SPEC 6.4).
const (
	MaxSource = 4096 // bytes of source
	MaxNodes  = 500  // syntax nodes
)

// builtins are the engine's own functions that stay on. Everything else
// the engine has is off; the sandbox's own functions are in funcs.go.
var builtins = []string{"map", "filter", "all", "any", "len", "round"}

// listFunctions take a predicate that runs once per item.
var listFunctions = []string{"map", "filter", "all", "any"}

var allowedBinary = []string{
	"+", "-", "*", "/", "%",
	"==", "!=", "<", ">", "<=", ">=",
	"and", "or", "&&", "||", "in", "??",
	"contains", "startsWith", "endsWith",
}

var allowedUnary = []string{"!", "not", "-"}

// predicateMap finds a map literal as a predicate body without the
// parentheses it needs.
var predicateMap = regexp.MustCompile(`\b(map|filter|all|any)\s*\(.*,\s*\{`)

// refused names syntax that 6.4 doesn't allow, with a fix where one helps.
var refused = map[string]string{
	"let":     "compute the value in an earlier step, or write it out",
	"matches": "use contains, startsWith or endsWith",
	"..":      "write the list out: [1, 2, 3]",
}

// Scope describes the names an expression may use, as far as they are
// known when it is compiled: for validation (SPEC 10, step 6).
type Scope struct {
	// Steps are the earlier steps, by ID, with their outputs. A nil list
	// means the step's outputs aren't known, so any is accepted.
	Steps map[string][]string
	// Inputs are the declared inputs; nil accepts any.
	Inputs []string
	// Item says the expression may use item: the with and if of a step
	// with for_each, transform.map fields and transform.filter
	// conditions (6.3).
	Item bool
}

// Ref is a name an expression reads: a step's output, an input or the
// item.
type Ref struct {
	Kind         string // "steps", "inputs" or "item"
	Name         string // the step ID or input name; "" for item
	Output       string // the step's output, if the expression names one
	Line, Column int
}

// checker walks the parsed tree before the engine sees it: the syntax
// whitelist, the node count, the nesting of list functions, and the
// names.
type checker struct {
	src   string
	scope *Scope
	errs  []*Error
	refs  []Ref
	nodes int
	// outputs are steps.<id> nodes already recorded with the output
	// read from them, so they aren't recorded again on their own.
	outputs map[ast.Node]bool
	// named are the steps and inputs names that a field access follows,
	// checked by member; any other steps or inputs is bare.
	named map[*ast.IdentifierNode]bool
}

func (c *checker) fail(n ast.Node, msg, hint string) {
	c.errs = append(c.errs, at(c.src, n.Location().From, msg, hint))
}

func (c *checker) ref(n ast.Node, r Ref) {
	r.Line, r.Column = place(c.src, n.Location().From)
	c.refs = append(c.refs, r)
}

// walk visits n and everything under it. depth is how many list
// function predicates n is inside.
func (c *checker) walk(n ast.Node, depth int) {
	if n == nil {
		return
	}
	c.nodes++
	if c.nodes == MaxNodes+1 {
		c.fail(n, fmt.Sprintf("the expression has more than %d parts", MaxNodes),
			"split it into smaller expressions or steps")
	}
	switch n := n.(type) {
	case *ast.NilNode, *ast.IntegerNode, *ast.FloatNode, *ast.BoolNode, *ast.StringNode,
		*ast.ConstantNode, *ast.PointerNode:
	case *ast.IdentifierNode:
		c.name(n)
	case *ast.UnaryNode:
		if !slices.Contains(allowedUnary, n.Operator) {
			h := ""
			if n.Operator == "+" {
				h = "a number needs no + sign"
			}
			c.fail(n, fmt.Sprintf("operator %q is not allowed", n.Operator), h)
		}
		c.walk(n.Node, depth)
	case *ast.BinaryNode:
		if h, ok := refused[n.Operator]; ok {
			c.fail(n, fmt.Sprintf("%q is not allowed", n.Operator), h)
		} else if !slices.Contains(allowedBinary, n.Operator) {
			c.fail(n, fmt.Sprintf("operator %q is not allowed", n.Operator), "")
		}
		c.walk(n.Left, depth)
		c.walk(n.Right, depth)
	case *ast.ChainNode:
		c.walk(n.Node, depth)
	case *ast.MemberNode:
		if n.Method {
			c.fail(n, "method calls are not allowed", "call a function instead: upper(x), not x.upper()")
		}
		if n.Optional {
			c.fail(n, "?. is not allowed", defaultHint)
		}
		c.member(n)
		c.walk(n.Node, depth)
		c.walk(n.Property, depth)
	case *ast.SliceNode:
		c.fail(n, "slicing is not allowed", "use list[0] or list[-1]")
		c.walk(n.Node, depth)
		c.walk(n.From, depth)
		c.walk(n.To, depth)
	case *ast.CallNode:
		id, ok := n.Callee.(*ast.IdentifierNode)
		if !ok {
			if m, isMember := n.Callee.(*ast.MemberNode); isMember {
				c.walk(m.Node, depth) // the method itself is reported by its MemberNode
				c.fail(m, "method calls are not allowed", "call a function instead: upper(x), not x.upper()")
			} else {
				c.fail(n, "only the listed functions can be called", "")
			}
		} else if !allowedFunction(id.Value) {
			c.fail(n, fmt.Sprintf("function %s is not allowed", id.Value), functionHint)
		}
		for _, a := range n.Arguments {
			c.walk(a, depth)
		}
	case *ast.BuiltinNode:
		if !allowedFunction(n.Name) {
			c.fail(n, fmt.Sprintf("function %s is not allowed", n.Name), functionHint)
		}
		if slices.Contains(listFunctions, n.Name) && len(n.Arguments) > 0 {
			if depth > 0 {
				c.fail(n, fmt.Sprintf("%s inside the predicate of another list function is not allowed", n.Name),
					"compute the inner list in an earlier step; nested list functions cost the square of the list size")
			}
			c.walk(n.Arguments[0], depth) // the list runs once
			for _, a := range n.Arguments[1:] {
				c.walk(a, depth+1)
			}
			return
		}
		for _, a := range n.Arguments {
			c.walk(a, depth)
		}
	case *ast.PredicateNode:
		c.walk(n.Node, depth)
	case *ast.ConditionalNode:
		c.walk(n.Cond, depth)
		c.walk(n.Exp1, depth)
		c.walk(n.Exp2, depth)
	case *ast.ArrayNode:
		for _, e := range n.Nodes {
			c.walk(e, depth)
		}
	case *ast.MapNode:
		for _, p := range n.Pairs {
			c.walk(p, depth)
		}
	case *ast.PairNode:
		c.walk(n.Key, depth)
		c.walk(n.Value, depth)
	case *ast.VariableDeclaratorNode:
		// The engine places the node at its "="; point at the "let".
		from := n.Location().From
		if r := []rune(c.src); from <= len(r) {
			if i := strings.LastIndex(string(r[:from]), "let"); i >= 0 {
				from = len([]rune(c.src[:i]))
			}
		}
		c.errs = append(c.errs, at(c.src, from, `"let" is not allowed`, refused["let"]))
	default:
		c.fail(n, fmt.Sprintf("this syntax is not allowed (%s)", strings.TrimPrefix(fmt.Sprintf("%T", n), "*ast.")), "")
	}
}

const functionHint = "the functions are map, filter, all, any, len, lower, upper, trim, split, join, round, int, float, " +
	"string, flatten, today, now, date, format_date and add_days"

func allowedFunction(name string) bool {
	if slices.Contains(builtins, name) {
		return true
	}
	_, ok := ownNames[name]
	return ok && !strings.HasPrefix(name, "__")
}

// ownNames are the sandbox's own functions, filled from functions().
var ownNames = func() map[string]bool {
	m := map[string]bool{}
	for _, f := range functions(nil, nil) {
		m[f.name] = true
	}
	return m
}()

// name checks a name that isn't called: steps, inputs or item.
func (c *checker) name(n *ast.IdentifierNode) {
	switch {
	case strings.HasPrefix(n.Value, "$"), strings.HasPrefix(n.Value, "__"):
		c.fail(n, fmt.Sprintf("name %q is not allowed", n.Value), "names are steps, inputs and item")
	case n.Value == "steps" || n.Value == "inputs":
		// A whole steps or inputs would read every step, later ones
		// too, past the reference check.
		if !c.named[n] {
			c.fail(n, fmt.Sprintf("%s needs a name after it", n.Value), namedHint(n.Value))
		}
	case allowedFunction(n.Value):
		c.fail(n, fmt.Sprintf("%s is a function, call it: %s(x)", n.Value, n.Value), "")
	case n.Value == "item":
		if c.scope != nil && !c.scope.Item {
			c.fail(n, "item is not available here",
				"item is set only in the with and if of a step with for_each, and in transform.map fields and transform.filter conditions")
		}
		c.ref(n, Ref{Kind: "item"})
	}
}

// member checks steps.<id>.<output> and inputs.<name>, and records them.
func (c *checker) member(n *ast.MemberNode) {
	if id, ok := n.Node.(*ast.IdentifierNode); ok && (id.Value == "steps" || id.Value == "inputs") {
		if c.named == nil {
			c.named = map[*ast.IdentifierNode]bool{}
		}
		c.named[id] = true // reported here, not again as a bare name
		s, ok := n.Property.(*ast.StringNode)
		if !ok {
			c.fail(n, fmt.Sprintf("%s needs a name after it", id.Value), namedHint(id.Value))
			return
		}
		if id.Value == "inputs" {
			if c.scope != nil && c.scope.Inputs != nil && !slices.Contains(c.scope.Inputs, s.Value) {
				c.fail(n.Property, fmt.Sprintf("input %q is not declared", s.Value), declared("inputs", c.scope.Inputs))
			}
			c.ref(id, Ref{Kind: "inputs", Name: s.Value})
			return
		}
		if c.scope != nil {
			if _, ok := c.scope.Steps[s.Value]; !ok {
				c.fail(n.Property, fmt.Sprintf("%q is not an earlier step", s.Value), declared("earlier steps", keys(c.scope.Steps)))
			}
		}
		if !c.outputs[n] {
			c.ref(id, Ref{Kind: "steps", Name: s.Value})
		}
		return
	}
	// steps.<id>.<output>
	inner, ok := n.Node.(*ast.MemberNode)
	if !ok {
		return
	}
	id, ok := inner.Node.(*ast.IdentifierNode)
	if !ok || id.Value != "steps" {
		return
	}
	step, ok := inner.Property.(*ast.StringNode)
	if !ok {
		return
	}
	out, ok := n.Property.(*ast.StringNode)
	if !ok {
		c.fail(n, fmt.Sprintf("steps.%s needs an output name after it", step.Value), "write steps.<id>.<output>")
		return
	}
	if c.scope != nil {
		if outs, known := c.scope.Steps[step.Value]; known && outs != nil && !slices.Contains(outs, out.Value) {
			c.fail(n.Property, fmt.Sprintf("step %q has no output %q", step.Value, out.Value),
				declared("outputs", outs))
		}
	}
	if c.outputs == nil {
		c.outputs = map[ast.Node]bool{}
	}
	c.outputs[inner] = true
	c.ref(id, Ref{Kind: "steps", Name: step.Value, Output: out.Value})
}

func namedHint(name string) string {
	if name == "steps" {
		return "write steps.<id>.<output>"
	}
	return "write inputs.<name>"
}

func declared(what string, names []string) string {
	if len(names) == 0 {
		return "there are no " + what
	}
	names = slices.Sorted(slices.Values(names)) // a copy: the Scope may be shared
	if len(names) > 20 {
		names = append(names[:20:20], "…")
	}
	return what + ": " + strings.Join(names, ", ")
}

func keys(m map[string][]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
