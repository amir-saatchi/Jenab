package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/limit"
)

// changeTables is project.db format step 3: the change log (SPEC 2.5) and
// the column annotations that object references are checked with (4.5).
//   - _jenab_changes has one entry per write request. Its ID is a ULID, so
//     entries sort in the order they were made; the index on source finds a
//     turn's or a run's changes for undo (2.6).
//   - _jenab_change_rows is a rowid table: its rowid is the order the rows
//     were written in, even when the chunks of one request and other
//     requests take turns (see chunks).
var changeTables = execAll(
	`CREATE TABLE _jenab_changes (
		id     TEXT PRIMARY KEY,
		at     TEXT NOT NULL,
		source TEXT NOT NULL,
		target TEXT NOT NULL,
		op     TEXT NOT NULL,
		before TEXT,
		after  TEXT
	)`,
	`CREATE INDEX _jenab_changes_source ON _jenab_changes (source)`,
	`CREATE TABLE _jenab_change_rows (
		change_id  TEXT NOT NULL,
		table_name TEXT NOT NULL,
		row_key    TEXT NOT NULL,
		kind       TEXT NOT NULL,
		before     TEXT
	)`,
	`CREATE INDEX _jenab_change_rows_key ON _jenab_change_rows (table_name, row_key, change_id)`,
	`CREATE INDEX _jenab_change_rows_change ON _jenab_change_rows (change_id)`,
	`CREATE TABLE IF NOT EXISTS _jenab_columns (
		table_name  TEXT NOT NULL,
		column_name TEXT NOT NULL,
		kind        TEXT NOT NULL,
		PRIMARY KEY (table_name, column_name)
	) WITHOUT ROWID`,
)

// Row entry kinds (SPEC 2.5).
const (
	rowInserted = "i"
	rowUpdated  = "u"
	rowDeleted  = "d"
	// rowMigrated marks a table a migration changed: one entry per table,
	// with row_key '' and no before-image, in the migration's change (op
	// migrate). Its rowid places the migration among the row entries, so
	// an undo of an earlier change to the table sees it (undoRun.migrations).
	rowMigrated = "migrate"
	// rowMigratedKept marks a table a migration changed in a way that
	// leaves its rows as they were: added columns and indexes. An undo of
	// an earlier change to it doesn't stop there (logMigration).
	rowMigratedKept = "migrate_keep"
	// rowSkipped is an item of a reverted change that the undo left as it
	// is: skipped by the user, or already as the undo puts the rest. It
	// has no before-image and doesn't flip the item (undoChain).
	rowSkipped = "s"
	// rowFlipped is an item a partial undo (opUndoPart, a chunk of Revert
	// run) flipped without writing it, as it was already as the undo puts
	// it. It has no before-image; a partial undo flips only the items it
	// has entries for.
	rowFlipped = "f"
)

// skipEntries is project.db format step 5 (TASK-022): before it, an undo
// that skipped an item, or found it as it wanted it, wrote no entry for it
// and flipped it with the rest of its chain. It adds a rowSkipped entry
// for each item of a chain that an undo of the chain has no entry for, so
// those items read as left as they were, as undos write them now. A flip
// that found the item as it wanted it reads as left too; either way the
// item is as the change before put it.
var skipEntries = execAll(`WITH RECURSIVE chain(base, id, depth) AS (
		SELECT b.id, b.id, 0 FROM _jenab_changes b
			WHERE b.source NOT LIKE 'undo:%' AND b.target NOT LIKE 'memory:user/%'
				AND EXISTS (SELECT 1 FROM _jenab_changes u WHERE u.source = 'undo:' || b.id)
		UNION ALL
		SELECT chain.base, c.id, chain.depth + 1 FROM chain JOIN _jenab_changes c ON c.source = 'undo:' || chain.id),
	items(base, table_name, row_key, first) AS (
		SELECT chain.base, r.table_name, r.row_key, min(r.rowid) FROM chain JOIN _jenab_change_rows r ON r.change_id = chain.id
		WHERE r.kind NOT IN ('migrate', 'migrate_keep') GROUP BY chain.base, r.table_name, r.row_key)
	INSERT INTO _jenab_change_rows (change_id, table_name, row_key, kind)
	SELECT l.id, i.table_name, i.row_key, 's' FROM chain l JOIN items i ON i.base = l.base
	WHERE l.depth > 0 AND NOT EXISTS (SELECT 1 FROM _jenab_change_rows r
		WHERE r.table_name = i.table_name AND r.row_key = i.row_key AND r.change_id = l.id)
	ORDER BY l.id, i.first`)

