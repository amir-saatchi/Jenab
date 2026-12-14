# TASK-087 report: other apps over MCP, one setting and a permission level

Branch `claude/goofy-albattani-1dc078`, on top of 32e273c.

## What changed

**The setting** (`internal/config`)
- `mcp: off | read | change` (default `off`), `mcp_ask: never | always | every` (default `never`) and `mcp_off`, a list of project IDs (default `[]`). `default.yaml` has a comment on each. Values that aren't one of these are problems, and the default is used.
- `Settings.MCPOn()`, `MCPWrites()` and `MCPProjectOn(id)`.
- `mcp_server`, `mcp_writes` and `mcp_create_projects` are gone from the struct.

**Migration of the old keys** (`config.MigrateSettings`, called in `cmd/desktop` before the settings are loaded)
- While the file has no `mcp`, `decode` maps the old keys: `mcp_server` off (or missing, or not a bool) is `off`; on, with `mcp_writes` empty and `mcp_create_projects` off, is `read`; any write switch on is `change`. `mcp_ask` stays at its default, `never`.
- The old keys are no "unknown setting" problems.
- **Removed, not kept unread.** At the app's start, a file that has any old key is saved once: `mcp`, `mcp_ask` and `mcp_off` take the place of the first old key, with `default.yaml`'s comments, and the old keys go. The rest of the file, its comments and keys this build doesn't know stay. Every later save drops old keys too (`dropLegacy` in `SaveSettings`), so a file an older build wrote again is cleaned the next time.
- Removing is safe because an older build reads the new file without failing (checked below), and with no `mcp_server` it treats MCP as off, which fails closed. If an older build saves the file, it writes its three keys back with their defaults; this build then sees `mcp` and ignores them until its next save removes them.
- The bridge (`Jenab.exe mcp`) only reads the file, so it maps the old keys in memory, as the app does.
- A file that can't be read or parsed is left as it is.

**Settings → General** (`internal/native/settings/screen.go`)
- One row, *Other apps (MCP)*, a segmented choice: *Off*, *Read only*, *Read and change*. The row's text covers what reading and changing allow, *Undo*, and the project switch.
- With *Read and change*, *Ask before changes* under it, as three radios, each with its line:
  - *Don't ask*: "Changes run at once. You can undo each one in the project's settings."
  - *Ask, allow Always*: "Each change asks you here; Always lets an app's changes of one kind run without asking."
  - *Ask every time*: "Each change asks you here, with Once or Deny; an earlier Always isn't used."
- The pipe status and the *Add to Claude Code* command row stay, shown while the setting is *Read only* or *Read and change*.
- The per-project writes list and the create switch are gone.

**Project settings** (`internal/native/projects/settings.go`)
- *Other apps can use this project*, a switch in *General*, on by default; off adds the project's ID to `mcp_off`. The page reads the settings if the shell hasn't yet.
- Off leaves the project out of `list_projects`. A call that names it, by name or ID, gets: "Jenab doesn't let other apps use this project: the user turned off "Other apps can use this project" in its settings. Leave it alone, or ask the user to turn that on in Jenab, under the project's settings; then call the tool again."
- A call with no project name uses the one project other apps may use. When two projects share a name and one is kept from other apps, the name finds the other.
- With every project kept from them, `list_projects` says "There are no projects other apps may use: the user keeps each one from them in Jenab."

**Refusals** (`internal/app/mcp.go`)
- *Off*: the app has no pipe, as before. A call that still reaches the app (a race with the switch) gets the bridge's own setting-off text, which now reads "…choose Read only or Read and change under Settings › General › Other apps (MCP)…".
- *Read only*: every write tool, `create_project` included, gets: "Jenab lets other apps read its projects but not change them: Settings › General › Other apps (MCP) is Read only. To write, the user chooses Read and change there in Jenab; then call the tool again."
- A write whose card was answered after the permission went, or after the project was kept from other apps, returns "Not written: while this write waited, the user stopped letting other apps change this project in Jenab. Reading may still work." (`create_project`: "…stopped letting other apps make changes…").

