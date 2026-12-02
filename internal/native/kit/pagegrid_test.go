package kit

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// wide builds view in Root in a light or dark window w by h.
func wide(t *testing.T, dark bool, w, h int, view func(c *Context)) *ui.Tester {
	t.Helper()
	if err := RegisterFonts(); err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(func(c *ui.Context) { Root(c, func() { view(c) }) }, w, h)
	tt.SetDark(dark)
	tt.Frame()
	return tt
}

func named(tt *ui.Tester, name string) (ui.AccessInfo, bool) {
	for _, a := range tt.AccessAll() {
		if a.Name == name {
			return a, true
		}
	}
	return ui.AccessInfo{}, false
}

func TestGridRowSharesTwelveColumns(t *testing.T) {
	for _, dark := range []bool{false, true} {
		clicked := false
		view := func(c *Context) {
			Column(c).Padding(20).Gap(8).AlignItems(Stretch).Children(func() {
				Button(c, "Before", Outline)
				GridRows(c, func() {
					GridRow(c, []int{4, 8}, func(i int) {
						BlockFrame(c, []string{"Four", "Eight"}[i], i == 1, func() { Text(c, "body") })
					})
					// Spans that leave room leave it empty.
					GridRow(c, []int{6}, func(int) {
						BlockFrame(c, persian, false, func() {
							if ToneButton(c, "Refresh", Green).Clicked() {
								clicked = true
							}
						})
					})
				})
				Button(c, "After", Outline)
			})
		}
		tt := wide(t, dark, 1000, 600, view)
		k := &Light
		if dark {
			k = &Dark
		}
		if got := tt.Image().RGBAAt(999, 599); !near(got, k.Background) {
			t.Fatalf("dark %v: the window's corner is %v", dark, got)
		}
		shows(t, tt, "Four", "Eight", persian, "Refresh")
		four, _ := tt.AccessByRole(ui.RoleRegion, "Four")
		eight, _ := tt.AccessByRole(ui.RoleRegion, "Eight")
		half, ok := tt.AccessByRole(ui.RoleRegion, persian)
		if !ok || !HasRole(tt, "heading", persian) || !HasRole(tt, "region", "Four") {
			t.Fatal("a block isn't a region named by its title")
		}
		// 960 wide, one gap of 16: 4 and 8 of 944.
		if r := eight.Bounds.W / four.Bounds.W; r < 1.95 || r > 2.05 || four.Bounds.Y != eight.Bounds.Y {
			t.Errorf("4 and 8 columns are %v and %v", four.Bounds, eight.Bounds)
		}
		if half.Bounds.W < 455 || half.Bounds.W > 485 {
			t.Errorf("6 columns are %v wide, want half the row", half.Bounds.W)
		}
		if _, ok := named(tt, "Refreshing Eight"); !ok {
			t.Error("a busy block shows no spinner")
		}
		if _, ok := named(tt, "Refreshing Four"); ok {
			t.Error("a block that isn't busy shows a spinner")
		}
		// The tone button is a button in its tone, its text in the tone,
		// reached by Tab after Before and pressed by Enter.
		b, ok := tt.AccessByRole(ui.RoleButton, "Refresh")
		if !ok {
			t.Fatal("the tone button is no button")
		}
		if got := tt.Image().RGBAAt(int(b.Bounds.X)+5, int(b.Bounds.Y+b.Bounds.H/2)); !near(got, k.Tone(Green).Soft) {
			t.Errorf("dark %v: the button's fill is %v, want green's soft %v", dark, got, k.Tone(Green).Soft)
		}
		tabTo(t, tt, "Before")
		tt.Key(0, ui.KeyTab)
		if !tt.Focused("Refresh") {
			t.Fatal("Tab from Before should reach the tone button")
		}
		tt.Key(0, ui.KeyEnter)
		tt.Frame()
		if !clicked {
			t.Error("Enter didn't press the tone button")
		}
		tt.Key(0, ui.KeyTab)
		if !tt.Focused("After") {
			t.Error("Tab stopped in a block with no control")
		}
	}
}

func TestGridRowStacksWhenNarrow(t *testing.T) {
	view := func(c *Context) {
		Column(c).Padding(10).AlignItems(Stretch).Children(func() {
			GridRow(c, []int{4, 8}, func(i int) {
				BlockFrame(c, []string{"Four", "Eight"}[i], false, func() { Text(c, "body") })
			})
		})
	}
	tt := wide(t, false, 600, 500, view)
	four, _ := tt.AccessByRole(ui.RoleRegion, "Four")
	eight, _ := tt.AccessByRole(ui.RoleRegion, "Eight")
	if four.Bounds.W != eight.Bounds.W || eight.Bounds.Y < four.Bounds.Y+four.Bounds.H || four.Bounds.W < 570 {
		t.Errorf("narrow: %v and %v should stack, full width", four.Bounds, eight.Bounds)
	}
}
