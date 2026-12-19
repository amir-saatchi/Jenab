package view

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/amir-saatchi/jenab/internal/sqlguard"
	"github.com/amir-saatchi/jenab/internal/store"
)

// What saved configs use, for the project card (SPEC 3.2) and
// delete_config (8.1, P3-03): the views a page shows, the forms and pages
// buttons and actions open, the pipelines they run, and the tables a view
// or a pipeline reads or writes.

// Uses is what one saved config refers to. Each list has a name once, in
// the order it first comes.
type Uses struct {
	Views     []string // a page's view blocks, in cards too
	Forms     []string // open_form targets: a page's actions and buttons, a table's row actions
	Pages     []string // open_page targets: a page's actions and buttons
	Pipelines []string // run_pipeline targets: actions, buttons and a form's submit
	Tables    []string // a view's or a pipeline's tables: in queries, rows_from, a form's submit and db.* steps, as the project names them
}

// UsesOf reads what c uses. tables are the project's tables: a query's
// names are matched against them, without case, so a column or an alias
// with a table's name counts too, which the card can bear. A config that
// doesn't parse uses nothing.
func UsesOf(reg *Registry, c store.Config, tables []string) Uses {
	if reg == nil {
		reg = Default
	}
	var u Uses
	switch c.Kind {
	case store.KindPage:
		p, err := ParsePage(reg, []byte(c.YAML))
		if p == nil && err != nil {
			return u
		}
		for _, a := range p.Actions {
			u.action(a.OpenForm, a.OpenPage)
			u.run(a.RunPipeline)
		}
		u.rows(p.Rows)
		return u
	case store.KindPipeline:
		p, _ := ParsePipeline([]byte(c.YAML))
		if p == nil {
			return u
		}
		t := tableNames(tables)
		for _, s := range p.Steps {
			if !strings.HasPrefix(s.Use, "db.") {
				continue
			}
			if name, ok := s.With["table"].(string); ok && !hasExpr(name) {
				u.table(t, name)
			}
			if q, ok := s.With["sql"].(string); ok && !hasExpr(q) {
				u.query(t, q)
			}
			if w, ok := s.With["where"].(string); ok && !hasExpr(w) {
				u.query(t, "SELECT 1 WHERE "+w)
			}
		}
		return u
	}
	v, _ := ParseView(reg, []byte(c.YAML))
	if v == nil {
		return u
	}
	t := tableNames(tables)
	u.query(t, v.Query)
	u.filters(t, v.Filters)
	for _, a := range v.Actions {
		u.run(a.RunPipeline)
	}
	switch s := v.Spec.(type) {
	case *Table:
		if s.RowsFrom != nil {
			u.table(t, s.RowsFrom.Table)
		}
		for _, a := range s.RowActions {
			u.action(a.OpenForm, "")
		}
	case *Form:
		u.table(t, s.Submit.Table)
		u.run(s.Submit.Pipeline)
		u.query(t, s.Load)
		for _, f := range s.Fields {
			if f.Options != nil {
				u.query(t, f.Options.Query)
			}
		}
	}
	return u
}

// tableNames maps the lower-case name of each table to its name.
func tableNames(tables []string) map[string]string {
	m := make(map[string]string, len(tables))
	for _, n := range tables {
		m[strings.ToLower(n)] = n
	}
	return m
}

func (u *Uses) rows(rows [][]Block) {
	for _, row := range rows {
		for _, b := range row {
			switch s := b.Spec.(type) {
			case *ViewBlock:
				add(&u.Views, store.NormConfigID(s.View))
			case *ButtonBlock:
				u.action(s.OpenForm, s.OpenPage)
				u.run(s.RunPipeline)
			}
			u.rows(b.Rows)
		}
	}
}

func (u *Uses) action(form, page string) {
	if form != "" {
		add(&u.Forms, store.NormConfigID(form))
	}
	if page != "" {
		add(&u.Pages, store.NormConfigID(page))
	}
}

func (u *Uses) run(pipeline string) {
	if pipeline != "" {
		add(&u.Pipelines, store.NormConfigID(pipeline))
	}
}

func (u *Uses) filters(t map[string]string, fs []Filter) {
	for _, f := range fs {
		if f.Options != nil {
			u.query(t, f.Options.Query)
		}
	}
}

func (u *Uses) query(t map[string]string, q string) {
	if q == "" {
		return
	}
	names, err := sqlguard.Names(q)
	if err != nil {
		return
	}
	for _, n := range names {
		u.table(t, n)
	}
}

func (u *Uses) table(t map[string]string, name string) {
	if n, ok := t[strings.ToLower(name)]; ok {
		add(&u.Tables, n)
	}
}

func add(list *[]string, s string) {
	if s != "" && !slices.Contains(*list, s) {
		*list = append(*list, s)
	}
}

// Users are the saved configs that use one config: what delete_config
// names when it refuses (P3-03).
type Users struct {
	Pages []string // pages that show the view, open the form or page, or run the pipeline
	Views []string // table views whose row actions open the form; views and forms that run the pipeline
}

