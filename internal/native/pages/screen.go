// Package pages is the page screen (SPEC 5.9, 5.10, P3-09): a saved page
// open next to a chat, its header and its rows of blocks on a 12-column
// grid. Each block is drawn by the component its type's unit holds in the
// view registry, so a new block type needs no change here (R-47). What a
// page shows is in state.OpenPages; this package only draws it.
package pages

import (
	"fmt"
	"strconv"

	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/native/kit"
	"github.com/amir-saatchi/jenab/internal/native/state"
	"github.com/amir-saatchi/jenab/internal/view"
	"github.com/amir-saatchi/jenab/internal/viewrun"
)

// PictureHeight is the most an image block takes on screen, as a file's
// picture.
const PictureHeight = 480

// A table block on a page shows at most TableRows rows, then scrolls its
// own rows, so it builds only those in view: as tall as all its rows, a
// 500-row page built every row each frame and scrolled at about 17
// frames a second (P3-12). In a short window it shows fewer, at most
// tableShare of the page's visible height but never under MinTableRows,
// so the next block shows below it and the wheel, which turns the
// innermost scroller that can still move, reaches it once the table's
// rows end.
const (
	TableRows    = 15
	MinTableRows = 6
	tableShare   = 0.6
)

// TableHeight is the most a table block's table takes on a page whose
// rows are shown view high, 0 before the first frame laid them out.
func TableHeight(view float32) float32 {
	rows := TableRows
	if view > 0 {
		rows = min(TableRows, max(MinTableRows, kit.TableRowsIn(view*tableShare)))
	}
	return kit.TableRowsHeight(rows)
}

// Screen draws the open pages.
type Screen struct {
	st  *state.Stores
	reg *view.Registry

	tables map[blockKey]*tableView
	charts map[blockKey]*chartView
	forms  map[blockKey]*formView
	md     map[blockKey]*kit.Markdown

	// view is how high the page drawn now shows its rows, as the last
	// frame laid them out; the tables take their height from it.
	view float32
}

// blockKey is a block of the page open next to a chat: its place, or ""
// for the page's dialog.
type blockKey struct {
	ref   state.ChatRef
	page  string
	place string
}

// New makes the page screen on the stores, its blocks drawn by the
// components of view.Default, which Register fills.
func New(st *state.Stores) *Screen {
	return NewWith(st, view.Default)
}

// NewWith is New with the components of reg, which must have them
// (Register).
func NewWith(st *state.Stores, reg *view.Registry) *Screen {
	return &Screen{st: st, reg: reg, tables: map[blockKey]*tableView{}, charts: map[blockKey]*chartView{},
		forms: map[blockKey]*formView{}, md: map[blockKey]*kit.Markdown{}}
}

// View is the page d (Docked.Kind "page") open in the main area next to
// chat ch of project p: its header, with the page's title in the bar and
// controls (the dock's buttons) at its end, and its rows below. The shell
// (P3-10) calls it where it draws a docked file.
func (s *Screen) View(c *kit.Context, p id.Project, ch id.Chat, d state.Docked, controls func()) {
	ref := state.ChatRef{Project: p, Chat: ch}
	pg := s.st.OpenPages.Show(ref, d.Key, d.Filters)
	s.prune(ref, pg)
	title := d.Key
	if pg.Page != nil && pg.Page.Title != "" {
		title = pg.Page.Title
	}
	kit.Bar(c, func() {
		kit.Icon(c, kit.IconPagesTab).Size(16, 16).Shrink(0).TextColor(kit.TokensOf(c).MutedForeground)
		kit.Title(c, title).Tooltip("Page " + d.Key)
		kit.Spacer(c)
		kit.Row(c).Shrink(0).Gap(4).AlignItems(kit.Center).Children(func() {
			if pg.Page != nil && kit.BarIconButton(c, kit.IconRefresh, "Refresh the page").Clicked() {
				s.st.OpenPages.Refresh(ref)
			}
			if controls != nil {
				controls()
			}
		})
	})
	scroll := kit.Scroll(c).Grow(1).Shrink(1).MinHeight(0)
	s.view = kit.LaidOutHeight(c, scroll)
	scroll.Children(func() {
		kit.Column(c).Gap(24).Padding(24).AlignItems(kit.Stretch).Children(func() {
			switch {
			case pg.Err != "":
				kit.Empty(c, nil, "This page can't be shown", pg.Err, nil)
			case pg.Page == nil:
				kit.Spinner(c, "Opening the page").AlignSelf(kit.Center)
			default:
				// A run that failed as a whole says why over the blocks,
				// which keep what they showed; Refresh runs it again.
				if pg.RunErr != "" {
					kit.Alert(c, kit.Red, "This page didn't run", pg.RunErr)
				}
				s.header(c, pg)
				s.rows(c, pg, pg.Page.Rows, "")
			}
		})
	})
	s.dialogs(c, pg)
}

