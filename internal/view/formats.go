package view

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // IANA zones on a machine without Go's zone files (SPEC 6.2)

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// The custom formats of SPEC 10: cron, iana-tz and go-duration. A value
// that isn't text passes them; its type is the schema's to check.

var customFormats = []*jsonschema.Format{
	{Name: "cron", Validate: func(v any) error {
		s, ok := v.(string)
		if !ok {
			return nil
		}
		return CronCheck(s)
	}},
	{Name: "iana-tz", Validate: func(v any) error {
		s, ok := v.(string)
		if !ok {
			return nil
		}
		return checkZone(s)
	}},
	{Name: "go-duration", Validate: func(v any) error {
		s, ok := v.(string)
		if !ok {
			return nil
		}
		return checkDuration(s)
	}},
}

// checkZone accepts an IANA zone name, such as Europe/Berlin or UTC.
// Local is the machine's zone, not a name: a pipeline leaves timezone out
// for that.
func checkZone(s string) error {
	switch {
	case s == "":
		return errors.New("leave timezone out for the user's local time zone")
	case s == "Local":
		return errors.New("Local is not an IANA name; leave timezone out for the user's local time zone")
	}
	if _, err := time.LoadLocation(s); err != nil {
		return errors.New("not an IANA time zone name, such as Europe/Berlin, Asia/Tehran or UTC")
	}
	return nil
}

// checkDuration accepts a positive Go duration, such as 30s, 5m or 1h30m.
func checkDuration(s string) error {
	d, err := time.ParseDuration(s)
	switch {
	case err != nil:
		return errors.New("write it as a number and a unit: 30s, 5m or 1h30m")
	case d <= 0:
		return errors.New("must be more than 0")
	}
	return nil
}

// CronCheck checks a schedule (SPEC 6.2). Until the scheduler's parser
// comes (P4-10), it is the strict 5-field check below; P4-10 replaces it
// with its own, which also refuses a schedule with no run in the next 9
// years. It must be safe for concurrent use.
var CronCheck = checkCron

// cronMacros are the shorthands SPEC 6.2 allows.
var cronMacros = []string{"@yearly", "@annually", "@monthly", "@weekly", "@daily", "@midnight", "@hourly"}

// cronFields are the five fields: their name, range and names.
var cronFields = []struct {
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

// checkCron is the strict 5-field check: numbers, ranges, lists, steps on
// * or a range, three-letter month and day names, 7 as Sunday, and the
// macros. It refuses 6 or 7 fields, L, W, #, ?, H, backwards ranges,
// @reboot, @every and TZ= prefixes, and a day of month that no month of
// the schedule has (30 in February). It doesn't look 9 years ahead for a
// run: a day of month that is there only on some weekdays is P4-10's.
func checkCron(s string) error {
	switch {
	case strings.TrimSpace(s) == "":
		return errors.New("is empty")
	case strings.TrimSpace(s) != s:
		return errors.New("has spaces or line breaks before or after it; take them out")
	case strings.ContainsAny(s, "\t\r\n"):
		return errors.New("has a tab or a line break; the 5 fields are separated by spaces")
	case strings.HasPrefix(s, "@"):
		// The macros are written as SPEC 6.2 lists them, in lower case.
		if slices.Contains(cronMacros, s) {
			return nil
		}
		return fmt.Errorf("%s is not allowed; use 5 fields, or one of %s", s, strings.Join(cronMacros, ", "))
	case strings.HasPrefix(strings.ToUpper(s), "TZ=") || strings.HasPrefix(strings.ToUpper(s), "CRON_TZ="):
		return errors.New("a time zone goes in trigger.timezone, not in the schedule")
	}
	fs := strings.Fields(s)
	if len(fs) != 5 {
		return fmt.Errorf("needs 5 fields (minute hour day-of-month month day-of-week), not %d", len(fs))
	}
	var sets [5]map[int]bool
	for i, f := range fs {
		set, err := cronField(f, i)
		if err != nil {
			return fmt.Errorf("%s field %q: %w", cronFields[i].name, f, err)
		}
		sets[i] = set
	}
	// A restricted day of month alone, with a day of week of *, must fall
	// in one of the months (classic cron: with both restricted, either
	// one matches).
	if !strings.HasPrefix(fs[2], "*") && strings.HasPrefix(fs[4], "*") {
		days := [13]int{0, 31, 29, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31}
		ok := false
		for m := range sets[3] {
			for d := range sets[2] {
				if d <= days[m] {
					ok = true
				}
			}
		}
		if !ok {
			return errors.New("no month of the schedule has that day, so it never runs")
		}
	}
	return nil
}

// cronField reads field i into the set of values it matches.
func cronField(f string, i int) (map[int]bool, error) {
	spec := cronFields[i]
	set := map[int]bool{}
	for _, part := range strings.Split(f, ",") {
		if part == "" {
			return nil, errors.New("an empty item in a list")
		}
		if strings.ContainsAny(part, "LW#?H") && !isCronName(part, spec.names) {
			return nil, errors.New("L, W, #, ? and H are not allowed")
		}
		rng, step, hasStep := strings.Cut(part, "/")
		lo, hi := spec.min, spec.max
		if i == 4 {
			hi = 6 // * is Sunday to Saturday; 7 is Sunday again
		}
		switch {
		case rng == "*":
		case strings.HasPrefix(rng, "-"):
			return nil, fmt.Errorf("%s is not from %d to %d: a value can't be negative", rng, spec.min, spec.max)
		case strings.Contains(rng, "-"):
			a, b, _ := strings.Cut(rng, "-")
			var err error
			if lo, err = cronValue(a, i); err != nil {
				return nil, err
			}
			if hi, err = cronValue(b, i); err != nil {
				return nil, err
			}
			if lo > hi {
				return nil, fmt.Errorf("the range %s goes backwards", rng)
			}
		default:
			if hasStep {
				return nil, errors.New("a step goes on * or a range, as */15 or 0-30/5")
			}
			v, err := cronValue(rng, i)
			if err != nil {
				return nil, err
			}
			lo, hi = v, v
		}
		n := 1
		if hasStep {
			var err error
			n, err = strconv.Atoi(step)
			if err != nil || n < 1 || n > spec.max {
				return nil, fmt.Errorf("the step %q is not a number from 1 to %d", step, spec.max)
			}
		}
		for v := lo; v <= hi; v += n {
			if i == 4 && v == 7 {
				set[0] = true
				continue
			}
			set[v] = true
		}
	}
	return set, nil
}

// cronValue reads one value of field i: a number in its range, or a
// three-letter name.
func cronValue(s string, i int) (int, error) {
	spec := cronFields[i]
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

func isCronName(s string, names []string) bool {
	for _, p := range strings.FieldsFunc(s, func(r rune) bool { return r == '-' || r == '/' }) {
		for _, n := range names {
			if strings.EqualFold(p, n) {
				return true
			}
		}
	}
	return false
}
