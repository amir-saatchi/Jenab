package store

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/limit"
)

var (
	// ErrUndoConflict is an undo that later changes stand in the way of.
	// Nothing was changed; UndoResult.Conflicts lists them, and the caller
	// may skip them or give up (SPEC 2.6). It matches ErrConflict.
	ErrUndoConflict = fmt.Errorf("%w: later changes touch what the undo would revert", ErrConflict)
	// ErrUndoWindow is an undo of changes whose row entries the cleanup has
	// dropped, or is dropping: they are history only (SPEC 2.6).
	ErrUndoWindow = errors.New("store: the changes are past the undo window")
	// ErrNothingToUndo is an undo or a redo that finds nothing to revert.
	ErrNothingToUndo = errors.New("store: nothing to undo")
)

// UndoItem is one thing an undo reverts, as _jenab_change_rows names it:
// a row of an agent table by its primary key in SQLite's json_array form,
// or an internal target such as an object (_jenab_objects, object:<key>)
// or a chat's role (RoleItem).
type UndoItem struct {
	Table string `json:"table"`
	Key   string `json:"key"`
}

func itemOf(e undoEntry) UndoItem { return UndoItem{e.table, e.key} }

// ConflictReason says why an item stops an undo.
type ConflictReason string

const (
	ConflictChanged     ConflictReason = "changed"     // a later change touched it
	ConflictCascade     ConflictReason = "cascade"     // reverting it would make foreign keys change Reached, which the undo doesn't cover
	ConflictReferenced  ConflictReason = "referenced"  // Reached refers to it, or it refers to a row that is gone
	ConflictSchema      ConflictReason = "schema"      // its table or a column of it is gone
	ConflictConstraint  ConflictReason = "constraint"  // putting it back breaks a constraint
	ConflictUnsupported ConflictReason = "unsupported" // this kind of target can't be undone yet
)

// UndoConflict is an item the undo can't revert as things are.
type UndoConflict struct {
	Item    UndoItem       `json:"item"`
	Reason  ConflictReason `json:"reason"`
	Change  id.Change      `json:"change,omitempty"` // the later change, for ConflictChanged
	Source  id.Source      `json:"source,omitempty"` // who made it
	At      *time.Time     `json:"at,omitempty"`
	Reached *UndoItem      `json:"reached,omitempty"` // the other row, for ConflictCascade and ConflictReferenced
	Detail  string         `json:"detail,omitempty"`
	// Name is what the user calls Item when its key doesn't say it, as a
	// saved link's title or host for the key link:<id>.
	Name string `json:"name,omitempty"`
}

// UndoOptions adjust an undo.
type UndoOptions struct {
	// Redo reverts the undo of the changes instead, putting them back.
	Redo bool `json:"redo"`
	// Skip lists items, from an earlier ErrUndoConflict, that the user
	// chose to leave as they are. The rest is reverted.
	Skip []UndoItem `json:"skip,omitempty"`
	// Check runs the undo and rolls it back, to see what it would do.
	Check bool `json:"check,omitempty"`
}

// TableRows is how many rows of one table an undo reverts.
type TableRows struct {
	Table string `json:"table"` // as _jenab_change_rows names it
	Rows  int    `json:"rows"`
}

// UndoPlan is what an undo or a redo reverts.
type UndoPlan struct {
	Changes int         `json:"changes"` // change entries
	Rows    []TableRows `json:"rows"`    // distinct rows per table, objects too
	Past    bool        `json:"past"`    // some are past the undo window, so it is refused
	Entries int         `json:"entries"` // row entries, as MaxUndoEntries counts them
	TooBig  bool        `json:"too_big"` // over MaxUndoEntries, so it is refused
}

// UndoAction is the newest undo or redo among a set's changes: when, and
// which way. The items it left as they were, skipped, are those in the
// other state. A turn's changes are in three databases, so the turn's
// newest action is the newest of theirs (SPEC 2.6).
type UndoAction struct {
	At   string `json:"at"`   // as the change log has it, so it orders as text
	Redo bool   `json:"redo"` // it put items back; else it undid them
}

// newer returns the newer of a and b; nil is older than any.
func (a *UndoAction) newer(b *UndoAction) *UndoAction {
	if a == nil || (b != nil && b.At > a.At) {
		return b
	}
	return a
}

// UndoState is what Undo and Redo would do now for a set of sources.
type UndoState struct {
	Undo       UndoPlan    `json:"undo"` // nothing when Changes is 0
	Redo       UndoPlan    `json:"redo"`
	Migrations int         `json:"migrations"`     // migrations among the changes; undo leaves them (SPEC 2.6)
	Last       *UndoAction `json:"last,omitempty"` // nil when none was undone
}

// UndoResult says what an undo did, or with ErrUndoConflict what stands in
// its way.
type UndoResult struct {
	Plan       UndoPlan       `json:"plan"`
	Reverted   []id.Change    `json:"reverted"`             // the changes reverted
	Written    []id.Change    `json:"written"`              // the undo's own entries, one per reverted change
	Skipped    []UndoItem     `json:"skipped,omitempty"`    // items left as they are
	Migrations []id.Change    `json:"migrations,omitempty"` // migrations kept
	Conflicts  []UndoConflict `json:"conflicts,omitempty"`  // the first MaxUndoConflicts
	// MoreConflicts counts the conflicts past the ones listed.
	MoreConflicts int `json:"more_conflicts,omitempty"`
	// Configs are the views and pages it put back, as OnConfigs gets them.
	Configs []ConfigChange `json:"configs,omitempty"`
	// Links tells that it put saved links back, as OnLinks gets it.
	Links bool `json:"links,omitempty"`
}

// internalNouns name the internal targets in a summary.
var internalNouns = map[string][2]string{
	"_jenab_objects": {"file", "files"},
	RoleItem:         {"chat role", "chat roles"},
	memoryTable:      {"project memory section", "project memory sections"},
	UserMemoryItem:   {"user memory section", "user memory sections"},
	viewTable:        {"view", "views"},
	pageTable:        {"page", "pages"},
	pipelineTable:    {"pipeline", "pipelines"},
	linksTable:       {"saved link", "saved links"},
}

// Summary is the plan in a few words, e.g. "12 rows in btc_prices, 1 file".
func (p UndoPlan) Summary() string { return p.summary(func(s string) string { return s }) }

// Display is Summary for the UI: each table name sits in a first-strong
// bidi isolate, so a right-to-left name keeps the sentence in order. The
// model gets Summary, without them, so it doesn't copy them into SQL.
func (p UndoPlan) Display() string { return p.summary(isolate) }

func (p UndoPlan) summary(name func(string) string) string {
	var parts []string
	for _, t := range p.Rows {
		if n, ok := internalNouns[t.Table]; ok {
			parts = append(parts, plural(t.Rows, n[0], n[1]))
		} else {
			parts = append(parts, plural(t.Rows, "row", "rows")+" in "+name(t.Table))
		}
	}
	return strings.Join(parts, ", ")
}

// isolate wraps s in a first-strong bidi isolate (U+2068 ... U+2069).
func isolate(s string) string { return "⁨" + s + "⁩" }

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// undoDeferFK runs undo with PRAGMA defer_foreign_keys = ON, because rows
// on a cycle of foreign keys have no order that puts them back one by one
// (P2-02). Tests turn it off to check that the order alone works.
var undoDeferFK = true

// undoChange is a change of a chain (undoChain): its base, a change from
// one of the sources, or an undo of the change before it, with the source
// undo:<change_id>.
type undoChange struct {
	id            id.Change
	target, op    string
	at            string
	before, after sql.NullString
	depth         int // its place in the chain, the base 0
	// flipped is, for a change an undo reverts, how many of the undos up
	// to it, itself included, flipped the item (versionEffect).
	flipped int
	baseOp  string
	base    [2]sql.NullString // the base change's before and after
}

// versionEffect says what reverting c does to the object's versions: -1
// drops the version the change added, +1 brings back one an undo dropped,
// 0 leaves them. Only a save adds a version; each undo in the chain that
// flipped the object flips the effect of the change it reverts.
func (c undoChange) versionEffect() (int, error) {
	if c.baseOp != "save" {
		return 0, nil
	}
	before, err := parseRev(c.base[0])
	if err != nil {
		return 0, err
	}
	after, err := parseRev(c.base[1])
	if err != nil {
		return 0, err
	}
	if after == nil || (before != nil && after.Version == before.Version) {
		return 0, nil
	}
	if c.flipped%2 == 1 {
		return 1, nil
	}
	return -1, nil
}

// undoEntry is a row entry of a change being reverted.
type undoEntry struct {
	rowid  int64
	change id.Change
	table  string
	key    string
	kind   string
	before sql.NullString
}

func sourcesJSON(sources []id.Source) string {
	b, _ := json.Marshal(sources)
	return string(b)
}

func idsJSON(ids []id.Change) string {
	b, _ := json.Marshal(ids)
	return string(b)
}

// undoBase picks the changes an undo starts from: those whose source is
// one of srcs, or whose ID is one of ids (JSON arrays).
type undoBase struct {
	srcs, ids string
	run       bool // a source is a run:<id>, for UndoTooBigError
}

func bySources(sources []id.Source) undoBase {
	b := undoBase{srcs: sourcesJSON(sources), ids: "[]"}
	for _, s := range sources {
		b.run = b.run || s.Kind() == "run"
	}
	return b
}

// opUndoPart is the op of a partial undo entry, one chunk of a chunked
// undo (RevertRun): it flips only the items it has row entries for (their
// writes, or rowFlipped), where a whole undo ("undo") flips every item of
// the chain but those it has a rowSkipped entry for. So a chunk writes
// entries for its own items only, however many the chain has.
const opUndoPart = "undo_part"

// undoChain is a base change and its undos, each an undo of the one
// before. Each undo flips the base's items it reverts, and writes a
// rowSkipped entry for each item it leaves as it is (a partial undo,
// opUndoPart, names the items it flips instead), so every item has its
// own state: in effect after an even number of flips, undone after an odd
// one. A turn whose items are in both states is partly undone; an
// undo reverts the items in effect, a redo the undone ones (SPEC 2.6).
type undoChain struct {
	levels []*undoChange // by depth; the last is the tip
	items  []*chainItem  // in the order of their first entry
}