// change is one entry of _jenab_changes.
type change struct {
	id     id.Change
	at     time.Time
	source id.Source
	target string // table:<name>, object:<key>, …
	op     string // insert, upsert, update, delete, save, move, …
	before sql.NullString
	after  sql.NullString
}

// rowEntry is one row a change touched. key is the primary key as a JSON
// array, or the target for objects; before is the row as a JSON object,
// NULL for an inserted row.
type rowEntry struct {
	table, key, kind string
	before           sql.NullString
	req              int // the request's row that wrote it, plus one; 0 for none (not stored)
}

func newChange(src id.Source, target, op string) change {
	return change{id: id.Change(id.New()), at: time.Now().UTC().Truncate(time.Millisecond), source: src, target: target, op: op}
}

func checkSource(src id.Source) error {
	if src.Kind() == "" {
		return fault("store: a write needs a source (SPEC 2.5)")
	}
	return nil
}

// writeChange writes c and its row entries inside the write's own
// transaction.
func writeChange(tx *sql.Tx, c change, rows []rowEntry) error {
	if _, err := tx.Exec(`INSERT INTO _jenab_changes (id, at, source, target, op, before, after) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		string(c.id), formatTime(c.at), string(c.source), c.target, c.op, c.before, c.after); err != nil {
		return err
	}
	return writeRowEntries(tx, c.id, rows)
}

// writeMigration writes a migration's change log entry inside the
// migration's own transaction, with its DDL: the change (op migrate,
// target table:<name> for one table, schema for more) and one rowMigrated
// marker per table it changes, so an undo of an earlier change to one of
// them sees the migration in commit order (undoRun.migrations). An undo
// never reverts it (SPEC 2.6).
func writeMigration(tx *sql.Tx, src id.Source, tables []string) (id.Change, error) {
	return logMigration(tx, src, tables, nil, "")
}

// logMigration is writeMigration with two kinds of tables: block, whose
// rows or names the migration changed, get a rowMigrated marker; kept,
// which only got columns or indexes, get a rowMigratedKept marker, which
// undo doesn't count, as an undo still puts their rows back as they were
// (the added columns keep their values, or take their defaults). after is
// the change's after, the steps; "" for none.
func logMigration(tx *sql.Tx, src id.Source, block, kept []string, after string) (id.Change, error) {
	return logMigrationAs(tx, id.Change(id.New()), src, block, kept, after)
}

// logMigrationAs is logMigration with the change's ID given, as the
// source migration:<id> of what the migration saved names it.
func logMigrationAs(tx *sql.Tx, cid id.Change, src id.Source, block, kept []string, after string) (id.Change, error) {
	if err := checkSource(src); err != nil {
		return "", err
	}
	tables := append(slices.Clone(block), kept...)
	if len(tables) == 0 {
		return "", fault("store: a migration names the tables it changes")
	}
	target := "schema"
	if len(tables) == 1 {
		target = "table:" + tables[0]
	}
	c := newChange(src, target, "migrate")
	c.id = cid
	if after != "" {
		c.after = sql.NullString{String: after, Valid: true}
	}
	rows := make([]rowEntry, len(tables))
	for i, t := range tables {
		kind := rowMigrated
		if i >= len(block) {
			kind = rowMigratedKept
		}
		rows[i] = rowEntry{table: t, key: "", kind: kind}
	}
	return c.id, writeChange(tx, c, rows)
}

// writeRowEntries adds rows to change cid with one statement.
func writeRowEntries(tx *sql.Tx, cid id.Change, rows []rowEntry) error {
	if len(rows) == 0 {
		return nil
	}
	list := make([][4]any, len(rows))
	for i, r := range rows {
		list[i] = [4]any{r.table, r.key, r.kind, nil}
		if r.before.Valid {
			list[i][3] = r.before.String
		}
	}
	b, err := json.Marshal(list)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO _jenab_change_rows (change_id, table_name, row_key, kind, before)
		SELECT ?, value->>0, value->>1, value->>2, value->>3 FROM json_each(?)`, string(cid), string(b))
	return err
}

