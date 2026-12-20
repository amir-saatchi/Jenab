package store

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"slices"

	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/limit"
)

// Revert run (SPEC 2.6): Undo for the changes of one pipeline run, whose
// source is run:<id>. A run can write far more rows than one undo may
// revert (MaxUndoEntries), so it goes in chunks, each one an undo of part
// of the run's items in its own transaction, with the code Undo turn uses.
// A chunk's undo entries are partial (opUndoPart): they flip only the
// items the chunk reverts and say nothing of the others, so between two
// chunks, and after a crash or a stop, the run is partly reverted, by the
// items' own states: RevertRun again reverts the rest, and a redo puts
// back what was reverted. No other state is kept, and a chunk writes
// entries for its own items only.

// RevertChunk is about the most row entries one chunk of RevertRun
// reverts: a few tenths of a second of the writer (SPEC 2.6's figures).
const RevertChunk = 5_000

var revertChunk = RevertChunk // tests lower it

// ErrRunRunning is a Revert run of a run that is still running: its
// writes aren't all in yet.
var ErrRunRunning = errors.New("store: the run is still running")

// revertHook, when set, runs after each chunk that committed, with the
// chunk's number from 0 (tests stop the app there).
var revertHook func(chunk int)

func runSources(run id.Run) []id.Source { return []id.Source{id.SourceOf("run", string(run))} }

// RevertRunState is UndoState for one run, without the size cap, which a
// chunked revert doesn't have.
func (p *ProjectDB) RevertRunState(ctx context.Context, run id.Run) (UndoState, error) {
	s, err := p.UndoState(ctx, runSources(run))
	s.Undo.TooBig, s.Redo.TooBig = false, false
	return s, err
}

// revertPlan is a Revert run planned in a read transaction: the whole
// revert's plan, the items left as they are (o.Skip, widened), and the
// items in chunks.
type revertPlan struct {
	plan    UndoPlan
	skipped []UndoItem
	chunks  [][]UndoItem
	bases   map[UndoItem][]id.Change // the run's chains each item is in, by their bases
	bare    map[id.Change]bool
}

// RevertRun reverts what run changed (SPEC 2.6), or with o.Redo puts back
// what an earlier Revert run reverted, in chunks of about RevertChunk row
// entries, each one interactive write request in its own transaction.
//
//   - First, in a read transaction, it plans the whole revert and looks for
//     later changes that touched its items and migrations of its tables
//     (Undo's conflict check), a batch of items at a time. If there are
//     any, nothing is written and the result lists them with
//     ErrUndoConflict; o.Skip leaves them out on the next call. o.Check
//     stops after this, with the plan and conflicts.
//   - Then each chunk reverts its items as Undo does, with all of Undo's
//     checks, reading only its own items' row entries. A conflict that
//     only the revert itself finds (a constraint, a foreign-key action
//     reaching outside the chunk), or a change made between the check and
//     the chunk, stops it there: the chunks before stay, the run is partly
//     reverted, and the result lists the conflicts.
//   - A stop (ctx) between two chunks leaves the run partly reverted, with
//     ctx's error. So does a crash. Calling RevertRun again goes on.
//
// The result's Plan is the whole revert's; Reverted and Written gather
// every chunk's. A run still running is refused with ErrRunRunning; one
// that ended any other way, interrupted or partial included, can be
// reverted.
func (p *ProjectDB) RevertRun(ctx context.Context, run id.Run, o UndoOptions) (UndoResult, error) {
	b := bySources(runSources(run))
	var total UndoResult
	rp, err := readTx(ctx, p.DB, func(tx *sql.Tx) (revertPlan, error) {
		total = UndoResult{}
		return planRevert(tx, run, b, o, &total)
	})
	if err != nil || o.Check {
		return total, err
	}
	total.Plan, total.Skipped = rp.plan, rp.skipped
	co := o
	co.Skip = rp.skipped
	for i, items := range rp.chunks {
		part := &undoPart{items: items, bases: rp.bases}
		if i == 0 {
			part.bare = rp.bare
		}
		var res UndoResult
		_, err := doThen(ctx, p.DB, limit.Interactive, func(tx *sql.Tx) (struct{}, error) {
			res = UndoResult{}
			if err := checkRunEnded(tx, run); err != nil {
				return struct{}{}, err
			}
			return struct{}{}, undoChunk(tx, b, co, &res, part)
		}, func(struct{}) {
			p.configsChanged(res.Configs)
			p.linksChanged(res.Links)
			p.tablesChanged(undoTables(res))
		})
		if errors.Is(err, ErrNothingToUndo) {
			err = nil // the chunk's items were reverted since the plan
		}
		total.Reverted = append(total.Reverted, res.Reverted...)
		total.Written = append(total.Written, res.Written...)
		total.Configs = append(total.Configs, res.Configs...)
		total.Links = total.Links || res.Links
		total.Conflicts, total.MoreConflicts = res.Conflicts, res.MoreConflicts
		if err != nil {
			return total, err
		}
		if revertHook != nil {
			revertHook(i)
		}
		if i < len(rp.chunks)-1 {
			if err := ctx.Err(); err != nil {
				return total, err
			}
		}
	}
	return total, nil
}

