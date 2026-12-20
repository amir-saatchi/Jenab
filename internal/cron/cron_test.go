package cron

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"time"
)

var spikeNow = time.Date(2026, 9, 28, 10, 0, 0, 0, time.UTC)

func mustLoad(t *testing.T, zone string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(zone)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

// SPIKE-014's 67 cases pass, the DST days in Berlin, New York, Santiago
// and Tehran among them (P4-10, done when).
func TestSpikeCases(t *testing.T) {
	for i, c := range spikeCases {
		s, err := Parse(c.expr, spikeNow)
		if err != nil {
			t.Errorf("#%d %q: %v", i+1, c.expr, err)
			continue
		}
		loc := mustLoad(t, c.zone)
		from, err := time.Parse(time.RFC3339, c.from)
		if err != nil {
			t.Fatal(err)
		}
		want, _ := time.Parse(time.RFC3339, c.want)
		got := s.Next(from, loc)
		if !got.Equal(want) {
			t.Errorf("#%d %s %q in %s from %s: got %s, want %s (%s)", i+1, c.group, c.expr, c.zone, c.from,
				got.Format(time.RFC3339), c.want, c.note)
		}
		if !got.IsZero() && got.Location() != loc {
			t.Errorf("#%d: the run is in %s, not %s", i+1, got.Location(), loc)
		}
	}
}

func TestSpikeInvalid(t *testing.T) {
	for _, c := range spikeInvalid {
		_, err := Parse(c.expr, spikeNow)
		if (err == nil) != c.accept {
			t.Errorf("%q (%s): err %v, accept %v", c.expr, c.note, err, c.accept)
		}
	}
}

// The check refuses an expression with no run in the next 9 years, and
// takes one whose next run is 8 years away (SPEC 6.2).
func TestLookahead(t *testing.T) {
	from := time.Date(2096, 3, 1, 0, 0, 0, 0, time.UTC)
	if _, err := Parse("0 0 29 2 *", from); err != nil {
		t.Errorf("29 February from 2096: %v", err)
	}
	for _, e := range []string{
		"0 0 31 2 *",        // the old check's message
		"0 0 30 2 *",        // the old check's message
		"0 0 31 4,6,9,11 *", // the old check's message
	} {
		if _, err := Parse(e, spikeNow.AddDate(6, 0, 0)); err == nil {
			t.Errorf("%q passed", e)
		}
	}
	// 29 February on a Saturday or Sunday: 2032, then 2048.
	_, err := Parse("0 0 29 2 */6", time.Date(2033, 1, 1, 0, 0, 0, 0, time.UTC))
	if err == nil || !strings.Contains(err.Error(), "no run in the next 9 years") {
		t.Errorf("29 February on a weekend from 2033: %v", err)
	}
	if _, err := Parse("0 0 29 2 */6", time.Date(2031, 1, 1, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Errorf("from 2031: %v", err)
	}
}

// A step longer than what it steps over matches only its start, so it is
// refused with what to write instead (`*/60`, left by P4-02).
func TestLongSteps(t *testing.T) {
	for e, want := range map[string]string{
		"*/60 * * * *":    "the step 60 is longer than * (0 to 59), so it would match only 0; write 0 instead",
		"*/99 * * * *":    "the step 99 is longer",
		"*/45 */24 * * *": "the step 24 is longer than * (0 to 23), so it would match only 0; write 0 instead",
		"0-10/11 * * * *": "the step 11 is longer than 0-10",
		"0 0 * * */7":     "the step 7 is longer than * (0 to 6)",
		"0 0 */31 * *":    "the step 31 is longer than * (1 to 31)",
		"0 0 1 */12 *":    "the step 12 is longer than * (1 to 12)",
		"0 0 * * 1/2":     "a step goes on * or a range",
		"*/+5 * * * *":    "not a number",
	} {
		_, err := Parse(e, spikeNow)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q", e, err, want)
		}
	}
	for _, e := range []string{"*/59 * * * *", "0-10/10 * * * *", "0 */23 * * *", "0 0 */30 * *", "0 0 1 */11 *", "0 0 * * */6", "0 0 * * 0-7/7"} {
		if _, err := Parse(e, spikeNow); err != nil {
			t.Errorf("%q: %v", e, err)
		}
	}
}

// Fixed: minute and hour don't start with *; macros count by what they
// stand for.
func TestFixed(t *testing.T) {
	for e, want := range map[string]bool{"30 2 * * *": true, "0,30 2 * * *": true, "*/15 * * * *": false, "0 * * * *": false,
		"*/15 2 * * *": false, "@daily": true, "@hourly": false, "@weekly": true, "0-59/5 1 * * *": true} {
		s, err := Parse(e, spikeNow)
		if err != nil {
			t.Fatal(err)
		}
		if s.Fixed() != want {
			t.Errorf("%q: fixed %v", e, s.Fixed())
		}
		if s.String() != e {
			t.Errorf("String %q", s.String())
		}
	}
}

// The DST days of Tehran's last years with DST (2021, until 2022): its
// clock went from 00:00 to 01:00 and from 00:00 back to 23:00 (P4-10, done
// when). Berlin and New York are in the spike's cases.
func TestTehranOldDST(t *testing.T) {
	loc := mustLoad(t, "Asia/Tehran")
	for _, c := range []struct{ expr, from, want string }{
		// 22 March 2021: midnight is skipped, so a midnight job runs at 01:00.
		{"0 0 * * *", "2021-03-21T12:00:00+03:30", "2021-03-22T01:00:00+04:30"},
		{"30 0 * * *", "2021-03-21T12:00:00+03:30", "2021-03-22T01:00:00+04:30"},
		{"*/30 * * * *", "2021-03-21T23:30:00+03:30", "2021-03-22T01:00:00+04:30"},
		// 22 September 2021: 23:00 to 23:59 of the 21st come twice.
		{"30 23 * * *", "2021-09-21T12:00:00+04:30", "2021-09-21T23:30:00+04:30"},
		{"30 23 * * *", "2021-09-21T23:30:00+04:30", "2021-09-22T23:30:00+03:30"},
		{"30 * * * *", "2021-09-21T23:30:00+04:30", "2021-09-21T23:30:00+03:30"},
	} {
		s, err := Parse(c.expr, spikeNow)
		if err != nil {
			t.Fatal(err)
		}
		from, _ := time.Parse(time.RFC3339, c.from)
		want, _ := time.Parse(time.RFC3339, c.want)
		if got := s.Next(from, loc); !got.Equal(want) {
			t.Errorf("%q from %s: got %s, want %s", c.expr, c.from, got.Format(time.RFC3339), c.want)
		}
	}
}

// Walking a DST day run by run: a fixed job runs once on each change day,
// a * job follows the real clock.
func TestDSTDays(t *testing.T) {
	count := func(expr, zone string, from, to time.Time) []string {
		s, err := Parse(expr, spikeNow)
		if err != nil {
			t.Fatal(err)
		}
		loc := mustLoad(t, zone)
		var out []string
		for at := s.Next(from, loc); !at.IsZero() && at.Before(to); at = s.Next(at, loc) {
			out = append(out, at.Format("01-02 15:04Z07:00"))
		}
		return out
	}
	day := func(zone string, y int, m time.Month, d int) (time.Time, time.Time) {
		loc := mustLoad(t, zone)
		a := time.Date(y, m, d, 0, 0, 0, 0, loc).Add(-time.Minute)
		return a, time.Date(y, m, d+1, 0, 0, 0, 0, loc)
	}
	for _, c := range []struct {
		expr, zone string
		y          int
		m          time.Month
		d          int
		want       string
	}{
		{"30 2 * * *", "Europe/Berlin", 2026, 3, 29, "03-29 03:00+02:00"},
		{"30 2 * * *", "Europe/Berlin", 2026, 10, 25, "10-25 02:30+02:00"},
		{"0 2,3 * * *", "Europe/Berlin", 2026, 3, 29, "03-29 03:00+02:00"}, // 02:00 skipped, its run is 03:00, then 03:00 again counts once
		{"30 1 * * *", "America/New_York", 2026, 11, 1, "11-01 01:30-04:00"},
		{"30 2 * * *", "America/New_York", 2026, 3, 8, "03-08 03:00-04:00"},
		{"0 */6 * * *", "America/New_York", 2026, 3, 8, "03-08 00:00-05:00 03-08 06:00-04:00 03-08 12:00-04:00 03-08 18:00-04:00"},
		{"0 1-2 * * *", "America/New_York", 2026, 11, 1, "11-01 01:00-04:00 11-01 02:00-05:00"},
		{"0 * * * *", "America/New_York", 2026, 11, 1, ""}, // 25 runs, checked below
		{"0 0 * * *", "Asia/Tehran", 2026, 3, 21, "03-21 00:00+03:30"},
	} {
		from, to := day(c.zone, c.y, c.m, c.d)
		got := count(c.expr, c.zone, from, to)
		if c.want == "" {
			if len(got) != 25 {
				t.Errorf("%q in %s: %d runs on the fall-back day, want 25: %v", c.expr, c.zone, len(got), got)
			}
			continue
		}
		if g := strings.Join(got, " "); g != c.want {
			t.Errorf("%q in %s on %d-%d: %s, want %s", c.expr, c.zone, c.m, c.d, g, c.want)
		}
	}
}

// The day-by-day search agrees with a minute-by-minute brute force on the
// plain wall clock, for random expressions from random times.
func TestSearchMatchesBruteForce(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	pick := func(xs ...string) string { return xs[r.IntN(len(xs))] }
	n := 400
	if testing.Short() {
		n = 120
	}
	for range n {
		e := strings.Join([]string{
			pick("*", "0", "*/15", "5,35", "10-20/5", "59"),
			pick("*", "0", "9-17/4", "23", "*/6", "1,13"),
			pick("*", "1", "13", "*/2", "28-31", "15,31", "29"),
			pick("*", "*", "2", "jan,jul", "*/3", "11-12"),
			pick("*", "*", "5", "mon-fri", "*/2", "0", "7", "sat,sun"),
		}, " ")
		s, err := parse(e)
		if err != nil {
			continue // a day no month has
		}
		from := time.Date(2024+r.IntN(80), time.Month(1+r.IntN(12)), 1+r.IntN(28), r.IntN(24), r.IntN(60), r.IntN(60), 0, time.UTC)
		limit := from.AddDate(2, 0, 0)
		got := s.wallNext(from, limit)
		want := brute(s, from, limit)
		if !got.Equal(want) {
			t.Errorf("%q from %s: %s, brute force %s", e, from.Format(time.RFC3339), got, want)
		}
	}
}

// brute steps minute by minute, skipping days that can't match, and
// checks every field on its own.
func brute(s *Schedule, from, limit time.Time) time.Time {
	day := func(t time.Time) bool {
		domOK, dowOK := has(s.dom, t.Day()), has(s.dow, int(t.Weekday()))
		if !s.domStar && !s.dowStar {
			return has(s.month, int(t.Month())) && (domOK || dowOK)
		}
		return has(s.month, int(t.Month())) && domOK && dowOK
	}
	for t := from.Truncate(time.Minute).Add(time.Minute); !t.After(limit); {
		if !day(t) {
			t = time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, time.UTC)
			continue
		}
		if has(s.min, t.Minute()) && has(s.hour, t.Hour()) {
			return t
		}
		t = t.Add(time.Minute)
	}
	return time.Time{}
}

