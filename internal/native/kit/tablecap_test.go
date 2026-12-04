package kit

import (
	"fmt"
	"math"
	"testing"

	"github.com/egoist/mygo/ui"
)

// The table's cap (TableSpec.MaxHeight, P3-12): in a parent that scrolls,
// as a page, a capped table is as tall as the rows it shows and scrolls
// the rest itself.

// capSpec is a table of n rows of cols columns; with bulk, a bulk action.
func capSpec(label string, n, cols int, bulk bool) TableSpec {
	spec := TableSpec{Label: label, Total: n, PageSize: max(n, 1)}
	for j := range cols {
		spec.Columns = append(spec.Columns, BlockColumn{Field: fmt.Sprint("c", j), Label: fmt.Sprint("Col ", j)})
	}
	for i := range n {
		row := make([]any, cols)
		row[0] = fmt.Sprintf("row %d", i)
		for j := 1; j < cols; j++ {
			row[j] = fmt.Sprint(i * j)
		}
		spec.Rows = append(spec.Rows, row)
	}
	if bulk {
		spec.Actions = []RowAction{{Label: "Delete", Bulk: true, Destructive: true}}
	}
	return spec
}

// capView draws the table in a page that scrolls, width wide, between two
// buttons.
func capView(st *TableState, spec *TableSpec, width float32) func(c *Context) {
	return func(c *Context) {
		Scroll(c).Width(width).Height(560).Children(func() {
			Column(c).Padding(8).Gap(8).AlignItems(Stretch).Children(func() {
				Button(c, "Before", Outline)
				TableBlock(c, st, *spec)
				Button(c, "After", Outline)
			})
		})
	}
}

// tableBox is where the table named label was laid out.
func tableBox(t *testing.T, tt *ui.Tester, label string) ui.Rect {
	t.Helper()
	a, ok := tt.AccessByRole(ui.RoleTable, label)
	if !ok {
		t.Fatalf("no table %q", label)
	}
	return a.Bounds
}

func close1(a, b float32) bool { return math.Abs(float64(a-b)) <= 1 }

// TestTableRowsHeight: TableRowsHeight(n) shows n rows whole and not one
// more, and TableRowsIn turns it back into n.
func TestTableRowsHeight(t *testing.T) {
	for n := range 20 {
		if got := TableRowsIn(TableRowsHeight(n)); got != n {
			t.Errorf("TableRowsIn(TableRowsHeight(%d)) = %d", n, got)
		}
		if got := TableRowsIn(TableRowsHeight(n) - 1); n > 0 && got != n-1 {
			t.Errorf("TableRowsIn(TableRowsHeight(%d) - 1) = %d, want %d", n, got, n-1)
		}
	}
	// At most 12 rows, which show whole in capView's page: MyGo v0.11's
	// bounds are only what shows.
	for _, n := range []int{4, 6, 12} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			var st TableState
			spec := capSpec("Rows", 100, 3, false)
			spec.MaxHeight = TableRowsHeight(n)
			tt := window(t, false, capView(&st, &spec, 700))
			tt.Frame()
			if r := tableBox(t, tt, "Rows"); !close1(r.H, TableRowsHeight(n)) {
				t.Errorf("the table is %v tall, want %v", r.H, TableRowsHeight(n))
			}
			if first, last := st.rows.Visible(); first != 0 || last != n-1 {
				t.Errorf("it shows rows %d to %d, want 0 to %d", first, last, n-1)
			}
			// The list builds 2 rows past the last it shows, and no more.
			shows(t, tt, fmt.Sprintf("row %d", n-1), fmt.Sprintf("row %d", n+1), "After")
			if Shows(tt, fmt.Sprintf("row %d", n+2)) {
				t.Errorf("row %d is built", n+2)
			}
		})
	}
}

// TestTableBlockCapKeepsAShortTableShort: a table of fewer rows than its
// cap is as tall as its rows, the 144 px least, with no blank space under
// them, and the pager right after.
func TestTableBlockCapKeepsAShortTableShort(t *testing.T) {
	var st TableState
	spec := capSpec("Few", 3, 3, false)
	spec.MaxHeight = TableRowsHeight(15)
	tt := window(t, false, capView(&st, &spec, 700))
	tt.Frame()
	r := tableBox(t, tt, "Few")
	if want := max(144, TableRowsHeight(3)); !close1(r.H, want) {
		t.Errorf("the table is %v tall, want %v", r.H, want)
	}
	pager, ok := tt.Find("Rows 1–3 of 3")
	if !ok {
		t.Fatal("no pager")
	}
	if gap := pager.Y - (r.Y + r.H); gap < 0 || gap > 24 {
		t.Errorf("the pager is %v below the table", gap)
	}
}

