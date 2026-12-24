package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/limit"
	"github.com/amir-saatchi/jenab/internal/matchkey"
)

// matchTables is project.db format step 8 (TASK-088): match columns
// (SPEC 2.2).
//   - _jenab_match_on names a table's match columns, as a JSON list, in
//     the order the key joins them.
//   - _jenab_match holds each row's match key, by its row_key (the primary
//     key as a JSON array, as in the change log). The unique index keeps
//     one row per key and table. A row whose match columns all fold to ""
//     has no entry.
//
// Agent SQL can't read either: the guard refuses _jenab_ names (2.2). The
// keys are derived from the rows, so the change log doesn't hold them:
// every write path recomputes the keys of the rows it touched, in its own
// transaction (syncMatch, rebuildMatch).
var matchTables = execAll(
	`CREATE TABLE _jenab_match_on (
		table_name TEXT PRIMARY KEY,
		columns    TEXT NOT NULL
	) WITHOUT ROWID`,
	`CREATE TABLE _jenab_match (
		table_name TEXT NOT NULL,
		row_key    TEXT NOT NULL,
		match_key  TEXT NOT NULL,
		PRIMARY KEY (table_name, row_key)
	) WITHOUT ROWID`,
	`CREATE UNIQUE INDEX _jenab_match_key ON _jenab_match (table_name, match_key)`,
)

// matchOn returns table's match columns as stored; nil for none.
func matchOn(tx *sql.Tx, table string) ([]string, error) {
	var raw string
	err := tx.QueryRow(`SELECT columns FROM _jenab_match_on WHERE table_name = ? COLLATE NOCASE`, table).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var cols []string
	if err := json.Unmarshal([]byte(raw), &cols); err != nil {
		return nil, fmt.Errorf("store: match columns of %s: %w", table, err)
	}
	return cols, nil
}

// matchCols returns t's match columns under the schema's names; nil for
// none. A stored column the table lacks is an error: migrations keep them
// in step.
func (t *agentTable) matchCols(tx *sql.Tx) ([]string, error) {
	stored, err := matchOn(tx, t.name)
	if err != nil || len(stored) == 0 {
		return nil, err
	}
	out := make([]string, len(stored))
	for i, c := range stored {
		n, ok := t.lower[strings.ToLower(c)]
		if !ok {
			return nil, fmt.Errorf("store: %s has no column %s, one of its match columns", t.name, c)
		}
		out[i] = n
	}
	return out, nil
}

// matchSelect selects each row's row_key and its match columns as text.
func (t *agentTable) matchSelect(cols []string) string {
	parts := make([]string, len(cols))
	for i, q := range quoteAll(cols) {
		parts[i] = "CAST(" + q + " AS TEXT)"
	}
	return t.keyExpr() + ", " + strings.Join(parts, ", ")
}

// keyedRow is a row's row_key and match key.
type keyedRow struct{ rowKey, key string }

// scanKeyed reads matchSelect's rows.
func scanKeyed(n int) func(*sql.Rows) (keyedRow, error) {
	return func(r *sql.Rows) (keyedRow, error) {
		var k keyedRow
		vals := make([]sql.NullString, n)
		dst := []any{&k.rowKey}
		for i := range vals {
			dst = append(dst, &vals[i])
		}
		if err := r.Scan(dst...); err != nil {
			return k, err
		}
		s := make([]string, n)
		for i, v := range vals {
			s[i] = v.String
		}
		k.key = matchkey.Key(s)
		return k, nil
	}
}

// syncMatch brings the match keys of the rows a write touched up to date,
// inside its transaction: every row write (Insert, Update, Delete and the
// foreign-key actions they cause, through chunks) and every undo or redo
// batch. A row that two rows now share fails the write with a
// *ConstraintError of kind unique on the match columns.
func syncMatch(tx *sql.Tx, rows []rowEntry) error {
	byTable := map[string][]string{}
	req := map[string]int{} // table and key: the request's row, plus one
	var order []string
	seen := map[string]bool{}
	for _, r := range rows {
		if r.key == "" || internalTable(r.table) || seen[r.table+"\x00"+r.key] {
			continue
		}
		seen[r.table+"\x00"+r.key] = true
		req[r.table+"\x00"+r.key] = r.req
		if _, ok := byTable[r.table]; !ok {
			order = append(order, r.table)
		}
		byTable[r.table] = append(byTable[r.table], r.key)
	}
	for _, name := range order {
		stored, err := matchOn(tx, name)
		if err != nil {
			return err
		}
		if len(stored) == 0 {
			continue
		}
		tab, err := loadTable(tx, name)
		if err != nil {
			return err
		}
		if err := tab.syncKeys(tx, byTable[name]); err != nil {
			// A row of a request (a form, a row action, an insert) is
			// named by its index, as other row errors are.
			var ce *ConstraintError
			if errors.As(err, &ce) && ce.row != "" && req[name+"\x00"+ce.row] > 0 {
				return invalid{&RowError{Row: req[name+"\x00"+ce.row] - 1, Err: ce}}
			}
			return err
		}
	}
	return nil
}

