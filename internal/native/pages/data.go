package pages

import (
	"github.com/amir-saatchi/jenab/internal/native/kit"
	"github.com/amir-saatchi/jenab/internal/native/state"
	"github.com/amir-saatchi/jenab/internal/viewrun"
	"github.com/amir-saatchi/jenab/internal/viewwrite"
)

// The data blocks: a view's answer (viewrun) mapped onto the kit's
// blocks, and what the user does with them sent to the store.

// tableView is what the screen keeps for a table block: the kit's state,
// the answer it was set from, and the row actions' writes it cleared the
// rows chosen for.
type tableView struct {
	state   kit.TableState
	answer  *viewrun.Block
	cleared int
}

func tableBlock(b Block) {
	c, s, d := b.C, b.Screen, b.Data
	t := d.Block.Table
	if t == nil {
		kit.BlockBody(c, d.Block.Title, kit.BlockState{Error: "This table has no rows to show."}, nil)
		return
	}
	key := blockKey{b.Page.Ref, b.Page.ID, b.Place}
	tv := s.tables[key]
	if tv == nil {
		tv = &tableView{cleared: d.Cleared}
		s.tables[key] = tv
	}
	// A new answer sets the sort and the page the rows are in; until it
	// comes, the user's choice stays shown.
	if tv.answer != d.Block {
		tv.answer = d.Block
		tv.state.Sort = kit.TableSort{Field: t.Sort.Field, Descending: t.Sort.Desc}
		tv.state.Page = t.Page
	}
	if tv.cleared != d.Cleared {
		tv.cleared = d.Cleared
		tv.state.ClearChosen()
	}
	spec := kit.TableSpec{Label: cmpOr(d.Block.Title, d.View), Rows: t.Rows, Total: t.Total, PageSize: t.PageSize,
		State: kit.BlockState{Notice: d.Block.Notice}, MaxHeight: TableHeight(s.view)}
	for _, col := range t.Columns {
		spec.Columns = append(spec.Columns, kit.BlockColumn{Field: col.Field, Label: col.Label,
			Format: kit.CellFormat(col.Format), Options: formatOptions(col.Options), Align: align(col.Align)})
	}
	for _, a := range t.Actions {
		spec.Actions = append(spec.Actions, kit.RowAction{Label: a.Label, Bulk: a.Bulk, Destructive: a.Delete})
	}
	p := b.Page.Ref.Project
	spec.OpenFile = func(key string) { s.st.OpenFile(p, b.Page.Ref.Chat, key) }
	spec.Thumbnail = func(key string) ([]byte, bool) {
		v := s.st.Files.View(p, key, s.st.Shell.Rev[p])
		return v.Data, v.Loaded && v.Data != nil
	}
	res := kit.TableBlock(c, &tv.state, spec)
	if res.Sorted || res.Paged {
		var sort *viewrun.Sort
		if tv.state.Sort.Field != "" {
			sort = &viewrun.Sort{Field: tv.state.Sort.Field, Desc: tv.state.Sort.Descending}
		}
		s.st.OpenPages.SetTable(b.Page.Ref, b.Place, viewrun.TableRequest{Sort: sort, Page: tv.state.Page})
	}
	if res.Action >= 0 {
		var keys []any
		for _, i := range res.Rows {
			if i >= 0 && i < len(t.Keys) {
				keys = append(keys, t.Keys[i])
			}
		}
		s.st.OpenPages.RowAction(b.Page.Ref, b.Place, res.Action, keys)
	}
}

func formatOptions(o viewrun.FormatOptions) kit.FormatOptions {
	out := kit.FormatOptions{Currency: o.Currency, Decimals: o.Decimals}
	if len(o.Tones) > 0 {
		out.Tones = make(map[string]kit.Tone, len(o.Tones))
		for k, t := range o.Tones {
			out.Tones[k] = kit.Tone(t)
		}
	}
	return out
}

func align(a string) kit.Align {
	switch a {
	case "center":
		return kit.Center
	case "end":
		return kit.End
	case "start":
		return kit.Start
	}
	return 0
}

// chartView is a chart block's data as the kit takes it, made again for
// each new answer.
type chartView struct {
	answer *viewrun.Block
	data   *kit.ChartData
}

func chartBlock(b Block) {
	c, s, d := b.C, b.Screen, b.Data
	key := blockKey{b.Page.Ref, b.Page.ID, b.Place}
	cv := s.charts[key]
	if cv == nil || cv.answer != d.Block {
		cv = &chartView{answer: d.Block, data: chartData(c, d.Block.Chart)}
		s.charts[key] = cv
	}
	kit.ChartBlock(c, cmpOr(d.Block.Title, d.View), cv.data, kit.BlockState{Notice: d.Block.Notice})
}

