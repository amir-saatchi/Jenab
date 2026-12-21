# P4-11 report: notifications and background mode

**Branch:** `claude/unruffled-bose-c20226`

**Packages:**
- new `internal/login`;
- `internal/pipeline` (new files `alerts.go`, `schedules.go`; changes in `run.go`, `runner.go`, `scheduler.go`, `skipped.go`);
- `internal/store` (new file `streak.go`; `card.go`);
- `internal/agent` (new file `runs.go`; `agent.go`, `context.go`);
- `internal/app` (new file `schedules.go`; `services.go`, `settings.go`, `system.go`, `events.go`);
- `internal/config` (`scheduler.paused`, `scheduler.resumed_at`, `ui.start_at_login_asked`);
- `internal/native` (`state/schedules.go`, `shell/schedules.go`, the rail, the bottom bar, Settings → General, the login ask);
- `cmd/desktop` (wiring, `--background`, the bench build's in-memory Start at login, the opt-in `TestBackgroundLive`).

**New dependencies:** none.

## What was built

**The failure streak and the flag (`internal/store/streak.go`, SPEC 6.2).**
- `FailureStreak(ctx, pipeline, except)` and `FailureStreaks(ctx)` read the run log, newest first, at most 200 rows. The streak is the number of scheduled failures in a row.
- What counts:
  - A `failed` or `partial` row with trigger `schedule` or `catch_up` counts 1, plus the "same failure N more times" of a failed-before-start row (P4-10's decision 13; the parser moved here as `store.NotStartedFailures`, and `pipeline.NotStartedFailures` wraps it).
  - A success from **any** trigger ends it.
  - Other rows (manual or form failures, skipped, interrupted) are passed over.
- A pipeline is flagged at `store.FlagAfter` = 3. Nothing is stored: the flag is read from the run log, so there is no schema change.
- **The project card** marks a flagged pipeline in the full card: "flagged: its scheduled runs failed 5 times in a row; the schedule keeps running, and the next success clears the flag". The short card lists the flagged pipelines' IDs.

**Alerts of scheduled runs (`internal/pipeline/alerts.go`).**
- At a run's end (in `run.main`'s defer, after the row is final) and after a failed-before-start row is written, the Runner computes an `Alert`:
  - state and error;
  - `Before`, the streak before this run, and `Failures`, the streak after it;
  - `Repeats`/`Since`, the repeats told late.
- A failure is stored in `_jenab_notifications`: level `error`, source `run:<id>`, dedupe `failed:<run>`, a title such as "daily_btc failed", and a message such as "The scheduled run at 08:00 failed: … It failed 3 times in a row; its schedule keeps running." It is then handed to `Deps.Alerts`.
- **The throttle (Main-Session's addition).**
  - A failure is told at once in these cases:
    - the first failure of a streak;
    - the one that sets the flag;
    - a different failure.
  - "The same failure" is `failureKey` (`internal/pipeline/failurekey.go`): the run's state (failed and partial never match), the failing steps ("step a failed", "steps a1, b2 failed"), and the error with what varies between runs masked, then cut to 4 KB on a rune boundary (a text that isn't UTF-8 and has no rune start before the cut is cut at 4 KB) (the text is cut to 16 KB before masking, so an early time or address of another length doesn't move the cut):
    - times and dates: RFC 3339, RFC 1123 ("Sat, 27 Sep 2026 08:00:00 GMT"), syslog and ctime ("Sep 27 08:00:00"); clock times that are valid times with seconds or am/pm ("08:00:01", "10:30pm"), not a position ("at 3:14", "line 3:14", `main.go:12:34`); Unix times in seconds or milliseconds, in any script's digits;
    - UUIDs, IPv4 with its port, IPv6 in brackets with two colons or more and an optional zone (`[fe80::1%eth0]:80`; not `[404]` or a slice's `[5:3]`), `localhost:<port>`, `0x…` values of pointer length (9 hex digits or more; an exit code such as `0xc0000005` stays);
    - the value of a request, trace or correlation ID when it has a digit ("request id is required" stays), `req-…`/`req_…` tokens with a digit (`req_timeout` stays);
    - hex tokens: a group of 12 or more with a digit, or of 8 or more where digits and letters change places at least twice (`3f2a9c1e`, not `facade12`);
    - durations: Go's (`30.001s`, `1m30s`, `250ms`, and `250 ms`, `40 µs`, `900 ns`, as those units can't be anything else), and numbers with a unit written out (`3 seconds`, `250 milliseconds`); decimal separators include the Arabic `٫` and `٬`.
  - Tokens are bounded by any script's letters and digits (Go's `\b` is ASCII only), so Persian clock times and durations are masked too. Plain numbers stay: "HTTP 401" and "HTTP 503", "[401]" and "[503]", "exit 1" and "exit 2", "cell A1" and "cell B7" are different failures. The not-started count is taken off, only where it reads as one (`store.NotStartedError`). P4-10's failed-before-start rows use the same key. The key is a best-effort heuristic; its limits are under Open items.
  - While the same failure repeats it is told at most once an hour, saying "The same failure happened 59 more times since 08:02." The runs between are handed on as **quiet** alerts (`Alert.Quiet`): they only update the rail's count, with no entry, notification or notice.
  - A success that ends the streak is told at once and clears the throttle.
  - What was told last is kept in memory. After a restart it is read back from the current streak (`ProjectDB.LastStreakTold`): the newest of its runs with a failure notification, found by the notification's dedupe key `failed:<run>` (on the partial unique index; the query says `dedupe <> ''` so SQLite uses it, checked with EXPLAIN QUERY PLAN), reading at most the streak's 200 rows and never past its newest success. The streak's failures after it are the repeats, so a restart within the hour doesn't tell the same failure again, and the next one told still says how many times it happened since.
  - An every-minute schedule with a lasting failure writes about 26 notifications and notices a day, not 1,440.
  - **Failed-before-start rows** (P4-10's throttle) now also get a row for the failure that reaches the flag, so the flag is told when it happens and not up to an hour later: rows at the first failure, at the third, then hourly. Their runs without a row of their own send a quiet alert with the count, so the rail's count follows each one. A row's count is said in its notification and notice as other repeats are ("The same failure happened 59 more times since 08:02"), not as the row's raw text. Each record is one step under its pipeline's own lock (scheduled and catch-up starts run on their own goroutines; one project's slow store doesn't hold up another's, and the wait ends with the start's context); a start that works after the failure begins to be recorded (the generation is read before the record reads the pipeline or waits for the lock) moves the pipeline's generation on, so the record doesn't put an ended streak back. A schedule taken out or a project gone drops the pipeline's entries (`Runner.ForgetPipeline`, called by the scheduler). Its state is kept only once the row is written: a row that can't be written keeps the count, and the next run writes it. The rows say "1 more time"; rows from before still read. A failure whose own message ends like a count is written with "0 more times" after it, so it reads back as it is.
- **A success** is handed on too: Mother counts it (below), and it clears a flag.
  - A manual or form success is told only when it ends a streak (`Before > 0`), since it clears the flag.
  - The message names the trigger: "The scheduled run", "The catch-up run", "The run you started" or "The run from a form".
  - A manual or form failure isn't told.

**App glue (`internal/app/schedules.go`).**
- `RunAlerts` is `pipeline.Alerts`. For every alert, a quiet one too, it updates the scheduler's copy of the flag (`SetFailures`), for the rail. A quiet alert stops there.
- Mother hears of every scheduled or catch-up end, and of a manual success that clears a flag (`agent.RunNotice`).
- A desktop notification shows for a scheduled or catch-up failure, and for a success from any trigger that clears a flag ("Prices: daily_btc ran again"), since the flag was told on the desktop. Its title starts with the project's name.
- `Notification.Pipeline` and `Open.Pipeline` are new. A pipeline's notification has the ID `pipeline-<project>-<pipeline>`, so a newer one replaces the older. A click shows the window and opens the project with its Pipelines tab.
- `app.notify` now shows on the desktop (P4-04's seam, `DataSteps.Notify`). The title is "<project>: <title>", and each entry has its own ID. A click opens the project.
- The notifications of runs wait for the window to be ready (a catch-up run can end before it is), off the runner's goroutines. A shown one logs "app: desktop notification shown".

**Mother (`internal/agent/runs.go`, SPEC 8.6, 3.1).**
- `Orchestrator.RunEnded(p, RunNotice)` is called with each scheduled end.
- **A failure, or a success that clears a flag,** is written into Mother's chat at once, as an aside notice (`chat.NoticeRunFinished`) in her last turn.
  - While Mother is in a turn, the notice waits and is written when the turn ends (`flushRuns`), so it never comes between a tool call and its result.
  - Example: "[run daily_btc finished 2026-09-27 08:00: failed: step fetch failed: …; its scheduled runs failed 3 times in a row, so it is flagged; its schedule keeps running; run_status r_… has the details]".
- **Other successes** aren't written one by one: the newest per pipeline waits for her next request and says how many earlier scheduled runs since then worked too. A schedule every minute doesn't fill her history.
- A failure or a clear drops that pipeline's waiting success, which is older news, so Mother never reads a pipeline as healthy after it failed. What waits is given in the order the runs ended.
- A notice whose write fails isn't lost: it is put back (`putBackRuns`) for her next request, or the end of her current turn. Notices put back before her chat was known (the project didn't open) are flushed at the end of her runner too.
- The failures and clears that wait are bounded at 50 (a read-only project whose Mother isn't used): the oldest plain failure goes first, a flag or a clear only when nothing else is left; the drop is logged, and Mother reads one line first, "[12 earlier run notices since … were dropped, as too many waited; run_status shows the runs]" ("1 … was dropped"); put back after a failed write, the line's count goes back with them, so it isn't doubled. Whether a chat is hers is a lookup only, so a flush never makes her chat; a chat that isn't found (deleted since, or a slow store) is logged at debug and the notices wait. A success that reaches her after a newer failure of its pipeline is dropped, whether it comes live or put back.
- The notices start no turn. The native chat shows them as asides (`rows.go`).

**Pause all (SPEC 5.12; Main-Session's decision 2).**
- `Scheduler.SetPaused(on)`: while on, no scheduled or catch-up run starts, and the times that pass are handled without one. Manual and form runs still work.
- A resume counts from now, so nothing of the pause is caught up. `SetPaused` returns the resume's time.
- It is kept app-wide in `config.yaml` through the comment-keeping writer:
  - `scheduler.paused`;
  - `scheduler.resumed_at` (a key added beyond the agreed one), which the next start reads as `SchedulerDeps.Paused`/`Resumed`, so a restart doesn't catch up the pause. Missed times count from the latest of the run log, the pipeline's last change and `resumed_at`, so a stale or missing `resumed_at` changes nothing.
  - **Pause all cleared by hand** in config.yaml while the app was closed: the app can't tell when, so the times missed since the last run are caught up as after any time it was closed (one catch-up run per pipeline, within the 24-hour window). Pausing and resuming in the app avoids this.
- The scheduler logs it at start when it is on.
- A save of the Settings screen keeps these two values and `ui.start_at_login_asked` as they are now, so a screen opened before a Pause all doesn't undo it (`Settings.save`).
- If the config can't be written, the scheduler goes back and the error shows.

**The rail and the bottom bar (`internal/native`).**
- `app.PipelineService`:
  - `Schedules` gives Pause all, the next 20 runs across projects with their failure counts, every flagged pipeline without a cap (`Scheduler.Flagged`, paused ones included), and the runs queued or running in every project (`Runner.Active`). It reads only memory.
  - `PauseAll`.
  - `Flags(project)`, for P4-12's Pipelines tab.
- `state.Schedules` reads it every 2 s while the window shows, as the bottom bar's readings do. The ticker starts only where the window's visibility is given (the app); the native tests have none, so they read on demand and start no ticker goroutine.
- **The rail's Schedules item** replaces the disabled button.
  - Its count is every flagged pipeline, in red, also those past the 20 listed or with their schedule paused; its label says when everything is paused.
  - The menu lists:
    - the runs in progress ("fetch · Prices — Running: fetch 2m 05s");
    - the next runs ("daily_btc · Prices — tomorrow 08:00 · flagged: failed 3 times in a row");
    - flagged pipelines the list leaves out ("Flagged: failed 4 times in a row · its schedule is paused" when the user paused it, `Upcoming.Paused`, else "· later");
    - "No pipeline runs on a schedule." only when none of these is listed;
    - Pause all or Resume all.
  - Choosing a run opens its project's Pipelines tab.
- **The bottom bar** shows the open project's runs with their time so far ("▶ fetch 2m 05s", "slow queued"), else its next run ("Next: daily_btc today 08:00", or "Schedules paused"). A click opens the Pipelines tab.

**Start at login (`internal/login`, SPEC 3.9).**
- `login.Starter{Open, Exe}` is the seam over a `Values` store.
  - `login.Windows()` opens the current user's `Software\Microsoft\Windows\CurrentVersion\Run`. It is used only by the real app and never in tests.
  - Elsewhere the Starter is empty, so it is unsupported (TASK-060).
- On, the value `Jenab` is `"<exe>" --background`, with the path quoted.
- Off deletes the value only if it starts this exe, so another copy's value stays.
- `Enabled` reports on only for this exe.
- `--background` starts the app with the window hidden (`WindowOptions.Hidden`). The tray, a notification, or a second launch without the flag shows it. A second launch with the flag, as at login while a copy runs, doesn't.
- **The ask, once.**
  - The scheduler's new `SchedulerDeps.Scheduled` hook hears of a save that gives a pipeline a schedule it didn't have, or unpauses it.
  - If start at login is supported, off, and `ui.start_at_login_asked` is false, the app sends `app:login_ask`.
  - The UI shows a sticky toast: "Run schedules after a restart?" with the action "Start at login". The ask counts as shown when it shows (`LoginAskShown`), so it doesn't come again.
  - While the window is hidden (a `--background` start, or closed to the tray) the ask waits and isn't counted; it shows with the first tick after the window shows (`Stores.windowShown`).
- **Settings → General** has a "Start at login" switch where it is supported.
- **The bench build** keeps Start at login in memory (`benchLogin`), so no bench run can write the Run key.

**Background mode.**
- Closing the window already hides it.
- Schedules run with it hidden: the live check below starts the app hidden.
- **Keychain without a prompt:** the keyring is `zalando/go-keyring`, which uses `CredRead` on Windows. It never prompts, and SPIKE-006 measured reads with the screen locked (Gate 2: "works with the screen locked").
  - I didn't read or write the user's Credential Manager for this ticket. The bench build keeps secrets in memory, so the live check doesn't touch it either.
  - The screen-locked part wasn't run again: I didn't lock the PC.

## Decisions

1. **Partial counts toward the flag**, as failed does: SPEC 6.2 notifies on `partial`, and a run that keeps failing steps is a failing schedule. A **success from any trigger ends the streak**: a manual run that works shows the pipeline works again. A manual or form *failure* doesn't count: the flag is about the schedule.
2. **The flag is read from the run log, never stored.** It is P4-10's decision 13 with partial rows and any-trigger successes added: no schema change, and it survives restarts and run-log trimming of old rows (200 rows at most are read).
3. **The alert throttle** (Main-Session's addition to my proposal 3): first failure, flag, a different failure, or a success after a flag notify at once; the same failure at most once an hour with the count since. The comparison is `failureKey` (state, steps, error with times, IDs and durations masked; plain numbers kept), shared with P4-10's rows. Its memory, repeats included, is read back from the current streak after a restart, so a daily start at login doesn't retell a failure told within the hour.
4. **Mother:** failures and clears at once as asides (never inside a turn); other successes folded, newest per pipeline, until her next request.
5. **Pause all is app-wide in config.yaml** (`scheduler.paused`, `scheduler.resumed_at`). A resume counts from now; the start reads both. A pipeline's own pause (6.10) is separate and unchanged.
6. **The card flag, a service call (`PipelineService.Flags`) and the rail's mark**; the Pipelines tab's list stays with P4-12 (Main-Session's decision 4). Until P4-12, "opens the pipeline" opens the project's Pipelines tab, which still says "No pipelines yet".
7. **The Run value is `"<exe>" --background`**, quoted; off deletes only this exe's value.
8. **The ask is a toast, counted as asked when it shows.** A dialog would be a system dialog; a toast that can be closed without an answer would otherwise ask at every new schedule. Settings → General keeps the switch.
9. **Desktop notifications go through MyGo's notification (a tray-icon balloon that Windows shows as a toast).** MyGo writes no registry values for it; Windows itself records tray icons (below).
10. **The rail and the bottom bar poll** `Schedules` every 2 s while the window shows, as the bar's memory reading does, instead of a new run-status event: the lists are in memory, and the bar already polls.

## Tests

`internal/store`:

| Test | Covers |
|---|---|
| `TestFailureStreak` | the streak over failed, partial, not-started rows with their counts (1 + 1 + 8 = 10), `except` (2), a form success ends it (0), `FailureStreaks` per pipeline |
| `TestCardFlag` | the flag in the full and the short card at 3, none at 2 |

`internal/pipeline` (fake clock, the real Runner and scheduler):

| Test | Covers |
|---|---|
| `TestVaryingFailureThrottled` | **an error that changes every run** (a duration, a time and a request ID): told at the first failure and the flag only, 2 entries over 11 runs; the 9 between are quiet alerts with the counts (11 at the last) |
| `TestFailureKey` | the same failure across durations, times, IDs and the not-started count; different for another step, another error or other words; **failed and partial never the same** |
| `TestAlertThrottleAfterRestart` | after a restart the same failure within the hour isn't told again (read back from the notification); an hour on it is |
| `TestFailureAlerts` | **an every-minute schedule failing**: the first failure and the flag at 3 are told and stored (2 notifications by 08:05, streak 6); the hourly retell at 09:02 with "59 more times since 08:02"; a different failure is told at once; **a success clears the flag** ("p ran again", no notification row); a new streak starts at 1 |
| `TestFailureStreakTriggers` | **partial counts** and is told, hourly ones each told, the third flagged; a manual failure isn't counted or told; **a manual success ends the streak** and is told once (`Cleared`); a manual success with no streak isn't told |
| `TestNotStartedAlerts` | failed-before-start rows: told at 1 and **at the flag (08:02, 3)**; the runs between rows are quiet alerts with counts 2 to 62; the hourly row at 09:02 is told at 63 |
| `TestNotStartedThrottled` (P4-10, changed) | rows at 08:00, 08:02 (the flag, standing for 2) and 09:02 (standing for 60), then a different failure at once |
| `TestPauseAll` | Pause all: no scheduled or catch-up runs over a sleep, manual runs work, resume counts from now, upcoming times after resume, logged |
| `TestPauseAllAtStart` | paused at start: nothing runs; a start after a resume catches up from the resume only; **a stale `resumed_at`** counts from the run log; **a pause cleared by hand** catches up once |
| `TestUpcoming` | the rail's list: sorted, capped, paused pipelines left out, failures carried; `Flagged` lists a paused flagged pipeline too |
| `TestScheduledHook` | the ask's hook: a new schedule and an unpause are heard; a changed schedule, a pause and the start's own read aren't |
| `TestOneRunPerPipeline` (added to) | `Runner.Active` lists running runs oldest first, none once they ended |
| `TestNotStartedFailures` | the parser through its new home |

`internal/agent`:

| Test | Covers |
|---|---|
| `TestRunNoticesInMother` | **the Mother notice**: a failure written at once as an aside with the flag; successes folded until her next request ("2 earlier scheduled runs since … worked too"); a clear says "this ends 4 failures in a row, and the flag is cleared" |
| `TestRunNoticeDuringTurn` | a failure during Mother's turn waits and is written after it |
| `TestRunNoticeOrder` | **a held success followed by a failure**: the success is dropped, the failure reaches her request; what waits is given in the order the runs ended |
| `TestRunNoticesKeptWhenAWriteFails` | a write that fails keeps the notice: written at the end of her next turn, a success at the request after |

`internal/app`:

| Test | Covers |
|---|---|
| `TestPauseAllService` | Pause all into config.yaml (`paused: true`, `resumed_at`), **a stale Settings save doesn't undo it**, no scheduler lists nothing and refuses |
| `TestStartAtLogin` | **through the seam**: on writes `"C:\Apps\Jenab\jenab.exe" --background`, `start_at_login_asked: true` in config.yaml, off removes it, the ask shown, unsupported is a `KindInvalid` with `login.ErrUnsupported` |
| `TestRunAlerts` | the glue: a scheduled failure's notification (title "Prices: daily failed", pipeline set, no chat), Mother's notice with `Flag` 3, the flags; plain success → Mother only; a quiet failure → flags only; **manual clear → Mother and a notification** ("The run you started at …"); manual failure → nothing; form success → flags only; catch-up clear → "ran again"; a notification that fails is logged |
| `TestLoginAsk` | asked once; not when on or answered; not without a Starter |

`internal/login`: `TestStarter`, `TestStarterOtherCopy`, `TestStarterUnsupported`, `TestBackground`, all on a map; `login.Windows` is never called in tests.

`internal/native`:

| Test | Covers |
|---|---|
| `TestSchedulesStore` | reads only while the window shows; run texts ("fetch 2m 05s", "slow queued"), next per project, the flagged count with one outside the list; Pause all; a failed resume shows a toast and keeps paused |
| `TestSchedulesTexts` | today/tomorrow/date in the user's zone; elapsed texts |
| `TestLoginAskWaitsForTheWindow` | **an ask while hidden** isn't shown or counted; it shows once the window does, once for two asks, and not again |
| `TestLoginAskAndPipelinesOpen` | the ask's toast and action, counted as shown; a failed switch goes back with a toast; a pipeline's notification click opens the Pipelines tab |
| `TestTheSchedules` (screen) | the rail's menu with a running and a flagged pipeline, and a flagged one outside the list ("Schedules: 2 flagged"), choosing one opens the Pipelines tab, the bottom bar's "▶ fetch 1m 05s", Pause all and the paused menu with Resume all |

`cmd/desktop`: `TestIsBenchBuild`: the live check refuses an exe that isn't a bench build (it reads the Go build info, `-tags=bench`, without running it); the test binary and a missing file are refused. `TestBackgroundLive` is the opt-in live check below.

Checks run: `go build ./...`, `go vet ./...`, `go vet -tags bench ./cmd/...`, `GOOS=linux go vet` on `internal/login`, `internal/app` and `cmd/desktop`, gofmt on the changed files, and `GOPROXY=off GOMEMLIMIT=1500MiB go test -p 2 -short ./...`.

## Live check

`TestBackgroundLive` (`cmd/desktop`, opt-in) ran a bench build (`go build -tags bench`, written to `D:\DEV\Burrow\bin\jenab-bench-app.exe` as Main-Session allowed) on a scratch home in my scratchpad: LOCALAPPDATA, APPDATA, USERPROFILE, TEMP and TMP all there, so the data folder, the lock and the single-instance socket were the scratch ones, and secrets and Start at login were in memory. The test seeds a project with `live_fail`, which runs every minute and fails at run time with no network (`json.extract` on `{broken`), starts the app with `--background`, reads the bench control's `/state` every 5 s, and quits it through `/quit`. No provider call, no system dialog, no other process touched.

Result (second run, 00:22–00:23 local; the first run's app side was the same, and its harness hung after it, a test bug fixed since):
- the log: `app: start … background=true`; `pipeline: scheduled run told … pipeline=live_fail … status=failed failures=1` at 00:23:00.305; `app: desktop notification shown … pipeline=live_fail` at 00:23:00.307;
- the window was hidden in all 7 reads (`shown: false`), shown in none;
- `_jenab_runs`: the run, trigger `schedule`, `failed`, "step parse failed: input is text that starts with {, so it was read as JSON, but it isn't JSON: …";
- `_jenab_notifications`: source `run:<id>`, level `error`, "live_fail failed": "The scheduled run at 00:23 failed: step parse failed: …";
- the app quit cleanly ("app: shut down").

**What Windows wrote under HKCU** (read only, before and after; I wrote no registry value):
- `HKCU\Software\Microsoft\Windows\CurrentVersion\Notifications\Settings\NotifyIconGeneratedAumid_<id>` is new: Windows' notification platform registered the tray balloon's sender. Its `LastNotificationAddedTime` is 20:53:00Z (00:23 local) and `PeriodicNotificationCount` 2, the toasts of the two runs, which shows the toast reached Windows.
- `HKCU\Control Panel\NotifyIconSettings`: no new entry; the entry for this exe path existed from earlier bench runs (74 entries before and after).
- MyGo itself writes no registry value for a notification: it shows a balloon on a tray icon (`Shell_NotifyIcon`, `internal/windows/tray.go`), which Windows 10 and 11 show as a toast; no AppUserModelID registration, no Start-menu shortcut.

To run it again:
`$env:GOPROXY='off'; $env:JENAB_BACKGROUND_LIVE='<new scratch folder>'; $env:JENAB_BACKGROUND_EXE='<bench build>'; go test ./cmd/desktop -run TestBackgroundLive -v -timeout 9m`

## Open items

- **The project card is rebuilt at a turn's start**, not when only a flag changes: Mother learns of the flag from her notice; the card has it from her next turn.
- **The throttle's key is a best-effort heuristic, and will stay one.** A wrong merge delays a notice by up to an hour (the count still goes up, and a different state or step is never merged); a wrong split sends one notice more. Known limits:
  - Splits: a varying bare number ("after 3017 tries"), a short hex word, temp file names, a varying clock time without seconds or am/pm ("at 10:30"), dates in formats other than RFC 3339, RFC 1123, syslog and ctime, hex values in non-ASCII digits, and anything that varies past the first 16 KB.
  - Merges: two failures that differ only in a masked part (two different 9-digit-or-longer `0x` values, two different IP addresses or IDs, two times).
  - A failed-before-start row's count is read from its text: a message that itself ends like a count is written with a count of 0 after it so it reads back right, but the key ignores such a tail in the message.
- **"Opens the pipeline"** opens the project's Pipelines tab; the tab's list and the pipeline page come with P4-12, which can use `PipelineService.Flags` and `Open.Pipeline`.
- **macOS and Linux** have no Start at login yet (`login.ErrUnsupported`; the switch doesn't show); TASK-060.
- **A hand check of the Run key wasn't done**: no check may write the real Run key on this PC. If the user wants one: build the real app (not the bench build), turn on Settings → General → Start at login, and look at `HKCU\Software\Microsoft\Windows\CurrentVersion\Run` for the value `Jenab` = `"<path to Jenab.exe>" --background`; sign out and in, and the app should run with no window (tray icon only); turn the switch off and the value is gone.
- **The screen-locked part of background mode** was not run again (SPIKE-006 measured it); I didn't lock the PC.
- **app.notify on the desktop** has no throttle of its own: a pipeline that notifies every minute shows a toast every minute. Its dedupe key (P4-04) keeps repeats out when the pipeline sets one.

## SPEC text suggestions

- **6.2 (Failures):** "A scheduled or catch-up run that ends failed or partial adds an entry to `_jenab_notifications` and shows a desktop notification: the first failure, then at most once an hour while the same failure repeats, saying how many times since. A different failure, the third in a row (the flag), and a success after a flag notify at once."
- **6.2 (Flag):** "A pipeline is flagged when its scheduled runs failed three times in a row; partial runs and runs that couldn't start count. A success from any trigger clears it; manual failures don't count."
- **8.6:** "Scheduled-run failures, and a success that clears a flag, are written into Mother's chat at once as notices (after her turn if she is in one); other successes wait for her next request, the newest per pipeline with how many before it worked."
- **5.12 (Rail):** "The schedules item lists the runs in progress and the next 20 scheduled runs across projects, flagged pipelines marked, with Pause all / Resume all. Pause all is kept in config.yaml (`scheduler.paused`); resuming doesn't catch up the pause."
- **3.9:** "Start at login is asked once, as a toast, when a save first gives a pipeline a schedule while it is off. On Windows it is the current user's Run value `Jenab` = `"<exe>" --background`, which starts the app with its window hidden."
- **2.1 (config.yaml):** add `scheduler.paused`, `scheduler.resumed_at` and `ui.start_at_login_asked`.

## Review round 1

| Finding | Fix |
|---|---|
| M1 held success after a newer failure | a failure or clear drops the pipeline's waiting success; `takeRuns` orders by end time; `TestRunNoticeOrder` |
| M2 throttle on exact text | `failureKey` (state, step, error without numbers, durations, times, IDs), shared with P4-10's not-started rows; `TestVaryingFailureThrottled`, `TestFailureKey` |
| L1 suppressed failures skip the count | quiet alerts reach `RunAlerts`, which updates `SetFailures` and stops |
| L2 flagged count from the capped list | `Scheduler.Flagged` (no cap, paused included) → `Schedules.Flagged`; the rail counts and lists them |
| L3 config keys | `ui.login_asked` renamed `ui.start_at_login_asked`; `scheduler.resumed_at` recorded above; a stale or missing one counts from the run log, and a hand-cleared pause catches up once, both tested |
| L4 manual clear without a notification; wording | a clear notifies from any trigger; the message names the trigger |
| L5 notices lost on a failed write | put back for the next request or the turn's end; `TestRunNoticesKeptWhenAWriteFails` |
| L6 live test with a normal build | `isBenchBuild` reads the build info before starting it; `TestIsBenchBuild` |
| L7 ask counted while hidden | the ask waits for the window; `TestLoginAskWaitsForTheWindow` |
| L8 failed and partial the same | the state is part of the key |
| L9 throttle forgotten at restart | read back from the newest failure notification; `TestAlertThrottleAfterRestart`; the repeat count since is lost (fixed in round 2, L5) |

## Review round 2

| Finding | Fix |
|---|---|
| M1 numbers merged failures | `failureKey` masks only times, UUIDs, IPs and ports, request IDs, hex tokens and durations (`\p{Nd}` digits); "steps a, b failed" handled; `TestFailureKey` adds HTTP 401/503, exit 1/2, cell A1/B7, row 12/13, the plural form; `TestFailureAlerts` uses "bad value 1/2" again |
| L1 not-started repeats skip the count | a quiet alert with the count for each run without a row; the run that reaches the flag gets its row at once; `TestNotStartedAlerts`, `TestNotStartedThrottled` |
| L2 put-back notices | (a) bounded at 50, newest kept; (b) `runNoticeNow` returns Mother's chat, and `flushRuns` takes notices put back without it when the chat is hers; (c) one `addSuccess` for live and put-back successes; `TestRunWaitingBounds`, `TestRunNoticesWithoutMotherFlushed` |
| L3 rail menu | `Upcoming.Paused`; "no next time" otherwise; the empty line counts the flagged ones listed; `TestSchedulesOnlyAPausedFlag` |
| L4 fake shares Flagged | cloned |
| L5 restart | `LastStreakTold`: current streak only, looked up by dedupe key, bounded by the streak, repeats counted; `TestLastStreakTold` |
| L6 default.yaml | `# resumed_at:` listed under `scheduler` with what it does |

**TestRemovingAProvider.** `go test -count=30 -run TestRemovingAProvider ./internal/native/settings/` on detached worktrees of 45552e0 and of main 82c9a85 in my scratchpad, each alone and next to `go test -p 2 ./internal/pipeline/`: 120 runs, all passed, no panic. The branch's 30 runs took about 12 s against 7 s on main. The Schedules ticker now starts only where `Visible` is given, so the native tests run no ticker goroutine, as on main; the same 30 runs now take about 7.6 s.

## Review round 3

| Finding | Fix |
|---|---|
| M1 bracket rule ate `[404]` | IPv6 brackets need a colon inside; `[401]`/`[503]` and `status [404]` tested |
| M2 hex rule ate `facade12` | a token is 12 or more with a digit, or 8 or more where digits and letters change places twice; tested |
| L1 `\b` is ASCII only | the rules are bounded by Unicode letters and digits (`maskRule.apply`), with the prefix kept; Persian clock, date and durations tested |
| L2 over- and under-masking | `main.go:12:34`, `req_timeout`, "request id is required/missing/invalid", "exit 1 ms", "item 2 m" stay; 10- and 13-digit Unix times and `0x…` masked; all in `TestFailureKey` |
| L3 not-started rows' repeats | `alert` reads the row's count (`store.NotStartedRepeats`) into `Repeats`/`Since` and shows the error without the raw tail; `TestNotStartedAlerts` checks "1 more time since" and "59 more times since" in the message and the notification |
| L4 a failed row write lost the count | the state is kept only after the row is written; a failure counts the run and the next run writes; `TestNotStartedFlagRowWriteFails` (the flag's row at 08:03 standing for 3, told at 4 with 2 repeats) |
| L5 concurrent records | starts run on their own goroutines (`Scheduler.start` uses `wg.Go`), so each record is one step under `Runner.notStartedMu` |
| L6 the index | `AND dedupe <> ''`; EXPLAIN QUERY PLAN says `USING INDEX _jenab_notifications_dedupe`; a missing table reads as none |
| L7 silent cap | plain failures dropped first, logged, one "dropped" line first for Mother; `TestRunWaitingBounds` |
| L8 flush made Mother's chat | `ChatsDB.Chat` lookup and its kind; `TestRunNoticesWithoutMotherFlushed` checks another chat's end leaves them |
| L9 tests | the plural pair is a real differ; `TestLastStreakTold` has manual, form, skipped and interrupted rows, 205 more rows, no notifications table |
| L10 grammar and keying | `store.SameFailures(n, since)` says "1 more time" (rows and notices); old "1 more times" rows still read; the key is made once, of the first 4 KB |

## Review round 4

| Finding | Fix |
|---|---|
| M1 the cut | cut to 16 KB on a rune boundary, mask, then cut to 4 KB on a rune boundary (`cutRunes`); `TestFailureKey` has 8 KB traces after an RFC 3339 against a short time, a long against a short IP and port, two pointer lengths, and a multi-byte rune on the boundary |
| M2 merges | (a) IPv6 needs two colons: `[5:3]`/`[7:2]` stay apart; (b) clock times only when valid (hour 0–23 or 1–12 with am/pm, minutes 0–59) and with seconds or am/pm: "at 3:14"/"9:22", "line 3:14", "25:61:00" stay; (c) `0x` only with 9 hex digits or more: `0xc0000005`/`0xc0000135` stay apart; all tested both ways |
| M3 one lock | a lock per pipeline (`notStartedKey`, a one-slot channel made under `r.mu`), given up when the start's context ends; `TestNotStartedLock` |
| L1 Start's delete | Start moves the pipeline's generation on with the delete; a record stores its state only if the generation is unchanged; `TestNotStartedRecordAfterStart` makes a start happen during the flag row's write |
| L2 Persian | `٫` and `٬` are separators; Unix times take any script's digits (`digitValue`, `TestDigitValue`); hex stays ASCII (listed as a limit); tests for `۳٫۵s`, `۱٬۲۰۰ms`, Persian Unix times and clock times with seconds |
| L3 splits | `250 ms`/`1200 ms` and µs/ns with a space (the "exit 1 ms" pin is now a same pair); `10:30pm`/`11:45pm`, `9:05 AM`; RFC 1123, syslog and ctime dates; `[fe80::1%eth0]:80`; temp names listed as a limit |
| L4 user text | `store.NotStartedRow` writes "0 more times" after a message that ends like a count; `failureText` is `store.NotStartedError`, which cuts only a tail `NotStartedRepeats` accepts; `TestNotStartedRow`; the residual is listed |
| L5 grammar | "1 earlier run notice … was dropped"; tested |
| L6 tests | `t.Fatal` on an empty take; a put-back keeps one dropped line with its count; a flush over the bound writes the dropped line first (the oldest plain failure dropped) |
| L7 flush lookup | a lookup error is logged at debug; `TestRunNoticesFlushChatNotFound` (a deleted chat and one never made). A timeout has no seam to inject; it takes the same branch |

## Review round 5

| Finding | Fix |
|---|---|
| L1 entries never dropped | `Runner.ForgetPipeline`: the scheduler calls it (through an optional interface on `Scheduled`, outside its lock) when a schedule is taken out (`update` with nil) and when a project goes (`dropProject`); a record under way keeps nothing, as `notStartedCurrent` also checks the slot is still the pipeline's; `TestNotStartedForgotten`, `TestNotStartedLock` |
| L2 generation read late | read in the first `r.mu` section (`notStartedSlot`), before `DB.Config` and the wait for the lock; `TestNotStartedLock` moves it on while a record waits |
| L3 invalid UTF-8 cut to nothing | `cutRunes` cuts at the limit when no rune start is found; `TestCutRunes` |

### P4-10's TestClockSmallStepBack under load

Main-Session's rerun without `-short` failed it once on the a301101 merge: the 10:00 and 10:01 runs came back in the wrong order. Under load, next to the store and agent tests, 50 runs failed it 3 times on main 82c9a85 and once on the branch, so this branch doesn't cause it. One of main's failures was a "skipped … was still running" row, a second symptom of the same cause. The test moves the clock on without waiting for the runs it started. A start goroutine the machine holds back then starts its run after the next minute's run (run log order is by start time), or is still running at the next check. The test now waits for each minute's runs to end (their rows, then `Runner.Wait`) before moving the clock. It passed 100 of 100 runs under load. The scheduler is unchanged. The scheduler is right to skip a check while a run is still going.

The agent tests failed the same way on main and on the branch under that load without `-short`: "fatal error: select on synctest channel from outside bubble" in `net.(*Resolver).lookupIP`, a DNS lookup inside a synctest bubble on Windows. It isn't part of P4-11; it needs its own look.
