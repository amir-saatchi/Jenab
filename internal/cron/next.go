package cron

import "time"

// Next returns the schedule's first run strictly after t, in loc, with
// cronie's DST rule (SPEC 6.2):
//   - a fixed-time job whose time a DST change skips runs once, at the
//     first instant after the gap; one whose time repeats runs only the
//     first time;
//   - a job with * in minute or hour follows the real clock: it runs again
//     in a repeated hour, and nothing is caught up in a skipped one.
//
// The search runs on the plain wall clock, where there is no DST, and each
// wall time it finds is mapped back to loc. It returns the zero time when
// there is no run in the Lookahead after t.
func (s *Schedule) Next(t time.Time, loc *time.Location) time.Time {
	t = t.In(loc)
	limit := wall(t).Add(Lookahead)
	a := s.search(wall(t), t, loc, limit)
	if s.fixed {
		return a
	}
	// A * job also runs in the second pass of a repeated hour: if t's zone
	// period ends with the clock going back, search again from there.
	_, off := t.Zone()
	if _, end := t.ZoneBounds(); !end.IsZero() && (a.IsZero() || end.Before(a)) {
		if _, offEnd := end.In(loc).Zone(); offEnd < off {
			if nw := s.wallNext(wall(end.In(loc)).Add(-time.Second), limit); !nw.IsZero() {
				for _, m := range instants(nw, loc) {
					if !m.Before(end) && (a.IsZero() || m.Before(a)) {
						return m.In(loc)
					}
				}
			}
		}
	}
	return a
}

// search asks for wall times after w and maps each back to loc until one
// lands after t.
func (s *Schedule) search(w, t time.Time, loc *time.Location, limit time.Time) time.Time {
	for range 1000 {
		nw := s.wallNext(w, limit)
		if nw.IsZero() {
			return time.Time{}
		}
		ins := instants(nw, loc)
		switch {
		case len(ins) == 0:
			// A skipped time: a fixed-time job runs at the first instant
			// after the gap; a * job doesn't run.
			if s.fixed {
				_, off := nw.Add(-26 * time.Hour).In(loc).Zone()
				start, _ := nw.Add(-time.Duration(off) * time.Second).In(loc).ZoneBounds()
				if start.After(t) {
					return start.In(loc)
				}
			}
		case s.fixed:
			if ins[0].After(t) { // only the first occurrence counts
				return ins[0].In(loc)
			}
		default:
			for _, m := range ins {
				if m.After(t) {
					return m.In(loc)
				}
			}
		}
		w = nw
	}
	return time.Time{}
}

// wall keeps t's wall clock and drops its zone: the time in UTC with the
// same fields.
func wall(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), time.UTC)
}

// instants returns the instants (0, 1 or 2, in order) whose wall clock in
// loc is w.
func instants(w time.Time, loc *time.Location) []time.Time {
	var out []time.Time
	seen := map[int]bool{}
	for _, probe := range []time.Duration{-26 * time.Hour, 26 * time.Hour} {
		_, off := w.Add(probe).In(loc).Zone()
		if seen[off] {
			continue
		}
		seen[off] = true
		m := w.Add(-time.Duration(off) * time.Second)
		if wall(m.In(loc)).Equal(w) {
			out = append(out, m)
		}
	}
	if len(out) == 2 && out[1].Before(out[0]) {
		out[0], out[1] = out[1], out[0]
	}
	return out
}

// wallNext is the first wall time strictly after w (a plain wall clock,
// in UTC) that matches, or the zero time if none comes before limit. It
// walks day by day: a day matches by its month and by classic cron's day
// rule, then the day's first matching hour and minute.
func (s *Schedule) wallNext(w, limit time.Time) time.Time {
	t := w.Truncate(time.Minute).Add(time.Minute)
	y, mo, d := t.Date()
	h, mi := t.Hour(), t.Minute()
	for day := time.Date(y, mo, d, 0, 0, 0, 0, time.UTC); !day.After(limit); day = day.AddDate(0, 0, 1) {
		if s.dayMatches(day) {
			for ; h < 24; h, mi = h+1, 0 {
				if !has(s.hour, h) {
					continue
				}
				for ; mi < 60; mi++ {
					if has(s.min, mi) {
						if r := day.Add(time.Duration(h)*time.Hour + time.Duration(mi)*time.Minute); !r.After(limit) {
							return r
						}
						return time.Time{}
					}
				}
			}
		}
		h, mi = 0, 0
	}
	return time.Time{}
}

// dayMatches applies the month and classic cron's day rule: with both day
// fields restricted, either matches; a day field starting with * makes
// both needed.
func (s *Schedule) dayMatches(day time.Time) bool {
	if !has(s.month, int(day.Month())) {
		return false
	}
	dom, dow := has(s.dom, day.Day()), has(s.dow, int(day.Weekday()))
	if !s.domStar && !s.dowStar {
		return dom || dow
	}
	return dom && dow
}
