package viewwrite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"time"

	"github.com/amir-saatchi/jenab/internal/store"
	"github.com/amir-saatchi/jenab/internal/view"
	"github.com/amir-saatchi/jenab/internal/viewrun"
)

// controlOf is fd as the form shows and reads it: a text field that writes
// a number column is a number field, so what is typed in it is read the
// user's way before it gets here.
func controlOf(fd view.FormField, shape store.Table) view.FormField {
	if fd.Control != "text" && fd.Control != "textarea" {
		return fd
	}
	if col, ok := shape.Column(fd.Field); ok {
		switch affinity(col.Type, shape.Strict) {
		case "INTEGER", "REAL":
			fd.Control = "number"
		case "NUMERIC":
			if !forDates(col.Type) {
				fd.Control = "number"
			}
		}
	}
	return fd
}

// rowOf reads the columns cols of the row with key, on the read-only path;
// nil when it is gone.
func (w *Writer) rowOf(ctx context.Context, shape store.Table, keyCol string, key any, cols []string) ([]any, error) {
	if w.beforeRow != nil {
		w.beforeRow()
	}
	sel := make([]string, len(cols))
	for i, c := range cols {
		sel[i] = quoteName(c)
	}
	q := fmt.Sprintf("SELECT %s FROM %s WHERE %s = :key", strings.Join(sel, ", "), quoteName(shape.Name), quoteName(keyCol))
	rows, err := w.DB.ViewQuery(ctx, q, []any{sql.Named("key", key)}, 2)
	if err != nil || len(rows.Values) == 0 {
		return nil, err
	}
	return rows.Values[0], nil
}

// loadRow runs an update form's load, and reads the row's own columns cols
// before and after it: a write in between would make a field look computed,
// and a save would put the old value back. It reads again while they differ,
// a few times. own is nil when the row is gone.
func (w *Writer) loadRow(ctx context.Context, load string, shape store.Table, keyCol string, key any, cols []string) (rows store.Rows, own []any, err error) {
	if len(cols) == 0 {
		cols = []string{keyCol}
	}
	if own, err = w.rowOf(ctx, shape, keyCol, key, cols); err != nil {
		return rows, nil, err
	}
	for range 5 {
		if rows, err = w.DB.ViewQuery(ctx, load, []any{sql.Named("key", key)}, 2); err != nil {
			return rows, nil, err
		}
		before := own
		if own, err = w.rowOf(ctx, shape, keyCol, key, cols); err != nil || reflect.DeepEqual(before, own) {
			return rows, own, err
		}
	}
	return rows, nil, errors.New("it keeps changing; open the form again")
}

// loadedValue is what field fd shows for v, which the query load read for
// it. When that is what the row's own column holds, own, or shows the same,
// or is the day of its time, the value carries own as Loaded; otherwise the
// load computed it, and the form writes it though the user leaves it.
func loadedValue(fd view.FormField, load string, v, own any, opts []Option, zone *time.Location) Value {
	was, is := valueOf(fd, own, opts, zone), valueOf(fd, v, opts, zone)
	if !sameValue(was, is) && (fd.Control != "date" || was.Date == nil || !cutsDay(load, fd.Field) || !nearDay(v, own)) {
		return is
	}
	was.Loaded = &own
	return was
}

// cutsDay reports whether the query load gives, as col, the day of a column
// col and nothing more: date(at) AS at, datetime, strftime('%Y-%m-%d', at)
// or substr(at, 1, 10), also within a coalesce. The query is read, not
// only its value, since date(at, '+1 day') or a day the load sets can be the
// day the same time has in another zone.
func cutsDay(load, col string) bool {
	name := "[\"`\\[]?" + regexp.QuoteMeta(col) + "[\"`\\]]?"
	own := `\s*(\w+\.)?` + name + `\s*`
	zone := `(,\s*'(localtime|utc)'\s*)?`
	re, err := regexp.Compile(`(?i)\b(date(time)?\(` + own + zone + `\)|strftime\(\s*'%Y-%m-%d'\s*,` + own + zone + `\)|substr\(` + own + `,\s*1\s*,\s*10\s*\))` +
		`(\s*,\s*''\s*\))?\s*\b(as\s+)?` + name + `(\W|$)`)
	return err == nil && re.MatchString(load)
}

// nearDay reports whether v starts with a day the time own has in some
// zone. If not, v is of another table's column with the same name.
func nearDay(v, own any) bool {
	s := text(v)
	d, err := time.Parse(time.DateOnly, s[:min(len(s), len(time.DateOnly))])
	t, _, ok := viewrun.TimeOf(own)
	return err == nil && ok && d.Sub(t.UTC().Truncate(24*time.Hour)).Abs() <= 24*time.Hour
}

// left reports whether the user left field fd as its form loaded it, so an
// update leaves its column alone. A required field still needs a value, and
// an unchecked box writes false over NULL.
func left(fd view.FormField, v Value, opts []Option, zone *time.Location) bool {
	if v.Loaded == nil || !sameValue(v, valueOf(fd, *v.Loaded, opts, zone)) {
		return false
	}
	if fd.Control == "checkbox" {
		return *v.Loaded != nil && (v.Checked || !fd.Required)
	}
	return !fd.Required || v.Date != nil || strings.TrimSpace(v.Text) != ""
}

// sameValue reports whether a and b show the same in a field.
func sameValue(a, b Value) bool {
	if a.Date != nil && b.Date != nil {
		return a.Date.Format(time.DateOnly) == b.Date.Format(time.DateOnly)
	}
	return a.Date == b.Date && a.Text == b.Text && a.Checked == b.Checked
}

// dayOf is the day v shows as in a table in zone: a date alone, or a time
// at midnight in its own zone, is that day; any other time is a moment.
func dayOf(v any, zone *time.Location) (time.Time, bool) {
	t, day, ok := viewrun.TimeOf(v)
	if !ok {
		return time.Time{}, false
	}
	if !day {
		t = t.In(zone)
	}
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC), true
}

// withDay is the time stored moved to day (2026-11-20), written as stored
// is: the time of day in zone stays, and the text's own zone, separator,
// seconds and fraction. Where that time isn't there on the day, as when
// the clocks change, or is midnight in the text's zone, which reads as a
// date alone, it is the nearest one that shows as day. Stored text that is
// a date alone, or no time, becomes day; so does any on a day the zone
// skipped, as 2011-12-30 in Apia.
func withDay(stored, day string, zone *time.Location) string {
	s := strings.TrimSpace(stored)
	t, midnight, ok := viewrun.TimeOf(s)
	to, err := time.Parse(time.DateOnly, day)
	if !ok || err != nil || len(s) == len(time.DateOnly) {
		return day
	}
	clock := s[len(time.DateOnly):] // with the separator before it
	if midnight {
		return day + clock
	}
	l := t.In(zone)
	_, offset := t.Zone() // of the text; t's own location can be the computer's, whose offset changes
	want := time.Date(to.Year(), to.Month(), to.Day(), l.Hour(), l.Minute(), l.Second(), l.Nanosecond(), zone).In(time.FixedZone("", offset))
	rest := clock[strings.IndexByte(clock, ':')+3:] // after the minutes
	for m := range 24 * 60 {
		for _, by := range []int{m, -m} {
			at := want.Add(time.Duration(by) * time.Minute)
			out := at.Format(time.DateOnly) + clock[:1] + at.Format("15:04") + rest
			_, midnight, _ := viewrun.TimeOf(out)
			if d, ok := dayOf(out, zone); ok && !midnight && d.Equal(to) {
				return out
			}
		}
	}
	return day
}
