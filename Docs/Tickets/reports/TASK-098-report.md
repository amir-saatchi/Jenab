# TASK-098: a broken config.yaml no longer moves the projects

## What was wrong
The ticket is right, and the move was reproduced with tests before the fix (`internal/app/start_test.go`). More files triggered it than the ticket lists:
- an empty file, one with only comments, one without a `data_folder` line, and a deleted file;
- any top-level key that is there twice, even with a good `data_folder`: the YAML decoder then gives no settings at all;
- a `data_folder` without a value (`data_folder:`, `~`, `null`, or the path commented out behind it);
- a second YAML document: after `data_folder: ""`, a line with `---` or `...` and another `data_folder`, only the first counted, and a save dropped the second without a copy;
- the rewrite of the old MCP settings, which runs before the file is read at the start: it wrote `data_folder: ""` over a line that couldn't be used, so the start saw a valid file and moved everything.

## What changed
- `config.Settings.DataFolderUnset` tells "the file gives no data folder" from `data_folder: ""`, which means `~/Jenab`. Only an empty string in quotes means that; no value (null) counts like a missing line. A value of the wrong type, a relative one, one with a control character (`"E:/a\temp"` holds a tab), and more than one `data_folder` line, whatever the values and order, can't be used.
- The decoder starts from a marker that no path can be, so a folder it didn't read is never taken for an empty one. The first version compared the two values and missed `data_folder: ""` followed by a second line, which still moved everything (found in review).
- `config.LoadStart` picks the folder: the file's, else the recorded one, else the default. `app.MoveAtStart` moves only when the file gives a folder. With no folder and nothing outside the default it only records the default. `cmd/desktop` calls both.
- `SaveSettings` leaves the file's `data_folder` lines and their comments alone while the settings give none. Only a folder chosen in Settings leaves one line of several: a line added while the app runs stays, with its comment, when another setting is saved. The app keeps the folder in use and the note shows at once.
- With `data_folder` twice the other settings are now read, since the decoder doesn't see those lines. Without that, the read-back after such a save would have put every setting back to its default, and the next save would have written the defaults.
- One function, `parse`, reads `config.yaml` for a load, a save, the copy and the MCP rewrite. A second YAML document with anything in it is an error like a syntax error, so a save keeps `config.yaml.broken` first. A leading `---`, a trailing `---` or `...`, and an empty or comments-only last document are fine.
- If the file has no line to keep, a save writes the folder in use when the record names it and every registered project is in it. Otherwise it writes no line, and the next start moves nothing either.
- A save after a start that couldn't read the file always keeps a copy as `config.yaml.broken`, also when the file can be read again by then.
- Settings lists the fault and a second line: no project was moved, where new ones go, what to do, and that the projects outside the folder move there at the next start. The log has the same. The texts for a file that can't be used say that every setting *except the data folder* has its default. The heading is now "config.yaml needs attention", which fits a deleted file too. "At the next start, the projects move to…" no longer shows then, and *Change…* can save the folder in use.
- A new data folder that can't be made: Settings now names the projects that stayed. Before, only the log had it.
- The record is written in one step (temp file, sync, rename), so a crash can't leave half a path in it. When it can't be written, e.g. while another program holds it, that no longer counts as a failed move: the log says that the projects are in the data folder and only the record failed. The next start finds nothing to move and writes it.
- A registered project whose folder was removed doesn't count as one outside the data folder, if its projects folder is there and holds others. See the decisions.
- A record that isn't a full path (a write cut short) counts as no record. Before, it could stop every later move.
- A save never writes a file that can't be read back, for example when the `data_folder` line that goes holds an anchor used elsewhere. It says so, and the file stays as it was.

## Start cases
"Kept" is the recorded folder, or the default with no record. In every row projects open from where they are.

