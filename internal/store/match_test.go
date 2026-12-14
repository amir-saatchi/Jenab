package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/limit"
	"github.com/amir-saatchi/jenab/internal/matchkey"
	"github.com/amir-saatchi/jenab/internal/sqlguard"
)

// matchProject has a table of listings that matches items on title and
// institution (TASK-088).
func matchProject(t *testing.T) *ProjectDB {
	t.Helper()
	p, _ := openTestProject(t)
	migrateOK(t, p, `[{"op": "create_table", "table": "opps", "columns": [
		{"name": "id", "type": "INTEGER"}, {"name": "title", "type": "TEXT", "not_null": true},
		{"name": "institution", "type": "TEXT"}, {"name": "deadline", "type": "TEXT"}, {"name": "link", "type": "TEXT"}],
		"primary_key": ["id"], "match_on": ["title", "institution"]}]`, MigrateOptions{})
	return p
}

// matchKeys lists a table's match keys as "row_key=key", by row_key.
func matchKeys(t *testing.T, p *ProjectDB, table string) []string {
	t.Helper()
	ks, err := Query(context.Background(), p.DB, `SELECT row_key, match_key FROM _jenab_match WHERE table_name = ? ORDER BY row_key`, []any{table},
		func(r *sql.Rows) (string, error) {
			var k, m string
			err := r.Scan(&k, &m)
			return k + "=" + strings.ReplaceAll(m, matchkey.Sep, "|"), err
		})
	if err != nil {
		t.Fatal(err)
	}
	return ks
}

func wantKeys(t *testing.T, p *ProjectDB, table string, want ...string) {
	t.Helper()
	if got := matchKeys(t, p, table); !slices.Equal(got, want) {
		t.Errorf("keys of %s:\n got %q\nwant %q", table, got, want)
	}
}

func insertM(t *testing.T, p *ProjectDB, src id.Source, rows []Row, c Conflict) InsertResult {
	t.Helper()
	r, err := p.InsertMatched(context.Background(), limit.Interactive, src, "opps", rows, c)
	if err != nil {
		t.Fatalf("insert: %v", err)
	}
	return r
}

// The keys follow every write path: insert, update, delete, undo, redo,
// and migrations that rename a column or the table.
func TestMatchKeysKept(t *testing.T) {
	p := matchProject(t)
	ctx := context.Background()
	if tb, err := p.DescribeTable(ctx, "opps"); err != nil || !slices.Equal(tb.MatchOn, []string{"title", "institution"}) {
		t.Fatalf("describe: %v %v", tb.MatchOn, err)
	}
	insertM(t, p, msg("t1"), []Row{
		{"id": 1, "title": "PhD in Coastal Ecology", "institution": "Northfield University"},
		{"id": 2, "title": "PhD in Linguistics", "institution": nil},
		{"id": 3, "title": " - ", "institution": ""}, // nothing identifies it: no key
	}, ConflictFail)
	wantKeys(t, p, "opps", "[1]=phd in coastal ecology|northfield university", "[2]=phd in linguistics|")

	// Update: the key follows the value.
	if _, err := p.Update(ctx, limit.Interactive, msg("t2"), UpdateReq{Table: "opps", Set: Row{"institution": "Hillcrest"}, Keys: []Row{{"id": 2}}}); err != nil {
		t.Fatal(err)
	}
	wantKeys(t, p, "opps", "[1]=phd in coastal ecology|northfield university", "[2]=phd in linguistics|hillcrest")
	// An update that makes two rows one item fails, as a unique
	// constraint on the match columns.
	_, err := p.Update(ctx, limit.Interactive, msg("t3"), UpdateReq{Table: "opps", Set: Row{"title": "phd IN coastal ecology", "institution": "NORTHFIELD university."}, Keys: []Row{{"id": 2}}})
	var ce *ConstraintError
	if !errors.As(err, &ce) || ce.Kind != ConstraintUnique || !slices.Equal(ce.Columns, []string{"title", "institution"}) || !errors.Is(err, ErrNotUnique) {
		t.Fatalf("an update onto another item: %v", err)
	}
	// A plain insert, as a form makes, fails the same way.
	_, err = p.Insert(ctx, limit.Interactive, id.SourceOf("form", "add"), "opps", []Row{{"title": "PhD in coastal  ecology", "institution": "Northfield University"}}, ConflictFail)
	if !errors.As(err, &ce) || ce.Kind != ConstraintUnique || !strings.Contains(err.Error(), "the same item as the row [1]") {
		t.Fatalf("a form's insert of an item there: %v", err)
	}
	if n := one[int](t, p.DB, "SELECT count(*) FROM opps"); n != 3 {
		t.Fatalf("%d rows", n)
	}

	// Undo and redo of the update.
	undoOK(t, p, []id.Source{msg("t2")}, UndoOptions{})
	wantKeys(t, p, "opps", "[1]=phd in coastal ecology|northfield university", "[2]=phd in linguistics|")
	undoOK(t, p, []id.Source{msg("t2")}, UndoOptions{Redo: true})
	wantKeys(t, p, "opps", "[1]=phd in coastal ecology|northfield university", "[2]=phd in linguistics|hillcrest")

	// Delete, and its undo.
	if _, err := p.Delete(ctx, limit.Interactive, msg("t4"), "opps", []Row{{"id": 1}}); err != nil {
		t.Fatal(err)
	}
	wantKeys(t, p, "opps", "[2]=phd in linguistics|hillcrest")
	undoOK(t, p, []id.Source{msg("t4")}, UndoOptions{})
	wantKeys(t, p, "opps", "[1]=phd in coastal ecology|northfield university", "[2]=phd in linguistics|hillcrest")

	// Renaming a match column keeps the columns and the keys; renaming
	// the table moves them.
	migrateOK(t, p, `[{"op": "rename_column", "table": "opps", "from": "title", "to": "name"},
		{"op": "rename_table", "from": "opps", "to": "openings"}]`, MigrateOptions{})
	if tb, err := p.DescribeTable(ctx, "openings"); err != nil || !slices.Equal(tb.MatchOn, []string{"name", "institution"}) {
		t.Fatalf("after the renames: %v %v", tb.MatchOn, err)
	}
	wantKeys(t, p, "opps")
	wantKeys(t, p, "openings", "[1]=phd in coastal ecology|northfield university", "[2]=phd in linguistics|hillcrest")
	_, err = p.InsertMatched(ctx, limit.Interactive, msg("t5"), "openings", []Row{{"name": "PhD in Linguistics", "institution": "HILLCREST"}}, ConflictFail)
	if !errors.Is(err, ErrRowExists) || !strings.Contains(err.Error(), "as the row [2]") {
		t.Fatalf("the renamed table still matches: %v", err)
	}

	// Undo of the first insert, after the migrations: the table was
	// renamed, so it is a schema conflict and the keys stay.
	if _, err := p.Undo(ctx, []id.Source{msg("t1")}, UndoOptions{}); !errors.Is(err, ErrUndoConflict) {
		t.Fatalf("undo across a rename: %v", err)
	}
	wantKeys(t, p, "openings", "[1]=phd in coastal ecology|northfield university", "[2]=phd in linguistics|hillcrest")

	// A match column can't be dropped while it is one.
	migrateFails(t, p, `[{"op": "drop_column", "table": "openings", "column": "institution"}]`, "steps[0].column", "and institution is one of them")
	migrateOK(t, p, `[{"op": "set_match_on", "table": "openings", "match_on": ["name"]},
		{"op": "drop_column", "table": "openings", "column": "institution"}]`, MigrateOptions{Approved: true})
	wantKeys(t, p, "openings", "[1]=phd in coastal ecology", "[2]=phd in linguistics")

	// Dropping the table drops its keys and match columns.
	migrateOK(t, p, `[{"op": "drop_table", "table": "openings"}]`, MigrateOptions{Approved: true})
	if n := one[int](t, p.DB, "SELECT count(*) FROM _jenab_match"); n != 0 {
		t.Errorf("%d keys left", n)
	}
	if n := one[int](t, p.DB, "SELECT count(*) FROM _jenab_match_on"); n != 0 {
		t.Errorf("%d match column lists left", n)
	}
}

