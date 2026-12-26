package expr

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// The sandbox's integers are Go ints, which must hold every int64 a JSON
// number decodes to: this line doesn't compile where int is 32 bits.
const _ = uint(math.MaxInt - math.MaxInt64)

// errMissing marks a missing field or index, which ?? turns into nil.
var errMissing = errors.New("missing")

type missing struct {
	msg, hint string
	// in is the object without the field. Its fields are listed only when
	// the error is told, as ?? drops most of these errors.
	in map[string]any
}

func (m *missing) Error() string {
	if m.in == nil {
		return m.msg
	}
	return m.msg + "; " + thereAre(m.in)
}

func (m *missing) Is(target error) bool { return target == errMissing }

// defaultHint is for an index and for ?., not for a missing field or null:
// there it would hide a wrong name, or an answer that isn't JSON.
const defaultHint = "use ?? for a default"

// kind names a value's type the way a pipeline author knows it.
func kind(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case string:
		return "text"
	case bool:
		return "true/false"
	case int, int64, float64:
		return "number"
	case []any:
		return "list"
	case map[string]any:
		return "object"
	}
	return fmt.Sprintf("%T", v)
}

// fetch reads a field of an object or an item of a list, strictly.
func fetch(obj, key any) (any, error) {
	switch o := obj.(type) {
	case map[string]any:
		k, ok := key.(string)
		if !ok {
			return nil, fmt.Errorf("cannot read [%v] of an object: its fields have names", key)
		}
		v, ok := o[k]
		if !ok {
			return nil, &missing{msg: fmt.Sprintf("missing field %q", k), in: o}
		}
		return v, nil
	case []any:
		i, ok := whole(key)
		if !ok {
			if k, isText := key.(string); isText {
				return nil, hint(fmt.Sprintf("map(list, .%s) reads it from each item, list[0].%s from the first", k, k),
					"cannot read field %q of a list", k)
			}
			return nil, fmt.Errorf("a list index must be a whole number, not %s", kind(key))
		}
		n := int64(len(o))
		if i < 0 {
			i += n
		}
		if i < 0 || i >= n {
			return nil, &missing{msg: fmt.Sprintf("missing index %v (the list has %d items)", key, len(o)), hint: defaultHint}
		}
		return o[i], nil
	case nil:
		return nil, &missing{msg: fmt.Sprintf("cannot read %s of null", show(key))}
	}
	return nil, fmt.Errorf("cannot read %s of %s", show(key), kind(obj))
}

func show(key any) string {
	if k, ok := key.(string); ok {
		return strconv.Quote(k)
	}
	return fmt.Sprintf("[%v]", key)
}

// whole returns v as an int64 when it is a whole number.
func whole(v any) (int64, bool) {
	switch x := v.(type) {
	case int:
		return int64(x), true
	case int64:
		return x, true
	case float64:
		if x == math.Trunc(x) && x >= -(1<<63) && x < 1<<63 {
			return int64(x), true
		}
	}
	return 0, false
}

func integer(v any) (int64, bool) {
	switch x := v.(type) {
	case int:
		return int64(x), true
	case int64:
		return x, true
	}
	return 0, false
}

func float(v any) (float64, bool) {
	switch x := v.(type) {
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case float64:
		return x, true
	}
	return 0, false
}

var (
	errOverflow = &hinted{msg: "integer overflow", hint: "use float(x) for numbers this large"}
	errTooLarge = &hinted{msg: "the number is too large", hint: "numbers go up to about 1.8e308"}
	errDivZero  = &hinted{msg: "division by zero", hint: "check the divisor first: b == 0 ? 0 : a / b"}
)

var verbs = map[string]string{"+": "add", "-": "subtract", "*": "multiply", "/": "divide"}

// arith does +, -, * and /. Integer +, - and * check overflow; / always
// gives a float, as the engine's does, and refuses zero; a float result
// must be finite.
func arith(op string, x, y any) (any, error) {
	if op != "/" {
		if a, ok := integer(x); ok {
			if b, ok := integer(y); ok {
				return intArith(op, a, b)
			}
		}
	}
	a, ok1 := float(x)
	b, ok2 := float(y)
	if !ok1 || !ok2 {
		if op == "+" && (kind(x) == "text" || kind(y) == "text") {
			return nil, hint("string(x) turns a value into text", "cannot add %s to %s", kind(y), kind(x))
		}
		return nil, fmt.Errorf("cannot %s %s and %s", verbs[op], kind(x), kind(y))
	}
	var r float64
	switch op {
	case "+":
		r = a + b
	case "-":
		r = a - b
	case "*":
		r = a * b
	case "/":
		if b == 0 {
			return nil, errDivZero
		}
		r = a / b
	}
	if math.IsInf(r, 0) || math.IsNaN(r) {
		return nil, errTooLarge
	}
	return r, nil
}

func intArith(op string, a, b int64) (any, error) {
	var r int64
	switch op {
	case "+":
		r = a + b
		if (b > 0 && r < a) || (b < 0 && r > a) {
			return nil, errOverflow
		}
	case "-":
		r = a - b
		if (b > 0 && r > a) || (b < 0 && r < a) {
			return nil, errOverflow
		}
	case "*":
		if a != 0 && b != 0 {
			r = a * b
			if r/b != a || (a == -1 && b == math.MinInt64) || (b == -1 && a == math.MinInt64) {
				return nil, errOverflow
			}
		}
	}
	return int(r), nil
}

