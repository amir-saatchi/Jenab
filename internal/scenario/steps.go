package scenario

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/amir-saatchi/jenab/internal/agent"
	"github.com/amir-saatchi/jenab/internal/app"
	"github.com/amir-saatchi/jenab/internal/store"
	"github.com/amir-saatchi/jenab/internal/uistate"
	"github.com/amir-saatchi/jenab/internal/viewrun"
	"github.com/amir-saatchi/jenab/internal/viewwrite"
)

// The steps a user takes on a page (P3-13): opening it, a form submit and
// a row action. They call the app's services as the page screen and the
// shell do (internal/native/state): ConfigService.List for the Pages
// tab, ChatService's layouts for the page docked next to the chat,
// ViewService.Page to run the page, FormService for the writes. The
// runner has no window, so nothing is drawn; what the services answer is
// what the screen would show.

// stepRecord is what a step message did, for the transcript and
// step_shows: its message's number, counted from 1, and its lines.
type stepRecord struct {
	Index int
	Kind  string
	Text  string
}

// relDate is a relative date as page steps take it: today, today-3d,
// today-2m, today-1y.
var relDate = regexp.MustCompile(`^today(?:-(\d+)([dmy]))?$`)

// filterValue is a page step's filter value as the page binds it: a
// relative date as the date it is at now, in ISO form, else the text as
// typed. The date is a local one, as the page's date control gives it;
// a set whose data has UTC dates (date('now') in SQLite) sees the two
// days differ near midnight, so a check on the rows it leaves takes a
// range, not an exact count.
func filterValue(v string, now time.Time) (any, error) {
	if !strings.HasPrefix(v, "today") {
		return v, nil
	}
	m := relDate.FindStringSubmatch(v)
	if m == nil {
		return nil, fmt.Errorf("%q is not a relative date as today, today-3d, today-2m or today-1y", v)
	}
	d := now
	if m[1] != "" {
		n, err := strconv.Atoi(m[1])
		if err != nil {
			return nil, err
		}
		switch m[2] {
		case "d":
			d = d.AddDate(0, 0, -n)
		case "m":
			d = d.AddDate(0, -n, 0)
		case "y":
			d = d.AddDate(-n, 0, 0)
		}
	}
	return d.Format(time.DateOnly), nil
}

// relativeDay is a date value as the days before now, such as today-7d,
// so a check can match it on any day; "" for a value that is no date.
func relativeDay(v any, now time.Time) string {
	s, ok := v.(string)
	if !ok {
		return ""
	}
	d, err := time.ParseInLocation(time.DateOnly, s, now.Location())
	if err != nil {
		return ""
	}
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	switch n := int(math.Round(today.Sub(d).Hours() / 24)); {
	case n == 0:
		return "today"
	case n > 0:
		return fmt.Sprintf("today-%dd", n)
	default:
		return fmt.Sprintf("today+%dd", -n)
	}
}

// readLayout returns the chat's layout (chats.ui_state) as the shell
// reads it, with internal/uistate: a layout that is missing or can't be
// read is an empty one, as the shell restores nothing from it.
func (r *run) readLayout(ctx context.Context) (uistate.Layout, error) {
	all, err := r.svc.Chat.Layouts(ctx, r.pid)
	if err != nil {
		return uistate.Layout{}, err
	}
	x, err := uistate.Decode(all[r.cid])
	if err != nil {
		return uistate.Layout{}, nil
	}
	return x, nil
}

// saveLayout saves the chat's layout with the time it was used, as the
// shell does after a change.
func (r *run) saveLayout(ctx context.Context, x uistate.Layout) error {
	x.Used = time.Now().UTC()
	js, err := x.Encode()
	if err != nil {
		return err
	}
	return r.svc.Chat.SaveLayout(ctx, r.pid, r.cid, js)
}

// openedPage is a page as a step found and ran it.
type openedPage struct {
	id      string
	from    string // "the chat's layout" or "the Pages tab"
	tab     []string
	gone    bool // the layout docks a page that is no longer saved
	filters []viewrun.Filter
	blocks  []viewrun.Block
	values  viewrun.Values
	layout  uistate.Layout
	// missing is a page the step names (its id) that the Pages tab
	// doesn't list.
	missing string
}

