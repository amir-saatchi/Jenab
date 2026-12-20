# P4-04 report: data steps and Revert run

**Branch:** `claude/vibrant-pike-5ca42e` · **Packages:** `internal/pipeline` (new steps, JSONPath), `internal/store` (insert options, conditional update, chunked revert, notifications), `internal/bucket` (two helpers), `internal/view` (one check, one output name), `cmd/desktop` (wiring) · **New dependencies:** none

## What was built

**Steps (`internal/pipeline/steps_data.go`).** `RegisterDataSteps(cat, DataSteps{Notify})` registers ten steps in the catalog's runtime slot. `db.insert`, `db.insert_many` and `db.update` are `Writes: true`. Every write goes through `store.WithQueueHold(ctx, in.Hold)`, so the time a step waits for the writer doesn't count toward its timeout (7.5). Validation errors are `Permanent`. Errors that come from a stopped context are not.

| Step | Inputs | Outputs |
|---|---|---|
| `json.extract` | `input`, `path` | `value` |
| `transform.map` | `items`, `fields` (per item) | `items` |
| `transform.filter` | `items`, `condition` (per item) | `items` |
| `db.query` | `sql`, `params` | `rows`, `count` |
| `db.insert` | `table`, `row`, `on_conflict`, `conflict_key` | `inserted`, `updated`, `skipped`, `id` |
| `db.insert_many` | `table`, `rows`, `on_conflict`, `conflict_key` | `inserted`, `updated`, `skipped`, `duplicates`, `duplicates_truncated` |
| `db.update` | `table`, `set`, `where`, `params` | `updated` |
| `bucket.put` | `key`, `content`, `mime` | `key`, `size` |
| `bucket.list` | `prefix` | `objects` (`key`, `size`, `mime`, `updated_at`) |
| `app.notify` | `title`, `message`, `level` | none |

- **json.extract:** a JSONPath of its own (`jsonpath.go`, no dependency).
  - It supports `$`, `.name`, `['name']`, `[n]` (negative counts from the end), `*`, unions `[0,2]`, slices `[a:b]` and `..`.
  - Filters and scripts (`[?()]`, `[()]`) are refused, with a pointer to `transform.filter`. `$.items.0` is refused with "write [0] for a list's element, or ['0'] for a field named 0".
  - A definite path gives one value and fails on a miss, saying where (`$.data has 2 elements, so it has no element 5`). Any other path gives a list, `[]` when nothing matches.
  - At most 1,000,000 values. The cap is checked after each value the walk looks at, so a wildcard or `..` over a large input stops as soon as it passes the cap. The walk also checks the context every 4,096 values.
  - Text input that starts with `{` or `[` is parsed as JSON first. If that text isn't valid JSON, the step fails ("input is text that starts with {, so it was read as JSON, but it isn't JSON: …"). Decision 7 explains why.
  - Object fields are visited in name order, since a map has no other.
- **transform.map / filter:** the per-item fields are evaluated with `Template.EvalEach`. An error names its item (`item 3: …`). `condition` must give `true` or `false`.
- **db.query:**
  - Runs through `AgentQuery`, so it goes through the guard layers, the query workers and the 10 s limit, read-only.
  - Only `:name` parameters are bound. A missing one is an error that names it.
  - A list or object parameter is bound as its JSON text, for `json_each`.
  - More than 10,000 rows (or 8 MiB) fails the step with an error that says so, rather than going on with part of them. Tests can lower the cap (`dbQueryMax`).
  - A BLOB becomes text when it is UTF-8, else base64.
  - A column name that appears twice comes back named apart by SQLite (`id`, `id:1`), because the workers run the query as a subquery.