// compareOp does ==, !=, <, >, <=, >=, contains, startsWith and endsWith,
// counting the work against the comparison budget.
func compareOp(b *budget, op string, x, y any) (out any, err error) {
	switch op {
	case "==", "!=":
		eq, err := equal(b, x, y, 0)
		if err != nil {
			return nil, err
		}
		return eq == (op == "=="), nil
	case "contains", "startsWith", "endsWith":
		s, ok1 := x.(string)
		t, ok2 := y.(string)
		if !ok1 || !ok2 {
			return nil, fmt.Errorf("%s needs text on both sides, not %s and %s", op, kind(x), kind(y))
		}
		if op == "contains" {
			if err := b.compare(textUnits(len(s))); err != nil {
				return nil, err
			}
			return strings.Contains(s, t), nil
		}
		if err := b.compare(textUnits(len(t))); err != nil {
			return nil, err
		}
		if op == "startsWith" {
			return strings.HasPrefix(s, t), nil
		}
		return strings.HasSuffix(s, t), nil
	}
	// <, >, <=, >=: two numbers or two texts.
	var c int
	if s, ok := x.(string); ok {
		t, ok := y.(string)
		if !ok {
			return nil, fmt.Errorf("cannot compare %s %s %s", kind(x), op, kind(y))
		}
		if err := b.compare(textUnits(min(len(s), len(t)))); err != nil {
			return nil, err
		}
		c = strings.Compare(s, t)
	} else {
		var ok bool
		if c, ok = numCompare(x, y); !ok {
			return nil, fmt.Errorf("cannot compare %s %s %s", kind(x), op, kind(y))
		}
		if err := b.compare(1); err != nil {
			return nil, err
		}
	}
	switch op {
	case "<":
		return c < 0, nil
	case ">":
		return c > 0, nil
	case "<=":
		return c <= 0, nil
	}
	return c >= 0, nil
}

// numCompare compares two numbers exactly: -1, 0 or 1, and false when
// either isn't a number. An integer and a float compare by their exact
// values, so 9007199254740993 is more than 9007199254740992.0 although
// converting it to a float would make them equal.
func numCompare(x, y any) (int, bool) {
	a, aInt := integer(x)
	c, cInt := integer(y)
	switch {
	case aInt && cInt:
		return cmp3(a, c), true
	case aInt:
		f, ok := y.(float64)
		if !ok {
			return 0, false
		}
		return -floatVsInt(f, a), true
	case cInt:
		f, ok := x.(float64)
		if !ok {
			return 0, false
		}
		return floatVsInt(f, c), true
	}
	f, ok1 := x.(float64)
	g, ok2 := y.(float64)
	if !ok1 || !ok2 {
		return 0, false
	}
	switch {
	case f < g:
		return -1, true
	case f > g:
		return 1, true
	}
	return 0, true
}

// floatVsInt compares a finite float with an integer exactly.
func floatVsInt(f float64, i int64) int {
	switch {
	case f >= 1<<63:
		return 1
	case f < -(1 << 63):
		return -1
	}
	t := math.Trunc(f) // in range, so it converts exactly
	if c := cmp3(int64(t), i); c != 0 {
		return c
	}
	switch {
	case f > t:
		return 1
	case f < t:
		return -1
	}
	return 0
}

func cmp3(a, b int64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// equal compares two values, lists and objects item by item. Numbers
// compare by value, so the 1 a literal makes equals the int64 1 a step
// gave. Each value compared costs a unit, text a unit per 64 bytes.
func equal(b *budget, x, y any, depth int) (bool, error) {
	if depth > maxDepth {
		return false, fmt.Errorf("values nest more than %d deep", maxDepth)
	}
	if err := b.compare(1); err != nil {
		return false, err
	}
	switch a := x.(type) {
	case string:
		t, ok := y.(string)
		if !ok {
			return false, nil
		}
		if len(a) == len(t) {
			if err := b.compare(textUnits(len(a))); err != nil {
				return false, err
			}
		}
		return a == t, nil
	case []any:
		l, ok := y.([]any)
		if !ok || len(a) != len(l) {
			return false, nil
		}
		for i := range a {
			if eq, err := equal(b, a[i], l[i], depth+1); err != nil || !eq {
				return false, err
			}
		}
		return true, nil
	case map[string]any:
		m, ok := y.(map[string]any)
		if !ok || len(a) != len(m) {
			return false, nil
		}
		for k, v := range a {
			w, ok := m[k]
			if !ok {
				return false, nil
			}
			if eq, err := equal(b, v, w, depth+1); err != nil || !eq {
				return false, err
			}
		}
		return true, nil
	case nil:
		return y == nil, nil
	case bool:
		c, ok := y.(bool)
		return ok && a == c, nil
	}
	c, ok := numCompare(x, y)
	return ok && c == 0, nil
}

// in looks needle up in a list (each item compared, and counted) or among
// an object's fields (one lookup).
func in(b *budget, needle, coll any) (any, error) {
	switch c := coll.(type) {
	case []any:
		for _, v := range c {
			eq, err := equal(b, needle, v, 0)
			if err != nil {
				return nil, err
			}
			if eq {
				return true, nil
			}
		}
		return false, nil
	case map[string]any:
		k, ok := needle.(string)
		if !ok {
			return nil, fmt.Errorf("in looks up a field name, which is text, not %s", kind(needle))
		}
		if err := b.compare(1); err != nil {
			return nil, err
		}
		_, found := c[k]
		return found, nil
	case nil:
		return false, nil
	}
	return nil, fmt.Errorf("in needs a list or an object on its right, not %s", kind(coll))
}
