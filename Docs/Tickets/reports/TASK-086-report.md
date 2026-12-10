# TASK-086 report: MCP server writes

## Summary

Other apps can now write to a Jenab project over MCP. Every write asks the user in the app first.

- **Write tools:**
  - `create_project` and `create_table`, which ask every time and have no Always;
  - `insert`, at most 50 rows a call;
  - `update_memory`, with `expected_revision`;
  - `save_view` and `save_page`, with `revision` to replace an existing one.
- **Source:** each write is one change with source `mcp:<client>`.
- **Approval card:** it shows over every screen, with a desktop notification while the window isn't in front, and the Waiting inbox counts it.
  - **Options:** "Once", "Always for <group> from apps that call themselves <Client>, in this project" and "Deny" with an optional note. The groups are new rows (`insert`), project memory edits (`update_memory`), and saved views and pages (`save_view`, `save_page`).
  - **Waiting:** the call holds no transaction while it waits. After 5 minutes it returns "Not written yet: … waits for approval in Jenab", and the card stays open for 30 minutes. The same call again (same client, tool and arguments, compared as JSON values) joins that card, or gets the answer the user gave meanwhile, if that answer still holds (not given at another level; an Always not replaced since). The write runs at most once, and only inside a call, so the other app always gets its result. A client that stops its call leaves its card too.
  - **Caps:** at most 8 cards wait per client name, and 16 in all; past that a write is refused with a text that says so.
  - **Levels:** Auto never auto-approves, and Strict offers no Always. A card's options follow the level and the group's Always when it is drawn. At Strict, when an Always for that group is in force, the card says that answering replaces it ("Once (replaces the earlier Always)"). Below Strict, a Once on a card made before an Always keeps that Always, and its Deny reads "Deny (ends the earlier Always)".
  - **Records:** each answer goes in `_jenab_approvals` with source `user`.
  - **Not reachable over MCP:** no tool can answer, list or change approvals.
- **Undo:** project settings has a new section, "Changes from other apps", which lists each change by app and time with Undo, or Redo once undone. A new table has no Undo; its row says why and what to do.
- **Live updates:** a new `project:tables` event is sent after any row write, undo or migration, with the tables written. After 250 ms, the project's open pages run again only the blocks whose queries name a written table (and blocks that failed); a burst of writes runs them once. A write never closes a page. The event also refreshes the change list.
- **Switches:** in Settings › General, under the read setting:
  - "Let other apps change these projects" has a switch per project, all off by default;
  - "Let other apps create projects (MCP)" is off by default.
  A project created over MCP gets its writes switch turned on.

**Done-when, met in the bench build (scratch home only):**
- Claude Code (Haiku helper session) wrote to a scratch project through the built app.
- Each write was approved in the app.
- Each change showed in the list, and one was undone there with a real click on its Undo button.

