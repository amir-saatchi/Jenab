# TASK-088 — Match columns: no duplicate items on re-runs
**Type:** Task
**Status:** Open
**Gate:** 3
**Needs:** TASK-086

## Goal
TASK-086's real run keyed the user's PhD tracker on made-up links, so a re-run that words a title differently adds the item again. A rule in the prompt helps, but models follow it unevenly, and the agent can build a key wrongly. The user asked for a general fix (2026-12-11).

So Jenab itself recognises an item: a table names its match columns, Jenab builds and keeps a folded match key, and `insert` can skip or update a row that is already there. SPEC 2.2 and 8.1 have the rules. It serves Jenab's own agent, other apps over MCP, forms, and pipelines later (Phase 4).

## Scope
1. **Match columns** (SPEC 2.2): `match_on`, a list of the table's columns.
   - Fold each value as 2.2 says, in one Go function with its own tests: NFKC, case folding, combining marks removed, ي and ى to ی, ك to ک, tatweel and the zero-width non-joiner removed, Persian and Arabic digits to ASCII, runs of spaces and punctuation to one space, trimmed. A NULL or empty value folds to empty; say in the report how a key with an empty part matches.
   - Keep the keys in an internal table with a unique index per table, written in the same transaction as the rows. Agent SQL, views and table exports must not see them; check the guard refuses the table by name as it does other `_jenab_` tables.
   - Keep them current on every write path: `insert`, forms and row actions, updates, undo and redo, migrations that rename or drop a match column or the table, imports. Find each path in the code and list them in the report.
2. **Setting them:**
   - `create_table` (agent schema path and MCP) takes `match_on`.
   - A migration step sets, changes or removes them on an existing table, for the schema agent. With existing duplicates it is refused, listing each group of rows with one key, so they can be merged first.
   - Over MCP, changing an existing table stays out of scope (SPEC 8.12): only `create_table` takes it.
3. **`insert` gains `on_conflict`:** `error` (the default, as now), `skip` or `update`, against the match key, else the unique columns, else the primary key.
   - `update` changes only the columns given, as `db.insert`'s `upsert` does (SPEC 6.5).
   - The result counts rows added, already there and updated, and the change holds only what was written, so *Undo* reverts exactly that.
   - **Possible duplicates:** the result also lists existing rows that share every match column but one, where the remaining folded values are close (one contains the other, or their word sets overlap by at least 80 %). It writes nothing for those; the model decides. Keep the check cheap, and say what it costs on a 10,000-row table.
4. **Tool descriptions**, the same for every model: `create_table` says to name match columns for items that come back on re-runs, from what identifies an item (title, organisation, date), not from links that may be missing or change; `insert` explains `on_conflict` and the possible-duplicates list. The schema agent's prompt gets the same rule.
5. **The PhD scenario:** the table matches on `title` and `institution` instead of the hand-folded `key` column, and the re-run uses `on_conflict: skip`. Keep `listing-2.html`'s changed case, spacing and link, and add a synthetic item whose title is Persian and spelled with the other letter variants on the second page. The re-run must still add only the new item.
6. **The user's real project:** don't touch it. Write in the report the steps the user can take in a Jenab chat to give `opportunities` match columns, and check those steps on a scratch copy built the same way (made-up `#` links, `link` unique).
7. **Tests:** the fold function (Latin accents, case, punctuation, Persian and Arabic variants, digits, ZWNJ); keys kept through insert, update, undo, redo and a column rename; the migration step refusing duplicates with their groups; each `on_conflict` mode with the counts and the undo; the possible-duplicates rule; the guard refusing the key table; the PhD scenario.

## Rules
As TASK-086: only scratch data folders, no model requests without asking, no live third-party pages in tests, no edits to `Docs/`, and the repo is public.

## Done when
- A table with match columns stores each item once across re-runs, through the agent's `insert`, MCP and forms, and the PhD scenario passes with the Persian item.
- The tests above pass.
- A report at the branch root, `TASK-088-report.md`.