- **db.insert / db.insert_many:**
  - `on_conflict` is `error` (the default), `skip` or `update`, with the insert tool's rules (8.1).
  - A table with match columns compares on them; `conflict_key` is refused there.
  - Otherwise rows are compared on `conflict_key`, which must be the primary key or the columns of a unique index. Without one they are compared on the unique columns, then the key, as the insert tool does. With `error`, `conflict_key` isn't used.
  - Rows go in chunks of 500 through `InsertMatchedWith`, each chunk one transaction with one change entry. Between chunks the context is checked. At most 100,000 rows per step.
  - A failing row is named across the whole step (`rows[650]`), with how many rows were written before it.
  - **Retries resume.** When a failure a retry might fix stops the step after some chunks, the next try goes on after the rows already written. That includes a stop between chunks (the step's timeout, the run's, the user). The resume point is keyed by project, run, step, `for_each` item (by its place), table, rule and a hash of the rows. So a retry never writes a row twice, whatever `on_conflict` is and whether or not the table can tell rows apart. The outputs count the whole step, and the preview starts "went on after the N rows an earlier try wrote".
  - **Limits of the resume.** A `for_each` item is counted by its place, so a retry whose list came out in another order starts over. Rows are matched by value. Rows holding a value that changes from try to try (a `now()` in `with`, or an earlier step whose output changed) start again at the first row, so only `skip` or `update` keep them from going in twice. A stop that lands while a chunk is in flight also starts again at the first row, because that chunk may have committed as the stop came.
  - A row that is already there with `on_conflict: error` (or a taken unique value) fails the step for good (`Permanent`).
  - `_run_id` and `_fetched_at` (RFC 3339, UTC) are set when the table has them, on rows added and on rows an update changes. **They always win**: a row's own values for those columns are dropped, so a row read back from a table can't carry an old `_run_id` in. An update that changes nothing leaves them alone, because they are not compared. On a table without those columns, a row that gives one fails as an unknown column, as any other column would.
  - `update` sets only the columns given, never the match columns (the row keeps its spelling) or the key.
  - `db.insert` gives the row's `id` (the key; a one-column key as its value). This includes a row found by `skip`, and a row skipped because its unique value belongs to a row there, which gives that row's id. The id is `null` only when an earlier row of the same step took the value, since that row has no id to give yet.
  - `duplicates` lists the possible duplicates `InsertMatched` found: `row` (across the step), `column`, and `other_row` or `key` + `existing`, plus `taken`. At most 20 are listed per 500-row chunk. `duplicates_truncated` is true when a chunk had more, and the preview says so. These are step outputs, so the run log shows them.
- **db.update:**
  - `where` must not be empty. It is checked again at run time with the same sqlguard check validation uses (P4-02), with `params` bound the same way as db.query.
  - It runs through `store.UpdateWhere`: one change entry, chunks of 500 rows in key order, each chunk one transaction.
  - A row an earlier chunk updated is not read again, even when it still matches.
  - `_run_id` and `_fetched_at` are set on every row updated and win over `set`.
  - A stop between two chunks ends it. The rows updated stay and are counted in the error ("after 500 rows were updated").
- **bucket.put:**
  - `content` that isn't text is stored as its JSON, and `mime` defaults to `application/json`. `null` content is refused, both at validation and at run time.
  - `mime` only refines plain text into a safe text type (`bucket.RefineText`: csv, tsv, json, markdown). It never overrides what the bytes are (4.7). Validation warns about any other literal `mime` and states the rule.
  - The same bytes and the same type as the object's current version write nothing: no version, no change entry, and `updated_at` is kept. The store already added no version for the same bytes; the step now skips the write too.
  - The source is `pipeline`, and the creator is `run:<id>`.
  - No step deletes objects.
- **bucket.list:** lists every object under `prefix`, walking the folders, sorted, at most 10,000. A prefix may end in the middle of a name (`notes/a`). The cap is checked before appending, the folder queue is held under it too, and the context is checked on every page.
- **app.notify:**
  - `level` is `info` (default) or `warning`. Title and message are redacted, trimmed, and cut to 200 and 4,000 bytes.
  - The entry is stored in `_jenab_notifications`, then handed to `DataSteps.Notify`.
  - **Once per run, step, `for_each` item and text.** Its `Dedupe` key is a hash of those, with the item counted by its place in the list, so two items with the same value and text are two notifications. A retry finds the entry already stored and doesn't call `Notify` again. A run started again after a crash is a new run, so it notifies again.
  - `cmd/desktop` passes no `Notify` yet (`TODO(P4-11)`).