func (c *undoChain) tip() *undoChange { return c.levels[len(c.levels)-1] }

// past reports whether the cleanup reached the chain (watermark mark): its
// base, the oldest of its changes, is at or below it. The cleanup drops
// all of a change's row entries, rowSkipped ones too, so once it reaches a
// level the items' states can't be told; the whole chain is history.
func (c *undoChain) past(mark string) bool { return mark != "" && string(c.levels[0].id) <= mark }

// chainItem is an item of a chain and its entries in the chain's changes.
type chainItem struct {
	item    UndoItem
	entries []itemEntry
	flips   int // the chain's undos that flipped it
	last    int // the depth of the newest change that flipped it, the base included
}

type itemEntry struct {
	rowid int64
	depth int
	kind  string
}

// mark reports whether the entry only marks the item's state (rowSkipped,
// rowFlipped): it has nothing to revert.
func (e itemEntry) mark() bool { return e.kind == rowSkipped || e.kind == rowFlipped }

// undone reports whether the item is undone now.
func (it *chainItem) undone() bool { return it.flips%2 == 1 }

// revert lists the item's entries an undo or a redo reverts: those of the
// newest change that flipped it. None means that change found the item
// as it wanted it and wrote nothing, so there is nothing to put back.
func (it *chainItem) revert() []int64 {
	var out []int64
	for _, e := range it.entries {
		if e.depth == it.last && !e.mark() {
			out = append(out, e.rowid)
		}
	}
	return out
}

// undoChains returns the chains from the base, oldest base first. A user
// memory edit's pointer (LogUserMemory) is left out: user memory is
// undone in registry.db. Migrations' markers are no items.
func undoChains(tx *sql.Tx, b undoBase) ([]*undoChain, error) { return undoChainsOf(tx, b, nil) }

// undoChainsOf is undoChains for one chunk of a chunked undo (part, nil
// for all): only the chains that have one of part's items, and the
// item-less chains part.bare names, with only part's items' entries. Its
// work is bounded by the chunk, not the run: the plan gives each item's
// chains by their bases (part.bases) and the chains' levels are walked
// down from those bases. Each item's entries are then found in
// _jenab_change_rows_key alone, which holds the key, change_id and rowid:
// an item's entries in other runs and turns are passed over in the index
// without reading their rows, so a row with a long history costs an
// index scan, and nothing of it is loaded.
func undoChainsOf(tx *sql.Tx, b undoBase, part *undoPart) ([]*undoChain, error) {
	type level struct {
		base id.Change
		c    undoChange
	}
	type row struct {
		rowid      int64
		change     id.Change
		table, key string
		kind       string
	}
	scanRow := func(r *sql.Rows) (row, error) {
		var x row
		return x, r.Scan(&x.rowid, &x.change, &x.table, &x.key, &x.kind)
	}
	var rows []row
	bases, args := "", []any{b.srcs, b.ids}
	if part != nil {
		var triples [][3]string
		set := map[id.Change]bool{}
		for _, it := range part.items {
			for _, c := range part.bases[it] {
				triples = append(triples, [3]string{it.Table, it.Key, string(c)})
				set[c] = true
			}
		}
		tj, err := json.Marshal(triples)
		if err != nil {
			return nil, err
		}
		// The levels are a filter (+), not searched one by one: a chunk's
		// earlier siblings each add a partial level to the chain, which
		// holds none of this chunk's items, and one search per item per
		// level grew with the chunks done.
		if len(triples) > 0 {
			if rows, err = queryTx(tx, `WITH RECURSIVE
				m(t, k, base) AS (SELECT value ->> 0, value ->> 1, value ->> 2 FROM json_each(?1)),
				bases(id) AS (SELECT DISTINCT base FROM m),
				chain(base, id) AS (SELECT id, id FROM bases
					UNION ALL
					SELECT chain.base, c.id FROM chain JOIN _jenab_changes c ON c.source = 'undo:' || chain.id),
				items(t, k) AS (SELECT DISTINCT t, k FROM m)
				SELECT r.rowid, r.change_id, r.table_name, r.row_key, r.kind
				FROM items CROSS JOIN _jenab_change_rows k INDEXED BY _jenab_change_rows_key
					ON k.table_name = items.t AND k.row_key = items.k AND +k.change_id IN (SELECT id FROM chain)
				CROSS JOIN _jenab_change_rows r ON r.rowid = k.rowid
				ORDER BY r.rowid`, []any{string(tj)}, scanRow); err != nil {
				return nil, err
			}
		}
		for c := range part.bare {
			set[c] = true
		}
		if len(set) == 0 {
			return nil, nil
		}
		bases = "id IN (SELECT value FROM json_each(?3)) AND "
		args = append(args, idsJSON(slices.Sorted(maps.Keys(set))))
	}
	ls, err := queryTx(tx, `WITH RECURSIVE chain(base, id, depth) AS (
			SELECT id, id, 0 FROM _jenab_changes
				WHERE `+bases+`(source IN (SELECT value FROM json_each(?1)) OR id IN (SELECT value FROM json_each(?2)))
					AND target NOT LIKE 'memory:user/%'
			UNION ALL
			SELECT chain.base, c.id, chain.depth + 1 FROM chain JOIN _jenab_changes c ON c.source = 'undo:' || chain.id)
		SELECT chain.base, c.id, c.target, c.op, c.at, c.before, c.after, chain.depth, b.op, b.before, b.after
		FROM chain JOIN _jenab_changes c ON c.id = chain.id JOIN _jenab_changes b ON b.id = chain.base
		ORDER BY chain.base, chain.depth`, args, func(r *sql.Rows) (level, error) {
		var l level
		c := &l.c
		return l, r.Scan(&l.base, &c.id, &c.target, &c.op, &c.at, &c.before, &c.after, &c.depth, &c.baseOp, &c.base[0], &c.base[1])
	})
	if err != nil || len(ls) == 0 {
		return nil, err
	}
	var chains []*undoChain
	of := map[id.Change]*undoChain{}
	depth := map[id.Change]int{}
	ids := make([]id.Change, len(ls))
	for i, l := range ls {
		ch := of[l.base]
		if ch == nil {
			ch = &undoChain{}
			of[l.base] = ch
			chains = append(chains, ch)
		}
		c := l.c
		ch.levels = append(ch.levels, &c)
		of[c.id], depth[c.id], ids[i] = ch, c.depth, c.id
	}
	if part == nil {
		if rows, err = queryTx(tx, `SELECT rowid, change_id, table_name, row_key, kind FROM _jenab_change_rows
			WHERE change_id IN (SELECT value FROM json_each(?)) ORDER BY rowid`, []any{idsJSON(ids)}, scanRow); err != nil {
			return nil, err
		}
	}
	at := map[*undoChain]map[UndoItem]*chainItem{}
	for _, x := range rows {
		if x.kind == rowMigrated || x.kind == rowMigratedKept {
			continue
		}
		ch := of[x.change]
		if ch == nil {
			continue // a change of another run or turn that touched the item
		}
		m := at[ch]
		if m == nil {
			m = map[UndoItem]*chainItem{}
			at[ch] = m
		}
		u := UndoItem{x.table, x.key}
		it := m[u]
		if it == nil {
			it = &chainItem{item: u}
			m[u] = it
			ch.items = append(ch.items, it)
		}
		it.entries = append(it.entries, itemEntry{x.rowid, depth[x.change], x.kind})
	}
	for _, ch := range chains {
		for _, it := range ch.items {
			skipped, named := map[int]bool{}, map[int]bool{}
			for _, e := range it.entries {
				if e.kind == rowSkipped {
					skipped[e.depth] = true
				} else {
					named[e.depth] = true
				}
			}
			it.flips, it.last = 0, 0
			for d := 1; d < len(ch.levels); d++ {
				if ch.levels[d].flips(skipped[d], named[d]) {
					it.flips++
					it.last = d
				}
			}
		}
	}
	return chains, nil
}

// flips reports whether the undo c flipped an item that has a rowSkipped
// entry in it (skipped) or another entry (named): a whole undo flips every
// item it didn't skip, a partial one (opUndoPart) only those it names.
func (c *undoChange) flips(skipped, named bool) bool {
	if c.op == opUndoPart {
		return named && !skipped
	}
	return !skipped
}

// lastAction is the newest undo or redo among the chains: the newest
// level that flipped an item, or, in a chain with no items, any level. A
// level that flipped none, as an undo before TASK-022 that skipped all
// (skipEntries), is passed over. A chain past the watermark mark is
// history, so it has none.
func lastAction(chains []*undoChain, mark string) *UndoAction {
	var newest *undoChange
	var undone bool
	for _, ch := range chains {
		if ch.past(mark) {
			continue
		}
		for d := len(ch.levels) - 1; d > 0; d-- {
			l := ch.levels[d]
			if newest != nil && l.id <= newest.id {
				break
			}
			if len(ch.items) == 0 {
				newest, undone = l, d%2 == 1
				break
			}
			if i := slices.IndexFunc(ch.items, func(it *chainItem) bool { return it.last == d }); i >= 0 {
				newest, undone = l, ch.items[i].undone()
				break
			}
		}
	}
	if newest == nil {
		return nil
	}
	return &UndoAction{At: newest.at, Redo: !undone}
}

// cleanedTo is the cleanup's watermark: changes at or below it are past
// the undo window.
func cleanedTo(tx *sql.Tx) (string, error) {
	var mark string
	err := tx.QueryRow(`SELECT value FROM _jenab_meta WHERE key = ?`, metaCleanedTo).Scan(&mark)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return mark, err
}

// pickedChain is a chain an undo or a redo reverts, with the items it
// reverts.
type pickedChain struct {
	*undoChain
	items []*chainItem
}