// planRevert plans a Revert run in the read transaction tx: the items it
// reverts, from the run's row entries without their before-images, in
// chunks (chunkPlan), and the conflict check, one chunk's items at a time.
func planRevert(tx *sql.Tx, run id.Run, b undoBase, o UndoOptions, res *UndoResult) (revertPlan, error) {
	var rp revertPlan
	if err := checkRunEnded(tx, run); err != nil {
		return rp, err
	}
	chains, err := undoChains(tx, b)
	if err != nil {
		return rp, err
	}
	// Each item's chains, all of the run's and not only the ones picked,
	// so a chunk sees an item's chains as Undo would. A chunk adds levels
	// to these chains only, so they stay right across the chunks.
	rp.bases = map[UndoItem][]id.Change{}
	for _, ch := range chains {
		for _, it := range ch.items {
			rp.bases[it.item] = append(rp.bases[it.item], ch.levels[0].id)
		}
	}
	mark, err := cleanedTo(tx)
	if err != nil {
		return rp, err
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
	res.Plan.TooBig = false
	if res.Plan.Past {
		return rp, fault("%w", ErrUndoWindow)
	}
	if len(cs) == 0 {
		return rp, fault("%w", ErrNothingToUndo)
	}
	u, own, _, err := newUndoRun(tx, cs, skip)
	if err != nil {
		return rp, err
	}
	// The entries it reverts, newest first, as the chains have them: no
	// before-images, which only a chunk reads, for its own items.
	var es []undoEntry
	for _, c := range cs {
		for _, it := range c.items {
			for _, e := range it.entries {
				if e.depth == it.last && !e.mark() {
					es = append(es, undoEntry{rowid: e.rowid, change: c.levels[e.depth].id, table: it.item.Table, key: it.item.Key, kind: e.kind})
				}
			}
		}
		if len(c.items) == 0 {
			if rp.bare == nil {
				rp.bare = map[id.Change]bool{}
			}
			rp.bare[c.levels[0].id] = true
		}
	}
	slices.SortFunc(es, func(a, b undoEntry) int { return cmp.Compare(b.rowid, a.rowid) })
	if widen(skip, es, u.changes) {
		res.Plan = planOf(cs, mark, skip)
		res.Plan.TooBig = false
	}
	seen := map[UndoItem]bool{}
	for _, e := range es {
		if it := itemOf(e); skip[it] && !seen[it] {
			seen[it] = true
			rp.skipped = append(rp.skipped, it)
		}
	}
	res.Skipped = rp.skipped
	rp.chunks = chunkPlan(es, skip, u.changes, revertChunk)
	if len(rp.chunks) == 0 {
		rp.chunks = [][]UndoItem{{}} // all skipped, or only chains with no items
	}
	// The conflict check, a chunk at a time, so no query holds every item.
	byItem := map[UndoItem][]undoEntry{}
	for _, e := range es {
		byItem[itemOf(e)] = append(byItem[itemOf(e)], e)
	}
	for _, items := range rp.chunks {
		var part []undoEntry
		for _, it := range items {
			u.set[it] = true
			part = append(part, byItem[it]...)
		}
		if err := u.later(part, own); err != nil {
			return rp, err
		}
		for _, it := range items {
			delete(u.set, it)
		}
	}
	if u.nConflict > 0 {
		return rp, u.conflictErr(res)
	}
	rp.plan = res.Plan
	return rp, nil
}

// checkRunEnded refuses a run that is still running.
func checkRunEnded(tx *sql.Tx, run id.Run) error {
	var status string
	err := tx.QueryRow(`SELECT status FROM _jenab_runs WHERE id = ?`, string(run)).Scan(&status)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil // a run of a dry run's copy, or one the log no longer has
	case err != nil:
		return err
	case RunStatus(status) == RunRunning:
		return ErrRunRunning
	}
	return nil
}