| Start | Data folder in use | Moves | A save of another setting writes |
|---|---|---|---|
| Valid `data_folder`, or `""` | the file's | yes, if it changed | the same folder |
| First start, or no line and every project in the default | default, recorded, no note | nothing to move | `""` |
| `data_folder` without a value, every project in the default and no other folder recorded | default, recorded, no note | nothing to move | the user's line, unchanged |
| `data_folder` without a value, otherwise | kept | no | the user's line, unchanged |
| `data_folder` twice or more, any values and order | kept | no | the user's lines, unchanged; choosing a folder leaves one |
| A second `data_folder` line added while the app runs, then a save | unchanged; at the next start kept | no | all the user's lines, unchanged |
| Doesn't parse, a second YAML document, empty, or comments only | kept | no | kept folder; copy of the old file unless it was empty |
| Can't be read, or held by another program | kept | no | fails while it can't be read; later keeps the file's line, and a copy |
| Relative, wrong type, control character | kept | no | the user's line, unchanged |
| Another top-level key twice, with any `data_folder`, also `""` | kept | no | the user's line, unchanged |
| A key twice inside a group, such as `ui` | the file's | yes, if it changed | the same folder |
| Deleted, or no `data_folder` line, with another folder recorded | kept | no | kept folder |
| Any of these with no record (except rows 2 and 3) | default | no | no `data_folder` line; the user's own line stays if there is one |
| Any of these after a half-done move | the older folder, from the record | no | as the row above |
| Second bad start in a row | same as the first | no | same |
| Repaired while the app runs, then a save | unchanged until the restart | at the next start, if the folder differs | the repaired line stays |
| Repaired before the next start | the file's | projects elsewhere, also those made meanwhile | the same folder |
| New folder can't be made (drive gone, not writable) | the new one; creating a project fails | all stay, tried again at each start | the same folder |
| The start after a move whose record couldn't be written | the file's | nothing left to move; the record is written | the same folder |
| Recorded folder's drive is gone, file bad | that folder; creating a project fails | no | as its row |

## Decisions
- **A deleted file or line counts as doubt.** `data_folder: ""` is the clear way to say "the default".
- **The record says the same as before and is written at the same moments,** never at a start that moves nothing for doubt. TASK-107 item 4 can rely on it.
- **After a half-done move no folder is guessed.** Writing either one would move projects at the next start. The user picks one in Settings.
- **No fallback to the default when the recorded drive is gone:** it would split the projects over two folders.
- **Merge keys and aliases** work as YAML says: the file's own line wins over a merged one, and an alias to a value or a key counts as what it stands for.
- **Another key twice next to `data_folder: ""`** moves nothing either. The decoder read no setting, so the file is in doubt as a whole.
- **A project folder that isn't there:** only a projects folder that is there and holds others proves that it was removed. A missing or empty projects folder can be a drive or mount that isn't connected, so such an entry still counts: nothing moves, nothing is recorded, and the note stays. This start only records the folder and never moves, so a drive that comes back at that moment is safe.

## Tests
New: `internal/app/start_test.go`, `start_windows_test.go` (a held `config.yaml`, a held record), `internal/config/start_test.go`, `TestElsewhere`, `TestTheRecordIsReplacedInOneStep` and `TestMoveProjectsWhenTheRecordCantBeWritten` in `internal/project/move_test.go`, one in `internal/native/settings/settings_test.go`. Changed: five tests in `internal/config/settings_test.go` expect `DataFolderUnset`, and `datafolder_test.go` has one more refused folder.

Seen failing first: with the behaviour from before the task put back, 11 of the 13 start tests of the first version fail; the other two guard what must not change. The cases from the review failed on the first version: `data_folder` twice, no value, the texts, the old MCP rewrite, choosing a folder, the removed project folder, the record and the heading. Those of the second round failed on the second version: the line added while the app runs, the second document (at a start, in a save and while the app runs) and the record that can't be written. `TestLastFolder` uses a new function, so it was not seen failing.

## Open points
- **TASK-102:** if the file is repaired while the app runs and a setting is then saved, the other settings in it still get the app's defaults. The data folder stays, and the copy has the rest. The message therefore says to fix the file and start the app again.
- With a top-level key other than `data_folder` twice, no setting is read and a save doesn't take effect, as before. That save also writes defaults over the other values without a copy. It fits TASK-102. A folder chosen in Settings is written, but counts only once the double key is gone.
- If the only projects in an older projects folder were all deleted by hand, that folder is empty or gone and the note stays until the user chooses a folder.
- The new tests ran on Windows only; linux and darwin were vetted, not run.

## Suggested SPEC text (2.1)
After "…keeps a copy of it as `config.yaml.broken`.":

> The projects move only when `config.yaml` gives another data folder; `data_folder: ""` gives the default, `~/Jenab`. A file that can't be read, holds more than one YAML document or is gone, or a `data_folder` that is missing, has no value, is there more than once or can't be used, moves nothing: the app keeps the last recorded data folder (`data-folder`), or the default with no record, and every project opens from where it is. Settings and the log say so, unless every project is in the default folder, no other folder is recorded and nothing in the file is wrong. A save in Settings then keeps the user's `data_folder` lines, unless the user chooses a folder there. Without one it writes the folder in use if every project is in it, and else none, until the user picks a folder (TASK-098).