// pick returns the chains an undo (redo false) or a redo reverts: those
// with items in effect, or undone, and those with no items whose last
// undo, if any, left them in effect, or undone. Migrations are never
// reverted; it lists them apart.
func pick(chains []*undoChain, redo bool) (out []pickedChain, migrations []id.Change) {
	for _, ch := range chains {
		if ch.levels[0].baseOp == "migrate" {
			migrations = append(migrations, ch.levels[0].id)
			continue
		}
		p := pickedChain{undoChain: ch}
		for _, it := range ch.items {
			if it.undone() == redo {
				p.items = append(p.items, it)
			}
		}
		if len(p.items) > 0 || (len(ch.items) == 0 && (ch.tip().depth%2 == 1) == redo) {
			out = append(out, p)
		}
	}
	return out, migrations
}

// planOf counts the items of cs by table, less skip. Every chain counts,
// even one with no items, such as an update that left its rows as they
// were: reverting it still flips it, so the turn's state is the same for
// all its changes.
func planOf(cs []pickedChain, mark string, skip map[UndoItem]bool) UndoPlan {
	var p UndoPlan
	type item struct {
		it    UndoItem
		first int64
	}
	var all []item
	seen := map[UndoItem]bool{}
	for _, c := range cs {
		if c.past(mark) {
			p.Past = true
		}
		for _, it := range c.items {
			p.Entries += len(it.revert())
			if !seen[it.item] && !skip[it.item] {
				seen[it.item] = true
				all = append(all, item{it.item, it.entries[0].rowid})
			}
		}
	}
	p.TooBig = p.Entries > maxUndoEntries
	slices.SortStableFunc(all, func(a, b item) int { return cmp.Compare(a.first, b.first) })
	at := map[string]int{}
	for _, x := range all {
		i, ok := at[x.it.Table]
		if !ok {
			i = len(p.Rows)
			at[x.it.Table] = i
			p.Rows = append(p.Rows, TableRows{Table: x.it.Table})
		}
		p.Rows[i].Rows++
	}
	p.Changes = len(cs)
	return p
}

// UndoState says what Undo and Redo would revert now for the changes from
// sources: the message:<id> of a turn's messages, or a run:<id>. A partly
// undone turn has both.
func (p *ProjectDB) UndoState(ctx context.Context, sources []id.Source) (UndoState, error) {
	return readTx(ctx, p.DB, func(tx *sql.Tx) (UndoState, error) {
		var s UndoState
		if len(sources) == 0 {
			return s, nil
		}
		chains, err := undoChains(tx, bySources(sources))
		if err != nil {
			return s, err
		}
		mark, err := cleanedTo(tx)
		if err != nil {
			return s, err
		}
		undo, migrations := pick(chains, false)
		redo, _ := pick(chains, true)
		s.Migrations = len(migrations)
		s.Undo, s.Redo = planOf(undo, mark, nil), planOf(redo, mark, nil)
		s.Last = lastAction(chains, mark)
		return s, nil
	})
}

// Undo reverts every change from sources, the message:<id> of a turn's
// messages or a run:<id> (SPEC 2.6), as one interactive write request in
// one transaction, so a crash leaves the whole undo or none of it.
//
//   - Row entries are reverted newest first, by their rowid, never by
//     change: the chunks of different requests take turns. An inserted row
//     is deleted, an updated or deleted one gets its before-image back.
//     Objects return to their revision before the change.
//   - The writes go the typed way, so foreign-key actions are followed and
//     logged, with PRAGMA defer_foreign_keys = ON. The object_ref check is
//     skipped: the row held the key once.
//   - Conflicts stop it before anything is kept: a later change to an
//     item, an action that would reach a row outside the undo, a row
//     outside it that still refers to a row it removes, a row it puts back
//     whose parent is gone, a table or column that is gone, a constraint.
//     The result lists them with ErrUndoConflict; o.Skip leaves them out.
//   - Changes past the cleanup's watermark are refused (ErrUndoWindow).
//   - Migrations are left as they are and listed (SPEC 2.6).
//   - Each reverted change gets its own entry with the source
//     undo:<change_id>, so Undo with o.Redo puts it back, and undoing again
//     after a redo reverts the redo.
func (p *ProjectDB) Undo(ctx context.Context, sources []id.Source, o UndoOptions) (UndoResult, error) {
	if len(sources) == 0 {
		return UndoResult{}, ErrNothingToUndo
	}
	for _, s := range sources {
		if err := checkSource(s); err != nil {
			return UndoResult{}, err
		}
	}
	var res UndoResult // kept outside, so a rolled-back undo still reports
	_, err := doThen(ctx, p.DB, limit.Interactive, func(tx *sql.Tx) (struct{}, error) {
		res = UndoResult{}
		err := undoTx(tx, bySources(sources), o, &res)
		if err == nil && o.Check {
			err = errChecked
		}
		return struct{}{}, err
	}, func(struct{}) {
		p.configsChanged(res.Configs)
		p.linksChanged(res.Links)
		p.tablesChanged(undoTables(res))
	}) // a check rolls back, so it sends nothing
	if errors.Is(err, errChecked) {
		err = nil
	}
	return res, err
}

// UndoChange is Undo for one change, by its ID, such as a memory edit from
// its chip (SPEC 3.3).
func (p *ProjectDB) UndoChange(ctx context.Context, c id.Change, o UndoOptions) (UndoResult, error) {
	return p.UndoChanges(ctx, []id.Change{c}, o)
}

// UndoChanges is Undo for the changes cs, by their IDs, in one
// transaction, such as a Refresh memory batch from its chip (SPEC 3.5).
func (p *ProjectDB) UndoChanges(ctx context.Context, cs []id.Change, o UndoOptions) (UndoResult, error) {
	if len(cs) == 0 {
		return UndoResult{}, ErrNothingToUndo
	}
	var res UndoResult
	_, err := doThen(ctx, p.DB, limit.Interactive, func(tx *sql.Tx) (struct{}, error) {
		res = UndoResult{}
		err := undoTx(tx, undoBase{srcs: "[]", ids: idsJSON(cs)}, o, &res)
		if err == nil && o.Check {
			err = errChecked
		}
		return struct{}{}, err
	}, func(struct{}) {
		p.configsChanged(res.Configs)
		p.linksChanged(res.Links)
		p.tablesChanged(undoTables(res))
	})
	if errors.Is(err, errChecked) {
		err = nil
	}
	return res, err
}

// errChecked rolls back an undo run with Check.
var errChecked = errors.New("store: undo checked")

func undoTx(tx *sql.Tx, b undoBase, o UndoOptions, res *UndoResult) error {
	return undoChunk(tx, b, o, res, nil)
}

// undoPrep is an undo prepared in its transaction: the chains it reverts,
// their entries newest first, and what it leaves.
type undoPrep struct {
	u    *undoRun
	cs   []pickedChain
	es   []undoEntry
	own  []id.Change
	skip map[UndoItem]bool // what the user skips, widened
}

// undoPart is one chunk of a chunked undo (RevertRun): the items it
// reverts, and whether it flips the chains that have no items. Only those
// items' row entries are read, so the chunk's work is bounded by its size,
// not by the run's. Its undo entries are partial (opUndoPart): they flip
// only the items they name, so the items left for later chunks need no
// entry.
type undoPart struct {
	items []UndoItem
	bases map[UndoItem][]id.Change // the chains each item is in, by their bases, as the plan found them
	bare  map[id.Change]bool       // the item-less chains to flip, by their base
}

// prepareUndo picks what an undo reverts: every item of the changes, or
// with part only part's items (the size cap, MaxUndoEntries, doesn't apply
// then).
func prepareUndo(tx *sql.Tx, b undoBase, o UndoOptions, res *UndoResult, part *undoPart) (*undoPrep, error) {
	if undoDeferFK {
		if _, err := tx.Exec("PRAGMA defer_foreign_keys = ON"); err != nil { // ends with the transaction
			return nil, err
		}
	}
	var chains []*undoChain
	var err error
	if part == nil {
		chains, err = undoChains(tx, b)
	} else {
		chains, err = undoChainsOf(tx, b, part)
		// A chain none of whose items are the chunk's isn't touched. One
		// with no items at all (an update that matched no row) flips with
		// the first chunk only (part.bare, set for chunk 0): it has nothing
		// a later chunk could revert, and its state is its depth's parity
		// (pick), which that one flip turns. After a stop, RevertRun plans
		// again from the chains as they are: a bare chain that flipped
		// reads as reverted and isn't picked, one that didn't is picked and
		// flips with the next first chunk.
		chains = slices.DeleteFunc(chains, func(ch *undoChain) bool { return len(ch.items) == 0 && !part.bare[ch.levels[0].id] })
	}
	if err != nil {
		return nil, err
	}
	mark, err := cleanedTo(tx)
	if err != nil {
		return nil, err
	}
	cs, migrations := pick(chains, o.Redo)
	if !o.Redo {
		res.Migrations = migrations
	}
	skip := map[UndoItem]bool{}
	for _, it := range o.Skip {
		skip[it] = true
	}
	res.Plan = planOf(cs, mark, skip)
	if res.Plan.Past {
		return nil, fault("%w", ErrUndoWindow)
	}
	if part != nil {
		res.Plan.TooBig = false
	}
	if res.Plan.TooBig {
		return nil, &UndoTooBigError{Rows: res.Plan.Entries, Max: maxUndoEntries, Run: b.run}
	}
	if len(cs) == 0 {
		return nil, fault("%w", ErrNothingToUndo)
	}
	u, own, rowids, err := newUndoRun(tx, cs, skip)
	if err != nil {
		return nil, err
	}
	rj, err := json.Marshal(rowids)
	if err != nil {
		return nil, err
	}
	es, err := queryTx(tx, `SELECT rowid, change_id, table_name, row_key, kind, before FROM _jenab_change_rows
		WHERE rowid IN (SELECT value FROM json_each(?)) ORDER BY rowid DESC`, []any{string(rj)}, func(r *sql.Rows) (undoEntry, error) {
		var e undoEntry
		return e, r.Scan(&e.rowid, &e.change, &e.table, &e.key, &e.kind, &e.before)
	})
	if err != nil {
		return nil, err
	}
	if widen(skip, es, u.changes) {
		res.Plan = planOf(cs, mark, skip)
		if part != nil {
			res.Plan.TooBig = false
		}
	}
	for _, e := range es {
		if f, ok := u.first[e.change]; !ok || e.rowid < f {
			u.first[e.change] = e.rowid
		}
		if it := itemOf(e); skip[it] {
			if !slices.Contains(res.Skipped, it) {
				res.Skipped = append(res.Skipped, it)
			}
		} else {
			u.set[it] = true
		}
	}
	return &undoPrep{u: u, cs: cs, es: es, own: own, skip: skip}, nil
}