**The permission** (`internal/app/mcpwrite.go`)
- **`never` (Don't ask):** no card. The write runs after its checks, as a change with source `mcp:<client>`, and shows in *Changes from other apps* with *Undo*. No approval is recorded. `create_project` and `create_table` run the same way.
- **`always` (Ask, allow Always):** TASK-086's cards as at Standard: *Once*, *Always for <group>…* and *Deny*; an Always for the group runs the write with no card. A Once while an Always is in force is kept under `<kind>:once_kept`, and the card's Deny reads "Deny (ends the earlier Always)".
- **`every` (Ask every time):** every write asks with *Once* or *Deny*. An Always in force isn't used, and the card says: "Your Always for new rows isn't used while Jenab asks every time; this answer leaves it, and it counts again at Ask, allow Always."
  - Each answer is recorded under `<kind>:one_write`, a kind `Approved` and `LatestApproval` don't read, so it neither uses nor ends an Always. Back at `always`, the Always counts again.
- **Creations:** `create_project` and `create_table` follow the same permission. When it asks, they offer *Once* (*Create* for a project) or *Deny* only. A project created over MCP needs no switch: other apps can use it as any other, unless the user keeps it from them.
- **The chat's level** no longer plays any part. `write` doesn't read `p.Level`, and `ChatService.SetLevel` no longer tells the waits (the field `mcpWaits` is gone from `ChatService`). Instead, `NewServices` registers `Settings.OnChange`, which calls `mcpWaits.setMode(mcp_ask)`, so a change of `mcp_ask` redraws the cards.
- **A change of the permission answers no card.**
  - Each card's options are drawn with the permission at the time of drawing (`mcpWait.card`). A redraw that changes them counts a version (TASK-086, L-C), and `Answer` reads the permission live (`cardLive.mode`). So an answer to options the user no longer sees is refused with "The permission for changes from other apps, or an Always, changed since this card showed; choose again."
  - Under `never`, a card shown before stays. It shows *Once* or *Deny*, with "This card waits from before you chose Don't ask, so it still needs your answer, for this write alone." The call that waits keeps waiting. The same call again joins that card (`takeOver` with `takeOpen` false, then `ask` with `joinOnly`) instead of writing. Any other write runs at once.
  - An answer given at another permission doesn't hold for the same call again (`stale` compares `ansMode`). Under `always` or `every` the call asks again. Under `never` it runs, except that a Deny held for that very call still refuses it once, as TASK-086's take-over did (fails safe).
- **The Strict rule of SPEC 8.8.** "Once (replaces the earlier Always)" was used only by these MCP cards, so it is gone with them. Nothing else in the code uses that label or a Strict-specific branch. The agent's own approvals still follow the general "newest decision counts" rule in the store, unchanged: at Strict, a chat's MCP tool that changes something asks every time with no *Always*, and its Once is recorded as the newest decision.

**Tool descriptions** (`internal/mcpserver`)
- Each write tool now ends with: "Depending on the user's setting in Jenab, the write runs at once, or Jenab first asks the user to approve it in the app, never over MCP: then the call waits for the answer, up to 5 minutes, and a denial comes back as an error with the user's note. If no one answers in time, the card stays open: call again with the same arguments to get the answer, and the write runs at most once. The user can undo it in Jenab, under the project's changes from other apps."
- The server instructions say writes work only when the user allows changes, and that Jenab may ask first. Nothing depends on the setting, since the bridge lists the tools while the app is closed.

**Probe and bench**
- `cmd/desktop/bench_mcp.go` adds `POST /mcp/setting?mode=&ask=`, which sets *Other apps (MCP)* and *Ask before changes* through the UI's settings store, as the controls do.
- `cmd/jenab-mcp-probe`:
  - `hold -writes` sets `change` with `-ask`, which defaults to `never`;
  - the `writes` step first inserts under `never` (no card, written at once), then sets `every` through the bench route; the next insert's card must offer Once and Deny only. Then Once, Deny with a note, the list (2 changes) and Undo of the newest, as before;
  - `retry` runs under `every`.

## Tests

New:
- `internal/app/mcpask_test.go`:
  - `TestMCPAskNever`: insert, memory, view and table run with no card at the chat's Strict. A write that fails its checks still fails. The 4 changes are listed with source `mcp:claude-code`, the insert is undone from the list, and no approval is recorded. `create_project` runs with no card, and the new project is listed and writable.
  - `TestMCPAskEveryCreations`: `create_table` and `create_project` offer Once or Deny.
  - `TestMCPAskChangeKeepsTheCard`: a card shown at `always`, then `never`. The card stays, with a new version and no Always, and says it still needs an answer. Its call keeps waiting. Answers to the old version, Always or Once, are refused. The same call again joins it and writes nothing, while another write runs at once. Once on the new version gives both calls the same result, and the write runs once.
  - `TestMCPProjectOff`: the project kept from other apps is missing from `list_projects`, and reads and writes on it are refused by name, ID and any case. With no name, the other project is used. A write whose card waited while its project went off is refused. With both kept from them, `list_projects` says so.
- `internal/config/mcp_test.go`:
  - defaults, values, bad values, and that plain `mcp: off` reads as text;
  - the migration from each old combination, the wrong type, and `mcp` winning over old keys;
  - `MigrateSettings`: place, comments, unknown keys kept, old keys gone, run twice, a broken file and a missing file left alone;
  - every save drops old keys;
  - `TestOlderBuildReadsTheNewFile`: a file this build wrote, read with the pre-TASK-087 struct and the same `unknownKeys`, gives three "unknown setting, ignored" problems and MCP off. It also checks that `mcp_off`'s comment stays on its line once the list has items (a small fix in `merge`: a plain list keeps its line comment, as a filled map does).
- `internal/native/settings/mcp_test.go`: the General row (three choices; *Ask before changes* with its three lines only at *Read and change*; the command row while on; the old rows gone) and the project switch (Space turns it off, `mcp_off` holds the project; on again empties it).

Changed:
- `TestMCPWriteAlways`:
  - under its Always, a write runs with no card at the chat's Strict;
  - `every` offers Once and Deny only, with the line about the Always, and refuses an Always;
  - a Deny at `every` leaves the Always, recorded under `mcp_rows:one_write`;
  - back at `always`, the Always counts again with the chat at Auto;
  - another client still asks.
- `TestMCPWriteLaterOnceKeepsAlways`: the permission changes to `every` without the waits hearing of it. The live read refuses the old card and redraws it without Always. A Once at `every` leaves the Always, which writes again at `always`.
- `TestMCPWriteStaleAnswerAsksAgain`, `TestMCPWaitStaleByRow`, `TestMCPWaitsAnswerChecksTheVersion`: the permission in place of the level.
- `TestMCPWriteSwitchOff`: *Read only* and *Off* refuse each write tool with their texts; *Off* refuses `list_projects` too.
- `TestMCPPhDTracker` runs twice, under `never` (0 cards) and `always` (10 cards, as before). The body is unchanged apart from the setting line and the card count, so TASK-088's edits there should merge cleanly.
- `TestSaveChangesKeepsAProjectKeptFromOtherApps` (was …MadeOverMCP) and `TestMergeSettings` use `mcp_off`, the one string list left.
- `TestSettingOff` (bridge) reads the new key, and the old one before the app rewrites it. The tool-description test checks the new wording.
- `TestMCPLive` sets `mcp` off and on with the host; `mcpEnv` sets *Read only*.

Hand-back checks: see "Checks" below.

## Checks

All run on the final code with `GOPROXY=off` and `GOMEMLIMIT=1500MiB`:
- `go build ./...`: OK.
- `go vet ./...` and `go vet -tags bench ./cmd/...`: OK.
- `gofmt -l` on every changed and new Go file: none listed.
- `go test -p 2 -short ./...`: every package `ok`.
  - `internal/app`, `internal/config` and `internal/mcpserver` show as cached from a run on the same code.
  - `internal/native/settings` took 32 s and `internal/native/shell` 53 s.
- No new dependencies.

## Live checks

All of these ran in the bench build (`go build -tags bench ./cmd/desktop`) on scratch homes under the temp folder, driven by `jenab-mcp-probe`. Only the Claude Code check below made model requests.

- **`-step seed,writes`: passed.**
  - Under *Don't ask*, an insert over MCP wrote at once (4 → 5 rows), and the bench's `GET /mcp` showed no waiting card.
  - Under *Ask every time*, set through `POST /mcp/setting?ask=every`, the next insert's card offered `once: Once` and `deny: Deny` only (`card.png` checked by eye: no Always button).
  - Once wrote it (6 rows). A Deny with a note came back to the client as an error with the note.
  - *Changes from other apps* listed 2 changes. Undo of the newest gave 5 rows, and the list showed it undone and the older one not.
  - The app quit in 119 ms.
- **`-step hold -writes -ask always`:** opened Settings and the Coins project's settings through the bench routes; screenshots checked by eye.
  - General shows *Other apps (MCP)* with *Off / Read only / Read and change* (the last chosen).
  - Under it, *Ask before changes* shows its three radios, each with its line (*Ask, allow Always* chosen), and the *Add to Claude Code* row.
  - The project's General shows *Other apps can use this project*, on.
- **Older build reads the new file:** the base commit's `internal/config`, built on its own in a scratch folder, loaded a file this build wrote without error. It gave three "unknown setting, ignored" problems (`mcp`, `mcp_ask`, `mcp_off`) and `mcp_server` false.
  - Its save appended its three old keys with their defaults.
  - This build's `MigrateSettings` then removed them (`migrated: true`), with `mcp` unchanged.
- **Claude Code as the client: passed** (with the user's OK, a Haiku helper session).
  - Setup:
    - The bench app held up on a new scratch home, with *Read and change* and *Don't ask*.
    - Jenab was added with `claude mcp add --scope local` in a scratch folder. The bridge's env vars pointed at the scratch home, and only `mcp__jenab` tools were allowed there.
    - The server was removed with `claude mcp remove -s local` afterwards.
  - **Don't ask:** `list_projects`, `project_card`, `describe_table` and `query`, then two inserts. Each insert returned at once (14 ms and 2 ms in the app's log): "Inserted 1 row into prices. Change <id>. The user can undo it in Jenab, under the project's changes from other apps." There was no card. Both changes are listed with source `mcp:claude-code`.
  - **Ask every time**, set through `POST /mcp/setting`, with two rounds:
    - In the first round, each insert waited for a card (7.9 s and 1.7 s in the log). The cards were answered by hand in the app window, because a field-name slip in my watcher script missed them.
    - In the second round, a fixed watcher answered. Each of the two inserts showed a card offering only `once: Once` and `deny: Deny` (`cc-card1.png` checked by eye: "Add 1 row to prices in Coins?", Once, Deny and a note field, no Always).
    - Once wrote the row, and Claude Code got the normal result.
    - Deny with a note came back to Claude Code as an error: "Not written: the user denied it in Jenab. Their note: live check: not this one". The helper didn't retry.
  - The project then listed 5 changes, all from `mcp:claude-code`, without the denied one.

## Decisions to review

- **Migration to `change` widens writes.** A TASK-086 user with one project's writes switch on gets *Read and change* for every project, with `mcp_ask: never`. Projects whose switch was off aren't put in `mcp_off`, because `mcp_off` blocks reads too, which they had. The ticket's mapping says so; the user may want to check *Ask before changes* after updating.
- **Outside `always`, an answer counts for its write alone.** It is recorded under `<kind>:one_write`, so neither a Once nor a Deny at `every` ends an Always. The ticket says Always decisions "aren't ended either" at `every`; I read that for Deny too.
- **Under `never`, a held Deny for the very same call refuses it once.** As TASK-086's take-over did; the next call runs.
- **The setting-off text is the bridge's** (`SettingOffText`), reused for a call that reaches the app while it is off.
- **A write already running keeps the permission it started with.** The mode is read once, at the start of a call. So a write that started under *Don't ask*, or under an Always at *Ask, allow Always*, can finish just after the user switches to *Ask every time*. Only a call waiting on a card sees the change (`setMode`, and `Answer`'s live read). A comment in `write` says so (review L3).
- **`mcp_off` keeps the IDs of projects that are gone** (review L4). They aren't pruned on save, because pruning isn't safe:
  - `project.Manager.scan` adds a project folder back to the registry with its old ID, for example a folder restored from the Recycle Bin or brought back by a data-folder move. Pruning would make a project the user had kept from other apps visible to them again after such a restore, which fails open.
  - Nothing in the app removes a project from the registry now: `Registry.DeleteProject` is called only in tests. So the registry couldn't tell a project that is gone from one that is away.
  - A stale ID costs one line. Project IDs are ULIDs and are never reused, so it can't hide a new project.

