package store

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/sqlguard"
	"github.com/amir-saatchi/jenab/internal/sqlworker"
)

// Rows from outside the project (TASK-093). At the approval level Auto a
// new website is approved without asking only while the turn has read
// nothing from outside (SPEC 8.8). A pipeline, an MCP client or the agent
// itself can save such text in a table, where a later turn reads it back,
// so project.db keeps which tables have rows from outside:
//
//   - A write whose context has WithOutside marks the tables it writes, in
//     its own transaction. So does a migration that copies rows from a
//     marked table.
//   - A mark is for the table, not for a row, and it stays when the rows
//     go: only dropping the table removes it. It follows a rename.
//   - A read with WatchReads in its context records whether a marked table
//     was read.
//
// The mark isn't project state that undo puts back: an undo never drops a
// table, so the rows it brings back are in a table that still has its mark.
// A snapshot is the whole file, with the marks it had.

// outsideTables is project.db format step 12: the tables with rows from
// outside the project, with when and by what the first came, and the ones
// of an old project still to be checked (see outside_old.go). SQLite's
// table names ignore case, and so do both.
var outsideTables = execAll(
	`CREATE TABLE IF NOT EXISTS `+sqlworker.OutsideTable+` (
		table_name TEXT NOT NULL PRIMARY KEY COLLATE NOCASE,
		since      TEXT NOT NULL,
		source     TEXT NOT NULL
	) WITHOUT ROWID`,
	`CREATE TABLE IF NOT EXISTS `+sqlworker.OutsideCheck+` (
		table_name TEXT NOT NULL COLLATE NOCASE,
		source     TEXT NOT NULL,
		PRIMARY KEY (table_name, source)
	) WITHOUT ROWID`,
)

type outsideKey struct{}

// WithOutside returns a context whose writes bring values from outside the
// project: a web page, a feed, a file, an MCP client, or rows of a table
// that has such values. The tables they write are marked.
func WithOutside(ctx context.Context) context.Context {
	if Outside(ctx) {
		return ctx
	}
	return context.WithValue(ctx, outsideKey{}, true)
}

// Outside reports whether ctx has WithOutside.
func Outside(ctx context.Context) bool {
	on, _ := ctx.Value(outsideKey{}).(bool)
	return on
}

// Reads records whether what ran with its context read rows from outside
// the project.
type Reads struct {
	outside atomic.Bool
	parent  *Reads
}

type readsKey struct{}

// WatchReads returns a context whose reads are recorded: the agent's
// queries, what an insert says about the rows there, and errors that can
// quote a row. Reads recorded inside another WatchReads count for both, so
// what a subagent reads counts for the call that started it.
func WatchReads(ctx context.Context) (context.Context, *Reads) {
	r := &Reads{parent: readsOf(ctx)}
	return context.WithValue(ctx, readsKey{}, r), r
}

func readsOf(ctx context.Context) *Reads {
	r, _ := ctx.Value(readsKey{}).(*Reads)
	return r
}

// Outside reports whether a table with rows from outside was read.
func (r *Reads) Outside() bool { return r != nil && r.outside.Load() }

// NoteOutside records that something from outside the project was read,
// which the store can't see itself.
func (r *Reads) NoteOutside() {
	for ; r != nil; r = r.parent {
		r.outside.Store(true)
	}
}

// NoteOutside is Reads.NoteOutside for what ctx watches, if it does.
func NoteOutside(ctx context.Context) { readsOf(ctx).NoteOutside() }

// carryOutside is to with the marks of from: a migration runs with the
// writer's context, not its caller's.
func carryOutside(to, from context.Context) context.Context {
	if Outside(from) {
		to = WithOutside(to)
	}
	if r := readsOf(from); r != nil {
		to = context.WithValue(to, readsKey{}, r)
	}
	return to
}

// OutsideTables lists the marked tables, and pending whether an old
// project's check still has to run: until then every table counts as
// marked.
func (p *ProjectDB) OutsideTables(ctx context.Context) (tables []string, pending bool, err error) {
	type out struct {
		tables  []string
		pending bool
	}
	r, err := readTx(ctx, p.DB, func(tx *sql.Tx) (out, error) {
		var o out
		var err error
		if o.tables, err = queryTx(tx, "SELECT table_name FROM "+sqlworker.OutsideTable+" ORDER BY table_name", nil, scanString); err != nil {
			return o, err
		}
		return o, tx.QueryRow("SELECT EXISTS (SELECT 1 FROM " + sqlworker.OutsideCheck + ")").Scan(&o.pending)
	})
	return r.tables, r.pending, err
}

