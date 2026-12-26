# TASK-102 — A save must keep hand edits in config.yaml, and a bad value there must not delete or expose more
**Type:** Task
**Status:** Open
**Gate:** 4
**Needs:** P1-02, TASK-087, P4-03

## Goal
A code review on 2026-12-25 found three faults in how `config.yaml`, the settings file, is read and saved (2.1). A save drops hand edits, a mistyped MCP permission gives the less strict value, and a very large retention value deletes run history. All three were found by reading the code; none was run or reproduced. TASK-098 is the related ticket about the same file at start, and its scope is not repeated here.

## Scope
1. **A save keeps hand edits.** The user adds a provider or changes a limit in `config.yaml` while the app runs, then switches the theme or presses *Pause all*. The provider is removed from the file and the limit goes back, with no message and no copy. `Settings.write` (`internal/app/settings.go`) starts from the settings in memory, and `SaveSettings` (`internal/config/settings.go`) counts a valid entry it doesn't know from memory as removed. A save must first see that the file changed, load it, and make the change on top of it, so the edit stays and applies as a saved setting does.
2. **A changed file that doesn't parse** must not be replaced by the defaults in that step. Otherwise the save would lose every setting held in memory. It keeps a copy of the file as today, and keeps the settings in memory.
3. **What a reload doesn't apply.** The data folder still waits for a restart. The scheduler's pause is not told through `OnChange`, so a hand edit of `scheduler.paused` must either reach the scheduler or be listed as waiting for a restart. SPEC (7.6) says a limit changed in the file applies at once, but nothing watches the file: the ticket corrects that sentence or adds the watch.
4. **A mistyped MCP permission is read as the stricter one.** With `mcp: change`, `mcp_ask: allways` becomes `never`, so other apps change projects without a card. `check` does this through `oneOf`. An `mcp_off` written as one value becomes an empty list, so a private project is open to other apps. A present but invalid `mcp_ask` must read as `every`, and an `mcp_off` that can't be read must turn `mcp` off (8.12).
5. **A save keeps the unreadable `mcp_off`.** After point 4, a save would write an empty list over the user's line. Turning MCP on in Settings would then open the private project. The line stays until the user fixes it, and MCP stays off or the project stays private until then.
6. **A very large `run_keep_days` keeps history.** With `run_keep_days: 200000`, the `RunKeep` function in `cmd/desktop/main.go` overflows `time.Duration`. `CleanRuns` (`internal/store/runs.go`) then deletes runs older than 365 days, and some values delete newer ones. `run_preview_days` has the same fault. Both need a maximum, such as 36,500 days, and a value above it must count as the maximum, not as the default (6.6).

## Rules
- SPEC (2.1) says a value out of range gets the default. It gets a sentence for the stricter values of points 4 to 6.

## Done when
- A test that adds a provider and changes a limit in the file, then saves another setting: both stay in the file and in the running app.
- A test that breaks the file while the app runs, then saves: a copy is kept and no setting in memory is lost.
- A test for a hand edit of `scheduler.paused` and of `data_folder`, matching what point 3 decides.
- Tests for a mistyped `mcp_ask` (read as `every`) and for `mcp_off` as a single value (MCP off).
- A test that saving after an unreadable `mcp_off` keeps the line, and the project is still not reachable over MCP.
- Tests with huge `run_keep_days` and `run_preview_days`: the durations are positive and no run or preview is deleted.
- The existing settings tests pass.