// chunkSize is the rows per transaction of a large write (SPEC 7.4).
const chunkSize = 500

// WriteResult says what a write request did. After an error it counts the
// chunks that committed before it.
type WriteResult struct {
	Change   id.Change // its change-log entry; "" if nothing changed
	Inserted int
	Updated  int
	Deleted  int
	Skipped  int // rows that were already there (skip), unchanged, or not found
	Cascaded int // rows that foreign-key actions deleted or changed
}

func (r *WriteResult) add(o WriteResult) {
	if o.Change != "" {
		r.Change = o.Change
	}
	r.Inserted += o.Inserted
	r.Updated += o.Updated
	r.Deleted += o.Deleted
	r.Skipped += o.Skipped
	r.Cascaded += o.Cascaded
}

// chunkLog collects one chunk's row entries and counts.
type chunkLog struct {
	target  string
	cascade []rowEntry // rows foreign-key actions reach, logged before rows (see cascade.log)
	rows    []rowEntry
	seen    map[string]bool // table and key: a row is logged once per chunk, with its first before-image
	res     WriteResult
	req     int // the request's row being written, plus one, for the rows add logs; 0 for none
}

func (l *chunkLog) add(table, key, kind string, before sql.NullString) {
	k := table + "\x00" + key
	if l.seen[k] {
		return
	}
	l.seen[k] = true
	l.rows = append(l.rows, rowEntry{table: table, key: key, kind: kind, before: before, req: l.req})
	switch kind {
	case rowInserted:
		l.res.Inserted++
	case rowUpdated:
		l.res.Updated++
	case rowDeleted:
		l.res.Deleted++
	}
}

// chunks runs a write request of n items in chunks of chunkSize, each in
// its own transaction (SPEC 7.4); fn does the work of items [from, to).
//
// One request is one change entry (SPEC 2.5), however many chunks it has:
// the first chunk that changes a row writes the entry, and later chunks add
// their row entries to it. Each chunk commits its rows, their row entries
// and, the first time, the entry itself together, so a crash or an error
// leaves whole chunks only, an entry only with the rows of at least one
// chunk, and no row entry without its entry. A cut-short request then looks
// like an interrupted run (2.7): undo reverts what committed. Other requests
// may run between the chunks; the row entries' rowids keep the true order.
//
// Once the first chunk has run, the rest run even if ctx is cancelled, as
// for any request the writer has taken (7.3). So an import of a million
// rows can't be stopped once it has started; the caps on a request's rows
// (P2-05) bound how long that takes.
func (p *ProjectDB) chunks(ctx context.Context, pr limit.Priority, src id.Source, op string, n int,
	fn func(tx *sql.Tx, from, to int, l *chunkLog) error) (WriteResult, error) {
	if n <= 0 {
		if err := checkSource(src); err != nil {
			return WriteResult{}, err
		}
		return WriteResult{}, nil
	}
	return p.chunksWhile(ctx, pr, src, op, false, func(tx *sql.Tx, i int, l *chunkLog) (bool, error) {
		from := i * chunkSize
		to := min(from+chunkSize, n)
		return to < n, fn(tx, from, to, l)
	})
}