// newUndoRun starts the undo of cs: their levels, the entries it reverts
// (rowids), and the change each item's revert goes back over.
func newUndoRun(tx *sql.Tx, cs []pickedChain, skip map[UndoItem]bool) (*undoRun, []id.Change, []int64, error) {
	u := &undoRun{tx: tx, skip: skip, set: map[UndoItem]bool{}, changes: map[id.Change]*undoChange{}, tips: map[id.Change]id.Change{},
		written: map[id.Change]*change{}, done: map[id.Change]bool{}, first: map[id.Change]int64{}, loggedBy: map[id.Change]map[UndoItem]bool{}}
	var rowids []int64
	var own []id.Change
	for _, c := range cs {
		for _, l := range c.levels {
			u.changes[l.id], u.tips[l.id] = l, c.tip().id
			own = append(own, l.id)
		}
		set := map[*undoChange]bool{}
		for _, it := range c.items {
			rowids = append(rowids, it.revert()...)
			// The change reverted for the item: how many flipped it, up to
			// it, says what reverting it does to an object's versions. An
			// object's items are skipped together (widen), so they agree;
			// other items don't use it.
			l := c.levels[it.last]
			if set[l] && l.flipped != it.flips && strings.HasPrefix(c.levels[0].target, "object:") {
				return nil, nil, nil, fault("store: the items of object change %s disagree on its undos", c.levels[0].id)
			}
			set[l], l.flipped = true, it.flips
		}
	}
	return u, own, rowids, nil
}

// undoChunk runs an undo, or with part one chunk of a chunked one.
func undoChunk(tx *sql.Tx, b undoBase, o UndoOptions, res *UndoResult, part *undoPart) error {
	pr, err := prepareUndo(tx, b, o, res, part)
	if err != nil {
		return err
	}
	u, cs, es, own, skip := pr.u, pr.cs, pr.es, pr.own, pr.skip
	if err := u.later(es, own); err != nil {
		return err
	}
	if err := u.revert(es); err != nil {
		return err
	}
	if err := u.checkKeys(); err != nil {
		return err
	}
	if u.nConflict > 0 {
		return u.conflictErr(res)
	}
	// Each chain with an item to flip gets its entry, even one that had
	// nothing left to revert, so it flips with the others. A whole undo's
	// entry leaves the chain's other items as they are with a rowSkipped
	// entry each: those skipped, and those already as the undo puts the
	// rest. A chunk's entry is partial instead: it names the items it
	// flips (their row entries, or a rowFlipped one for an item that needed
	// no write) and leaves every other item as it is. A chain with no
	// items, such as an update that matched no row, flips with the others,
	// but not alone when all the items were skipped: then the undo changes
	// nothing.
	flips, items := false, false
	for _, c := range cs {
		for _, it := range c.items {
			items = true
			flips = flips || !skip[it.item]
		}
	}
	for _, c := range cs {
		flip := map[UndoItem]bool{}
		for _, it := range c.items {
			if !skip[it.item] {
				flip[it.item] = true
			}
		}
		if len(flip) == 0 && (len(c.items) > 0 || (items && !flips)) {
			continue
		}
		w := u.entry(c.tip().id)
		var marks []rowEntry
		if part != nil {
			w.op = opUndoPart
			logged := u.loggedBy[c.tip().id]
			for _, it := range c.items { // in their order, as the chain has them
				if flip[it.item] && !logged[it.item] {
					marks = append(marks, rowEntry{table: it.item.Table, key: it.item.Key, kind: rowFlipped})
				}
			}
		} else {
			for _, it := range c.undoChain.items {
				if !flip[it.item] {
					marks = append(marks, rowEntry{table: it.item.Table, key: it.item.Key, kind: rowSkipped})
				}
			}
		}
		if err := writeChange(tx, *w, marks); err != nil {
			return err
		}
		res.Reverted = append(res.Reverted, c.tip().id)
		res.Written = append(res.Written, w.id)
	}
	// Every item skipped reverts nothing and writes nothing: the turn
	// stays as it was, and its undo can be tried again.
	res.Plan.Changes = len(res.Reverted)
	res.Configs = u.configs
	res.Links = u.links
	return nil
}

// chunkPlan splits the items of a chunked undo, less skip, into chunks of
// about lim row entries (at least one item each). es are the entries it
// reverts, newest first. Items whose oldest entry is newest go first:
// that puts a row's children, inserted after it, in a chunk before it,
// and a row the run changed more than once in one chunk with all its
// entries. The items of a change of an internal target (an object, a
// config) go in one chunk, as widen keeps them.
func chunkPlan(es []undoEntry, skip map[UndoItem]bool, cs map[id.Change]*undoChange, lim int) [][]UndoItem {
	type cand struct {
		it      UndoItem
		oldest  int64
		entries int
		whole   []id.Change // its changes of internal targets
	}
	at := map[UndoItem]int{}
	var all []cand
	byChange := map[id.Change][]UndoItem{}
	for _, e := range es { // newest first, so the last one seen is the oldest
		it := itemOf(e)
		if skip[it] {
			continue
		}
		i, ok := at[it]
		if !ok {
			i = len(all)
			at[it] = i
			all = append(all, cand{it: it})
		}
		all[i].oldest = e.rowid
		all[i].entries++
		if c := cs[e.change]; c != nil && !strings.HasPrefix(c.target, "table:") && !slices.Contains(byChange[e.change], it) {
			byChange[e.change] = append(byChange[e.change], it)
			all[i].whole = append(all[i].whole, e.change)
		}
	}
	slices.SortStableFunc(all, func(a, b cand) int { return cmp.Compare(b.oldest, a.oldest) })
	for i, c := range all {
		at[c.it] = i
	}
	taken := map[UndoItem]bool{}
	var out [][]UndoItem
	var cur []UndoItem
	n := 0
	var add func(it UndoItem)
	add = func(it UndoItem) {
		if taken[it] {
			return
		}
		taken[it] = true
		c := all[at[it]]
		cur = append(cur, it)
		n += c.entries
		for _, ch := range c.whole {
			for _, o := range byChange[ch] {
				add(o)
			}
		}
	}
	for _, c := range all {
		if taken[c.it] {
			continue
		}
		if n >= lim && len(cur) > 0 {
			out = append(out, cur)
			cur, n = nil, 0
		}
		add(c.it)
	}
	if len(cur) > 0 {
		out = append(out, cur)
	}
	return out
}

// MaxUndoEntries is the most row entries one undo reverts. An undo is one
// transaction, so a crash leaves all of it or none, and it holds the
// writer while it runs. Past the page cache, SQLite writes pages out
// mid-transaction, so the time grows faster than the rows and depends on
// the disk: on a 100,000-row table (TestUndoTooBig, JENAB_UNDO_ROWS), a
// 10,000-row turn took 0.7 s to undo and 1.0 s to redo, 25,000 rows 2.1 s
// and 3.3 s, 50,000 rows 2 to 6 s and 2.5 to 27 s under load. 20,000
// keeps one undo near 2 s. Larger undos are refused; Phase 4's Revert run
// gets a chunked, resumable form.
const MaxUndoEntries = 20_000

var maxUndoEntries = MaxUndoEntries // tests lower it

// ErrUndoTooBig matches an UndoTooBigError.
var ErrUndoTooBig = errors.New("store: too many rows to undo at once")

// UndoTooBigError is an undo of more than MaxUndoEntries row entries.
type UndoTooBigError struct {
	Rows, Max int
	Run       bool // the changes are a run's
}

// Undo of a run's changes keeps the cap: it is one transaction. Revert run
// goes in chunks, so it has none.
func (e *UndoTooBigError) Error() string {
	if e.Run {
		return fmt.Sprintf("this run changed %d rows; undo can revert at most %d at once; Revert run reverts it in chunks", e.Rows, e.Max)
	}
	return fmt.Sprintf("this turn changed %d rows; undo can revert at most %d at once", e.Rows, e.Max)
}

func (e *UndoTooBigError) Is(target error) bool { return target == ErrUndoTooBig }

// widen adds to skip what must be skipped with what the user chose: every
// row of a table skipped as a whole ({table, ""}, a later migration's
// conflict), and every item of an object change one of whose items is
// skipped, since a move and the rows that point to the object go back
// together or not at all. One feeds the other, so it runs until skip
// stops growing. It reports whether skip grew.
func widen(skip map[UndoItem]bool, es []undoEntry, cs map[id.Change]*undoChange) bool {
	if len(skip) == 0 {
		return false
	}
	grew := false
	for {
		more := false
		whole := map[id.Change]bool{}
		for _, e := range es {
			it := itemOf(e)
			if !skip[it] && skip[UndoItem{Table: e.table}] {
				skip[it], more = true, true
			}
			if skip[it] && strings.HasPrefix(cs[e.change].target, "object:") {
				whole[e.change] = true
			}
		}
		for _, e := range es {
			if it := itemOf(e); !skip[it] && whole[e.change] {
				skip[it], more = true, true
			}
		}
		if !more {
			return grew
		}
		grew = true
	}
}