func scanString(r *sql.Rows) (string, error) {
	var s string
	return s, r.Scan(&s)
}

// QueryReadsOutside reports whether the query q reads a marked table,
// without running it. A query that is refused, or that SQLite can't
// prepare through a fault of its own, counts as one that does. An error
// says nothing about the query, such as a worker that didn't start or a
// locked file: the caller mustn't mark anything for it, as a mark stays.
// The wait for a free worker is bounded only by ctx.
func (p *ProjectDB) QueryReadsOutside(ctx context.Context, q string) (bool, error) {
	if sqlguard.Check(q) != nil {
		return true, nil
	}
	r, err := p.workers.Query(ctx, sqlworker.Request{Query: q, Prepare: true, Origin: true, Timeout: viewTimeout, TimeoutOnSlot: true})
	var refused *sqlguard.RejectError
	switch {
	case err == nil:
		return r.Outside, nil
	case errors.Is(err, sqlworker.ErrClosed):
		return false, ErrClosed
	case sqlworker.IsQueryFault(err), errors.As(err, &refused):
		return true, nil
	}
	return false, err
}

// NoteRead records, for a WatchReads in ctx, that rows of tables were
// read, if one of them is marked; without tables, if any table is.
func (p *ProjectDB) NoteRead(ctx context.Context, tables ...string) {
	r := readsOf(ctx)
	if r == nil || r.Outside() && (r.parent == nil || r.parent.Outside()) {
		return
	}
	ctx = context.WithoutCancel(ctx)
	out, err := readTx(ctx, p.DB, func(tx *sql.Tx) (bool, error) {
		if len(tables) > 0 {
			return sqlworker.Outside(ctx, tx, tables), nil
		}
		var any bool
		err := tx.QueryRow("SELECT EXISTS (SELECT 1 FROM " + sqlworker.OutsideCheck + ") OR EXISTS (SELECT 1 FROM " + sqlworker.OutsideTable + ")").Scan(&any)
		return any, err
	})
	if err != nil || out {
		r.NoteOutside()
	}
}

// markOutside marks tables, inside the write that brings the rows. A
// table's first mark stays.
func markOutside(tx *sql.Tx, src id.Source, tables ...string) error {
	for _, t := range tables {
		if _, err := tx.Exec("INSERT OR IGNORE INTO "+sqlworker.OutsideTable+" (table_name, since, source) VALUES (?, ?, ?)",
			t, formatTime(time.Now()), string(src)); err != nil {
			return err
		}
	}
	return nil
}

// markRows marks the agent tables that rows writes values in.
func markRows(tx *sql.Tx, src id.Source, rows []rowEntry) error {
	return markOutside(tx, src, entryTables(slices.DeleteFunc(slices.Clone(rows), func(r rowEntry) bool {
		return r.kind != rowInserted && r.kind != rowUpdated
	}))...)
}

// copyOutside gives the table to the marks of the tables from, whose rows
// were copied into it, and what is still to be checked of them.
func copyOutside(tx *sql.Tx, src id.Source, from []string, to string) error {
	if len(from) == 0 {
		return nil
	}
	in := "table_name IN (?" + strings.Repeat(", ?", len(from)-1) + ")"
	args := make([]any, len(from))
	for i, t := range from {
		args[i] = t
	}
	if _, err := tx.Exec("INSERT OR IGNORE INTO "+sqlworker.OutsideTable+" (table_name, since, source) SELECT ?, ?, ? FROM "+
		sqlworker.OutsideTable+" WHERE "+in+" LIMIT 1", append([]any{to, formatTime(time.Now()), string(src)}, args...)...); err != nil {
		return err
	}
	_, err := tx.Exec("INSERT OR IGNORE INTO "+sqlworker.OutsideCheck+" (table_name, source) SELECT ?, source FROM "+
		sqlworker.OutsideCheck+" WHERE "+in, append([]any{to}, args...)...)
	return err
}

// renameOutside moves a table's marks to its new name.
func renameOutside(tx *sql.Tx, from, to string) error {
	for _, t := range []string{sqlworker.OutsideTable, sqlworker.OutsideCheck} {
		if _, err := tx.Exec("UPDATE OR REPLACE "+t+" SET table_name = ? WHERE table_name = ?", to, from); err != nil {
			return err
		}
	}
	return nil
}

// dropOutside removes the marks of a table that is dropped, with its rows.
func dropOutside(tx *sql.Tx, table string) error {
	for _, t := range []string{sqlworker.OutsideTable, sqlworker.OutsideCheck} {
		if _, err := tx.Exec("DELETE FROM "+t+" WHERE table_name = ?", table); err != nil {
			return err
		}
	}
	return nil
}
