// Package sqlworker runs agent queries (SPEC 2.2) in worker processes that
// the OS caps and kills. Preparing a query can't be interrupted, one call
// of a function can run for seconds, and SQLite in modernc's build has no
// memory limit of its own, so a query is bounded from outside: at its
// deadline its worker is killed, and on Windows a Job Object caps the
// worker's memory. The app and its other connections never run agent SQL.
//
// A worker is the app's own executable started with Flag (IfWorker). It
// opens project.db read-only, runs all three layers of sqlguard again,
// and sends back at most ResultCap bytes of rows.
package sqlworker

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"strings"
	"time"

	"modernc.org/sqlite"

	"github.com/amir-saatchi/jenab/internal/sqlguard"
)

const (
	// CountCap is where counting a query's rows stops. Counting runs the
	// query a second time, inside the same statement, only when the rows
	// were cut; it skips the columns, so even 100,000 rows of a plain
	// table take milliseconds.
	CountCap = 100_000
	// ResultCap bounds the bytes of Values: the rows after it are left
	// out, as if max were lower.
	ResultCap = 8 << 20
)

// Request is one query: at most Max rows (at least 1) of Query with Args,
// which are values database/sql accepts, or sql.NamedArg.
type Request struct {
	Query string
	Args  []any
	Max   int
	// Prepare asks only for the query's result columns: the query goes
	// through all three layers, prepared with NULL bound to every
	// parameter, but it isn't run (SPEC 10's SQL check). The Result has
	// Columns and Sources, and no rows.
	Prepare bool
	// Timeout, if set, is the query's deadline, counted from Pool.Query
	// without the time a worker takes to start (Pool.Query).
	Timeout time.Duration
	// Origin asks whether the query reads rows from outside the project
	// (Result.Outside), which takes one more lookup. Views don't ask.
	Origin bool
	// TimeoutOnSlot counts Timeout from when the query gets a free
	// worker's slot, not from Pool.Query: the wait for one is bounded
	// only by the context. A view's 2 s is its own query's (SPEC 5.7),
	// not the blocks' ahead of it.
	TimeoutOnSlot bool
}

// Result is a query's rows.
type Result struct {
	Columns []string
	// Values are at most max rows, as the driver gives them: int64,
	// float64, string, []byte or nil. Text is as stored, also in a column
	// declared DATE, DATETIME or TIMESTAMP (sqlguard.Wrap).
	Values [][]any
	Total  int  // the query's rows in all; when Capped, it has more
	Cut    bool // Values stops before the last row
	Capped bool // counting stopped at CountCap rows
	Full   bool // Values stops early because its rows reached ResultCap
	// Sources, for a Prepare request, are the table columns that Columns
	// come straight from, one for each; "" for an expression.
	Sources []Source
	// Outside, for a request with Origin, reports that the query reads a
	// table with rows from outside the project (OutsideTable), such as a
	// web page's text. It is set with an error of SQLite's too, since one
	// can quote what the query read.
	Outside bool
}

// OutsideTable is the internal table of project.db that names the tables
// holding rows from outside the project, in its column table_name, which
// ignores case; the store keeps it (TASK-093). While OutsideCheck has a
// row, it isn't known for every table yet, so each counts as outside.
const (
	OutsideTable = "_jenab_outside"
	OutsideCheck = "_jenab_outside_check"
)

// Outside reports whether one of tables holds rows from outside the
// project, as q's file has it. Without tables, such as for SELECT 1, it is
// false; when it can't be told, such as in a file without OutsideTable, it
// is true.
func Outside(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, tables []string) bool {
	if len(tables) == 0 {
		return false
	}
	args := make([]any, len(tables))
	for i, t := range tables {
		args[i] = t
	}
	var out bool
	err := q.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM "+OutsideCheck+") OR EXISTS (SELECT 1 FROM "+OutsideTable+
		" WHERE table_name IN (?"+strings.Repeat(", ?", len(tables)-1)+"))", args...).Scan(&out)
	return err != nil || out
}

// Source is the table column a result column comes straight from.
type Source struct{ Table, Column string }