// undoRun is one undo inside its transaction.
type undoRun struct {
	tx        *sql.Tx
	set       map[UndoItem]bool // the items of the reverted changes, less the skipped ones
	skip      map[UndoItem]bool
	changes   map[id.Change]*undoChange       // the changes of the reverted chains
	tips      map[id.Change]id.Change         // the tip of each one's chain
	written   map[id.Change]*change           // the undo's entry for each chain, by its tip
	done      map[id.Change]bool              // internal targets reverted once per change
	first     map[id.Change]int64             // the rowid of each reverted change's first row entry
	logged    []rowEntry                      // the undo's own row entries, for checkKeys
	loggedBy  map[id.Change]map[UndoItem]bool // the items with row entries in each chain's undo entry, by its tip
	conflicts []UndoConflict                  // the first MaxUndoConflicts
	nConflict int                             // all of them, listed or not
	seenConf  map[conflictKey]bool            // every conflict found, so each counts once
	confItems map[UndoItem]bool               // the items with a conflict, listed or not
	configs   []ConfigChange                  // the views and pages it put back
	links     bool                            // it put saved links back
}

// MaxUndoConflicts is the most conflicts an undo lists; UndoResult's
// MoreConflicts counts the rest, and the error says how many there are. A
// run that changed many rows the user changed again since could otherwise
// list tens of thousands.
const MaxUndoConflicts = 100

var maxUndoConflicts = MaxUndoConflicts // tests lower it

// conflictKey is what tells two conflicts apart.
type conflictKey struct {
	item       UndoItem
	reason     ConflictReason
	change     id.Change
	reached    UndoItem
	hasReached bool
}

func (u *undoRun) conflict(c UndoConflict) {
	k := conflictKey{item: c.Item, reason: c.Reason, change: c.Change}
	if c.Reached != nil {
		k.reached, k.hasReached = *c.Reached, true
	}
	if u.seenConf[k] {
		return
	}
	if u.seenConf == nil {
		u.seenConf, u.confItems = map[conflictKey]bool{}, map[UndoItem]bool{}
	}
	u.seenConf[k], u.confItems[c.Item] = true, true
	u.nConflict++
	if len(u.conflicts) >= maxUndoConflicts {
		return
	}
	if c.Item.Table == linksTable && c.Name == "" {
		c.Name = u.linkName(c.Item.Key)
	}
	u.conflicts = append(u.conflicts, c)
}

// has reports whether a conflict was found for it, listed or not.
func (u *undoRun) has(it UndoItem) bool { return u.confItems[it] }

// conflictErr gives the conflicts found to res, and the error that says
// so: ErrUndoConflict, with how many there are past the ones listed.
func (u *undoRun) conflictErr(res *UndoResult) error {
	res.Conflicts = u.conflicts
	res.MoreConflicts = u.nConflict - len(u.conflicts)
	if res.MoreConflicts == 0 {
		return ErrUndoConflict
	}
	return fmt.Errorf("%w: %d conflicts, the first %d listed and %d more", ErrUndoConflict, u.nConflict, len(u.conflicts), res.MoreConflicts)
}

// later finds the changes outside the undo that touched one of its items
// after the first entry the undo reverts for it: one index search per
// item (SPEC 2.5). The changes of the undo's own chains (own) and the
// entries that only mark an item's state (rowSkipped, rowFlipped) don't
// count. Nor do
// the later changes of one chain that cancel out, an even number of them
// (a change and its undo, an undo and its redo), nor those of a chain
// that started before and in which the item is undone now: turns undone
// newest first, or redone oldest first, don't stand in each other's way.
// A chain undone with the item skipped still counts, as does a redone
// one. A later migration of a table, which logs no rows, stands in the
// way of every row of the table (migrations).
func (u *undoRun) later(es []undoEntry, own []id.Change) error {
	first := map[UndoItem]int64{}
	tables := map[string]int64{}
	for _, e := range es {
		it := itemOf(e)
		if !u.set[it] {
			continue
		}
		if f, ok := first[it]; !ok || e.rowid < f {
			first[it] = e.rowid
		}
		if f, ok := tables[e.table]; !ok || e.rowid < f {
			tables[e.table] = e.rowid
		}
	}
	if len(first) == 0 {
		return nil
	}
	mine := make([][3]any, 0, len(first))
	for it, f := range first {
		mine = append(mine, [3]any{it.Table, it.Key, f})
	}
	mj, err := json.Marshal(mine)
	if err != nil {
		return err
	}
	type hit struct {
		item   UndoItem
		change id.Change
		source id.Source
		at     string
	}
	// k reads only _jenab_change_rows_key, which holds every column it
	// tests (the key, change_id, and the rowid every index ends with): an
	// item's entries before the undo's and those of its own chains are
	// passed over in the index, without reading their rows. A row with a
	// long history (a hot key) costs an index scan, not a lookup per entry;
	// only the entries left are read again (r) for their kind.
	hits, err := queryTx(u.tx, `SELECT DISTINCT m.value ->> 0, m.value ->> 1, c.id, c.source, c.at FROM json_each(?1) m
		JOIN _jenab_change_rows k INDEXED BY _jenab_change_rows_key
			ON k.table_name = m.value ->> 0 AND k.row_key = m.value ->> 1 AND k.rowid > m.value ->> 2
				AND k.change_id NOT IN (SELECT value FROM json_each(?2))
		JOIN _jenab_change_rows r ON r.rowid = k.rowid
		JOIN _jenab_changes c ON c.id = k.change_id
		WHERE r.kind NOT IN ('`+rowSkipped+`', '`+rowFlipped+`')
		ORDER BY c.id`, []any{string(mj), idsJSON(own)}, func(r *sql.Rows) (hit, error) {
		var h hit
		return h, r.Scan(&h.item.Table, &h.item.Key, &h.change, &h.source, &h.at)
	})
	if err != nil {
		return err
	}
	if len(hits) > 0 {
		var cs []id.Change
		for _, h := range hits {
			if !slices.Contains(cs, h.change) {
				cs = append(cs, h.change)
			}
		}
		roots, err := chainRoots(u.tx, cs)
		if err != nil {
			return err
		}
		count := map[chainKey]int{}
		started := map[chainKey]bool{} // the chain's base is one of the later changes
		for _, h := range hits {
			k := chainKey{roots[h.change], h.item}
			count[k]++
			if h.change == k.root {
				started[k] = true
			}
		}
		var ask []chainKey
		for k, n := range count {
			if n%2 == 1 && !started[k] {
				ask = append(ask, k)
			}
		}
		undone, err := undoneItems(u.tx, ask)
		if err != nil {
			return err
		}
		for _, h := range hits {
			if k := (chainKey{roots[h.change], h.item}); count[k]%2 == 0 || undone[k] {
				continue
			}
			c := UndoConflict{Item: h.item, Reason: ConflictChanged, Change: h.change, Source: h.source}
			if t, err := parseTime(h.at); err == nil {
				c.At = &t
			}
			u.conflict(c)
		}
	}
	return u.migrations(tables)
}

// chainKey is an item in the chain that starts at root.
type chainKey struct {
	root id.Change
	item UndoItem
}

// chainRoots returns the base change of the chain each of cs is in: the
// change itself, or the change its undo, or the undo's undo, reverts.
func chainRoots(tx *sql.Tx, cs []id.Change) (map[id.Change]id.Change, error) {
	out := map[id.Change]id.Change{}
	for _, c := range cs {
		out[c] = c
	}
	ps, err := queryTx(tx, `WITH RECURSIVE up(start, id, source) AS (
			SELECT id, id, source FROM _jenab_changes WHERE id IN (SELECT value FROM json_each(?1))
			UNION ALL
			SELECT up.start, p.id, p.source FROM up JOIN _jenab_changes p
				ON up.source LIKE 'undo:%' AND p.id = substr(up.source, 6))
		SELECT start, id FROM up WHERE source NOT LIKE 'undo:%'`, []any{idsJSON(cs)}, func(r *sql.Rows) ([2]id.Change, error) {
		var p [2]id.Change
		return p, r.Scan(&p[0], &p[1])
	})
	for _, p := range ps {
		out[p[0]] = p[1]
	}
	return out, err
}

// undoneItems returns which of ks are undone now: the chain's undos that
// flipped the item (undoChange.flips) are odd in number.
func undoneItems(tx *sql.Tx, ks []chainKey) (map[chainKey]bool, error) {
	out := map[chainKey]bool{}
	if len(ks) == 0 {
		return out, nil
	}
	js := make([][3]string, len(ks))
	for i, k := range ks {
		js[i] = [3]string{string(k.root), k.item.Table, k.item.Key}
	}
	arg, err := json.Marshal(js)
	if err != nil {
		return nil, err
	}
	got, err := queryTx(tx, `WITH RECURSIVE down(root, id, depth, op) AS (
			SELECT DISTINCT value ->> 0, value ->> 0, 0, '' FROM json_each(?1)
			UNION ALL
			SELECT down.root, c.id, down.depth + 1, c.op FROM down JOIN _jenab_changes c ON c.source = 'undo:' || down.id)
		SELECT j.value ->> 0, j.value ->> 1, j.value ->> 2 FROM json_each(?1) j
		WHERE (SELECT count(*) FROM down WHERE down.root = j.value ->> 0 AND down.depth > 0 AND CASE
				WHEN down.op = '`+opUndoPart+`' THEN EXISTS (SELECT 1 FROM _jenab_change_rows r WHERE r.change_id = down.id
					AND r.table_name = j.value ->> 1 AND r.row_key = j.value ->> 2 AND r.kind <> '`+rowSkipped+`')
				ELSE NOT EXISTS (SELECT 1 FROM _jenab_change_rows r WHERE r.change_id = down.id
					AND r.table_name = j.value ->> 1 AND r.row_key = j.value ->> 2 AND r.kind = '`+rowSkipped+`')
			END) % 2 = 1`, []any{string(arg)}, func(r *sql.Rows) (chainKey, error) {
		var k chainKey
		return k, r.Scan(&k.root, &k.item.Table, &k.item.Key)
	})
	for _, k := range got {
		out[k] = true
	}
	return out, err
}