**Scope 8 (the real run in the user's own Jenab):** run on 2026-12-07 with the user answering the cards. It created the project, the table, 9 rows, five views and the page; a re-run inserted nothing. The listing page gives far fewer facts than the scenario assumed (see "Scope 8" below).

## Review fixes (Main-Session's review of 1d1a938)

| Item | Fix |
|---|---|
| Q1 `config_guide`, `validate` | Kept (accepted). |
| Q2 stable key | The scenario, its test and the prepared prompt now key the table on `key`, the title and institution lowered with punctuation and spaces folded, joined by " at ". `link` is plain data and may be empty. `listing-2.html` now changes one item's link (a tracking parameter) and its title's case and spacing: the re-run still adds only the new item. A key must not hold " \| ": `query`'s text escapes it, so a client comparing keys against that text misses them. See "Scope 8" for the user's project. |
| Q3 create_project timeouts | Cause and fix below. |
| Q4 Once at Strict | Kept; the card says so (above). |
| M1 stale settings | The settings screen now saves only what it changed (`SettingsService.SaveChanges`, a three-way merge under the settings lock), and `app:projects` also makes the UI read the settings again. |
| M2 page reruns | Blocks report the names their queries use (`viewrun.Block.Reads`). `TablesChanged` waits 250 ms, merges the tables written meanwhile, and reruns only the blocks that name one (or that failed). A write to the data no longer closes an undocked page; `Keep` does that. |
| M3 client name | Kept as the key. The option reads "Always for … from apps that call themselves <Client>, in this project", and the card's Why "An app that calls itself <Client> asks, over MCP." |
| L1 Always groups | Kinds `mcp_rows`, `mcp_memory`, `mcp_views`; the option names its group. |
| L2 caps | 8 waiting cards per client name, 16 in all; joining an open card counts nothing. |
| L3 create_project | The name is checked again after the answer. If the writes switch can't be turned on, the result says writes are refused until the user turns it on. A denied creation has no project to keep its answer in, so the app's log records it (client name only). Removing IDs on delete: the app has no way to delete a project, so nothing removes one. A project folder removed by hand leaves its ID in `mcp_writes`; IDs are never reused, so it switches nothing on, and Settings lists only projects that exist. |
| L4 rows with no Undo | A new table's row says "No Undo: Jenab doesn't undo a new table. To remove it, ask the agent in a chat to drop it." `create_project` makes no change entry, so it isn't in a project's list. |
| L5 clock | The PhD test reads today and today + 14 days from SQLite's `date('now')`, the views' own clock. |
| L6 config_guide | Built from the skill with four parts swapped (open_page, delete_config twice, Undo turn); each must still be in the skill. `TestMCPConfigGuide` fails if the guide calls or names an agent tool that isn't offered over MCP. |
| L7 re-run race | The report's earlier "answered as the wait ended" path is gone with Q3's change. The races there now are covered by tests: two calls of the same write share one card and write once (`TestMCPWriteSameCallTwice`); a write that finished after its call stopped keeps its result for the same call again, once (`TestMCPWaitsKeepAResultNoCallGot`). |
| L8 flaky tests | See below. |

**L8, the tests that failed once under load.** The branch and its base (084b2f8) ran side by side, so each loaded the other: `TestALocalProvidersTokenIsReplacedAndRemoved` and `TestProjectSettingsShareSettingsFrame` 8 times each, and `TestCrashExport` 3 times with 5 kills each. None failed, on either side. Neither cause points at this branch:
- The settings tests' `settle` takes about 20 ms with no work posted as "settled". Under load a background read or save can take longer, so an assertion runs early. That holds on the base too, and the branch adds no background work to those screens (its Settings section reads only what is loaded).
- In `TestCrashExport`, each committed write now also calls the tables hook. That is in memory, after the commit, and the worker has no publisher, so it adds no I/O.

**Q3, the cause.** It wasn't a Claude Code timeout. The real run's transcript shows both failed calls returned Jenab's own text, "no one answered within 5 minutes, so the card was closed": the card waited its full 5 minutes unanswered, and the app then closed it. Claude Code waited the whole time. The user wasn't watching Jenab while the session waited on its own question to them, and each retry made a new card that also ran out.

**Q3, the fix.** The call still waits up to 5 minutes, but the card doesn't close when it stops waiting. It stays open for 30 minutes and is marked "<Client> has stopped waiting for this answer. It counts if <Client> asks for the same write again soon; until then nothing is written." The answer is recorded when the user gives it. The same call again then joins the card or picks up the answer. The write runs only inside a call (Once and Always run it, Deny returns the note), so the client always learns whether it happened. A write that finished after its call stopped keeps its result for the same call again, so a retry never writes twice. A different call makes a new card. Progress notifications weren't used: they only help clients that reset their timeout on progress, and they don't help when the user doesn't answer for a long time. So no helper session was needed.

## Review fixes, round 2 (Main-Session's review of c9ed05d)

| Item | Fix |
|---|---|
| M1 a later Once cancels an Always | At Standard or Auto, a Once given while an Always for its group is in force records no decision of its group (round 3 keeps the click under its own kind): the write runs and the Always stays (`recordAnswer` reads the level and the newest decision when the answer comes). A Deny still counts as the newest decision, and the card now says so: its Deny reads "Deny (ends the earlier Always)", and Why adds "Your Always for new rows is in force: Once keeps it, Deny ends it." At Strict the "Once (replaces the earlier Always)" label stays. Every card of a group now gets its options when it is drawn, not when it is made (`mcpWait.card`). That covers the level (Always is offered only below Strict, and `Answer` accepts only the options as drawn now) and whether an Always is in force. The cards follow a level set from the chat's chip (`ChatService.SetLevel` tells the waits), each recorded answer (the other cards of its group are drawn again), and (round 3) `Answer`, which reads the answered card's project live. Test: `TestMCPWriteLaterOnceKeepsAlways`. |
| M2 an answered card runs after the level changes | A call that runs under an Always drops the card or answer of the same call that no call waits for (`mcpWaits.forget`, round 3's `takeOver`). An answer a later call picks up must still hold: one given at another level than the project's now asks again, and so does an Always when a newer decision on its group exists (`LatestApproval`, a new store query; round 3 compares the row's ID). A Once answers its own write only, so a decision on another card doesn't undo it. Test: `TestMCPWriteStaleAnswerAsksAgain` (Always, then the call again under the Always leaves nothing; at Strict the same call shows a card and writes nothing; a Once, then a level change; an Always, then a Deny on a card of the group open since before). |
| M3 a dropped card with waiting calls | When a newer call of the same key finds the card changed (the project changed meanwhile), the old card is dropped and every call that waits for it ends at once. The text: "Not written: the project changed while this write waited for approval in Jenab, so a newer call of it shows a new card there. Call the tool again with the same arguments to wait for that card." A dropped card is marked gone: `leave`, `deliver` and `answer` arm no timer for it, and no call can claim its answer. Test: `TestMCPWaitsAskedAgain` (two calls on the old card both end, one card stays, the old card takes no answer and holds no timer, the new one writes once). |
| M4a a block in its first run | A tables event marks a block whose first run is on its way (no answer yet) with the tables written. When that run ends, the block runs again if its answer reads one of them. The run itself isn't stopped, so a burst during a slow first run doesn't restart it each time. Test: `TestStoresTablesDuringTheFirstRun` (a write to `prices` reruns the two blocks that read it once the run ends; a write to another table reruns nothing). |
| M4b views, triggers, cascades | Projects can't have SQL views, triggers or virtual tables (SPEC 2.2: "No triggers, SQL views or virtual tables in agent tables"). The schema guard refuses any migration that leaves one: `run.guard` in `internal/store/migrate.go` checks `sqlite_schema`, `sqlite_temp_schema` and `pragma_table_list`. Agent SQL is read-only on the guarded path, so it can't make one either. The one way a write reaches a table its SQL doesn't name is a foreign-key action. Those rows are in the event: `chunks` logs `l.cascade` with the written rows, and `entryTables` names both. So `Reads` against the event's tables misses nothing. |
| Low canonical arguments | The call's key holds the arguments as JSON values: sorted keys at every level, spaces gone, each number spelled one way (an integer in digits, else the shortest float). A retry that reorders keys or writes `1.0` for `1` joins its card or picks up its answer. An insert's card still shows the rows as the first call spelled them; two calls are the same write when their keys match and the card names the same table and project (`prepared.same`). Tests: `TestMCPCallKeyCanonical`, `TestMCPWriteRetrySpelledAnotherWay`. |
| Low answer race | `answer` marks the card as being answered and stops its timer under the same lock that takes it off the list. The timer skips a card being answered, and the hold starts again once the answer is set. Test: `TestMCPWaitsAnswerBeatsExpiry` (recording the answer takes longer than the hold; the call again still gets the Once). |
| Low merge3 null entry | A map key that the settings now lack, and that the UI left as it read it, stays removed: no null entry. A key the UI changed still takes the UI's value. Test: `TestMergeSettings` (an `llm.models` key removed meanwhile while the UI changed another). |
| Low held entries | Kept: an answered card, or a result no call got, waits 30 minutes for the same call outside the caps. The caps count the cards on show, and each held entry goes after 30 minutes or when the same call takes it. |
| L8 | See below. |

**L8, round 2.** On the branch, with this round's changes, `-count=10` under `-p 2` load. The load was the whole short suite (`go test -p 2 -short ./...`), running beside the three tests at the same time. `TestALocalProvidersTokenIsReplacedAndRemoved` and `TestProjectSettingsShareSettingsFrame` passed 10 of 10 each. `TestCrashExport` passed 10 of 10 with the default 5 kills each: 5 to 10 complete exports checked per run, and 3 to 5 stopped by a kill. The suite beside them passed too. No failure, so the earlier one-off failures still point at timing under load (round 1's notes), not at this branch.

## Review fixes, round 3 (Main-Session's review of d2ebd9d)

This round changes three round-2 fixes, and the round-2 rows above say where. A Once that keeps an Always is now recorded under its own kind (L4); `forget` became `takeOver` (L3); `Waiting` no longer reads every card's project (L6).

| Item | Fix |
|---|---|
| M1 a card left the UI on a refused answer | The UI drops a card after a refused answer only when the app says it is gone (`KindNotFound`). For any other error it keeps the card, shows the error, and reads the list again from `Waiting()`, so the card shows the options it has now. The app's text when the options changed is "The approval level or an Always changed since this card showed; choose again." Test: `TestStoresMCPAnswerRefused` (`KindInvalid`: the card stays and is drawn again with one option; `KindNotFound`: it goes, with no read). |
| M2 a first-run block that failed | When a page's first run ends, a block that was in that run while a table was written runs again if it reads a written table, or if it failed. A block that failed has no `Reads` when its table was just made or changed. Test: `TestStoresTablesDuringTheFirstRun`, a new case where one block fails with empty `Reads` and a write to another table reruns just it. |
| M3 tests for M4b | `TestOnTablesNamesCascades` (new, `internal/store/tableshook_test.go`, the first direct test of `OnTables`): deleting a parent row that cascades to a child names both tables, the undo (`UndoChange`) names both, and a write that reaches nothing else names only its own table. `TestMigrateGuard` gains a virtual table (`CREATE VIRTUAL TABLE vt USING fts5(a)`, refused as "vt is a virtual"). |
| L1 exact staleness | A held Always counts while its own row is the newest decision on its group: `stale` compares the newest row's ID (`LatestApproval`) with the card's ID, under which the Always was recorded. It no longer compares times, so a decision in the same millisecond counts as newer. An Always that failed to record is stale too. Test: `TestMCPWaitStaleByRow`. |
| L2 the level between `orch.SetLevel` and the waits | `Answer` reads the card's project live (its level, and whether an Always for the group is in force) before it checks the option. If that draws other options than the list last showed, the answer is refused with the text above, and the list is sent again. So a click on a card drawn at another level, or before an Always changed, never passes. That includes the round's example: a card drawn at Strict and clicked after a quick return to Standard is refused, and the user sees the Standard card. The chip still tells the waits right away; this covers the gap between the two, and changes made any other way. Test: `TestMCPWriteLaterOnceKeepsAlways` sets Strict on the project behind the waits' back. The Once then gets the refusal, the list shows no Always, an Always is refused, and the Once on the card as it is now goes through. |
| L3 a write could run twice | When a call runs under an Always, it takes over the open card or held answer of the same call (`takeOver`, which replaces `forget`): the card goes, and the calls that wait for it get this call's result. Round 4 corrected this (M-A, L-A, L-B below). As first written, a run already under way, or an answer being given, could still let the write run twice, or run after a Deny. Test: `TestMCPWriteAlwaysTakesOverACard` (one call waits on its card, an Always comes from another card, the same call again runs once, both calls get the same result, the old card takes no answer, nothing stays). |
| L4 audit of a Once under an Always | The click is recorded under the kind `<group kind>:once_kept` (such as `mcp_rows:once_kept`), with the card's ID, answer `once`, and the note "Once while an Always was in force; the Always stays." `Approved` and `LatestApproval` read one kind exactly, so the Always stays the newest decision of its group. Test: `TestMCPWriteLaterOnceKeepsAlways` checks the two rows. |
| L5 canonical key edges | `-0`, `-0.0` and `0` share a key; `-1` and `1` don't (test). The comment on `canonNumber` says the rest. A float past float64's precision shares a key with its nearest float64, which is the value the write would store. Strings compare as sent, so NFC and NFD text get two cards. Arguments that aren't valid JSON keep their raw text, and the tool refuses them. |
| L6 `Waiting` opened every project | Removed. `Waiting` only lists. The cards follow the chip's level changes and recorded answers as they happen. `Answer` reads only the answered card's project (L2), and a refusal sends the corrected list. |

## Review fixes, round 4 (Main-Session's review of f8fb6c2)

| Item | Fix |
|---|---|
| M-A `takeOver` ran a write twice | When a call already runs the card's answer (`claimed`), a call under the Always joins that run: it counts as a caller and waits for `fin`, then gets the same result. If its context ends first, it leaves as `ask` does. Only with no card or answer of the same call does it run on its own. Test: `TestMCPWaitsTakeOverJoinsARun`: an Always is answered, the waiting call's run is held mid-write, and an identical `takeOver` joins it. There is one write, both calls get "written always", and the write never starts twice. |
| L-A a Deny at the moment of a take-over | `takeOver` leaves a card that is being answered (`answering`) and reports that the call must ask. The call goes through `ask`, joins the card, and gets the user's answer, so a Deny wins. The doc comment says so. Test: `TestMCPWaitsTakeOverWaitsForAnAnswer` holds the Deny's record open, the take-over declines, the call joins, and it gets "denied" with nothing written. |
| L-B a held Deny whose record failed | A Deny held for the call is that call's answer when an Always takes over. The run gets the Deny and returns the denial, and nothing is written, even when the Deny's record failed and the Always is still the newest decision. All writes now share one answered-write function, for `ask` and `takeOver`. Test: `TestMCPWaitsTakeOverKeepsAHeldDeny` (a record hook that stores nothing, then a take-over returns "denied", writes nothing, and nothing is held). |
| L-C answers checked against options the user never saw | Each card has a `Version`, from 1, which goes up whenever its drawn options change: a level change, an Always in force or not, or the live read in `Answer`. The UI sends back the version of the card it drew (`MCP.Answer` reads it from its list; `MCPAPI.Answer` and `MCPService.Answer` take it). `Answer` refuses a different version with "choose again", and the UI then draws the card anew (round 3's M1). A version of 0, used in tests, checks only the live read. Tests: `TestStoresMCPAnswerSendsTheVersion` (the state layer sends the drawn version); `TestMCPWaitsAnswerChecksTheVersion` (a level change the waits heard of before the click counts a version, an answer to the old version is refused, the new one goes through, and a list with no change counts none). |
| L-D one integer, two keys | An integral number keys as its exact digits, however it is spelled (`big.Rat`): `1e20`, `1.0E+20` and `100000000000000000000` share a key, and `100000000000000000001` has its own. The float parse comes first, so a huge exponent can't build a huge number, and a number past float64's range keeps its spelling. Test: `TestMCPCallKeyCanonical`. |

## Review fixes, round 5 (Main-Session's review of c02c5c3)

| Item | Fix |
|---|---|
| M1 a panic in a write left its call key stuck | Every claimed write, in `ask` and in `takeOver`, now runs through `finish`. If the write panics, its deferred recover sets the result to "<tool> failed inside Jenab; the app's log has the details. Check with the read tools what it changed before calling again." It then closes `fin`, drops the entry so the key is free, and panics again. `Call`'s recover still logs the panic and returns its tool-boundary error. A call that joins a run under an Always now waits `approvalWait` at most, then returns "Not written yet", as `ask` does. Tests: `TestMCPWaitsPanicInAWrite` (the running call's panic goes on up, a joined call gets the failure instead of hanging, nothing stays, and the next identical call asks afresh and writes) and `TestMCPWaitsTakeOverJoinWaitsAtMost` (the joiner returns `errStillWaiting` and the run still finishes once). |
| L1 `answering` always ends | `answer` ends `answering` in a `defer`: it sets the answer, closes `answered` and starts the hold, even if recording the answer panics. A comment where `answering` is set states the rule: every refusal comes before that line. Test: `TestMCPWaitsAnswerEndsOnAPanic` (the record hook panics, `answered` is closed, `answering` is false, and the call again gets the answer). |
| L2 version 0 from the UI | `MCP.Answer` no longer sends an answer for a card its list doesn't have. It shows "This card isn't shown as it is now; choose again." and reads the list again, so version 0 only comes from tests. Test: `TestStoresMCPAnswerUnlistedCard`. |
| L3 a held Deny in `takeOver` | Kept. The comment now says that a held Deny isn't checked for staleness as an Always is: a Deny that an Always came after still refuses that one call, which fails safe, and the next call runs under the Always. |
| L4 tiny floats | `canonNumber`'s comment now says that `1e-400` reads as 0 and keys as "0", and that floats which round to the same float64 share a key. |

## What changed

**Store** (`internal/store`)
- `tableshook.go`: `ProjectDB.OnTables` calls back after commit with the user tables a change touched:
  - row writes, through `chunks`, now `doThen`;
  - `Undo` and `UndoChanges`;
  - `Migrate`, from its steps' tables.
  Internal tables are left out.
- `approvals.go`: `LatestApproval(ctx, kind, target)`, the newest decision, with its ID and time.
- `changelist.go`: `ChangesFrom(ctx, kind, max)` lists changes by source kind (`mcp`), newest first.
  - It uses the source index's range, `source >= 'mcp:' AND source < 'mcp;'`.
  - Row counts come from the change rows, or from the counts the cleanup kept.
  - `Undos` is the length of the undo chain: odd means undone.

**Project and app events**
- `project.TablesChanged` and `Publisher.Tables`.
- New app events: `project:tables`, `mcp:waiting` and `app:projects`.

**Settings** (`internal/config`)
- `mcp_writes` is a list of project IDs, `[]` by default.
- `mcp_create_projects` is `false` by default.
- Both are in `default.yaml` with comments; `Settings.MCPWritesOn(id)`.

**MCP server** (`internal/mcpserver`)
- `Tool.Writes` and `Tool.Replaces`; `WriteTools` and `IsWrite`.
- Write tools get annotations: not read-only, destructive when they can replace something, not idempotent, closed world.
- A write call's bridge timeout is `CallTimeout + ApprovalWait`, 5 minutes more.
- Each write tool's description says the user approves it in the Jenab app, and that a call with no answer in time can be made again with the same arguments.
- **Two read tools added beyond the ticket:** `config_guide`, the YAML guide the agent's prompt carries, and `validate`. Main-Session accepted them.

**Agent tools** (`internal/tool`)
- `tool.Result.Change` gives the change ID.
- Exported `CheckInsert` and `CheckConfig` run insert's and save_view/save_page's checks without writing, so every check fails before a card shows.

**App** (`internal/app/mcpwrite.go`, `mcp.go`)
- **Order of a write:**
  1. the project's switch;
  2. the tool's checks;
  3. a no-op ends here (the same YAML, or the same memory);
  4. the level, then an earlier Always for the write's group: it counts only at Standard or Auto, and only for that client name in that project;
  5. the card, or the open card of the same call, or its answer if that still holds;
  6. the answer is recorded as soon as it is given (below Strict, a Once while an Always is in force is kept under `<kind>:once_kept`, so the Always stays the newest decision);
  7. the switch is checked again;
  8. the write runs, in the call that waits or in the same call made again.
- **The card:**
  - Ask names the project.
  - Why is "An app that calls itself <Client> asks, over MCP."
  - Risk says the agent may have read web pages or files, and how to undo.
  - Details: inserts show their rows as JSON lines; views and pages show their YAML; memory shows Now and After; create_table shows the columns, key, unique sets and SQL.
- **create_table** builds a `create_table` migration step. It runs `Migrate` with `Try` for the problems (an error lists them all), then with `Planned`. No model is involved.
- **create_project** refuses a name that exists (any case), before the card and again after the answer. After the card it creates the project, turns its writes switch on, and records the approval in the new project.
- **The UI's own API, not offered over MCP:** `Waiting`, `Answer`, `Changes` and `Undo`.
  - `Undo` refuses a change that isn't from MCP, and a migration.
  - A conflict reads "This was changed again since…".

**Native UI** (`internal/native`)
- **State** (`state/mcp.go`):
  - the waiting cards, Deny notes and answering flags;
  - the changes per project, with undo and redo;
  - a notification for each new card while the window isn't active;
  - `OpenPages.TablesChanged` reruns the blocks that read a written table, once per burst;
  - `Settings.Edit` saves only what changed (`SaveChanges`), and `app:projects` reads the settings again.
- **Shell** (`shell/mcp.go`): the card over the main area, with an "N more waiting" line, and a line when no call waits for it. The rail's Waiting inbox counts and lists MCP cards.
- **Settings › General**: the per-project switches and the create switch. The read setting's text now says other apps "change nothing unless you let them below".
- **Project settings**: the "Changes from other apps" section (`projects/changes.go`).

**Bench and probe**
- `cmd/desktop/bench_mcp.go` (bench build only) adds `GET /mcp`, `POST /mcp/answer`, `POST /mcp/changes` and `POST /mcp/undo`. They go through the UI store as the buttons do.
- `cmd/jenab-mcp-probe` gains a `writes` step, and `hold` gains `-writes`. While holding, `hold` writes the bench port and token to `bench.json` in the scratch home and deletes it at exit.

## Decisions to review

- **The writes switch lives in `config.yaml`** as a list of project IDs, not in each project. It is the app's own permission for other apps, next to the read setting.
- **Once at Strict revokes an earlier Always.** The newest decision for a group counts. Kept, and the card says so. Below Strict a Once while an Always is in force is recorded under its own kind (`…:once_kept`), so it can't end the Always; a Deny does, and its label says so. An answer is checked against the card's project as it is at the click: a card drawn before a level or Always change is refused with "choose again", and drawn anew.
- **A held Once survives decisions on other cards.** It answers its own write only. A held Always counts only while no newer decision on its group exists, and any held answer only at the level it was given at.
- **Always is keyed on the client's own name.** Any app on the computer can give any name; the option and the card say "apps that call themselves …".
- **A card outlives its call.** It stays 30 minutes, so a user who answers late still gets the write, the next time the app makes that call.
- **Forms and the agent use the tables event too.** Forms keep their own `written` call, which reruns their page at once; the event's run, 250 ms later, reruns only the blocks that read the table written.
- **The scenario's views read open as "deadline empty or today or later".** A row with no deadline ("Open until filled") counts as open.
- **Change-list counts.** For a saved view, page or memory section, `ChangeEntry.Inserted` is 1 (its config or memory row). The list's text ignores counts for those targets.

## Tests

All new tests pass, and they passed 3 runs in a row (`-count=3`):
- **`internal/app/mcpwrite_test.go`:**
  - switch off, with the clear text;
  - the wait limit: the card stays, the same call joins it, an answer given while no call waits is recorded at once and runs in the next same call, once; Once is then used up;
  - a card no call waits for goes after the hold time;
  - a cancelled call leaves its card, and its Deny reaches the same call again;
  - two calls of the same write share one card and write once;
  - a result that finished after its call stopped is kept for the same call, once;
  - the caps (8 per client, 16 in all);
  - Always covers its group only; the Strict card says it replaces the Always;
  - create_project checks the name again after the answer;
  - `config_guide` names only tools offered over MCP;
  - Once, with nothing written while waiting, the change list and the approval record;
  - Deny, with the note;
  - Always covers only that client in that project; Strict offers no Always; Auto asks;
  - checks before the card;
  - Undo from the list: undo, redo, a conflict after a later change, and a user change refused;
  - every write kind, including create_table with a unique violation, refusing to undo a migration, and undoing a page replace;
  - create_project;
  - the tables event.
- **`internal/app/mcpwait_test.go`** (round 2):
  - a later Once keeps an Always; the other card's Deny label; a card made at Standard drawn at Strict offers no Always and refuses one; at Strict a Once replaces the Always;
  - stale answers ask again: a write under an Always leaves nothing behind, then Strict shows a card; a Once, then a level change; an Always, then a Deny on another card of the group;
  - a newer call with a changed card ends the calls on the old card at once, and the old card holds no timer and takes no answer;
  - the answer beats the card's timer;
  - (round 3) a held Always is stale by row, not time; an Always takes over the open card of the same call, which writes once; a click on a card whose options changed is refused, and the click under an Always is recorded;
  - (round 4) a take-over joins a run under way, waits for an answer being given, and keeps a held Deny; an answer to an old card version is refused; one integer spelled two ways has one key;
  - (round 5) a write that panics frees its key and fails its joined calls; a joined call waits at most approvalWait; an answer whose record panics still ends;
  - the call key compares JSON values; a retry spelled another way picks up its answer.
- **`internal/app/mcpphd_test.go`** runs the PhD tracker through the SDK client and bridge, on the synthetic pages `internal/app/testdata/phd/listing-1.html` and `listing-2.html`, with a made-up site:
  - 10 cards;
  - 10 rows, then exactly 1 on the re-run (though another item's link and title changed), then 0, keyed on `key`;
  - the page's counts as of today;
  - the field and deadline filters (3 Engineering rows; 4 rows due by 2026-12-31);
  - 9 changes in the list.
- **`internal/app/settings_merge_test.go`:** the review's sequence (the UI reads the settings, Claude creates a project over MCP, the user changes the theme without reading them again: the project's switch stays), and the merge rules, including a map key removed meanwhile.
- **`internal/native/state`:** an edit keeps a change made outside the UI; `app:projects` reads the settings again.
- **`internal/viewrun`:** a block's `Reads` name its query's and its filters' tables.
- **`internal/native/state/mcp_test.go`:**
  - an open page reruns only the blocks that read a written table, nothing for another table or project, once after a burst, and stays open;
  - a write during a page's first run reruns, once that run ends, only the blocks that read the table written, or that failed;
  - a refused answer keeps its card and reads the list again, unless the card is gone;
  - an answer sends the version of the card as drawn; a card the list doesn't have isn't answered;
  - notifications are sent once, and not while the window is active;
  - the Deny note;
  - the change list reloads after a write, and undo calls through.
- **`internal/store`:** `OnTables` names the tables a cascade reached, and their undo; the schema guard refuses a virtual table.
- **`internal/native/projects/changes_test.go`:** the list's wording, and why a new table has no Undo.
- **Updated:** `mcpserver` tool-list and annotation tests, `TestMCPReadTools`, `TestMCPLive`, and the project manager's recorder.

**Hand-back checks, all passing:**
- `go build ./...` and `go vet ./...`, with and without `-tags bench` for `cmd/desktop`;
- `GOMEMLIMIT=1500MiB GOPROXY=off go test -p 2 -short ./...`;
- gofmt on the committed files.

## Live checks (bench build, scratch homes in the temp folder)

| Check | Result |
|---|---|
| Probe `-step seed,writes` | The card showed in the window (picture saved). Once wrote the row: 4 rows became 5. Deny with a note returned "Not written: the user denied it in Jenab. Their note: not this one". The change list held 1 change. Undo through the list's path brought the table back to 4 rows, and the list then said Undone. |
| Claude Code on Haiku (`claude-haiku-5-5`, desktop app session; the user asked for it) | The server was added at local scope only, in a scratch folder, with the scratch home in `-e`; it showed Connected. Synthetic prompt; the listing pages were read from local files; no web access. **25 turns** (model requests), 15 MCP tool calls, no errors. 10 cards, each answered Once, through the bench store route. The helper built: the project, the table, 10 rows, five views (they validated on the first save), and the `phd` page. The re-run inserted only "Marine Robotics". `read_page`: 10 open, 3 closing within 14 days, 11 in the table. Facts the listing didn't give: one deadline ("Open until filled") and one funding line. Afterwards the server was removed (`claude mcp remove -s local`), the helper archived, and the scratch app quit. |
| Probe `-step seed,retry` (review fix Q3; added to the probe, not in `all`) | Through the real bridge and bench app, with the window hidden so no one answered by hand. After the app's full 5 minutes the insert returned "Not written yet: …", and the card stayed, with `detached: true`. Once was then answered with no call waiting, and the table still had 4 rows. The same call again returned "Inserted 1 row" (5 rows) and showed no new card. The same call yet again showed a new card; Deny with a note returned the note, and the table stayed at 5 rows. The window was hidden, so its picture is black: the card's "stopped waiting" line wasn't seen on screen, only in the code and the state. A first try was spoiled: the card showed in the window and was answered by hand within 6 seconds (recorded `once`, source `user`), so the probe now hides the window. The probe also had to learn to wait for a write longer than 2 minutes, and the bench `/mcp` route now reports `detached`. |
| Clicks in the built app | Undo in the change list, by a real click: the row shows "Undone" with Redo, a toast says "Undone: Added 1 row in opportunities", and the table went from 11 to 10 rows. Three cards were answered by hand in the window with "Always for <client> in this project", recorded with source `user`. One Always was for `claude-code` in Coins: a later Coins insert from that client went through with no card, while the same client in "PhD opportunities" still got a card. A first click of mine aimed at "Once" missed, because the create-project card has no Details row. |

## Scope 8: the real run

Steps for the user to run:
1. Build the app from this branch (a normal build, not bench).
2. Quit the usual Jenab from the tray, and start the branch build.
3. In Settings › General, turn on reading over MCP and creating projects over MCP.
4. Add the server with the command from the "Add to Claude Code" row.
5. Start Claude Code and paste the prompt below.
6. Answer each card in Jenab.

The prompt below is the one updated after the review (the `key` column). The real run used the earlier one, with `link` as the unique column.

The prompt:

> Use the jenab MCP tools, and WebFetch only for the one page below.
> 1. Fetch https://www.globalsouthopportunities.com/2026/11/27/international-66/ and list every opportunity on it. For each one, note the title, institution, country, field, degree, funding, deadline (as YYYY-MM-DD) and its link. Leave out any fact the page doesn't give, and tell me which facts were missing and for how many items.
> 2. Call create_project with the name "PhD opportunities".
> 3. Call create_table in that project for a table named opportunities with these columns: id INTEGER as the primary key; key TEXT NOT NULL, unique; title TEXT NOT NULL; institution TEXT; country TEXT; field TEXT; degree TEXT; funding TEXT; deadline TEXT; link TEXT; first_seen TEXT NOT NULL.
> 4. Insert the items, with today's date as first_seen, at most 50 rows a call. Make each item's key from its title and institution: lower-case, every run of characters that aren't letters or digits made one space, trimmed, then joined as "<title> at <institution>". Leave link empty when the item has no link of its own.
> 5. Read config_guide, then save these views: open_count (a stat counting the open ones: deadline empty or today or later); closing_soon (a table of those due in the next 14 days); open_by_country and open_by_field (bar charts of the open ones); opportunities_table (all of them, with a field select filter and a "deadline by" date filter). Then save a page "phd" titled "PhD opportunities" that shows all five, with the same two filters.
> 6. Call read_page for phd and tell me the counts it shows.
>
> Each write waits until I approve it in Jenab. Wait for it, and don't retry a write I deny.

After the run:
- remove the server;
- turn the switches off if wanted;
- start the usual Jenab again. It lists `mcp_writes` and `mcp_create_projects` as unknown settings and ignores them.

**How it ran:** the user did steps 1 to 4. The Claude Code session was started from this session at the user's request: `claude-haiku-5-5`, 21 turns, in a scratch folder with the server at local scope. The user answered each card in Jenab. The prompt was the one above, plus a step 7 to refetch the page and insert only new items. Afterwards the server was removed with `claude mcp remove -s local`.

**What was created** in the user's Jenab:
- the project "PhD opportunities";
- the table `opportunities`, with columns as specified and `link` unique;
- 9 rows, all with first_seen 2026-12-07;
- the views `open_count`, `closing_soon`, `open_by_country`, `open_by_field` and `opportunities_table`;
- the page `phd`.

**Tool calls:**
- The first `create_project` was refused with the switch-off text, because the create switch wasn't on yet.
- After the user turned it on, two `create_project` calls returned Jenab's own "no one answered within 5 minutes" text: each card waited unanswered and was closed. The third was approved. (The review fixes keep the card open instead; see Q3 above.)
- Every later write was approved on the first call: the table, one insert of 9 rows, 5 views and the page.
- `config_guide`, `read_page` and `query` returned ok.
- The re-run inserted nothing.
- The session had no WebFetch tool, so it read the page through a web-fetch subagent.

**Counts from `read_page`:**
- 6 open;
- 4 closing within 14 days;
- open by country: 6, all "(not given)";
- open by field: 4 "(not given)", 1 Biosciences, 1 Economics;
- 9 rows in the table.

**What the site didn't give:**
- The page is one long post of about 60 to 70 items, PhD and others. Only the 9 labelled PhD went in; three non-PhD items were left out (a DTP, an MPH/DrPH fellowship and a general scholarship).
- **No link per item.** Each row's `link` is the page URL plus `#` and a slug of its title, which the user agreed to. These anchors were made up and not checked against the page.
- **Missing facts** for the 9 items:
  - country, funding and institution: missing for all 9 (several titles name an institution);
  - field: missing for 5;
  - deadline: missing for 1;
  - degree: given for all.
- One item's deadline differed between the two fetches (empty, then 2026-12-01, which is already past). It was left empty.

**Findings for Main-Session:**
- **Real listing pages may not have a stable key.** The user's real project keys `opportunities` on `link`, and its links are made-up anchors built from titles. Tables can't be changed over MCP, so a re-run that words a title differently adds a duplicate. What the user can do:
  - ask the agent in a Jenab chat to add a `key` column (filled from title and institution), make it unique, and drop the unique rule on `link`; then re-runs compare keys, as the updated prompt does;
  - or keep `link` and tell the client, on each re-run, to compare titles and institutions rather than links before it inserts;
  - or remove the duplicates by hand from the table when they show up.
- **The create card ran out twice.** The cause was Jenab's own 5-minute wait, not Claude Code: see Q3 above for the cause and the fix.

## Notes and limits

- Page filters reach only the views that declare the same params. In the scenario only the table has them; the stat and charts ignore them.
- A write's call waits up to 5 minutes, and the bridge's timeout covers that. A client with a shorter tool timeout gives up first; the card stays, and the same call again gets the answer.
- Answered cards and results no call got wait 30 minutes for the same call, outside the caps, which count only the cards on show.
- The probe's bridge client reads one reply at a time, so the `writes` step calls nothing else while a write waits.
