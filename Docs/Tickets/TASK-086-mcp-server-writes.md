# TASK-086 — Jenab as an MCP server: writes with approval in the app
**Type:** Task
**Status:** Done
**Gate:** 3
**Needs:** TASK-085

## Goal
An outside agent can change a project over MCP, but only as SPEC 8.12's write rules allow: the user approves in Jenab, never over MCP, and can undo each change. SPIKE-049 tried one `insert` and found the rules a build needs ([report](reports/SPIKE-049-report.md), "Writes").

**The user's case (2026-12-06):** Claude builds and keeps a tracker of PhD opportunities from a listing site, with a dashboard, entirely through MCP:
- it creates the project and its table;
- it reads the site with its own web tool;
- it adds the opportunities it hasn't stored yet;
- it builds views and a dashboard page.

Jenab doesn't fetch pages for the outside agent.

## Scope
1. **The tools:** `insert`, `update_memory` (with `expected_revision`), `save_view` and `save_page` (with `revision`). They run through the agent's own tools, with the agent's limits.
   - Also `create_project(name)` and `create_table(name, columns)` (SPEC 8.12). A new table gets column types, NOT NULL, keys and a unique column.
   - `create_table` goes through the same checks and migration path as the schema agent's changes (8.2, 2.2). Find that path in the code and use it without a model: write down what it needs, and if it can't be used without one, stop and say so in the report.
   - Both ask every time, with no *Always*. A new project created over MCP gets the reads setting of TASK-085 and the writes switch on, since the user approved its creation.
   - Nothing else writes: no changing or dropping tables, no pipelines.
2. **Source:** `mcp:<client>` (2.5), from the client's name in source-ID form. One call is one change with its own change ID.
3. **Approval outside a chat:** the approval card (8.8) in the app for the first write from a client in a project, with a desktop notification and the badge rules.
   - Options: *Once*, *Always for <client> in this project*, *Deny*.
   - The call waits with no transaction held. After 5 minutes it returns an error that says the write waits for approval in Jenab.
   - Every outside write counts as after untrusted content: Auto never approves it by itself, Strict asks for each one.
   - No MCP tool can answer, list or change approvals. `_jenab_approvals` records the answer with source `user`.
4. **Undo:** a per-project list of changes from other apps, by client and time, each with *Undo* through `UndoChange`, with the usual conflict rules.
5. **Live updates:** a "tables changed" event from the store, so open pages that read a changed table refresh. Forms and the agent use the same event.
6. **The switch:** writes have their own switch per project, off by default, under the read setting of TASK-085. `create_project` has its own app-wide switch next to it, off by default.
7. **The scenario:** `scenarios/` or a test plays the user's case against a local copy of a listing page. Use `cmd/jenab-fakesite` or a fixture; never the live site in tests. The steps:
   - create the project `PhD opportunities` and a table `opportunities` (title, institution, country, field, degree, funding, deadline, link unique, first_seen);
   - insert the listed items;
   - save views and a dashboard page: open opportunities, those closing within 14 days, counts by country and field, and a table with filters for field and deadline;
   - run again with one item added to the copy, and check that only that one is inserted.
8. **The real run, with the user:** at the end, with the user present to approve each card in their own Jenab, Claude Code (a helper session, as in TASK-085) builds the tracker from the real listing page the user gave: https://www.globalsouthopportunities.com/2026/11/27/international-66/.
   - Only after the scratch runs pass, and only when the user says go.
   - The session prepares the steps and the prompt; the user starts and approves it.
   - Record what was created, the counts, and anything the site didn't give.
9. **Tests:**
   - A write waits for approval and goes through after *Once*.
   - *Deny* refuses it.
   - *Always* covers the next write from that client in that project only.
   - The wait limit returns its error.
   - *Undo* from the list reverts the change.
   - An open page refreshes after an outside write.
   - The switch off refuses writes with a clear text.

## Rules
As TASK-085: only scratch data folders (the real run of scope 8 is the one exception, with the user present), no model requests without asking, no live third-party pages in tests, no edits to `Docs/`, and the repo is public.

## Done when
- Claude Code writes to a scratch project through the built app. Each write is approved in the app, shows in the list of changes from other apps, and can be undone from there.
- The PhD scenario passes on the local copy: project, table, rows, views and dashboard, with a re-run that adds only the new item.
- The real run is done with the user, or the report says why it waits.
- The tests above pass.
- A report at the branch root, `TASK-086-report.md`.

## Result
Done on 2026-12-07. Report: [TASK-086-report.md](reports/TASK-086-report.md).

- **Built:** the write tools `insert` (at most 50 rows a call), `update_memory`, `save_view`, `save_page`, `create_project` and `create_table`, plus the read tools `config_guide` and `validate`. Each write is one change with source `mcp:<client>`.
  - `create_table` builds a `create_table` migration step and runs `Migrate` with `Try`, then `Planned`, with no model. The schema guard now also refuses views, triggers and virtual tables.
  - The approval card shows over every screen, with Always groups `mcp_rows`, `mcp_memory` and `mcp_views`, worded "apps that call themselves <Client>". The create tools offer Once or Deny only.
  - A call waits 5 minutes, then returns "Not written yet"; the card stays 30 minutes, and the same call again joins it or picks up its answer. The write runs at most once, also when an Always takes over, when the write panics, or when two identical calls race. Caps: 8 cards per client, 16 in all.
  - Cards carry a version: an answer to options the user no longer sees is refused with "choose again".
  - *Project settings → Changes from other apps* lists each change with Undo or Redo.
  - The `project:tables` event reruns only the page blocks that read a written table, foreign-key cascades included.
  - Settings: `mcp_writes` (project IDs) and `mcp_create_projects`, both off by default; the settings screen saves with a three-way merge.
- **Scenario:** `internal/app/mcpphd_test.go` builds the PhD tracker through the SDK client and the bridge, on synthetic listing pages in `internal/app/testdata/phd/`: 10 rows, then 1 on the re-run, keyed on a folded title and institution.
- **Live checks** on a bench build in scratch homes: the probe's `writes` and `retry` steps; Claude Code on `claude-haiku-5-5` built the tracker (25 turns, 15 tool calls) with each card answered; Undo and Always clicked in the built app.
- **The real run (scope 8)**, with the user answering the cards on 2026-12-07: Claude Code (`claude-haiku-5-5`, 21 turns) created "PhD opportunities", the table, 9 rows, five views and the `phd` page; a re-run inserted nothing.
  - The page gives no link per item and no country, funding or institution; the rows use made-up `#` anchors as `link`, which the user agreed to. The report lists what the user can do so re-runs don't add duplicates.
  - Two `create_project` cards ran out unanswered at 5 minutes; that led to the held-card design above.
- **Review:** six rounds. Fixed, among others: a later Once ending an Always; a stale answer running after a level change; a card hidden after a refused answer; a write that could run twice under an Always; a Deny that didn't stop a write in a race; a panic that left a call key stuck; first-run page blocks not rerun. Every Low point was fixed too.
- **Left for later:** a panic while recording an answer reaches the UI's caller, and the re-panic loses the original stack in the log. Scheduled tracking waits for pipelines (Phase 4).
