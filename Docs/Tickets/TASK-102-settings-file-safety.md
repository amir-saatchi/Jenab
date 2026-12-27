# TASK-102 — A save must keep hand edits in config.yaml, and a bad value there must not delete or expose more
**Type:** Task
**Status:** Done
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

## Result
Merged on 2026-12-27. Report: [TASK-102-report.md](reports/TASK-102-report.md).

- Every claim of the ticket was reproduced with a failing test, and holds no longer.
- **Point 3:** no file watch. An edit by hand applies with the next save in the app or at the next start, `scheduler.paused` included; the data folder waits for a start. SPEC (7.6) says so now.
- **More than the ticket asked:** the same strictness for `approvals.default_level`, `downloads.allowed_mime` and `scheduler.paused`; a key twice is refused; a stricter choice is in force also when the file can't be saved; *Connect* puts the old key back when the save fails.
- **Found at the merge check, and older than this ticket:** with an address two providers share in the file (`&u` and `*u`), changing one changed the other, so its key would have gone to the new host. A shared `run_preview_days` and `run_keep_days` had the same fault and could delete history.
- `SettingsService.Save`, which replaced every setting, is gone.

### Open
- A typo still gives the default for `updates.mode` and the `llm` limits. A valid ID of the wrong project in `mcp_off` can't be noticed.
- In a file that doesn't parse, the name of a guarding setting that is more than two letters off isn't seen.
- An emptied or deleted file counts as a new one, so the default retention applies at the next start.
- Between storing a new key and undoing a refused *Connect*, the keychain briefly holds the new key. If the app stops there, the key stays without its provider. If another save applies an address edited by hand in that moment, a model call could use both.
- If an entry that can't be used has an anchor (`g: &g`) and another is its alias (`h: *g`), connecting "g" makes "h" valid too, without a key.
- An edit in the very short moment between the last look at the file and its replacement could still be lost.
- The new tests ran on Windows only, with a stand-in for the keychain, and the messages haven't been seen in the running app.
