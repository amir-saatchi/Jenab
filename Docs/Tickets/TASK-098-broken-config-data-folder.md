# TASK-098 — A broken config.yaml must not move the projects
**Type:** Task
**Status:** Open
**Gate:** 4
**Needs:** P1-02, P1-16

## Goal
A code review on 2026-12-25 found that a `config.yaml` that can't be read moves every project to the default data folder (2.1). `LoadSettingsOrDefaults` (`internal/config/settings.go`) gives `Defaults()`, with an empty `data_folder`, for any read or parse error. `cmd/desktop/main.go` then calls `WithDataFolder` and `project.MoveProjects` (`internal/project/move.go`) without looking at the problems. `pendingMoves` lists every registered project outside the current projects folder, so all of them move. Across drives that is a full copy, then removal of the old folder, before the window opens. When the file is fixed, the next start moves everything back.

Triggers: a quote left open in a hand edit, `data_folder: "E:\Jenab"` in double quotes (`\J` is not a valid YAML escape), or another program holding the file at start. A `data_folder` that is not a full path, or has the wrong type, is also replaced by the default, with the same result.

SPEC 2.1 says a file that doesn't parse gives the defaults. It doesn't say that the projects move. Keep the first and stop the second.

## Scope
1. **When the file failed to load, or its `data_folder` was rejected,** the app keeps the data folder of the last start, recorded in `config.Paths.LastData`. `MoveProjects` reads that record, and writes it when nothing is left to move. So after a failed move it can name an older folder: handle that case.
2. **No move at that start.** With no record, the default folder is used and nothing moves either: registered projects open from where they are.
3. **The problem** still shows in Settings and in the log.
4. **A save in Settings** at such a start must not write an empty `data_folder`. Today, after a file that didn't parse, the save writes the defaults, and the next start would then move the projects. Check the rejected-value case too.
5. **A real change still moves them,** as before: a new data folder picked in Settings, or a valid edit of the file.
6. SPEC 2.1 gets a sentence for this.

## Done when
- Tests for a file that doesn't parse, a file that can't be read and a rejected `data_folder`, each with projects in a custom data folder: nothing moves, and the projects open from where they are.
- A test that saving another setting after such a start, then starting again, moves nothing.
- A test that a valid change of `data_folder` still moves the projects.
- A test for a first start with no record of a last data folder.
