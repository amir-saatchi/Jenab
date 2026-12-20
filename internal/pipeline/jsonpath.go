package pipeline

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// JSONPath for json.extract (SPEC 6.5), on JSON-like values. It has the
// common forms, without a dependency:
//
//	$                    the input
//	.name, ['name']      a field (["name"] too)
//	[2], [-1]            an element; a negative index counts from the end
//	.*, [*]              every field or element
//	[0,2], ['a','b']     several
//	[1:3], [:2], [-2:]   a slice, without a step
//	..name, ..*          a field, or everything, at any depth
//
// A path with no *, list, slice or .. is definite: it gives one value,
// and a missing field or element is an error, as in expressions (6.4). Any
// other path gives the list of what it finds, maybe empty. Filters
// ([?(...)]) are refused: transform.filter does that.

// jsonPath is a parsed path.
type jsonPath struct {
	segs     []pathSeg
	definite bool
}

type segKind int

const (
	segNames   segKind = iota // fields by name
	segIndexes                // elements by index
	segAll                    // every field or element
	segSlice                  // elements from:to
)

type pathSeg struct {
	kind     segKind
	deep     bool // ..: at this level and every level below
	names    []string
	indexes  []int
	from, to *int
}

// maxPathLen bounds a path's text.
const maxPathLen = 4096

func parseJSONPath(p string) (*jsonPath, error) {
	if len(p) > maxPathLen {
		return nil, fmt.Errorf("the path is %d bytes; at most %d", len(p), maxPathLen)
	}
	s := strings.TrimSpace(p)
	if !strings.HasPrefix(s, "$") {
		return nil, fmt.Errorf("a JSONPath starts with $, as $.data[0].price")
	}
	out := &jsonPath{definite: true}
	i := 1
	for i < len(s) {
		var seg pathSeg
		switch {
		case strings.HasPrefix(s[i:], ".."):
			seg.deep = true
			i += 2
			if i < len(s) && s[i] == '[' {
				n, err := parseBracket(s, i, &seg)
				if err != nil {
					return nil, err
				}
				i = n
			} else {
				n, err := parseDotName(s, i, &seg)
				if err != nil {
					return nil, err
				}
				i = n
			}
		case s[i] == '.':
			n, err := parseDotName(s, i+1, &seg)
			if err != nil {
				return nil, err
			}
			i = n
		case s[i] == '[':
			n, err := parseBracket(s, i, &seg)
			if err != nil {
				return nil, err
			}
			i = n
		default:
			return nil, fmt.Errorf("at %d of the path: expected . or [ but found %q", i+1, s[i])
		}
		if seg.deep || seg.kind == segAll || seg.kind == segSlice || len(seg.names)+len(seg.indexes) > 1 {
			out.definite = false
		}
		out.segs = append(out.segs, seg)
	}
	return out, nil
}

func parseDotName(s string, i int, seg *pathSeg) (int, error) {
	if i < len(s) && s[i] == '*' {
		seg.kind = segAll
		return i + 1, nil
	}
	j := i
	for j < len(s) && s[j] != '.' && s[j] != '[' {
		j++
	}
	if j == i {
		return 0, fmt.Errorf("at %d of the path: a name is missing after the dot", i+1)
	}
	name := s[i:j]
	if strings.Trim(name, "0123456789") == "" {
		return 0, fmt.Errorf("at %d of the path: .%s is not an index; write [%s] for a list's element, or ['%s'] for a field named %s", i+1, name, name, name, name)
	}
	if strings.ContainsAny(name, " \t'\"]()?@") {
		return 0, fmt.Errorf("at %d of the path: %q is not a plain name; write it as ['%s']", i+1, name, name)
	}
	seg.kind, seg.names = segNames, []string{name}
	return j, nil
}

func parseBracket(s string, i int, seg *pathSeg) (int, error) {
	i++ // [
	skip := func() {
		for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
	}
	skip()
	if i >= len(s) {
		return 0, fmt.Errorf("the path ends inside [")
	}
	switch {
	case s[i] == '?' || s[i] == '(':
		return 0, fmt.Errorf("at %d of the path: filters and scripts aren't supported; use transform.filter on the list", i+1)
	case s[i] == '*':
		i++
		skip()
		if i >= len(s) || s[i] != ']' {
			return 0, fmt.Errorf("at %d of the path: expected ] after *", i+1)
		}
		seg.kind = segAll
		return i + 1, nil
	case s[i] == '\'' || s[i] == '"':
		seg.kind = segNames
		for {
			q := s[i]
			var b strings.Builder
			i++
			for i < len(s) && s[i] != q {
				if s[i] == '\\' && i+1 < len(s) {
					i++
				}
				b.WriteByte(s[i])
				i++
			}
			if i >= len(s) {
				return 0, fmt.Errorf("the path has a name whose quote isn't closed")
			}
			seg.names = append(seg.names, b.String())
			i++
			skip()
			if i < len(s) && s[i] == ',' {
				i++
				skip()
				if i < len(s) && (s[i] == '\'' || s[i] == '"') {
					continue
				}
				return 0, fmt.Errorf("at %d of the path: expected a quoted name after ,", i+1)
			}
			break
		}
	default:
		j := i
		for j < len(s) && s[j] != ']' {
			j++
		}
		if j >= len(s) {
			return 0, fmt.Errorf("the path has a [ that isn't closed")
		}
		body := strings.TrimSpace(s[i:j])
		at := i + 1
		i = j
		if strings.Contains(body, ":") {
			parts := strings.Split(body, ":")
			if len(parts) != 2 {
				return 0, fmt.Errorf("at %d of the path: a slice is [from:to], without a step", at)
			}
			seg.kind = segSlice
			for k, part := range parts {
				part = strings.TrimSpace(part)
				if part == "" {
					continue
				}
				n, err := strconv.Atoi(part)
				if err != nil {
					return 0, fmt.Errorf("at %d of the path: %q is not a whole number", at, part)
				}
				if k == 0 {
					seg.from = &n
				} else {
					seg.to = &n
				}
			}
		} else {
			seg.kind = segIndexes
			for _, part := range strings.Split(body, ",") {
				n, err := strconv.Atoi(strings.TrimSpace(part))
				if err != nil {
					return 0, fmt.Errorf("at %d of the path: %q is not an index; quote a name, as ['%s']", at, strings.TrimSpace(part), strings.TrimSpace(part))
				}
				seg.indexes = append(seg.indexes, n)
			}
		}
	}
	skip()
	if i >= len(s) || s[i] != ']' {
		return 0, fmt.Errorf("at %d of the path: expected ]", i+1)
	}
	return i + 1, nil
}