// migrations lists a migration after a reverted change of a table as a
// schema conflict of the whole table ({table, ""}): it logs no rows, so
// the row entries can't tell what it changed, and an undo would write
// over it. Each migration leaves a marker entry per table it changes
// (rowMigrated), so "after" is the commit order, as in later: after the
// first entry the undo reverts in the table. Skipping the item skips the
// table's rows (widen). Migrations are never undone, so all of them count.
func (u *undoRun) migrations(tables map[string]int64) error {
	type hit struct {
		table  string
		change id.Change
		source id.Source
		at     string
	}
	mine := make([][2]any, 0, len(tables))
	for t, f := range tables {
		mine = append(mine, [2]any{t, f})
	}
	mj, err := json.Marshal(mine)
	if err != nil {
		return err
	}
	hits, err := queryTx(u.tx, `SELECT DISTINCT m.value ->> 0, c.id, c.source, c.at FROM json_each(?) m
		JOIN _jenab_change_rows r ON r.table_name = m.value ->> 0 AND r.row_key = '' AND r.rowid > m.value ->> 1
		JOIN _jenab_changes c ON c.id = r.change_id
		WHERE r.kind = '`+rowMigrated+`'
		ORDER BY c.id`, []any{string(mj)}, func(r *sql.Rows) (hit, error) {
		var h hit
		return h, r.Scan(&h.table, &h.change, &h.source, &h.at)
	})
	if err != nil {
		return err
	}
	for _, h := range hits {
		c := UndoConflict{Item: UndoItem{Table: h.table}, Reason: ConflictSchema, Change: h.change, Source: h.source,
			Detail: "a later migration changed the table"}
		if t, err := parseTime(h.at); err == nil {
			c.At = &t
		}
		u.conflict(c)
	}
	return nil
}

// logBatch logs a batch's rows under the changes of its entries: each of
// the table's rows under the change of the entry with its key, and the
// rest (rows foreign-key actions changed) under the first entry's, as a
// batch of one change always did. The order within each change is kept.
func (u *undoRun) logBatch(es []undoEntry, rows []rowEntry) error {
	// One change's entries needn't be together: a change written in
	// chunks has its transactions' entries apart, and another change's in
	// between (A, B, A). So every entry is looked at.
	first := es[0].change
	if !slices.ContainsFunc(es, func(e undoEntry) bool { return e.change != first }) {
		return u.log(first, rows)
	}
	of := make(map[string]id.Change, len(es))
	for _, e := range es {
		of[e.key] = e.change
	}
	var order []id.Change
	by := map[id.Change][]rowEntry{}
	for _, r := range rows {
		c, ok := of[r.key]
		if !ok || r.table != es[0].table {
			c = first
		}
		if by[c] == nil {
			order = append(order, c)
		}
		by[c] = append(by[c], r)
	}
	for _, c := range order {
		if err := u.log(c, by[c]); err != nil {
			return err
		}
	}
	return nil
}

// log writes row entries of the undo of change c, in the order the undo
// made them, so a redo going backwards by rowid replays them right.
func (u *undoRun) log(c id.Change, rows []rowEntry) error {
	if len(rows) == 0 {
		return nil
	}
	w := u.entry(c)
	if err := writeRowEntries(u.tx, w.id, rows); err != nil {
		return err
	}
	u.logged = append(u.logged, rows...)
	tip := u.tips[c]
	m := u.loggedBy[tip]
	if m == nil {
		m = map[UndoItem]bool{}
		u.loggedBy[tip] = m
	}
	for _, r := range rows {
		m[UndoItem{r.table, r.key}] = true
	}
	return nil
}

// entry is the undo's change entry for the chain of the reverted change
// c: an undo of the chain's tip.
func (u *undoRun) entry(c id.Change) *change {
	tip := u.tips[c]
	w := u.written[tip]
	if w == nil {
		nc := newChange(id.SourceOf("undo", string(tip)), u.changes[tip].target, "undo")
		w = &nc
		u.written[tip] = w
	}
	return w
}

// Undo actions on an agent table's rows.
const (
	actRemove = iota // the change inserted the row: delete it
	actPut           // it updated or deleted the row: put the before-image back
)

func actionOf(kind string) int {
	if kind == rowInserted {
		return actRemove
	}
	return actPut
}

// revert goes through the entries, newest first, in batches of up to
// chunkSize entries of one change, one table and one action.
func (u *undoRun) revert(es []undoEntry) error {
	for i := 0; i < len(es); {
		e := es[i]
		if u.skip[itemOf(e)] {
			i++
			continue
		}
		if internalName(e.table) {
			if err := u.revertInternal(e, es); err != nil {
				return err
			}
			i++
			continue
		}
		// A batch is a run of entries on one table with one action and
		// distinct keys, across changes: a run of one-row changes (a
		// for_each of db.insert) still goes in batches. log gives each
		// row back to its own change.
		act := actionOf(e.kind)
		batch := []undoEntry{e}
		keys := map[string]bool{e.key: true}
		j := i + 1
		for ; j < len(es) && len(batch) < chunkSize; j++ {
			n := es[j]
			if n.table != e.table || actionOf(n.kind) != act || keys[n.key] {
				break
			}
			if u.skip[itemOf(n)] {
				continue
			}
			keys[n.key] = true
			batch = append(batch, n)
		}
		i = j
		tab, err := loadTable(u.tx, e.table)
		if err != nil {
			if !errors.Is(err, ErrInvalid) {
				return err
			}
			for _, b := range batch {
				u.conflict(UndoConflict{Item: itemOf(b), Reason: ConflictSchema, Detail: err.Error()})
			}
			continue
		}
		if err := u.batch(tab, act, batch); err != nil {
			return err
		}
	}
	return nil
}

// batch runs one batch inside a savepoint. If it fails on the request's
// own terms or reaches outside the undo, it is rolled back and its entries
// run one by one, so each conflict is pinned on its item and the rest
// still runs, and all conflicts are found in one go.
func (u *undoRun) batch(tab *agentTable, act int, es []undoEntry) error {
	var ready []undoEntry
	if act == actPut {
		for _, e := range es {
			if err := checkBefore(tab, e); err != nil {
				u.conflict(UndoConflict{Item: itemOf(e), Reason: ConflictSchema, Detail: err.Error()})
				continue
			}
			ready = append(ready, e)
		}
		if len(ready) == 0 {
			return nil
		}
		es = ready
	}
	if _, err := u.tx.Exec("SAVEPOINT jenab_undo"); err != nil {
		return err
	}
	var l *chunkLog
	var cs []UndoConflict
	var err error
	if act == actRemove {
		l, err = u.remove(tab, es)
	} else {
		l, err = u.put(tab, es)
	}
	if err == nil {
		cs = u.reached(l, es)
	}
	if err == nil && len(cs) == 0 {
		// The match keys of the rows put back or removed (SPEC 2.2): a row
		// put back that another row now matches is a constraint conflict.
		err = syncMatch(u.tx, append(l.cascade, l.rows...))
	}
	if err == nil && len(cs) == 0 {
		if err := u.logBatch(es, append(l.cascade, l.rows...)); err != nil {
			return err
		}
		_, err := u.tx.Exec("RELEASE jenab_undo")
		return err
	}
	if _, rerr := u.tx.Exec("ROLLBACK TO jenab_undo"); rerr != nil {
		return errors.Join(err, rerr)
	}
	if _, rerr := u.tx.Exec("RELEASE jenab_undo"); rerr != nil {
		return errors.Join(err, rerr)
	}
	if err != nil && !errors.Is(err, ErrInvalid) {
		return err
	}
	if len(es) > 1 {
		for _, e := range es {
			if err := u.batch(tab, act, []undoEntry{e}); err != nil {
				return err
			}
		}
		return nil
	}
	if err != nil {
		cs = append(cs, UndoConflict{Item: itemOf(es[0]), Reason: ConflictConstraint, Detail: err.Error()})
	}
	for _, c := range cs {
		u.conflict(c)
	}
	return nil
}

// reached returns the rows foreign-key actions changed that are not items
// of the undo, pinned on the batch's first entry; batch runs a batch of
// more than one again row by row to pin them right.
func (u *undoRun) reached(l *chunkLog, es []undoEntry) []UndoConflict {
	var out []UndoConflict
	for _, e := range l.cascade {
		it := UndoItem{e.table, e.key}
		if u.set[it] {
			continue
		}
		out = append(out, UndoConflict{Item: itemOf(es[0]), Reason: ConflictCascade, Reached: &it})
	}
	return out
}

// remove deletes the rows a change inserted, as Delete does.
func (u *undoRun) remove(tab *agentTable, es []undoEntry) (*chunkLog, error) {
	l := &chunkLog{seen: map[string]bool{}}
	keys := make([]string, len(es))
	for i, e := range es {
		keys[i] = e.key
	}
	kj := "[" + strings.Join(keys, ",") + "]"
	cas, err := reach(u.tx, tab, root{kj, nil})
	if err != nil {
		return nil, err
	}
	var before map[string]string
	if cas != nil {
		if before, err = tab.befores(u.tx, kj); err != nil {
			return nil, err
		}
	}
	gone, err := queryTx(u.tx, fmt.Sprintf("DELETE FROM %s WHERE %s RETURNING %s, %s", quote(tab.name), tab.keyMatch(),
		tab.keyExpr(), tab.beforeExpr()), []any{kj}, func(r *sql.Rows) ([2]string, error) {
		var kb [2]string
		return kb, r.Scan(&kb[0], &kb[1])
	})
	if err != nil {
		return nil, checkErr(err)
	}
	for _, kb := range gone {
		if b, ok := before[kb[0]]; ok {
			kb[1] = b
		}
		l.add(tab.name, kb[0], rowDeleted, sql.NullString{String: kb[1], Valid: true})
		delete(before, kb[0])
	}
	for _, k := range keys { // deleted by an action before the statement reached it
		if b, ok := before[k]; ok {
			l.add(tab.name, k, rowDeleted, sql.NullString{String: b, Valid: true})
		}
	}
	return l, cas.log(u.tx, l)
}

