package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	"github.com/amir-saatchi/jenab/internal/id"
)

// ChangeEntry is one change of the change log as a list shows it, such as
// the project's changes from other apps (SPEC 8.12).
type ChangeEntry struct {
	ID     id.Change `json:"id"`
	At     time.Time `json:"at"`
	Source id.Source `json:"source"`
	Target string    `json:"target"` // table:<name>, view:<id>, memory:project/<section>, schema, …
	Op     string    `json:"op"`
	// Inserted, Updated and Deleted count its rows, from its row entries,
	// or from the counts the cleanup kept (2.5).
	Inserted int `json:"inserted,omitempty"`
	Updated  int `json:"updated,omitempty"`
	Deleted  int `json:"deleted,omitempty"`
	// Undos is how many undos and redos its chain has had: odd is undone,
	// even is in effect (2.6).
	Undos int `json:"undos,omitempty"`
}

// Undone reports whether the change's latest undo left it undone.
func (e ChangeEntry) Undone() bool { return e.Undos%2 == 1 }

// ChangesFrom lists the changes whose source is of kind (kind or
// kind:<id>), the newest first, at most max (0 is 200). Undos aren't
// listed on their own: each change says how many its chain had.
func (p *ProjectDB) ChangesFrom(ctx context.Context, kind string, max int) ([]ChangeEntry, error) {
	if max <= 0 {
		max = 200
	}
	return readTx(ctx, p.DB, func(tx *sql.Tx) ([]ChangeEntry, error) {
		// source >= 'kind:' AND source < 'kind;' is the kind:<id> range,
		// which the source index reads.
		out, err := queryTx(tx, `SELECT id, at, source, target, op, after FROM _jenab_changes
			WHERE source = ? OR (source >= ? AND source < ?)
			ORDER BY at DESC, rowid DESC LIMIT ?`, []any{kind, kind + ":", kind + ";", max},
			func(r *sql.Rows) (ChangeEntry, error) {
				var e ChangeEntry
				var at string
				var after sql.NullString
				if err := r.Scan(&e.ID, &at, &e.Source, &e.Target, &e.Op, &after); err != nil {
					return e, err
				}
				var err error
				e.At, err = parseTime(at)
				if after.Valid && strings.HasPrefix(after.String, "{") {
					// After the cleanup, after holds the row counts by kind.
					var n map[string]int
					if json.Unmarshal([]byte(after.String), &n) == nil {
						e.Inserted, e.Updated, e.Deleted = n[rowInserted], n[rowUpdated], n[rowDeleted]
					}
				}
				return e, err
			})
		if err != nil {
			return nil, err
		}
		for i := range out {
			e := &out[i]
			if e.Inserted+e.Updated+e.Deleted == 0 {
				counts, err := queryTx(tx, `SELECT kind, count(*) FROM _jenab_change_rows WHERE change_id = ? GROUP BY kind`,
					[]any{string(e.ID)}, func(r *sql.Rows) ([2]any, error) {
						var k string
						var n int
						err := r.Scan(&k, &n)
						return [2]any{k, n}, err
					})
				if err != nil {
					return nil, err
				}
				for _, c := range counts {
					switch n := c[1].(int); c[0].(string) {
					case rowInserted:
						e.Inserted = n
					case rowUpdated:
						e.Updated = n
					case rowDeleted:
						e.Deleted = n
					}
				}
			}
			// The chain: each undo or redo has the source undo:<the one
			// before>.
			if err := tx.QueryRow(`WITH RECURSIVE chain(id, depth) AS (
					SELECT ?, 0
					UNION ALL
					SELECT c.id, chain.depth + 1 FROM _jenab_changes c JOIN chain ON c.source = 'undo:' || chain.id
				) SELECT max(depth) FROM chain`, string(e.ID)).Scan(&e.Undos); err != nil {
				return nil, err
			}
		}
		return out, nil
	})
}
