package store

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

// The origin columns say which pipeline run wrote a row and when it fetched
// it. A run fills them in every table that has them (SPEC 6.6); a form, a
// row action, the insert tool and a migration's insert_rows never do.
const (
	RunIDColumn     = "_run_id"
	FetchedAtColumn = "_fetched_at"
)

// OriginColumns are the origin columns, in the order they are told.
var OriginColumns = []string{RunIDColumn, FetchedAtColumn}

// IsOriginColumn reports whether name is an origin column, case ignored.
func IsOriginColumn(name string) bool {
	return slices.ContainsFunc(OriginColumns, func(c string) bool { return strings.EqualFold(c, name) })
}

// CheckHandRows is CheckRows for rows that no pipeline run wrote, such as
// the insert tool's: it leaves t's origin columns out of them first, so they
// can't look fetched. The note says which had a value, "" for none, and an
// error that comes from leaving them out says so. The given rows stay as
// they are.
func (t *Table) CheckHandRows(rows []map[string]any) (out []Row, note string, errs []FieldError) {
	kept := make([]map[string]any, len(rows))
	emptied := map[int]string{} // by index, what a row had that has nothing else
	given := map[string]bool{}
	for i, r := range rows {
		kept[i] = maps.Clone(r)
		var had []string
		for _, o := range OriginColumns {
			if _, ok := t.Column(o); !ok {
				continue
			}
			n := len(kept[i])
			maps.DeleteFunc(kept[i], func(k string, _ any) bool { return strings.EqualFold(k, o) })
			if len(kept[i]) < n {
				had = append(had, o)
				given[o] = true
			}
		}
		if len(kept[i]) == 0 && len(had) > 0 {
			emptied[i] = strings.Join(had, " and ")
		}
	}
	out, errs = t.CheckRows(kept)
	for i, e := range errs {
		_, there := t.Column(e.Column)
		switch {
		case there && IsOriginColumn(e.Column): // the row's own value, if any, is gone
			errs[i].Msg = "only a pipeline run fills this column, and it can't be empty here, so only a run can add rows to this table"
		case emptied[e.Row] != "":
			errs[i].Msg = fmt.Sprintf("the row has only %s, which only a pipeline run fills", emptied[e.Row])
		}
	}
	var left []string
	for _, o := range OriginColumns {
		if given[o] {
			left = append(left, o)
		}
	}
	switch len(left) {
	case 0:
	case 1:
		note = left[0] + " was left out: only a pipeline run fills it."
	default:
		note = strings.Join(left, " and ") + " were left out: only a pipeline run fills them."
	}
	return out, note, errs
}