// MaxPathResults bounds what one path gives, so a wildcard or deep scan
// of a large input stays bounded: the walk stops as soon as it passes it.
const MaxPathResults = 1_000_000

var maxPathResults = MaxPathResults // tests lower it

// eval applies the path to v. ctx stops a long walk.
func (p *jsonPath) eval(ctx context.Context, v any) (any, error) {
	cur := []any{v}
	where := "$"
	for _, seg := range p.segs {
		var next []any
		steps := 0
		// bound checks the results and ctx after each value looked at.
		bound := func() error {
			if len(next) > maxPathResults {
				return fmt.Errorf("the path finds more than %d values; narrow it, or filter with transform.filter", maxPathResults)
			}
			if steps++; steps%4096 == 0 {
				return ctx.Err()
			}
			return nil
		}
		for _, x := range cur {
			var err error
			if seg.deep {
				err = walk(x, func(y any) error {
					if err := seg.apply(y, &next, false, where); err != nil {
						return err
					}
					return bound()
				})
			} else if err = seg.apply(x, &next, p.definite, where); err == nil {
				err = bound()
			}
			if err != nil {
				return nil, err
			}
		}
		cur = next
		where += seg.String()
	}
	if p.definite {
		return cur[0], nil
	}
	if cur == nil {
		cur = []any{}
	}
	return cur, nil
}

// walk calls fn on v and on everything inside it, depth first; a map's
// fields in key order.
func walk(v any, fn func(any) error) error {
	if err := fn(v); err != nil {
		return err
	}
	switch x := v.(type) {
	case map[string]any:
		for _, k := range slices.Sorted(maps.Keys(x)) {
			if err := walk(x[k], fn); err != nil {
				return err
			}
		}
	case []any:
		for _, y := range x {
			if err := walk(y, fn); err != nil {
				return err
			}
		}
	}
	return nil
}

// apply adds to out what seg finds in v. strict makes a miss an error.
func (seg pathSeg) apply(v any, out *[]any, strict bool, where string) error {
	switch seg.kind {
	case segNames:
		m, ok := v.(map[string]any)
		if !ok {
			if strict {
				return fmt.Errorf("%s is %s, not an object, so it has no field %s", where, kindOf(v), seg.names[0])
			}
			return nil
		}
		for _, n := range seg.names {
			if x, ok := m[n]; ok {
				*out = append(*out, x)
			} else if strict {
				return fmt.Errorf("%s has no field %s", where, n)
			}
		}
	case segIndexes:
		l, ok := v.([]any)
		if !ok {
			if strict {
				return fmt.Errorf("%s is %s, not a list, so it has no element %d", where, kindOf(v), seg.indexes[0])
			}
			return nil
		}
		for _, i := range seg.indexes {
			j := i
			if j < 0 {
				j += len(l)
			}
			if j >= 0 && j < len(l) {
				*out = append(*out, l[j])
			} else if strict {
				return fmt.Errorf("%s has %d elements, so it has no element %d", where, len(l), i)
			}
		}
	case segAll:
		switch x := v.(type) {
		case map[string]any:
			for _, k := range slices.Sorted(maps.Keys(x)) {
				*out = append(*out, x[k])
			}
		case []any:
			*out = append(*out, x...)
		}
	case segSlice:
		l, ok := v.([]any)
		if !ok {
			return nil
		}
		from, to := 0, len(l)
		if seg.from != nil {
			from = *seg.from
		}
		if seg.to != nil {
			to = *seg.to
		}
		if from < 0 {
			from += len(l)
		}
		if to < 0 {
			to += len(l)
		}
		from, to = max(0, min(from, len(l))), max(0, min(to, len(l)))
		if from < to {
			*out = append(*out, l[from:to]...)
		}
	}
	return nil
}

func (seg pathSeg) String() string {
	var b strings.Builder
	if seg.deep {
		b.WriteString("..")
	}
	switch seg.kind {
	case segNames:
		if len(seg.names) == 1 && !seg.deep {
			b.WriteString("." + seg.names[0])
		} else {
			b.WriteString("['" + strings.Join(seg.names, "','") + "']")
		}
	case segIndexes:
		parts := make([]string, len(seg.indexes))
		for i, n := range seg.indexes {
			parts[i] = strconv.Itoa(n)
		}
		b.WriteString("[" + strings.Join(parts, ",") + "]")
	case segAll:
		b.WriteString("[*]")
	case segSlice:
		b.WriteString("[")
		if seg.from != nil {
			b.WriteString(strconv.Itoa(*seg.from))
		}
		b.WriteString(":")
		if seg.to != nil {
			b.WriteString(strconv.Itoa(*seg.to))
		}
		b.WriteString("]")
	}
	return b.String()
}