// Undo of a turn's insert removes its keys, and its redo puts them back;
// putting back a row that another row now matches is a constraint
// conflict.
func TestMatchKeysUndoRedo(t *testing.T) {
	p := matchProject(t)
	ctx := context.Background()
	insertM(t, p, msg("t1"), []Row{{"id": 1, "title": "A", "institution": "X"}, {"id": 2, "title": "B", "institution": "X"}}, ConflictFail)
	undoOK(t, p, []id.Source{msg("t1")}, UndoOptions{})
	wantKeys(t, p, "opps")
	undoOK(t, p, []id.Source{msg("t1")}, UndoOptions{Redo: true})
	wantKeys(t, p, "opps", "[1]=a|x", "[2]=b|x")

	// Row 2 is deleted; another row takes its item; the delete's undo
	// can't put row 2 back.
	if _, err := p.Delete(ctx, limit.Interactive, msg("t2"), "opps", []Row{{"id": 2}}); err != nil {
		t.Fatal(err)
	}
	insertM(t, p, msg("t3"), []Row{{"id": 9, "title": "b", "institution": "x"}}, ConflictFail)
	r, err := p.Undo(ctx, []id.Source{msg("t2")}, UndoOptions{})
	if !errors.Is(err, ErrUndoConflict) || len(r.Conflicts) != 1 || r.Conflicts[0].Reason != ConflictConstraint ||
		!strings.Contains(r.Conflicts[0].Detail, "same item") {
		t.Fatalf("undo onto a taken item: %+v %v", r.Conflicts, err)
	}
	wantKeys(t, p, "opps", "[1]=a|x", "[9]=b|x")
}

// on_conflict: error, skip and update against the match key, with the
// counts; the change holds only what was written, so undo reverts that.
func TestInsertMatchedModes(t *testing.T) {
	p := matchProject(t)
	ctx := context.Background()
	insertM(t, p, msg("t1"), []Row{
		{"title": "PhD Position in Coastal Ecology", "institution": "Northfield University", "deadline": "2026-12-12", "link": "https://a.example/1"},
		{"title": "PhD in Water Engineering", "institution": "University of Rivermouth", "deadline": "2027-01-10"},
	}, ConflictFail)

	again := []Row{
		{"title": "PhD position in Coastal  Ecology", "institution": "Northfield University", "link": "https://a.example/1?utm=x"},
		{"title": "PhD in Marine Robotics", "institution": "Harbour University", "deadline": "2026-12-15"},
		{"title": "phd in water engineering", "institution": "university of rivermouth", "deadline": "2027-01-10"},
	}
	// error: the first row is there.
	_, err := p.InsertMatched(ctx, limit.Interactive, msg("t2"), "opps", again, ConflictFail)
	var re *RowError
	if !errors.Is(err, ErrRowExists) || !errors.As(err, &re) || re.Row != 0 || !strings.Contains(err.Error(), "match columns title, institution") {
		t.Fatalf("error: %v", err)
	}
	// skip: one added, two there.
	plan, err := p.PlanInsert(ctx, "opps", again, ConflictSkip)
	if err != nil || plan.Inserted != 1 || plan.Updated != 0 || !slices.Equal(plan.There, []int{0, 2}) {
		t.Fatalf("plan: %+v %v", plan, err)
	}
	r := insertM(t, p, msg("t2"), again, ConflictSkip)
	if r.Inserted != 1 || r.Updated != 0 || r.Skipped != 2 || !slices.Equal(r.There, []int{0, 2}) || r.Against != AgainstMatch {
		t.Fatalf("skip: %+v", r)
	}
	if n := one[int](t, p.DB, "SELECT count(*) FROM opps"); n != 3 {
		t.Fatalf("%d rows", n)
	}
	if l := one[string](t, p.DB, "SELECT link FROM opps WHERE id = 1"); l != "https://a.example/1" {
		t.Errorf("skip changed the row there: %q", l)
	}
	// Skipping all of them writes nothing: no change.
	if r := insertM(t, p, msg("t3"), again, ConflictSkip); r.Inserted != 0 || r.Change != "" || r.Skipped != 3 {
		t.Fatalf("all there: %+v", r)
	}

	// update: the first row's link changes; the third row is as it is
	// (its title differs only in case, and the match columns keep the
	// spelling there).
	plan, err = p.PlanInsert(ctx, "opps", again, ConflictUpsert)
	if err != nil || plan.Inserted != 0 || plan.Updated != 1 || !slices.Equal(plan.There, []int{1, 2}) {
		t.Fatalf("plan update: %+v %v", plan, err)
	}
	r = insertM(t, p, msg("t4"), again, ConflictUpsert)
	if r.Inserted != 0 || r.Updated != 1 || !slices.Equal(r.Updates, []int{0}) || !slices.Equal(r.There, []int{1, 2}) {
		t.Fatalf("update: %+v", r)
	}
	// Only the columns given: the deadline stays, and so does the title's
	// spelling.
	if s := one[string](t, p.DB, "SELECT title || ' ' || link || ' ' || deadline FROM opps WHERE id = 1"); s != "PhD Position in Coastal Ecology https://a.example/1?utm=x 2026-12-12" {
		t.Errorf("after update: %q", s)
	}
	// The change holds the one row it wrote.
	if n := one[int](t, p.DB, "SELECT count(*) FROM _jenab_change_rows WHERE change_id = ?", string(r.Change)); n != 1 {
		t.Errorf("the update's change has %d rows", n)
	}
	undoOK(t, p, []id.Source{msg("t4")}, UndoOptions{})
	if s := one[string](t, p.DB, "SELECT title || ' ' || link FROM opps WHERE id = 1"); s != "PhD Position in Coastal Ecology https://a.example/1" {
		t.Errorf("after undo: %q", s)
	}
	undoOK(t, p, []id.Source{msg("t2")}, UndoOptions{})
	if n := one[int](t, p.DB, "SELECT count(*) FROM opps"); n != 2 {
		t.Errorf("undo of the skip left %d rows", n)
	}
	wantKeys(t, p, "opps", "[1]=phd position in coastal ecology|northfield university", "[2]=phd in water engineering|university of rivermouth")

	// Rows of one call that name one item: with error, the call fails;
	// with skip, the second is there; with update, they merge.
	twice := []Row{{"title": "New", "institution": "X", "deadline": "2027-02-01"}, {"title": "NEW", "institution": "x", "link": "l"}}
	if _, err := p.InsertMatched(ctx, limit.Interactive, msg("t5"), "opps", twice, ConflictFail); !errors.Is(err, ErrRowExists) || !strings.Contains(err.Error(), "rows[0] of this call") {
		t.Fatalf("twice, error: %v", err)
	}
	if r := insertM(t, p, msg("t5"), twice, ConflictUpsert); r.Inserted != 1 || r.Updated != 0 || len(r.There) != 0 {
		t.Fatalf("twice, update: %+v", r)
	}
	if s := one[string](t, p.DB, "SELECT title || ' ' || deadline || ' ' || link FROM opps WHERE institution = 'x'"); s != "NEW 2027-02-01 l" {
		t.Errorf("merged: %q", s)
	}
}

// A table without match columns is matched on its unique columns, then
// its primary key.
func TestInsertMatchedUniqueAndKey(t *testing.T) {
	p, _ := openTestProject(t)
	ctx := context.Background()
	mustExec(t, p.DB, `CREATE TABLE coins (id INTEGER PRIMARY KEY, symbol TEXT NOT NULL UNIQUE COLLATE NOCASE, name TEXT)`)
	mustExec(t, p.DB, `CREATE TABLE prices (coin TEXT, date TEXT, price REAL, PRIMARY KEY (coin, date))`)
	if _, err := p.InsertMatched(ctx, limit.Interactive, msg("a"), "coins", []Row{{"symbol": "BTC", "name": "Bitcoin"}}, ConflictFail); err != nil {
		t.Fatal(err)
	}
	r, err := p.InsertMatched(ctx, limit.Interactive, msg("b"), "coins", []Row{{"symbol": "btc", "name": "Bitcoin!"}, {"symbol": "ETH"}}, ConflictUpsert)
	if err != nil || r.Inserted != 1 || r.Updated != 1 || r.Against != AgainstUnique {
		t.Fatalf("unique: %+v %v", r, err)
	}
	if s := one[string](t, p.DB, "SELECT symbol || ' ' || name FROM coins WHERE id = 1"); s != "BTC Bitcoin!" { // the symbol it matched on stays
		t.Errorf("updated %q", s)
	}
	_, err = p.InsertMatched(ctx, limit.Interactive, msg("c"), "coins", []Row{{"symbol": "Eth"}}, ConflictFail)
	if !errors.Is(err, ErrNotUnique) || !strings.Contains(err.Error(), "the values of coins.symbol must be unique") {
		t.Fatalf("unique, error: %v", err)
	}
	if _, err := p.InsertMatched(ctx, limit.Interactive, msg("d"), "prices", []Row{{"coin": "BTC", "date": "2026-10-18", "price": 1.0}}, ConflictFail); err != nil {
		t.Fatal(err)
	}
	r, err = p.InsertMatched(ctx, limit.Interactive, msg("e"), "prices", []Row{{"coin": "BTC", "date": "2026-10-18", "price": 2.0}, {"coin": "BTC", "date": "2026-10-19", "price": 3.0}}, ConflictSkip)
	if err != nil || r.Inserted != 1 || !slices.Equal(r.There, []int{0}) || r.Against != AgainstKey {
		t.Fatalf("key: %+v %v", r, err)
	}
}

// Possible duplicates: rows there that share every match column but one,
// where that one is close. They are listed, and nothing is written to
// them.
func TestPossibleDuplicates(t *testing.T) {
	p := matchProject(t)
	insertM(t, p, msg("t1"), []Row{
		{"id": 1, "title": "PhD in Coastal Ecology", "institution": "Northfield University"},
		{"id": 2, "title": "PhD in Machine Learning for Health", "institution": "Lakeside Institute"},
		{"id": 3, "title": "PhD in Physics", "institution": "Hillcrest University"},
		{"id": 4, "title": "Fellowship in Linguistics", "institution": ""},
	}, ConflictFail)
	r := insertM(t, p, msg("t2"), []Row{
		{"id": 10, "title": "PhD in Coastal Ecology and Oceanography", "institution": "Northfield University"}, // holds the title: close
		{"id": 11, "title": "PhD in Machine Learning for Health", "institution": "Lakeside Institute of Technology"},
		{"id": 12, "title": "PhD in Chemistry", "institution": "Hillcrest University"},         // other words
		{"id": 13, "title": "Fellowship in Linguistics", "institution": "Kuhestan University"}, // the institution was empty
		{"id": 14, "title": "PhD in Coastal Ecology", "institution": "Southfield College"},     // another institution
	}, ConflictSkip)
	if r.Inserted != 5 {
		t.Fatalf("%+v", r)
	}
	var got []string
	for _, d := range r.Possible {
		got = append(got, fmt.Sprintf("%d %s %s", d.Row, d.Column, d.Key))
		if !strings.Contains(d.Existing, `"id":`) {
			t.Errorf("existing row %q", d.Existing)
		}
	}
	want := []string{"0 title [1]", "1 institution [2]", "3 institution [4]"}
	if !slices.Equal(got, want) {
		t.Errorf("possible duplicates %q, want %q", got, want)
	}
	if n := one[int](t, p.DB, "SELECT count(*) FROM opps"); n != 9 {
		t.Errorf("%d rows", n)
	}

	// With one match column, a close value of it is listed, through the
	// word index once the table has more than 64 rows.
	q, _ := openTestProject(t)
	migrateOK(t, q, `[{"op": "create_table", "table": "opps", "columns": [{"name": "id", "type": "INTEGER"}, {"name": "title", "type": "TEXT"}, {"name": "institution", "type": "TEXT"}],
		"primary_key": ["id"], "match_on": ["title"]}]`, MigrateOptions{})
	from := 3
	for _, n := range []int{3, 100} {
		var rows []Row
		if from == 3 {
			rows = []Row{{"id": 1, "title": "PhD in Physics", "institution": "Hillcrest"}, {"id": 2, "title": "", "institution": "y"}}
		}
		for i := from; i <= n; i++ {
			rows = append(rows, Row{"id": i, "title": fmt.Sprintf("Fellowship %d in history", i)})
		}
		from = n + 1
		if _, err := q.InsertMatched(context.Background(), limit.Interactive, msg("q"), "opps", rows, ConflictSkip); err != nil {
			t.Fatal(err)
		}
		r, err := q.PlanInsert(context.Background(), "opps", []Row{{"title": "PhD in Physics (funded)", "institution": "x"}, {"title": "", "institution": "z"}}, ConflictSkip)
		if err != nil || len(r.Possible) != 1 || r.Possible[0].Key != "[1]" || r.Possible[0].Column != "title" || r.Possible[0].Row != 0 {
			t.Errorf("one column, %d rows: %+v %v", n, r.Possible, err)
		}
	}
}

// set_match_on with rows that would be one item is refused, listing each
// group; once merged, it applies and builds the keys.
func TestSetMatchOnRefusesDuplicates(t *testing.T) {
	p, _ := openTestProject(t)
	ctx := context.Background()
	migrateOK(t, p, `[{"op": "create_table", "table": "opportunities", "columns": [
		{"name": "id", "type": "INTEGER"}, {"name": "title", "type": "TEXT"}, {"name": "institution", "type": "TEXT"}, {"name": "link", "type": "TEXT"}],
		"primary_key": ["id"], "unique": [["link"]]}]`, MigrateOptions{})
	if _, err := p.Insert(ctx, limit.Interactive, msg("t1"), "opportunities", []Row{
		{"id": 1, "title": "PhD in Coastal Ecology", "institution": "Northfield University", "link": "#1"},
		{"id": 2, "title": "PhD in Linguistics", "institution": "Hillcrest", "link": "#2"},
		{"id": 3, "title": "PhD position in coastal  ecology", "institution": "northfield university", "link": "#3"},
		{"id": 4, "title": "دکتری زبان‌شناسی", "institution": "دانشگاه کوهستان", "link": "#4"},
		{"id": 5, "title": "دكتري زبانشناسي", "institution": "دانشگاه كوهستان", "link": "#5"},
		{"id": 6, "title": "PhD in Coastal Ecology.", "institution": "Northfield University", "link": "#6"},
	}, ConflictFail); err != nil {
		t.Fatal(err)
	}
	set := `[{"op": "set_match_on", "table": "opportunities", "match_on": ["title", "institution"]}]`
	r := migrateFails(t, p, set, "steps[0]", `rows [4], [5] ("دکتری زبانشناسی | دانشگاه کوهستان")`)
	_ = r
	_, err := p.Migrate(ctx, mig(id.New()), steps(t, set), MigrateOptions{})
	if err == nil || !strings.Contains(err.Error(), "2 groups of rows") || !strings.Contains(err.Error(), `rows [1], [6] ("phd in coastal ecology | northfield university")`) {
		t.Fatalf("groups: %v", err)
	}
	// "position" tells rows 1 and 3 apart: they aren't one key.
	if strings.Contains(err.Error(), "[3]") {
		t.Errorf("row 3 is listed: %v", err)
	}
	if n := one[int](t, p.DB, "SELECT count(*) FROM _jenab_match_on"); n != 0 {
		t.Fatalf("a refused step set match columns")
	}
	// Merge each group, then it applies.
	if _, err := p.Delete(ctx, limit.Interactive, msg("t2"), "opportunities", []Row{{"id": 5}, {"id": 6}}); err != nil {
		t.Fatal(err)
	}
	migrateOK(t, p, set, MigrateOptions{})
	wantKeys(t, p, "opportunities", "[1]=phd in coastal ecology|northfield university", "[2]=phd in linguistics|hillcrest",
		"[3]=phd position in coastal ecology|northfield university", "[4]=دکتری زبانشناسی|دانشگاه کوهستان")
	// [] removes them.
	migrateOK(t, p, `[{"op": "set_match_on", "table": "opportunities", "match_on": []}]`, MigrateOptions{})
	wantKeys(t, p, "opportunities")
	if tb, _ := p.DescribeTable(ctx, "opportunities"); tb.MatchOn != nil {
		t.Errorf("still %v", tb.MatchOn)
	}
	// Problems of the step itself.
	migrateFails(t, p, `[{"op": "set_match_on", "table": "opportunities", "match_on": ["titel"]}]`, "steps[0].match_on", `no column "titel"`)
	migrateFails(t, p, `[{"op": "set_match_on", "table": "opportunities"}]`, "steps[0].match_on", "is required")
	migrateFails(t, p, `[{"op": "create_table", "table": "x", "columns": [{"name": "id", "type": "INTEGER"}], "primary_key": ["id"], "match_on": ["name"]}]`,
		"steps[0].match_on[0]", `no column "name"`)
}

// Rows a migration copies, inserts, widens or rebuilds get their keys; a
// copy that would add an item twice is refused.
func TestMatchKeysMigrations(t *testing.T) {
	p := matchProject(t)
	insertM(t, p, msg("t1"), []Row{{"id": 1, "title": "A", "institution": "X"}}, ConflictFail)
	migrateFails(t, p, `[{"op": "insert_rows", "table": "opps", "rows": [{"id": 2, "title": "a", "institution": "x."}]}]`, "steps[0]", "rows [1], [2]")
	migrateOK(t, p, `[{"op": "insert_rows", "table": "opps", "rows": [{"id": 2, "title": "B", "institution": "X"}]}]`, MigrateOptions{})
	wantKeys(t, p, "opps", "[1]=a|x", "[2]=b|x")
	// A rebuild that keeps the columns keeps the match columns; the row
	// keys follow the new primary key.
	migrateOK(t, p, `[{"op": "rebuild_table", "table": "opps", "columns": [
		{"name": "title", "type": "TEXT", "not_null": true}, {"name": "school", "type": "TEXT"}, {"name": "deadline", "type": "TEXT"}, {"name": "link", "type": "TEXT"}],
		"primary_key": ["title"], "mapping": {"school": "institution"}}]`, MigrateOptions{Approved: true})
	if mo, _ := p.MatchOn(context.Background(), "opps"); !slices.Equal(mo, []string{"title", "school"}) {
		t.Errorf("after the rebuild: %v", mo)
	}
	wantKeys(t, p, "opps", `["A"]=a|x`, `["B"]=b|x`)
}

// Agent SQL can't read the keys or the match columns: the guard refuses
// them by name, as it does other _jenab_ tables.
func TestGuardRefusesMatchTables(t *testing.T) {
	p := matchProject(t)
	insertM(t, p, msg("t1"), []Row{{"id": 1, "title": "A", "institution": "X"}}, ConflictFail)
	for _, q := range []string{
		"SELECT * FROM _jenab_match",
		"SELECT match_key FROM _JENAB_MATCH",
		`SELECT * FROM "_jenab_match_on"`,
		"WITH k AS (SELECT * FROM _jenab_match) SELECT count(*) FROM k",
	} {
		if err := sqlguard.Check(q); err == nil {
			t.Errorf("layer 1 lets %q through", q)
		}
		if _, err := p.AgentQuery(context.Background(), q, nil, 10); err == nil {
			t.Errorf("an agent query reads %q", q)
		}
	}
	if _, err := p.DescribeTable(context.Background(), "_jenab_match"); !errors.Is(err, ErrNotFound) {
		t.Errorf("describe: %v", err)
	}
	if _, err := p.InsertMatched(context.Background(), limit.Interactive, msg("x"), "_jenab_match", []Row{{"table_name": "x"}}, ConflictFail); !errors.Is(err, ErrNotAgentTable) {
		t.Errorf("insert: %v", err)
	}
}

// The cost of the possible-duplicates check on a 10,000-row table: a
// 50-row insert with two match columns, and with one.
func TestPossibleDuplicatesCost(t *testing.T) {
	if testing.Short() {
		t.Skip("timing")
	}
	p := matchProject(t)
	ctx := context.Background()
	for c := range 20 {
		rows := make([]Row, 500)
		for i := range rows {
			n := c*500 + i
			rows[i] = Row{"id": n + 1, "title": fmt.Sprintf("PhD position %d in field %d of study", n, n%97), "institution": fmt.Sprintf("University %d", n%300)}
		}
		if _, err := p.InsertMatched(ctx, limit.Background, id.SourceUser, "opps", rows, ConflictFail); err != nil {
			t.Fatal(err)
		}
	}
	batch := func() []Row {
		rows := make([]Row, 50)
		for i := range rows {
			rows[i] = Row{"title": fmt.Sprintf("PhD position %d in field %d of study, funded", i*7, (i*7)%97), "institution": fmt.Sprintf("University %d", (i*7)%300)}
		}
		return rows
	}
	for _, cols := range []string{`["title", "institution"]`, `["title"]`} {
		migrateOK(t, p, `[{"op": "set_match_on", "table": "opps", "match_on": `+cols+`}]`, MigrateOptions{})
		start := time.Now()
		r, err := p.PlanInsert(ctx, "opps", batch(), ConflictSkip)
		took := time.Since(start)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("match on %s: 50 rows against 10,000 took %v, %d possible duplicates listed", cols, took, len(r.Possible))
	}
}

// TestMatchOnBuiltTable: the steps TASK-088's report gives for a table
// built before match columns, as the PhD tracker's first run built it:
// made-up "#" links, link unique, no institution given. A migration gives
// it match columns and keeps link unique; a re-run that words the titles
// another way, with other links, then adds only the new item, and a title
// worded past folding under the same link counts as there by its link.
func TestMatchOnBuiltTable(t *testing.T) {
	ctx := context.Background()
	p, _ := openTestProject(t)
	migrateOK(t, p, `[{"op": "create_table", "table": "opportunities", "columns": [
		{"name": "id", "type": "INTEGER"}, {"name": "title", "type": "TEXT", "not_null": true}, {"name": "institution", "type": "TEXT"},
		{"name": "country", "type": "TEXT"}, {"name": "field", "type": "TEXT"}, {"name": "degree", "type": "TEXT"},
		{"name": "funding", "type": "TEXT"}, {"name": "deadline", "type": "TEXT"}, {"name": "link", "type": "TEXT"},
		{"name": "first_seen", "type": "TEXT", "not_null": true}],
		"primary_key": ["id"], "unique": [["link"]]}]`, MigrateOptions{})
	titles := []string{"PhD Position in Marine Biology", "Fully Funded PhD in Economics", "PhD Studentship: Urban Planning",
		"PhD in Computational Linguistics", "Doctoral Programme in Public Health", "PhD in Materials Science",
		"PhD Scholarship in Agriculture", "PhD in Climate Policy", "PhD in Mechanical Engineering"}
	slug := func(s string) string {
		return "https://listing.example/2026/11/phd#" + strings.Trim(regexp.MustCompile(`[^a-z0-9]+`).ReplaceAllString(strings.ToLower(s), "-"), "-")
	}
	var rows []Row
	for _, ti := range titles {
		rows = append(rows, Row{"title": ti, "degree": "PhD", "link": slug(ti), "first_seen": "2026-12-07"})
	}
	if _, err := p.Insert(ctx, limit.Interactive, id.SourceOf("mcp", "c"), "opportunities", rows, ConflictFail); err != nil {
		t.Fatal(err)
	}

	// The chat's migration: match on title and institution.
	migrateOK(t, p, `[{"op": "set_match_on", "table": "opportunities", "match_on": ["title", "institution"]}]`, MigrateOptions{})
	tab, err := p.DescribeTable(ctx, "opportunities")
	unique := slices.ContainsFunc(tab.Indexes, func(ix Index) bool { return ix.Unique && slices.Equal(ix.Columns, []string{"link"}) })
	if err != nil || !slices.Equal(tab.MatchOn, []string{"title", "institution"}) || !unique {
		t.Fatalf("after the migration: %+v %v", tab, err)
	}
	if n := len(matchKeys(t, p, "opportunities")); n != 9 {
		t.Fatalf("%d keys", n)
	}

	// The re-run: the same items worded another way, with other links,
	// and one new item.
	rerun := []Row{
		{"title": "PhD position in marine biology", "degree": "PhD", "link": "https://listing.example/2026/12/phd#marine", "first_seen": "2026-12-14"},
		{"title": "Fully-Funded PhD in Economics", "degree": "PhD", "link": slug("Fully-Funded PhD in Economics") + "-2", "first_seen": "2026-12-14"},
		{"title": "PhD Studentship – Urban Planning", "degree": "PhD", "link": "#urban", "first_seen": "2026-12-14"},
		{"title": "PhD in Ocean Engineering", "degree": "PhD", "link": slug("PhD in Ocean Engineering"), "first_seen": "2026-12-14"},
		{"title": "Climate Policy PhD", "degree": "PhD", "link": slug("PhD in Climate Policy"), "first_seen": "2026-12-14"},
	}
	r, err := p.InsertMatched(ctx, limit.Interactive, id.SourceOf("mcp", "c"), "opportunities", rerun, ConflictSkip)
	if err != nil || r.Inserted != 1 || !slices.Equal(r.There, []int{0, 1, 2, 4}) || !reflect.DeepEqual(r.Taken, []Taken{{4, []string{"link"}, -1}}) ||
		len(r.Possible) != 1 || !r.Possible[0].Taken || r.Possible[0].Row != 4 {
		t.Fatalf("the re-run: %+v %v", r, err)
	}
}

// takenProject is matchProject's table with link unique, as the PhD
// tracker's real table has it.
func takenProject(t *testing.T) *ProjectDB {
	t.Helper()
	p, _ := openTestProject(t)
	migrateOK(t, p, `[{"op": "create_table", "table": "opps", "columns": [
		{"name": "id", "type": "INTEGER"}, {"name": "title", "type": "TEXT", "not_null": true},
		{"name": "institution", "type": "TEXT"}, {"name": "link", "type": "TEXT"}],
		"primary_key": ["id"], "unique": [["link"]], "match_on": ["title", "institution"]}]`, MigrateOptions{})
	insertM(t, p, msg("t1"), []Row{{"id": 1, "title": "PhD in Coastal Ecology", "institution": "North", "link": "#coastal"}}, ConflictFail)
	return p
}

// A row whose match key is new but whose unique column or key is taken
// (M3 of the review): skip counts it as there, naming the column, and
// lists the row there; error and update fail, saying the column isn't the
// match key.
func TestInsertMatchedTakenValues(t *testing.T) {
	ctx := context.Background()
	p := takenProject(t)
	rows := []Row{
		{"title": "PhD Position: Coastal Ecology", "institution": "North", "link": "#coastal"}, // reworded, same link
		{"title": "PhD in Physics", "institution": "South", "link": "#physics"},
		{"title": "PhD in Physics and Astronomy", "institution": "East", "link": "#physics"}, // the link of rows[1]
		{"id": 1, "title": "Fellowship in Botany", "institution": "West"},                    // the key of the row there
	}
	for _, c := range []Conflict{ConflictFail, ConflictUpsert} {
		_, err := p.InsertMatched(ctx, limit.Interactive, msg("t2"), "opps", rows, c)
		var re *RowError
		if !errors.As(err, &re) || re.Row != 0 || !errors.Is(err, ErrNotUnique) ||
			!strings.Contains(err.Error(), "the values of opps.link must be unique, and the row [1] there has them. link isn't the match key: opps matches items on title, institution") {
			t.Errorf("rule %d: %v", c, err)
		}
	}
	if n := len(matchKeys(t, p, "opps")); n != 1 {
		t.Fatalf("a failed insert wrote: %d keys", n)
	}
	r := insertM(t, p, msg("t3"), rows, ConflictSkip)
	if r.Inserted != 1 || !slices.Equal(r.There, []int{0, 2, 3}) {
		t.Fatalf("skip: %+v", r)
	}
	if want := []Taken{{0, []string{"link"}, -1}, {2, []string{"link"}, 1}, {3, []string{"id"}, -1}}; !reflect.DeepEqual(r.Taken, want) {
		t.Errorf("taken %+v", r.Taken)
	}
	if len(r.Possible) != 2 || !r.Possible[0].Taken || r.Possible[0].Row != 0 || r.Possible[0].Column != "link" || r.Possible[0].Key != "[1]" ||
		!strings.Contains(r.Possible[0].Existing, `"title":"PhD in Coastal Ecology"`) || r.Possible[1].Row != 3 || r.Possible[1].Column != "id" {
		t.Errorf("possible %+v", r.Possible)
	}
	wantKeys(t, p, "opps", "[1]=phd in coastal ecology|north", "[2]=phd in physics|south")
	// The plan says the same.
	pl, err := p.PlanInsert(ctx, "opps", rows, ConflictSkip)
	if err != nil || pl.Inserted != 0 || !slices.Equal(pl.There, []int{0, 1, 2, 3}) {
		t.Errorf("plan %+v %v", pl, err)
	}
	// Within one request, with error: the second row names the first.
	_, err = p.InsertMatched(ctx, limit.Interactive, msg("t4"), "opps", []Row{
		{"title": "A", "link": "#a"}, {"title": "B", "link": "#a"}}, ConflictFail)
	if err == nil || !strings.Contains(err.Error(), "rows[0] of this call has them") {
		t.Errorf("within the call: %v", err)
	}
}

// Rows of one request are compared with each other for possible
// duplicates too (L3 of the review), in small and large groups.
func TestPossibleDuplicatesInCall(t *testing.T) {
	p := matchProject(t)
	r := insertM(t, p, msg("t1"), []Row{
		{"id": 1, "title": "PhD in Coastal Ecology", "institution": "North"},
		{"id": 2, "title": "PhD in Chemistry", "institution": "North"},
		{"id": 3, "title": "PhD in Coastal Ecology and Oceanography", "institution": "North"},
		{"id": 4, "title": "PhD in Coastal Ecology", "institution": "South"},
	}, ConflictFail)
	if r.Inserted != 4 || len(r.Possible) != 1 || r.Possible[0] != (PossibleDuplicate{Row: 2, Column: "title", Other: 0}) {
		t.Errorf("%+v", r)
	}

	// One match column: every row is in one group, past the size that
	// uses the word index.
	q, _ := openTestProject(t)
	migrateOK(t, q, `[{"op": "create_table", "table": "opps", "columns": [{"name": "id", "type": "INTEGER"}, {"name": "title", "type": "TEXT"}],
		"primary_key": ["id"], "match_on": ["title"]}]`, MigrateOptions{})
	var rows []Row
	for i := range 100 {
		rows = append(rows, Row{"id": i + 1, "title": fmt.Sprintf("position %d in field %d", i, i)})
	}
	rows[90]["title"] = "position 7 in field 7 of study"
	r, err := q.InsertMatched(context.Background(), limit.Interactive, msg("t1"), "opps", rows, ConflictFail)
	if err != nil || r.Inserted != 100 || len(r.Possible) != 1 || r.Possible[0] != (PossibleDuplicate{Row: 90, Column: "title", Other: 7}) {
		t.Errorf("%+v %v", r.Possible, err)
	}
}

// A request's match key is the stored row's key whatever the column's
// type and however the value is written (L4 of the review): SQLite
// computes both.
func TestRequestKeysFollowAffinity(t *testing.T) {
	ctx := context.Background()
	vals := []any{int64(1), 1.0, "1", "1.0", " 1 ", int64(100), "1e2", 100.0, 0.1, "0.1", "abc", "0x10", true}
	for _, c := range []struct {
		typ   string
		items int // the values SQLite stores apart
	}{
		{"INTEGER", 5}, // 1 (and true); 100; 0.1; abc; 0x10
		{"REAL", 5},
		{"TEXT", 8}, // 1, " 1 " (folds to 1), true; 1.0; 100; 1e2; 100.0; 0.1; abc; 0x10
		{"BLOB", 8}, // no affinity: as given, read as text
	} {
		t.Run(c.typ, func(t *testing.T) {
			p, _ := openTestProject(t)
			migrateOK(t, p, fmt.Sprintf(`[{"op": "create_table", "table": "v", "columns": [{"name": "id", "type": "INTEGER"}, {"name": "x", "type": %q}],
				"primary_key": ["id"], "match_on": ["x"]}]`, c.typ), MigrateOptions{})
			for i, v := range vals {
				if _, err := p.InsertMatched(ctx, limit.Interactive, msg(fmt.Sprint("t", i)), "v", []Row{{"x": v}}, ConflictSkip); err != nil {
					t.Fatalf("%#v: %v", v, err)
				}
				// The value is there now, as itself or as an earlier one
				// SQLite stores the same.
				pl, err := p.PlanInsert(ctx, "v", []Row{{"x": v}}, ConflictSkip)
				if err != nil || pl.Inserted != 0 {
					t.Errorf("%#v isn't found again: %+v %v", v, pl, err)
				}
			}
			if keys := matchKeys(t, p, "v"); len(keys) != c.items {
				t.Errorf("%d items, want %d: %q", len(keys), c.items, keys)
			}
		})
	}
}

// A match clash from a form or a row action names the request's row, as
// other row errors do (L6 of the review).
func TestMatchClashNamesRow(t *testing.T) {
	ctx := context.Background()
	p := matchProject(t)
	insertM(t, p, msg("t1"), []Row{{"id": 1, "title": "A", "institution": "X"}}, ConflictFail)
	_, err := p.Insert(ctx, limit.Interactive, msg("t2"), "opps", []Row{{"id": 2, "title": "B", "institution": "X"}, {"id": 3, "title": "a.", "institution": "x"}}, ConflictFail)
	var re *RowError
	var ce *ConstraintError
	if !errors.As(err, &re) || re.Row != 1 || !errors.As(err, &ce) || ce.Kind != ConstraintUnique || !slices.Equal(ce.Columns, []string{"title", "institution"}) {
		t.Errorf("insert: %v", err)
	}
	insertM(t, p, msg("t3"), []Row{{"id": 2, "title": "B", "institution": "X"}}, ConflictFail)
	_, err = p.Update(ctx, limit.Interactive, msg("t4"), UpdateReq{Table: "opps", Set: Row{"title": "b!"}, Keys: []Row{{"id": 1}}})
	if !errors.As(err, &re) || re.Row != 0 || !errors.As(err, &ce) {
		t.Errorf("update: %v", err)
	}
	// Keys written another way than the stored one still name their row
	// (L4 of the second review): 1.0 and "1" are the INTEGER key 1. Only
	// rows[1] clashes, with the row [2]: rows[0] is at another institution.
	insertM(t, p, msg("t5"), []Row{{"id": 3, "title": "C", "institution": "Y"}}, ConflictFail)
	for _, k := range []any{1.0, "1"} {
		_, err = p.Update(ctx, limit.Interactive, msg("t6"), UpdateReq{Table: "opps", Set: Row{"title": "b!"}, Keys: []Row{{"id": 3}, {"id": k}}})
		if !errors.As(err, &re) || re.Row != 1 || !errors.As(err, &ce) {
			t.Errorf("update with the key %#v: %v", k, err)
		}
	}
}

// A match column dropped and added again under its name in one migration
// is refused at the drop (L5 of the review), and so is a rebuild that
// doesn't copy it.
func TestMatchColumnDropRefused(t *testing.T) {
	p := matchProject(t)
	insertM(t, p, msg("t1"), []Row{{"id": 1, "title": "A", "institution": "X"}}, ConflictFail)
	migrateFails(t, p, `[{"op": "drop_column", "table": "opps", "column": "institution"},
		{"op": "add_column", "table": "opps", "column": {"name": "institution", "type": "TEXT"}, "value": "'X'"}]`,
		"steps[0].column", `"opps" matches items on title, institution, and institution is one of them`)
	migrateFails(t, p, `[{"op": "rebuild_table", "table": "opps", "columns": [
		{"name": "id", "type": "INTEGER"}, {"name": "title", "type": "TEXT", "not_null": true}, {"name": "deadline", "type": "TEXT"}, {"name": "link", "type": "TEXT"}],
		"primary_key": ["id"]},
		{"op": "add_column", "table": "opps", "column": {"name": "institution", "type": "TEXT"}, "value": "'X'"}]`,
		"steps[0].columns", "no column of the new table copies institution as it is")
	// With set_match_on first, both go through.
	migrateOK(t, p, `[{"op": "set_match_on", "table": "opps", "match_on": ["title"]}, {"op": "drop_column", "table": "opps", "column": "institution"}]`, MigrateOptions{Approved: true})
	wantKeys(t, p, "opps", "[1]=a")
}

// InsertUnchanged writes nothing, and says so, when its rows would now
// add or change one (L1 of the review).
func TestInsertUnchanged(t *testing.T) {
	ctx := context.Background()
	p := matchProject(t)
	rows := []Row{{"id": 1, "title": "A", "institution": "X"}, {"id": 2, "title": "B", "institution": "X"}}
	insertM(t, p, msg("t1"), rows, ConflictFail)
	again := []Row{{"title": "a", "institution": "x"}, {"title": "b.", "institution": "X"}}
	r, err := p.InsertUnchanged(ctx, limit.Interactive, msg("t2"), "opps", again, ConflictSkip)
	if err != nil || r.Inserted != 0 || !slices.Equal(r.There, []int{0, 1}) || r.Change != "" {
		t.Fatalf("all there: %+v %v", r, err)
	}
	if _, err := p.Delete(ctx, limit.Interactive, msg("t3"), "opps", []Row{{"id": 2}}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.InsertUnchanged(ctx, limit.Interactive, msg("t4"), "opps", again, ConflictSkip); !errors.Is(err, ErrWouldWrite) {
		t.Fatalf("after a delete: %v", err)
	}
	wantKeys(t, p, "opps", "[1]=a|x")
}

// Values of one call are compared as the unique index compares them: by
// its collation and the column's affinity (L1 of the second review); and
// every row of a merged action is recorded (L2).
func TestTakenWithinCallFollowsIndex(t *testing.T) {
	ctx := context.Background()
	p, _ := openTestProject(t)
	mustExec(t, p.DB, `CREATE TABLE t (id INTEGER PRIMARY KEY, title TEXT, sym TEXT UNIQUE COLLATE NOCASE, n INTEGER UNIQUE, r REAL UNIQUE, pad TEXT UNIQUE COLLATE RTRIM)`)
	migrateOK(t, p, `[{"op": "set_match_on", "table": "t", "match_on": ["title"]}]`, MigrateOptions{})
	r, err := p.InsertMatched(ctx, limit.Interactive, msg("t1"), "t", []Row{
		{"title": "A", "sym": "BTC"},
		{"title": "B", "sym": "btc"}, // NOCASE: rows[0]'s
		{"title": "C", "n": int64(1)},
		{"title": "D", "n": "1"}, // INTEGER affinity: rows[2]'s
		{"title": "E", "n": 1.0},
		{"title": "F", "r": int64(2)},
		{"title": "G", "r": "2.0"}, // REAL affinity: rows[5]'s
		{"title": "H", "pad": "x"},
		{"title": "I", "pad": "x  "}, // RTRIM: rows[7]'s
		{"title": "J", "sym": "eth"},
		{"title": "K", "n": "01"}, // reads as 1
	}, ConflictSkip)
	if err != nil {
		t.Fatal(err)
	}
	want := []Taken{{1, []string{"sym"}, 0}, {3, []string{"n"}, 2}, {4, []string{"n"}, 2}, {6, []string{"r"}, 5}, {8, []string{"pad"}, 7}, {10, []string{"n"}, 2}}
	if r.Inserted != 5 || !reflect.DeepEqual(r.Taken, want) {
		t.Errorf("inserted %d, taken %+v", r.Inserted, r.Taken)
	}
	// Two rows of one item whose unique value a row there has: the first
	// is Taken, the second repeats it, and only the first counts as
	// stored.
	r, err = p.InsertMatched(ctx, limit.Interactive, msg("t2"), "t", []Row{{"title": "Y", "sym": "ETH"}, {"title": "y.", "sym": "eth"}}, ConflictSkip)
	if err != nil || r.Inserted != 0 || !slices.Equal(r.There, []int{0, 1}) ||
		!reflect.DeepEqual(r.Taken, []Taken{{0, []string{"sym"}, -1}}) || !reflect.DeepEqual(r.Repeats, []Repeat{{1, 0}}) ||
		len(r.Stored()) != 1 || len(r.Possible) != 1 {
		t.Errorf("merged: %+v %v", r, err)
	}
}

// A generated column can't be a match column (L3 of the second review).
func TestGeneratedMatchColumnRefused(t *testing.T) {
	p, _ := openTestProject(t)
	mustExec(t, p.DB, `CREATE TABLE g (id INTEGER PRIMARY KEY, title TEXT, slug TEXT GENERATED ALWAYS AS (lower(title)) VIRTUAL)`)
	migrateFails(t, p, `[{"op": "set_match_on", "table": "g", "match_on": ["title", "slug"]}]`, "steps[0]",
		`"g" can't match items on title, slug: slug is generated`)
	migrateOK(t, p, `[{"op": "set_match_on", "table": "g", "match_on": ["title"]}]`, MigrateOptions{})
}

// Update names a request's row even when its key repeats, or is written
// another way, in a two-column key of TEXT and INTEGER: the row is the
// first index that names it (points 5 and 6 of the third review).
func TestUpdateRowIndexKeys(t *testing.T) {
	ctx := context.Background()
	p, _ := openTestProject(t)
	migrateOK(t, p, `[{"op": "create_table", "table": "c", "columns": [
		{"name": "code", "type": "TEXT"}, {"name": "n", "type": "INTEGER"}, {"name": "title", "type": "TEXT"}],
		"primary_key": ["code", "n"], "match_on": ["title"]}]`, MigrateOptions{})
	if _, err := p.InsertMatched(ctx, limit.Interactive, msg("t1"), "c", []Row{
		{"code": "1", "n": int64(1), "title": "A"}, {"code": "1", "n": int64(2), "title": "B"}, {"code": "2", "n": int64(1), "title": "C"},
	}, ConflictFail); err != nil {
		t.Fatal(err)
	}
	var re *RowError
	var ce *ConstraintError
	for _, c := range []struct {
		name string
		keys []Row
		want int
	}{
		// ("9", 9) isn't there; ("1", 1) set to "b!" is the item of
		// ("1", 2), titled B.
		{"repeated", []Row{{"code": "9", "n": int64(9)}, {"code": "1", "n": int64(1)}, {"code": "1", "n": int64(1)}}, 1},
		{"1.0 for an INTEGER", []Row{{"code": "9", "n": int64(9)}, {"code": "1", "n": 1.0}}, 1},
		{"\"1\" for an INTEGER", []Row{{"code": "9", "n": int64(9)}, {"code": "1", "n": "1"}}, 1},
		{"repeated, written two ways", []Row{{"code": "1", "n": "1"}, {"code": "1", "n": 1.0}}, 0},
	} {
		_, err := p.Update(ctx, limit.Interactive, msg("t2"), UpdateReq{Table: "c", Set: Row{"title": "b!"}, Keys: c.keys})
		if !errors.As(err, &re) || re.Row != c.want || !errors.As(err, &ce) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	// The TEXT column keeps 1 and "1" one value, as the key compares
	// them: the INTEGER 1 for code finds the row ("1", 1).
	_, err := p.Update(ctx, limit.Interactive, msg("t3"), UpdateReq{Table: "c", Set: Row{"title": "b!"}, Keys: []Row{{"code": "9", "n": int64(9)}, {"code": int64(1), "n": int64(1)}}})
	if !errors.As(err, &re) || re.Row != 1 {
		t.Errorf("1 for a TEXT: %v", err)
	}
}
