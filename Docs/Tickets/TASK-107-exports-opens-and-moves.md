# TASK-107 — Exports are complete, and opening or moving a project leaves nothing broken
**Type:** Task
**Status:** Open
**Gate:** 4
**Needs:** P1-16, P2-12, TASK-016

## Goal
A code review on 2026-12-25 found five faults in the data layer: chat and project exports, opening a project, moving the data folder and moving a file. All were found by reading the code; none was run or reproduced.

## Scope
1. **An open code block in a chat export.** The user presses Stop while the model writes a code block, then exports the chat as Markdown (2.3). The block is never closed, so `_(stopped)_`, later headings and later messages show as code, and later code blocks are inverted. A finished answer or a user message with an unmatched fence does the same. `md.part` (`internal/chatexport/markdown.go`) writes the text as it is. Each text part's open fence must be closed, with the same character and length, before `_(stopped)_` and before the `</div>` of right-to-left text.
2. **File bytes that Redo needs.** The agent stores a file, the user undoes the turn, then exports the project (2.1). In the copy, Redo puts the file's row back, but its bytes were not exported, so it can't be opened. `ExportCopy` (`internal/store/export.go`) reads only the current and version tables, while `usedHashes` (`internal/store/objects.go`) also keeps the bytes that the undo window points to. The export must carry the same set, from one shared query so the two can't drift. That set also holds the bytes of deleted files that the window still keeps, and an export can go to someone else. So decide this first: the export carries them, or it leaves the undo window out so that the copy has nothing to redo.
3. **One cancelled open fails all.** A file upload is the first to open a project, and it is aborted while the databases open. A UI call or a scheduled run waiting for the same open then gets the upload's `context canceled`. `Manager.openProject` (`internal/project/manager.go`) loads with the first caller's context and hands its error to all waiters. A cancel just before `InterruptRuns` also leaves old runs marked `running`. A caller with a live context must still get the project, and old runs must be marked. Closing the app must still be able to stop an open.
4. **An old folder left after a move.** The data folder moves from C: to D:, the copy works, and removing the old folder fails because another program holds a file (2.1). The stale copy stays with no message, and moving back to C: fails at every start with "already exists". `finishCopy` (`internal/project/move.go`) only logs the failure, so `MoveProjects` records the new data folder and never cleans up again. The app must remember the folder, try the removal again at each start and tell the user which folder stayed. It must not block a move back, and it must never remove the folder a project is opened from.
   - TASK-098 also changes the move and reads the record of the last data folder. So don't hold that record back to force a retry. Keep the folders to remove apart from it.
5. **Moving a file breaks undo and match keys.** No user can reach this today: only tests call `MoveObject` (`internal/store/objects.go`). `moveRefs` logs a row under its old key when an `object_ref` key column changes, so Undo brings the old row back and leaves the new one. It also never calls `syncMatch`, so duplicate checks on an `object_ref` match column go wrong. The write goes through `Do`, so open pages get no table change. Fix all three, or remove `MoveObject` before anything uses it.

## Rules
- No new dependency.

## Done when
- A test that exports a stopped answer with an open fence, with later messages, in left-to-right and right-to-left text: every fence is closed.
- A test that undoes a turn that stored a file, exports, opens the copy, redoes and reads the file.
- A test that cancels the first opener while a second waits: the second gets the project, and runs left `running` are marked interrupted.
- A test where removing the old folder fails: the user is told, a later start removes it, and moving back works.
- A test with an `object_ref` primary key and match column: move, undo and redo leave one row and a right match key. Or `MoveObject` and its tests are gone, and the `move` row in SPEC 4.3 says it isn't built.
