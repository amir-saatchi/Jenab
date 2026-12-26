# TASK-103 — The settings screens and stores must not share data across threads, lose typed text or keep every opened file
**Type:** Task
**Status:** Open
**Gate:** 4
**Needs:** TASK-055, TASK-056, TASK-068

## Goal
A code review on 2026-12-25 found four faults in the native app's settings screens and stores (3.3, 3.9, 4.7). All four were found by reading the code; none was run or reproduced.

## Scope
1. **A connect works on its own copy of the form's fields.** With a base-URL placeholder, such as an account ID, the user clicks *Save key* and closes the dialog while the key is checked. `ConnectForm.request` (`internal/native/settings/connect.go`) passes its `fields` map itself, and `ConnectForm.Clear` empties it. `Registry.Connect` (`internal/provider/registry.go`) then stores the new key and fails on the empty field, so the old key is already gone. The request must carry a copy made on the UI thread. The form also writes the map on every frame, which may end the process; that crash is only plausible, so first check it with the race detector.
2. **Settings errors reach the toasts on the UI thread.** When the settings or models can't be read again after a save, a connect or a removal, four `onError` calls run on the settings queue's goroutine (`internal/native/state/settings.go`). `onError` is `Stores.Error`, which appends to `Stores.Toasts` with no lock, so a toast can be lost or show late. All four calls must go through `post`.
3. **The memory editor keeps text typed while a save runs.** Today the editor closes when the save returns, and the new text is gone; on a conflict, the draft goes back to the text as it was at the click. The text area in `MemoryEditor.editor` (`internal/native/settings/memory.go`) stays open while busy, and `Memory.Saved` (`internal/native/settings/logic/memory.go`) closes or replaces the draft with what was sent. Either the fields are disabled while a save or a delete runs, or a draft that differs from what was sent stays open with the new revision.
4. **Opened files don't stay in memory until the app closes.** `Files.View` (`internal/native/state/files.go`) keeps each file's bytes in `Files.Views`, up to 32 MB a picture and 1 MB a text, and nothing removes them. Browsing pictures, or pages with thumbnails, keeps them all; the growth was not measured. The kept bytes must have a limit. Entries not asked for recently go first, what is on screen stays, and a dropped file is read again when shown.

## Rules
- Keys go only to the keychain and are never logged or shown (6.7). Tests use dummy keys.
- Store fields are touched only on the UI thread.

## Done when
- A test that clears the form while a connect runs: the request still holds the typed values. The key and the field are both stored.
- A test with a `post` that only queues, and a failing read of models and settings: no toast appears before the queue runs, for a save, a connect and a removal.
- A test with a save that answers late and text typed meanwhile: the text is not lost, on success and on a conflict.
- A test that opens more files than the limit holds: the kept bytes stay under it, the file on screen stays, and a dropped one loads again.