// TestTableBlockCapWithBulkBar: the bulk bar shows over a capped table,
// which keeps its cap.
func TestTableBlockCapWithBulkBar(t *testing.T) {
	var st TableState
	spec := capSpec("Chosen", 100, 3, true)
	spec.MaxHeight = TableRowsHeight(6)
	tt := window(t, false, capView(&st, &spec, 700))
	tt.Frame()
	shows(t, tt, "0 chosen")
	if _, ok := tt.AccessByRole(ui.RoleButton, "Delete chosen rows"); !ok {
		t.Error("no bulk action")
	}
	bar, _ := tt.Find("0 chosen")
	r := tableBox(t, tt, "Chosen")
	if !close1(r.H, TableRowsHeight(6)) || bar.Y > r.Y {
		t.Errorf("the table is %v tall at %v, the bar at %v", r.H, r.Y, bar.Y)
	}
}

// TestTableBlockCapKeys: Down and End move the cursor row into view
// inside a capped table, which scrolls its rows and not its parent.
func TestTableBlockCapKeys(t *testing.T) {
	var st TableState
	spec := capSpec("Keys", 100, 3, false)
	spec.MaxHeight = TableRowsHeight(6)
	tt := window(t, false, capView(&st, &spec, 700))
	tt.Frame()
	before := tableBox(t, tt, "Keys")
	tabTo(t, tt, "Keys")
	for range 10 {
		tt.Key(0, ui.KeyDown)
		tt.Frame()
	}
	tt.Frame()
	first, last := st.rows.Visible()
	if st.cursor < 0 || st.cursor < first || st.cursor > last || last-first+1 > 7 {
		t.Errorf("after Down the cursor is on row %d, rows %d to %d show", st.cursor, first, last)
	}
	tt.Key(0, ui.KeyEnd)
	tt.Frame()
	tt.Frame()
	if first, last := st.rows.Visible(); st.cursor != 99 || last != 99 || first < 93 {
		t.Errorf("after End the cursor is on row %d, rows %d to %d show", st.cursor, first, last)
	}
	shows(t, tt, "row 99")
	if after := tableBox(t, tt, "Keys"); !close1(after.Y, before.Y) || !close1(after.H, TableRowsHeight(6)) {
		t.Errorf("the table moved or grew: %v, then %v", before, after)
	}
}

// TestTableBlockCapRightToLeft: a capped Persian table keeps its cap and
// runs its columns right to left.
func TestTableBlockCapRightToLeft(t *testing.T) {
	var st TableState
	spec := TableSpec{Label: "قیمت‌ها", Columns: []BlockColumn{{Field: "name", Label: "نام"}, {Field: "price", Label: "قیمت", Format: FormatNumber}},
		Total: 50, PageSize: 50, MaxHeight: TableRowsHeight(6)}
	for i := range 50 {
		spec.Rows = append(spec.Rows, []any{fmt.Sprintf("%s %d", persian, i), i * 10})
	}
	tt := window(t, false, capView(&st, &spec, 700))
	tt.Frame()
	if r := tableBox(t, tt, "قیمت‌ها"); !close1(r.H, TableRowsHeight(6)) {
		t.Errorf("the table is %v tall, want %v", r.H, TableRowsHeight(6))
	}
	if first, last := st.rows.Visible(); first != 0 || last != 5 {
		t.Errorf("it shows rows %d to %d", first, last)
	}
	name, _ := tt.Find("نام")
	price, _ := tt.Find("قیمت")
	if name.X < price.X {
		t.Errorf("the first column is left of the second: %v, %v", name, price)
	}
}

// TestTableBlockCapNarrow: in a narrow parent a capped table of many
// columns keeps its cap.
func TestTableBlockCapNarrow(t *testing.T) {
	var st TableState
	spec := capSpec("Narrow", 100, 12, false)
	spec.MaxHeight = TableRowsHeight(6)
	tt := window(t, false, capView(&st, &spec, 260))
	tt.Frame()
	r := tableBox(t, tt, "Narrow")
	if !close1(r.H, TableRowsHeight(6)) || r.W > 260 {
		t.Errorf("the table is %v by %v", r.W, r.H)
	}
	if first, last := st.rows.Visible(); first != 0 || last != 5 {
		t.Errorf("it shows rows %d to %d", first, last)
	}
	shows(t, tt, "row 5", "After")
}