// syncKeys recomputes the match keys of the rows with rowKeys: an entry
// for each that exists and has a key, none for the others.
func (t *agentTable) syncKeys(tx *sql.Tx, rowKeys []string) error {
	cols, err := t.matchCols(tx)
	if err != nil || len(cols) == 0 {
		return err
	}
	list, err := json.Marshal(rowKeys)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM _jenab_match WHERE table_name = ? AND row_key IN (SELECT value FROM json_each(?))`, t.name, string(list)); err != nil {
		return err
	}
	now, err := queryTx(tx, fmt.Sprintf("SELECT %s FROM %s WHERE %s", t.matchSelect(cols), quote(t.name), t.keyMatch()),
		[]any{"[" + strings.Join(rowKeys, ",") + "]"}, scanKeyed(len(cols)))
	if err != nil {
		return err
	}
	for _, k := range now {
		if k.key == "" {
			continue
		}
		res, err := tx.Exec(`INSERT INTO _jenab_match (table_name, row_key, match_key) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`, t.name, k.rowKey, k.key)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n > 0 {
			continue
		}
		var other string
		if err := tx.QueryRow(`SELECT row_key FROM _jenab_match WHERE table_name = ? AND match_key = ?`, t.name, k.key).Scan(&other); err != nil {
			return err
		}
		return t.sameItem(cols, k.rowKey, other)
	}
	return nil
}

// sameItem is the error of a write that would store an item twice.
func (t *agentTable) sameItem(cols []string, row, other string) error {
	return invalid{&ConstraintError{Kind: ConstraintUnique, Table: t.name, Columns: cols, row: row,
		err: fmt.Errorf("%w: the row %s would be the same item as the row %s: %s match it (%s compared folded: case, accents, spacing and punctuation aside)",
			ErrNotUnique, row, other, t.name, strings.Join(cols, ", "))}}
}

// DuplicateGroup is rows of a table that share one match key.
type DuplicateGroup struct {
	Rows []string // their primary keys, as JSON arrays
	Key  string   // the folded values, joined by " | "
}

// rebuildMatch recomputes every match key of table, after a migration
// step that may have changed its rows, keys or name. It returns the groups
// of rows that share a key, and then writes none; at most maxGroups.
func rebuildMatch(ctx context.Context, tx *sql.Tx, table string) ([]DuplicateGroup, error) {
	if _, err := tx.ExecContext(ctx, `DELETE FROM _jenab_match WHERE table_name = ? COLLATE NOCASE`, table); err != nil {
		return nil, err
	}
	tab, err := loadTable(tx, table)
	if err != nil {
		return nil, err
	}
	cols, err := tab.matchCols(tx)
	if err != nil || len(cols) == 0 {
		return nil, err
	}
	all, err := queryTxContext(ctx, tx, fmt.Sprintf("SELECT %s FROM %s ORDER BY %s", tab.matchSelect(cols), quote(tab.name), strings.Join(quoteAll(tab.pk), ", ")),
		nil, scanKeyed(len(cols)))
	if err != nil {
		return nil, err
	}
	byKey := map[string][]string{}
	var keys []string
	for _, k := range all {
		if k.key == "" {
			continue
		}
		if _, ok := byKey[k.key]; !ok {
			keys = append(keys, k.key)
		}
		byKey[k.key] = append(byKey[k.key], k.rowKey)
	}
	var dups []DuplicateGroup
	for _, k := range keys {
		if rs := byKey[k]; len(rs) > 1 {
			dups = append(dups, DuplicateGroup{Rows: rs, Key: strings.ReplaceAll(k, matchkey.Sep, " | ")})
		}
	}
	if len(dups) > 0 {
		return dups, nil
	}
	st, err := tx.PrepareContext(ctx, `INSERT INTO _jenab_match (table_name, row_key, match_key) VALUES (?, ?, ?)`)
	if err != nil {
		return nil, err
	}
	defer st.Close()
	for _, k := range all {
		if k.key == "" {
			continue
		}
		if _, err := st.ExecContext(ctx, tab.name, k.rowKey, k.key); err != nil {
			return nil, err
		}
	}
	return nil, nil
}

// setMatchOn stores table's match columns; none removes them and their
// keys.
func setMatchOn(ctx context.Context, tx *sql.Tx, table string, cols []string) error {
	if len(cols) == 0 {
		if _, err := tx.ExecContext(ctx, `DELETE FROM _jenab_match WHERE table_name = ? COLLATE NOCASE`, table); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM _jenab_match_on WHERE table_name = ? COLLATE NOCASE`, table)
		return err
	}
	b, err := json.Marshal(cols)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM _jenab_match_on WHERE table_name = ? COLLATE NOCASE`, table); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO _jenab_match_on (table_name, columns) VALUES (?, ?)`, table, string(b))
	return err
}

