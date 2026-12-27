# TASK-102: a save, a typo or a huge number in config.yaml loses nothing and opens nothing

## What was wrong

Every claim of the ticket was reproduced with a failing test first. All were right.

- A save wrote the settings in memory over config.yaml, so hand edits made while the app ran were lost: a provider, a limit, `scheduler.paused`, a new `data_folder`.
- A mistyped `mcp_ask` gave `never` (don't ask). A mistyped `approvals.default_level` gave `standard`.
- An `mcp_off` that wasn't a list counted as empty, so the project was open to other apps, and the next save wrote `mcp_off: []` over the line.
- `run_keep_days` and `run_preview_days` had no maximum. 106,752 days or more overflows a `time.Duration`: 200000 gave the default, and 213504 kept runs for about three minutes.
- After a start with an unreadable file, a repaired file's settings were replaced by the defaults.
- With a top-level key twice, a save wrote the defaults over the user's values, without a copy and without effect.

The review of the first version found more, each again reproduced with a failing test:

- A click on the value already in force wasn't written: MCP off by doubt, then Other apps → Off, left `mcp: change` in the file.
- With Pause all on, `paused: ture`, `pasued: true` or `paused:` resumed every schedule at the next save.
- A file broken by a half-typed `mcp_off: [<id>` lost that restriction at the next save.
- While the file couldn't be saved, Pause all and Other apps → Off had no effect. Connect had changed the key although "Nothing was saved".
- Another save at the same moment could briefly undo Pause all.

The second review found a regression in that round: connecting a provider over a rejected entry of the same name kept the entry's old `base_url`, so the new key would have gone to that address.

## What changed

- **A save starts from the file.** `config.File` reads config.yaml once. The change is made on those settings, written, and read back; `OnChange` gets the result. Just before the rename the file is compared with what was read. If it changed, the save starts again, up to 5 times, and is then refused.
- **A value that can't be used stays** as the user wrote it, until they fix it or change that setting in the app. Before, any save replaced it.
- **Strict in doubt** (`internal/config/guard.go`). In doubt means: can't be read, no value, not an allowed value, or missing while an unknown key looks like it (at most two letters off, or in the wrong place). Every problem is listed, also several in one group.

| Setting | In doubt |
|---|---|
| `mcp_ask` | `every` |
| `approvals.default_level` | `strict` |
| `run_keep_days`, `run_preview_days` | 36,500 days, also for a value above that |
| `mcp_off` (also an entry that isn't a project ID) | MCP off, no project reachable, the line stays, and turning MCP on is refused with the reason |
| `downloads.allowed_mime` (not a list, or a misspelt name) | no type allowed |
| `scheduler.paused` | at a start: paused, and Settings says how to resume. While the app runs: as it was |

- **What the user chooses in the app is always written** (`File.Save(s, chosen…)`): every caller of `update` names the paths the user chose, and `SaveChanges` finds them by comparing the screen's two versions. These are written, or removed, even if the value in the file, which can't be used, gives the same value in force. It is one rule for all settings. Choosing what the screen shows already is no change, so nothing is written then: with `mcp: change` and an `mcp_off` in doubt, the screen shows Off, and the problem says that `mcp: change` applies again once the line is corrected, and that `mcp: off` there keeps other apps off.
- **A chosen entry keeps no old field.** A known field the new entry leaves out (`base_url`, a model's `context`, `resumed_at`) goes, also when the file's entry was rejected, is only partly there, or gets the field from a merge key (then an empty one is written before it). Unknown keys, comments, and values that can't be used in fields the user didn't choose stay. Connect chooses only the kind and the address, so a connected provider's models stay as written.
- **A chosen value the file has already** isn't rewritten, so a list keeps its order and comments.
- **A file that can't be parsed at the start** gives the same strict values instead of plain defaults. Each line that names one of these settings, misspelt names too, is judged by itself. If it has an `mcp_off` that isn't plainly `[]`, the file a save then writes has `mcp_off: unknown`, so MCP stays off until the user corrects it.
- **A file broken while the app runs**: a save keeps the copy and writes the settings in use, plus every restriction that can be seen in the broken file. Settings says so for the rest of the run, with the line, the copy's name and what was kept.
- **What makes the app safer doesn't wait for the file** (`internal/app/restrict.go`). If a save fails, the part of the change that is stricter is in force at once: Pause all, a stricter `mcp`, `mcp_ask` or `default_level`, a project kept from other apps, longer retention, fewer download types. A list of types counts only if it allows less than the one in force. Pause all counts also while every schedule is paused for a doubt at the start. The error and a note in Settings say what is in force, that it lasts until Jenab closes, and why it wasn't saved. Loosening is refused as before.
- **Connect, and the search key**: whether the file can be saved is checked before the keychain is touched. If the save still fails, the keychain is put back; if that fails too, the message says so. Remove already deleted the key only after the save.
- **Connect keeps the models only of a provider that was in use.** An entry written by hand that isn't applied yet keeps the models written with it, or gets those found if it has none.
- **A save that would take out a value used elsewhere** (`&u` and `*u`) is refused, with the line and what to write there. Before, the error said nothing, or, with two anchors of the same name, the other place silently got the other value.
- **A value two settings share** (`&u` and `*u`, or `<<`) changes only where the user changed it; the other one gets its own value written out (`keepOthers` in `save.go`). Before, and in older versions too, another provider silently got the new address, so its key would have gone there, and a shorter `run_preview_days` also shortened a `run_keep_days` that shared its line. Found at the merge check.
- **Remove of a provider from a shared block** (`<<` under `providers`) keeps the key and says to take the provider out there. Its aliases and its limit are gone by then.
- **Pause all** no longer sets the scheduler itself; the scheduler follows the settings, so a save at the same moment can't undo it. No new lock.
- **A held file** is no longer said to be copied to `.broken`. At a start it gives every strict value, no download types and Pause all included, until it can be read.
- `SettingsService.Save` is gone; the tests use `SaveChanges`.
- **`scheduler.paused`** written by hand reaches the scheduler with the next save. A resume by hand counts from that save, so a restart doesn't catch up the pause.
- **A provider deleted by hand** stays deleted. If the user then edits it in the app it is saved whole; if they remove it there, its key and aliases go too.
- **A file another program holds**: the save is refused with a message saying so (before: "Something went wrong").
- The project's *Other apps* switch says why it is off when `mcp_off` can't be read.

## Decisions

- **Point 3: no file watch.** It is the simpler way, and a half-typed file never applies. A hand edit applies with the next save in the app, or at the next start. The data folder always waits for a start.
- **A key twice: the save is refused**, with both lines named. A copy plus defaults would still replace the user's values, and removing one of the two would be a guess; for `data_folder` files it could also move projects. Refusing loses nothing. The cost: nothing can be saved in the app until one is removed; restrictions are in force for that run only. A `data_folder` that is there twice keeps its TASK-098 rule.
- **An edit to the setting being saved**: the click wins, for that setting only.
- **Connect and an entry edited by hand meanwhile**: the save compares the kind and the address with the file's entry, not only with the settings in use. If the file has another address, also through a merge key, Connect is refused and the key goes back.
- **A `paused` line deleted by hand** while Pause all is on: the pause stays, and the save writes the line again. A missing line doesn't say "resume", and Resume all or `paused: false` does. At a start a missing line means not paused, since files from before Pause all have none. If the pause came only from a doubt at the start, taking the bad line out ends it.
- **`paused: false` next to a misspelt `pasued: true`**: the plain line counts.
- **A restriction not saved yet** is written by the next save that works, before that save's own change, so the user can undo it in the app. It wins over a looser hand edit made meanwhile; a stricter value in the file stays. For `mcp_off` only the added projects are joined to the file's list. While `mcp_off` is in doubt, added projects and a change of `mcp` to read wait on, with MCP off.
- **`mcp_off` in a file that can't be parsed**: at a start any non-empty list is in doubt, since nothing else says which projects were kept. While the app runs the list in use is known, so readable IDs are added to it, and only an unreadable list turns MCP off.
- **A `data_folder` line deleted by hand** is not written again. Nothing moves, as TASK-098 has it.
- `CopyUnread` and `DataFolderLines` are gone: a repaired file is now merged, not replaced.

## Tests

New: `internal/config/guard_test.go`, `internal/app/handedit_test.go`, `internal/app/restrict_test.go`, two tests with a held file (Windows only), a UI-state test that a failed save shows what is in force, the project switch text, and huge values in `TestCleanRuns`. None depends on timing: the edit during a save is made from inside the save.

Changed, since the behaviour changed: `TestLoadBadValues`, `TestLoadSyntaxError`, `TestLoadSettingsOrDefaults`, `TestMCPDefaults` (strict values), `TestASecondDocument`, `TestAConfigThatCantBeReadMovesNothing` (no copy of a repaired file), and the key-twice cases of `TestAConfigWithoutAUsableFolderMovesNothing` and `TestTheMCPRewriteKeepsTheDataFolderLine`. The config tests used `p1` in `mcp_off`; they now use a real ID.

## Open

- Not changed, a typo still gives the default: `updates.mode` (`notify`), the `llm` limits. `mcp`, `desktop_control` and `dev_tools` already fall to off.
- A valid ID of the wrong project in `mcp_off` can't be noticed.
- In a file that can't be parsed, a restriction whose name is more than two letters off, or `mcp` misspelt, isn't seen (at a start MCP is off anyway).
- If the app stops between storing a key and saving the settings, the key stays in the keychain without its provider.
- If a rejected entry has an anchor (`g: &g`) and another is its alias (`h: *g`), connecting "g" makes `h` valid too, with the same kind and address.
- Between storing a new key and undoing a refused Connect, the keychain briefly holds the new key. If another save applies an address edited by hand in that moment, a model call could use both.
- An emptied or deleted file still means a new one: the default retention applies at the next start.
- Between the last comparison and the rename there is a very short moment in which an edit could still be lost.
- A hand edit doesn't show in Settings before it applies.

## Suggested SPEC text

2.1: "A setting that guards access or deletes history gets its strictest value, not its default, when it is there and can't be used: `mcp_ask` every, `approvals.default_level` strict, `mcp_off` MCP off, `downloads.allowed_mime` none, `scheduler.paused` paused, `run_keep_days` and `run_preview_days` 36,500 days, which is also their maximum. A save starts from the file as it is then, so hand edits stay, and a value that can't be used stays as written. A setting chosen in the app is always written. A file with a key twice isn't saved over. When a save fails, what it makes stricter is in force until the app closes, and the next save that works writes it; anything else is refused."

At Pause all (scheduler): "If `scheduler.paused` can't be read, every schedule is paused after a start, and Settings says so; Resume all writes a clean line. While the app runs, a line that can't be read or is taken out changes nothing. Pause all works also when config.yaml can't be saved, until the app closes."

6.6: "Both take 1 to 36,500 days."

7.6: "A limit changed in Settings applies at once. One changed in config.yaml applies with the next save in the app, or at the next start; the data folder only at a start."

8.12: "If `mcp_off` can't be read, or has an entry that isn't a project ID, MCP is off and can't be turned on until it is corrected in config.yaml."