// chunksWhile is chunks for a request whose size isn't known before it
// runs: fn does chunk i (from 0) and says whether another one follows.
// What it says is used only once its chunk has committed. With stop, ctx
// can end the request between two chunks, as it can end it before the
// first: the chunks done stay, with their change entry, and the result
// counts them, with ctx's error. Without it, a request that has started
// writes all its chunks.
func (p *ProjectDB) chunksWhile(ctx context.Context, pr limit.Priority, src id.Source, op string, stop bool,
	fn func(tx *sql.Tx, i int, l *chunkLog) (more bool, err error)) (WriteResult, error) {
	var res WriteResult
	if err := checkSource(src); err != nil {
		return res, err
	}
	c := newChange(src, "", op)
	written := false // the entry has committed
	for i, more := 0, true; more; i++ {
		// tables and next are set and read on the writer: by the chunk,
		// then after its commit.
		var tables []string
		next := false
		r, err := doThen(ctx, p.DB, pr, func(tx *sql.Tx) (WriteResult, error) {
			tables, next = nil, false
			l := &chunkLog{seen: map[string]bool{}}
			m, ferr := fn(tx, i, l)
			if ferr != nil {
				return WriteResult{}, ferr
			}
			next = m
			rows := append(l.cascade, l.rows...)
			if len(rows) == 0 {
				return l.res, nil
			}
			// The match keys of the rows written, in the same transaction
			// (SPEC 2.2).
			if err := syncMatch(tx, rows); err != nil {
				return WriteResult{}, err
			}
			var err error
			if written {
				err = writeRowEntries(tx, c.id, rows)
			} else {
				c.target = l.target
				err = writeChange(tx, c, rows)
			}
			l.res.Change = c.id
			tables = entryTables(rows)
			// A delete brings no values, not even to the rows a foreign key
			// sets to null.
			if err == nil && op != "delete" && Outside(ctx) {
				err = markRows(tx, src, rows)
			}
			return l.res, err
		}, func(WriteResult) { p.tablesChanged(tables) })
		if err != nil {
			return res, err
		}
		if r.Change != "" {
			written = true
		}
		res.add(r)
		more = next
		if !stop {
			ctx = context.WithoutCancel(ctx)
		} else if err := ctx.Err(); err != nil && more {
			return res, err
		}
	}
	return res, nil
}

// ---- cleanup ----

// ChangeKeep is how long row entries, and with them undo, are kept by
// default (SPEC 2.5, 2.6).
const ChangeKeep = 90 * 24 * time.Hour

// Meta keys of the cleanup.
const (
	metaCleanedTo = "changes_cleaned_to" // the newest change whose row entries are dropped, or being dropped
	metaCleanedAt = "changes_cleaned_at" // when the cleanup last ran
)

// cleanChanges and cleanRows bound one cleanup transaction, so it stays
// short (SPEC 7.4); a change with more rows than cleanRows takes several.
const (
	cleanChanges = 200
	cleanRows    = 5000
)

// CleanReport says what a cleanup dropped.
type CleanReport struct {
	Changes int // entries whose row entries were dropped
	Rows    int // row entries dropped
}

// CleanChanges drops the row entries of changes older than keep (0 means
// ChangeKeep) and keeps the entries themselves (SPEC 2.5). Table changes
// get their row counts per kind in after, e.g. {"d":0,"i":450,"u":50};
// objects, configs and memory keep their revisions there. It works forward
// from the watermark in _jenab_meta, in short background transactions of at
// most cleanRows row entries. Each one moves the watermark and the counts
// with the rows it drops, so a crash loses nothing and repeats nothing. The
// watermark moves onto a change with its first dropped rows, so undo, which
// refuses changes at or below it (2.6), never sees a change with part of
// its rows. The app runs it daily.
func (p *ProjectDB) CleanChanges(ctx context.Context, keep time.Duration) (CleanReport, error) {
	if keep <= 0 {
		keep = ChangeKeep
	}
	cutoff := formatTime(time.Now().Add(-keep))
	var rep CleanReport
	for {
		b, err := Do(ctx, p.DB, limit.Background, func(tx *sql.Tx) (cleaned, error) { return cleanBatch(tx, cutoff) })
		rep.Changes += b.Changes
		rep.Rows += b.Rows
		if err != nil {
			return rep, err
		}
		if !b.more {
			break
		}
	}
	return rep, p.SetMeta(ctx, map[string]string{metaCleanedAt: formatTime(time.Now())})
}