// prune drops what the screen keeps for the blocks of pages no longer
// open, and of another page once open next to ref.
func (s *Screen) prune(ref state.ChatRef, pg *state.OpenPage) {
	gone := func(k blockKey) bool {
		op := s.st.OpenPages.Open[k.ref]
		return op == nil || op.ID != k.page || (k.ref == ref && pg.ID != k.page)
	}
	for k := range s.tables {
		if gone(k) {
			delete(s.tables, k)
		}
	}
	for k := range s.charts {
		if gone(k) {
			delete(s.charts, k)
		}
	}
	for k := range s.forms {
		if gone(k) {
			delete(s.forms, k)
		}
	}
	for k := range s.md {
		if gone(k) {
			delete(s.md, k)
		}
	}
}

// header is the page's description, its filters not shown by a filter
// block, and its actions (SPEC 5.9).
func (s *Screen) header(c *kit.Context, pg *state.OpenPage) {
	p := pg.Page
	placed := filterBlocks(p.Rows)
	var filters []view.Filter
	for _, f := range p.Filters {
		if !placed[f.Param] {
			filters = append(filters, f)
		}
	}
	if p.Description == "" && len(filters) == 0 && len(p.Actions) == 0 {
		return
	}
	kit.Column(c).Gap(16).AlignItems(kit.Stretch).Children(func() {
		if p.Description != "" {
			kit.Paragraph(c, p.Description).TextColor(kit.TokensOf(c).MutedForeground)
		}
		if len(filters) == 0 && len(p.Actions) == 0 {
			return
		}
		kit.Row(c).Gap(12).Wrap().AlignItems(kit.End).Children(func() {
			if len(filters) > 0 {
				kit.FilterBar(c, "Filters of "+p.Title, func() {
					for _, f := range filters {
						s.pageFilter(c, pg, f)
					}
				}).Shrink(1)
			}
			kit.Spacer(c)
			if len(p.Actions) > 0 {
				kit.Row(c).Gap(8).Wrap().AlignItems(kit.Center).Children(func() {
					for _, a := range p.Actions {
						if kit.Button(c, a.Label, kit.Outline).Clicked() {
							s.st.OpenPages.Action(pg.Ref, a)
						}
					}
				})
			}
		})
	})
}

// filterBlocks are the page filters a filter block shows in place, by
// param: the header leaves them out.
func filterBlocks(rows [][]view.Block) map[string]bool {
	out := map[string]bool{}
	var walk func(rows [][]view.Block)
	walk = func(rows [][]view.Block) {
		for _, row := range rows {
			for _, b := range row {
				if fb, ok := b.Spec.(*view.FilterBlock); ok {
					out[fb.Filter] = true
				}
				walk(b.Rows)
			}
		}
	}
	walk(rows)
	return out
}

