# P4-04 — Database, transform, bucket and app steps, and Revert run
**Type:** Feature
**Status:** Done
**Gate:** 4 (Phase 4)
**Needs:** P4-03
**Requirements:** R-50, R-35

## Goal
The steps that need no network and no LLM, and undoing one run's changes (SPEC 6.5, 6.6, 2.6).

## Scope
- **Transform:** `json.extract` (JSONPath), `transform.map` and `transform.filter`, with per-item expressions evaluated for each item (6.4).
- **Database:**
  - `db.query`, read-only through the query workers.
  - `db.update` with a non-empty `where`.
  - `db.insert` and `db.insert_many`: `on_conflict` is `error`, `skip` or `update`, the same values and rules as the `insert` tool (decided 2026-12-19). They match on the table's match columns when it has them, through TASK-088's `InsertMatched`, else on `conflict_key`. Outputs: `inserted`, `updated`, `skipped`, and `duplicates`, the possible duplicates, which the run log shows (6.5).
  - Chunks of 500 rows, one transaction each, so a retried step is safe with `skip` or `update` (6.6).
  - `_run_id` and `_fetched_at` filled when the table has them; `update` updates them (6.6).
- **Bucket:** `bucket.put` and `bucket.list`. Pipelines can't delete objects (6.5).
- **App:** `app.notify` stores the entry in `_jenab_notifications`. The desktop notification comes with P4-11, behind a seam.
- **Revert run (2.6):** undo one run's changes with the code Undo turn uses, keyed by `run:<id>`. It stops on conflicts and can be redone. P2-03 noted that runs need a chunked, resumable form, since the cap refuses more than 20,000 rows; build it here. The button comes with P4-12.

## Done when
- Each step has tests for its inputs, outputs and errors.
- `db.insert_many` with 5,000 rows on a table with match columns: a re-run with titles worded differently skips them, and an `update` run changes only the columns given. A table without match columns uses `conflict_key`.
- A 5,000-row upsert with change log stays under 1 s (2.6), measured and written in the report.
- Revert run undoes a 30,000-row run in chunks, resumes after the app stops halfway, and stops on a row the user has changed since.

## Result
Done on 2026-12-20. Report: [P4-04-report](reports/P4-04-report.md).

- **Steps:** `json.extract` (JSONPath without filters), `transform.map`, `transform.filter`, `db.query`, `db.insert`, `db.insert_many`, `db.update`, `bucket.put`, `bucket.list` and `app.notify`, registered with `pipeline.RegisterDataSteps`.
- **Writes:** 500-row chunks, each its own transaction and change entry with `run:<id>`. A retry resumes after rows already written; `_run_id` and `_fetched_at` always take the run's values, on insert and update. `db.update` stops between chunks.
- **Revert run:** chunks of 5,000 row entries whose undo entries name only the rows they flip. The plan and conflict check run in a read transaction, chunk by chunk. A stopped revert finishes on the next try, and redo works. 100,000 rows in about 4 s and 58 MiB; 20,000 one-row changes in 2.9 s, with chunks of about 0.1 s.
- **Notifications:** `_jenab_notifications` (format step 11), deduplicated per run, step and item. The desktop notification comes with P4-11 (`DataSteps.Notify`).
- **Review:** three rounds plus a focused check of the undo batching. The first had 2 High points (Revert run wrote skip entries that grew with the square of the run, and reloaded the whole run per chunk), 5 Medium and 8 Low. The second found chunk time growing with the number of changes, a retry after a timeout starting over, and 6 Low points. The third found a chunk loading its rows' whole history (500 keys with 10,000 changes each: 45 s plan, 3–17 s chunks, now 3.4 s and about 0.5 s with a 2 MiB peak) and an unbounded conflict list, now capped at 100 with 'and N more' in the chat, forms and MCP texts. All are fixed. Two crash tests that failed under load were made robust.
- **Open:** the insert resume point lives in memory and matches rows by value; a revert's time still grows with each row's own history (an index on table and row key would remove it, decided against for its cost on every write); a dev database migrated at the first review's commit lacks the notifications `dedupe` column.