// checkBefore checks that e's before-image fits the table as it is now.
func checkBefore(tab *agentTable, e undoEntry) error {
	if !e.before.Valid {
		return fmt.Errorf("the entry of %s %s has no before-image", tab.name, e.key)
	}
	row, err := decodeRow(e.before.String)
	if err != nil {
		return err
	}
	for c := range row {
		if _, err := tab.column(c); err != nil {
			return fmt.Errorf("table %s no longer has the column %s", tab.name, c)
		}
	}
	for _, c := range tab.pk {
		if _, ok := row[c]; !ok {
			return fmt.Errorf("the key column %s of %s is not in the before-image", c, tab.name)
		}
	}
	return nil
}

// decodeRow reads a before-image: a JSON object of the row's columns, with
// a BLOB as {"$blob": "<hex>"} (P2-02).
func decodeRow(s string) (map[string]any, error) {
	d := json.NewDecoder(strings.NewReader(s))
	d.UseNumber()
	var row map[string]any
	if err := d.Decode(&row); err != nil {
		return nil, fmt.Errorf("store: a before-image that is not a JSON object: %w", err)
	}
	for c, v := range row {
		switch x := v.(type) {
		case nil, string:
		case json.Number:
			n, err := value(x)
			if f, _ := x.Float64(); err != nil && math.IsInf(f, 0) {
				// SQLite stores ±Inf as a REAL, and its JSON writes it as
				// ±9.0e+999, which overflows: keep it. Tool input stays
				// strict (value).
				n, err = f, nil
			}
			if err != nil {
				return nil, fmt.Errorf("store: column %s: %w", c, err)
			}
			row[c] = n
		case map[string]any:
			h, ok := x["$blob"].(string)
			if !ok || len(x) != 1 {
				return nil, fmt.Errorf("store: column %s holds an object that is not a stored BLOB", c)
			}
			b, err := hex.DecodeString(h)
			if err != nil {
				return nil, fmt.Errorf("store: column %s: %w", c, err)
			}
			if b == nil {
				b = []byte{}
			}
			row[c] = b
		default:
			return nil, fmt.Errorf("store: column %s holds a %T", c, v)
		}
	}
	return row, nil
}

// put gives rows their before-images back with an upsert of every column
// the image has; columns added since keep their values, or their defaults
// for a row that comes back. A row already as it was is left alone.
func (u *undoRun) put(tab *agentTable, es []undoEntry) (*chunkLog, error) {
	l := &chunkLog{seen: map[string]bool{}}
	keys := make([]string, len(es))
	for i, e := range es {
		keys[i] = e.key
	}
	cur, err := tab.befores(u.tx, "["+strings.Join(keys, ",")+"]")
	if err != nil {
		return nil, err
	}
	type item struct {
		e   undoEntry
		row map[string]any
	}
	var items []item
	for _, e := range es {
		if b, ok := cur[e.key]; ok && b == e.before.String {
			continue
		}
		raw, err := decodeRow(e.before.String)
		if err != nil {
			return nil, err
		}
		row := make(map[string]any, len(raw))
		for c, v := range raw {
			n, err := tab.column(c)
			if err != nil {
				return nil, err
			}
			row[n] = v
		}
		items = append(items, item{e, row})
	}
	if len(items) == 0 {
		return l, nil
	}
	// The rows that are there get an update, which foreign keys may pass on.
	var set []string
	for _, c := range tab.cols {
		if !tab.isKey(c) && slices.ContainsFunc(items, func(it item) bool { _, ok := it.row[c]; return ok }) {
			set = append(set, c)
		}
	}
	var gs []given
	for _, it := range items {
		if _, ok := cur[it.e.key]; !ok {
			continue
		}
		g := given{Key: json.RawMessage(it.e.key), Vals: make([]any, len(set)), Has: make([]bool, len(set))}
		for i, c := range set {
			g.Vals[i], g.Has[i] = it.row[c]
		}
		gs = append(gs, g)
	}
	roots, err := tab.changing(u.tx, set, gs)
	if err != nil {
		return nil, err
	}
	cas, err := reach(u.tx, tab, roots...)
	if err != nil {
		return nil, err
	}
	stmts := map[string]*sql.Stmt{}
	defer func() {
		for _, s := range stmts {
			s.Close()
		}
	}()
	for _, it := range items {
		cols := make([]string, 0, len(it.row))
		for _, c := range tab.cols {
			if _, ok := it.row[c]; ok {
				cols = append(cols, c)
			}
		}
		sig := strings.Join(cols, "\x00")
		st := stmts[sig]
		if st == nil {
			if st, err = u.tx.Prepare(tab.insertSQL(cols, ConflictUpsert)); err != nil {
				return nil, err
			}
			stmts[sig] = st
		}
		args := make([]any, len(cols))
		for i, c := range cols {
			args[i] = it.row[c]
		}
		var key string
		err := st.QueryRow(args...).Scan(&key)
		switch {
		case errors.Is(err, sql.ErrNoRows): // a key-only row that is there
			continue
		case err != nil:
			return nil, fmt.Errorf("store: %s %s: %w", tab.name, it.e.key, checkErr(err))
		}
		if b, ok := cur[key]; ok {
			l.add(tab.name, key, rowUpdated, sql.NullString{String: b, Valid: true})
		} else {
			l.add(tab.name, key, rowInserted, sql.NullString{})
		}
	}
	return l, cas.log(u.tx, l)
}

// ---- internal targets ----

// reverter puts an internal target back to its revision before change c,
// and logs what it did with u.log. It runs once per change, at the newest
// of the change's entries for the target. P2-09 adds memory sections,
// P3-01 views and pages.
type reverter func(u *undoRun, c *undoChange) error

var reverters = map[string]reverter{
	"_jenab_objects": (*undoRun).revertObject,
	memoryTable:      (*undoRun).revertMemory,
	viewTable:        (*undoRun).revertConfig,
	pageTable:        (*undoRun).revertConfig,
	pipelineTable:    (*undoRun).revertConfig,
	linksTable:       (*undoRun).revertLink,
}

func (u *undoRun) revertInternal(e undoEntry, es []undoEntry) error {
	rev := reverters[e.table]
	if rev == nil {
		u.conflict(UndoConflict{Item: itemOf(e), Reason: ConflictUnsupported, Detail: e.table + " can't be undone yet"})
		return nil
	}
	if u.done[e.change] {
		return nil
	}
	u.done[e.change] = true
	// A change whose items for this target are partly skipped is skipped.
	for _, o := range es {
		if o.change == e.change && o.table == e.table && u.skip[itemOf(o)] {
			return nil
		}
	}
	return rev(u, u.changes[e.change])
}

// objectRev is an object revision as objectRevision writes it.
type objectRev struct {
	Key       string          `json:"key"`
	SHA256    string          `json:"sha256"`
	MIME      string          `json:"mime"`
	Size      int64           `json:"size"`
	Version   int             `json:"version"`
	Metadata  json.RawMessage `json:"metadata"`
	Source    string          `json:"source"`
	SourceURL string          `json:"source_url"`
	CreatedBy string          `json:"created_by"`
	UpdatedAt string          `json:"updated_at"`
}

func parseRev(s sql.NullString) (*objectRev, error) {
	if !s.Valid {
		return nil, nil
	}
	var r objectRev
	if err := json.Unmarshal([]byte(s.String), &r); err != nil {
		return nil, fmt.Errorf("store: an object revision: %w", err)
	}
	if len(r.Metadata) == 0 {
		r.Metadata = json.RawMessage("{}")
	}
	return &r, nil
}

