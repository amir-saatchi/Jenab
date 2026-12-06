# TASK-086 — Jenab as an MCP server: writes with approval in the app
**Type:** Task
**Status:** Open
**Gate:** 3
**Needs:** TASK-085

## Goal
An outside agent can change a project over MCP, but only as SPEC 8.12's write rules allow: the user approves in Jenab, never over MCP, and can undo each change. SPIKE-049 tried one `insert` and found the rules a build needs ([report](reports/SPIKE-049-report.md), "Writes").

## Scope
1. **The tools:** `insert`, `update_memory` (with `expected_revision`), `save_view` and `save_page` (with `revision`). They run through the agent's own tools, with the agent's limits. Nothing else writes.
2. **Source:** `mcp:<client>` (2.5), from the client's name in source-ID form. One call is one change with its own change ID.
3. **Approval outside a chat:** the approval card (8.8) in the app for the first write from a client in a project, with a desktop notification and the badge rules.
   - Options: *Once*, *Always for <client> in this project*, *Deny*.
   - The call waits with no transaction held. After 5 minutes it returns an error that says the write waits for approval in Jenab.
   - Every outside write counts as after untrusted content: Auto never approves it by itself, Strict asks for each one.
   - No MCP tool can answer, list or change approvals. `_jenab_approvals` records the answer with source `user`.
4. **Undo:** a per-project list of changes from other apps, by client and time, each with *Undo* through `UndoChange`, with the usual conflict rules.
5. **Live updates:** a "tables changed" event from the store, so open pages that read a changed table refresh. Forms and the agent use the same event.
6. **The switch:** writes have their own switch per project, off by default, under the read setting of TASK-085.
7. **Tests:**
   - A write waits for approval and goes through after *Once*.
   - *Deny* refuses it.
   - *Always* covers the next write from that client in that project only.
   - The wait limit returns its error.
   - *Undo* from the list reverts the change.
   - An open page refreshes after an outside write.
   - The switch off refuses writes with a clear text.

## Rules
As TASK-085: only scratch data folders, no model requests without asking, no edits to `Docs/`, and the repo is public.

## Done when
- Claude Code writes to a scratch project through the built app. Each write is approved in the app, shows in the list of changes from other apps, and can be undone from there.
- The tests above pass.
- A report at the branch root, `TASK-086-report.md`.