// Check is safe for concurrent use; view's CronCheck must be.
func TestCheckConcurrent(t *testing.T) {
	done := make(chan error)
	for i := range 8 {
		go func() {
			var err error
			for range 50 {
				if e := Check(fmt.Sprintf("%d 8 * * *", i)); e != nil {
					err = e
				}
			}
			done <- err
		}()
	}
	for range 8 {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
}

// Leap days: every fourth year, not 2100, but 2000 and 2400; the
// 2096–2104 gap; in zones; with both day fields (either matches) and with
// a day field starting with * (both must).
func TestLeapDays(t *testing.T) {
	for _, c := range []struct{ expr, zone, from, want string }{
		{"0 0 29 2 *", "UTC", "2096-02-29T00:00:00Z", "2104-02-29T00:00:00Z"},
		{"0 0 29 2 *", "UTC", "2099-12-31T23:59:00Z", "2104-02-29T00:00:00Z"},
		{"0 0 29 2 *", "UTC", "1999-03-01T00:00:00Z", "2000-02-29T00:00:00Z"},
		{"0 0 29 2 *", "UTC", "2399-03-01T00:00:00Z", "2400-02-29T00:00:00Z"},
		{"0 0 28-29 2 *", "UTC", "2100-02-28T00:00:00Z", "2101-02-28T00:00:00Z"},
		{"30 12 29 2 *", "Europe/Berlin", "2027-06-01T00:00:00+02:00", "2028-02-29T12:30:00+01:00"},
		{"0 0 29 2 *", "Asia/Tehran", "2027-03-01T00:00:00+03:30", "2028-02-29T00:00:00+03:30"},
		{"0 9 29 2 *", "America/New_York", "2028-02-29T09:00:00-05:00", "2032-02-29T09:00:00-05:00"},
		{"0 0 29 2 1", "UTC", "2027-03-01T00:00:00Z", "2028-02-07T00:00:00Z"},   // 29th or a Monday in February
		{"0 0 */28 2 *", "UTC", "2027-02-02T00:00:00Z", "2028-02-01T00:00:00Z"}, // days 1 and 29
		{"0 0 29 2 */6", "UTC", "2028-03-01T00:00:00Z", "2032-02-29T00:00:00Z"}, // 29th and a weekend: Sunday
	} {
		from, err := time.Parse(time.RFC3339, c.from)
		if err != nil {
			t.Fatal(err)
		}
		s, err := Parse(c.expr, from)
		if err != nil {
			t.Errorf("%q from %s: %v", c.expr, c.from, err)
			continue
		}
		want, _ := time.Parse(time.RFC3339, c.want)
		if got := s.Next(from, mustLoad(t, c.zone)); !got.Equal(want) {
			t.Errorf("%q in %s from %s: %s, want %s", c.expr, c.zone, c.from, got.Format(time.RFC3339), c.want)
		}
	}
}

// More DST days, in 2027: a fixed time in the skipped hour runs at its end,
// a * job skips it, and a repeated time runs once.
func TestDST2027(t *testing.T) {
	for _, c := range []struct{ expr, zone, from, want string }{
		{"0 2 * * *", "America/New_York", "2027-03-13T12:00:00-05:00", "2027-03-14T03:00:00-04:00"},
		{"15 2 * * *", "Europe/Berlin", "2027-03-27T12:00:00+01:00", "2027-03-28T03:00:00+02:00"},
		{"*/20 2 * * *", "Europe/Berlin", "2027-03-28T01:50:00+01:00", "2027-03-29T02:00:00+02:00"},
		{"15 1 * * *", "America/New_York", "2027-11-07T01:15:00-04:00", "2027-11-08T01:15:00-05:00"},
		{"15 * * * *", "America/New_York", "2027-11-07T01:15:00-04:00", "2027-11-07T01:15:00-05:00"},
		{"0 3 * * *", "Asia/Tehran", "2027-03-21T00:00:00+03:30", "2027-03-21T03:00:00+03:30"},
	} {
		from, _ := time.Parse(time.RFC3339, c.from)
		want, _ := time.Parse(time.RFC3339, c.want)
		s, err := Parse(c.expr, from)
		if err != nil {
			t.Fatal(err)
		}
		if got := s.Next(from, mustLoad(t, c.zone)); !got.Equal(want) {
			t.Errorf("%q in %s from %s: %s, want %s", c.expr, c.zone, c.from, got.Format(time.RFC3339), c.want)
		}
	}
}

// The fields are separated by one plain space each: a no-break or other
// Unicode space, or two spaces in a row, are refused with what to write.
func TestSpaces(t *testing.T) {
	for _, c := range []struct{ expr, want string }{
		{"0 9\u00a0* * *", "has a U+00A0 space; the 5 fields are separated by plain spaces"},
		{"0\u20039 * * *", "has a U+2003 space"},
		{"0 9  * * *", "has two spaces in a row"},
		{"0  9 * * 1-5", "has two spaces in a row"},
		{"0 9 * *", "needs 5 fields"},
	} {
		if err := Check(c.expr); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q: %v, want %q", c.expr, err, c.want)
		}
	}
	if err := Check("0 9 * * 1-5"); err != nil {
		t.Error(err)
	}
}