// rows lays the rows out on the grid, each block at its place: prefix
// and its row and column, as viewrun.Places names them.
func (s *Screen) rows(c *kit.Context, pg *state.OpenPage, rows [][]view.Block, prefix string) {
	kit.GridRows(c, func() {
		for i, row := range rows {
			spans := make([]int, len(row))
			for j, b := range row {
				spans[j] = b.Span
			}
			kit.GridRow(c, spans, func(j int) {
				s.block(c, pg, row[j], fmt.Sprintf("%s%d.%d", prefix, i, j))
			})
		}
	})
}

// block draws one block by its type's component.
func (s *Screen) block(c *kit.Context, pg *state.OpenPage, b view.Block, place string) {
	comp, _ := s.reg.Component(view.PageBlock, b.Type).(Component)
	if comp == nil {
		kit.Alert(c, kit.Amber, "Can't show this block", fmt.Sprintf("No component draws %s blocks.", b.Type))
		return
	}
	comp(Block{C: c, Screen: s, Page: pg, Spec: b, Place: place})
}

// dialogs are the page's form dialog and its question.
func (s *Screen) dialogs(c *kit.Context, pg *state.OpenPage) {
	if f := pg.Dialog; f != nil {
		open := true
		title := f.Form.Title
		if title == "" {
			title = f.View
		}
		kit.Dialog(c, &open, title, func() {
			s.form(c, pg, f, blockKey{pg.Ref, pg.ID, ""}, title)
		})
		if !open {
			s.st.OpenPages.CloseDialog(pg.Ref)
		}
	}
	if a := pg.Ask; a != nil {
		open := true
		yes := a.Yes
		if yes == "" {
			yes = "Yes"
		}
		switch kit.AlertDialog(c, &open, a.Title, a.Text, "Cancel", yes) {
		case 1:
			s.st.OpenPages.Answer(pg.Ref, true)
		case 0, kit.AlertDismissed:
			s.st.OpenPages.Answer(pg.Ref, false)
		default:
			if !open {
				s.st.OpenPages.Answer(pg.Ref, false)
			}
		}
	}
}

// own opens the jenab:// links of a text block, as the chat's.
func (s *Screen) own(url string) bool {
	if !state.IsLink(url) {
		return false
	}
	s.st.OpenLink(url, nil)
	return true
}

// pageFilter is a page filter's control, binding the value the user gave
// it, or else the one the run bound.
func (s *Screen) pageFilter(c *kit.Context, pg *state.OpenPage, f view.Filter) {
	bound := boundFilter(pg.Bound, f)
	v, given := pg.Values[f.Param]
	if !given {
		v = bound.Value
	}
	if field := filterControl(c, bound, &v); field.Changed {
		s.st.OpenPages.SetFilter(pg.Ref, f.Param, v)
	}
}

// boundFilter is the filter f as the last run bound it, or f itself until
// the run answers.
func boundFilter(bound []viewrun.Filter, f view.Filter) viewrun.Filter {
	for _, b := range bound {
		if b.Param == f.Param {
			return b
		}
	}
	out := viewrun.Filter{Param: f.Param, Control: f.Control, Label: f.Label, Required: f.Required}
	if f.Options != nil {
		out.Options = f.Options.List
	}
	return out
}

// filterControl is the kit's filter for f, editing *v: a select's value
// as its option's text, as the kit binds it.
func filterControl(c *kit.Context, f viewrun.Filter, v *any) kit.FilterField {
	label := f.Label
	if label == "" {
		label = f.Param
	}
	spec := kit.FilterSpec{Label: label, Control: kit.FilterControl(f.Control), Required: f.Required}
	for _, o := range f.Options {
		spec.Options = append(spec.Options, optionText(o))
	}
	if f.Control == "select" && *v != nil {
		*v = optionText(*v)
	}
	return kit.Filter(c, spec, v)
}

// optionText is a select's option as text, as viewrun writes it.
func optionText(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	}
	return fmt.Sprint(v)
}
