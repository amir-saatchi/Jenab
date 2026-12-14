# TASK-087 — Other apps over MCP: one setting and a permission level
**Type:** Task
**Status:** Done
**Gate:** 3
**Needs:** TASK-086

## Goal
After TASK-086's real run the user found the MCP settings confusing (a read switch, a writes switch per project and a create switch) and asked that an app they have allowed to use Jenab not need an approval for each write. They also asked to choose the level themselves, like the permission modes in Claude's apps (2026-12-11).

So other apps get one setting, *Off*, *Read only* or *Read and change*, and with *Read and change* a permission for changes: *Don't ask*, *Ask, allow Always* or *Ask every time*. SPEC 8.12 has the rules.

## Scope
1. **The setting:** `mcp: off | read | change` and `mcp_ask: never | always | every` in `config.yaml`, with `default.yaml` comments. `mcp_ask` defaults to `never`.
   - On first start, map the old keys: `mcp_server` off is `off`; on with an empty `mcp_writes` and `mcp_create_projects` off is `read`; any write switch on is `change`. Then remove the old keys, or keep them unread if removing isn't safe; say which in the report.
   - An older build reading the new file must not fail: it ignores unknown keys (check it).
2. **Settings → General:** one row, *Other apps (MCP)*, a three-way choice. With *Read and change*, a second choice under it, *Ask before changes*, with a one-line text for each option. Keep the command row and the pipe status. Remove the per-project writes list and the create switch.
3. **Project settings:** *Other apps can use this project*, on by default (`mcp_off`, a list of project IDs). Off leaves the project out of `list_projects` and refuses every tool call on it with a clear text.
4. **The permission in `internal/app/mcpwrite.go`:**
   - `never`: no card. The write runs after its checks, with source `mcp:<client>`, and shows in *Changes from other apps* with *Undo*.
   - `always`: TASK-086's cards as at the Standard level today, *Always* groups included.
   - `every`: TASK-086's cards with *Once* or *Deny* only. Earlier *Always* decisions aren't used, and aren't ended either: they count again under `always`. This replaces the Strict rule that a *Once* ends an *Always* (SPEC 8.8); keep that rule for anything else that uses it, and say in the report if nothing does.
   - The chat's approval level (Strict, Standard, Auto) no longer affects MCP writes. Remove the link from `ChatService.SetLevel` to the waits, and let a change of `mcp_ask` redraw the cards instead.
   - A change of the level doesn't answer a card already shown. Check that the card versions (TASK-086, L-C) still refuse an answer to options the user no longer sees.
   - `create_project` and `create_table` follow the same level; a project created over MCP needs no switch any more.
5. **Tool descriptions:** the write tools now say that, depending on the user's setting, Jenab may ask the user first, and that a call with no answer in time can be made again with the same arguments. The bridge lists them while the app is closed, so the text can't depend on the setting.
6. **Probe and bench:** update `cmd/jenab-mcp-probe` (`hold -writes` sets `change` and `never`, or takes the level) and the bench routes as needed.
7. **Tests:**
   - each level: `never` writes with no card and lists the change; `always` offers *Always*; `every` offers *Once* or *Deny* and ignores an earlier *Always*, which counts again under `always`;
   - the chat's level changes nothing for MCP;
   - the migration from each old combination;
   - a project turned off is missing from `list_projects` and refuses calls;
   - *Off* and *Read only* refuse writes with clear texts;
   - a card shown before a level change still needs an answer, and an answer to its old options is refused;
   - the PhD test runs under `never` with no cards, and under `always` as before.

## Rules
As TASK-086: only scratch data folders, no model requests without asking, no live third-party pages in tests, no edits to `Docs/`, and the repo is public. Don't launch the built app against the user's own data.

## Done when
- The one setting and the permission work in the bench build, with Claude Code (a helper session on a scratch home) writing under `never` with no cards and under `every` with a card per write.
- The tests above pass.
- A report at the branch root, `TASK-087-report.md`.

## Result
Done on 2026-12-14. Report: [TASK-087-report.md](reports/TASK-087-report.md).

- **The setting:** `mcp: off | read | change` (default `off`), `mcp_ask: never | always | every` (default `never`) and `mcp_off`. *Settings → General* has one row, *Other apps (MCP)*, with *Ask before changes* under it at *Read and change*. The per-project writes list and the create switch are gone.
- **Migration:** `config.MigrateSettings` runs before the settings load and removes the old keys; any write switch on gives `change`. An older build reads the new file with three "unknown setting" notes and MCP off. Tested on disk for each combination.
- **The permission:** `never` writes with no card and records no approval; `always` is TASK-086's cards; `every` asks with *Once* or *Deny*, recorded under `<kind>:one_write`. The chat's level no longer plays a part: `Settings.OnChange` redraws the cards.
- **Projects kept from other apps:** left out of `list_projects`, refused by name or ID; `create_project` doesn't reveal their names.
- **Live checks** in a bench build on scratch homes: the probe's `writes` step under `never` and `every`, the Settings screens, an older build reading the new file, and Claude Code on `claude-haiku-5-5` (with the user's OK) writing with no card under *Don't ask* and with Once or Deny cards under *Ask every time*.
- **Review:** one round. Fixed: `create_project` named a hidden project with its ID; the migration lacked an on-disk test; an open card could take a joining call's older mode; a `never` write read the approvals first. Kept, with reasons in the report: a running write keeps the mode it started with; stale `mcp_off` IDs aren't pruned.