**Store.**
- `_jenab_notifications` (format step 11): `id`, `at`, `source`, `pipeline`, `run_id`, `level`, `title`, `message`, `read_at`, `dedupe`, with indexes on `at`, on the unread rows, and a unique one on a non-empty `dedupe`.
  - Format step 11 was changed in place in 93d7c80 to add `dedupe`. It has never been released, so no released project has the old step. **A development project opened with a build of 86a653e is at format 11 without `dedupe`**, and `app.notify` fails on it. Such a project needs to be made again.
  - `AddNotification` is general, for P4-11 as it is: source, pipeline, run, level, and `Dedupe` (optional). An entry whose `Dedupe` is already stored comes back with `Repeated`.
  - It is a background request with no change log (a log, like the run log). `Notifications(ctx, max)` reads them back.
- `InsertMatchedWith(…, InsertOptions{Key, Stamp})`:
  - `Key` is the `conflict_key`. `Stamp` is the set of columns written on every row but not compared, and it wins over the rows' values.
  - `InsertResult.Keys` also has the rows `skip` found there, and the row whose unique values a taken row has.
  - `InsertResult.PossibleCut` is set when the duplicate list hit its cap.
- `UpdateWhere(ctx, pr, src, UpdateWhereReq{Table, Set, Where, Args, Stamp})`:
  - Named arguments only; `jenab_after_*` is reserved for the key it continues after.
  - It can be stopped between chunks: `chunksWhile` takes `stop`. `chunks`, used by Insert and the others, keeps writing every chunk once it has started.
- `WithQueueHold(ctx, hold)`: the writer calls `hold` before queueing a request and releases it when the request starts.
- `UndoTooBigError` for a run's changes says "this run changed N rows; undo can revert at most M at once; Revert run reverts it in chunks". Undo keeps its cap, because it is one transaction; Revert run has none.

**Revert run (2.6, `internal/store/revert.go`).**
- `RevertRun(ctx, run, UndoOptions)` undoes the changes with source `run:<id>` using Undo turn's code (`prepareUndo`, `newUndoRun`, `undoChunk`).
- **Plan, in a read transaction.** It reads the run's chains and row entries without before-images, then:
  - picks the items to revert;
  - widens `Skip` as Undo does;
  - splits the items into chunks of about 5,000 row entries (`chunkPlan`). The items whose first change is newest go first, so children come before their parents. An internal target's change goes whole.
  - runs Undo's conflict check one chunk's items at a time.

  A row the user changed or deleted since, or a table a migration dropped, stops the revert with `ErrUndoConflict` before anything is written. `Skip` reverts the rest; `Check` returns the plan only.
- **Each chunk, in the writer.** It reads only its own items' row entries, through `undoChainsOf`:
  - The plan passes each item's chains by their bases (`undoPart.bases`, from the run's chains as the plan read them). A chunk only adds levels to those chains, so the list stays right for every chunk.
  - The levels are walked down from those bases only.
  - Each item's entries are found in `_jenab_change_rows_key` alone, with the levels as a filter. That index holds the key, `change_id` and the rowid, so the entries of other runs and turns on the same row are passed over in the index and never read or loaded. A row with a long history (a hot key) costs an index scan, not memory.

  It loads before-images for those entries alone and runs all of Undo's checks again for them. That catches a change made since the plan. **The writer's work per chunk is bounded by the chunk's items and their own history, not by the run, its number of changes, or the chunks done before.**
- **Undo's later-change check** (`later()`, shared with Undo turn) reads the same index alone for the test on rowid and `change_id`, and reads a row's `kind` only for the entries left. Before, every entry of an item's history cost a table lookup.
- **Batches span changes.** Undo used to batch rows of one change only, so a run of one-row changes (a `for_each` of `db.insert`) did one statement, savepoint and table load per row. A batch is now a run of entries on one table, with one action and distinct keys, across changes. `logBatch` writes each row's entry under the undo of its own change, so the chains, partial entries and redo are as before (`TestRevertRunOneRowChanges` checks each undo entry holds only its own change's rows). This also speeds up Undo turn on a turn of many small changes.
- An item-less chain (an update that matched no row) flips with the first chunk only. Its state is its depth's parity, and after a stop the next plan reads it as reverted or not and picks it again only if it didn't flip.
- **Partial undo entries** (`op = undo_part`). A chunk's entry flips only the items it names: their own row entries, or a `rowFlipped` (`f`) marker for an item that needed no write. A whole undo's entry still flips every item of the chain except those it marks `rowSkipped`. So the items left for later chunks get **no entries at all**: a revert writes about one entry per item it reverts (linear), and the run's state is read from the items' own entries. Resuming needs no extra state, and redo works as for a turn. `undoChains`, `undoneItems` and Undo's later-change check read both kinds of entry.
- A run still `running` in `_jenab_runs` is refused (`ErrRunRunning`). Interrupted and partial runs can be reverted. P4-03 marks every run left `running` as `interrupted` at each open, so a crash leaves none running.
- A cancelled context stops between chunks and returns what was done, with the error.
- The button comes in P4-12.