// CleanedAt is when CleanChanges last finished; zero if never.
func (p *ProjectDB) CleanedAt(ctx context.Context) (time.Time, error) {
	m, err := p.Meta(ctx)
	if err != nil || m[metaCleanedAt] == "" {
		return time.Time{}, err
	}
	return parseTime(m[metaCleanedAt])
}

type cleaned struct {
	CleanReport
	more bool // the batch stopped at its size, not at the cutoff
}

// cleanBatch drops up to cleanRows row entries: first what is left of the
// change at the watermark, then those of the changes after it, oldest
// first, until one is newer than cutoff. IDs are ULIDs, so their order is
// the order of at.
func cleanBatch(tx *sql.Tx, cutoff string) (cleaned, error) {
	var out cleaned
	var mark string
	err := tx.QueryRow(`SELECT value FROM _jenab_meta WHERE key = ?`, metaCleanedTo).Scan(&mark)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return out, err
	}
	budget := cleanRows
	if mark != "" {
		n, err := dropRows(tx, mark, budget)
		if err != nil {
			return out, err
		}
		out.Rows += n
		if budget -= n; budget == 0 {
			out.more = true
			return out, nil
		}
	}
	type entry struct{ id, at string }
	list, err := queryTx(tx, `SELECT id, at FROM _jenab_changes WHERE id > ? ORDER BY id LIMIT ?`,
		[]any{mark, cleanChanges}, func(r *sql.Rows) (entry, error) {
			var e entry
			return e, r.Scan(&e.id, &e.at)
		})
	if err != nil {
		return out, err
	}
	cut := false // reached a change inside the window
	for _, e := range list {
		if e.at >= cutoff {
			cut = true
			break
		}
		n, err := dropRows(tx, e.id, budget)
		if err != nil {
			return out, err
		}
		out.Changes++
		out.Rows += n
		mark = e.id
		if budget -= n; budget == 0 {
			break
		}
	}
	out.more = !cut && out.Changes > 0 && (budget == 0 || len(list) == cleanChanges)
	if out.Changes == 0 {
		return out, nil
	}
	_, err = tx.Exec(`INSERT INTO _jenab_meta (key, value) VALUES (?, ?)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value`, metaCleanedTo, mark)
	return out, err
}

// dropRows drops up to n row entries of change cid and, for a table
// change, adds them to its counts per kind.
func dropRows(tx *sql.Tx, cid string, n int) (int, error) {
	kinds, err := queryTx(tx, `DELETE FROM _jenab_change_rows WHERE rowid IN
		(SELECT rowid FROM _jenab_change_rows WHERE change_id = ? LIMIT ?) RETURNING kind`, []any{cid, n},
		func(r *sql.Rows) (string, error) {
			var k string
			return k, r.Scan(&k)
		})
	if err != nil || len(kinds) == 0 {
		return 0, err
	}
	count := map[string]int{}
	for _, k := range kinds {
		count[k]++
	}
	_, err = tx.Exec(`UPDATE _jenab_changes SET after = json_object('d', coalesce(after->>'d', 0) + ?,
		'i', coalesce(after->>'i', 0) + ?, 'u', coalesce(after->>'u', 0) + ?) WHERE id = ? AND target LIKE 'table:%' AND op <> 'migrate'`,
		count[rowDeleted], count[rowInserted], count[rowUpdated], cid)
	return len(kinds), err
}