## Review fixes

Main-Session's review of d25d9df and 896a938:

| # | Finding | Fix | Test |
|---|---|---|---|
| M1 | `create_project` named a project kept from other apps, with its ID; `resolve` counted hidden projects in "%d projects are named %q" | `nameTaken` names only a project other apps may use. A name that only hidden projects have gets "Not created: that name can't be used; ask the user for another name." (`nameUnusableText`), with no name or ID. In `resolve`, a name several hidden projects share finds one of them, which `Call` refuses with `projectOffText`; with shown ones too, only those are counted. | `TestMCPHiddenProjectNames` |
| M2 | The migration wasn't tested on disk | Nothing to fix in the code: the mapped value wins over the `"off"` node `dropLegacy` brings in. | `TestMigrateSettingsOnDisk`: `MigrateSettings`, then `LoadSettings`, on real files for on with writes, on with create, on alone, on with no other keys, off with writes, and missing. It checks the value read back, that the old keys are gone, that other values stay, that a second run does nothing, and that a file with no old keys isn't touched. |
| L1 | `ask` set an open card's `mode`/`had` from the joining call, which could show Always again after `setMode` | Only a new card takes the call's values; an open card keeps those `setMode`/`setHad` gave it. A new card drawn from a stale value is refused by `Answer`'s live read, as before. | `TestMCPJoinKeepsTheCardsMode` (fails with the old line put back) |
| L2 | `LatestApproval` was read before the `never` branch, so approvals that can't be read blocked a `never` write | `write` skips that lookup under `never`, which uses no Always. | `TestMCPAskNeverSkipsTheApprovals`: with the approvals table renamed away, `never` writes and `always` fails. |
| L3 | A running write keeps the mode it read | Kept as it is; a comment in `write` (and at `create_project`) and the decision above. | — |
| L4 | `mcp_off` keeps IDs of projects that no longer exist | Not pruned, as it isn't safe; see the decision above. | — |

After these fixes, `go build ./...`, `go vet ./...`, `go vet -tags bench ./cmd/...`, gofmt on the changed files and `go test -p 2 -short ./...` (GOPROXY=off, GOMEMLIMIT=1500MiB) all pass again.
