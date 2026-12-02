package kit

import "github.com/egoist/mygo/ui"

// The page screen's layout (SPEC 5.9, P3-09): rows of blocks on a
// 12-column grid, which stack into one column in a narrow window, the
// frame of a data block, and a page's button in a tone.

// GridColumns is the columns of a page's grid.
const GridColumns = 12

// gridGap is the room between a row's blocks, and between rows: gap-4.
const gridGap = 16

// GridRow lays out a row of blocks spans columns wide each, of
// GridColumns, as cell builds the block i. Spans that add up to less leave
// the rest of the row empty. In a narrow window (Narrow) the blocks stack
// into one column, each the row's width.
func GridRow(c *Context, spans []int, cell func(i int)) Element {
	if Narrow(c) {
		return ui.Column(c).Gap(gridGap).AlignItems(ui.Stretch).Children(func() {
			for i := range spans {
				ui.Column(c).AlignItems(ui.Stretch).MinWidth(0).Children(func() { cell(i) })
			}
		})
	}
	return ui.Row(c).Gap(gridGap).AlignItems(ui.Stretch).Children(func() {
		sum := 0
		for i, s := range spans {
			s = max(1, min(s, GridColumns))
			sum += s
			// A basis of 0 shares the row by the spans alone, whatever is
			// in each block.
			ui.Column(c).Basis(0).Grow(float32(s)).Shrink(1).MinWidth(0).AlignItems(ui.Stretch).Children(func() { cell(i) })
		}
		if sum < GridColumns {
			ui.Box(c).Basis(0).Grow(float32(GridColumns - sum))
		}
	})
}

// GridRows lays rows out one under another, with the grid's gap.
func GridRows(c *Context, fn func()) Element {
	return ui.Column(c).Gap(gridGap).AlignItems(ui.Stretch).Children(fn)
}

// BlockFrame is a data block on a page: a bordered card named title, a
// region for assistive technology, the title over fn's body. While busy
// a small spinner by the title says the block is running again, and its
// last data stays shown.
func BlockFrame(c *Context, title string, busy bool, fn func()) Element {
	k := TokensOf(c)
	frame := ui.Column(c).Gap(12).Padding(16).Radius(Radius*1.2).Border(1, k.Border).Background(k.Card).
		TextColor(k.CardForeground).AlignItems(ui.Stretch).Grow(1).MinWidth(0).Role(ui.RoleRegion).Label(title)
	return frame.Children(func() {
		if title != "" || busy {
			side := ui.LeftToRight
			if RightToLeft(title) {
				side = ui.RightToLeft
			}
			ui.Row(c).Gap(8).AlignItems(ui.Center).Direction(side).Children(func() {
				if title != "" {
					ui.Text(c, title).FontSize(14).FontWeight(600).Role(ui.RoleHeading).Level(3).Shrink(1).MinWidth(0)
				}
				ui.Box(c).Grow(1)
				if busy {
					SmallSpinner(c, "Refreshing "+title)
				}
			})
		}
		fn()
	})
}

// ToneButton is a page's button in tone (SPEC 5.11): the tone's text on
// its soft fill, h-9 as Button. A config names a tone, never a colour.
func ToneButton(c *Context, label string, tone Tone) Element {
	t := TokensOf(c).Tone(tone)
	b := ui.ButtonBase(c).Height(36).PaddingX(16).Gap(8).Radius(Radius*0.8).AlignItems(ui.Center).Justify(ui.Center).
		FontSize(14).FontWeight(500).Background(t.Soft).TextColor(t.Text).Border(1, t.Text.Alpha(0.25)).Label(label)
	if b.Hovered() {
		b.Border(1, t.Text.Alpha(0.6))
	}
	return b.Children(func() { dirText(c, label).SingleLine() })
}

// More roles HasRole knows, for the page screen's tests.
func init() {
	roles["region"] = ui.RoleRegion
	roles["search"] = ui.RoleSearch
	roles["button"] = ui.RoleButton
}
