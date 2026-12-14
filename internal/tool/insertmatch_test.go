package tool

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/store"
)

// matchEnv is a test env with a table that matches items on title and
// institution (TASK-088).
func matchEnv(t *testing.T) *Env {
	t.Helper()
	env := testEnv(t)
	var m store.Migration
	if err := json.Unmarshal([]byte(`[{"op": "create_table", "table": "opps", "columns": [
		{"name": "id", "type": "INTEGER"}, {"name": "title", "type": "TEXT", "not_null": true},
		{"name": "institution", "type": "TEXT"}, {"name": "link", "type": "TEXT"}],
		"primary_key": ["id"], "match_on": ["title", "institution"]}]`), &m.Steps); err != nil {
		t.Fatal(err)
	}
	if _, err := env.Project.DB.Migrate(context.Background(), id.SourceOf("migration", id.New()), m, store.MigrateOptions{}); err != nil {
		t.Fatal(err)
	}
	return env
}

// TestInsertOnConflict: each on_conflict mode against the match columns,
// with what the result says.
func TestInsertOnConflict(t *testing.T) {
	env := matchEnv(t)
	contains(t, mustText(t, env, "describe_table", `{"name": "opps"}`), "Match columns: (title, institution)")
	got := mustText(t, env, "insert", `{"table": "opps", "rows": [
		{"id": 1, "title": "PhD in Linguistics", "institution": "North University", "link": "#a"},
		{"id": 2, "title": "PhD in Physics", "institution": "South Institute", "link": "#b"}]}`)
	if want := "Inserted 2 rows into opps. Rows were compared on the match columns title, institution, folded."; got != want {
		t.Errorf("got %q", got)
	}

	// error, the default: the same item spelled another way fails the call.
	msg := toolError(t, env, "insert", `{"table": "opps", "rows": [{"title": "phd  in LINGUISTICS!", "institution": "North University", "link": "#c"}]}`)
	contains(t, msg, "nothing was written", "rows[0]", "has this item already", "on_conflict")

	// skip: the new row is added, the one there is left as it was.
	got = mustText(t, env, "insert", `{"table": "opps", "on_conflict": "skip", "rows": [
		{"title": "phd  in LINGUISTICS!", "institution": "North University", "link": "#c"},
		{"title": "PhD in Chemistry", "institution": "East College", "link": "#d"}]}`)
	contains(t, got, "Inserted 1 row into opps; 1 row was there already (rows[0]) and was left as it was.")
	contains(t, mustText(t, env, "query", `{"sql": "SELECT link FROM opps WHERE id = 1"}`), "#a\n(1 row)")

	// update: the given columns change; the matched ones keep their
	// stored spelling.
	got = mustText(t, env, "insert", `{"table": "opps", "on_conflict": "update", "rows": [
		{"title": "phd in linguistics", "institution": "NORTH university", "link": "#e"}]}`)
	contains(t, got, "Inserted 0 rows into opps, updated 1 row.")
	contains(t, mustText(t, env, "query", `{"sql": "SELECT title, institution, link FROM opps WHERE id = 1"}`),
		"PhD in Linguistics | North University | #e\n(1 row)")

	contains(t, toolError(t, env, "insert", `{"table": "opps", "on_conflict": "merge", "rows": [{"title": "x"}]}`),
		"/on_conflict: value must be one of 'error', 'skip', 'update'")
}

// TestInsertPossibleDuplicates: a row that shares every match column but
// one, where that one is close, is listed; nothing is written to the
// row there.
func TestInsertPossibleDuplicates(t *testing.T) {
	env := matchEnv(t)
	mustText(t, env, "insert", `{"table": "opps", "rows": [{"id": 1, "title": "PhD in Computational Linguistics", "institution": "North University"}]}`)
	got := mustText(t, env, "insert", `{"table": "opps", "on_conflict": "skip", "rows": [
		{"title": "PhD in Computational Linguistics 2027", "institution": "North University"},
		{"title": "PhD in Computational Linguistics", "institution": "West University"}]}`)
	contains(t, got, "Inserted 2 rows into opps.", "Possible duplicates (1)",
		"- rows[0] and the row [1] there differ in title: {\"id\":1,\"title\":\"PhD in Computational Linguistics\"")
	lacks(t, got, "rows[1] and")
}

// A row whose link is taken but whose match key is new counts as there
// with skip, saying by which column, and fails with error (M3 of the
// review); rows of one call are compared with each other (L3).
func TestInsertTakenAndInCall(t *testing.T) {
	env := testEnv(t)
	var m store.Migration
	if err := json.Unmarshal([]byte(`[{"op": "create_table", "table": "opps", "columns": [
		{"name": "id", "type": "INTEGER"}, {"name": "title", "type": "TEXT", "not_null": true},
		{"name": "institution", "type": "TEXT"}, {"name": "link", "type": "TEXT"}],
		"primary_key": ["id"], "unique": [["link"]], "match_on": ["title", "institution"]}]`), &m.Steps); err != nil {
		t.Fatal(err)
	}
	if _, err := env.Project.DB.Migrate(context.Background(), id.SourceOf("migration", id.New()), m, store.MigrateOptions{}); err != nil {
		t.Fatal(err)
	}
	mustText(t, env, "insert", `{"table": "opps", "rows": [{"id": 1, "title": "PhD in Coastal Ecology", "institution": "North", "link": "#coastal"}]}`)
	first := `[{"title": "PhD Position: Coastal Ecology", "institution": "North", "link": "#coastal"},
		{"title": "PhD in Physics", "institution": "South", "link": "#physics"},
		{"title": "PhD in Physics and Astronomy", "institution": "South", "link": "#astro"},
		{"title": "Fellowship in Botany", "institution": "West", "link": "#physics"}`
	rows := first + `,
		{"title": "phd in physics", "institution": "south", "link": "#other"},
		{"title": "PhD in Coastal Ecology!", "institution": "north"}]`
	contains(t, toolError(t, env, "insert", `{"table": "opps", "rows": `+first+`]}`),
		"rows[0]", "the values of opps.link must be unique, and the row [1] there has them. link isn't the match key")
	got := mustText(t, env, "insert", `{"table": "opps", "on_conflict": "skip", "rows": `+rows+`}`)
	// rows[4] names the item of rows[1], whatever its link; rows[5] is
	// the row [1] there, by the match columns.
	contains(t, got, "Inserted 2 rows into opps; 2 rows were there already (rows[0], rows[5]; rows[0] by the same link, not by the match columns) and were left as they were; "+
		"not added, as they repeat a row of this call: rows[3] has the same link as rows[1], rows[4] names the same item as rows[1].",
		"Possible duplicates (2)",
		`- rows[0] wasn't added: it has the link of the row [1] there, but other match columns: {"id":1,"title":"PhD in Coastal Ecology"`,
		"- rows[2] and rows[1] of this call differ in title; both were added")
}
