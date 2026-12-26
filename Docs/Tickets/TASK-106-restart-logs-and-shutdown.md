# TASK-106 — A restart must not lose typed text, a held log must not cost the old logs, and a quit must always end
**Type:** Task
**Status:** Open
**Gate:** 4
**Needs:** P1-02, P1-13, TASK-067

## Goal
A code review on 2026-12-25 found three faults in the app's restart (2.8), its logs and its quit. All three were found by reading the code; none was run or reproduced.

## Scope
1. **The update restart keeps what was typed.** With automatic updates, the user writes a long message, then switches to a browser. No turn runs, so within a minute the app restarts, and the message is gone. The `CanRestart` function in `cmd/desktop/main.go` checks only for work and for an active window. Text is kept in memory only, in `Threads.Drafts` (`internal/native/state/threads.go`). Either the automatic restart waits while unsent text or files exist, or they are saved and come back. The ticket decides and records it in SPEC (2.8).
2. **All unsent input counts.** Attached files live in the chat screen's `composer` (`internal/native/chat/composer.go`), which `CanRestart` can't see. A reply's quote is in the stores' `Quotes`. Text put back into the composer from `Threads.Fills` is not in `Drafts` until the user changes it. Point 1 covers these too, and every chat, not only the one shown.
3. **A held log file costs no logs.** A log viewer holds the current log open, so it can't be renamed. `writer.rotate` (`internal/logfile/logfile.go`) removes the oldest file and shifts the others before it tries that rename. Each later write does this again, so after a few lines all old logs are gone and the current file grows without limit. A failed rotation must change no old log, and wait before it tries again. Once the file is free, the next try rotates and the size cap holds again.
4. **A held older log costs nothing either.** `rotate` ignores a failed rename of an older file, and then renames a newer one over its neighbour. For example, with `jenab.log.2` held, `jenab.log.1` is overwritten at a rotation. No log may be overwritten unless it was moved first.
5. **The watchdog covers the whole quit.** The user quits while a `chats.db` write is stuck, for example on a disconnected disk. The window is hidden, but the process stays and keeps the app lock, so the next start says Jenab is already running. `run` in `cmd/desktop/main.go` calls `mcpHost.Close()` and `stores.Close()` before `Shutdown.Run` (`internal/lifecycle/shutdown.go`), which starts the 10 s watchdog. The wait for calls in `mcpHost.Close()` is bounded, but `Stores.Close` (`internal/native/state/stores.go`) runs the waiting saves with no deadline.
6. **Check first, then bound it.** How long a `chats.db` write can block was not checked. The first step is to check it. Then both calls run under the shutdown's deadline and its watchdog, still before the projects close. A stuck save must leave time to close the other projects. The deferred second `stores.Close()` in `run` must not then block: it waits for the first call to end.

## Done when
- A test that an automatic restart does not lose a draft, an attached file, a reply's quote or filled-in text, also of a chat not shown.
- A test that the restart still happens with nothing unsent, and that *Restart now* still works.
- A test with the current log's rename failing: after many writes every old log is unchanged, and the next rotation after it succeeds restores the cap.
- A test with the rename of an older log failing: no log's content is lost.
- A test of the quit order with a save that never returns: the process exit is called within the shutdown's limit.
- A test that the waiting layout saves are still written before the projects close.