## Review fixes (Main-Session's review of 86a653e)

| # | Finding | Fix |
|---|---|---|
| 1 | Skip entries grew quadratically | Partial undo entries: no entries for items left for later. `TestRevertRunEntriesLinear` checks that 10,000 rows in chunks of 500 write exactly 10,000 entries (20,000 with the redo), and checks the state halfway |
| 2 | Each chunk reloaded the whole run in the writer | Plan and conflict check in a read transaction, in batches; each chunk reads its own items only. `TestRevertRun100k` (see Measurements) |
| 3 | db.update didn't stamp | `UpdateWhereReq.Stamp`; `TestDBUpdateStamp`, `TestUpdateWhereStopAndStamp` |
| 4 | A row's own `_run_id` won | The stamp drops the row's values; `TestInsertStampWins`, `TestDBUpdateStamp` |
| 5 | Retrying a multi-chunk insert | Retries resume after the rows written (chosen over a validation error); a row already there with `error` is Permanent; `TestDBInsertManyResume` |
| 6 | UpdateWhere couldn't be stopped | `chunksWhile(stop)`; `TestUpdateWhereStopAndStamp` |
| 7 | Revert and Undo together | Undo keeps its cap for a run, and its message points to Revert run. `TestRevertRunMeetsLaterChanges` covers: a partial revert followed by undoing a later turn, then resuming; an edit made during an interrupted revert (conflict); a row deleted since (conflict); an added column (no conflict); a dropped table (conflict; the rest goes when it is skipped) |
| 8 | Interrupted and partial runs | `TestRevertRunEndedRuns`, through `InterruptRuns` |
| 9 | app.notify on retry; format test | `Dedupe`, `TestNotifyRetry`, `TestAddNotification`; `TestNotificationsFormatStep` upgrades a format-10 project that holds a user table |
| 10 | bucket.put null, mime, retry | Refused, warned, and the write is skipped; `TestBucketPutAgainAndList`, `TestBucketPutValidation` |
| 11 | bucket.list bounds | ctx checked per page, cap checked before appending, queue bounded; tested with a lowered cap |
| 12 | json.extract | Cap inside the walk, ctx, the `.0` hint; hard error kept (decision 7); `TestJSONExtractBounds` |
| 13 | db.query cap | `dbQueryMax` variable, and the message says the step fails rather than cut; `TestDBQueryCap` |
| 14 | id of a taken row | The holder's id; `null` only when an earlier row of the step took the value (documented); `TestDBInsertTakenAndCut` |
| 15 | duplicates cap | `duplicates_truncated` and a preview note; `TestDBInsertTakenAndCut` |

## Second review fixes (Main-Session's review of 93d7c80)

| # | Finding | Fix |
|---|---|---|
| 1 | A chunk's writer time grew with the run's number of changes | `undoChainsOf` reads the items' entries without the change filter and drops others in Go; the chain CTE starts from the chunk's bases (`chainRoots`). The profile then showed the rest in per-row statements, since batches stopped at each change: batches now span changes (`logBatch`). `TestRevertRunManyChanges` (20,000 one-row changes, see Measurements), `TestRevertRunOneRowChanges` |
| 2 | A retry after a stop between chunks restarted at 0 | The stop between chunks records the resume point; a stop in flight still doesn't, with the reason in a comment. `TestDBInsertManyResumeAfterStop` (stop after 3 chunks, then the retry) |
| 3 | Resume keyed by values; the notify comment | Documented in the step comment and above; the comment fixed |
| 4 | Two items with the same rows shared a resume | `Input.ItemIndex` in the key; `TestDBInsertManyResumeAfterStop` |
| 5 | Notify dedupe per item value | `Input.ItemIndex` in the key; `TestNotifyRetry` |
| 6 | Format step 11 edited in place | Kept; noted under Store |
| 7 | `withoutStamp` hid a typo | Only the table's own stamp columns are dropped; `UpdateWhere` checks `set`'s columns before its first chunk, so an update that matches nothing still reports one; `TestInsertStampWins` |
| 8 | The bare chain | Comment in `undoChunk` |

