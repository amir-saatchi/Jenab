package tool

import (
	"context"
	"encoding/json"
	"strconv"
	"testing"

	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/store"
)

// originEnv is a test env with tables that have the origin columns: one
// that pipelines fill and three where such a column can't stay empty.
func originEnv(t *testing.T) *Env {
	t.Helper()
	env := testEnv(t)
	var m store.Migration
	if err := json.Unmarshal([]byte(`[
		{"op": "create_table", "table": "quotes", "columns": [{"name": "date", "type": "TEXT"}, {"name": "price", "type": "REAL"},
			{"name": "_run_id", "type": "TEXT"}, {"name": "_fetched_at", "type": "TEXT"}], "primary_key": ["date"]},
		{"op": "create_table", "table": "strict_quotes", "columns": [{"name": "date", "type": "TEXT"},
			{"name": "_Run_ID", "type": "TEXT", "not_null": true}], "primary_key": ["date"]},
		{"op": "create_table", "table": "run_quotes", "columns": [{"name": "date", "type": "TEXT"},
			{"name": "_run_id", "type": "TEXT"}], "primary_key": ["date", "_run_id"]},
		{"op": "create_table", "table": "plain", "columns": [{"name": "date", "type": "TEXT"}], "primary_key": ["date"]}]`), &m.Steps); err != nil {
		t.Fatal(err)
	}
	if _, err := env.Project.DB.Migrate(context.Background(), id.SourceOf("migration", id.New()), m, store.MigrateOptions{}); err != nil {
		t.Fatal(err)
	}
	return env
}

const (
	leftBoth = "\n_run_id and _fetched_at were left out: only a pipeline run fills them."
	leftRun  = "\n_run_id was left out: only a pipeline run fills it."
)

// Rows written by hand can't look fetched: insert leaves the origin columns
// out and says so (TASK-099).
func TestInsertLeavesOriginOut(t *testing.T) {
	env := originEnv(t)
	got := mustText(t, env, "insert", `{"table": "quotes", "rows": [
		{"date": "2026-12-01", "price": 1, "_run_id": "manual", "_fetched_at": "2026-12-25T10:00:00Z"},
		{"date": "2026-12-02", "price": 2, "_RUN_ID": "manual"}]}`)
	if want := "Inserted 2 rows into quotes." + leftBoth; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	const origins = `{"sql": "SELECT count(*), count(_run_id), count(_fetched_at) FROM quotes"}`
	contains(t, mustText(t, env, "query", origins), "2 | 0 | 0\n")

	if got := mustText(t, env, "insert", `{"table": "quotes", "rows": [{"date": "2026-12-03", "_run_id": "x"}]}`); got != "Inserted 1 row into quotes."+leftRun {
		t.Errorf("got %q", got)
	}
	if got := mustText(t, env, "insert", `{"table": "quotes", "rows": [{"date": "2026-12-04"}]}`); got != "Inserted 1 row into quotes." {
		t.Errorf("without them: %q", got)
	}
}

// An update by insert keeps the origin of the row that is there, whatever
// the call gives, null too.
func TestInsertUpdateKeepsOrigin(t *testing.T) {
	env := originEnv(t)
	if _, err := env.Project.DB.Insert(context.Background(), env.Priority, id.SourceOf("pipeline", "p"), "quotes",
		[]store.Row{{"date": "2026-12-01", "price": 1.0, "_run_id": "R1", "_fetched_at": "F1"}}, store.ConflictFail); err != nil {
		t.Fatal(err)
	}
	for i, origin := range []string{`"_run_id": "manual", "_fetched_at": "now"`, `"_run_id": null, "_fetched_at": null`} {
		got := mustText(t, env, "insert", `{"table": "quotes", "on_conflict": "update", "rows": [{"date": "2026-12-01", "price": `+strconv.Itoa(5+i)+`, `+origin+`}]}`)
		contains(t, got, "updated 1 row", leftBoth)
		contains(t, mustText(t, env, "query", `{"sql": "SELECT price, _run_id, _fetched_at FROM quotes"}`), strconv.Itoa(5+i)+" | R1 | F1\n")
	}
}

// Where the row can't do without the column, the error says why the value
// that was given isn't there.
func TestInsertOriginNeeded(t *testing.T) {
	env := originEnv(t)
	const why = "only a pipeline run fills this column, and it can't be empty here, so only a run can add rows to this table"
	for _, c := range []struct{ args, want string }{
		{`{"table": "strict_quotes", "rows": [{"date": "2026-12-01", "_run_id": "manual"}]}`, "rows[0]._Run_ID: " + why},
		{`{"table": "strict_quotes", "rows": [{"date": "2026-12-01"}]}`, "rows[0]._Run_ID: " + why},
		{`{"table": "run_quotes", "rows": [{"date": "2026-12-01", "_run_id": "manual"}]}`, "rows[0]._run_id: " + why},
		{`{"table": "quotes", "rows": [{"_run_id": "manual"}]}`, "rows[0]: the row has only _run_id, which only a pipeline run fills"},
		{`{"table": "plain", "rows": [{"date": "2026-12-01", "_run_id": "manual"}]}`, `plain has no column "_run_id"`},
	} {
		got := toolError(t, env, "insert", c.args)
		contains(t, got, "nothing was written", c.want)
		lacks(t, got, "needs a value")
		if _, _, err := CheckInsert(context.Background(), env, json.RawMessage(c.args)); err == nil || err.Error() != got {
			t.Errorf("CheckInsert says %v, insert %q", err, got)
		}
	}
}

// The checks before an insert over MCP leave the same out and say the same.
func TestCheckInsertLeavesOriginOut(t *testing.T) {
	env, ctx := originEnv(t), context.Background()
	args := json.RawMessage(`{"table": "quotes", "on_conflict": "update", "rows": [{"date": "2026-12-01", "price": 1, "_run_id": "manual"}]}`)
	tab, note, err := CheckInsert(ctx, env, args)
	if err != nil || tab.Name != "quotes" || "\n"+note != leftRun {
		t.Fatalf("CheckInsert: %q %q %v", tab.Name, note, err)
	}
	mustText(t, env, "insert", string(args))
	// The same call again has nothing to write: the value it gives for
	// _run_id is no difference.
	_, plan, err := PlanInsert(ctx, env, args)
	if err != nil || plan.Inserted+plan.Updated != 0 {
		t.Errorf("plan: %+v %v", plan, err)
	}
	text, err := InsertUnchanged(ctx, env, args)
	if err != nil {
		t.Fatal(err)
	}
	contains(t, text, "Inserted 0 rows into quotes", leftRun)
}
