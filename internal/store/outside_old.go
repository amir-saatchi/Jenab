package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/limit"
	"github.com/amir-saatchi/jenab/internal/sqlworker"
)

// The tables of a project made before the marks (outside.go). Its change
// log says who wrote to each table, as it keeps an entry per write for good
// (SPEC 2.5):
//
//   - a run, an MCP client, and any source not known here: the table is
//     marked;
//   - the user, in a form or a dialog: it isn't;
//   - the agent (message:<id>): it depends on what the chat had read by
//     then, which chats.db knows. The table waits in _jenab_outside_check
//     for CheckOutside, and until that has run every table counts as marked.
//
// A table whose rows the log can't account for is marked.

// originUnknown is the source of a mark when the log doesn't tell it.
const originUnknown = "unknown"

// oldOutside is project.db format step 13. A log it can't read doesn't keep
// the project from opening: every table is marked then.
func oldOutside(tx *sql.Tx) error {
	tables, err := queryTx(tx, `SELECT name FROM sqlite_schema WHERE type = 'table'
		AND name NOT LIKE '\_jenab\_%' ESCAPE '\' AND name NOT LIKE 'sqlite\_%' ESCAPE '\' ORDER BY name`, nil, scanString)
	if err != nil || len(tables) == 0 {
		return err
	}
	h, err := readOrigins(tx, tables)
	if err != nil {
		return markOutside(tx, originUnknown, tables...)
	}
	for _, t := range tables {
		o := h.now[strings.ToLower(t)]
		switch {
		case o == nil:
		case o.outside != "":
			if err := markOutside(tx, o.outside, t); err != nil {
				return err
			}
		default:
			for src := range o.chats {
				if _, err := tx.Exec("INSERT OR IGNORE INTO "+sqlworker.OutsideCheck+" (table_name, source) SELECT ?1, ?2 WHERE NOT EXISTS (SELECT 1 FROM "+
					sqlworker.OutsideTable+" WHERE table_name = ?1)", t, string(src)); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// origin says where a table's rows came from.
type origin struct {
	known   bool               // the log has a write to it
	outside id.Source          // a writer from outside, or not known; "" for none
	chats   map[id.Source]bool // the messages that wrote to it
}

func (o *origin) add(src id.Source) {
	o.known = true
	switch src.Kind() {
	case "form", string(id.SourceUser):
	case "message":
		if o.chats == nil {
			o.chats = map[id.Source]bool{}
		}
		o.chats[src] = true
	default:
		if o.outside == "" {
			o.outside = src
		}
	}
}

// merge adds p's writers, and reports whether o had not all of them.
func (o *origin) merge(p *origin) bool {
	if p == nil {
		return false
	}
	n, out := len(o.chats), o.outside
	if p.outside != "" {
		o.add(p.outside)
	}
	for src := range p.chats {
		o.add(src)
	}
	return len(o.chats) != n || o.outside != out
}

// origins are where the rows of the agent tables came from, by table name
// in lower case, as the change log tells it.
type origins struct {
	now   map[string]*origin         // the tables as they are
	past  map[string]*origin         // all that ever went by a name, renamed and dropped tables too
	made  map[string]bool            // the tables whose create_table is in the log
	links map[string]map[string]bool // a table to the ones its keys follow (ON UPDATE CASCADE)
	lost  bool                       // a migration doesn't say what it did
}

// readOrigins follows the change log in order, through the renames and
// copies of migrations, to tables, the ones that are there now.
func readOrigins(tx *sql.Tx, tables []string) (*origins, error) {
	h := &origins{now: map[string]*origin{}, past: map[string]*origin{}, made: map[string]bool{}, links: map[string]map[string]bool{}}
	// An undo brings back only rows whose first write is in the log, and a
	// delete brings none.
	rows, err := tx.Query(`SELECT source, op, substr(target, 7), CASE op WHEN 'migrate' THEN after END FROM _jenab_changes
		WHERE (target LIKE 'table:%' OR op = 'migrate') AND op <> 'delete' AND source NOT LIKE 'undo:%' ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var src id.Source
		var op, table string
		var after sql.NullString
		if err := rows.Scan(&src, &op, &table, &after); err != nil {
			return nil, err
		}
		if op != "migrate" {
			h.add(table, src)
		} else if !h.migration(src, after.String) {
			h.lost = true
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, t := range tables {
		k := strings.ToLower(t)
		if o := h.now[k]; o != nil && o.known && h.made[k] && !h.lost {
			continue
		}
		var any bool
		if err := tx.QueryRow("SELECT EXISTS (SELECT 1 FROM " + quote(t) + ")").Scan(&any); err != nil {
			return nil, err
		}
		if any {
			h.add(t, originUnknown)
		}
	}
	// A write to a table changes the keys of the rows that follow it.
	for more := true; more; {
		more = false
		for child, parents := range h.links {
			for p := range parents {
				more = h.of(h.now, child).merge(h.past[p]) || more
				more = h.of(h.past, child).merge(h.past[p]) || more
			}
		}
	}
	return h, nil
}

func (h *origins) of(m map[string]*origin, table string) *origin {
	table = strings.ToLower(table)
	if m[table] == nil {
		m[table] = &origin{}
	}
	return m[table]
}

func (h *origins) add(table string, src id.Source) {
	h.of(h.now, table).add(src)
	h.of(h.past, table).add(src)
}

// migration follows one migration's steps (its change's after), and
// reports whether it could read them all.
func (h *origins) migration(src id.Source, after string) bool {
	var m struct {
		Steps []map[string]json.RawMessage `json:"steps"`
	}
	if json.Unmarshal([]byte(after), &m) != nil || len(m.Steps) == 0 {
		return false
	}
	ok := true
	for _, s := range m.Steps {
		str := func(k string) string {
			var v string
			_ = json.Unmarshal(s[k], &v)
			return v
		}
		t := str("table")
		switch str("op") {
		case "create_table":
			h.drop(t) // an earlier table of that name is gone
			h.made[strings.ToLower(t)] = true
			h.link(t, s["foreign_keys"])
		case "drop_table":
			h.drop(t)
		case "rename_table":
			h.move(str("from"), str("to"))
		case "widen_table":
			h.add(t, src)
			h.move(t, str("to"))
		case "insert_rows":
			h.add(t, src)
		case "rebuild_table":
			if len(s["mapping"]) > 0 {
				h.add(t, src)
			}
			h.link(t, s["foreign_keys"])
		case "add_column":
			var c struct {
				Default json.RawMessage `json:"default"`
			}
			_ = json.Unmarshal(s["column"], &c)
			if str("value") != "" || len(c.Default) > 0 {
				h.add(t, src)
			}
		case "copy_data":
			// The tables of the query may be gone, so SQLite can't list
			// them; one whose name is in its text counts as read.
			into, q := str("into"), strings.ToLower(str("from"))
			h.add(into, src)
			for name, o := range h.now {
				if hasName(q, name) {
					h.of(h.now, into).merge(o)
					h.of(h.past, into).merge(o)
				}
			}
		case "rename_column", "create_index", "drop_index", "annotate_column", "drop_column", "set_match_on":
			// No values.
		default:
			ok = false
		}
	}
	return ok
}

func (h *origins) drop(table string) {
	table = strings.ToLower(table)
	delete(h.now, table)
	delete(h.made, table)
	delete(h.links, table)
}

func (h *origins) move(from, to string) {
	from, to = strings.ToLower(from), strings.ToLower(to)
	if to == "" || from == to {
		return
	}
	o, made, links := h.of(h.now, from), h.made[from], h.links[from]
	h.drop(from)
	h.drop(to)
	h.now[to] = o
	h.of(h.past, to).merge(o)
	if made {
		h.made[to] = true
	}
	if links != nil {
		h.links[to] = links
	}
	for _, parents := range h.links {
		if parents[from] {
			parents[to] = true
		}
	}
}

// link adds the tables that a table's foreign keys follow. One that a
// rebuild takes away stays, for the rows changed before.
func (h *origins) link(table string, keys json.RawMessage) {
	var fks []struct {
		Table    string `json:"table"`
		OnUpdate string `json:"on_update"`
	}
	_ = json.Unmarshal(keys, &fks)
	table = strings.ToLower(table)
	for _, f := range fks {
		if !strings.EqualFold(f.OnUpdate, "cascade") {
			continue
		}
		if h.links[table] == nil {
			h.links[table] = map[string]bool{}
		}
		h.links[table][strings.ToLower(f.Table)] = true
	}
}

// hasName reports whether text has name as a whole word, as SQL reads
// words. Both are in lower case.
func hasName(text, name string) bool {
	part := func(c byte) bool {
		return c == '_' || c == '$' || c >= 0x80 || c >= '0' && c <= '9' || c >= 'a' && c <= 'z'
	}
	for at := 0; name != ""; {
		i := strings.Index(text[at:], name)
		if i < 0 {
			break
		}
		i += at
		end := i + len(name)
		if (i == 0 || !part(text[i-1])) && (end == len(text) || !part(text[end])) {
			return true
		}
		at = i + 1
	}
	return false
}

// OldTables are the tables that had rows from outside, by every name they
// went by, as far as CheckOutside knows them.
type OldTables struct {
	names []string // in lower case
	all   bool     // the log can't tell which
}

// OldTablesOf returns the tables names.
func OldTablesOf(names ...string) OldTables {
	var o OldTables
	for _, n := range names {
		o.names = append(o.names, strings.ToLower(n))
	}
	return o
}

// Any reports whether there are any.
func (o OldTables) Any() bool { return o.all || len(o.names) > 0 }

// Named reports whether text, such as a query, has the name of one.
func (o OldTables) Named(text string) bool {
	text = strings.ToLower(text)
	return o.all || slices.ContainsFunc(o.names, func(n string) bool { return hasName(text, n) })
}

// CheckOutside finishes what format step 13 left open in an old project:
// ask tells which of srcs, the messages that wrote to tables, had outside
// data to write from. It is asked again while it finds some, as another
// message can have read the tables those wrote to. Then the tables they
// wrote are marked and the check is over, in one write. If it fails or is
// cut off before, nothing has changed, and the next call starts over.
func (p *ProjectDB) CheckOutside(ctx context.Context, ask func(ctx context.Context, srcs []id.Source, old OldTables) ([]id.Source, error)) error {
	marked, pending, err := p.OutsideTables(ctx)
	if err != nil || !pending {
		return err
	}
	h, err := readTx(ctx, p.DB, func(tx *sql.Tx) (*origins, error) { return readOrigins(tx, nil) })
	if err != nil {
		return err
	}
	left := map[id.Source]bool{}
	for _, o := range h.past {
		maps.Copy(left, o.chats)
	}
	// The table itself, should the log have changed since.
	srcs, err := Query(ctx, p.DB, "SELECT DISTINCT source FROM "+sqlworker.OutsideCheck, nil, scanString)
	if err != nil {
		return err
	}
	for _, s := range srcs {
		left[id.Source(s)] = true
	}
	outside := map[id.Source]bool{}
	for len(left) > 0 {
		old := OldTablesOf(marked...)
		old.all = h.lost
		for name, o := range h.past {
			if o.outside != "" || slices.ContainsFunc(slices.Collect(maps.Keys(o.chats)), func(s id.Source) bool { return outside[s] }) {
				old.names = append(old.names, name)
			}
		}
		found, err := ask(ctx, slices.Sorted(maps.Keys(left)), old)
		if err != nil {
			return err
		}
		n := len(left)
		for _, s := range found {
			outside[s] = true
			delete(left, s)
		}
		if len(left) == n {
			break
		}
	}
	list, err := json.Marshal(slices.AppendSeq([]id.Source{}, maps.Keys(outside)))
	if err != nil {
		return err
	}
	_, err = Do(ctx, p.DB, limit.Background, func(tx *sql.Tx) (struct{}, error) {
		if _, err := tx.Exec("INSERT OR IGNORE INTO "+sqlworker.OutsideTable+" (table_name, since, source) SELECT table_name, ?, min(source) FROM "+
			sqlworker.OutsideCheck+" WHERE source IN (SELECT value FROM json_each(?)) GROUP BY table_name", formatTime(time.Now()), string(list)); err != nil {
			return struct{}{}, err
		}
		_, err := tx.Exec("DELETE FROM " + sqlworker.OutsideCheck)
		return struct{}{}, err
	})
	return err
}