// Run runs req on c, a reader with sqlguard.Prepare and Restrict set, in
// one read transaction, so the table map, EXPLAIN and the query all see
// the same schema. A worker runs each query with it; it is exported for
// benchmarks that compare the worker with running in the app.
func Run(ctx context.Context, c *sql.Conn, g *sqlguard.Guard, req Request) (Result, error) {
	// Layer 1, before SQLite sees any of the text.
	probe, err := sqlguard.Probe(req.Query)
	if err != nil {
		return Result{}, err
	}
	// BEGIN can't be cut off by ctx: had it begun the transaction and still
	// returned ctx's error, the reader would stay inside it. BEGIN alone
	// doesn't touch the file.
	if _, err := c.ExecContext(context.WithoutCancel(ctx), "BEGIN"); err != nil {
		return Result{}, err
	}
	defer func() {
		// A reader must not stay inside a transaction: it would keep the
		// WAL from being reset (7.2).
		if _, err := c.ExecContext(context.WithoutCancel(ctx), "ROLLBACK"); err != nil {
			c.Raw(func(any) error { return driver.ErrBadConn })
		}
	}()
	tables, err := g.Explain(ctx, c, req.Query) // layer 2
	if err != nil {
		return Result{}, err
	}
	outside := req.Origin && Outside(ctx, c, tables)
	res, err := answer(ctx, c, probe, req)
	res.Outside = outside
	return res, err
}

// answer runs req, which passed layers 1 and 2, or only prepares it.
func answer(ctx context.Context, c *sql.Conn, probe string, req Request) (Result, error) {
	if req.Prepare {
		cols, err := sqlguard.Columns(c, req.Query)
		if err != nil {
			return Result{}, err
		}
		out := Result{Columns: make([]string, len(cols)), Sources: make([]Source, len(cols))}
		for i, col := range cols {
			out.Columns[i], out.Sources[i] = col.Name, Source{col.Table, col.Origin}
		}
		return out, nil
	}
	// The query's columns, for the statement that also counts the rows.
	cols, err := columns(ctx, c, probe, req.Args)
	if err != nil {
		return Result{}, err
	}
	stmt, err := sqlguard.Wrap(req.Query, cols, max(req.Max, 1), CountCap)
	if err != nil {
		return Result{}, err
	}
	rows, err := c.QueryContext(ctx, stmt, req.Args...)
	if err != nil {
		return Result{}, err
	}
	defer rows.Close()
	if cols, err = rows.Columns(); err != nil {
		return Result{}, err
	}
	last := len(cols) - 1 // Wrap's total
	out := Result{Columns: cols[:last]}
	size := 0
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return Result{}, err
		}
		total, _ := vals[last].(int64)
		out.Total = int(total)
		if size += rowSize(vals[:last]); size > ResultCap && len(out.Values) > 0 {
			out.Full = true
			break
		}
		out.Values = append(out.Values, vals[:last:last])
	}
	if err := rows.Err(); err != nil {
		return Result{}, err
	}
	if out.Total > CountCap {
		out.Total, out.Capped = CountCap, true
	}
	// The second count can come out lower for a query that uses random().
	out.Total = max(out.Total, len(out.Values))
	out.Cut = out.Total > len(out.Values)
	return out, nil
}

// columns runs Probe's statement, which returns no rows, for its column
// names.
func columns(ctx context.Context, c *sql.Conn, probe string, args []any) ([]string, error) {
	rows, err := c.QueryContext(ctx, probe, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	return cols, rows.Close()
}

// rowSize is about the bytes a row's values take, in memory and on the
// pipe.
func rowSize(vals []any) int {
	n := 0
	for _, v := range vals {
		switch v := v.(type) {
		case string:
			n += len(v)
		case []byte:
			n += len(v)
		}
		n += 16
	}
	return n
}

// errorCode is SQLite's result code for err, or 0.
func errorCode(err error) int {
	var se *sqlite.Error
	if errors.As(err, &se) {
		return se.Code()
	}
	return 0
}

// sqliteError is SQLITE_ERROR, the code of an error in the query itself.
const sqliteError = 1

// sqliteNoMem is SQLITE_NOMEM: an allocation failed, here at the
// worker's memory cap.
const sqliteNoMem = 7
