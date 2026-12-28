package pages_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/limit"
	"github.com/amir-saatchi/jenab/internal/native/kit"
	"github.com/amir-saatchi/jenab/internal/store"
	"github.com/amir-saatchi/jenab/internal/view"
	"github.com/amir-saatchi/jenab/internal/viewwrite"
)

// An update form in German formats, from the row to the screen and back:
// saving one field leaves the others as the row has them, and a number
// typed with a comma is written as that number.
func TestUpdateFormInGerman(t *testing.T) {
	ctx := context.Background()
	p, err := store.OpenProject(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Close(ctx) })
	_, err = store.Do(ctx, p.DB, limit.Interactive, func(tx *sql.Tx) (sql.Result, error) {
		return tx.ExecContext(ctx, `CREATE TABLE items(id INTEGER PRIMARY KEY, title TEXT, price REAL, rate REAL, n INTEGER, note TEXT NOT NULL, at TEXT);
			INSERT INTO items VALUES (1, 'a', 1.5, 1.125, 9007199254740993, '', '2026-11-20T22:30:00.125Z')`)
	})
	if err != nil {
		t.Fatal(err)
	}
	v, err := view.ParseView(view.Default, []byte(`version: 1
id: edit_item
title: Edit an item
type: form
load: "SELECT * FROM items WHERE id = :key"
fields:
  - { field: title, label: Title, control: text }
  - { field: price, label: Price, control: number }
  - { field: rate, label: Rate, control: text }
  - { field: n, label: N, control: number }
  - { field: note, label: Note, control: textarea }
  - { field: at, label: At, control: date }
submit: { action: update, table: items, key: id }
`))
	if err != nil {
		t.Fatal(err)
	}
	tehran := time.FixedZone("Tehran", 3*3600+1800)
	w := &viewwrite.Writer{DB: p, Project: "01JPROJECT", Now: func() time.Time { return time.Date(2026, 11, 21, 12, 0, 0, 0, tehran) }}

	for _, step := range []struct{ field, typed, want string }{
		{"Title", "b", "b|1.5|1.125|9007199254740993||2026-11-20T22:30:00.125Z"},
		{"Price", "3,50", "b|3.5|1.125|9007199254740993||2026-11-20T22:30:00.125Z"},
		{"Rate", "1.234,5", "b|3.5|1234.5|9007199254740993||2026-11-20T22:30:00.125Z"},
	} {
		f, err := w.Open(ctx, v, int64(1))
		if err != nil || f.Error != "" {
			t.Fatal(f.Error, err)
		}
		spec := &kit.FormSpec{Values: map[string]kit.FormValue{}}
		for _, fd := range f.Fields {
			spec.Fields = append(spec.Fields, kit.FormField{Name: fd.Field, Label: fd.Label, Control: kit.FormControl(fd.Control)})
			spec.Values[fd.Field] = kit.FormValue(f.Values[fd.Field])
		}
		var got map[string]kit.FormValue
		tt, err := kit.NewTester(func(c *kit.Context) {
			kit.Root(c, func() {
				if r := kit.FormBlock(c, "Edit", spec, kit.FormState{}); r.Submitted {
					got = r.Values
				}
			})
		}, 800, 900, false)
		if err != nil {
			t.Fatal(err)
		}
		tt.SetLocale("de")
		tt.Frame()
		for range 20 {
			if tt.Focused(step.field) {
				break
			}
			tt.Key(0, kit.KeyTab)
		}
		tt.Key(kit.Ctrl, kit.KeyA)
		tt.Type(step.typed)
		tt.Key(0, kit.KeyEnter)
		tt.Frame()
		if got == nil {
			t.Fatalf("%s: the form didn't submit: %q", step.field, tt.Texts())
		}
		values := map[string]viewwrite.Value{}
		for k, x := range got {
			values[k] = viewwrite.Value(x)
		}
		if sub, err := w.Submit(ctx, v, int64(1), values); err != nil || !sub.OK() {
			t.Fatalf("%s: %+v, %v", step.field, sub, err)
		}
		rows, err := store.Query(ctx, p.DB, "SELECT concat_ws('|', title, price, rate, n, note, at) FROM items", nil, func(r *sql.Rows) (string, error) {
			var s string
			return s, r.Scan(&s)
		})
		if err != nil || len(rows) != 1 || rows[0] != step.want {
			t.Errorf("%s: %q, %v, want %q", step.field, rows, err, step.want)
		}
	}
}
