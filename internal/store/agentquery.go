package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/amir-saatchi/jenab/internal/sqlguard"
	"github.com/amir-saatchi/jenab/internal/sqlworker"
)

// Agent queries (SPEC 2.2): read-only SQL that agents write, through the
// three layers of sqlguard, in a worker process (sqlworker).

// agentTimeout bounds query and db.query; views will pass 2 s (2.2).
const agentTimeout = 10 * time.Second

// Rows is the result of a guarded query.
type Rows struct {
	Columns []string
	// Values are at most max rows, as the driver gives them: int64,
	// float64, string, []byte or nil. Text is as stored, also in a column
	// declared DATE, DATETIME or TIMESTAMP.
	Values [][]any
	Total  int  // the query's rows in all; when Capped, it has more
	Cut    bool // Values stops before the last row
	Capped bool // counting stopped at sqlworker.CountCap rows
	Full   bool // Values stops early because its rows reached 8 MiB
}

// AgentQuery runs an agent's query through the three guard layers and
// returns at most max rows (at least 1), how many rows the query has, and
// whether the rows were cut. The query gets 10 s, and its worker is killed
// when they run out or when it reaches its memory cap. A layer that
// refuses it returns a *sqlguard.RejectError; SQLite's own errors (no such
// column) come back with their text.
func (p *ProjectDB) AgentQuery(ctx context.Context, q string, args []any, max int) (Rows, error) {
	return p.guardedQuery(ctx, q, args, max, agentTimeout)
}

// viewTimeout bounds a view's query (SPEC 5.7), and the check of one
// before it is saved.
const viewTimeout = 2 * time.Second

// ViewTimeout is a view's query's deadline (SPEC 5.7), not counting the
// time a worker takes to start.
const ViewTimeout = viewTimeout

// ViewQuery runs a view's query as AgentQuery does, with a view's 2 s
// (SPEC 5.7): on the worker's read-only connection, so it never waits for
// the writer. A query that runs out of time returns an error that
// matches context.DeadlineExceeded while ctx itself is still live.
func (p *ProjectDB) ViewQuery(ctx context.Context, q string, args []any, max int) (Rows, error) {
	return p.guardedRequest(ctx, sqlworker.Request{Query: q, Args: args, Max: max, Timeout: viewTimeout, TimeoutOnSlot: true})
}

// QueryColumn is a result column of a query, and the table column its
// values come straight from: Table and Column are "" for an expression, a
// constant, or a column SQLite can't trace to one table column.
type QueryColumn struct {
	Name, Table, Column string
}

// QueryColumns is the SQL check of SPEC 10 (step 5) for a view's query: the
// text check here, then in a worker the text check again, the prepare and
// EXPLAIN check with NULL bound to every parameter, and the result columns
// of the prepared query. The query is not run. Refusals are
// *sqlguard.RejectError, and SQLite's own errors (no such column) come back
// with their text.
func (p *ProjectDB) QueryColumns(ctx context.Context, q string) ([]QueryColumn, error) {
	if err := sqlguard.Check(q); err != nil {
		return nil, err
	}
	r, err := p.workers.Query(ctx, sqlworker.Request{Query: q, Prepare: true, Timeout: viewTimeout})
	switch {
	case errors.Is(err, sqlworker.ErrClosed):
		return nil, ErrClosed
	case errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil:
		return nil, fmt.Errorf("preparing the query took longer than %v and was stopped: %w", viewTimeout, err)
	case err != nil:
		return nil, err
	}
	out := make([]QueryColumn, len(r.Columns))
	for i, name := range r.Columns {
		out[i].Name = name
		if i < len(r.Sources) {
			out[i].Table, out[i].Column = r.Sources[i].Table, r.Sources[i].Column
		}
	}
	return out, nil
}

// guardedQuery is AgentQuery with the caller's deadline d: 10 s for query
// and db.query, 2 s for views (2.2; ViewQuery counts it from when a
// worker takes the query), not counting the time a worker takes
// to start. Layer 1 runs here first, so a query it refuses costs no
// worker; the worker runs all three layers again.
func (p *ProjectDB) guardedQuery(ctx context.Context, q string, args []any, n int, d time.Duration) (Rows, error) {
	return p.guardedRequest(ctx, sqlworker.Request{Query: q, Args: args, Max: n, Timeout: d})
}

// guardedRequest is guardedQuery for a request of any kind.
func (p *ProjectDB) guardedRequest(ctx context.Context, req sqlworker.Request) (Rows, error) {
	if err := sqlguard.Check(req.Query); err != nil {
		return Rows{}, err
	}
	req.Max = max(req.Max, 1)
	d := req.Timeout
	reads := readsOf(ctx)
	req.Origin = reads != nil // only what asks pays for the lookup
	r, err := p.workers.Query(ctx, req)
	if r.Outside {
		reads.NoteOutside()
	}
	switch {
	case errors.Is(err, sqlworker.ErrClosed):
		return Rows{}, ErrClosed
	case errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil:
		return Rows{}, fmt.Errorf("the query ran longer than %v and was stopped: %w", d, err)
	case err != nil:
		return Rows{}, err
	}
	return Rows{Columns: r.Columns, Values: r.Values, Total: r.Total, Cut: r.Cut, Capped: r.Capped, Full: r.Full}, nil
}

// PrepareWrite prepares q, an INSERT, UPDATE or DELETE a pipeline step
// will run, without running it, on a reader in a read transaction: SQLite
// checks its names and syntax (P4-02). The caller builds q; only its
// condition comes from the config, and that passed the SQL check as a
// SELECT's.
func (p *ProjectDB) PrepareWrite(ctx context.Context, q string) error {
	_, err := readTx(ctx, p.DB, func(tx *sql.Tx) (struct{}, error) {
		stmt, err := tx.PrepareContext(ctx, q)
		if err != nil {
			return struct{}{}, err
		}
		return struct{}{}, stmt.Close()
	})
	return err
}
