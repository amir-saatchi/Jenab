package expr

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync/atomic"
	"unicode/utf8"
)

// Limits per evaluation on top of the per-expression ones in check.go
// (SPEC 6.4).
const (
	// MaxText is the longest text an evaluation may build: one result
	// of +, a text function, or a string with expressions inside.
	MaxText = 1 << 20
	// MaxBuilt is all the text one evaluation may build together, so a
	// chain of + that copies its text again and again stays bounded.
	MaxBuilt = 8 << 20
	// MaxCompare bounds the comparison work of one evaluation, in units
	// of one list element or 64 bytes of text compared. in over a list,
	// ==, <, contains and the like count against it, so a comparison
	// inside a predicate can't cost the square of a list's size.
	MaxCompare = 10_000_000
	// maxElems is how many list elements the sandbox's own functions
	// (split, flatten) may make in one evaluation, the same as the
	// engine's memory budget for its builtins.
	maxElems = 1_000_000
)

// errStopped ends an evaluation that nobody waits for any more.
var errStopped = errors.New("evaluation stopped: its time ran out")

// budget is one evaluation's allowance and its environment. Every call
// it reaches through the rewritten tree also checks stop: once the
// watchdog gives up on an evaluation, its next read of a value or
// function call ends it, so an abandoned evaluation doesn't run on to
// its end.
type budget struct {
	built, elems, compared int
	env                    *Env
	stop                   *atomic.Bool
	vars                   map[string]any // what the engine runs with: only the budget
}

func newBudget(env *Env, stop *atomic.Bool) *budget {
	if env == nil {
		env = &Env{steps: map[string]any{}, inputs: map[string]any{}}
	}
	b := &budget{env: env, stop: stop}
	b.vars = map[string]any{"__budget": b}
	return b
}

func (b *budget) live() error {
	if b.stop.Load() {
		return errStopped
	}
	return nil
}

// room checks that a text of n bytes may be built, without counting it.
func (b *budget) room(n int) error {
	if n < 0 || n > MaxText {
		return hint("work on less text, or in smaller parts",
			"the expression would build a text longer than %d bytes", MaxText)
	}
	if b.built+n > MaxBuilt {
		return hint("work on less text, or in smaller parts",
			"the expression built more than %d bytes of text in all", MaxBuilt)
	}
	return b.live()
}

// build counts a text of n bytes.
func (b *budget) build(n int) error {
	if err := b.room(n); err != nil {
		return err
	}
	b.built += n
	return nil
}

// take counts s as built text and returns it.
func (b *budget) take(s string) (string, error) {
	if err := b.build(len(s)); err != nil {
		return "", err
	}
	return s, nil
}

// list counts n new list elements.
func (b *budget) list(n int) error {
	if b.elems+n > maxElems {
		return hint("work on fewer items", "the expression built more than %d list elements", maxElems)
	}
	b.elems += n
	return b.live()
}

// compare counts comparison work.
func (b *budget) compare(units int) error {
	b.compared += units
	if b.compared > MaxCompare {
		return hint("look items up in a smaller list, or compare in an earlier step",
			"the expression compares too much: more than %d list items or %d MB of text", MaxCompare, MaxCompare*64>>20)
	}
	return b.live()
}

// textUnits is the comparison work of reading n bytes of text.
func textUnits(n int) int { return n/64 + 1 }

// textOf is how a value reads as text: in a string with an expression in
// it, and from string(). Text stays as it is, nil is empty, whole numbers
// have no fraction, and lists and objects are JSON. Only the JSON is new
// text and counted; the caller counts the text it builds from the
// result.
func textOf(b *budget, v any) (string, error) {
	switch x := v.(type) {
	case string:
		return x, nil
	case nil:
		return "", nil
	case bool:
		return strconv.FormatBool(x), nil
	case int:
		return strconv.Itoa(x), nil
	case int64:
		return strconv.FormatInt(x, 10), nil
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return "", hint("check for a division by zero", "a number that is not finite can't be written as text")
		}
		return formatFloat(x), nil
	case []any, map[string]any:
		// Whole numbers as integers, -0 as 0, and no Inf or NaN, as in
		// a result; then measure, so a large value fails before it is
		// written.
		n, _, err := norm(x, 0, true)
		if err != nil {
			return "", err
		}
		limit := min(MaxText, MaxBuilt-b.built)
		if size, ok := jsonSize(n, limit, 0); !ok {
			return "", b.room(size)
		}
		out, err := marshal(n)
		if err != nil {
			return "", err
		}
		return b.take(out)
	}
	return "", fmt.Errorf("cannot write a value of type %T as text", v)
}

func marshal(v any) (string, error) {
	var sb strings.Builder
	enc := json.NewEncoder(&sb)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		var ue *json.UnsupportedValueError
		if errors.As(err, &ue) {
			return "", hint("check for a division by zero", "a number that is not finite can't be written as text")
		}
		return "", fmt.Errorf("cannot write this value as text: %v", err)
	}
	return strings.TrimSuffix(sb.String(), "\n"), nil
}

// jsonSize returns the length of v's JSON, and whether it is at most
// limit. It stops as soon as the size passes limit. Numbers, true, false
// and null are sized exactly; a string at least as long as its JSON (an
// escape is counted at its longest).
func jsonSize(v any, limit, depth int) (int, bool) {
	if depth > maxDepth {
		return limit + 1, false
	}
	var n int
	switch x := v.(type) {
	case nil:
		n = 4
	case bool:
		n = 5
		if x {
			n = 4
		}
	case int:
		n = intLen(int64(x))
	case int64:
		n = intLen(x)
	case float64:
		n = len(formatFloat(x))
	case string:
		n := stringSize(x)
		return n, n <= limit
	case []any:
		n = 2 + max(len(x)-1, 0) // brackets and commas
		for _, y := range x {
			m, ok := jsonSize(y, limit-n, depth+1)
			n += m
			if !ok || n > limit {
				return n, false
			}
		}
	case map[string]any:
		n = 2 + max(len(x)-1, 0) // braces and commas
		for k, y := range x {
			n += stringSize(k) + 1 // and the colon
			m, ok := jsonSize(y, limit-n, depth+1)
			n += m
			if !ok || n > limit {
				return n, false
			}
		}
	default:
		return limit + 1, false
	}
	return n, n <= limit
}

// intLen is the length of i written in decimal.
func intLen(i int64) int {
	n := 1
	if i < 0 {
		n++
		if i == math.MinInt64 {
			return 20
		}
		i = -i
	}
	for i >= 10 {
		i /= 10
		n++
	}
	return n
}

// stringSize is at least the length of s as a JSON string.
func stringSize(s string) int {
	n := 2
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == '"' || r == '\\' || r == '\n' || r == '\r' || r == '\t':
			n += 2
		case r < 0x20, r == '\u2028', r == '\u2029', r == utf8.RuneError && size == 1:
			n += 6
		default:
			n += size
		}
		i += size
	}
	return n
}

// formatFloat writes a number exactly as encoding/json does, so text and
// JSON agree, except that -0 is 0.
func formatFloat(f float64) string {
	if f == 0 {
		return "0" // and -0
	}
	format := byte('f')
	if a := math.Abs(f); a < 1e-6 || a >= 1e21 {
		format = 'e'
	}
	b := strconv.AppendFloat(nil, f, format, -1, 64)
	if format == 'e' {
		// 1e-07 is written 1e-7.
		if n := len(b); n >= 4 && b[n-4] == 'e' && b[n-3] == '-' && b[n-2] == '0' {
			b[n-2] = b[n-1]
			b = b[:n-1]
		}
	}
	return string(b)
}
