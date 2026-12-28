package viewwrite

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"
	_ "time/tzdata" // the zones the tests set, whatever the computer has

	"github.com/amir-saatchi/jenab/internal/limit"
	"github.com/amir-saatchi/jenab/internal/store"
	"github.com/amir-saatchi/jenab/internal/view"
)

const orders = `CREATE TABLE orders(id INTEGER PRIMARY KEY, title TEXT, note TEXT NOT NULL DEFAULT '', body TEXT, price REAL,
	qty INTEGER, code TEXT, at TEXT, seen DATETIME, kind TEXT, done INTEGER, status TEXT)`

const editOrder = `version: 1
id: edit_order
title: Edit an order
type: form
load: "SELECT * FROM orders WHERE id = :key"
fields:
  - { field: title, control: text }
  - { field: note, control: text }
  - { field: body, control: textarea }
  - { field: price, control: number }
  - { field: qty, control: number }
  - { field: code, control: number }
  - { field: at, control: date }
  - { field: seen, control: date }
  - { field: kind, control: select, options: [news, price] }
  - { field: done, control: checkbox }
submit: { action: update, table: orders, key: id }
`

// edit opens the update form v on row 1, changes the fields in change as
// a user does, runs meanwhile, and submits it.
func edit(t *testing.T, w *Writer, v *view.View, change map[string]Value, meanwhile ...string) Submitted {
	t.Helper()
	ctx := context.Background()
	f, err := w.Open(ctx, v, int64(1))
	if err != nil || f.Error != "" || f.Missing {
		t.Fatalf("open %+v, %v", f, err)
	}
	values := map[string]Value{}
	for _, fd := range f.Fields {
		values[fd.Field] = f.Values[fd.Field]
	}
	for name, to := range change {
		x := values[name]
		x.Text, x.Number, x.Int, x.Date, x.Checked = to.Text, to.Number, to.Int, to.Date, to.Checked
		values[name] = x
	}
	if len(meanwhile) > 0 {
		exec(t, w.DB, meanwhile...)
	}
	sub, err := w.Submit(ctx, v, int64(1), values)
	if err != nil {
		t.Fatal(err)
	}
	return sub
}

func in(w *Writer, zone *time.Location) *Writer {
	w.Now = func() time.Time { return now().In(zone) }
	return w
}

