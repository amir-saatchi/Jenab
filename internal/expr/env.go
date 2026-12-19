package expr

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Vars is what an expression may read: the outputs of earlier steps
// (steps.<id>.<output>), the run's inputs and, for per-item expressions,
// the current item. Every value is JSON-like: map[string]any, []any,
// string, a number (int, int64 or float64), bool or nil. NewEnv checks
// that once, so a Go value with methods never reaches the engine.
type Vars struct {
	Steps  map[string]any
	Inputs map[string]any
}

// Env is a checked Vars, ready for evaluation. Its numbers are
// normalised: whole numbers are int64, as the loader gives them, also
// when they came as a whole float64 (json.Unmarshal into any). The
// values are read, never changed, and may still be read by an
// evaluation that timed out: the caller must not change them afterwards
// either.
type Env struct {
	steps, inputs map[string]any
	item          any
	hasItem       bool
}

// NewEnv checks that every value in v is JSON-like and normalises its
// numbers, copying only the lists and objects that change.
func NewEnv(v Vars) (*Env, error) {
	steps, err := envMap(v.Steps, "steps")
	if err != nil {
		return nil, err
	}
	inputs, err := envMap(v.Inputs, "inputs")
	if err != nil {
		return nil, err
	}
	return &Env{steps: steps, inputs: inputs}, nil
}

func envMap(m map[string]any, name string) (map[string]any, error) {
	if m == nil {
		return map[string]any{}, nil
	}
	v, _, err := norm(m, 0, false)
	if err != nil {
		return nil, at0(name, err)
	}
	return v.(map[string]any), nil
}

// WithItem returns a copy of e with item set, for a per-item expression.
// Only the item is checked, so the cost doesn't grow with the steps.
// A nil Env is an empty one, as for Eval.
func (e *Env) WithItem(item any) (*Env, error) {
	if e == nil {
		e = &Env{steps: map[string]any{}, inputs: map[string]any{}}
	}
	v, _, err := norm(item, 0, false)
	if err != nil {
		return nil, at0("item", err)
	}
	out := *e
	out.item, out.hasItem = v, true
	return &out, nil
}

// maxDepth is how deeply values may nest. Decoded JSON and YAML stop
// well before it; it keeps the walks off the stack's limit for a value
// built in Go.
const maxDepth = 10_000

// maxExact is the largest whole float64 taken as an integer: above it a
// float64 no longer holds every whole number, as in the view loader.
const maxExact = 1 << 53

// pathError is a value refused somewhere inside a list or object.
type pathError struct {
	path []string // innermost last
	msg  string
	err  error // with a hint, for a result
}

func (e *pathError) Error() string {
	if len(e.path) == 0 {
		return e.msg
	}
	return strings.Join(e.path, "") + ": " + e.msg
}

func (e *pathError) Unwrap() error { return e.err }

func inside(seg string, err error) error {
	if pe, ok := err.(*pathError); ok {
		pe.path = append([]string{seg}, pe.path...)
		return pe
	}
	return err
}

func at0(name string, err error) error {
	return inside(name, err)
}

// norm checks that v is JSON-like and normalises its numbers: int and a
// whole float64 up to 2^53 become int64. It returns v itself when
// nothing changed. A result (result true) may not hold a number that
// isn't finite; the environment can't either.
func norm(v any, depth int, result bool) (any, bool, error) {
	if depth > maxDepth {
		return nil, false, &pathError{msg: fmt.Sprintf("values nest more than %d deep", maxDepth)}
	}
	switch x := v.(type) {
	case nil, string, bool, int64:
		return x, false, nil
	case int:
		return int64(x), true, nil
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			if result {
				return nil, false, &pathError{msg: "the result is not a finite number",
					err: hint("check for a division by zero", "the result is not a finite number")}
			}
			return nil, false, &pathError{msg: "NaN and infinity are not allowed"}
		}
		if x == math.Trunc(x) && math.Abs(x) <= maxExact {
			return int64(x), true, nil
		}
		return x, false, nil
	case []any:
		var out []any
		for i, y := range x {
			r, changed, err := norm(y, depth+1, result)
			if err != nil {
				return nil, false, inside("["+strconv.Itoa(i)+"]", err)
			}
			if changed && out == nil {
				out = make([]any, len(x))
				copy(out, x[:i])
			}
			if out != nil {
				out[i] = r
			}
		}
		if out == nil {
			return x, false, nil
		}
		return out, true, nil
	case map[string]any:
		var out map[string]any
		for k, y := range x {
			r, changed, err := norm(y, depth+1, result)
			if err != nil {
				return nil, false, inside("."+k, err)
			}
			if changed && out == nil {
				out = make(map[string]any, len(x))
				for k2, y2 := range x {
					out[k2] = y2
				}
			}
			if out != nil {
				out[k] = r
			}
		}
		if out == nil {
			return x, false, nil
		}
		return out, true, nil
	}
	if result {
		return nil, false, &pathError{msg: fmt.Sprintf("the result has a value of type %T, which is not JSON-like", v)}
	}
	return nil, false, &pathError{msg: fmt.Sprintf("a value of type %T is not allowed in an expression's environment; only JSON-like values are", v)}
}

// result turns what the engine returned into a JSON-like value with
// normalised numbers (see norm). A list or object that needs no change
// is returned as it is, so passing a large step output through copies
// nothing.
func result(v any) (any, error) {
	r, _, err := norm(v, 0, true)
	return r, err
}
