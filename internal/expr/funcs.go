package expr

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// fn is a sandbox function: it gets the evaluation's budget first, then
// the arguments the expression gave.
type fn struct {
	name  string
	call  func(b *budget, args []any) (any, error)
	types []any // signatures for the compile check, budget first
}

// live wraps a function that does constant work: it only checks whether
// the evaluation should stop first.
func live(f func(b *budget, a []any) (any, error)) func(b *budget, a []any) (any, error) {
	return func(b *budget, a []any) (any, error) {
		if err := b.live(); err != nil {
			return nil, err
		}
		return f(b, a)
	}
}

// functions returns the sandbox's own functions for a pipeline time zone
// and clock. Names starting with __ are the rewrite's (expr.go).
func functions(loc *time.Location, now func() time.Time) []fn {
	text1 := func(name string, f func(string) string) fn {
		return fn{name, func(b *budget, a []any) (any, error) {
			t, ok := a[0].(string)
			if !ok {
				return nil, fmt.Errorf("%s needs text, not %s", name, kind(a[0]))
			}
			if err := b.room(len(t)); err != nil {
				return nil, err
			}
			return b.take(f(t))
		}, []any{new(func(*budget, string) string)}}
	}
	day := func(name string, v any) (moment, error) {
		return parseDay(name, v, loc)
	}
	return []fn{
		{"__var", live(func(b *budget, a []any) (any, error) {
			switch a[0] {
			case "steps":
				return b.env.steps, nil
			case "inputs":
				return b.env.inputs, nil
			}
			if !b.env.hasItem {
				return nil, hint("item is set only for per-item expressions", "item is not set")
			}
			return b.env.item, nil
		}), nil},
		{"__get", live(func(b *budget, a []any) (any, error) {
			return fetch(a[0], a[1])
		}), nil},
		{"__try", live(func(b *budget, a []any) (any, error) {
			v, err := fetch(a[0], a[1])
			if errors.Is(err, errMissing) {
				return nil, nil
			}
			return v, err
		}), nil},
		{"__add", func(b *budget, a []any) (any, error) {
			if x, ok := a[0].(string); ok {
				if y, ok := a[1].(string); ok {
					if err := b.build(len(x) + len(y)); err != nil {
						return nil, err
					}
					return x + y, nil
				}
			}
			if err := b.live(); err != nil {
				return nil, err
			}
			return arith("+", a[0], a[1])
		}, nil},
		{"__sub", live(func(b *budget, a []any) (any, error) { return arith("-", a[0], a[1]) }), nil},
		{"__mul", live(func(b *budget, a []any) (any, error) { return arith("*", a[0], a[1]) }), nil},
		{"__div", live(func(b *budget, a []any) (any, error) { return arith("/", a[0], a[1]) }), nil},
		{"__neg", live(func(b *budget, a []any) (any, error) {
			if i, ok := integer(a[0]); ok {
				if i == math.MinInt64 {
					return nil, errOverflow
				}
				return int(-i), nil
			}
			if f, ok := a[0].(float64); ok {
				return -f, nil
			}
			return nil, fmt.Errorf("cannot negate %s", kind(a[0]))
		}), nil},
		{"__cmp", func(b *budget, a []any) (any, error) {
			return compareOp(b, a[0].(string), a[1], a[2])
		}, nil},
		{"__in", func(b *budget, a []any) (any, error) {
			return in(b, a[0], a[1])
		}, nil},
		text1("lower", strings.ToLower),
		text1("upper", strings.ToUpper),
		text1("trim", strings.TrimSpace),
		{"string", live(func(b *budget, a []any) (any, error) {
			return textOf(b, a[0])
		}), []any{new(func(*budget, any) string)}},
		{"split", live(func(b *budget, a []any) (any, error) {
			t, ok1 := a[0].(string)
			sep, ok2 := a[1].(string)
			if !ok1 || !ok2 {
				return nil, fmt.Errorf("split needs text and a separator, not %s and %s", kind(a[0]), kind(a[1]))
			}
			// The parts share the text's bytes, so only the list is new.
			n := utf8.RuneCountInString(t)
			if sep != "" {
				n = strings.Count(t, sep) + 1
			}
			if err := b.list(n); err != nil {
				return nil, err
			}
			parts := strings.Split(t, sep)
			out := make([]any, len(parts))
			for i, x := range parts {
				out[i] = x
			}
			return out, nil
		}), []any{new(func(*budget, string, string) []any)}},
		{"join", live(func(b *budget, a []any) (any, error) {
			list, ok := a[0].([]any)
			if !ok {
				return nil, fmt.Errorf("join needs a list, not %s", kind(a[0]))
			}
			if len(a) > 2 {
				return nil, fmt.Errorf("join takes a list and a separator")
			}
			sep := ""
			if len(a) > 1 {
				if sep, ok = a[1].(string); !ok {
					return nil, fmt.Errorf("join needs text as the separator, not %s", kind(a[1]))
				}
			}
			parts := make([]string, len(list))
			size := 0
			for i, v := range list {
				t, err := textOf(b, v)
				if err != nil {
					return nil, err
				}
				parts[i] = t
				if i > 0 {
					size += len(sep)
				}
				size += len(t)
				if err := b.room(size); err != nil {
					return nil, err
				}
			}
			if err := b.build(size); err != nil {
				return nil, err
			}
			return strings.Join(parts, sep), nil
		}), []any{new(func(*budget, []any, ...string) string)}},
		{"flatten", live(func(b *budget, a []any) (any, error) {
			list, ok := a[0].([]any)
			if !ok {
				return nil, fmt.Errorf("flatten needs a list of lists, not %s", kind(a[0]))
			}
			n := 0
			for i, v := range list {
				inner, ok := v.([]any)
				if !ok {
					return nil, hint("flatten joins a list of lists; [x] makes a list of one item",
						"flatten: item %d is %s, not a list", i, kind(v))
				}
				n += len(inner)
			}
			if err := b.list(n); err != nil {
				return nil, err
			}
			out := make([]any, 0, n)
			for _, v := range list {
				out = append(out, v.([]any)...)
			}
			return out, nil
		}), []any{new(func(*budget, []any) []any)}},
		{"int", live(func(b *budget, a []any) (any, error) { return toInt(a[0]) }), []any{new(func(*budget, any) int)}},
		{"float", live(func(b *budget, a []any) (any, error) { return toFloat(a[0]) }), []any{new(func(*budget, any) float64)}},
		{"today", live(func(b *budget, a []any) (any, error) {
			return now().In(loc).Format(time.DateOnly), nil
		}), []any{new(func(*budget) string)}},
		{"now", live(func(b *budget, a []any) (any, error) {
			return now().UTC().Format(time.RFC3339), nil
		}), []any{new(func(*budget) string)}},
		{"date", live(func(b *budget, a []any) (any, error) {
			m, err := day("date", a[0])
			if err != nil {
				return nil, err
			}
			return m.day.Format(time.DateOnly), nil
		}), []any{new(func(*budget, any) string)}},
		{"add_days", live(func(b *budget, a []any) (any, error) {
			m, err := day("add_days", a[0])
			if err != nil {
				return nil, err
			}
			n, ok := whole(a[1])
			if !ok || n < -1_000_000 || n > 1_000_000 {
				return nil, fmt.Errorf("add_days needs a whole number of days up to a million, not %v", a[1])
			}
			t := m.day.AddDate(0, 0, int(n))
			if t.Year() < 1 || t.Year() > 9999 {
				return nil, fmt.Errorf("add_days: the date is outside the years 1 to 9999")
			}
			return t.Format(time.DateOnly), nil
		}), []any{new(func(*budget, any, any) string)}},
		{"format_date", live(func(b *budget, a []any) (any, error) {
			m, err := day("format_date", a[0])
			if err != nil {
				return nil, err
			}
			layout, ok := a[1].(string)
			if !ok {
				return nil, fmt.Errorf("format_date needs a layout as text, not %s", kind(a[1]))
			}
			// A placeholder writes at most 9 bytes for its 4 (Wednesday
			// for dddd), so the result is at most 3 times the layout.
			if err := b.room(3 * len(layout)); err != nil {
				return nil, err
			}
			s, err := formatDate(m.at, layout)
			if err != nil {
				return nil, err
			}
			return b.take(s)
		}), []any{new(func(*budget, any, string) string)}},
	}
}