## Third review fixes (Main-Session's review of 49f2e0c)

| # | Finding | Fix |
|---|---|---|
| 1 | A chunk loaded all history of its keys | The plan gives each item's chain bases; the chunk filters the item's index entries by its chains' levels, in the index alone. The profile of a hot-key case then showed the rest in `later()`'s table lookups per history entry, now an index-only test too. `TestRevertRunHotKeys` (see Measurements) |
| 2 | `logBatch`'s shortcut assumed one change's entries were together | Every entry is checked. `TestRevertRunInterleavedChanges` builds an A, B, A log, and fails with the old shortcut |
| 3 | The conflict list was unbounded | `MaxUndoConflicts` (100) listed; `UndoResult.MoreConflicts` counts the rest, and the error (still `ErrUndoConflict` for `errors.Is`) says "N conflicts, the first 100 listed and M more". Duplicates are found with a map, so a hot-key run no longer compares each conflict with every other. Undo and Revert run alike; `TestUndoConflictsCapped`. The callers say how many were left out (see below) |
| 4 | A reordered `for_each` list misses the resume | Accepted; in the `resumeKey` comment and under Limits of the resume |
| 5 | The stop-and-resume test | `TestDBInsertManyResumeAfterStop` has no `-short` skip and passes in the short suite |

**Follow-ups after the third review:**
- **The conflict count reaches the user.** `agent.TurnUndo.MoreConflicts` carries it to the chat's Undo turn dialog, which adds "…and M more, which show when these are skipped." under the list (`logic.MoreConflictsText`). The dialog's "Skip these" skips the listed ones, and the next try lists the next ones. `app` counts them too: the form undo's "N of these rows were changed again" and the other-app undo's `conflictText` ("…; and M more"). Tested: `TestConflictTextCountsUnlisted`, `TestMoreConflictsText`. Not changed: the link undo, which names one reason, and the memory refresh undo, which lists sections; neither comes near 100.
- **`TestCrashUndo` under load.** The worker prints `UNDONE` after each undo or redo commits, and the test's kill delay (still up to 2 s) starts at the round's first one (`killAfter`; `killDuring` is `killAfter` with no mark). Every round now has an undo done, so "no undo finished" can't come from a slow machine. The checks are unchanged. Three runs while the rest of the store package's tests ran alongside: 6, 7 and 10 undos in 5 kills, all passing.

## Decisions

1. **One change entry per 500-row chunk** for `db.insert_many` and `db.update`, not one per request. A 5,000-row step writes 10 entries, all with `run:<id>`, so Revert run handles them as one. A single transaction for 100,000 rows would hold the writer for seconds (7.4). See the SPEC suggestions.
2. **conflict_key without a value** uses the insert tool's default (unique columns, then the key), not just the primary key, so the step and the tool agree.
3. **Revert in chunks through partial undo entries** rather than a progress table. Each item's own entries say whether it is reverted, so resuming and redo need nothing new, and entries stay linear in the run's size.
4. **The conflict check covers the whole run before anything is written**, so a revert never stops halfway on a conflict it could have seen first. A conflict that appears between chunks (the user edits during the revert) still stops that chunk, before it writes.
5. **Retry: resume, not a validation rule.** A rule that forbids `retry` with `on_conflict: error` would also forbid the cases where retrying is right, such as a busy disk or a schema move after the first chunk. Resuming makes every retry safe. The resume point lives in memory for an hour, so after an app restart a retry starts over. A run doesn't survive a restart anyway (P4-03 marks it interrupted).
6. **JSONPath of our own** (~400 lines) instead of a dependency. Filters were left out because `transform.filter` does that with the sandboxed expressions.
7. **Text that looks like JSON but isn't fails json.extract.** A body cut short, or an HTML error page that starts with `{`, is no value to go on with. Passing it through as text would make the path miss with a confusing message later, or worse, match nothing silently. The error names the cause.
8. **Duplicate column names** are left to SQLite's naming (`id:1`). Refusing them would need a second query.
9. **`Input.ItemIndex`.** The runner now passes each `for_each` item's place to the step, and the resume and notify keys use it. It is a one-field change to `Input` and the runner's `once` call in `run.go`, which P4-08 and P4-10 also touch: the merge needs to keep the extra argument.