func place(t *testing.T, name string) *time.Location {
	t.Helper()
	l, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func on(day string) Value {
	d, err := time.Parse(time.DateOnly, day)
	if err != nil {
		panic(err)
	}
	return Value{Date: &d}
}

// An update leaves the columns of the fields the user didn't change byte
// for byte as they are, whatever the control can show of them.
func TestUpdateKeepsWhatIsLeft(t *testing.T) {
	const rest = `SELECT concat_ws(' | ', quote(note), quote(body), quote(price), quote(qty), quote(code), quote(at), quote(seen), quote(kind), quote(done)) FROM orders`
	v := parse(t, editOrder)
	for _, zone := range []*time.Location{tehran, time.UTC, place(t, "Pacific/Kiritimati"), place(t, "Pacific/Pago_Pago")} {
		for name, row := range map[string]string{
			"empty text":  `'', '', 1.5, 9007199254740993, '1.50', '2026-11-20T22:30:00.125Z', '2026-11-20 20:30:00', 'news', 1`,
			"null":        `'', NULL, NULL, NULL, NULL, NULL, NULL, NULL, 0`,
			"odd values":  `' a ', char(13, 10) || 'b' || char(13, 10, 13), 1.125, -9223372036854775808, '۳٬۵', 'soon', '2026-11-20', 'gone', 2`,
			"other types": `'x', '  ', 5e-324, 'a dozen', '12345678901234567890', 1795000000, '2026-11-20T00:30+14:00', '', 'yes'`,
		} {
			w := in(project(t), zone)
			exec(t, w.DB, orders, `INSERT INTO orders(id, title, note, body, price, qty, code, at, seen, kind, done) VALUES (1, 'a', `+row+`)`)
			before := one[string](t, w.DB, rest)
			sub := edit(t, w, v, map[string]Value{"title": {Text: "b"}})
			if !sub.OK() || sub.Change == "" {
				t.Errorf("%s, %s: %+v", zone, name, sub)
			}
			if got := one[string](t, w.DB, rest); got != before {
				t.Errorf("%s, %s:\n%s became\n%s", zone, name, before, got)
			}
			if got := one[string](t, w.DB, "SELECT title FROM orders"); sub.OK() && got != "b" {
				t.Errorf("%s, %s: title %s", zone, name, got)
			}
		}
	}
}

// What was written to the row after the form opened stays, unless the user
// changed the same field.
func TestUpdateKeepsNewerValues(t *testing.T) {
	w := project(t)
	exec(t, w.DB, orders, `INSERT INTO orders(id, title, note, qty) VALUES (1, 'a', 'old', 1)`)
	sub := edit(t, w, parse(t, editOrder), map[string]Value{"title": {Text: "mine"}}, `UPDATE orders SET title = 'theirs', note = 'new', qty = 2`)
	if got := one[string](t, w.DB, "SELECT title || '|' || note || '|' || qty FROM orders"); !sub.OK() || got != "mine|new|2" {
		t.Errorf("%s, %+v", got, sub)
	}
}

func TestUpdateNothingChanged(t *testing.T) {
	w := project(t)
	exec(t, w.DB, orders, `INSERT INTO orders(id, title, at, done) VALUES (1, 'a', '2026-11-20T22:30:00Z', 0)`)
	if sub := edit(t, w, parse(t, editOrder), nil); !sub.OK() || sub.Change != "" || sub.Notice != "Nothing was changed." {
		t.Errorf("%+v", sub)
	}
	if n := changes(t, w, "form:edit_order"); n != 0 {
		t.Errorf("%d change-log entries", n)
	}
}

// A changed day keeps the time of day in the user's zone, and the way the
// time is written. What comes out always shows the day that was picked.
func TestUpdateDay(t *testing.T) {
	v := parse(t, editOrder)
	ny, cairo := place(t, "America/New_York"), place(t, "Africa/Cairo")
	kiritimati, pago := place(t, "Pacific/Kiritimati"), place(t, "Pacific/Pago_Pago")
	havana, santiago, apia := place(t, "America/Havana"), place(t, "America/Santiago"), place(t, "Pacific/Apia")
	for _, tc := range []struct {
		zone                      *time.Location
		stored, shown, pick, want string
	}{
		{tehran, "2026-11-20T22:30:00.125Z", "2026-11-21", "2026-11-25", "2026-11-24T22:30:00.125Z"},
		{tehran, "2026-11-20 20:30:00", "2026-11-21", "2026-11-22", "2026-11-21 20:30:00"}, // midnight there
		{tehran, "2026-11-20 20:29", "2026-11-20", "2026-11-22", "2026-11-22 20:29"},
		{tehran, "2026-11-20T09:15+05:00", "2026-11-20", "2026-11-22", "2026-11-22T09:15+05:00"},
		{tehran, "2026-11-20", "2026-11-20", "2026-11-22", "2026-11-22"},
		{tehran, "2026-11-20 00:00:00", "2026-11-20", "2026-11-22", "2026-11-22 00:00:00"},
		{ny, "2026-11-20T00:00:00+02:00", "2026-11-20", "2026-11-22", "2026-11-22T00:00:00+02:00"},
		{kiritimati, "2026-11-20T12:00:00Z", "2026-11-21", "2026-12-01", "2026-11-30T12:00:00Z"},
		{ny, "2026-11-20T03:00:00Z", "2026-11-19", "2026-12-31", "2027-01-01T03:00:00Z"},
		// 10:00 stays 10:00 in summer.
		{ny, "2026-01-10T15:00:00Z", "2026-01-10", "2026-07-05", "2026-07-05T14:00:00Z"},
		{ny, "2026-01-10T10:00:00-05:00", "2026-01-10", "2026-07-05", "2026-07-05T09:00:00-05:00"},
		// 20:00 in summer is midnight UTC, which reads as the day after, so
		// it is a minute later.
		{ny, "2026-12-10T01:00:00Z", "2026-12-09", "2026-07-05", "2026-07-06T00:01:00Z"},
		{pago, "2026-11-20T00:00:30+14:00", "2026-11-18", "2026-11-25", "2026-11-27T00:00:30+14:00"},
		{pago, "2026-11-20T12:00:00+14:00", "2026-11-19", "2026-11-25", "2026-11-26T12:00:00+14:00"},
		// 02:30 isn't there on March 8, and is there twice on November 1.
		{ny, "2026-03-07T07:30:00Z", "2026-03-07", "2026-03-08", ""},
		{ny, "2026-10-31T05:30:00Z", "2026-10-31", "2026-11-01", ""},
		// Midnight isn't there on April 24.
		{cairo, "2026-04-20T22:00:00Z", "2026-04-21", "2026-04-24", "2026-04-23T22:00:00Z"},
		// 00:30 isn't there on those days: 01:00 is the nearest.
		{havana, "2026-07-01T04:30:00Z", "2026-07-01", "2026-03-08", "2026-03-08T05:00:00Z"},
		{santiago, "2026-01-10T03:30:00Z", "2026-01-10", "2026-09-06", "2026-09-06T04:00:00Z"},
		// 01:00 there is midnight in the text's own zone, a day and no time.
		{havana, "2026-03-01T00:30-05:00", "2026-03-01", "2026-03-08", "2026-03-08T00:01-05:00"},
		// The day isn't there at all.
		{apia, "2011-12-28T20:00:00Z", "2011-12-28", "2011-12-30", "2011-12-30"},
		{tehran, "soon", "", "2026-11-22", "2026-11-22"},
	} {
		w := in(project(t), tc.zone)
		exec(t, w.DB, orders, `INSERT INTO orders(id, at) VALUES (1, '`+tc.stored+`')`)
		shown := func() string {
			f, err := w.Open(context.Background(), v, int64(1))
			if err != nil {
				t.Fatal(err)
			}
			if d := f.Values["at"].Date; d != nil {
				return d.Format(time.DateOnly)
			}
			return ""
		}
		if got := shown(); got != tc.shown {
			t.Errorf("%s in %s shows as %s, want %s", tc.stored, tc.zone, got, tc.shown)
		}
		if sub := edit(t, w, v, map[string]Value{"at": on(tc.pick)}); !sub.OK() {
			t.Errorf("%s in %s: %+v", tc.stored, tc.zone, sub)
			continue
		}
		got := one[string](t, w.DB, "SELECT at FROM orders")
		if tc.want != "" && got != tc.want || shown() != tc.pick {
			t.Errorf("%s in %s moved to %s became %s, which shows as %s; want %s", tc.stored, tc.zone, tc.pick, got, shown(), tc.want)
		}
		if len(got) != len(tc.stored) && tc.shown != "" && tc.zone != apia {
			t.Errorf("%s in %s became %s", tc.stored, tc.zone, got)
		}
	}

	w := project(t)
	exec(t, w.DB, orders, `INSERT INTO orders(id, at) VALUES (1, '2026-11-20T22:30:00Z')`)
	if sub := edit(t, w, v, map[string]Value{"at": {}}); !sub.OK() || one[int](t, w.DB, "SELECT count(*) FROM orders WHERE at IS NULL") != 1 {
		t.Errorf("a cleared date: %+v", sub)
	}
}

// An emptied text is written empty where the column can't be NULL; a required one
// still needs a value, as does a number.
func TestUpdateEmptiedText(t *testing.T) {
	w := project(t)
	exec(t, w.DB, `CREATE TABLE notes(id INTEGER PRIMARY KEY, name TEXT NOT NULL, note TEXT NOT NULL, body TEXT, n INTEGER NOT NULL)`,
		`INSERT INTO notes VALUES (1, 'a', 'b', 'c', 4)`)
	v := parse(t, `version: 1
id: edit_note
title: Edit a note
type: form
load: "SELECT * FROM notes WHERE id = :key"
fields:
  - { field: name, control: text, required: true }
  - { field: note, control: textarea }
  - { field: body, control: textarea }
  - { field: n, control: number }
submit: { action: update, table: notes, key: id }
`)
	sub := edit(t, w, v, map[string]Value{"name": {}, "n": {}})
	if len(sub.Errors) != 2 || sub.Errors["name"] != "needs a value" || sub.Errors["n"] != "needs a value" {
		t.Errorf("required: %+v", sub)
	}
	if sub := edit(t, w, v, map[string]Value{"note": {}, "body": {}}); !sub.OK() {
		t.Errorf("emptied: %+v", sub)
	}
	if got := one[string](t, w.DB, "SELECT quote(note) || quote(body) FROM notes"); got != "''NULL" {
		t.Errorf("emptied text is %s", got)
	}
	exec(t, w.DB, "UPDATE notes SET name = ''")
	if sub := edit(t, w, v, map[string]Value{"body": {Text: "x"}}); sub.Errors["name"] != "needs a value" {
		t.Errorf("a required text that was empty: %+v", sub)
	}
}

// What a load computes, rather than reads from the row's own column, is
// written though the user leaves it; a day it cuts out of a time isn't.
func TestUpdateComputedLoad(t *testing.T) {
	w := project(t)
	exec(t, w.DB, orders, `INSERT INTO orders(id, title, at, status) VALUES (1, 'a', '2026-11-20T10:30:00Z', 'open')`)
	v := parse(t, `version: 1
id: close_order
title: Close an order
type: form
load: "SELECT id, title, date(at) AS at, 'done' AS status FROM orders WHERE id = :key"
fields:
  - { field: title, control: text }
  - { field: at, control: date }
  - { field: status, control: text }
submit: { action: update, table: orders, key: id }
`)
	sub := edit(t, w, v, nil)
	if got := one[string](t, w.DB, "SELECT title || '|' || at || '|' || status FROM orders"); !sub.OK() || got != "a|2026-11-20T10:30:00Z|done" {
		t.Errorf("%s, %+v", got, sub)
	}
}

// A text field that writes a number column is a number field, so the form
// reads what is typed in it the user's way.
func TestTextFieldOfNumberColumn(t *testing.T) {
	ctx := context.Background()
	w := project(t)
	exec(t, w.DB, orders)
	v := parse(t, `version: 1
id: add_order
title: Add an order
type: form
fields:
  - { field: title, control: text }
  - { field: price, control: text }
  - { field: seen, control: text }
submit: { action: insert, table: orders }
`)
	f, err := w.Open(ctx, v, nil)
	if err != nil || len(f.Fields) != 3 || f.Fields[0].Control != "text" || f.Fields[1].Control != "number" || f.Fields[2].Control != "text" {
		t.Errorf("%+v, %v", f.Fields, err)
	}
}

// A number a float64 can't hold is written digit for digit to a text column.
func TestNumberInTextColumn(t *testing.T) {
	w := project(t)
	exec(t, w.DB, orders, `INSERT INTO orders(id) VALUES (1)`)
	n := 1e20
	sub := edit(t, w, parse(t, editOrder), map[string]Value{"code": {Text: "99999999999999999999", Number: &n}})
	if got := one[string](t, w.DB, "SELECT ifnull(code, 'NULL') FROM orders"); !sub.OK() || got != "99999999999999999999" {
		t.Errorf("%s, %+v", got, sub)
	}
}

// Without the user's locale, a Persian group separator counts only between
// groups of three.
func TestParseNumberGroups(t *testing.T) {
	for s, want := range map[string]any{
		"۱٬۲۰۰": int64(1200), "-۱٬۲۳۴٬۵۶۷٫۵": -1234567.5, "1.234": 1.234, "1e3": 1000.0, "+5": int64(5),
		"۰٬۵۰۰": nil, "-۰۱۲٬۳۴۵": nil, "۰۰٬۵۰۰": nil, "۰٫۵": 0.5, "007": int64(7), "0": int64(0),
		"۳٬۵": nil, "٬۵۰۰": nil, "۱۲۳۴٬۵۶۷": nil, "۱٬۲۰۰٬": nil, "۱٫۵٬۰۰۰": nil, "3,50": nil,
	} {
		if got, ok := parseNumber(s); ok != (want != nil) || got != want {
			t.Errorf("parseNumber(%q) = %v, %v, want %v", s, got, ok, want)
		}
	}
}

// An offset that is the computer's own that day stays what it is on a day
// the computer's differs.
func TestWithDayOwnOffset(t *testing.T) {
	old := time.Local
	t.Cleanup(func() { time.Local = old })
	time.Local = place(t, "America/New_York")
	if got := withDay("2026-01-10T10:00:00-05:00", "2026-07-05", time.Local); got != "2026-07-05T09:00:00-05:00" {
		t.Errorf("got %s", got)
	}
}

// A check on two columns is the form's problem, though the user changed
// only one of them.
func TestUpdateCheckOnTwoColumns(t *testing.T) {
	w := project(t)
	exec(t, w.DB, `CREATE TABLE ranges(id INTEGER PRIMARY KEY, lo INTEGER, hi INTEGER, CHECK (lo < hi))`, `INSERT INTO ranges VALUES (1, 1, 5)`)
	v := parse(t, `version: 1
id: edit_range
title: Edit a range
type: form
load: "SELECT * FROM ranges WHERE id = :key"
fields:
  - { field: lo, control: number }
  - { field: hi, control: number }
submit: { action: update, table: ranges, key: id }
`)
	if sub := edit(t, w, v, map[string]Value{"lo": {Text: "9"}}); len(sub.Errors) != 0 || sub.Problem == "" {
		t.Errorf("%+v", sub)
	}
}

// A day a load cuts out of the column's own time, in whatever zone, is no
// change: the time stays, and the field shows the day the table shows. A
// load that means another day still writes it.
func TestUpdateLoadCutsDay(t *testing.T) {
	ny, pago := place(t, "America/New_York"), place(t, "Pacific/Pago_Pago")
	for _, tc := range []struct {
		zone                      *time.Location
		stored, load, shown, want string // want "": as stored
	}{
		{tehran, "2026-11-20T02:00:00+05:00", "date(at) AS at", "2026-11-20", ""},
		{tehran, "2026-11-20T02:00:00+05:00", "strftime('%Y-%m-%d', o.at) AS at", "2026-11-20", ""},
		{tehran, "2026-11-20T02:00:00+05:00", "date(at, 'localtime') AS at", "2026-11-20", ""}, // whatever the computer's zone
		{tehran, "2026-11-20T02:00:00+05:00", "substr(at, 1, 10) at", "2026-11-20", ""},
		{tehran, "2026-11-20T00:00:00+05:00", "date(at) AS \"at\"", "2026-11-20", ""}, // midnight there: a day
		{tehran, "2026-11-20T00:00:00+05:00", "datetime(at) AS at", "2026-11-20", ""},
		{tehran, "2026-11-20 22:30:00", "date(at) AS at", "2026-11-21", ""},
		{pago, "2026-11-20T02:00:00+05:00", "coalesce(date(at), '') AS at", "2026-11-19", ""},
		{ny, "2026-11-20T03:00:00Z", "at", "2026-11-19", ""},
		{ny, "2026-11-20T03:00:00Z", "date(at) AS at, date('now', '+1 day') AS body", "2026-11-19", ""},
		// Each of these comes to a day the time also has in some zone.
		{ny, "2026-11-20T02:00:00+05:00", "date(at, '+1 day') AS at", "2026-11-20", "2026-11-20"},
		{ny, "2026-11-20T02:00:00+05:00", "date(julianday(at) + 1) AS at", "2026-11-20", "2026-11-20"},
		{ny, "2026-11-20T03:00:00Z", "'2026-11-20' AS at", "2026-11-20", "2026-11-20"},
		{ny, "2026-11-20T03:00:00Z", "date(seen) AS at", "2026-11-20", "2026-11-20"},
		{ny, "2026-11-20T03:00:00Z", "date(at, '+7 days') AS at", "2026-11-27", "2026-11-27"},
	} {
		w := in(project(t), tc.zone)
		exec(t, w.DB, orders, `INSERT INTO orders(id, title, at, seen) VALUES (1, 'a', '`+tc.stored+`', '2026-11-20')`)
		v := parse(t, `version: 1
id: edit_at
title: Edit
type: form
load: |
  SELECT id, title, `+tc.load+` FROM orders o WHERE id = :key
fields:
  - { field: title, control: text }
  - { field: at, control: date }
submit: { action: update, table: orders, key: id }
`)
		f, err := w.Open(context.Background(), v, int64(1))
		if err != nil || f.Values["at"].Date == nil || f.Values["at"].Date.Format(time.DateOnly) != tc.shown {
			t.Errorf("%s of %s in %s shows %+v %s, %v; want %s", tc.load, tc.stored, tc.zone, f.Values["at"].Date, f.Error, err, tc.shown)
		}
		sub := edit(t, w, v, map[string]Value{"title": {Text: "b"}})
		want := tc.want
		if want == "" {
			want = tc.stored
		}
		if got := one[string](t, w.DB, "SELECT at FROM orders"); !sub.OK() || got != want {
			t.Errorf("%s of %s in %s left %s, %+v; want %s", tc.load, tc.stored, tc.zone, got, sub, want)
		}
	}
}

// 'localtime' is the computer's zone, so the values are given here.
func TestLoadedValueLocaltime(t *testing.T) {
	fd := view.FormField{Field: "at", Control: "date"}
	for _, tc := range []struct{ stored, loaded, load string }{
		{"2026-11-20T00:00:00+05:00", "2026-11-19", "SELECT date(at, 'localtime') AS at FROM t"},
		{"2026-11-20T00:00:00+05:00", "2026-11-19 22:30:00", "SELECT datetime(at, 'localtime') AS at FROM t"},
		{"2026-11-20 21:00:00", "2026-11-21", "SELECT strftime('%Y-%m-%d', at, 'localtime') AS at FROM t"},
	} {
		if v := loadedValue(fd, tc.load, tc.loaded, tc.stored, nil, tehran); v.Loaded == nil || *v.Loaded != any(tc.stored) {
			t.Errorf("%s of %s: %+v", tc.load, tc.stored, v)
		}
	}
}

// A row deleted while its form was open is missing, also when nothing was
// changed; a failed read is an error.
func TestUpdateNothingChangedOnGoneRow(t *testing.T) {
	w := project(t)
	exec(t, w.DB, orders, `INSERT INTO orders(id, title, done) VALUES (1, 'a', 0)`)
	v := parse(t, editOrder)
	if sub := edit(t, w, v, nil, "DELETE FROM orders"); !sub.Missing || sub.OK() || sub.Problem != "This row is no longer there." || sub.Notice != "" {
		t.Errorf("%+v", sub)
	}

	ctx := context.Background()
	exec(t, w.DB, `INSERT INTO orders(id, title, done) VALUES (1, 'a', 0)`)
	f, err := w.Open(ctx, v, int64(1))
	if err != nil {
		t.Fatal(err)
	}
	w.beforeRow = func() { w.DB.Close(ctx) }
	if sub, err := w.Submit(ctx, v, int64(1), f.Values); err == nil {
		t.Errorf("a failed read: %+v", sub)
	}
}

// A write between the reads of Open doesn't make a field look computed,
// which would put the old value back over it.
func TestOpenWithWriteBetweenReads(t *testing.T) {
	v := parse(t, editOrder)
	for _, writes := range [][]int{{1}, {2}, {2, 3}} {
		w := project(t)
		exec(t, w.DB, orders, `INSERT INTO orders(id, title, note, qty) VALUES (1, 'a', 'old', 1)`)
		reads := 0
		w.beforeRow = func() {
			if reads++; slices.Contains(writes, reads) {
				exec(t, w.DB, "UPDATE orders SET note = 'new', qty = qty + 1")
			}
		}
		sub := edit(t, w, v, map[string]Value{"title": {Text: "mine"}})
		want := fmt.Sprintf("mine|new|%d", 1+len(writes))
		if got := one[string](t, w.DB, "SELECT title || '|' || note || '|' || qty FROM orders"); !sub.OK() || got != want {
			t.Errorf("writes before reads %v: %s, want %s, %+v", writes, got, want, sub)
		}
	}

	w := project(t)
	exec(t, w.DB, orders, `INSERT INTO orders(id, title, qty) VALUES (1, 'a', 1)`)
	w.beforeRow = func() { exec(t, w.DB, "UPDATE orders SET qty = qty + 1") }
	if f, err := w.Open(context.Background(), v, int64(1)); err != nil || f.Error == "" || len(f.Values) != 0 {
		t.Errorf("a row that keeps changing: %+v, %v", f, err)
	}
}

// Undo takes back the columns the update wrote: a value written to another
// one while the form was open stays, and one written after the save is a
// conflict, which changes nothing (SPEC 2.6).
func TestUpdateUndo(t *testing.T) {
	ctx := context.Background()
	w := project(t)
	exec(t, w.DB, orders, `INSERT INTO orders(id, title, note, body, qty, at) VALUES (1, 'a', '', 'x', 1, '2026-11-20T22:30:00Z')`)
	sub := edit(t, w, parse(t, editOrder), map[string]Value{"title": {Text: "b"}, "at": on("2026-11-25")}, "UPDATE orders SET body = 'during'")
	if !sub.OK() {
		t.Fatalf("%+v", sub)
	}
	const all = "SELECT concat_ws('|', title, quote(note), body, qty, at) FROM orders"
	const before = "SELECT concat_ws('|', count(*), kind, before ->> 'title', before ->> 'body', before ->> 'at') FROM _jenab_change_rows WHERE change_id = ?"
	if got := one[string](t, w.DB, before, string(sub.Change)); got != "1|u|a|during|2026-11-20T22:30:00Z" {
		t.Errorf("logged %s", got)
	}
	for _, redo := range []bool{false, true} {
		want := "a|''|during|1|2026-11-20T22:30:00Z"
		if redo {
			want = "b|''|during|1|2026-11-24T22:30:00Z"
		}
		if _, err := w.DB.UndoChange(ctx, sub.Change, store.UndoOptions{Redo: redo}); err != nil {
			t.Fatal(err)
		}
		if got := one[string](t, w.DB, all); got != want {
			t.Errorf("redo %v: %s, want %s", redo, got, want)
		}
	}
	if _, err := w.DB.Update(ctx, limit.Interactive, Source("other"), store.UpdateReq{Table: "orders", Set: store.Row{"qty": int64(7)},
		Keys: []store.Row{{"id": int64(1)}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.DB.UndoChange(ctx, sub.Change, store.UndoOptions{}); !errors.Is(err, store.ErrUndoConflict) {
		t.Errorf("undo under a later change: %v", err)
	}
	if got := one[string](t, w.DB, all); got != "b|''|during|7|2026-11-24T22:30:00Z" {
		t.Errorf("after the conflict %s", got)
	}
}
