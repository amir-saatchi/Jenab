package expr

import (
	"slices"

	"github.com/expr-lang/expr/ast"
	"github.com/expr-lang/expr/parser"
)

// Part is one ${{ … }} of a string, as Parts finds it.
type Part struct {
	Texts []Text
	Refs  []Ref
}

// Text is a text an expression writes out that can be in its result: not
// one it only compares with, a condition or a field's name. Texts joined
// by + are one.
type Text struct {
	Value string
	// Before is the text written out in front of it in the same +, and
	// Joined says something is in front, written out or not.
	Before string
	Joined bool
	// Goes says that something follows it in the same +.
	Goes bool
	// Arg says a function takes it, so the result may hold it changed.
	Arg bool
}

// Parts are the expressions of the string s, in order. An expression that
// doesn't parse has no texts, and an unclosed one gives nil: compiling s
// reports both.
func Parts(s string) []Part {
	_, spans, err := scan(s)
	if err != nil {
		return nil
	}
	out := make([]Part, len(spans))
	for i, sp := range spans {
		src := s[sp.from:sp.to]
		if len(src) > MaxSource {
			continue
		}
		tree, err := parser.Parse(src)
		if err != nil {
			continue
		}
		c := &checker{src: src}
		c.walk(tree.Node, 0)
		out[i].Refs = c.refs
		texts(tree.Node, Text{}, &out[i].Texts)
	}
	return out
}

// texts adds the texts of n to out; in is where n stands.
func texts(n ast.Node, in Text, out *[]Text) {
	switch n := n.(type) {
	case *ast.StringNode:
		if in.Value = n.Value; in.Value != "" {
			*out = append(*out, in)
		}
	case *ast.ChainNode:
		texts(n.Node, in, out)
	case *ast.PredicateNode:
		texts(n.Node, in, out)
	case *ast.MemberNode:
		texts(n.Node, in, out) // ["a", "b"][0]
	case *ast.ConditionalNode:
		texts(n.Exp1, in, out)
		texts(n.Exp2, in, out)
	case *ast.ArrayNode:
		for _, e := range n.Nodes {
			texts(e, in, out)
		}
	case *ast.MapNode:
		for _, p := range n.Pairs {
			texts(p, in, out)
		}
	case *ast.PairNode:
		texts(n.Value, in, out)
	case *ast.BinaryNode:
		switch n.Operator {
		case "??":
			texts(n.Left, in, out)
			texts(n.Right, in, out)
		case "+":
			sum(n, in, out)
		}
	case *ast.CallNode:
		if id, ok := n.Callee.(*ast.IdentifierNode); ok {
			callTexts(id.Value, n.Arguments, in, out)
		}
	case *ast.BuiltinNode:
		callTexts(n.Name, n.Arguments, in, out)
	}
}

// callTexts adds the texts of a function's arguments that can be in its
// result.
func callTexts(name string, args []ast.Node, in Text, out *[]Text) {
	switch name {
	case "len", "all", "any", "round", "int", "float", "today", "now", "date", "add_days":
		return
	case "map":
	case "filter", "string", "lower", "upper", "trim", "flatten":
		args = args[:min(1, len(args))]
	default:
		in.Arg = true // split, join, format_date with its layout
	}
	for _, a := range args {
		texts(a, in, out)
	}
}

// sum adds the texts of a + b + …, those next to each other as one.
func sum(n *ast.BinaryNode, in Text, out *[]Text) {
	terms := slices.DeleteFunc(sumTerms(n), func(n ast.Node) bool {
		s, ok := n.(*ast.StringNode)
		return ok && s.Value == ""
	})
	for i, t := range terms {
		at := in
		at.Joined, at.Goes = in.Joined || i > 0, in.Goes || i < len(terms)-1
		texts(t, at, out)
		if s, ok := t.(*ast.StringNode); ok {
			in.Before += s.Value
		}
	}
}

// sumTerms are the terms of a + b + …, texts next to each other as one.
func sumTerms(n ast.Node) []ast.Node {
	var terms []ast.Node
	var flat func(n ast.Node)
	flat = func(n ast.Node) {
		if b, ok := n.(*ast.BinaryNode); ok && b.Operator == "+" {
			flat(b.Left)
			flat(b.Right)
			return
		}
		if s, ok := n.(*ast.StringNode); ok && len(terms) > 0 {
			if last, ok := terms[len(terms)-1].(*ast.StringNode); ok {
				terms[len(terms)-1] = &ast.StringNode{Value: last.Value + s.Value}
				return
			}
		}
		terms = append(terms, n)
	}
	flat(n)
	return terms
}

// Start is one way in which the value of an expression can begin.
type Start struct {
	Text string // written out, when Item is false
	// Item says it is the item of a for_each, or its field Field.
	Item  bool
	Field string
	Goes  bool // something may follow it
}

// Starts are all the ways in which the first expression of the string s
// can begin, or false when one of them is neither a text written out nor
// an item.
func Starts(s string) ([]Start, bool) {
	_, spans, err := scan(s)
	if err != nil || len(spans) == 0 || spans[0].to-spans[0].from > MaxSource {
		return nil, false
	}
	tree, perr := parser.Parse(s[spans[0].from:spans[0].to])
	if perr != nil {
		return nil, false
	}
	var out []Start
	ok := starts(tree.Node, false, &out)
	return out, ok
}

func starts(n ast.Node, goes bool, out *[]Start) bool {
	switch n := n.(type) {
	case *ast.StringNode:
		*out = append(*out, Start{Text: n.Value, Goes: goes})
		return true
	case *ast.IdentifierNode:
		*out = append(*out, Start{Item: true, Goes: goes})
		return n.Value == "item"
	case *ast.MemberNode:
		id, ok := n.Node.(*ast.IdentifierNode)
		f, named := n.Property.(*ast.StringNode)
		if !ok || !named || id.Value != "item" {
			return false
		}
		*out = append(*out, Start{Item: true, Field: f.Value, Goes: goes})
		return true
	case *ast.ConditionalNode:
		return starts(n.Exp1, goes, out) && starts(n.Exp2, goes, out)
	case *ast.BinaryNode:
		if n.Operator == "+" {
			terms := sumTerms(n)
			return starts(terms[0], goes || len(terms) > 1, out)
		}
	}
	return false
}