// revertObject puts an object back from its revision after the change
// (now) to the one before it (want): a put is taken back, a deleted object
// returns, a moved one moves back with its versions. A version the change
// added is dropped, and one an earlier undo dropped comes back; its bytes
// are kept while a change inside the undo window points to them
// (SweepObjects).
func (u *undoRun) revertObject(c *undoChange) error {
	now, err := parseRev(c.after)
	if err != nil {
		return err
	}
	want, err := parseRev(c.before)
	if err != nil {
		return err
	}
	if now == nil && want == nil {
		return nil
	}
	item := UndoItem{"_jenab_objects", c.target}
	// The log's conflict check covers changes; this covers the state.
	if now != nil {
		cur, err := objectIn(u.tx, now.Key)
		if err != nil {
			return err
		}
		if cur == nil || cur.SHA256 != now.SHA256 || cur.Version != now.Version {
			// later has it already when a logged change did it.
			if it := (UndoItem{"_jenab_objects", objectTarget(now.Key)}); !u.has(it) {
				u.conflict(UndoConflict{Item: it, Reason: ConflictChanged, Detail: "the object changed since"})
			}
			return nil
		}
	}
	if want != nil && (now == nil || want.Key != now.Key) {
		cur, err := objectIn(u.tx, want.Key)
		if err != nil {
			return err
		}
		if cur != nil {
			if it := (UndoItem{"_jenab_objects", objectTarget(want.Key)}); !u.has(it) {
				u.conflict(UndoConflict{Item: it, Reason: ConflictChanged, Detail: "another object has the key now"})
			}
			return nil
		}
	}
	if now != nil && (want == nil || want.Key != now.Key) {
		// Rows outside the undo that a later change made hold the key would
		// point to nothing. Rows that held it before the change are left,
		// as DeleteObject leaves them (SPEC 4.3).
		refs, err := refsTo(u.tx, now.Key)
		if err != nil {
			return err
		}
		n := u.nConflict
		for _, r := range refs {
			if u.set[r] {
				continue
			}
			var last sql.NullInt64
			if err := u.tx.QueryRow(`SELECT max(rowid) FROM _jenab_change_rows WHERE table_name = ? AND row_key = ? AND kind NOT IN ('s', 'f')`, r.Table, r.Key).Scan(&last); err != nil {
				return err
			}
			if last.Valid && last.Int64 > u.first[c.id] {
				u.conflict(UndoConflict{Item: item, Reason: ConflictReferenced, Reached: &r})
			}
		}
		if u.nConflict > n {
			return nil
		}
	}
	tx := u.tx
	var rows []rowEntry
	switch {
	case now != nil && want != nil && now.Key != want.Key: // a move
		shift := want.Version - now.Version
		if _, err := tx.Exec(`UPDATE _jenab_object_versions SET key = ?, version = version + ? WHERE key = ? AND version > ?`,
			want.Key, shift, now.Key, max(0, -shift)); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM _jenab_objects WHERE key = ?`, now.Key); err != nil {
			return err
		}
		rows = []rowEntry{
			{table: "_jenab_objects", key: objectTarget(now.Key), kind: rowDeleted, before: c.after},
			{table: "_jenab_objects", key: objectTarget(want.Key), kind: rowInserted},
		}
	default:
		eff, err := c.versionEffect()
		if err != nil {
			return err
		}
		switch {
		case eff < 0 && now != nil:
			if _, err := tx.Exec(`DELETE FROM _jenab_object_versions WHERE key = ? AND version = ? AND sha256 = ?`,
				now.Key, now.Version, now.SHA256); err != nil {
				return err
			}
		case eff > 0 && want != nil:
			if _, err := tx.Exec(`INSERT INTO _jenab_object_versions (key, version, sha256, size, created_by, created_at)
				VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`, want.Key, want.Version, want.SHA256, want.Size, want.CreatedBy, want.UpdatedAt); err != nil {
				return err
			}
		}
		switch {
		case want == nil:
			if _, err := tx.Exec(`DELETE FROM _jenab_objects WHERE key = ?`, now.Key); err != nil {
				return err
			}
			rows = []rowEntry{{table: "_jenab_objects", key: objectTarget(now.Key), kind: rowDeleted, before: c.after}}
		case now == nil:
			rows = []rowEntry{{table: "_jenab_objects", key: objectTarget(want.Key), kind: rowInserted}}
		default:
			rows = []rowEntry{{table: "_jenab_objects", key: objectTarget(want.Key), kind: rowUpdated, before: c.after}}
		}
	}
	if want != nil {
		if _, err := tx.Exec(`INSERT INTO _jenab_objects (key, sha256, mime, size, metadata, source, source_url, created_by, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (key) DO UPDATE SET sha256 = excluded.sha256, mime = excluded.mime, size = excluded.size,
				metadata = excluded.metadata, source = excluded.source, source_url = excluded.source_url,
				created_by = excluded.created_by, updated_at = excluded.updated_at`,
			want.Key, want.SHA256, want.MIME, want.Size, string(want.Metadata), want.Source, want.SourceURL, want.CreatedBy, want.UpdatedAt); err != nil {
			return err
		}
	}
	if err := u.log(c.id, rows); err != nil {
		return err
	}
	w := u.entry(c.id)
	w.before, w.after = c.after, c.before
	return nil
}

// refsTo returns the rows whose object_ref columns hold key (SPEC 4.5).
func refsTo(tx *sql.Tx, key string) ([]UndoItem, error) {
	tables, err := queryTx(tx, `SELECT DISTINCT table_name FROM _jenab_columns WHERE kind = 'object_ref' ORDER BY table_name`, nil,
		func(r *sql.Rows) (string, error) {
			var t string
			return t, r.Scan(&t)
		})
	if err != nil {
		return nil, err
	}
	var out []UndoItem
	for _, name := range tables {
		t, err := loadTable(tx, name)
		if errors.Is(err, ErrNotFound) || errors.Is(err, ErrNotAgentTable) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if len(t.refs) == 0 {
			continue
		}
		where := make([]string, len(t.refs))
		args := make([]any, len(t.refs))
		for i, c := range t.refs {
			where[i], args[i] = quote(c)+" = ?", key
		}
		keys, err := queryTx(tx, fmt.Sprintf("SELECT %s FROM %s WHERE %s", t.keyExpr(), quote(t.name), strings.Join(where, " OR ")), args,
			func(r *sql.Rows) (string, error) {
				var k string
				return k, r.Scan(&k)
			})
		if err != nil {
			return nil, err
		}
		for _, k := range keys {
			out = append(out, UndoItem{t.name, k})
		}
	}
	return out, nil
}

// ---- foreign keys at the end ----

// checkKeys finds, before commit, what the deferred foreign keys would
// fail on, so it is a conflict with its item and not a failed commit: a
// row the undo put back or changed whose parent is gone, and a row that
// refers to a value the undo removed. Only the rows the undo wrote are
// looked at, not whole tables.
func (u *undoRun) checkKeys() error {
	type rows struct {
		live []string   // keys of rows the undo put back or changed
		gone []rowEntry // rows it deleted or changed, with their before-images
	}
	by := map[string]*rows{}
	var order []string
	for _, e := range u.logged {
		if internalName(e.table) {
			continue
		}
		r := by[e.table]
		if r == nil {
			r = &rows{}
			by[e.table] = r
			order = append(order, e.table)
		}
		if e.kind != rowDeleted {
			r.live = append(r.live, e.key)
		}
		if e.kind != rowInserted && e.before.Valid {
			r.gone = append(r.gone, e)
		}
	}
	for _, name := range order {
		tab, err := loadTable(u.tx, name)
		if err != nil {
			if errors.Is(err, ErrInvalid) {
				continue
			}
			return err
		}
		r := by[name]
		if err := u.checkParents(tab, r.live); err != nil {
			return err
		}
		if err := u.checkChildren(tab, r.gone); err != nil {
			return err
		}
	}
	return nil
}

// parentKey is a foreign key of a table: its columns and the parent's.
type parentKey struct {
	parent   string
	from, to []string
}

func parentKeys(tx *sql.Tx, t *agentTable) ([]parentKey, error) {
	type part struct {
		id     int
		parent string
		from   string
		to     sql.NullString
	}
	parts, err := queryTx(tx, `SELECT id, "table", "from", "to" FROM pragma_foreign_key_list(?) ORDER BY id, seq`, []any{t.name},
		func(r *sql.Rows) (part, error) {
			var p part
			return p, r.Scan(&p.id, &p.parent, &p.from, &p.to)
		})
	if err != nil {
		return nil, err
	}
	var out []parentKey
	for i, p := range parts {
		if i == 0 || p.id != parts[i-1].id {
			out = append(out, parentKey{parent: p.parent})
		}
		k := &out[len(out)-1]
		k.from = append(k.from, p.from)
		if p.to.Valid && p.to.String != "" {
			k.to = append(k.to, p.to.String)
		}
	}
	return out, nil
}

func (u *undoRun) checkParents(tab *agentTable, live []string) error {
	if len(live) == 0 {
		return nil
	}
	fks, err := parentKeys(u.tx, tab)
	if err != nil || len(fks) == 0 {
		return err
	}
	kj := "[" + strings.Join(live, ",") + "]"
	for _, fk := range fks {
		parent, err := loadTable(u.tx, fk.parent)
		if err != nil {
			continue // the commit reports a parent the change log can't handle
		}
		to := fk.to
		if len(to) == 0 {
			to = parent.pk
		}
		if len(to) != len(fk.from) {
			continue
		}
		notNull := make([]string, len(fk.from))
		match := make([]string, len(fk.from))
		for i, c := range fk.from {
			notNull[i] = "_jenab_c." + quote(c) + " IS NOT NULL"
			match[i] = "_jenab_p." + quote(to[i]) + " = _jenab_c." + quote(c)
		}
		keys, err := queryTx(u.tx, fmt.Sprintf("SELECT %s FROM %s AS _jenab_c WHERE %s AND %s AND NOT EXISTS (SELECT 1 FROM %s AS _jenab_p WHERE %s)",
			tab.keyExprAs("_jenab_c"), quote(tab.name), tab.keyMatchAs("_jenab_c"), strings.Join(notNull, " AND "), quote(parent.name),
			strings.Join(match, " AND ")), []any{kj}, func(r *sql.Rows) (string, error) {
			var k string
			return k, r.Scan(&k)
		})
		if err != nil {
			return err
		}
		for _, k := range keys {
			u.conflict(UndoConflict{Item: UndoItem{tab.name, k}, Reason: ConflictReferenced,
				Detail: fmt.Sprintf("it refers to a row of %s that is gone", parent.name)})
		}
	}
	return nil
}

func (u *undoRun) checkChildren(tab *agentTable, gone []rowEntry) error {
	if len(gone) == 0 {
		return nil
	}
	fks, err := (&cascade{fks: map[string][]foreignKey{}}).foreignKeysTo(u.tx, tab)
	if err != nil || len(fks) == 0 {
		return err
	}
	befores := make([]string, len(gone))
	for i, e := range gone {
		befores[i] = e.before.String
	}
	list := "[" + strings.Join(befores, ",") + "]"
	for _, fk := range fks {
		child, err := loadTable(u.tx, fk.child)
		if err != nil {
			continue
		}
		match := make([]string, len(fk.from))
		still := make([]string, len(fk.from))
		for i, c := range fk.from {
			l := literal(fk.to[i])
			old := fmt.Sprintf(`CASE WHEN json_type(_jenab_o.value -> %s) = 'object' THEN unhex(_jenab_o.value -> %s ->> '$."$blob"') ELSE _jenab_o.value ->> %s END`, l, l, l)
			match[i] = "_jenab_c." + quote(c) + " = " + old
			still[i] = "_jenab_p." + quote(fk.to[i]) + " = _jenab_c." + quote(c)
		}
		type hit struct {
			i   int
			key string
		}
		hits, err := queryTx(u.tx, fmt.Sprintf("SELECT DISTINCT _jenab_o.key, %s FROM json_each(?) AS _jenab_o JOIN %s AS _jenab_c ON %s WHERE NOT EXISTS (SELECT 1 FROM %s AS _jenab_p WHERE %s)",
			child.keyExprAs("_jenab_c"), quote(child.name), strings.Join(match, " AND "), quote(tab.name), strings.Join(still, " AND ")),
			[]any{list}, func(r *sql.Rows) (hit, error) {
				var h hit
				return h, r.Scan(&h.i, &h.key)
			})
		if err != nil {
			return err
		}
		for _, h := range hits {
			reached := UndoItem{child.name, h.key}
			u.conflict(UndoConflict{Item: UndoItem{tab.name, gone[h.i].key}, Reason: ConflictReferenced, Reached: &reached,
				Detail: fmt.Sprintf("a row of %s still refers to it", child.name)})
		}
	}
	return nil
}