// Any reports whether something uses the config.
func (u Users) Any() bool { return len(u.Pages) > 0 || len(u.Views) > 0 }

// UsersOf finds the configs among all that use the config of kind and id:
// a page that shows a view or opens it as a form, a table view whose row
// action opens it as a form, for a page, a page that opens it, and for a
// pipeline, the views, forms and pages that run it. The config itself is
// left out, as is any deleted one.
func UsersOf(reg *Registry, all []store.Config, kind store.ConfigKind, id string) Users {
	id = store.NormConfigID(id)
	var out Users
	for _, c := range all {
		if !c.Live() || c.Kind == kind && c.ID == id {
			continue
		}
		u := UsesOf(reg, c, nil)
		var uses bool
		switch kind {
		case store.KindView:
			uses = slices.Contains(u.Forms, id) || slices.Contains(u.Views, id)
		case store.KindPage:
			uses = slices.Contains(u.Pages, id)
		case store.KindPipeline:
			uses = slices.Contains(u.Pipelines, id)
		}
		if !uses {
			continue
		}
		if c.Kind == store.KindPage {
			add(&out.Pages, c.ID)
		} else {
			add(&out.Views, c.ID)
		}
	}
	return out
}

// CardRefs is the store's RefsFunc for the project card (SPEC 3.2): a
// page's views, a view's tables, forms aside from views by type, and a
// pipeline's tables and trigger.
func CardRefs(c store.Config, tables []string) store.ConfigRefs {
	u := UsesOf(Default, c, tables)
	r := store.ConfigRefs{Views: u.Views, Tables: u.Tables}
	if c.Kind == store.KindPipeline {
		if p, _ := ParsePipeline([]byte(c.YAML)); p != nil {
			r.Trigger = TriggerText(p.Trigger)
		}
	}
	return r
}

// Card builds db's project card as of at, with what each saved view, page
// and pipeline uses, and the views and pipelines that no longer pass
// validation marked broken (P3-04). A failure of that check leaves the
// marks out, as the card is best effort.
func Card(ctx context.Context, db *store.ProjectDB, at time.Time) (string, error) {
	e, err := broken(ctx, db)
	if err != nil && ctx.Err() != nil {
		return "", err
	}
	return db.CardWith(ctx, at, func(c store.Config, tables []string) store.ConfigRefs {
		r := CardRefs(c, tables)
		switch c.Kind {
		case store.KindView:
			r.Broken = e.views[c.ID]
		case store.KindPipeline:
			r.Broken = e.pipelines[c.ID]
		}
		return r
	})
}

// MissingRefs checks what c refers to against all, the live configs: the
// views a page shows, the forms it and a table's row actions open, the
// pages it opens and the pipelines it runs. It gives an issue for each
// one that isn't there, worded as validation words it (step 3), for a
// save whose targets went after it was validated (P3-03). A page may open
// itself.
func MissingRefs(reg *Registry, c store.Config, all []store.Config) []string {
	find := func(kind store.ConfigKind, id string) *store.Config {
		for i := range all {
			if all[i].Live() && all[i].Kind == kind && all[i].ID == id {
				return &all[i]
			}
		}
		return nil
	}
	ids := func(kind store.ConfigKind) []string {
		var out []string
		for _, s := range all {
			if s.Live() && s.Kind == kind {
				out = append(out, s.ID)
			}
		}
		return out
	}
	missing := func(kind store.ConfigKind, id, what string) string {
		msg := fmt.Sprintf("no %s %s", what, id)
		var other *store.Config
		for _, k := range store.ConfigKinds {
			if k != kind && other == nil {
				other = find(k, id)
			}
		}
		if other != nil {
			msg += fmt.Sprintf("; %s is a %s", other.ID, other.Kind)
		} else {
			msg += suggest(id, ids(kind))
		}
		switch kind {
		case store.KindView:
			msg += "; save the view first"
		case store.KindPipeline:
			msg += "; save the pipeline first"
		}
		return msg
	}
	u := UsesOf(reg, c, nil)
	var out []string
	for _, v := range u.Views {
		if find(store.KindView, v) == nil {
			out = append(out, missing(store.KindView, v, "view"))
		}
	}
	for _, f := range u.Forms {
		switch s := find(store.KindView, f); {
		case s == nil:
			out = append(out, missing(store.KindView, f, "form"))
		case s.Type != "form":
			out = append(out, fmt.Sprintf("%s is a %s view, not a form", s.ID, s.Type))
		}
	}
	for _, p := range u.Pages {
		if (c.Kind != store.KindPage || p != store.NormConfigID(c.ID)) && find(store.KindPage, p) == nil {
			out = append(out, missing(store.KindPage, p, "page"))
		}
	}
	for _, p := range u.Pipelines {
		if find(store.KindPipeline, p) == nil {
			out = append(out, missing(store.KindPipeline, p, "pipeline"))
		}
	}
	return out
}