// renameMatchTable moves a table's match columns and keys to its new
// name.
func renameMatchTable(ctx context.Context, tx *sql.Tx, from, to string) error {
	if _, err := tx.ExecContext(ctx, `UPDATE _jenab_match_on SET table_name = ? WHERE table_name = ? COLLATE NOCASE`, to, from); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE _jenab_match SET table_name = ? WHERE table_name = ? COLLATE NOCASE`, to, from)
	return err
}

// renameMatchColumn renames a match column; the keys stay, as the values
// do.
func renameMatchColumn(ctx context.Context, tx *sql.Tx, table, from, to string) error {
	cols, err := matchOn(tx, table)
	if err != nil || len(cols) == 0 {
		return err
	}
	for i, c := range cols {
		if strings.EqualFold(c, from) {
			cols[i] = to
		}
	}
	return setMatchOn(ctx, tx, table, cols)
}

// MatchOn returns table's match columns (SPEC 2.2); nil for none.
func (p *ProjectDB) MatchOn(ctx context.Context, table string) ([]string, error) {
	return readTx(ctx, p.DB, func(tx *sql.Tx) ([]string, error) { return matchOn(tx, table) })
}

// ---- inserting against the match key ----

// What InsertMatched compared the rows against.
const (
	AgainstMatch  = "match"  // the table's match columns
	AgainstUnique = "unique" // its unique columns, then its primary key
	AgainstKey    = "key"    // its primary key
)

// maxPossible is the most possible duplicates a result lists.
const maxPossible = 20

// PossibleDuplicate is a row that a row InsertMatched added may name the
// same item as: a row there, or an earlier row of the request (Key ""),
// that shares every match column but Column, where the two values of
// Column are close (matchkey.Close). Nothing was written to a row there;
// the caller decides.
//
// With Taken, the request's row wasn't added: it has the values of the
// unique columns Column (or the primary key) of the row there, but other
// match columns, and ConflictSkip counted it as there (SPEC 8.1).
type PossibleDuplicate struct {
	Row      int    // the request's row, from 0
	Column   string // the match column whose folded values differ; with Taken, the unique columns
	Key      string // the row there: its primary key as a JSON array; "" for a row of the request
	Other    int    // for Key "": the earlier row of the request
	Existing string // the row there, as a JSON object
	Taken    bool
}

// Repeat is a row of the request that ConflictSkip counted as there
// because it names the same item as an earlier row of the request (Of)
// that wasn't stored: one the call adds, or one it left out as Taken.
type Repeat struct {
	Row, Of int
}

// Stored are the rows of There that a row already stored found: not
// Repeats, and not Taken by an earlier row of the call.
func (r InsertResult) Stored() []int {
	var out []int
	for _, i := range r.There {
		if !slices.ContainsFunc(r.Repeats, func(x Repeat) bool { return x.Row == i }) &&
			!slices.ContainsFunc(r.Taken, func(x Taken) bool { return x.Row == i && x.Other >= 0 }) {
			out = append(out, i)
		}
	}
	return out
}

// Taken is a row of the request that ConflictSkip counted as there
// because its unique columns or primary key (Columns) hold the values of
// a row there, or of an earlier row of the request (Other), though its
// match key is new.
type Taken struct {
	Row     int
	Columns []string
	Other   int // the earlier row of the request; -1 for a row there
}

// InsertResult is what InsertMatched did: rows added (Inserted), updated
// (Updated) and already there or left unchanged (Skipped, listed in
// There), with possible duplicates of the rows added.
type InsertResult struct {
	WriteResult
	Against  string   // AgainstMatch, AgainstUnique or AgainstKey
	MatchOn  []string // the match columns, for AgainstMatch
	There    []int    // request rows already there, or that an update left as they were
	Taken    []Taken  // those of There that a unique column or the key found, not the match key
	Repeats  []Repeat // those of There that name the same item as an earlier row of the call that isn't stored
	Updates  []int    // request rows that updated a row there
	Possible []PossibleDuplicate
	// PossibleCut says Possible stopped at its cap (maxPossible): there
	// are more.
	PossibleCut bool
	// Keys are the rows each request row added, updated or found there, by
	// the request's row: the primary key as a JSON array. A row skipped as
	// Taken has the row there whose unique values it has; one Taken by an
	// earlier row of the request has none.
	Keys map[int]string
}

// insertAction is a row to add, or a row there to update, with the
// request's rows that name it, merged in order (a later value wins).
type insertAction struct {
	rows     []int
	vals     map[string]any
	existing string   // the row there, as a row_key; "" to add
	key      string   // the match key, for AgainstMatch
	same     []string // the columns it matched the row there on, which an update leaves as they are
}

// insertPlan is how InsertMatched will write a request.
type insertPlan struct {
	tab         *agentTable
	against     string
	cols        []string // match columns
	acts        []*insertAction
	there       []int
	taken       []Taken
	repeats     []Repeat
	possible    []PossibleDuplicate
	possibleCut bool
	stamp       map[string]any // InsertOptions.Stamp, by the table's column names
	// thereKeys are the rows there that ConflictSkip found, by the
	// request's row, for InsertResult.Keys.
	thereKeys map[int]string
}

// InsertMatched adds rows to table t as one request with one change-log
// entry, at most chunkSize rows, comparing each with the rows there
// (SPEC 8.1, TASK-088): by its match key if the table has match columns,
// else by its unique columns, then its primary key. c decides what
// happens to a row that is there: ConflictFail fails the request,
// ConflictSkip leaves the row there as it is, ConflictUpsert sets the
// columns given (not the key) and leaves the others as they are. Rows of
// the request that name the same item are merged, a later value winning,
// or with ConflictFail fail it. The change holds only what was written,
// so an undo reverts exactly that.
func (p *ProjectDB) InsertMatched(ctx context.Context, pr limit.Priority, src id.Source, t string, rows []Row, c Conflict) (InsertResult, error) {
	return p.insertMatched(ctx, pr, src, t, rows, c, InsertOptions{}, false)
}

// InsertOptions adjust InsertMatchedWith.
type InsertOptions struct {
	// Key are the columns a table without match columns is compared on:
	// its primary key or the columns of one unique index, in any order
	// (a pipeline's conflict_key, SPEC 6.5). Empty compares it on its
	// unique columns, then its primary key, as InsertMatched does. A table
	// with match columns refuses a Key.
	Key []string
	// Stamp are values set on every row the request adds, and on every row
	// an update changes, but never compared: a row whose given columns are
	// all as they were is left as it is, stamp and all. A pipeline fills a
	// table's _run_id and _fetched_at this way (SPEC 6.6). Stamp columns
	// the table doesn't have are left out. The stamp always wins: a row's
	// own values for the columns it sets are dropped.
	Stamp Row
}

// InsertMatchedWith is InsertMatched with o.
func (p *ProjectDB) InsertMatchedWith(ctx context.Context, pr limit.Priority, src id.Source, t string, rows []Row, c Conflict, o InsertOptions) (InsertResult, error) {
	return p.insertMatched(ctx, pr, src, t, rows, c, o, false)
}

// ErrWouldWrite is InsertUnchanged's error when the rows would now add or
// change a row.
var ErrWouldWrite = errors.New("store: the insert would now write rows")

// InsertUnchanged is InsertMatched for a request that PlanInsert found
// would write nothing, which a caller ran without asking the user: it
// plans again in the write's own transaction, and if the request would
// now add or change a row (one was deleted or undone in between), it
// writes nothing and returns ErrWouldWrite, so the caller asks after all.
func (p *ProjectDB) InsertUnchanged(ctx context.Context, pr limit.Priority, src id.Source, t string, rows []Row, c Conflict) (InsertResult, error) {
	return p.insertMatched(ctx, pr, src, t, rows, c, InsertOptions{}, true)
}

func (p *ProjectDB) insertMatched(ctx context.Context, pr limit.Priority, src id.Source, t string, rows []Row, c Conflict, o InsertOptions, unchanged bool) (InsertResult, error) {
	var out InsertResult
	if c != ConflictFail && c != ConflictSkip && c != ConflictUpsert {
		return out, fmt.Errorf("store: unknown conflict rule %d", c)
	}
	if len(rows) > chunkSize {
		return out, fault("store: InsertMatched takes at most %d rows, not %d", chunkSize, len(rows))
	}
	op := "insert"
	if c == ConflictUpsert {
		op = "upsert"
	}
	res, err := p.chunks(ctx, pr, src, op, len(rows), func(tx *sql.Tx, from, to int, l *chunkLog) error {
		rows := rows
		if len(o.Stamp) > 0 {
			// The stamp's columns the table has drop the rows' own values;
			// a stamp column it doesn't have, given in a row, is an unknown
			// column as any other.
			if tab, err := loadTable(tx, t); err == nil {
				rows = withoutStamp(rows, stampOf(tab, o.Stamp))
			}
		}
		pl, err := planInsertOn(tx, t, rows, c, o.Key)
		if err != nil {
			return err
		}
		if pl.stamp, err = pl.tab.named(stampOf(pl.tab, o.Stamp)); err != nil {
			return fault("store: %w", err)
		}
		if unchanged {
			if cnt, err := pl.count(tx); err != nil {
				return err
			} else if cnt.Inserted+cnt.Updated > 0 {
				return ErrWouldWrite
			}
		}
		l.target = pl.tab.target()
		if err := pl.write(tx, l, c, &out); err != nil {
			return err
		}
		out.Against, out.MatchOn, out.Possible, out.Taken, out.Repeats = pl.against, pl.cols, pl.possible, pl.taken, pl.repeats
		out.PossibleCut = pl.possibleCut
		out.There = append(out.There, pl.there...)
		slices.Sort(out.There)
		for i, k := range pl.thereKeys {
			out.key([]int{i}, k)
		}
		return nil
	})
	out.WriteResult = res
	out.Skipped = len(out.There)
	if err != nil || len(out.Possible) > 0 {
		p.NoteRead(ctx, t) // both can show a row there
	}
	if err != nil {
		out.Possible = nil
	}
	return out, err
}

// PlanInsert says what InsertMatched would do with rows, without writing:
// how many it would add and update, and which are there already. A
// caller that asks the user first shows it (SPEC 8.12). An update that
// would change nothing counts as there.
func (p *ProjectDB) PlanInsert(ctx context.Context, t string, rows []Row, c Conflict) (InsertResult, error) {
	res, err := readTx(ctx, p.DB, func(tx *sql.Tx) (InsertResult, error) {
		pl, err := planInsert(tx, t, rows, c)
		if err != nil {
			return InsertResult{}, err
		}
		return pl.count(tx)
	})
	if err != nil || len(res.Possible) > 0 {
		p.NoteRead(ctx, t)
	}
	return res, err
}

// count is what the plan would write: rows added, rows there updated, and
// rows there (an update that changes nothing counts as there).
func (pl *insertPlan) count(tx *sql.Tx) (InsertResult, error) {
	var out InsertResult
	out.Against, out.MatchOn, out.Possible, out.Taken, out.Repeats = pl.against, pl.cols, pl.possible, pl.taken, pl.repeats
	out.There = slices.Clone(pl.there)
	for _, a := range pl.acts {
		if a.existing == "" {
			out.Inserted++
			continue
		}
		set, args := pl.setOf(a)
		changes := len(set) > 0
		if changes {
			var n int
			q := fmt.Sprintf("SELECT count(*) FROM %s WHERE %s AND %s", quote(pl.tab.name), strings.Replace(pl.tab.keyMatch(), "json_each(?)", "json_each(?1)", 1), differs(set))
			if err := tx.QueryRow(q, append([]any{"[" + a.existing + "]"}, args...)...).Scan(&n); err != nil {
				return out, err
			}
			changes = n > 0
		}
		if changes {
			out.Updated++
			out.Updates = append(out.Updates, a.rows...)
		} else {
			out.There = append(out.There, a.rows...)
		}
	}
	slices.Sort(out.There)
	out.Skipped = len(out.There)
	return out, nil
}

// planInsert matches the request's rows with the rows there and with each
// other, inside tx, and finds possible duplicates. It writes nothing.
func planInsert(tx *sql.Tx, t string, rows []Row, c Conflict) (*insertPlan, error) {
	return planInsertOn(tx, t, rows, c, nil)
}

// planInsertOn is planInsert compared on the columns key, when it names
// some (InsertOptions.Key).
func planInsertOn(tx *sql.Tx, t string, rows []Row, c Conflict, key []string) (*insertPlan, error) {
	tab, err := loadTable(tx, t)
	if err != nil {
		return nil, err
	}
	pl := &insertPlan{tab: tab}
	named := make([]map[string]any, len(rows))
	for i, r := range rows {
		n, err := tab.named(r)
		if err != nil {
			return nil, rowErr(i, err)
		}
		if len(n) == 0 {
			return nil, rowErr(i, errors.New("no columns"))
		}
		named[i] = n
	}
	if err := tab.checkRefs(tx, named); err != nil {
		return nil, err
	}
	if pl.cols, err = tab.matchCols(tx); err != nil {
		return nil, err
	}
	if len(key) > 0 && len(pl.cols) > 0 {
		return nil, fault("store: %s has match columns (%s), so rows are compared on them, not on %s", tab.name, strings.Join(pl.cols, ", "), strings.Join(key, ", "))
	}
	// Each row's identity, by what it is compared on: "" for a row with
	// none, which is always added.
	ids := make([][]string, len(rows))
	if len(pl.cols) > 0 {
		pl.against = AgainstMatch
		keys, err := pl.requestKeys(tx, named)
		if err != nil {
			return nil, err
		}
		var asked []string
		for i := range named {
			if keys[i] != "" {
				ids[i] = []string{"m\x00" + keys[i]}
				asked = append(asked, keys[i])
			}
		}
		there := map[string]string{} // match key → row_key
		if len(asked) > 0 {
			aj, _ := json.Marshal(asked)
			found, err := queryTx(tx, `SELECT match_key, row_key FROM _jenab_match WHERE table_name = ? AND match_key IN (SELECT value FROM json_each(?))`,
				[]any{tab.name, string(aj)}, func(r *sql.Rows) ([2]string, error) {
					var kv [2]string
					return kv, r.Scan(&kv[0], &kv[1])
				})
			if err != nil {
				return nil, err
			}
			for _, kv := range found {
				there[kv[0]] = kv[1]
			}
		}
		if err := pl.merge(named, ids, func(i int) (string, string, error) { return there[keys[i]], "m", nil }, c); err != nil {
			return nil, err
		}
		for _, a := range pl.acts {
			a.key = keys[a.rows[0]]
		}
		if err := pl.takenValues(tx, c); err != nil {
			return nil, err
		}
		return pl, pl.findPossible(tx)
	}
	idx, err := pl.uniques(tx)
	if err != nil {
		return nil, err
	}
	if len(key) > 0 {
		i := slices.IndexFunc(idx, func(ix uniqueIndex) bool { return sameColumns(ix.cols, key) })
		if i < 0 {
			return nil, fault("store: %s is not the primary key of %s or the columns of a unique index of it", strings.Join(key, ", "), tab.name)
		}
		idx = idx[i : i+1]
	}
	pl.against = AgainstKey
	if slices.ContainsFunc(idx, func(ix uniqueIndex) bool { return !ix.pk }) {
		pl.against = AgainstUnique
	}
	for i, n := range named {
	next:
		for _, ix := range idx {
			v := make([]any, len(ix.cols))
			for j, col := range ix.cols {
				switch x := n[col].(type) {
				case nil, []byte:
					continue next
				default:
					v[j] = x
				}
			}
			b, _ := json.Marshal(v)
			ids[i] = append(ids[i], fmt.Sprintf("%s\x00%s", pl.indexName(ix), b))
		}
	}
	find := func(i int) (string, string, error) {
		for _, ix := range idx {
			key, err := pl.holder(tx, ix, named[i])
			if err != nil || key != "" {
				return key, pl.indexName(ix), err
			}
		}
		return "", "", nil
	}
	return pl, pl.merge(named, ids, find, c)
}

// uniques are the table's unique indexes: the unique columns first, then
// the key (SPEC 8.1).
func (pl *insertPlan) uniques(tx *sql.Tx) ([]uniqueIndex, error) {
	idx, err := pl.tab.uniques(tx)
	slices.SortStableFunc(idx, func(a, b uniqueIndex) int {
		switch {
		case a.pk == b.pk:
			return 0
		case a.pk:
			return 1
		}
		return -1
	})
	return idx, err
}

// holder is the row there (a row_key) that has the values vals gives the
// columns of ix, compared by their collations; "" for none, or when vals
// leaves one out or it is NULL or a BLOB.
func (pl *insertPlan) holder(tx *sql.Tx, ix uniqueIndex, vals map[string]any) (string, error) {
	same := make([]string, len(ix.cols))
	args := make([]any, len(ix.cols))
	for j, col := range ix.cols {
		v, has := vals[col]
		if _, blob := v.([]byte); !has || v == nil || blob {
			return "", nil
		}
		same[j] = fmt.Sprintf("%s = ? COLLATE %s", quote(col), quote(ix.colls[j]))
		args[j] = v
	}
	var key string
	err := tx.QueryRow(fmt.Sprintf("SELECT %s FROM %s WHERE %s LIMIT 1", pl.tab.keyExpr(), quote(pl.tab.name), strings.Join(same, " AND ")), args...).Scan(&key)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return key, err
}

// requestKeys are the match keys of the request's rows as syncKeys will
// read them once the rows are stored: each value as SQLite stores it in
// its column (the column's affinity applied, its default for a column a
// row leaves out), read back with CAST(… AS TEXT). SQLite computes both
// in the same transaction, so 1, 1.0 and 1e2 give the stored row's key in
// a column of any type.
func (pl *insertPlan) requestKeys(tx *sql.Tx, named []map[string]any) ([]string, error) {
	type colInfo struct {
		name string
		dflt sql.NullString
	}
	info, err := queryTx(tx, `SELECT name, dflt_value FROM pragma_table_info(?)`, []any{pl.tab.name}, func(r *sql.Rows) (colInfo, error) {
		var c colInfo
		return c, r.Scan(&c.name, &c.dflt)
	})
	if err != nil {
		return nil, err
	}
	defaults := map[string]sql.NullString{}
	for _, c := range info {
		defaults[c.name] = c.dflt
	}
	keys := make([]string, len(named))
	for i, n := range named {
		exprs := make([]string, len(pl.cols))
		var args []any
		for j, col := range pl.cols {
			in := "NULL"
			if v, has := n[col]; has {
				args = append(args, v)
				in = fmt.Sprintf("?%d", len(args))
			} else if d := defaults[col]; d.Valid {
				in = "(" + d.String + ")"
			}
			exprs[j] = storedText(in, affinity(pl.tab.types[col], pl.tab.strict))
		}
		vals := make([]sql.NullString, len(pl.cols))
		dst := make([]any, len(vals))
		for j := range vals {
			dst[j] = &vals[j]
		}
		if err := tx.QueryRow("SELECT "+strings.Join(exprs, ", "), args...).Scan(dst...); err != nil {
			return nil, err
		}
		s := make([]string, len(vals))
		for j, v := range vals {
			s[j] = v.String
		}
		keys[i] = matchkey.Key(s)
	}
	return keys, nil
}

// storedText is SQL for the text of the value of the expression in once
// stored in a column of affinity aff: storedValue, read as text.
func storedText(in, aff string) string {
	return "CAST(" + storedValue(in, aff) + " AS TEXT)"
}

// storedValue is SQL for the value of the expression in once stored in a
// column of affinity aff (SQLite 3.1):
//   - in a numeric column, text that reads as a number becomes one, as
//     CAST(… AS NUMERIC) reads it, and a real with no fraction an integer;
//   - in a REAL column, a number, or text that reads as one, a real;
//   - in a TEXT column, a number its text.
//
// Comparing in with CAST(in AS NUMERIC), which has NUMERIC affinity,
// applies that affinity to in: they are equal only if in reads as a
// number.
func storedValue(in, aff string) string {
	text := fmt.Sprintf("(typeof(%[1]s) = 'text' AND %[1]s = CAST(%[1]s AS NUMERIC))", in)
	switch aff {
	case "INTEGER", "NUMERIC":
		return fmt.Sprintf("(CASE WHEN typeof(%[1]s) = 'real' AND %[1]s = CAST(%[1]s AS INTEGER) THEN CAST(%[1]s AS INTEGER) "+
			"WHEN %[2]s THEN CAST(%[1]s AS NUMERIC) ELSE %[1]s END)", in, text)
	case "REAL":
		return fmt.Sprintf("(CASE WHEN typeof(%[1]s) IN ('integer', 'real') OR %[2]s THEN CAST(%[1]s AS REAL) ELSE %[1]s END)", in, text)
	case "TEXT":
		return fmt.Sprintf("(CASE WHEN typeof(%[1]s) IN ('integer', 'real') THEN CAST(%[1]s AS TEXT) ELSE %[1]s END)", in)
	}
	return in
}

// uniqueText is SQL for a text that two values share exactly when a
// unique index on a column of affinity aff, compared by the collation
// coll, holds them as one: the stored value, an integer for a real with no
// fraction (SQLite compares numbers by value), text in lower case for
// NOCASE (which folds ASCII only, as lower() does) or without trailing
// spaces for RTRIM, then its type and quote().
func uniqueText(in, aff, coll string) string {
	v := storedValue(in, aff)
	w := fmt.Sprintf("(CASE WHEN typeof(%[1]s) = 'real' AND %[1]s = CAST(%[1]s AS INTEGER) THEN CAST(%[1]s AS INTEGER) ELSE %[1]s END)", v)
	switch strings.ToUpper(coll) {
	case "NOCASE":
		w = fmt.Sprintf("(CASE WHEN typeof(%[1]s) = 'text' THEN lower(%[1]s) ELSE %[1]s END)", w)
	case "RTRIM":
		w = fmt.Sprintf("(CASE WHEN typeof(%[1]s) = 'text' THEN rtrim(%[1]s, ' ') ELSE %[1]s END)", w)
	}
	return fmt.Sprintf("typeof(%[1]s) || ':' || quote(%[1]s)", w)
}

// takenValues finds, among the rows a plan with match columns would add,
// those whose unique columns or primary key hold the values of a row
// there, or of a row of the request added before them, though their match
// key is new (SPEC 8.1). Values are compared as the index compares them
// (uniqueText). ConflictSkip counts such a row as there and lists the row
// there as a possible duplicate; the other rules fail the request, saying
// the column isn't the match key.
func (pl *insertPlan) takenValues(tx *sql.Tx, c Conflict) error {
	idx, err := pl.uniques(tx)
	if err != nil {
		return err
	}
	taken := map[string]int{} // a unique index and its values: the request's row that adds them
	var keep []*insertAction
	for _, a := range pl.acts {
		if a.existing != "" {
			keep = append(keep, a)
			continue
		}
		// The values of each index the row gives in full, as the index
		// compares them.
		var exprs []string
		var args []any
		var given []int // indexes of idx
		for k, ix := range idx {
			ok := true
			for _, col := range ix.cols {
				if x := a.vals[col]; x == nil {
					ok = false
				} else if _, blob := x.([]byte); blob {
					ok = false
				}
			}
			if !ok {
				continue
			}
			given = append(given, k)
			for j, col := range ix.cols {
				args = append(args, a.vals[col])
				exprs = append(exprs, uniqueText(fmt.Sprintf("?%d", len(args)), affinity(pl.tab.types[col], pl.tab.strict), ix.colls[j]))
			}
		}
		texts := make([]string, len(exprs))
		if len(exprs) > 0 {
			dst := make([]any, len(texts))
			for i := range texts {
				dst[i] = &texts[i]
			}
			if err := tx.QueryRow("SELECT "+strings.Join(exprs, ", "), args...).Scan(dst...); err != nil {
				return err
			}
		}
		var ids []string
		other, row, clash := "", -1, false
		var on uniqueIndex
		at := 0
		for _, k := range given {
			ix := idx[k]
			id := fmt.Sprintf("%d\x00%s", k, strings.Join(texts[at:at+len(ix.cols)], "\x1f"))
			at += len(ix.cols)
			if j, ok := taken[id]; ok {
				row, on, clash = j, ix, true
				break
			}
			key, err := pl.holder(tx, ix, a.vals)
			if err != nil {
				return err
			}
			if key != "" {
				other, on, clash = key, ix, true
				break
			}
			ids = append(ids, id)
		}
		if !clash {
			for _, id := range ids {
				taken[id] = a.rows[0]
			}
			keep = append(keep, a)
			continue
		}
		if c != ConflictSkip {
			what := fmt.Sprintf("the row %s there", other)
			if other == "" {
				what = fmt.Sprintf("rows[%d] of this call", row)
			}
			rule := "the values of " + pl.indexName(on) + " must be unique"
			if on.pk {
				rule = "the primary key (" + strings.Join(on.cols, ", ") + ") must be unique"
			}
			return rowErr(a.rows[0], fmt.Errorf("%w: %s, and %s has them. %s isn't the match key: %s matches items on %s, and by those this row is a new item; "+
				"with on_conflict skip it counts as there already", ErrNotUnique, rule, what, strings.Join(on.cols, ", "), pl.tab.name, strings.Join(pl.cols, ", ")))
		}
		pl.there = append(pl.there, a.rows...)
		// Every row of a merged item; the later rows that skip counted as
		// repeats of it stay Repeats.
		for _, r := range a.rows {
			pl.taken = append(pl.taken, Taken{Row: r, Columns: on.cols, Other: row})
			if other != "" {
				if pl.thereKeys == nil {
					pl.thereKeys = map[int]string{}
				}
				pl.thereKeys[r] = other
			}
		}
		if other != "" {
			pl.possible = append(pl.possible, PossibleDuplicate{Row: a.rows[0], Column: strings.Join(on.cols, ", "), Key: other, Taken: true})
		}
	}
	pl.acts = keep
	return nil
}

// indexName names a unique index by its columns, as SQLite's constraint
// errors do: "coins.symbol"; "" for the primary key.
func (pl *insertPlan) indexName(ix uniqueIndex) string {
	if ix.pk {
		return ""
	}
	return pl.tab.name + "." + strings.Join(ix.cols, ", "+pl.tab.name+".")
}

// sameCols are the columns a row matched a row there on: the match
// columns ("m"), a unique index's ("t.a, t.b"), or none for the key,
// which an update never sets.
func (pl *insertPlan) sameCols(how string) []string {
	switch how {
	case "":
		return nil
	case "m":
		return pl.cols
	}
	var out []string
	for part := range strings.SplitSeq(how, ", ") {
		out = append(out, strings.TrimPrefix(part, pl.tab.name+"."))
	}
	return out
}

// thereErr is the error of a row, with ConflictFail, that names a row
// there (other, a row_key) or an earlier row of the request (other, as
// rows[i]); how is the unique index it matched on, "" for the key or the
// match key.
func (pl *insertPlan) thereErr(i int, other, how string) error {
	hint := "; with on_conflict skip the row there is left as it is, with update its columns are set"
	switch {
	case pl.against == AgainstMatch:
		return rowErr(i, fmt.Errorf("%w: %s has this item already, as %s (match columns %s, compared folded: case, accents, spacing and punctuation aside)%s",
			ErrRowExists, pl.tab.name, other, strings.Join(pl.cols, ", "), hint))
	case how != "" && how != "m":
		return rowErr(i, fmt.Errorf("%w: the values of %s must be unique, and %s has them%s", ErrNotUnique, how, other, hint))
	}
	return rowErr(i, fmt.Errorf("%w: %s has it%s", ErrRowExists, other, hint))
}

// merge turns the rows into actions: a row that names a row there (find)
// or an earlier row of the request (ids in common) joins it; others are
// added. With ConflictFail, either fails the request; with ConflictSkip,
// such a row is there.
func (pl *insertPlan) merge(named []map[string]any, ids [][]string, find func(int) (string, string, error), c Conflict) error {
	byID := map[string]*insertAction{}
	byRow := map[string]*insertAction{} // by the row there
	for i, n := range named {
		var a *insertAction
		how := ""
		for _, x := range ids[i] {
			if a = byID[x]; a != nil {
				how, _, _ = strings.Cut(x, "\x00")
				break
			}
		}
		existing := ""
		if a == nil && len(ids[i]) > 0 {
			var err error
			if existing, how, err = find(i); err != nil {
				return err
			}
			if existing != "" {
				a = byRow[existing]
			}
		}
		switch {
		case a == nil && existing == "":
			a = &insertAction{vals: maps.Clone(n)}
			pl.acts = append(pl.acts, a)
		case c == ConflictFail && a != nil && a.existing == "":
			return pl.thereErr(i, fmt.Sprintf("rows[%d] of this call", a.rows[0]), how)
		case c == ConflictFail:
			return pl.thereErr(i, "the row "+existing, how)
		case c == ConflictSkip:
			pl.there = append(pl.there, i)
			if a != nil && a.existing == "" {
				// The same item as an earlier row of this call that isn't
				// stored: not there, but a repeat.
				pl.repeats = append(pl.repeats, Repeat{Row: i, Of: a.rows[0]})
			}
			if a == nil {
				a = &insertAction{existing: existing, rows: nil}
				byRow[existing] = a
			}
			if a.existing != "" {
				if pl.thereKeys == nil {
					pl.thereKeys = map[int]string{}
				}
				pl.thereKeys[i] = a.existing
			}
			for _, x := range ids[i] {
				byID[x] = a
			}
			continue
		case a == nil:
			a = &insertAction{vals: map[string]any{}, existing: existing, same: pl.sameCols(how)}
			byRow[existing] = a
			pl.acts = append(pl.acts, a)
			fallthrough
		default:
			for k, v := range n {
				a.vals[k] = v
			}
		}
		a.rows = append(a.rows, i)
		for _, x := range ids[i] {
			byID[x] = a
		}
	}
	return nil
}

// setOf is an update's columns, with their values: not the key, and not
// the columns it matched the row there on, which are the same already
// (folded, or by their collation), so the row keeps their spelling.
func (pl *insertPlan) setOf(a *insertAction) ([]string, []any) {
	var set []string
	var args []any
	for _, col := range pl.tab.cols {
		if v, ok := a.vals[col]; ok && !pl.tab.isKey(col) && !slices.Contains(a.same, col) {
			set = append(set, col)
			args = append(args, v)
		}
	}
	return set, args
}

// differs is true for a row whose value in one of set isn't the bound
// one, as SQLite compares them (after the column's affinity); the values
// follow the statement's first parameter.
func differs(set []string) string {
	parts := make([]string, len(set))
	for i, c := range set {
		parts[i] = fmt.Sprintf("%s IS NOT ?%d", quote(c), i+2)
	}
	return "(" + strings.Join(parts, " OR ") + ")"
}

// write runs the plan in tx: updates first, then the rows to add.
func (pl *insertPlan) write(tx *sql.Tx, l *chunkLog, c Conflict, out *InsertResult) error {
	tab := pl.tab
	var cas *cascade
	if c == ConflictUpsert {
		// Updates may change values foreign keys reference.
		var union []string
		for _, a := range pl.acts {
			if a.existing != "" {
				set, _ := pl.setOf(a)
				for _, s := range set {
					if !slices.Contains(union, s) {
						union = append(union, s)
					}
				}
			}
		}
		var gs []given
		for _, a := range pl.acts {
			if a.existing == "" {
				continue
			}
			g := given{Key: json.RawMessage(a.existing), Vals: make([]any, len(union)), Has: make([]bool, len(union))}
			for i, col := range union {
				g.Vals[i], g.Has[i] = a.vals[col]
			}
			gs = append(gs, g)
		}
		roots, err := tab.changing(tx, union, gs)
		if err != nil {
			return err
		}
		if cas, err = reach(tx, tab, roots...); err != nil {
			return err
		}
	}
	for _, a := range pl.acts {
		if a.existing == "" {
			continue
		}
		out.key(a.rows, a.existing)
		set, args := pl.setOf(a)
		if len(set) == 0 {
			out.There = append(out.There, a.rows...)
			continue
		}
		kj := "[" + a.existing + "]"
		before, err := tab.befores(tx, kj)
		if err != nil {
			return err
		}
		assign := make([]string, len(set))
		for i, col := range set {
			assign[i] = fmt.Sprintf("%s = ?%d", quote(col), i+2)
		}
		// The stamp is set with the change, but isn't compared (differs).
		for _, col := range tab.cols {
			if v, ok := pl.stamp[col]; ok && !slices.Contains(set, col) && !tab.isKey(col) {
				assign = append(assign, fmt.Sprintf("%s = ?%d", quote(col), len(args)+2))
				args = append(args, v)
			}
		}
		// OR ABORT, as in insertSQL.
		// The key list is ?1: a bare ? after ?2 would number itself after
		// the values.
		keys, err := queryTx(tx, fmt.Sprintf("UPDATE OR ABORT %s SET %s WHERE %s AND %s RETURNING %s", quote(tab.name), strings.Join(assign, ", "),
			strings.Replace(tab.keyMatch(), "json_each(?)", "json_each(?1)", 1), differs(set), tab.keyExpr()), append([]any{kj}, args...), func(r *sql.Rows) (string, error) {
			var k string
			return k, r.Scan(&k)
		})
		if err != nil {
			return &RowError{Row: a.rows[0], Err: checkErr(err)}
		}
		if len(keys) == 0 {
			out.There = append(out.There, a.rows...)
			continue
		}
		for _, k := range keys {
			b, ok := before[k]
			l.req = a.rows[0] + 1
			l.add(tab.name, k, rowUpdated, sql.NullString{String: b, Valid: ok})
		}
		out.Updates = append(out.Updates, a.rows...)
	}
	stmts := map[string]*sql.Stmt{}
	defer func() {
		for _, s := range stmts {
			s.Close()
		}
	}()
	for _, a := range pl.acts {
		if a.existing != "" {
			continue
		}
		vals := a.vals
		if len(pl.stamp) > 0 {
			vals = maps.Clone(a.vals)
			maps.Copy(vals, pl.stamp)
		}
		cols := make([]string, 0, len(vals))
		for _, col := range tab.cols {
			if _, ok := vals[col]; ok {
				cols = append(cols, col)
			}
		}
		sig := strings.Join(cols, "\x00")
		st := stmts[sig]
		if st == nil {
			var err error
			if st, err = tx.Prepare(tab.insertSQL(cols, ConflictFail)); err != nil {
				return err
			}
			stmts[sig] = st
		}
		args := make([]any, len(cols))
		for i, col := range cols {
			args[i] = vals[col]
		}
		var key string
		if err := st.QueryRow(args...).Scan(&key); err != nil {
			return &RowError{Row: a.rows[0], Err: checkErr(err)}
		}
		out.key(a.rows, key)
		l.req = a.rows[0] + 1
		l.add(tab.name, key, rowInserted, sql.NullString{})
	}
	l.req = 0
	return cas.log(tx, l)
}

// key records the row key of the request's rows.
func (r *InsertResult) key(rows []int, key string) {
	if r.Keys == nil {
		r.Keys = map[int]string{}
	}
	for _, i := range rows {
		r.Keys[i] = key
	}
}

// withoutStamp is rows without their values for stamp's columns, case
// ignored: the stamp always wins. A row with none is kept as it is.
func withoutStamp(rows []Row, stamp Row) []Row {
	isStamp := func(k string, _ any) bool {
		for s := range stamp {
			if strings.EqualFold(s, k) {
				return true
			}
		}
		return false
	}
	out := make([]Row, len(rows))
	for i, r := range rows {
		out[i] = r
		for k, v := range r {
			if isStamp(k, v) {
				out[i] = maps.Clone(r)
				maps.DeleteFunc(out[i], isStamp)
				break
			}
		}
	}
	return out
}

// stampOf is the part of stamp whose columns t has, case ignored.
func stampOf(t *agentTable, stamp Row) Row {
	out := Row{}
	for k, v := range stamp {
		if slices.ContainsFunc(t.cols, func(c string) bool { return strings.EqualFold(c, k) }) {
			out[k] = v
		}
	}
	return out
}

// sameColumns reports whether a and b name the same columns, in any
// order, case ignored.
func sameColumns(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for _, x := range b {
		if !slices.ContainsFunc(a, func(y string) bool { return strings.EqualFold(x, y) }) {
			return false
		}
	}
	return true
}

// findPossible lists, for each row the plan adds, the rows there and the
// rows of the request added before it that share every match column but
// one, where the values of that one are close. It reads the table's keys
// once and indexes them by all their parts but one, so a row is compared
// only with rows that share the rest; a large group, such as every row
// when the table has one match column, is looked up through a word index
// (matchkey.Index). The rows there that takenValues listed get their
// values too.
func (pl *insertPlan) findPossible(tx *sql.Tx) error {
	var adds []*insertAction
	for _, a := range pl.acts {
		if a.existing == "" && a.key != "" {
			adds = append(adds, a)
		}
	}
	n := len(pl.cols)
	type hit struct {
		row, col int
		key      string // the row there; "" for the request's row other
		other    int
	}
	var hits []hit
	room := maxPossible - len(pl.possible)
	listed := map[string]bool{}
	// add records a hit; false once the list is full.
	add := func(h hit) bool {
		pair := fmt.Sprintf("%d %s %d", h.row, h.key, h.other)
		if listed[pair] {
			return true
		}
		if len(hits) >= room {
			pl.possibleCut = true
			return false
		}
		listed[pair] = true
		hits = append(hits, hit{h.row, h.col, h.key, h.other})
		return true
	}
	if len(adds) > 0 && room <= 0 {
		pl.possibleCut = true // the list is full before the search
	}
	if len(adds) > 0 && room > 0 {
		all, err := queryTx(tx, `SELECT row_key, match_key FROM _jenab_match WHERE table_name = ?`, []any{pl.tab.name}, func(r *sql.Rows) (keyedRow, error) {
			var k keyedRow
			return k, r.Scan(&k.rowKey, &k.key)
		})
		if err != nil {
			return err
		}
		there := make([][]string, len(all))
		for i, k := range all {
			there[i] = matchkey.Parts(k.key)
		}
		mine := make([][]string, len(adds))
		for i, a := range adds {
			mine[i] = matchkey.Parts(a.key)
		}
	scan:
		for j := range n {
			// The rows there and the rows added, by all their parts but j.
			groups := map[string]*nearGroup{}
			for i, p := range there {
				if len(p) == n {
					g := nearGroupOf(groups, rest(p, j))
					g.there = append(g.there, i)
				}
			}
			for i, p := range mine {
				g := nearGroupOf(groups, rest(p, j))
				g.adds = append(g.adds, i)
			}
			for _, i := range sortedAdds(groups) {
				g := groups[rest(mine[i], j)]
				v := mine[i][j]
				for _, t := range g.near(v, n, j, there) {
					if !add(hit{row: adds[i].rows[0], col: j, key: all[t].rowKey}) {
						break scan
					}
				}
				// The rows of the request added before it (L3 of the
				// review).
				for _, e := range g.nearAdds(i, v, n, j, mine) {
					if !add(hit{row: adds[i].rows[0], col: j, other: adds[e].rows[0]}) {
						break scan
					}
				}
			}
		}
	}
	var keys []string
	for _, h := range hits {
		if h.key != "" {
			keys = append(keys, h.key)
		}
	}
	for _, p := range pl.possible {
		keys = append(keys, p.Key)
	}
	cur := map[string]string{}
	if len(keys) > 0 {
		var err error
		if cur, err = pl.tab.befores(tx, "["+strings.Join(keys, ",")+"]"); err != nil {
			return err
		}
	}
	for i := range pl.possible {
		pl.possible[i].Existing = cur[pl.possible[i].Key]
	}
	for _, h := range hits {
		pl.possible = append(pl.possible, PossibleDuplicate{Row: h.row, Column: pl.cols[h.col], Key: h.key, Other: h.other, Existing: cur[h.key]})
	}
	slices.SortStableFunc(pl.possible, func(a, b PossibleDuplicate) int { return a.Row - b.Row })
	return nil
}

// rest is a key's parts but the one at skip, joined.
func rest(p []string, skip int) string {
	var b strings.Builder
	for j, s := range p {
		if j != skip {
			b.WriteString(s)
			b.WriteString(matchkey.Sep)
		}
	}
	return b.String()
}

// nearGroup is the rows there (indexes of findPossible's there) and the
// rows added (of its mine) that share every match key part but one.
type nearGroup struct {
	there, adds []int
	x           *matchkey.Index // of the rows there's parts, for a large group
	xs          []string
	empty       []int // rows there whose part is "", which the index leaves out
	present     []int
	ax          *matchkey.Index // of the rows added's parts, for a large group
}

func nearGroupOf(groups map[string]*nearGroup, k string) *nearGroup {
	g := groups[k]
	if g == nil {
		g = &nearGroup{}
		groups[k] = g
	}
	return g
}

// sortedAdds is the rows added that some group holds, in request order.
func sortedAdds(groups map[string]*nearGroup) []int {
	var out []int
	for _, g := range groups {
		out = append(out, g.adds...)
	}
	slices.Sort(out)
	return out
}

// nearValue reports whether part values a and b, of a key of n parts,
// are close: never when equal (an exact match), and with one match column
// never when one is empty, which would list every row.
func nearValue(a, b string, n int) bool {
	if a == b || n == 1 && (a == "" || b == "") {
		return false
	}
	return matchkey.Close(a, b, matchkey.Words(a), matchkey.Words(b))
}

// near is the rows there of the group whose part j is close to v.
func (g *nearGroup) near(v string, n, j int, there [][]string) []int {
	if len(g.there) <= 64 {
		var out []int
		for _, t := range g.there {
			if nearValue(v, there[t][j], n) {
				out = append(out, t)
			}
		}
		return out
	}
	if g.x == nil {
		g.xs = make([]string, len(g.there))
		for i, t := range g.there {
			g.xs[i] = there[t][j]
			if g.xs[i] == "" {
				g.empty = append(g.empty, t)
			} else {
				g.present = append(g.present, t)
			}
		}
		g.x = matchkey.NewIndex(g.xs)
	}
	switch {
	case v == "" && n == 1:
		return nil
	case v == "":
		return g.present // an empty value is close to any
	}
	var out []int
	for _, i := range g.x.Close(v) {
		out = append(out, g.there[i])
	}
	if n > 1 {
		out = append(out, g.empty...)
	}
	return out
}

// nearAdds is the rows added before the request's row i in the group
// whose part j is close to v.
func (g *nearGroup) nearAdds(i int, v string, n, j int, mine [][]string) []int {
	var out []int
	if len(g.adds) <= 64 {
		for _, e := range g.adds {
			if e < i && nearValue(v, mine[e][j], n) {
				out = append(out, e)
			}
		}
		return out
	}
	if g.ax == nil {
		vals := make([]string, len(g.adds))
		for k, e := range g.adds {
			vals[k] = mine[e][j]
		}
		g.ax = matchkey.NewIndex(vals)
	}
	if v != "" {
		for _, k := range g.ax.Close(v) {
			if e := g.adds[k]; e < i {
				out = append(out, e)
			}
		}
	}
	if n > 1 { // an empty value against a given one
		for _, e := range g.adds {
			if e < i && (v == "") != (mine[e][j] == "") {
				out = append(out, e)
			}
		}
		slices.Sort(out)
	}
	return out
}

// ---- migrations ----

// setMatch sets t's match columns in a migration, under the schema's
// names; none removes them. matchKeys builds the keys after the steps.
func (r *run) setMatch(t string, cols []string) error {
	names := make([]string, len(cols))
	for i, c := range cols {
		n, err := r.columnOf(fmt.Sprintf("match_on[%d]", i), t, c)
		if err != nil {
			return err
		}
		names[i] = n
	}
	return setMatchOn(r.ctx, r.tx, t, names)
}

// maxGroups is the most groups of duplicates a refused step lists.
const maxGroups = 10

// matchKeys rebuilds the match keys of every table with match columns
// that a step named, after all the steps: rows added, copied or rebuilt,
// keys widened, names changed. A match column that is gone, or two rows
// with one key, refuse the migration at the last step that named the
// table, with the groups of duplicates, so they can be merged first.
func (r *run) matchKeys() error {
	var probs []Problem
	for _, k := range sortedKeys(r.touched) {
		path := r.touched[k]
		t, err := r.table("", k)
		if err != nil {
			continue // dropped, or renamed by a later step
		}
		cols, err := matchOn(r.tx, t)
		if err != nil {
			return err
		}
		if len(cols) == 0 {
			continue
		}
		var gone []string
		for _, c := range cols {
			if _, err := r.columnOf("", t, c); err != nil {
				gone = append(gone, c)
			}
		}
		if len(gone) > 0 {
			probs = append(probs, Problem{Path: path, Msg: fmt.Sprintf("%q matches items on %s, and %s would be gone; give it other match columns, or [] for none, with a set_match_on step before this one",
				t, strings.Join(cols, ", "), strings.Join(gone, ", "))})
			continue
		}
		// A generated column's value isn't in a write's request, so the
		// request's key can't be computed before the write.
		gen, err := queryTx(r.tx, `SELECT name FROM pragma_table_xinfo(?) WHERE hidden IN (2, 3)`, []any{t}, func(rs *sql.Rows) (string, error) {
			var n string
			return n, rs.Scan(&n)
		})
		if err != nil {
			return err
		}
		if g := slices.DeleteFunc(slices.Clone(cols), func(c string) bool {
			return !slices.ContainsFunc(gen, func(x string) bool { return strings.EqualFold(x, c) })
		}); len(g) > 0 {
			verb := "is"
			if len(g) > 1 {
				verb = "are"
			}
			probs = append(probs, Problem{Path: path, Msg: fmt.Sprintf("%q can't match items on %s: %s %s generated, so a row's value isn't known before it is written; "+
				"name the columns it is computed from instead", t, strings.Join(cols, ", "), strings.Join(g, ", "), verb)})
			continue
		}
		dups, err := rebuildMatch(r.ctx, r.tx, t)
		if err != nil {
			return err
		}
		if len(dups) > 0 {
			probs = append(probs, Problem{Path: path, Msg: duplicateText(t, cols, dups)})
		}
	}
	if len(probs) > 0 {
		return &MigrationError{Problems: probs}
	}
	return nil
}

// duplicateText lists the groups of rows that one match key would make
// one item.
func duplicateText(t string, cols []string, dups []DuplicateGroup) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%q can't match on %s: its rows hold %s that would be one item, compared folded. Merge or tell apart the rows of each group first, then try again:",
		t, strings.Join(cols, ", "), plural(len(dups), "group of rows", "groups of rows"))
	for i, g := range dups {
		if i == maxGroups {
			fmt.Fprintf(&b, " and %d more", len(dups)-i)
			break
		}
		fmt.Fprintf(&b, " rows %s (%q);", strings.Join(g.Rows, ", "), g.Key)
	}
	return strings.TrimSuffix(b.String(), ";")
}