// findPage finds the page a step works on: the one the chat's layout
// docks, else the newest the Pages tab lists whose ID matches re (nil:
// any). A step that names a page (re) other than the one docked opens
// its page from the Pages tab, as the user does; one the tab doesn't
// list is missing. op.id is "" when there is no page.
func (r *run) findPage(ctx context.Context, re *regexp.Regexp) (*openedPage, error) {
	items, err := r.svc.Config.List(ctx, r.pid, store.KindPage)
	if err != nil {
		return nil, err
	}
	op := &openedPage{values: viewrun.Values{}}
	for _, it := range items {
		op.tab = append(op.tab, it.ID)
	}
	x, err := r.readLayout(ctx)
	if err != nil {
		return nil, err
	}
	op.layout = x
	if page, filters, ok := x.Page(); ok && (re == nil || re.MatchString(page)) {
		op.id, op.from = page, "the chat's layout"
		if len(filters) > 0 {
			if json.Unmarshal(filters, &op.values) != nil || op.values == nil {
				op.values = viewrun.Values{}
			}
		}
		op.gone = !slices.Contains(op.tab, page)
		return op, nil
	}
	var pick *app.ConfigItem
	for i, it := range items {
		if re != nil && !re.MatchString(it.ID) {
			continue
		}
		if pick == nil || it.UpdatedAt.After(pick.UpdatedAt) {
			pick = &items[i]
		}
	}
	if pick == nil {
		if re != nil {
			op.missing = re.String()
		}
		return op, nil
	}
	op.id, op.from = pick.ID, "the Pages tab"
	return op, nil
}

// runPage runs the page with its values, as the page screen does, and
// keeps what it answered.
func (r *run) runPage(ctx context.Context, op *openedPage) error {
	op.filters, op.blocks = nil, nil
	err := r.svc.Views.Page(ctx, r.pid, op.id, viewrun.PageRequest{Values: maps.Clone(op.values)}, func(a viewrun.Answer) {
		if a.Block != nil {
			op.blocks = append(op.blocks, *a.Block)
		} else {
			op.filters = a.Filters
		}
	})
	slices.SortFunc(op.blocks, func(a, b viewrun.Block) int { return cmp.Compare(a.Place, b.Place) })
	return err
}

// pageStep opens a page (PageStep) and records what it showed, with the
// provider requests made while it opened: model turns and model lists
// both count.
func (r *run) pageStep(ctx context.Context, ps *PageStep) (string, error) {
	before := r.calls()
	var b strings.Builder
	op, err := r.findPage(ctx, ps.re)
	if err != nil {
		return "", err
	}
	fmt.Fprintf(&b, "Pages tab: %s\n", listOrNone(op.tab))
	switch {
	case op.missing != "":
		fmt.Fprintf(&b, "Failed: the Pages tab lists no page whose id matches %s.\n", op.missing)
	case op.id == "":
		b.WriteString("No page to open.\n")
	case op.gone:
		// As the shell does: the chat opens full width, and its layout
		// drops the page.
		fmt.Fprintf(&b, "The chat's layout docks the page %s, which is gone: the chat opens full width.\n", op.id)
		x := op.layout
		x.Dock, x.ChatHidden = nil, false
		if err := r.saveLayout(ctx, x); err != nil {
			return "", err
		}
	default:
		fmt.Fprintf(&b, "Opened the page %s from %s.\n", op.id, op.from)
		if err := r.runPage(ctx, op); err != nil {
			fmt.Fprintf(&b, "The page failed: %s\n", oneLine(err.Error()))
			break
		}
		told := op.from == "the Pages tab"
		if len(ps.Filters) > 0 {
			for _, k := range slices.Sorted(maps.Keys(ps.Filters)) {
				v, _ := filterValue(ps.Filters[k], time.Now())
				param, ok := pageFilter(op.filters, k)
				if !ok {
					fmt.Fprintf(&b, "The page has no filter %s.\n", k)
					continue
				}
				op.values[param] = v
				fmt.Fprintf(&b, "Set the filter %s to %v.\n", param, v)
			}
			if err := r.runPage(ctx, op); err != nil {
				fmt.Fprintf(&b, "The page failed: %s\n", oneLine(err.Error()))
				break
			}
			told = true
		}
		if told {
			// The shell saves the dock with the values the page bound, and
			// tells the chat's agent.
			bound := map[string]any{}
			var pv []agent.PageFilter
			for _, f := range op.filters {
				bound[f.Param] = f.Value
				pv = append(pv, agent.PageFilter{Param: f.Param, Value: f.Value})
			}
			js, err := json.Marshal(bound)
			if err != nil {
				return "", err
			}
			x := op.layout
			x.DockPage(op.id, js)
			if err := r.saveLayout(ctx, x); err != nil {
				return "", err
			}
			if err := r.svc.Chat.PageOpened(ctx, r.pid, r.cid, agent.PageView{Page: op.id, Changed: len(ps.Filters) > 0, Filters: pv}); err != nil {
				return "", err
			}
		}
		b.WriteString(pageLines(op))
	}
	if l := r.o.Live(r.pid, r.cid); l.Running {
		b.WriteString("A turn ran.\n")
	}
	fmt.Fprintf(&b, "provider requests: %d\n", r.calls()-before)
	return b.String(), nil
}