func toInt(v any) (any, error) {
	switch x := v.(type) {
	case int:
		return x, nil
	case int64:
		return int(x), nil
	case float64:
		return truncate(x)
	case string:
		s := strings.TrimSpace(x)
		if i, err := strconv.ParseInt(s, 10, 64); err == nil {
			return int(i), nil
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil && !math.IsInf(f, 0) && !math.IsNaN(f) {
			return truncate(f)
		}
		return nil, fmt.Errorf("int: %q is not a number", x)
	}
	return nil, fmt.Errorf("int needs a number or text, not %s", kind(v))
}

func truncate(f float64) (any, error) {
	f = math.Trunc(f)
	if math.IsNaN(f) || f < -(1<<63) || f >= 1<<63 {
		return nil, errOverflow
	}
	return int(f), nil
}

func toFloat(v any) (any, error) {
	switch x := v.(type) {
	case int:
		return float64(x), nil
	case int64:
		return float64(x), nil
	case float64:
		return x, nil
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		if err != nil || math.IsInf(f, 0) || math.IsNaN(f) {
			return nil, fmt.Errorf("float: %q is not a number", x)
		}
		return f, nil
	}
	return nil, fmt.Errorf("float needs a number or text, not %s", kind(v))
}

const dateHint = "write a date as 2026-09-27, or a time as RFC 3339: 2026-09-27T08:00:00Z"

// moment is a date helper's argument: at is when it is (a date is its
// midnight), day its calendar day at midnight UTC, for date arithmetic
// that no time zone change can shift.
type moment struct{ at, day time.Time }

// parseDay reads a date or a time. A date (YYYY-MM-DD) is a calendar day
// and stays one, in UTC. A time (RFC 3339, or without an offset in the
// pipeline's zone) is taken to the pipeline's zone, and its day is the
// day there.
func parseDay(name string, v any, loc *time.Location) (moment, error) {
	s, ok := v.(string)
	if !ok {
		return moment{}, hint(dateHint, "%s needs a date as text, not %s", name, kind(v))
	}
	s = strings.TrimSpace(s)
	if t, err := time.Parse(time.DateOnly, s); err == nil {
		return moment{t, t}, nil
	}
	var t time.Time
	var err error
	if t, err = time.Parse(time.RFC3339, s); err == nil {
		t = t.In(loc)
	} else {
		for _, layout := range []string{"2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02T15:04", "2006-01-02 15:04"} {
			if t, err = time.ParseInLocation(layout, s, loc); err == nil {
				break
			}
		}
	}
	if err != nil {
		return moment{}, hint(dateHint, "%s: %q is not a date", name, s)
	}
	return moment{t, time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)}, nil
}

// dateTokens are format_date's placeholders, longest first.
var dateTokens = []struct{ token, layout string }{
	{"YYYY", "2006"}, {"YY", "06"},
	{"MMMM", "January"}, {"MMM", "Jan"}, {"MM", "01"},
	{"DD", "02"},
	{"dddd", "Monday"}, {"ddd", "Mon"},
	{"HH", "15"}, {"mm", "04"}, {"ss", "05"},
}

// formatDate writes t with a layout of placeholders: YYYY, YY, MMMM
// (January), MMM (Jan), MM, DD, dddd (Monday), ddd (Mon), HH, mm, ss.
// Everything else is copied. A layout with no placeholder is an error,
// since it's most likely a layout of another kind.
func formatDate(t time.Time, layout string) (string, error) {
	var b strings.Builder
	found := false
	for i := 0; i < len(layout); {
		matched := false
		for _, d := range dateTokens {
			if strings.HasPrefix(layout[i:], d.token) {
				b.WriteString(t.Format(d.layout))
				i += len(d.token)
				matched, found = true, true
				break
			}
		}
		if !matched {
			b.WriteByte(layout[i])
			i++
		}
	}
	if !found {
		return "", hint("use YYYY, MM, DD, HH, mm and ss, e.g. \"DD.MM.YYYY\"",
			"format_date: the layout %q has no date parts", layout)
	}
	return b.String(), nil
}
