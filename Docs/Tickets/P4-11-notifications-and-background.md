# P4-11 — Notifications and background mode
**Type:** Feature
**Status:** Done
**Gate:** 4 (Phase 4)
**Needs:** P4-10
**Requirements:** R-57, R-58

## Goal
The user hears when a scheduled run fails, and schedules keep running with the window closed and after a restart (SPEC 6.2, 6.7, 3.9, 5.12, 8.6).

## Scope
- **Failure notifications (6.2):** a scheduled or catch-up run that ends `failed` or `partial` shows a desktop notification and adds an entry to `_jenab_notifications`. `app.notify` shows one too (P4-04's seam).
- **Flag after three failures in a row:** the pipeline is flagged in the Pipelines tab and the project card. Its schedule keeps running, and the flag clears after a success.
- **Mother:** scheduled-run notices and failures are also shown in Mother's chat (8.6).
- **Background mode:** closing the window already hides it to the tray (5.12). Check that schedules run with the window hidden and the screen locked, and that a key read from the keychain needs no prompt (SPIKE-006).
- **Start at login:** asked when the first scheduled pipeline is saved (3.9), and in *Settings → General*. On Windows that's the current user's Run key; macOS and Linux wait for TASK-060.
  - Tests use a seam and never write the real Run key or any other registry value.
- **Rail:** the schedules item at the bottom of the rail lists the next runs across projects, with *Pause all* (5.12).
- **Bottom bar:** running pipelines show with their time so far; a click opens the pipeline (5.12).

## Done when
- Tests for the notification entry, the flag after three failures, the flag clearing after a success, and the Mother notice.
- A live check on a scratch data folder, never the user's own: a schedule fails with the window hidden, and the notification appears. It's a notification the test causes itself, with no system dialog.
- Start at login is tested only through the seam. The report says how it was checked by hand, if at all.

## Result
Done on 2026-12-21. Report: [P4-11-report](reports/P4-11-report.md).

- **Flag and alerts:** the streak is read from the run log (`store.FailureStreak`; partial counts, a success from any trigger ends it). Scheduled failures go to `_jenab_notifications`, a desktop notification and Mother, throttled by `failureKey` to the first failure, the flag, a different failure, then once an hour. P4-10's failed-before-start rows now also get a row at the flag.
- **Mother:** failures and clears as asides at once; other successes folded per pipeline into her next request; at most 50 waiting.
- **Pause all** in `config.yaml`; the rail's schedules menu and the bottom bar's runs; `PipelineService.Flags` for P4-12.
- **Start at login** behind `internal/login` (the Run key, `--background`), asked once by a toast; tests use the seam only.
- **Live check** (scratch data, bench build at the existing bench path): an every-minute pipeline failing with the window hidden wrote its run row and notification row, and the toast reached Windows. Windows added one notification-sender key on its own; nothing else was written.
- **Review:** five rounds (2M/9L, 1M/6L, 2M/10L, 3M/7L, 3L), all fixed. P4-10's TestClockSmallStepBack was made to wait for each minute's runs (it failed under load on main too).
- **Open:** the screen-locked keychain read wasn't rerun; the failure key is a best-effort heuristic with documented limits; macOS and Linux start at login wait for TASK-060.