// pageFilter finds the page's filter a step names, by its param or, as
// the user sees it, its label, ignoring case.
func pageFilter(fs []viewrun.Filter, name string) (string, bool) {
	for _, f := range fs {
		if f.Param == name {
			return f.Param, true
		}
	}
	for _, f := range fs {
		if strings.EqualFold(strings.TrimSpace(f.Label), strings.TrimSpace(name)) {
			return f.Param, true
		}
	}
	return "", false
}

// pageLines are the filters and blocks a page showed, one a line.
func pageLines(op *openedPage) string {
	var b strings.Builder
	for _, f := range op.filters {
		fmt.Fprintf(&b, "filter %s (%s) = %v", f.Param, f.Label, f.Value)
		if rel := relativeDay(f.Value, time.Now()); rel != "" {
			fmt.Fprintf(&b, " (%s)", rel)
		}
		if f.Error != "" {
			fmt.Fprintf(&b, " (%s)", oneLine(f.Error))
		}
		b.WriteString("\n")
	}
	failed := 0
	for _, bl := range op.blocks {
		fmt.Fprintf(&b, "block %s %s (%s): ", bl.Place, bl.View, bl.Type)
		switch {
		case bl.Error != "":
			failed++
			fmt.Fprintf(&b, "error: %s", oneLine(bl.Error))
			if len(bl.Issues) > 0 {
				fmt.Fprintf(&b, " [%s]", oneLine(strings.Join(bl.Issues, "; ")))
			}
		case bl.Table != nil:
			t := bl.Table
			fmt.Fprintf(&b, "%d rows of %d", len(t.Rows), t.Total)
			var cols []string
			for _, c := range t.Columns {
				cols = append(cols, c.Field)
			}
			fmt.Fprintf(&b, ", columns %s", strings.Join(cols, ", "))
			for _, a := range t.Actions {
				fmt.Fprintf(&b, ", row action %q", a.Label)
			}
		case bl.Chart != nil:
			n := 0
			for _, s := range bl.Chart.Series {
				n = max(n, len(s.Y))
			}
			fmt.Fprintf(&b, "%s chart, %d series, %d points", bl.Chart.Type, len(bl.Chart.Series), n)
		case bl.Stat != nil:
			fmt.Fprintf(&b, "%v", bl.Stat.Value)
		case bl.Type == "form":
			b.WriteString("a form")
		default:
			b.WriteString("no data")
		}
		if bl.Notice != "" {
			fmt.Fprintf(&b, " (notice: %s)", oneLine(bl.Notice))
		}
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "blocks: %d, failed: %d\n", len(op.blocks), failed)
	return b.String()
}

// openForWrite finds and runs the page a form or row step works on.
func (r *run) openForWrite(ctx context.Context, b *strings.Builder) (*openedPage, bool, error) {
	op, err := r.findPage(ctx, nil)
	if err != nil {
		return nil, false, err
	}
	if op.id == "" || op.gone {
		b.WriteString("No page is open.\n")
		return op, false, nil
	}
	if err := r.runPage(ctx, op); err != nil {
		fmt.Fprintf(b, "The page %s failed: %s\n", op.id, oneLine(err.Error()))
		return op, false, nil
	}
	return op, true, nil
}

