package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/limit"
)

const revertWorkerEnv = "JENAB_REVERT_WORKER"

// TestRevertWorker is the worker side of TestRevertRun30k: it reverts the
// run with the conflict skipped, and exits after its second chunk
// committed, as an app that stops halfway. It runs only inside that test.
func TestRevertWorker(t *testing.T) {
	dir := os.Getenv(revertWorkerEnv)
	if dir == "" {
		t.Skip("runs only as TestRevertRun30k's worker")
	}
	p, err := OpenProject(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	revertHook = func(chunk int) {
		if chunk == 1 {
			os.Exit(3) // no close: the files are left as a stopped app leaves them
		}
	}
	_, err = p.RevertRun(context.Background(), "R30K", UndoOptions{Skip: []UndoItem{{Table: "prices", Key: `["C7","d000550"]`}}})
	t.Fatalf("the revert returned instead of stopping: %v", err)
}

// pricesDump is the prices table, ordered, for comparing states.
func pricesDump(t *testing.T, p *ProjectDB) string {
	t.Helper()
	return one[string](t, p.DB, `SELECT coalesce(group_concat(coin || '|' || date || '|' || price || '|' || coalesce(note, ''), ';'), '')
		FROM (SELECT * FROM prices ORDER BY coin, date)`)
}

// The ticket's case (P4-04): a 30,000-row run is reverted in chunks. A row
// the user changed since stops it before anything is written; with that
// row skipped, it goes in chunks, the app stops after two, and the next
// RevertRun goes on and finishes. Redo puts the run back.
func TestRevertRun30k(t *testing.T) {
	ctx := context.Background()
	p, dir := openTestProject(t)
	mustExec(t, p.DB, `CREATE TABLE prices (coin TEXT, date TEXT, price REAL, note TEXT, PRIMARY KEY (coin, date))`)
	seedPrices(t, p, 3_000) // days d000000 to d000059
	before := pricesDump(t, p)
	run := id.SourceOf("run", "R30K")
	// 3,000 updates of the seeded rows, 27,000 new rows.
	r, err := p.Insert(ctx, limit.Background, run, "prices", upsertRows(30_000, 0.1, 0, 0), ConflictUpsert)
	if err != nil || r.Inserted != 27_000 || r.Updated != 3_000 {
		t.Fatalf("the run: %+v, %v", r, err)
	}
	after := pricesDump(t, p)
	// The user changes a row the run inserted, one of its first.
	changed := UndoItem{Table: "prices", Key: `["C7","d000550"]`}
	if _, err := p.Update(ctx, limit.Interactive, msg("01EDIT"), UpdateReq{Table: "prices", Set: Row{"note": "mine"}, Keys: []Row{{"coin": "C7", "date": "d000550"}}}); err != nil {
		t.Fatal(err)
	}
	st, err := p.RevertRunState(ctx, "R30K")
	if err != nil || st.Undo.Entries != 30_000 || st.Undo.TooBig {
		t.Fatalf("state %+v, %v", st.Undo, err)
	}
	start := time.Now()
	res, err := p.RevertRun(ctx, "R30K", UndoOptions{})
	if !errors.Is(err, ErrUndoConflict) || len(res.Conflicts) != 1 || res.Conflicts[0].Item != changed || res.Conflicts[0].Source != msg("01EDIT") {
		t.Fatalf("the change since: %v, %+v", err, res.Conflicts)
	}
	if len(res.Written) != 0 || one[int](t, p.DB, `SELECT count(*) FROM _jenab_changes WHERE source LIKE 'undo:%'`) != 0 {
		t.Fatal("the conflict check wrote")
	}
	t.Logf("conflict check of 30,000 rows: %v", time.Since(start).Round(time.Millisecond))
	p.Close(ctx)

	// The worker stops after two chunks.
	cmd := exec.Command(os.Args[0], "-test.run=^TestRevertWorker$", "-test.count=1")
	cmd.Env = append(os.Environ(), revertWorkerEnv+"="+dir)
	out, err := cmd.CombinedOutput()
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != 3 {
		t.Fatalf("the worker: %v\n%s", err, out)
	}
	p, err = OpenProject(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(ctx)
	st, err = p.RevertRunState(ctx, "R30K")
	if err != nil {
		t.Fatal(err)
	}
	reverted := st.Redo.Entries
	if reverted < 2*RevertChunk || reverted >= 30_000 || st.Undo.Entries+reverted != 30_000 {
		t.Fatalf("after the stop: undo %+v, redo %+v", st.Undo, st.Redo)
	}
	if st.Last == nil || st.Last.Redo {
		t.Errorf("the last action is the revert: %+v", st.Last)
	}

	start = time.Now()
	res, err = p.RevertRun(ctx, "R30K", UndoOptions{Skip: []UndoItem{changed}})
	if err != nil {
		t.Fatalf("the rest: %v, %+v", err, res.Conflicts)
	}
	t.Logf("the rest, %d rows in %d chunks: %v", 30_000-reverted, len(res.Written), time.Since(start).Round(time.Millisecond))
	if len(res.Skipped) != 1 || res.Skipped[0] != changed {
		t.Errorf("skipped %+v", res.Skipped)
	}
	// All back as before the run, but the skipped row, which stays.
	if got := one[string](t, p.DB, `SELECT note FROM prices WHERE coin = 'C7' AND date = 'd000550'`); got != "mine" {
		t.Errorf("the skipped row: %s", got)
	}
	if pricesDumpBut(t, p, "C7", "d000550") != before {
		t.Error("the revert didn't put the table back as before the run")
	}
	st, _ = p.RevertRunState(ctx, "R30K")
	if st.Undo.Entries != 1 || st.Redo.Entries != 29_999 { // the skipped row is still in effect
		t.Errorf("state after: undo %+v, redo %+v", st.Undo, st.Redo)
	}

	// Redo puts the run back, in chunks too.
	res, err = p.RevertRun(ctx, "R30K", UndoOptions{Redo: true})
	if err != nil {
		t.Fatalf("redo: %v, %+v", err, res.Conflicts)
	}
	if pricesDumpBut(t, p, "C7", "d000550") != pricesDumpOf(after, "C7|d000550|") {
		t.Error("the redo didn't put the run back")
	}
}

// pricesDumpBut is pricesDump without one row.
func pricesDumpBut(t *testing.T, p *ProjectDB, coin, date string) string {
	t.Helper()
	return one[string](t, p.DB, `SELECT coalesce(group_concat(coin || '|' || date || '|' || price || '|' || coalesce(note, ''), ';'), '')
		FROM (SELECT * FROM prices WHERE NOT (coin = ? AND date = ?) ORDER BY coin, date)`, coin, date)
}

// pricesDumpOf is a dump without the row that starts with prefix.
func pricesDumpOf(dump, prefix string) string {
	var out []string
	for _, r := range strings.Split(dump, ";") {
		if !strings.HasPrefix(r, prefix) {
			out = append(out, r)
		}
	}
	return strings.Join(out, ";")
}

// A run that inserts parents and then their children: chunks of 3 entries
// revert the children first, so no foreign key stands in the way.
func TestRevertRunChunkOrder(t *testing.T) {
	ctx := context.Background()
	p, _ := openTestProject(t)
	mustExec(t, p.DB, `CREATE TABLE parent (id INTEGER PRIMARY KEY, name TEXT)`)
	mustExec(t, p.DB, `CREATE TABLE child (id INTEGER PRIMARY KEY, parent INTEGER REFERENCES parent(id), name TEXT)`)
	old := revertChunk
	revertChunk = 3
	defer func() { revertChunk = old }()
	run := id.SourceOf("run", "RFK")
	var parents, children []Row
	for i := 1; i <= 5; i++ {
		parents = append(parents, Row{"id": int64(i), "name": fmt.Sprint("p", i)})
		children = append(children, Row{"id": int64(i), "parent": int64(i), "name": fmt.Sprint("c", i)}, Row{"id": int64(10 + i), "parent": int64(i)})
	}
	if _, err := p.Insert(ctx, limit.Background, run, "parent", parents, ConflictFail); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Insert(ctx, limit.Background, run, "child", children, ConflictFail); err != nil {
		t.Fatal(err)
	}
	// A parent updated after its children: it goes with its insert, by its
	// oldest entry.
	if _, err := p.Update(ctx, limit.Background, run, UpdateReq{Table: "parent", Set: Row{"name": "x"}, Keys: []Row{{"id": int64(1)}}}); err != nil {
		t.Fatal(err)
	}
	var chunks []int
	revertHook = func(c int) { chunks = append(chunks, c) }
	defer func() { revertHook = nil }()
	res, err := p.RevertRun(ctx, "RFK", UndoOptions{})
	if err != nil {
		t.Fatalf("%v, %+v", err, res.Conflicts)
	}
	if len(chunks) < 4 || one[int](t, p.DB, `SELECT count(*) FROM parent`)+one[int](t, p.DB, `SELECT count(*) FROM child`) != 0 {
		t.Errorf("chunks %v, rows left", chunks)
	}
	if res.Plan.Rows[0].Rows+res.Plan.Rows[1].Rows != 15 {
		t.Errorf("plan %+v", res.Plan)
	}
	// Redo too.
	if res, err := p.RevertRun(ctx, "RFK", UndoOptions{Redo: true}); err != nil {
		t.Fatalf("redo: %v, %+v", err, res.Conflicts)
	}
	if one[string](t, p.DB, `SELECT name FROM parent WHERE id = 1`) != "x" || one[int](t, p.DB, `SELECT count(*) FROM child`) != 10 {
		t.Error("redo didn't put the run back")
	}
}

// A stop between two chunks leaves the run partly reverted, with ctx's
// error; the next call goes on. Check plans only. A running run and a run
// with nothing are refused.
func TestRevertRunStopAndRefusals(t *testing.T) {
	ctx := context.Background()
	p := pricesProject(t)
	old := revertChunk
	revertChunk = 10
	defer func() { revertChunk = old }()
	run := id.SourceOf("run", "RSTOP")
	if _, err := p.Insert(ctx, limit.Background, run, "prices", upsertRows(35, 0, 0, 0), ConflictFail); err != nil {
		t.Fatal(err)
	}
	res, err := p.RevertRun(ctx, "RSTOP", UndoOptions{Check: true})
	if err != nil || res.Plan.Entries != 35 || len(res.Written) != 0 || one[int](t, p.DB, `SELECT count(*) FROM prices`) != 35 {
		t.Fatalf("check: %+v, %v", res, err)
	}
	cctx, cancel := context.WithCancel(ctx)
	revertHook = func(c int) {
		if c == 0 {
			cancel()
		}
	}
	res, err = p.RevertRun(cctx, "RSTOP", UndoOptions{})
	revertHook = nil
	if !errors.Is(err, context.Canceled) || len(res.Written) != 1 || one[int](t, p.DB, `SELECT count(*) FROM prices`) != 25 {
		t.Fatalf("stopped: %v, %+v, %d rows", err, res, one[int](t, p.DB, `SELECT count(*) FROM prices`))
	}
	if res.Plan.Entries != 35 {
		t.Errorf("plan %+v", res.Plan)
	}
	if res, err := p.RevertRun(ctx, "RSTOP", UndoOptions{}); err != nil || len(res.Written) != 3 || one[int](t, p.DB, `SELECT count(*) FROM prices`) != 0 {
		t.Fatalf("the rest: %v, %+v", err, res)
	}
	if _, err := p.RevertRun(ctx, "RSTOP", UndoOptions{}); !errors.Is(err, ErrNothingToUndo) {
		t.Errorf("again: %v", err)
	}

	// A run still running is refused.
	if err := p.StartRun(ctx, Run{ID: "RLIVE", Pipeline: "x", Revision: 1, Trigger: "manual", StartedBy: id.SourceUser, Status: RunRunning, QueuedAt: time.Now(), StartedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Insert(ctx, limit.Background, id.SourceOf("run", "RLIVE"), "prices", upsertRows(2, 0, 0, 900), ConflictFail); err != nil {
		t.Fatal(err)
	}
	if _, err := p.RevertRun(ctx, "RLIVE", UndoOptions{}); !errors.Is(err, ErrRunRunning) {
		t.Errorf("running: %v", err)
	}
	if err := p.FinishRun(ctx, "RLIVE", RunEnd{Status: RunSuccess, FinishedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.RevertRun(ctx, "RLIVE", UndoOptions{}); err != nil {
		t.Errorf("ended: %v", err)
	}
}

// undoRowEntries counts the row entries of the undo entries by kind.
func undoRowEntries(t *testing.T, p *ProjectDB) map[string]int {
	t.Helper()
	rows, err := Query(context.Background(), p.DB, `SELECT r.kind, count(*) FROM _jenab_change_rows r JOIN _jenab_changes c ON c.id = r.change_id
		WHERE c.source LIKE 'undo:%' GROUP BY r.kind`, nil, func(r *sql.Rows) ([2]any, error) {
		var k string
		var n int
		err := r.Scan(&k, &n)
		return [2]any{k, n}, err
	})
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]int{}
	for _, r := range rows {
		out[r[0].(string)] = r[1].(int)
	}
	return out
}

// A chunked revert writes entries for the items it reverts only: one
// change of 10,000 rows reverted in chunks of 500 gives 10,000 row
// entries, not one per item left in each chunk (the review's 190,000), and
// the state after a stop counts right.
func TestRevertRunEntriesLinear(t *testing.T) {
	ctx := context.Background()
	p := pricesProject(t)
	old := revertChunk
	revertChunk = 500
	defer func() { revertChunk = old }()
	const n = 10_000
	if _, err := p.Insert(ctx, limit.Background, id.SourceOf("run", "RLIN"), "prices", upsertRows(n, 0, 0, 0), ConflictFail); err != nil {
		t.Fatal(err)
	}
	if c := one[int](t, p.DB, `SELECT count(*) FROM _jenab_changes WHERE source = 'run:RLIN'`); c != 1 {
		t.Fatalf("%d changes, want one", c)
	}
	cctx, cancel := context.WithCancel(ctx)
	revertHook = func(c int) {
		if c == 3 {
			cancel()
		}
	}
	_, err := p.RevertRun(cctx, "RLIN", UndoOptions{})
	revertHook = nil
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	st, err := p.RevertRunState(ctx, "RLIN")
	if err != nil || st.Undo.Entries != n-2_000 || st.Redo.Entries != 2_000 || st.Undo.Rows[0].Rows != n-2_000 {
		t.Fatalf("after 4 chunks: undo %+v, redo %+v, %v", st.Undo, st.Redo, err)
	}
	if got := undoRowEntries(t, p); got[rowDeleted] != 2_000 || len(got) != 1 {
		t.Errorf("after 4 chunks: %v", got)
	}
	if res, err := p.RevertRun(ctx, "RLIN", UndoOptions{}); err != nil || len(res.Written) != 16 {
		t.Fatalf("the rest: %v, %d entries", err, len(res.Written))
	}
	got := undoRowEntries(t, p)
	if got[rowDeleted] != n || len(got) != 1 || one[int](t, p.DB, `SELECT count(*) FROM prices`) != 0 {
		t.Errorf("after the revert: %v", got)
	}
	if res, err := p.RevertRun(ctx, "RLIN", UndoOptions{Redo: true}); err != nil {
		t.Fatalf("redo: %v, %+v", err, res.Conflicts)
	}
	got = undoRowEntries(t, p)
	if got[rowDeleted] != n || got[rowInserted] != n || len(got) != 2 || one[int](t, p.DB, `SELECT count(*) FROM prices`) != n {
		t.Errorf("after the redo: %v", got)
	}
	st, _ = p.RevertRunState(ctx, "RLIN")
	if st.Undo.Entries != n || st.Redo.Entries != 0 || st.Last == nil || !st.Last.Redo {
		t.Errorf("state after the redo: undo %+v, redo %+v, last %+v", st.Undo, st.Redo, st.Last)
	}
	// Undo (one transaction) keeps its cap for a run, and points to Revert
	// run.
	oldMax := maxUndoEntries
	maxUndoEntries = 1_000
	defer func() { maxUndoEntries = oldMax }()
	_, err = p.Undo(ctx, runSources("RLIN"), UndoOptions{})
	if !errors.Is(err, ErrUndoTooBig) || !strings.Contains(err.Error(), "this run changed 10000 rows") || !strings.Contains(err.Error(), "Revert run") {
		t.Errorf("undo of a large run: %v", err)
	}
}

// A partly reverted run meets the user's own turns: undoing a later turn
// works, and the revert then goes on; a row the user edits before the
// revert goes on stops it; a column added since doesn't, a dropped table
// does, and skipping it reverts the rest.
func TestRevertRunMeetsLaterChanges(t *testing.T) {
	ctx := context.Background()
	p := pricesProject(t)
	mustExec(t, p.DB, `CREATE TABLE notes (id INTEGER PRIMARY KEY, body TEXT)`)
	old := revertChunk
	revertChunk = 10
	defer func() { revertChunk = old }()
	run := id.SourceOf("run", "RMIX")
	if _, err := p.Insert(ctx, limit.Background, run, "prices", upsertRows(40, 0, 0, 0), ConflictFail); err != nil {
		t.Fatal(err)
	}
	var notes []Row
	for i := 1; i <= 5; i++ {
		notes = append(notes, Row{"id": int64(i), "body": fmt.Sprint("n", i)})
	}
	if _, err := p.Insert(ctx, limit.Background, run, "notes", notes, ConflictFail); err != nil {
		t.Fatal(err)
	}
	stopAfter := func(chunk int) {
		t.Helper()
		cctx, cancel := context.WithCancel(ctx)
		revertHook = func(c int) {
			if c == chunk {
				cancel()
			}
		}
		defer func() { revertHook = nil }()
		if _, err := p.RevertRun(cctx, "RMIX", UndoOptions{}); !errors.Is(err, context.Canceled) {
			t.Fatalf("the partial revert: %v", err)
		}
	}
	// The newest items go first: the notes, then prices from the end.
	stopAfter(0)
	if one[int](t, p.DB, `SELECT count(*) FROM notes`) != 0 || one[int](t, p.DB, `SELECT count(*) FROM prices`) != 35 {
		t.Fatalf("after one chunk: %d notes, %d prices", one[int](t, p.DB, `SELECT count(*) FROM notes`), one[int](t, p.DB, `SELECT count(*) FROM prices`))
	}
	// A later turn edits a row the revert hasn't reached, and is undone.
	edit := func(turn string) {
		t.Helper()
		if _, err := p.Update(ctx, limit.Interactive, msg(turn), UpdateReq{Table: "prices", Set: Row{"note": "mine"}, Keys: []Row{{"coin": "C0", "date": "d000000"}}}); err != nil {
			t.Fatal(err)
		}
	}
	edit("01TURN")
	if _, err := p.Undo(ctx, []id.Source{msg("01TURN")}, UndoOptions{}); err != nil {
		t.Fatalf("undo of the later turn: %v", err)
	}
	// The undone turn doesn't stand in the way: the next chunk goes.
	stopAfter(0)
	if one[int](t, p.DB, `SELECT count(*) FROM prices`) != 25 {
		t.Fatalf("after two chunks: %d prices", one[int](t, p.DB, `SELECT count(*) FROM prices`))
	}
	// An edit the user keeps does, before anything is written.
	edit("02TURN")
	before := undoRowEntries(t, p)
	res, err := p.RevertRun(ctx, "RMIX", UndoOptions{})
	mine := UndoItem{Table: "prices", Key: `["C0","d000000"]`}
	if !errors.Is(err, ErrUndoConflict) || len(res.Conflicts) != 1 || res.Conflicts[0].Item != mine || res.Conflicts[0].Source != msg("02TURN") {
		t.Fatalf("the edit since: %v, %+v", err, res.Conflicts)
	}
	if fmt.Sprint(undoRowEntries(t, p)) != fmt.Sprint(before) {
		t.Error("the conflict wrote")
	}
	// A row the user deleted since is a conflict too.
	if _, err := p.Delete(ctx, limit.Interactive, msg("03TURN"), "prices", []Row{{"coin": "C1", "date": "d000000"}}); err != nil {
		t.Fatal(err)
	}
	gone := UndoItem{Table: "prices", Key: `["C1","d000000"]`}
	res, err = p.RevertRun(ctx, "RMIX", UndoOptions{Skip: []UndoItem{mine}})
	if !errors.Is(err, ErrUndoConflict) || len(res.Conflicts) != 1 || res.Conflicts[0].Item != gone || res.Conflicts[0].Source != msg("03TURN") {
		t.Fatalf("the row deleted since: %v, %+v", err, res.Conflicts)
	}
	// A column added since doesn't stop it.
	migrateOK(t, p, `[{"op": "add_column", "table": "prices", "column": {"name": "extra", "type": "TEXT"}, "value": "NULL"}]`, MigrateOptions{})
	stopAfter2 := func() {
		t.Helper()
		cctx, cancel := context.WithCancel(ctx)
		revertHook = func(c int) {
			if c == 0 {
				cancel()
			}
		}
		defer func() { revertHook = nil }()
		if _, err := p.RevertRun(cctx, "RMIX", UndoOptions{Skip: []UndoItem{mine, gone}}); !errors.Is(err, context.Canceled) {
			t.Fatalf("after the new column: %v", err)
		}
	}
	stopAfter2()
	if one[int](t, p.DB, `SELECT count(*) FROM prices`) != 14 { // 25 less 10, the deleted row was gone already
		t.Fatalf("after the new column: %d prices", one[int](t, p.DB, `SELECT count(*) FROM prices`))
	}
	// A dropped table stops it as a whole; skipped, the rest is reverted.
	mustExec(t, p.DB, `CREATE TABLE other (id INTEGER PRIMARY KEY)`)
	if _, err := p.Insert(ctx, limit.Background, id.SourceOf("run", "RMIX2"), "other", []Row{{"id": int64(1)}}, ConflictFail); err != nil {
		t.Fatal(err)
	}
	migrateOK(t, p, `[{"op": "drop_table", "table": "prices"}]`, MigrateOptions{Approved: true})
	res, err = p.RevertRun(ctx, "RMIX", UndoOptions{Skip: []UndoItem{mine, gone}})
	if !errors.Is(err, ErrUndoConflict) || len(res.Conflicts) == 0 || res.Conflicts[0].Reason != ConflictSchema {
		t.Fatalf("the dropped table: %v, %+v", err, res.Conflicts)
	}
	if _, err := p.RevertRun(ctx, "RMIX", UndoOptions{Skip: []UndoItem{{Table: "prices"}}}); err != nil && !errors.Is(err, ErrNothingToUndo) {
		t.Fatalf("with the table skipped: %v", err)
	}
	if _, err := p.RevertRun(ctx, "RMIX", UndoOptions{Redo: true, Skip: []UndoItem{{Table: "prices"}}}); err != nil {
		t.Fatalf("the redo of the notes: %v", err)
	}
	if one[int](t, p.DB, `SELECT count(*) FROM notes`) != 5 {
		t.Error("the redo didn't put the notes back")
	}
}

// Runs that ended interrupted or partial can be reverted: P4-03 marks a
// run the app stopped during as interrupted at every open, so no run is
// left running after a crash.
func TestRevertRunEndedRuns(t *testing.T) {
	ctx := context.Background()
	p := pricesProject(t)
	now := time.Now()
	for i, st := range []RunStatus{RunInterrupted, RunPartial} {
		r := id.Run(fmt.Sprint("RE", i))
		if err := p.StartRun(ctx, Run{ID: r, Pipeline: "x", Revision: 1, Trigger: "manual", StartedBy: id.SourceUser, Status: RunRunning, QueuedAt: now, StartedAt: now}); err != nil {
			t.Fatal(err)
		}
		if _, err := p.Insert(ctx, limit.Background, id.SourceOf("run", string(r)), "prices", upsertRows(3, 0, 0, 100*i), ConflictFail); err != nil {
			t.Fatal(err)
		}
		if st == RunInterrupted {
			if n, err := p.InterruptRuns(ctx); err != nil || n != 1 {
				t.Fatalf("interrupt: %d, %v", n, err)
			}
		} else if err := p.FinishRun(ctx, r, RunEnd{Status: st, FinishedAt: now}); err != nil {
			t.Fatal(err)
		}
		if res, err := p.RevertRun(ctx, r, UndoOptions{}); err != nil || res.Plan.Entries != 3 {
			t.Errorf("%s: %v, %+v", st, err, res.Plan)
		}
	}
	if one[int](t, p.DB, `SELECT count(*) FROM prices`) != 0 {
		t.Error("rows left")
	}
}

// A 100,000-row run: the writer's time per chunk stays bounded by the
// chunk, not the run, and so does the memory. Run with
// JENAB_REVERT_BIG=1 (about a minute); the numbers go in the report.
func TestRevertRun100k(t *testing.T) {
	if os.Getenv("JENAB_REVERT_BIG") != "1" {
		t.Skip("set JENAB_REVERT_BIG=1")
	}
	ctx := context.Background()
	p := pricesProject(t)
	const n = 100_000
	for i := 0; i < n; i += 20_000 { // five changes of 20,000 rows
		if _, err := p.Insert(ctx, limit.Background, id.SourceOf("run", "R100K"), "prices", upsertRows(20_000, 0, 0, i/50), ConflictFail); err != nil {
			t.Fatal(err)
		}
	}
	var ms runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&ms)
	base := ms.HeapAlloc
	var peak uint64
	stopSample := make(chan struct{})
	sampled := make(chan struct{})
	go func() {
		defer close(sampled)
		var m runtime.MemStats
		for {
			select {
			case <-stopSample:
				return
			case <-time.After(20 * time.Millisecond):
				runtime.ReadMemStats(&m)
				peak = max(peak, m.HeapAlloc)
			}
		}
	}()
	var times []time.Duration
	last := time.Now()
	start := last
	revertHook = func(int) {
		times = append(times, time.Since(last))
		last = time.Now()
	}
	defer func() { revertHook = nil }()
	res, err := p.RevertRun(ctx, "R100K", UndoOptions{})
	close(stopSample)
	<-sampled
	if err != nil {
		t.Fatal(err)
	}
	total := time.Since(start)
	plan := times[0] // includes the read-only plan and check
	var each []string
	for _, d := range times {
		each = append(each, d.Round(time.Millisecond).String())
	}
	t.Logf("each chunk, in order: %s", strings.Join(each, " "))
	slices.Sort(times[1:])
	t.Logf("100,000 rows, %d chunks in %v: first chunk with the plan %v; chunks min %v, median %v, max %v; heap peak %d MiB above %d MiB",
		len(res.Written), total.Round(time.Millisecond), plan.Round(time.Millisecond), times[1].Round(time.Millisecond),
		times[len(times)/2].Round(time.Millisecond), times[len(times)-1].Round(time.Millisecond), (peak-base)>>20, base>>20)
	if one[int](t, p.DB, `SELECT count(*) FROM prices`) != 0 {
		t.Error("rows left")
	}
	if got := undoRowEntries(t, p); got[rowDeleted] != n || len(got) != 1 {
		t.Errorf("entries %v", got)
	}
}

// A run of 20,000 one-row changes, as a for_each of db.insert makes: each
// chunk reads only its own items' chains, so its writer time stays about
// flat across the chunks. Run with JENAB_REVERT_BIG=1; the numbers go in
// the report.
func TestRevertRunManyChanges(t *testing.T) {
	if os.Getenv("JENAB_REVERT_BIG") != "1" {
		t.Skip("set JENAB_REVERT_BIG=1")
	}
	ctx := context.Background()
	p := pricesProject(t)
	const n = 20_000
	src := id.SourceOf("run", "RMANY")
	start := time.Now()
	for i := range n {
		if _, err := p.Insert(ctx, limit.Background, src, "prices", []Row{{"coin": "C", "date": fmt.Sprintf("d%06d", i), "price": float64(i)}}, ConflictFail); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("%d one-row changes written in %v", n, time.Since(start).Round(time.Millisecond))
	old := revertChunk
	revertChunk = 1_000
	defer func() { revertChunk = old }()
	var times []time.Duration
	last := time.Now()
	start = last
	revertHook = func(int) {
		times = append(times, time.Since(last))
		last = time.Now()
	}
	defer func() { revertHook = nil }()
	if _, err := p.RevertRun(ctx, "RMANY", UndoOptions{}); err != nil {
		t.Fatal(err)
	}
	var each []string
	for _, d := range times {
		each = append(each, d.Round(time.Millisecond).String())
	}
	t.Logf("%d chunks of 1,000 one-row changes in %v; each, in order (the first with the plan): %s", len(times), time.Since(start).Round(time.Millisecond), strings.Join(each, " "))
	if one[int](t, p.DB, `SELECT count(*) FROM prices`) != 0 {
		t.Error("rows left")
	}
}

// A run of one-row changes (a for_each of db.insert) is reverted in
// batches that span changes; each row's entry still goes under the undo
// of its own change, so a stop, the rest, and the redo all count right.
func TestRevertRunOneRowChanges(t *testing.T) {
	ctx := context.Background()
	p := pricesProject(t)
	old := revertChunk
	revertChunk = 50
	defer func() { revertChunk = old }()
	dump := func() string {
		return one[string](t, p.DB, `SELECT coalesce(group_concat(coin || '|' || date || '|' || price || '|' || coalesce(note, ''), ';'), '') FROM (SELECT * FROM prices ORDER BY coin, date)`)
	}
	// 100 rows from before the run; a turn's row the run never touches.
	for i := range 100 {
		if _, err := p.Insert(ctx, limit.Background, id.SourceOf("turn", "T0"), "prices", []Row{{"coin": "A", "date": fmt.Sprintf("d%03d", i), "price": float64(i)}}, ConflictFail); err != nil {
			t.Fatal(err)
		}
	}
	before := dump()
	src := id.SourceOf("run", "RONE")
	for i := range 300 { // 300 one-row inserts
		if _, err := p.Insert(ctx, limit.Background, src, "prices", []Row{{"coin": "B", "date": fmt.Sprintf("d%03d", i), "price": float64(i)}}, ConflictFail); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 100 { // 100 one-row updates of the rows from before
		if _, err := p.Insert(ctx, limit.Background, src, "prices", []Row{{"coin": "A", "date": fmt.Sprintf("d%03d", i), "price": float64(1000 + i)}}, ConflictUpsert); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 20 { // a second change to rows the run inserted
		if _, err := p.Insert(ctx, limit.Background, src, "prices", []Row{{"coin": "B", "date": fmt.Sprintf("d%03d", i), "note": "again"}}, ConflictUpsert); err != nil {
			t.Fatal(err)
		}
	}
	after := dump()
	cctx, cancel := context.WithCancel(ctx)
	revertHook = func(c int) {
		if c == 2 {
			cancel()
		}
	}
	_, err := p.RevertRun(cctx, "RONE", UndoOptions{})
	revertHook = nil
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := p.RevertRun(ctx, "RONE", UndoOptions{}); err != nil {
		t.Fatal(err)
	}
	if got := dump(); got != before {
		t.Fatalf("after the revert the table isn't as before the run:\n%s\nwant\n%s", got, before)
	}
	// Each undo entry holds the row of its own change only.
	if n := one[int](t, p.DB, `SELECT count(*) FROM _jenab_changes u JOIN _jenab_change_rows r ON r.change_id = u.id
		WHERE u.source LIKE 'undo:%' AND NOT EXISTS (SELECT 1 FROM _jenab_change_rows o
			WHERE o.change_id = substr(u.source, 6) AND o.table_name = r.table_name AND o.row_key = r.row_key)`); n != 0 {
		t.Errorf("%d undo row entries under a change that didn't touch their row", n)
	}
	if n := one[int](t, p.DB, `SELECT count(*) FROM _jenab_change_rows r JOIN _jenab_changes u ON u.id = r.change_id WHERE u.source LIKE 'undo:%'`); n != 420 {
		t.Errorf("%d undo row entries, want 420", n)
	}
	if res, err := p.RevertRun(ctx, "RONE", UndoOptions{Redo: true}); err != nil {
		t.Fatalf("redo: %v, %+v", err, res.Conflicts)
	}
	if got := dump(); got != after {
		t.Errorf("after the redo the table isn't as after the run")
	}
}

// measureRevert reverts run and returns each chunk's time (the first with
// the plan) and the heap's peak above its start, sampled every 20 ms.
func measureRevert(t *testing.T, p *ProjectDB, run id.Run) ([]time.Duration, uint64) {
	t.Helper()
	var ms runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&ms)
	base := ms.HeapAlloc
	var peak uint64
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		var m runtime.MemStats
		for {
			select {
			case <-stop:
				return
			case <-time.After(20 * time.Millisecond):
				runtime.ReadMemStats(&m)
				peak = max(peak, m.HeapAlloc)
			}
		}
	}()
	var times []time.Duration
	last := time.Now()
	revertHook = func(int) {
		times = append(times, time.Since(last))
		last = time.Now()
	}
	defer func() { revertHook = nil }()
	_, err := p.RevertRun(context.Background(), run, UndoOptions{})
	close(stop)
	<-done
	if err != nil {
		t.Fatal(err)
	}
	if peak < base {
		peak = base
	}
	return times, peak - base
}

// Rows with a long history of other changes (hot keys): a chunk reads
// only the entries of its items' own chains, so neither its time nor its
// memory grows with the history. JENAB_REVERT_HOT is keys x changes of
// history per key, 100x400 by default; the history is written straight
// into the change log, before the run. Run with JENAB_REVERT_BIG=1.
func TestRevertRunHotKeys(t *testing.T) {
	if os.Getenv("JENAB_REVERT_BIG") != "1" {
		t.Skip("set JENAB_REVERT_BIG=1")
	}
	keys, hist := 100, 400
	if v := os.Getenv("JENAB_REVERT_HOT"); v != "" {
		if _, err := fmt.Sscanf(v, "%dx%d", &keys, &hist); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	p := pricesProject(t)
	rows := make([]Row, keys)
	for i := range rows {
		rows[i] = Row{"coin": "H", "date": fmt.Sprintf("d%05d", i), "price": float64(i)}
	}
	if _, err := p.Insert(ctx, limit.Background, id.SourceOf("turn", "T0"), "prices", rows, ConflictFail); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	mustExec(t, p.DB, `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < ?)
		INSERT INTO _jenab_changes (id, at, source, target, op) SELECT printf('HIST%08d', i), '2026-01-01T00:00:00.000Z', 'turn:HIST', 'table:prices', 'update' FROM n`, hist)
	mustExec(t, p.DB, `INSERT INTO _jenab_change_rows (change_id, table_name, row_key, kind, before)
		SELECT c.id, r.table_name, r.row_key, 'u', NULL FROM _jenab_changes c, _jenab_change_rows r
		WHERE c.source = 'turn:HIST' AND r.change_id = (SELECT id FROM _jenab_changes WHERE source = 'turn:T0') ORDER BY c.id`)
	mustExec(t, p.DB, `PRAGMA wal_checkpoint(TRUNCATE)`) // as the app's idle checkpoint leaves it
	t.Logf("%d keys x %d changes of history: %d entries written in %v", keys, hist,
		one[int](t, p.DB, `SELECT count(*) FROM _jenab_change_rows`), time.Since(start).Round(time.Millisecond))
	// The run: one-row updates of every key, as a for_each would make.
	src := id.SourceOf("run", "RHOT")
	for i := range keys {
		if _, err := p.Insert(ctx, limit.Background, src, "prices", []Row{{"coin": "H", "date": fmt.Sprintf("d%05d", i), "price": float64(-i)}}, ConflictUpsert); err != nil {
			t.Fatal(err)
		}
	}
	old := revertChunk
	revertChunk = 50 // several chunks even for 100 keys
	defer func() { revertChunk = old }()
	times, peak := measureRevert(t, p, "RHOT")
	var each []string
	for _, d := range times {
		each = append(each, d.Round(time.Millisecond).String())
	}
	t.Logf("%d keys x %d changes of history: %d chunks of 50 in %v (each: %s); heap peak %d MiB above the start",
		keys, hist, len(times), sum(times).Round(time.Millisecond), strings.Join(each, " "), peak>>20)
	if one[float64](t, p.DB, `SELECT total(price) FROM prices`) != float64(keys*(keys-1)/2) {
		t.Error("the prices aren't back")
	}
}

func sum(ds []time.Duration) time.Duration {
	var s time.Duration
	for _, d := range ds {
		s += d
	}
	return s
}

// A change written in chunks can have another change's entries between
// its own (A, B, A). An undo batch over them logs each row under its own
// change.
func TestRevertRunInterleavedChanges(t *testing.T) {
	ctx := context.Background()
	p := pricesProject(t)
	src := id.SourceOf("run", "RINT")
	row := func(d string) Row { return Row{"coin": "I", "date": d, "price": 1.0} }
	a, err := p.Insert(ctx, limit.Background, src, "prices", []Row{row("a1"), row("a2"), row("a3")}, ConflictFail)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Insert(ctx, limit.Background, src, "prices", []Row{row("b1")}, ConflictFail); err != nil {
		t.Fatal(err)
	}
	// Move a3's entry after b1's, as a second chunk of A would be.
	mustExec(t, p.DB, `INSERT INTO _jenab_change_rows (change_id, table_name, row_key, kind, before)
		SELECT change_id, table_name, row_key, kind, before FROM _jenab_change_rows WHERE change_id = ? AND row_key LIKE '%a3%'`, string(a.Change))
	mustExec(t, p.DB, `DELETE FROM _jenab_change_rows WHERE rowid = (SELECT min(rowid) FROM _jenab_change_rows WHERE change_id = ? AND row_key LIKE '%a3%')`, string(a.Change))
	if got := one[string](t, p.DB, `SELECT group_concat(substr(row_key, -4, 2), ' ') FROM (SELECT row_key FROM _jenab_change_rows ORDER BY rowid)`); got != "a1 a2 b1 a3" {
		t.Fatalf("the log's order: %s", got)
	}
	if _, err := p.RevertRun(ctx, "RINT", UndoOptions{}); err != nil {
		t.Fatal(err)
	}
	if n := one[int](t, p.DB, `SELECT count(*) FROM _jenab_changes u JOIN _jenab_change_rows r ON r.change_id = u.id
		WHERE u.source LIKE 'undo:%' AND NOT EXISTS (SELECT 1 FROM _jenab_change_rows o
			WHERE o.change_id = substr(u.source, 6) AND o.table_name = r.table_name AND o.row_key = r.row_key)`); n != 0 {
		t.Errorf("%d undo row entries under a change that didn't touch their row", n)
	}
	if one[int](t, p.DB, `SELECT count(*) FROM prices`) != 0 {
		t.Error("rows left")
	}
	if _, err := p.RevertRun(ctx, "RINT", UndoOptions{Redo: true}); err != nil {
		t.Fatal(err)
	}
	if one[int](t, p.DB, `SELECT count(*) FROM prices`) != 4 {
		t.Error("the redo didn't put the rows back")
	}
}

// Many conflicts are listed up to the cap and counted past it, for Undo
// and Revert run alike.
func TestUndoConflictsCapped(t *testing.T) {
	ctx := context.Background()
	p := pricesProject(t)
	old := maxUndoConflicts
	maxUndoConflicts = 5
	defer func() { maxUndoConflicts = old }()
	if _, err := p.Insert(ctx, limit.Background, id.SourceOf("run", "RCAP"), "prices", upsertRows(20, 0, 0, 0), ConflictFail); err != nil {
		t.Fatal(err)
	}
	// The user changes every row since.
	if _, err := p.UpdateWhere(ctx, limit.Interactive, id.SourceOf("turn", "TU"), UpdateWhereReq{Table: "prices", Set: Row{"note": "mine"}, Where: "1"}); err != nil {
		t.Fatal(err)
	}
	check := func(what string, res UndoResult, err error) {
		t.Helper()
		if !errors.Is(err, ErrUndoConflict) || len(res.Conflicts) != 5 || res.MoreConflicts != 15 ||
			!strings.Contains(err.Error(), "20 conflicts, the first 5 listed and 15 more") {
			t.Errorf("%s: %d listed, %d more, %v", what, len(res.Conflicts), res.MoreConflicts, err)
		}
	}
	res, err := p.RevertRun(ctx, "RCAP", UndoOptions{})
	check("revert run", res, err)
	res, err = p.Undo(ctx, runSources("RCAP"), UndoOptions{})
	check("undo", res, err)
}
