# TASK-093: Auto asks after the agent read table rows that came from the web

Branch `worktree-agent-a72eba736dd9e6d55`, on f8ebd9f.

## The rule

At the approval level Auto, a new website is approved without a card only while the turn has read nothing from outside since the user's message. Rows of a table that holds data from outside now count as outside data, as a page read with `fetch_page` does. The rule is in Go. No prompt and no tool description changed.

It has three parts:

1. **Tables are marked.** `project.db` keeps a list of the tables that ever got values from outside (`_jenab_outside`: table, since, source). The write that brings the values sets the mark, in its own transaction.
2. **Reads are recorded.** The agent's query worker lists the tables of each query from SQLite's own `EXPLAIN` and answers with one flag: a marked table was read, or not. Words in the query aren't scanned.
3. **The turn is marked.** A tool call that read a marked table sets the turn's mark. It is stored with the tool result (`ToolResult.Outside`), so it survives a restart and *Retry*. Only the user's next turn clears it.

**Why a mark per table, not per row.** SQL can join, count, sort and rename; a flag on a row is lost in the first `SELECT max(title)`. The tables a query reads are known for certain. The price is more questions than strictly needed (see "False positives").

**When it can't be told, it counts as outside:** a query that is itself wrong, a file without the list, a writer the log doesn't know.

### What marks a table