// chartData maps a chart's answer onto the kit's ChartData; nil for none,
// which the kit shows as empty. An axis's format is the view's, written
// with FormatValue.
func chartData(c *kit.Context, ch *viewrun.Chart) *kit.ChartData {
	if ch == nil {
		return nil
	}
	out := &kit.ChartData{Type: kit.ChartType(ch.Type), Categories: ch.Categories, X: ch.X,
		XAxis: chartAxis(c, ch.XAxis), YAxis: chartAxis(c, ch.YAxis)}
	for _, sr := range ch.Series {
		out.Series = append(out.Series, kit.ChartSeries{Name: sr.Name, X: sr.X, Y: sr.Y})
	}
	return out
}

func chartAxis(c *kit.Context, a viewrun.Axis) kit.ChartAxis {
	out := kit.ChartAxis{Label: a.Label, Time: a.Time}
	if a.Format != "" && !a.Time {
		f := kit.CellFormat(a.Format)
		out.Format = func(v float64) string { return kit.FormatValue(c, v, f, kit.FormatOptions{}) }
	}
	return out
}

func statBlock(b Block) {
	d := b.Data
	st := d.Block.Stat
	spec := kit.StatSpec{Label: cmpOr(d.Block.Title, d.View), State: kit.BlockState{Notice: d.Block.Notice}}
	if st != nil {
		spec.Value, spec.Format, spec.Options = st.Value, kit.CellFormat(st.Format), formatOptions(st.Options)
		spec.Change, spec.ChangeFormat, spec.Caption = st.Change, kit.CellFormat(st.ChangeFormat), st.Caption
	}
	kit.StatBlock(b.C, spec)
}

// formView is a form's spec as the kit takes it, made again when the
// store fills the form anew (PageForm.Fill).
type formView struct {
	form *state.PageForm
	fill int
	spec *kit.FormSpec
}

func formBlock(b Block) {
	d := b.Data
	title := cmpOr(d.Block.Title, d.View)
	if d.Form == nil {
		kit.BlockBody(b.C, title, kit.BlockState{Loading: true}, nil)
		return
	}
	b.Screen.form(b.C, b.Page, d.Form, blockKey{b.Page.Ref, b.Page.ID, b.Place}, title)
}

// form is a form on the page, a block's or the dialog's (key.place "").
func (s *Screen) form(c *kit.Context, pg *state.OpenPage, f *state.PageForm, key blockKey, title string) {
	fv := s.forms[key]
	if fv == nil || fv.form != f || fv.fill != f.Fill {
		fv = &formView{form: f, fill: f.Fill, spec: s.formSpec(pg, f, key.place)}
		s.forms[key] = fv
	}
	st := kit.FormState{BlockState: kit.BlockState{Loading: f.Loading, Error: f.Err}, Missing: f.Missing,
		Busy: f.Busy, Errors: f.Errors, Problem: f.Problem}
	res := kit.FormBlock(c, title, fv.spec, st)
	if res.Submitted {
		values := make(map[string]viewwrite.Value, len(res.Values))
		for k, v := range res.Values {
			values[k] = viewwrite.Value(v)
		}
		s.st.OpenPages.Submit(pg.Ref, key.place, values)
	}
}

// formSpec maps a form onto the kit's FormSpec, filled with the form's
// values as the store has them.
func (s *Screen) formSpec(pg *state.OpenPage, f *state.PageForm, place string) *kit.FormSpec {
	spec := &kit.FormSpec{Values: map[string]kit.FormValue{}}
	if f.Form.Action == "update" {
		spec.Submit = "Save changes"
	}
	for _, fld := range f.Form.Fields {
		ff := kit.FormField{Name: fld.Field, Label: cmpOr(fld.Label, fld.Field), Control: kit.FormControl(fld.Control),
			Required: fld.Required, Description: fld.Problem}
		for _, o := range fld.Options {
			ff.Options = append(ff.Options, kit.PickerOption{Value: o.Text, Label: o.Text})
		}
		spec.Fields = append(spec.Fields, ff)
	}
	for k, v := range f.Values {
		spec.Values[k] = kit.FormValue(v)
	}
	ref := pg.Ref
	spec.Upload = func(field, path string, progress func(float64), done func(string, error)) {
		s.st.OpenPages.Upload(ref, place, field, path, progress, done)
	}
	if s.st.Actions != nil && s.st.Actions.PickFiles != nil {
		spec.Pick = func(field string, chosen func(string)) {
			s.st.Actions.Pick(func(paths []string) {
				if len(paths) > 0 {
					chosen(paths[0])
				}
			})
		}
	}
	return spec
}
