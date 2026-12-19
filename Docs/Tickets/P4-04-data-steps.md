# P4-04 — Database, transform, bucket and app steps, and Revert run
**Type:** Feature
**Status:** Open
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
