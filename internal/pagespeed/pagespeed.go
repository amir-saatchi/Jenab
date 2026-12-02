// Package pagespeed is the fixture of the page-speed benchmark (P3-12,
// N-03, N-04, N-05): a page of six blocks over 10,000 rows, with a page
// filter. cmd/jenab-bench -page measures it in the app's window, and
// internal/native/pages's TestPageSpeed keeps a looser limit in CI.
package pagespeed

import (
	"context"
	"database/sql"
	_ "embed"

	"github.com/amir-saatchi/jenab/internal/limit"
	"github.com/amir-saatchi/jenab/internal/store"
)

// SQL makes the tables, their 10,000 readings, the five views and the
// page.
//
//go:embed speed.sql
var SQL string

// The page and its places (viewrun.Places).
const (
	Page = "speed"
	// Rows is how many readings the table and the line chart show with
	// the filter at From.
	Rows = 10000
	// PageSize is the table's rows a page, SPEC 5.3's most.
	PageSize = 500

	TablePlace = "0.0"
	StatPlace  = "1.0"
	LinePlace  = "1.1"
	BarPlace   = "2.0"
	FormPlace  = "2.1"

	// Param is the page filter's parameter; From its value that shows
	// every row, and Later a change that shows fewer, LaterRows.
	Param     = "from_date"
	From      = "2026-01-01"
	Later     = "2026-03-01"
	LaterRows = 8584
)

// Filters is the page's filters as the page opens, as open_page gives
// them (a JSON object).
const Filters = `{"` + Param + `":"` + From + `"}`

// Blocks are the page's data blocks by place, with their types.
var Blocks = map[string]string{TablePlace: "table", StatPlace: "stat", LinePlace: "chart", BarPlace: "chart", FormPlace: "form"}

// Fill writes the fixture into a new project's database.
func Fill(ctx context.Context, db *store.DB) error {
	_, err := store.Do(ctx, db, limit.Interactive, func(tx *sql.Tx) (sql.Result, error) {
		return tx.ExecContext(ctx, SQL)
	})
	return err
}