| Writer | Marks the table when |
|---|---|
| A pipeline run | a step before the write brought something from outside: any step not registered as `Inside`, so every network step; a `db.query` that read a marked table; or inputs from outside. What the run wrote before that step isn't marked. |
| The agent (`insert`, `update`, the schema agent's rows and values) | a turn with outside data is still in the window. This is the test the memory chip uses (`memoryMark`). |
| An app over MCP | always, when it writes rows or values. Creating an empty table doesn't mark it. |
| A form | only where its values can come from a marked table: an update form's `load`, or a choice in a select whose options a query gives (point A) |
| A migration | rows copied from a marked table (`copy_data`, `value`, `mapping`) mark the target |
| A foreign key with ON UPDATE CASCADE | a marked write that changes rows of the other table marks that table too |

The mark follows a rename, a widening and a rebuild. It goes only when the table is dropped; it stays when the rows are deleted or undone.

## Which tools can show table rows (step 1)

| Path to the model | Now |
|---|---|
| `query`: rows, a count alone, and SQLite's errors, which can quote a value | flag |
| `insert`: possible duplicates and errors that name the row already there | flag, only when a row is shown |
| The schema agent: its queries and a failed migration that quotes a row | flag; the subagent's reads count for the parent's turn |
| The notice of a failed scheduled run, whose error can quote a value | flag on the notice; the turn whose request first carries it is marked (below) |
| History cards that show a turn that read such rows | mark; stored as a notice with target `rows` |
| `search_history` snippets | now has the Untrusted effect, as `read_messages` has (point F) |
| The page notice, with a filter value picked from a query's options | flag on the notice when that query reads a marked table; the turn whose request first carries it is marked (below) |
| `read_ref`, `search_ref`, `bucket_read`, `read_messages`, desktop tools | had the Untrusted effect before; unchanged |
| `describe_table`, the project card, `save_*`, `read_config`, `open_page` | show no rows; unchanged (the card's dates: point B) |
| `app.notify` text | doesn't reach the model |
| `bucket_list` keys | **not covered**, see "Gaps" |
| `run_pipeline`, `dry_run`, `run_status` as agent tools | don't exist yet, see "For later tickets" |

### Notices: failed runs and open pages

A failed run's notice that comes while Mother is idle is written into her last turn, but the next turn is the first to read it. So each request looks for a notice with the flag that no answer of the model has followed yet, and marks the turn the request belongs to. This is told from the stored messages, not from a state of its own, so these cases need no code of their own: a restart, a request that failed, *Retry*, a message that joins, a notice that comes as a turn ends, a rewind and its undo, and *Clear*. The turn after the one that read it doesn't ask, if it read nothing else.

- **History cards** needed the same look. The reading turn gets a stored mark of its own (`card_outside`, target `rows`; not shown, not sent to the model), so a card of that turn counts, and so does *Refresh memory*. A card of the turn that holds the notice counted already.
- **The check of old projects** didn't. It counts every turn from the notice's on, so the turn that read it is always included.

**Page notices** use the same flag and the same code (`readRuns` is now `readNotices`). When the notice goes into a request, the agent looks up the page's filters:

- Counts: a value of a select whose options query reads a marked table.
- Doesn't count: what the user typed, one of a fixed list, no value, and the page's own default, whose text is in the page's config.
- Can't tell, so it counts for that turn only: the page or the filter is gone, the page can't be read, the query is refused, or no query worker answers within 2 seconds. The table the options are from isn't marked for this. As after any outside data, a table the agent itself writes while that turn is in the window is.

It is the rows mark, so a page still docks. The lookup is in `internal/agent`, one per such value and only when a notice goes out. `internal/viewrun` and `internal/view` aren't changed on this branch, so R-48 holds and views do no lookup.

Tests: `agent.TestRunNoticeReadLater` (15 orders; 10 of them failed before the fix), `TestRunNoticeMark`, `TestPageFilterAsks`, `TestPageFilterMarkHolds`, `TestOldTablesPageNotice`.

## Points A to F

**A. Runs with inputs from a marked table; row actions; update forms.**
- Only a form with `submit: run_pipeline` gives a run inputs. If one of its selects takes its options from a query that reads a marked table, the run is outside from its start.
- An update form can load its values with a query on another table. If that reads a marked table, the form's table gets marked.
- An insert or update form with such a select marks its table too, but **only when that select has a value that is written**. A mark on the user's table stays for good, and a choice left empty brings nothing in. Runs now follow the same condition: a select left empty no longer marks the run.
- The value isn't compared with anything: a choice from a marked table counts, also one the user wrote there themselves, and one the row had already.
- Row actions need nothing: they write only fixed values, now or today, into their own row's table, and the rows' keys only choose the rows. They start runs without inputs. Scheduled runs have no inputs. `viewwrite` has no other writer.
- When every query worker is busy, the save waits for one. When the app can't find out at all, the form says "Not saved: the app couldn't check where the form's values come from. Try again." and writes nothing, as a mark would stay for good. That is so when no worker starts, when a worker can't open `project.db`, and for any error that isn't the query's own fault. See "Whose fault an error is".
- Tests: `viewwrite.TestFormsOutside`, `TestFormsOutsideChoice`, `TestFormsOutsideBusy`, `store.TestQueryReadsOutsideFails`, `sqlworker.TestIsQueryFault`, `TestPoolStartError`, `pipeline.TestRunsMarkOutside` (inputs).

**Whose fault an error is.** For a form or a run's inputs, only two errors count as "reads outside data": a refusal, and SQLite's plain error (primary code 1: bad syntax, no such table or column). Every other error marks nothing: a locked file, a failed read, no memory, a damaged file, and an error without a SQLite code, which is the driver's own. The driver's bind errors belong to those, but shouldn't occur here: the query is only prepared, with NULL for every parameter. The cost: a form whose query always fails with another code, such as "string or blob too big", can't be saved until the query is changed.

A worker that couldn't start used to pass on SQLite's error as if it were the query's. Now only its text goes on, so `sqlworker.IsSQLite` is false for it. That changes its other readers too, for this error only:

| Reader | Before | Now |
|---|---|---|
| The agent's `query` tool | "the query failed: …", as a mistake to fix | "query failed: …", as a failure of the app, and it is logged. The turn goes on as before. |
| A pipeline's `db.query` step | failed at once | uses the step's retries, if it has any |
| Checking a view's or a pipeline's SQL | an issue in the config | the check itself fails |
| A view's block | the same text | the same text |

**B. Min and max of date columns on the project card.** Already safe: the card shows a range only when both ends parse as real dates. Nothing changed. `store.TestCardDatesOnly` now pins it with three texts, one of which starts with a date.

**C. Docking.** Unchanged. Marked rows have their own field (`savedRows`), which docking doesn't look at. Tests: `agent.TestSavedRowsStillDock`, `TestSavedRowsMarkHolds`, `TestHistoryCardsSavedRows`. All uses are listed below.

**D. Rows older than the 90-day cleanup.** The cleanup keeps every change's entry with its source, so the log still says who wrote to a table. What it loses is which rows of *other* tables a write reached through a foreign key, so that is taken from the foreign keys in the migrations' steps. A table with rows is marked as `unknown` when the log has no write to it, or no `create_table` for it, or when any migration's steps can't be read (then every table with rows). In a project made by the app alone I know of no table this hits; it hits tables made outside the app or a log that was edited. Test: `store.TestOldTablesCleaned`, and `log_lost` in `TestOldTables`.

**E. Undo, redo, dropped tables, case.** Undo and redo never remove a mark, so rows they bring back are in a marked table. Undo doesn't bring back a dropped table; only restoring a snapshot does, and that is the whole file, mark included. Names ignore case everywhere. Tests: `store.TestOutsideUndoAndCopies`, `TestOutsideMigrations`, `TestOutsideWrites`.

**F. `search_history`.** Its results count as outside data: it has the Untrusted effect now. What reads that effect, and what changes:

| Reader | Change |
|---|---|
| Approvals at Auto | a new host asks after a search, until the user's next message |
| Docking | `open_page` doesn't dock by itself in such a turn; its chip has *Open* |
| Memory chips, *Refresh memory* | the line "From a chat that read …" while the search is in the window or in the reviewed turns |
| The agent's writes to tables | mark the table while the search is in the window |
| History cards | a card of a turn that searched passes the page mark on |
| Subagents | a search by one counts for the turn |
| The check of old projects | a past search counts, so tables written after it in that chat are marked |
| Scenarios | a fake `search_history` takes the effect from the real tool; no scenario needed a change |
| MCP clients | nothing: their results had the note already. One comment in `internal/mcpserver/result.go` |
| Tool descriptions, schemas, golden files | nothing. `tool.TestBuiltinSpecs` lists it with the outside tools |

Test: `agent.TestSearchHistoryAsks`.

## Every use of the marks

`untrustedTurn` is now `outsideTurns` and returns two turns: the newest that read a page, file or MCP result (`web`), and the newest that read marked rows (`rows`). In the chat's state, `cs.untrusted` stays what it was, `cs.savedRows` is new, and `cs.outside` is the newest turn of either kind.

| Use | For marked rows |
|---|---|
| `approve.go` `approve`: a new host at Auto | **asks** (`untrusted` or `savedRows`) |
| `approve.go` `memoryMark`: the memory chip's line, and whether the agent's writes mark a table | **counts**, while the turn is in the window |
| `approve.go` `readOutside` | not called; sets `untrusted` as before |
| `approve.go` `readRows` (new) | sets `savedRows` and `outside` |
| `pages.go` `autoDock` | **no effect**; reads only `untrusted` (only its comment changed) |
| `cards.go` history cards | a card that shows only such turns passes on the rows mark, not the page mark |
| `refresh.go` the line on *Refresh memory*'s chip | **counts** |
| `agent.go` `load`, after a restart | restores both fields apart |
| `agent.go` a new turn, *Clear* | clears both |
| `runs.go` `readNotices` (new) | sets the rows mark in the turn whose request first carries a notice with an outside error or filter value |
| `old_tables.go` (new) | the one-time check uses `outsideTurns` |

The mark goes into the same `approve` as before, so every kind that is Auto* in 8.8's table asks. Kinds that never looked at the mark still don't.

The chip's line is now "From a chat that read web pages, files, MCP results or saved web data".

## Projects from before this change

Format steps 12 and 13 of `project.db` run at the first open, in one transaction, after the usual backup. Step 13 reads the change log in order, through renames, copies and drops:

- a run, an MCP client or an unknown source wrote to it: marked;
- only the user, in a form: not marked;
- the agent: the table waits for the one-time check.

**The one-time check** runs beside the open project and holds nothing up. It only reads `chats.db` and the pages' configs. A message's table is marked when, in that turn or an earlier one of its chat, there is a result of an Untrusted tool, a call that names a table known to be marked by then, a notice of a failed run, or a page notice with a value of a select whose options query names such a table (by the page as it is now; a page that is gone counts, and so does a filter the page no longer has). It is also marked when the message or chat is gone, or was rewound. A turn that called `request_schema_change` counts too once the project has any marked table: the chat doesn't keep what the schema agent read, but its answer stays there, so the turns after it count as well. The outcome is one short write. Migrations can run meanwhile: the tables that wait are renamed, copied and dropped with their marks (`store.TestOldTablesMigratedMeanwhile`). If the check fails or the project closes first, nothing has changed and it starts over at the next open.

Until it has finished, **every** table counts as marked. The agent's writes after a read in that time mark their table for good.

Here table names are looked for in the arguments of old calls, as whole words. This is the one place that does so: those tables can be gone, so SQLite can't be asked.

Step 13 took 0.45 s on a log of 300,000 changes (one run, a throwaway test).

## Time added per query

| Median of a small agent query | without | with | added |
|---|---|---|---|
| round 1 | 258.7 µs | 277.9 µs | 19.2 µs |
| round 2 | 196.0 µs | 212.6 µs | 16.6 µs |
| round 3 | 213.5 µs | 227.8 µs | 14.3 µs |
| round 4 | 202.0 µs | 206.7 µs | 4.7 µs |

So about 5 to 20 µs, on the agent's queries and pipeline queries only. **View queries don't ask for it and do no lookup.** `BenchmarkQuery/worker`, which is their path: 209 to 237 µs on f8ebd9f, 198 to 230 µs with the first commit, which is noise; the later commits don't touch that path. The machine is shared, so take these as sizes, not as exact numbers.

## False positives (it asks, though it needn't)

- The user's own rows in a table that also has web rows, and a count alone of such a table.
- A table whose web rows were deleted or undone.
- Rows the user dictates while a page is still in the chat's window.
- Everything an app writes over MCP.
- Rows a run writes after a fetch step that failed.
- Every turn that called `search_history`, also when it found nothing or only the user's own words. In the check of old projects a past call counts as well.
- A filter value or a form's choice from a marked table that the user wrote there themselves; and any filter value when the app can't tell. As with every false positive that marks a turn, tables the agent writes while that turn is in its window are marked too, and stay so.
- An `update` whose condition fails with an error, in a project with any marked table.
- Everything in an old project until the one-time check has run; and in that check, a call whose text has a marked table's name as an ordinary word.
- In the same check, a page notice with a value that itself contains " = ", as it reads like a filter the page no longer has.
- In the one-time check, any notice of a failed run, also of a pipeline without a network step: the tables that chat wrote afterwards are marked. The run log can't cheaply tell the two apart. It keeps the pipeline, its revision and the steps' names, but not their kinds; those are in the config of that revision, which can have changed since, and a `db.query` step would need its tables checked too. The run itself is deleted after its retention.

There is no way for the user to take a mark away, short of dropping the table.

## Gaps, not planned

The three open items of the first report (`search_history`, page filters, insert and update forms) are closed. What is left:

- Text the agent itself writes somewhere other than a table: a column's default in `create_table`, a config, a pipeline, a memory section. Memory has its chip line.
- `bucket_list` shows keys, which a pipeline can make from web text.
- Results stored before this change have no flag. After the update, a *Retry* of a turn that had read marked rows before it doesn't ask.
- A `create_table` alone doesn't mark, also not in the one-time check.
- The page's filters are looked up as saved when the notice goes out. If a filter changed from a select to a text field after the user picked, its value counts as typed.
- A text filter that `open_page` filled in with web text counts as typed when a later page notice repeats it. The turn that called `open_page` was marked.

## For later tickets

- An agent tool that starts a run must set `pipeline.Request.Outside` from `memoryMark`, and mark the turn when it shows the run's output or error.
- A new pipeline step counts as outside until its registration says `Inside: true`.

## Files outside the plan's core

- **`scenarios/README.md` and `scenarios/memory-untrusted/`** (`_set.yaml`, `u1_planted_line.yaml`, `u2_edit_next_turn.yaml`): only the chip's line, which these scenarios check word for word. Without it `TestOfflineScript/memory-untrusted` fails. TASK-091 also changed `scenarios/README.md`; mine is the one `memory-untrusted` row.
- `cmd/desktop/main.go`: the tool registry is made a few lines earlier, as the one-time check needs it.

## Tests

New, by commit:

1. `sqlguard.TestExplainTables`, `sqlworker.TestPoolOrigin`, `BenchmarkOrigin`
2. `store.TestOutside*` (writes, cascade, migrations, undo and copies, errors, unknown), `TestWatchReads`; `pipeline.TestRunsMarkOutside`; `viewwrite.TestFormsOutside`; `app.TestMCPWriteKinds` extended
3. `agent.TestSavedRowsAsk` (written first; it failed before the change), `TestSavedRowsMarkHolds`, `TestSavedRowsStillDock`, `TestAgentWritesMark`, `TestHistoryCardsSavedRows`
4. `store.TestOldTables*` (the step, the step twice, a failed and a cut-off check, the cleanup), `TestCardDatesOnly`; `agent.TestOldTables`, `TestOldTablesSchemaTurn`; `project.TestOldTablesCheck`
5. `pipeline.TestAlertsOutside`, `agent.TestRunNoticeOutside`; `app.TestRunAlerts` extended
6. After the review: `agent.TestRunNoticeReadLater`, `TestRunNoticeMark`; `TestOldTablesSchemaTurn` with a write in a later turn; `viewwrite.TestFormsOutsideBusy`; `store.TestQueryReadsOutsideFails`, `TestOldTablesMigratedMeanwhile`
7. The three open items, each written first and failing before its change: `agent.TestSearchHistoryAsks` and `tool.TestBuiltinSpecs`; `agent.TestPageFilterAsks`, `TestPageFilterMarkHolds`, `TestOldTablesPageNotice`; `viewwrite.TestFormsOutsideChoice`
8. The second review, each failing before its fix: `sqlworker.TestPoolStartError` and `store.TestQueryReadsOutsideFails` extended (a worker that can't open the file; a file that is no database); `agent.TestOldTablesPageNotice` with a filter the page no longer has. `sqlworker.TestIsQueryFault` goes over the codes; it came with the function it tests.

`pipeline.TestAlertsOutside` depended on the order of a Go map and could fail by chance. Its cases now have a fixed order and tables of their own; it passed 50 times in a row.

On 0180d31, the last commit before the second review's fixes, nothing failed: `go build ./...`, `go vet ./...`, `go vet -tags bench ./cmd/...`, gofmt on the 58 changed Go files as committed, `jenab-scenarios check scenarios`, and the tests of the touched packages and their importers: sqlguard, sqlworker, store, agent, chat, chatexport, tool, project, pipeline with llmstep and netstep, view, viewrun, viewwrite, scenario, app, mcpserver, native/..., cmd/... Of these, sqlguard, sqlworker, viewwrite and cmd/jenab-fakesite came from Go's test cache; the rest ran.

`internal/viewrun/deps_test.go`, the test of R-48, is among them.

After the second review's fixes only these ran, and passed: build, both vets, gofmt on the changed files, the scenario check, and chosen tests of sqlworker, store, agent, tool, view, viewwrite and pipeline (those on queries, outside data, old tables and notices). The packages weren't run in full again.

## Not checked

- No model was asked anything, and the built app wasn't started.
- No real old project was opened. The old file in the tests is made by this branch and then taken back to format 11 (the two new tables dropped); one test makes an empty file with the 11 old steps themselves. No file written by a build of `main` was used.
- The one-time check wasn't timed on a large `chats.db`.
- The full test suite and the race detector weren't run.
- Linux and macOS weren't tried.

## Suggested SPEC text

- **2.2, internal tables:** "`_jenab_outside` | Tables that hold data from outside the project, with since when and from what (8.8)" and "`_jenab_outside_check` | In a project from before TASK-093, the tables whose writers are still to be checked; empty otherwise".
- **3.3 and 3.5, the chip's line:** "From a chat that read web pages, files, MCP results or saved web data".
- **3.6, history cards, Untrusted:** after it add "`search_history` counts as reading untrusted content (8.8)." and "A card of a turn that read saved rows from outside passes on that mark, which doesn't keep a page from docking (5.9)."
- **5.2, a select's options from a query, and 5.9, the page notice:** "A value picked from options that a query takes from a table with data from outside counts as saved rows for the turn that first reads the notice (8.8). A typed value, one of a fixed list and the page's default don't."
- **5.5, forms:** "A form marks its table (8.8) when its `load` reads a table with data from outside, or when it writes a choice whose options query does; a run it starts with such a choice is marked from its start. When the app can't find out, nothing is saved or started and the form says so."
- **5.9, docking:** after "the turn has read no outside data (8.8)" add "; saved rows and filter values from outside don't count here, a `search_history` call does".
- **6.2, failure notifications:** add "A failed run's notice whose error can quote outside data counts as outside data for the turn that first reads it (8.8)."
- **6.7, host approval:** "… or by the Auto level when the turn hasn't read untrusted content or saved data from outside (8.8)."
- **8.8, the note under the table:** "\* Only if the turn hasn't read untrusted content (web pages, files, MCP results, old chat messages, or data from a table that holds data from outside) since the user's message that started the turn; otherwise it asks."
- **8.8, a new point:** "**Tables with data from outside.** A table is marked when a write brings values from outside: a pipeline run after a network step or a read of a marked table, an app over MCP, the agent while outside data is in its window, a form with a value from a marked table, or a copy from a marked table. The mark is for the whole table, follows a rename, stays when the rows go, and ends when the table is dropped. SQLite tells which tables a query reads. What can't be told counts as outside. Views aren't affected. A project from before this rule is checked once after it opens; until then every table counts as marked."