// formStep fills and submits the page's insert form into the step's
// table, as the form block does.
func (r *run) formStep(ctx context.Context, fs *FormStep) (string, error) {
	var b strings.Builder
	op, ok, err := r.openForWrite(ctx, &b)
	if err != nil || !ok {
		return b.String(), err
	}
	var form *viewwrite.Form
	for _, bl := range op.blocks {
		if bl.Type != "form" || bl.Error != "" {
			continue
		}
		f, err := r.svc.Forms.Open(ctx, r.pid, bl.View, nil)
		if err != nil {
			fmt.Fprintf(&b, "The form %s doesn't open: %s\n", bl.View, oneLine(err.Error()))
			continue
		}
		if f.Action == "insert" && f.Table == fs.Table {
			form = &f
			break
		}
	}
	if form == nil {
		fmt.Fprintf(&b, "The page %s has no form that inserts into %s.\n", op.id, fs.Table)
		return b.String(), nil
	}
	values := maps.Clone(form.Values)
	if values == nil {
		values = map[string]viewwrite.Value{}
	}
	if missing := missingFields(form.Fields, fs.Values); len(missing) > 0 {
		fmt.Fprintf(&b, "Failed: the form %s has no field %s; its fields are %s.\n", form.View, strings.Join(missing, ", "), listOrNone(fieldNames(form.Fields)))
		return b.String(), nil
	}
	var typed []string
	for _, k := range slices.Sorted(maps.Keys(fs.Values)) {
		v := fs.Values[k]
		i := slices.IndexFunc(form.Fields, func(f viewwrite.Field) bool { return f.Field == k })
		val, err := fieldValue(form.Fields[i], v)
		if err != nil {
			return "", fmt.Errorf("form: %s: %w", k, err)
		}
		values[k] = val
		typed = append(typed, k+" = "+v)
	}
	fmt.Fprintf(&b, "Form %s on the page %s (insert into %s): %s\n", form.View, op.id, form.Table, strings.Join(typed, ", "))
	sub, err := r.svc.Forms.Submit(ctx, r.pid, form.View, nil, values)
	switch {
	case err != nil:
		fmt.Fprintf(&b, "Not saved: %s\n", oneLine(err.Error()))
	case !sub.OK():
		fmt.Fprintf(&b, "Not saved: %s\n", oneLine(formProblems(sub)))
	default:
		fmt.Fprintf(&b, "Saved: %s (change %s, source form:%s)\n", oneLine(sub.Notice), sub.Change, form.View)
	}
	return b.String(), nil
}

// missingFields are the fields of values, sorted, that the form doesn't
// have.
func missingFields(fields []viewwrite.Field, values map[string]string) []string {
	var out []string
	for _, k := range slices.Sorted(maps.Keys(values)) {
		if !slices.ContainsFunc(fields, func(f viewwrite.Field) bool { return f.Field == k }) {
			out = append(out, k)
		}
	}
	return out
}

func fieldNames(fields []viewwrite.Field) []string {
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		out = append(out, f.Field)
	}
	return out
}

// fieldValue is text typed into a form field as the field gives it.
func fieldValue(f viewwrite.Field, v string) (viewwrite.Value, error) {
	switch f.Control {
	case "checkbox":
		return viewwrite.Value{Checked: v == "true" || v == "yes"}, nil
	case "date":
		d, err := time.ParseInLocation(time.DateOnly, v, time.Local)
		if err != nil {
			return viewwrite.Value{}, fmt.Errorf("%q is not a date as YYYY-MM-DD", v)
		}
		return viewwrite.Value{Date: &d}, nil
	}
	return viewwrite.Value{Text: v}, nil
}

func formProblems(s viewwrite.Submitted) string {
	var out []string
	if s.Problem != "" {
		out = append(out, s.Problem)
	}
	for _, k := range slices.Sorted(maps.Keys(s.Errors)) {
		out = append(out, k+": "+s.Errors[k])
	}
	if s.Missing {
		out = append(out, "the row is no longer there")
	}
	return strings.Join(out, "; ")
}

