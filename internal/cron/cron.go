// Package cron reads a pipeline's schedule (SPEC 6.2, SPIKE-014): a strict
// 5-field cron expression or one of the macros, with classic cron day
// matching, and finds its next run in a time zone with cronie's DST rule.
package cron

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Lookahead is how far Parse looks for a run: an expression with none in
// this time is refused (SPEC 6.2). 29 February is at most 8 years apart
// (2096 to 2104).
const Lookahead = 9 * 365 * 24 * time.Hour

// Schedule is a parsed expression. It is safe for concurrent use.
type Schedule struct {
	expr string
	// The values each field matches, as bits: minute 0-59, hour 0-23, day
	// of month 1-31, month 1-12, day of week 0-6 (7 is 0).
	min, hour, dom, month, dow uint64
	// domStar and dowStar: the day field starts with *. Classic cron: when
	// neither does, either day field matches; else both must.
	domStar, dowStar bool
	// fixed: neither minute nor hour starts with *. Such a job runs once
	// when its time is skipped or repeated by a DST change; the others
	// follow the real clock.
	fixed bool
}

// String is the expression as written.
func (s *Schedule) String() string { return s.expr }

// Fixed reports whether the job runs at fixed times: minute and hour
// don't start with *. DST changes and a clock set back treat such a job
// differently (SPEC 6.2).
func (s *Schedule) Fixed() bool { return s.fixed }

// Check checks an expression as Parse does, from now. It is view's
// CronCheck.
func Check(expr string) error {
	_, err := Parse(expr, time.Now())
	return err
}

// Parse reads an expression and checks it has a run in the Lookahead
// after now. It accepts numbers, ranges, lists, steps on * or a range,
// three-letter month and day names, 7 as Sunday, and the macros; it
// refuses 6 or 7 fields, L, W, #, ?, H, backwards ranges, @reboot, @every
// and TZ= prefixes (SPEC 6.2).
func Parse(expr string, now time.Time) (*Schedule, error) {
	s, err := parse(expr)
	if err != nil {
		return nil, err
	}
	w := wall(now)
	if next := s.wallNext(w, w.Add(Lookahead)); next.IsZero() {
		return nil, errors.New("has no run in the next 9 years")
	}
	return s, nil
}

// macros are the shorthands SPEC 6.2 allows, written in lower case.
var macros = map[string]string{
	"@yearly":   "0 0 1 1 *",
	"@annually": "0 0 1 1 *",
	"@monthly":  "0 0 1 * *",
	"@weekly":   "0 0 * * 0",
	"@daily":    "0 0 * * *",
	"@midnight": "0 0 * * *",
	"@hourly":   "0 * * * *",
}

var macroNames = []string{"@yearly", "@annually", "@monthly", "@weekly", "@daily", "@midnight", "@hourly"}

// fields are the five fields: their name, range and names.
var fields = []struct {
	name     string
	min, max int
	names    []string // the three-letter names, from min
}{
	{"minute", 0, 59, nil},
	{"hour", 0, 23, nil},
	{"day of month", 1, 31, nil},
	{"month", 1, 12, []string{"jan", "feb", "mar", "apr", "may", "jun", "jul", "aug", "sep", "oct", "nov", "dec"}},
	{"day of week", 0, 7, []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}},
}

// parse is the strict check, without the lookahead.
func parse(expr string) (*Schedule, error) {
	src := expr
	switch {
	case strings.TrimSpace(expr) == "":
		return nil, errors.New("is empty")
	case strings.TrimSpace(expr) != expr:
		return nil, errors.New("has spaces or line breaks before or after it; take them out")
	case strings.ContainsAny(expr, "\t\r\n"):
		return nil, errors.New("has a tab or a line break; the 5 fields are separated by spaces")
	case strings.HasPrefix(expr, "@"):
		m, ok := macros[expr]
		if !ok {
			return nil, fmt.Errorf("%s is not allowed; use 5 fields, or one of %s", expr, strings.Join(macroNames, ", "))
		}
		expr = m
	case strings.HasPrefix(strings.ToUpper(expr), "TZ=") || strings.HasPrefix(strings.ToUpper(expr), "CRON_TZ="):
		return nil, errors.New("a time zone goes in trigger.timezone, not in the schedule")
	}
	if i := strings.IndexFunc(expr, func(r rune) bool { return r != ' ' && unicode.IsSpace(r) }); i >= 0 {
		return nil, fmt.Errorf("has a %U space; the 5 fields are separated by plain spaces", []rune(expr[i:])[0])
	}
	if strings.Contains(expr, "  ") {
		return nil, errors.New("has two spaces in a row; the 5 fields are separated by one space each")
	}
	fs := strings.Split(expr, " ")
	if len(fs) != 5 {
		return nil, fmt.Errorf("needs 5 fields (minute hour day-of-month month day-of-week), not %d", len(fs))
	}
	var sets [5]uint64
	for i, f := range fs {
		set, err := field(f, i)
		if err != nil {
			return nil, fmt.Errorf("%s field %q: %w", fields[i].name, f, err)
		}
		sets[i] = set
	}
	s := &Schedule{expr: src, min: sets[0], hour: sets[1], dom: sets[2], month: sets[3], dow: sets[4],
		domStar: strings.HasPrefix(fs[2], "*"), dowStar: strings.HasPrefix(fs[4], "*"),
		fixed: !strings.HasPrefix(fs[0], "*") && !strings.HasPrefix(fs[1], "*")}
	// A restricted day of month alone, with a day of week of *, must fall
	// in one of the months; this says why, where the lookahead would only
	// say there is no run.
	if !s.domStar && s.dowStar {
		days := [13]int{0, 31, 29, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31}
		ok := false
		for m := 1; m <= 12; m++ {
			for d := 1; d <= days[m]; d++ {
				if has(s.month, m) && has(s.dom, d) {
					ok = true
				}
			}
		}
		if !ok {
			return nil, errors.New("no month of the schedule has that day, so it never runs")
		}
	}
	return s, nil
}

func has(set uint64, v int) bool { return set&(1<<uint(v)) != 0 }

// field reads field i into the set of values it matches.
func field(f string, i int) (uint64, error) {
	spec := fields[i]
	var set uint64
	for _, part := range strings.Split(f, ",") {
		if part == "" {
			return 0, errors.New("an empty item in a list")
		}
		if strings.ContainsAny(part, "LW#?H") && !isName(part, spec.names) {
			return 0, errors.New("L, W, #, ? and H are not allowed")
		}
		rng, step, hasStep := strings.Cut(part, "/")
		lo, hi := spec.min, spec.max
		if i == 4 {
			hi = 6 // * is Sunday to Saturday; 7 is Sunday again
		}
		switch {
		case rng == "*":
		case strings.HasPrefix(rng, "-"):
			return 0, fmt.Errorf("%s is not from %d to %d: a value can't be negative", rng, spec.min, spec.max)
		case strings.Contains(rng, "-"):
			a, b, _ := strings.Cut(rng, "-")
			var err error
			if lo, err = value(a, i); err != nil {
				return 0, err
			}
			if hi, err = value(b, i); err != nil {
				return 0, err
			}
			if lo > hi {
				return 0, fmt.Errorf("the range %s goes backwards", rng)
			}
		default:
			if hasStep {
				return 0, errors.New("a step goes on * or a range, as */15 or 0-30/5")
			}
			v, err := value(rng, i)
			if err != nil {
				return 0, err
			}
			lo, hi = v, v
		}
		n := 1
		if hasStep {
			var err error
			n, err = strconv.Atoi(step)
			if err != nil || n < 1 || strings.HasPrefix(step, "+") {
				return 0, fmt.Errorf("the step %q is not a number from 1 to %d", step, spec.max)
			}
			// A step past the range's end matches only its start, which
			// isn't what "every n" reads as: */60 runs at minute 0 only.
			if n > max(hi-lo, 1) {
				what := rng
				if rng == "*" {
					what = fmt.Sprintf("* (%d to %d)", lo, hi)
				}
				return 0, fmt.Errorf("the step %d is longer than %s, so it would match only %d; write %d instead", n, what, lo, lo)
			}
		}
		for v := lo; v <= hi; v += n {
			if i == 4 && v == 7 {
				set |= 1 // Sunday
				continue
			}
			set |= 1 << uint(v)
		}
	}
	return set, nil
}

// value reads one value of field i: a number in its range, or a
// three-letter name.
func value(s string, i int) (int, error) {
	spec := fields[i]
	for k, n := range spec.names {
		if strings.EqualFold(s, n) {
			return spec.min + k, nil
		}
	}
	v, err := strconv.Atoi(s)
	if err != nil || strings.HasPrefix(s, "+") || strings.HasPrefix(s, "-") {
		if spec.names != nil {
			return 0, fmt.Errorf("%q is not a number from %d to %d or a three-letter name", s, spec.min, spec.max)
		}
		return 0, fmt.Errorf("%q is not a number from %d to %d", s, spec.min, spec.max)
	}
	if v < spec.min || v > spec.max {
		return 0, fmt.Errorf("%d is not from %d to %d", v, spec.min, spec.max)
	}
	return v, nil
}

func isName(s string, names []string) bool {
	for _, p := range strings.FieldsFunc(s, func(r rune) bool { return r == '-' || r == '/' }) {
		if slices.ContainsFunc(names, func(n string) bool { return strings.EqualFold(p, n) }) {
			return true
		}
	}
	return false
}