## Tests

- `internal/pipeline/steps_data_test.go`: each step's inputs, outputs and errors, called the way the runner calls it (a real project, `with` evaluated, `PerItem` compiled), plus end-to-end runs through a `Runner` on the fake clock.
  - `TestInsertMany5000` (the ticket's case): a table with match columns, created by a migration with `match_on`.
    - A pipeline `db.query → transform.map → db.insert_many (skip) → app.notify` adds 5,000 rows.
    - A second run with every title and institution worded differently (case, dashes, double spaces, trailing punctuation) skips all 5,000.
    - An `update` pipeline changes only `deadline` and the stamp, and Revert run puts the deadlines back.
  - `TestDBInsertConflictKey`: a table without match columns compared on `conflict_key`.
  - `TestDBInsertManyStep`, `TestDBInsertManyResume`, `TestDBInsertTakenAndCut`, `TestDBUpdateStep`, `TestDBUpdateStamp`, `TestInsertManyStops`, `TestJSONExtract`, `TestJSONExtractBounds`, `TestTransformMapFilter`, `TestDBQueryStep`, `TestDBQueryCap`, `TestBucketSteps`, `TestBucketPutAgainAndList`, `TestBucketPutValidation`, `TestNotifyStep`, `TestNotifyRetry`.
- `internal/store/revert_test.go`:
  - `TestRevertRun30k`: a 30,000-row run (27,000 inserts, 3,000 updates).
    - A row the user edited stops the first try before anything is written.
    - A **subprocess exits after the second chunk**; after reopening, the rest goes through with `Skip`.
    - The table then equals its state before the run, except the skipped row. Redo restores the state after the run.
  - `TestRevertRunEntriesLinear`, `TestRevertRunMeetsLaterChanges`, `TestRevertRunEndedRuns`, `TestRevertRunChunkOrder`, `TestRevertRunStopAndRefusals`.
  - `TestRevertRun100k`, run with `JENAB_REVERT_BIG=1`.
- `internal/store/notifications_test.go`: the format step, `AddNotification` with `Dedupe`, `UpdateWhere` stop and stamp, and the stamp winning on insert.
- `internal/bucket/refine_test.go`: `RefineText`, including that HTML and SVG are never made text.

## Measurements (this machine, `go test`, other packages idle)

- **5,000-row upsert with change log** (`TestUpsert5000Speed`; the step's own time without evaluating `with`; half the rows update, half are new, on a table with match columns and 5,000 rows): **757–812 ms** over three runs, under the 1 s of 2.6. Evaluating a 5,000-item `with` through the expression engine adds about 0.6 s in the test, but in a real run that value comes from an earlier step's output. The test checks the 1 s only with `JENAB_PERF_TEST=1`. It always logs the time.
- **Revert run, 30,000 rows** (`TestRevertRun30k`): the conflict check (read-only) takes ~230 ms, and the 20,000 rows after the restart take ~1 s in 4 chunks. The whole test takes ~5.6 s, down from ~20 s before the review fixes.
- **Revert run, 100,000 rows** (`TestRevertRun100k`; five changes of 20,000 rows; 20 chunks): **4.3 s** in all. The first chunk, with the read-only plan and conflict check, takes 784 ms. Each later chunk holds the writer for **138–242 ms** (median 187 ms). The heap peaks **58 MiB** above its start, almost all of it the plan's entries. Chunk times rise slowly (138 → 242 ms over 20 chunks): each chunk adds an undo entry per chain, which the next chunk's chain query walks, and each delete enlarges the table's free list. This grows with the number of chunks, not with the run's rows. Before the review fixes, a chunk took 250–640 ms at 30,000 rows and grew with the run.
- **Revert run, 20,000 one-row changes** (`TestRevertRunManyChanges`; chunks of 1,000 entries, so 1,000 changes per chunk): **2.9 s** in all. The first chunk, with the plan, takes 563 ms. Each later chunk holds the writer for **76–95 ms**, with three at ~336 ms (WAL checkpoints, every seventh or eighth chunk), and the times don't rise. Before this round the review measured 7.7–17 s per chunk at 12,000 changes, rising. After the `undoChainsOf` fix alone, chunks took 0.3–1.6 s (21 s in all); the profile showed 75% of that in one-row undo batches, which spanning changes removed. After the third round's changes, with other sessions' tests running, chunks took 126–183 ms (4.4 s in all).
- **Hot keys** (`TestRevertRunHotKeys`, `JENAB_REVERT_HOT=keys x history`; the run makes one-row updates of every key after a history of other changes written straight into the log; chunks of 50 items):

  | Case | Plan (first chunk) | Each later chunk | Heap peak |
  |---|---|---|---|
  | 100 keys × 400 changes (40,100 entries) | 47 ms | 174 ms | 2 MiB |
  | 500 × 1,000 (500,500 entries) | 564 ms | 84–95 ms, two at 228/448 ms | 2 MiB |
  | 500 × 10,000 (5,000,500 entries) | 3.4 s | 386–593 ms | 2 MiB |

  The review measured 430 ms for the first case. With 49f2e0c's chunk read, the last case loaded each chunk's whole history: 45 s for the plan and 3–17 s per chunk. Memory no longer depends on history. Time still grows with each item's own history, through an index scan per item (see Open items).
- **No loss elsewhere:** the 100,000-row revert, run back to back against 49f2e0c on the same machine, gave medians of 200 and 218 ms against 233 and 151 ms. Other sessions were running tests, so single runs here vary by 2–3×.

## Open items

- **A row's long history still costs time** in a revert and in Undo: each item scans its key's entries in `_jenab_change_rows_key`, an index-only scan, about 0.4–0.6 s per 50 items at 10,000 changes each. A rowid range needs an index on `(table_name, row_key)` (the rowid comes next). That index would make this and `later()` independent of history, but costs a b-tree insert on every row entry of every write. The 5,000-row upsert is 757–812 ms against its 1 s budget. **Decided not to add it** (Main-Session): a b-tree insert on every write is the wrong trade for a case that needs thousands of items with thousands of history entries each.
- `TestAgentQueryPrepareCost` (P3-02, in the short suite) failed once while the store package's tests ran next to three `TestCrashUndo` runs: "the first worker took 545ms to start", against a 100 ms limit. It's a timing check that trips under load, not a change of this branch; not touched.

- `internal/pipeline/main_test.go` adds a `TestMain` (the query workers need it). If P4-08 or P4-10 also adds one to `internal/pipeline`, the merge must keep a single one.
- The plan of a Revert run holds the run's row entries (without before-images) in memory: about 58 MiB of heap at 100,000 rows. It is a read transaction, so the writer isn't held. A run near the 100,000-row step cap per step, times many steps, would want a streamed plan.
- The desktop notification for `app.notify` (P4-11) and the Revert run button (P4-12).

## SPEC text suggestions

- **6.4 db.insert_many:** "Rows are written in chunks of 500, each its own transaction with its own change-log entry (all with `run:<id>`). If a failure that a retry may fix stops the step, the retry goes on after the rows already written. A row that is there with `on_conflict: error` fails the step without a retry." Do the same for `db.update`.
- **6.4 conflict_key:** "Without `conflict_key`, a table without match columns is compared on its unique columns, then its primary key, as the insert tool does." Today it reads "defaults to the primary key".
- **6.4 db.insert_many outputs:** "`duplicates` lists at most 20 possible duplicates per 500 rows; `duplicates_truncated` says there were more."
- **6.4 db.update:** "Each matching row is updated once, even when the new values still match the condition. `_run_id` and `_fetched_at` are set on each row updated."
- **6.6:** "`_run_id` and `_fetched_at` always take the run's values; a step's own values for them are ignored."
- **6.4 bucket.put:** "`mime` can only make plain text more specific (csv, tsv, json, markdown); the stored type always comes from the bytes (4.7). Content and type equal to the current version's write nothing."
- **6.4 app.notify:** "A retry doesn't notify twice."
- **2.6 Revert run:** "Large runs are reverted in chunks of 5,000 row entries. If the app stops during a revert, the run shows as partly reverted, and Revert run again finishes it. Before the first chunk, the whole run is checked for conflicts, and nothing is written if one is found. Undo on a run keeps its 20,000-row cap and points to Revert run."
- **6.4 json.extract:** "JSONPath without filters (`[?()]`); filter with `transform.filter`. Text that starts with `{` or `[` must be valid JSON."