// rowStep runs a row action of a table block of the page on the row the
// step names, confirming it when it asks, as the table block does.
func (r *run) rowStep(ctx context.Context, rs *RowStep) (string, error) {
	var b strings.Builder
	op, ok, err := r.openForWrite(ctx, &b)
	if err != nil || !ok {
		return b.String(), err
	}
	want := make([]string, 0, len(rs.Row))
	for _, k := range slices.Sorted(maps.Keys(rs.Row)) {
		want = append(want, k+" = "+rs.Row[k])
	}
	// lacking are the tables with the action that don't show a field the
	// step names, with what they lack.
	var lacking []string
	for _, bl := range op.blocks {
		t := bl.Table
		if t == nil || bl.Error != "" || len(t.Keys) == 0 {
			continue
		}
		action := slices.IndexFunc(t.Actions, func(a viewrun.RowAction) bool { return rs.re.MatchString(a.Label) })
		if action < 0 {
			continue
		}
		if missing := missingColumns(t.Columns, rs.Row); len(missing) > 0 {
			lacking = append(lacking, fmt.Sprintf("%s has no column %s (its columns are %s)", bl.View, strings.Join(missing, ", "), listOrNone(columnNames(t.Columns))))
			continue
		}
		row := -1
		for i, cells := range t.Rows {
			if rowMatches(t.Columns, cells, rs.Row) {
				row = i
				break
			}
		}
		if row < 0 {
			continue
		}
		label := t.Actions[action].Label
		fmt.Fprintf(&b, "Row action %q of %s on the page %s, on the row %s\n", label, bl.View, op.id, strings.Join(want, ", "))
		keys := []any{t.Keys[row]}
		a, err := r.svc.Forms.RowAction(ctx, r.pid, bl.View, action, keys, false)
		if err == nil && a.Confirm != "" {
			fmt.Fprintf(&b, "It asked %q; confirmed.\n", a.Confirm)
			a, err = r.svc.Forms.RowAction(ctx, r.pid, bl.View, action, keys, true)
		}
		switch {
		case err != nil:
			fmt.Fprintf(&b, "Not done: %s\n", oneLine(err.Error()))
		case a.Problem != "":
			fmt.Fprintf(&b, "Not done: %s\n", oneLine(a.Problem))
		case a.Change != "":
			fmt.Fprintf(&b, "Done: %s (%d rows in %s, change %s, source form:%s)\n", oneLine(a.Notice), a.Rows, a.Table, a.Change, bl.View)
		default:
			fmt.Fprintf(&b, "It wrote nothing (open_form %q, open_page %q).\n", a.OpenForm, a.OpenPage)
		}
		return b.String(), nil
	}
	if len(lacking) > 0 {
		fmt.Fprintf(&b, "Failed: no table with a row action matching %s shows the row %s: %s.\n", rs.re, strings.Join(want, ", "), strings.Join(lacking, "; "))
		return b.String(), nil
	}
	fmt.Fprintf(&b, "The page %s has no table with a row action matching %s on the row %s.\n", op.id, rs.re, strings.Join(want, ", "))
	return b.String(), nil
}

// missingColumns are the fields of want, sorted, that the table doesn't
// show as a column.
func missingColumns(cols []viewrun.Column, want map[string]string) []string {
	var out []string
	for _, k := range slices.Sorted(maps.Keys(want)) {
		if !slices.ContainsFunc(cols, func(c viewrun.Column) bool { return c.Field == k }) {
			out = append(out, k)
		}
	}
	return out
}

func columnNames(cols []viewrun.Column) []string {
	out := make([]string, 0, len(cols))
	for _, c := range cols {
		out = append(out, c.Field)
	}
	return out
}

// rowMatches reports whether the row's cells read as want, by field. A
// field the table doesn't show is no match: a step names the columns
// the user sees (missingColumns says which).
func rowMatches(cols []viewrun.Column, cells []any, want map[string]string) bool {
	for k, v := range want {
		i := slices.IndexFunc(cols, func(c viewrun.Column) bool { return c.Field == k })
		if i < 0 || i >= len(cells) || fmt.Sprint(cells[i]) != v {
			return false
		}
	}
	return true
}

func listOrNone(s []string) string {
	if len(s) == 0 {
		return "none"
	}
	return strings.Join(s, ", ")
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }
