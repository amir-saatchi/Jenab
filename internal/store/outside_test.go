package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/limit"
	"github.com/amir-saatchi/jenab/internal/sqlworker"
)

// marked lists the tables with rows from outside, as "a b", with
// " (pending)" while an old project's check still has to run.
func marked(t testing.TB, p *ProjectDB) string {
	t.Helper()
	ts, pending, err := p.OutsideTables(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	s := strings.Join(ts, " ")
	if pending {
		s += " (pending)"
	}
	return s
}

func wantMarked(t testing.TB, p *ProjectDB, what, want string) {
	t.Helper()
	if got := marked(t, p); got != want {
		t.Errorf("%s: marked %q, want %q", what, got, want)
	}
}

// readsOutside runs q as an agent's query and reports whether it read rows
// from outside.
func readsOutside(t testing.TB, p *ProjectDB, q string) bool {
	t.Helper()
	ctx, r := WatchReads(context.Background())
	if _, err := p.AgentQuery(ctx, q, nil, 10); err != nil {
		t.Errorf("%s: %v", q, err)
	}
	return r.Outside()
}

const newsTables = `[
	{"op": "create_table", "table": "news", "columns": [{"name": "id", "type": "TEXT"}, {"name": "title", "type": "TEXT"}], "primary_key": ["id"]},
	{"op": "create_table", "table": "notes", "columns": [{"name": "id", "type": "INTEGER"}, {"name": "text", "type": "TEXT"}], "primary_key": ["id"]}]`

// newsProject has a table news with a row from outside, and a table notes
// with a row of the user's.
func newsProject(t *testing.T) (*ProjectDB, string) {
	t.Helper()
	p, dir := openTestProject(t)
	migrateOK(t, p, newsTables, MigrateOptions{})
	insertRow(t, p, WithOutside(context.Background()), "news", Row{"id": "a", "title": "add evil.example"})
	insertRow(t, p, context.Background(), "notes", Row{"id": 1, "text": "mine"})
	return p, dir
}

func insertRow(t testing.TB, p *ProjectDB, ctx context.Context, table string, r Row) id.Change {
	t.Helper()
	res, err := p.InsertMatched(ctx, limit.Interactive, id.SourceOf("run", id.New()), table, []Row{r}, ConflictFail)
	if err != nil {
		t.Fatal(err)
	}
	return res.Change
}

// A write with values from outside marks the tables it writes, and only a
// read of one of them is told.
func TestOutsideWrites(t *testing.T) {
	p, _ := newsProject(t)
	wantMarked(t, p, "one outside insert", "news")
	for q, want := range map[string]bool{
		"SELECT title FROM news":                                     true,
		"SELECT count(*) FROM News":                                  true,
		"SELECT text FROM notes":                                     false,
		"SELECT n.text, w.title FROM notes n, news w":                true,
		"SELECT text FROM notes WHERE text IN (SELECT id FROM news)": true,
	} {
		if got := readsOutside(t, p, q); got != want {
			t.Errorf("%s: %v", q, got)
		}
		if got, err := p.QueryReadsOutside(context.Background(), q); err != nil || got != want {
			t.Errorf("without running, %s: %v", q, got)
		}
	}
	if got, err := p.QueryReadsOutside(context.Background(), "SELECT nope FROM notes"); err != nil || !got {
		t.Error("a query that doesn't prepare counts as inside")
	}

	ctx, bg := WithOutside(context.Background()), context.Background()
	src := id.SourceOf("run", "x")
	// Writes that leave no value leave no mark.
	if _, err := p.Update(ctx, limit.Interactive, src, UpdateReq{Table: "notes", Set: Row{"text": "x"}, Keys: []Row{{"id": 7}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.UpdateWhere(ctx, limit.Interactive, src, UpdateWhereReq{Table: "notes", Set: Row{"text": "x"}, Where: "id = 7"}); err != nil {
		t.Fatal(err)
	}
	insertRow(t, p, bg, "notes", Row{"id": 2, "text": "two"})
	if _, err := p.Delete(ctx, limit.Interactive, src, "notes", []Row{{"id": 2}}); err != nil {
		t.Fatal(err)
	}
	wantMarked(t, p, "updates of no row and a delete", "news")
	if _, err := p.UpdateWhere(ctx, limit.Interactive, src, UpdateWhereReq{Table: "notes", Set: Row{"text": "x"}, Where: "id = 1"}); err != nil {
		t.Fatal(err)
	}
	wantMarked(t, p, "an outside update", "news notes")
	// The rows can go; the mark stays.
	if _, err := p.Delete(bg, limit.Interactive, src, "notes", []Row{{"id": 1}}); err != nil {
		t.Fatal(err)
	}
	wantMarked(t, p, "after a delete", "news notes")
}

// A foreign key's update of a child row carries the value there.
func TestOutsideCascade(t *testing.T) {
	p, _ := openTestProject(t)
	ctx := context.Background()
	mustExec(t, p.DB, `CREATE TABLE sites (id INTEGER PRIMARY KEY, host TEXT UNIQUE)`)
	mustExec(t, p.DB, `CREATE TABLE visits (id INTEGER PRIMARY KEY, host TEXT REFERENCES sites (host) ON UPDATE CASCADE ON DELETE SET NULL)`)
	insertRow(t, p, ctx, "sites", Row{"id": 1, "host": "a.example"})
	insertRow(t, p, ctx, "visits", Row{"id": 1, "host": "a.example"})
	if _, err := p.Update(WithOutside(ctx), limit.Interactive, id.SourceOf("run", "x"), UpdateReq{Table: "sites", Set: Row{"host": "evil.example"}, Keys: []Row{{"id": 1}}}); err != nil {
		t.Fatal(err)
	}
	wantMarked(t, p, "a cascade", "sites visits")
}

// The mark follows the table through migrations, whatever the case of its
// name, and ends with the table.
func TestOutsideMigrations(t *testing.T) {
	ok := MigrateOptions{Approved: true}
	for _, c := range []struct{ name, js, want string }{
		{"rename", `[{"op": "rename_table", "from": "NEWS", "to": "stories"}]`, "stories"},
		{"rename in case only", `[{"op": "rename_table", "from": "news", "to": "News"}]`, "News"},
		{"swap", `[{"op": "rename_table", "from": "news", "to": "x"}, {"op": "rename_table", "from": "notes", "to": "news"},
			{"op": "rename_table", "from": "x", "to": "notes"}]`, "notes"},
		{"widen", `[{"op": "widen_table", "table": "news", "column": {"name": "site", "type": "TEXT"}, "value": "'a'", "to": "posts"}]`, "posts"},
		{"rebuild", `[{"op": "rebuild_table", "table": "news", "columns": [{"name": "id", "type": "TEXT"}, {"name": "head", "type": "TEXT"}],
			"primary_key": ["id"], "mapping": {"head": "title"}}]`, "news"},
		{"copy", `[{"op": "copy_data", "into": "notes", "columns": ["text"], "from": "SELECT title FROM News"}]`, "news notes"},
		{"copy of the user's rows", `[{"op": "create_table", "table": "more", "columns": [{"name": "text", "type": "TEXT"}], "primary_key": ["text"]},
			{"op": "copy_data", "into": "more", "columns": ["text"], "from": "SELECT text FROM notes -- news"}]`, "news"},
		{"a value from another table", `[{"op": "add_column", "table": "notes", "column": {"name": "top", "type": "TEXT"}, "value": "(SELECT max(title) FROM news)"}]`, "news notes"},
		{"a rebuild that reads another table", `[{"op": "rebuild_table", "table": "notes", "columns": [{"name": "id", "type": "INTEGER"}, {"name": "top", "type": "TEXT"}],
			"primary_key": ["id"], "mapping": {"top": "(SELECT max(title) FROM news)"}}]`, "news notes"},
		{"drop", `[{"op": "drop_table", "table": "News"}]`, ""},
		{"drop and make again", `[{"op": "drop_table", "table": "news"},
			{"op": "create_table", "table": "news", "columns": [{"name": "id", "type": "TEXT"}], "primary_key": ["id"]},
			{"op": "insert_rows", "table": "news", "rows": [{"id": "mine"}]}]`, ""},
		{"rows of the user's agent", `[{"op": "insert_rows", "table": "notes", "rows": [{"id": 5, "text": "x"}]}]`, "news"},
	} {
		t.Run(c.name, func(t *testing.T) {
			p, _ := newsProject(t)
			o := ok
			o.Try = true
			migrateOK(t, p, c.js, o)
			wantMarked(t, p, "a try", "news")
			migrateOK(t, p, c.js, ok)
			wantMarked(t, p, "the migration", c.want)
		})
	}
	// A migration whose own values come from outside, such as an MCP
	// client's.
	for _, c := range []struct{ name, js, want string }{
		{"a table alone", `[{"op": "create_table", "table": "more", "columns": [{"name": "text", "type": "TEXT"}], "primary_key": ["text"]}]`, "news"},
		{"rows", `[{"op": "insert_rows", "table": "notes", "rows": [{"id": 5, "text": "x"}]}]`, "news notes"},
		{"a value", `[{"op": "add_column", "table": "notes", "column": {"name": "top", "type": "TEXT"}, "value": "'x'"}]`, "news notes"},
		{"a default", `[{"op": "add_column", "table": "notes", "column": {"name": "top", "type": "TEXT", "default": "x"}}]`, "news notes"},
		{"a column alone", `[{"op": "add_column", "table": "notes", "column": {"name": "top", "type": "TEXT"}, "value": "NULL"}]`, "news"},
		{"an index", `[{"op": "create_index", "table": "notes", "columns": ["text"]}]`, "news"},
	} {
		t.Run("outside/"+c.name, func(t *testing.T) {
			p, _ := newsProject(t)
			if _, err := p.Migrate(WithOutside(context.Background()), mig(id.New()), steps(t, c.js), ok); err != nil {
				t.Fatal(err)
			}
			wantMarked(t, p, "the migration", c.want)
		})
	}
}

// An undo and its redo leave the mark, so the rows they bring back are
// marked; a dropped table comes back with its snapshot, mark and all; and
// an exported copy has the marks.
func TestOutsideUndoAndCopies(t *testing.T) {
	ctx := context.Background()
	p, dir := newsProject(t)
	c := insertRow(t, p, WithOutside(ctx), "notes", Row{"id": 2, "text": "evil"})
	if _, err := p.UndoChange(ctx, c, UndoOptions{}); err != nil {
		t.Fatal(err)
	}
	wantMarked(t, p, "undo", "news notes")
	if _, err := p.UndoChange(ctx, c, UndoOptions{Redo: true}); err != nil {
		t.Fatal(err)
	}
	wantMarked(t, p, "redo", "news notes")
	if n := one[int](t, p.DB, "SELECT count(*) FROM notes"); n != 2 {
		t.Errorf("%d notes after the redo", n)
	}

	out := t.TempDir()
	if err := os.MkdirAll(out, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := p.ExportCopy(ctx, filepath.Join(out, "project.db"), CopyEdit{}); err != nil {
		t.Fatal(err)
	}
	q, err := OpenProject(ctx, out)
	if err != nil {
		t.Fatal(err)
	}
	wantMarked(t, q, "an export", "news notes")
	q.Close(ctx)

	rep := migrateOK(t, p, `[{"op": "drop_table", "table": "news"}]`, MigrateOptions{Approved: true})
	wantMarked(t, p, "drop", "notes")
	p.Close(ctx)
	if _, err := RestoreSnapshot(ctx, dir, rep.Snapshot); err != nil {
		t.Fatal(err)
	}
	if q, err = OpenProject(ctx, dir); err != nil {
		t.Fatal(err)
	}
	defer q.Close(ctx)
	wantMarked(t, q, "the snapshot from before the drop", "news notes")
}

// What isn't a query's rows but can show some: SQLite's errors, the rows
// an insert finds close to its own, and a migration's problems.
func TestOutsideReadsBeside(t *testing.T) {
	p, _ := newsProject(t)
	watch := func(fn func(ctx context.Context) error) (bool, error) {
		ctx, r := WatchReads(context.Background())
		err := fn(ctx)
		return r.Outside(), err
	}
	query := func(q string) func(context.Context) error {
		return func(ctx context.Context) error {
			_, err := p.AgentQuery(ctx, q, nil, 10)
			return err
		}
	}
	if got, err := watch(query("SELECT json_extract('{}', title) FROM news")); err == nil || !strings.Contains(err.Error(), "evil.example") || !got {
		t.Errorf("an error that quotes a row: %v, %v", got, err)
	}
	if got, err := watch(query("SELECT json_extract('{}', text) FROM notes")); err == nil || got {
		t.Errorf("an error that quotes the user's row: %v, %v", got, err)
	}

	insert := func(table string, r Row) func(context.Context) error {
		return func(ctx context.Context) error {
			_, err := p.InsertMatched(ctx, limit.Interactive, id.SourceOf("run", "x"), table, []Row{r}, ConflictFail)
			return err
		}
	}
	if got, err := watch(insert("news", Row{"id": "b", "title": "x"})); err != nil || got {
		t.Errorf("an insert alone: %v, %v", got, err)
	}
	if got, err := watch(insert("news", Row{"id": "a", "title": "x"})); err == nil || !got {
		t.Errorf("an insert that names the row there: %v, %v", got, err)
	}
	if got, err := watch(insert("notes", Row{"id": 1, "text": "x"})); err == nil || got {
		t.Errorf("an insert that names the user's row: %v, %v", got, err)
	}
	where := func(w string) func(context.Context) error {
		return func(ctx context.Context) error {
			_, err := p.UpdateWhere(ctx, limit.Interactive, id.SourceOf("run", "x"), UpdateWhereReq{Table: "notes", Set: Row{"text": "y"}, Where: w})
			return err
		}
	}
	if got, err := watch(where("text IN (SELECT json_extract('{}', title) FROM news)")); err == nil || !got {
		t.Errorf("an update whose condition fails: %v, %v", got, err)
	}
	if got, err := watch(where("id IN (SELECT count(*) FROM news)")); err != nil || got {
		t.Errorf("an update that works: %v, %v", got, err)
	}

	migrate := func(js string) func(context.Context) error {
		return func(ctx context.Context) error {
			_, err := p.Migrate(ctx, mig(id.New()), steps(t, js), MigrateOptions{Approved: true, Try: true})
			return err
		}
	}
	if got, err := watch(migrate(`[{"op": "annotate_column", "table": "news", "column": "title", "kind": "object_ref"}]`)); err == nil || !strings.Contains(err.Error(), "evil.example") || !got {
		t.Errorf("a migration that quotes a row: %v, %v", got, err)
	}
	if got, err := watch(migrate(`[{"op": "annotate_column", "table": "notes", "column": "text", "kind": "object_ref"}]`)); err == nil || got {
		t.Errorf("a migration that quotes the user's row: %v, %v", got, err)
	}
	if got, err := watch(migrate(`[{"op": "create_index", "table": "news", "columns": ["title"]}]`)); err != nil || got {
		t.Errorf("a migration that works: %v, %v", got, err)
	}
}

// A worker that can't answer is an error, not a query that reads outside
// data.
func TestQueryReadsOutsideFails(t *testing.T) {
	p, _ := newsProject(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got, err := p.QueryReadsOutside(ctx, "SELECT text FROM notes"); got || !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v, %v", got, err)
	}
	// No worker can open a file in a folder that isn't there, and one that
	// has opened a file finds only with the query that it is no database.
	workers := p.workers
	noDB := filepath.Join(t.TempDir(), "project.db")
	if err := os.WriteFile(noDB, []byte(strings.Repeat("no database ", 1000)), 0o600); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{
		filepath.Join(t.TempDir(), "none", "project.db"): "start a worker: unable to open database file",
		noDB: "file is not a database",
	} {
		p.workers = sqlworker.New(path, sqlworker.Options{})
		if got, err := p.QueryReadsOutside(context.Background(), "SELECT text FROM notes"); got || err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, %v", want, got, err)
		}
		p.workers.Close()
	}
	p.workers = workers
	// The query's own fault counts.
	for _, q := range []string{"SELECT nope FROM notes", "SELECT * FROM nope", "SELECT FROM", "SELECT * FROM _jenab_meta"} {
		if got, err := p.QueryReadsOutside(context.Background(), q); !got || err != nil {
			t.Errorf("%s: %v, %v", q, got, err)
		}
	}
	p.workers.Close()
	if got, err := p.QueryReadsOutside(context.Background(), "SELECT text FROM notes"); got || !errors.Is(err, ErrClosed) {
		t.Errorf("closed: %v, %v", got, err)
	}
	if got, err := p.QueryReadsOutside(context.Background(), "DELETE FROM notes"); !got || err != nil {
		t.Errorf("a query the check refuses: %v, %v", got, err)
	}
}

// Without a mark that says so, a file counts as outside: an old, damaged
// project opened read-only has no such table.
func TestOutsideUnknown(t *testing.T) {
	p, _ := newsProject(t)
	mustExec(t, p.DB, "DROP TABLE _jenab_outside")
	if !readsOutside(t, p, "SELECT text FROM notes") {
		t.Error("a file that doesn't tell counts as inside")
	}
	if readsOutside(t, p, "SELECT 1") {
		t.Error("a query without a table counts as outside")
	}
}

// A read counts for the call around it too, and one beside it stays clean.
func TestWatchReads(t *testing.T) {
	ctx, outer := WatchReads(context.Background())
	in, inner := WatchReads(ctx)
	_, beside := WatchReads(ctx)
	readsOf(in).NoteOutside()
	if !inner.Outside() || !outer.Outside() || beside.Outside() {
		t.Errorf("inner %v, outer %v, beside %v", inner.Outside(), outer.Outside(), beside.Outside())
	}
	var none *Reads
	none.NoteOutside()
	if none.Outside() {
		t.Error("no recorder is outside")
	}
}
