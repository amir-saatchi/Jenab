# P4-10 report: the scheduler and catch-up

**Branch:** `claude/optimistic-mendel-c288e4` · **Packages:** new `internal/cron`, new `internal/power`; `internal/pipeline` (new files `scheduler.go`, `skipped.go`; in `runner.go` the pause check, quiet opens for scheduled runs and a failed row for a scheduled run that can't start), `internal/store` (new file `schedule.go`), `internal/view` (`formats.go`: the cron check moved out), `internal/project` (`manager.go`: the folder scan remembers non-project folders), `cmd/desktop` (wiring) · **New dependencies:** none (gronx approved, then declined: decision 1)

## What was built

**Cron (`internal/cron`, SPEC 6.2, SPIKE-014).**
- `Parse(expr, now)` and `Check(expr)`: P4-02's strict 5-field check, moved here from `view/formats.go` with its messages unchanged, plus:
  - the **9-year lookahead**: an expression with no run in the next 9 years is refused ("has no run in the next 9 years"); 29 February from 2096 (next run 2104) passes;
  - **long steps** (`*/60`, left by P4-02): a step longer than what it steps over matches only its start, so it is refused with what to write instead ("the step 60 is longer than * (0 to 59), so it would match only 0; write 0 instead"). `*/59`, `0-10/10` and `0 0 * * 0-7/7` still pass.
- `Schedule.Next(t, loc)`: the first run strictly after `t`, in `loc`, with **cronie's DST rule**: the search runs on the plain wall clock (no DST there) and each wall time is mapped back to the zone, as SPIKE-014's `dst.go` did:
  - a fixed-time job (minute and hour don't start with `*`) whose time is skipped runs once at the first instant after the gap; one whose time repeats runs only the first time;
  - a `*` job follows the real clock: it runs in both passes of a repeated hour, and nothing is caught up in a skipped one.
- **Day matching is classic cron**: with both day fields restricted either matches; a day field starting with `*` makes it AND.
- The wall-clock search walks day by day over the parsed field sets (at most ~3,300 days for 9 years), then takes the day's first matching hour and minute. `Schedule.Fixed()` tells fixed-time jobs.
- `view.CronCheck` is now `cron.Check`; `view.checkCron` wraps it, so P4-02's tests run unchanged. `time/tzdata` stays imported in `view`.

**Scheduler (`internal/pipeline/scheduler.go`).**
- `NewScheduler(SchedulerDeps{Context, Runs, Projects, Location, Clock, Power, Log})`, `Start()`, `Stop()`, `Changed(project.ConfigsChanged)`, `NextRun(project, pipeline)`.
- **Registration (2.7):** `Start` lists the projects and reads each one's `_jenab_pipelines` and its run log through a read-only connection of its own (`store.OpenProjectReadOnly`), then closes it. No project is opened in the app, so none stays open. A project is opened when its run starts (the Runner's `Start`).
- **Wall-clock check (SPIKE-004):** one timer at a time, set for the next minute (+250 ms), compares the wall clock (monotonic reading stripped) with each pipeline's next time. Job times are never long timers. Resume events give a check at once.
- **Missed times:** a time found due more than 2 minutes late was missed. Only times in the last 24 hours count.
  - `catch_up: once` (the default): one run, trigger `catch_up`, however many were missed.
  - `catch_up: skip`: each missed time is recorded as a `skipped` run (trigger `schedule`) saying why, for example "skipped: the scheduled time 2026-09-27T08:00:00Z was missed (the computer was asleep 2026-09-27 07:50–2026-09-27 11:00), and catch_up is skip". A time that is on time still runs. At most 24 rows per check; the oldest says how many earlier ones it stands for.
  - At the start, missed times count from the later of the pipeline's newest scheduled or catch-up run (`store.LastScheduled`, skipped rows included) and its last change (`updated_at`: a save, pause or resume), within 24 hours.
- **Sleep and wake:** on Windows, `internal/power` registers `PowerRegisterSuspendResumeNotification` through `golang.org/x/sys/windows` (no cgo). Suspend and resume times are logged ("asleep_from", "asleep_to", "asleep_for"). A catch-up log line says why times were missed ("the computer was asleep 07:54–10:54", "the app wasn't checking …", "the app was closed"). Without events (another OS, a missed event), two checks more than 2.5 minutes apart are logged as a gap and handled the same way.
- **Clock set back:** a fixed-time job doesn't run its times again. A `*` job follows the real clock when the clock went back an hour or more, as on the day DST ends; a smaller step (a time sync's correction) never runs a time that ran already: each job keeps its newest handled time, and its next time counts from the later of that and now. Logged.
- **Changes (2.7, 6.10):** saving, deleting, pausing or resuming a pipeline, and undoing those, reach `Changed` through the projects' config events (`SchedulerEvents` wraps the Publisher in `cmd/desktop`). `Changed` only queues (it runs on the writer); the loop reads those pipelines again from the open project (`OpenQuietly`), one goroutine per project, and waits at most 2 s for them: a project slow to open doesn't hold up the other pipelines' times, and its change applies (with a check) when the open is done. An open that fails puts the change back for the next check, so a save or a pause is never lost. A save that keeps the schedule and zone keeps the next time; a new schedule, or a resume, counts from now, so nothing from a paused spell is caught up.
- **Pause:** a paused pipeline gets no scheduled or catch-up run. The Runner also refuses a scheduled or catch-up start of a paused pipeline with `ErrPaused` (a pause between the check and the start). Manual and form runs still work.
- **Projects that come and go:** every 5 minutes, in the background, the project list (which also points the registry at a project folder moved back into the projects folder) is compared with the projects whose schedules are registered: an added one (imported, copied in) is read, one no longer listed is dropped. A project the app opens whose schedules aren't registered is read at once (`SchedulerEvents.Activity` → `Scheduler.Opened`). A run that can't start because its project is gone (not in the registry, or its folder gone) drops that project's schedules, with one log line. A project from before pipelines registers nothing and warns nothing; its saves after the migration come as changes.
- **Starts** run in goroutines, so a project slow to open doesn't hold up the others; they open the project quietly (`OpenQuietly`), so a scheduled run doesn't reorder the recent list or send an Activity. One run per pipeline and the queue are P4-03's: a time that comes while the last run still runs is recorded `skipped` by the Runner. A scheduled run that fails before it starts because its inputs don't resolve or its pipeline doesn't load gets a `failed` row ("failed before the run started: …"), so the user sees why and the next start counts from it; while the same failure repeats, only one row an hour (decision 13). A failing start warns once per kind of failure, then logs at debug level until a start works again or the failure changes.

**Elsewhere.**
- `pipeline.Runner.RecordSkipped(ctx, req, at, why)` writes a skipped scheduled row stamped with the missed time `at`, without running anything; a paused pipeline is `ErrPaused` (new file `skipped.go`).
- `pipeline.Projects` (the Runner's) gains `OpenQuietly`; `project.Manager` has it.
- `pipeline.NotStartedFailures(text)`: how many failures a failed-before-start row stands for (decision 13).
- `project.Manager`'s folder scan (run by `List`, so by the scheduler every 5 minutes) remembers a folder in the projects folder that isn't a readable project, with its modification time: it logs it once per run of the app and opens it again only when it changed.
- `store.ProjectDB.LastScheduled` (new file `schedule.go`).
- `cmd/desktop`: builds the scheduler after the runner, starts it in the background, and stops it first at shutdown (`Refuse`).

## Decisions

1. **Jenab's own wall-clock search, not `adhocore/gronx`: the user's decision.** The ticket names gronx. Before adding it I asked Main-Session (v1.20.17, MIT, no dependencies of its own) and, while waiting, built the search over the strict check's own field sets with cronie's day rule. The user first approved gronx v1.20.17; I added it in commit 98709e2, and the same tests passed on it. The user then declined it in favour of the own search, and the revert commit takes it out again: go.mod, go.sum and NOTICE are as before, and only the module-cache copy remains. Why the own search: no new dependency in a public app; one parser instead of a check followed by a library's parse, so the check and the search can't disagree about what an expression means (gronx, for one, accepts `L`, `W` and `#`, which the strict check refuses); and the own search already passes SPIKE-014's 67 and 33 cases, the leap-day and DST tests, and a brute-force comparison. The search walks day by day (`dayMatches`: month, then OR/AND of the day fields), then takes the first matching hour and minute; the DST layer and the 9-year lookahead sit on top of it.
2. **Spaces around the schedule and tabs in it stay refused** (P4-02's decision 20), where SPIKE-014 accepted them; the ported invalid cases say so. So are, since review 12, a no-break or other Unicode space and two spaces in a row: the fields are split on single plain spaces, not on any run of white space.
3. **Long steps are refused**, not taken as their start value: `*/60` reads as "every 60 minutes" but runs at minute 0 only, and `*/45` would run at :00 and :45. Only steps longer than what they step over are refused, so uneven ones like `*/45` still pass, as in cron.
4. **"Late" is 2 minutes.** A check runs within a minute of a time (within 1.5 s of a wake, SPEC 6.2); later than 2 minutes means the time was missed, so `catch_up` decides. This makes a short nap over a time a catch-up run, not a scheduled one.
5. **The run log is the memory of handled times.** No new table: the newest scheduled or catch-up row (skipped included) and the pipeline's `updated_at` give where missed times start at the next start. A run queued but not started when the app closed has no row, so it is caught up next time.
6. **A cap of 24 skipped rows per check** for `catch_up: skip`, so a schedule every minute doesn't write 1,440 rows after a day away.
7. **Clock set back:** the same rule as DST (fixed jobs once, `*` jobs follow the clock), for a step of an hour or more; a smaller step never repeats a time (decision 11).
8. **`Start` reads projects read-only** instead of opening them through the manager, which would keep each open for 10 minutes and write its lock file. A project from before pipelines (no table) is skipped quietly. The project list it reads has already pointed the registry at a project folder moved back into the projects folder (the manager's relocate, which `List` runs); a project whose folder is nowhere is logged clearly ("the project's folder isn't there"), once until it reads again.
9. **The scheduler lives in `internal/pipeline`**, next to the Runner, so its tests reuse the runner's fake clock, test steps and env; cron and power are leaf packages.
10. **Background runs open quietly (review 10).** The recent list is ordered by when a project was opened (the manager's `Open` saves that time and sends an Activity); a scheduled run isn't the user opening it, so scheduled and catch-up starts and skipped rows use `OpenQuietly`. Manual and form runs still use `Open`.
11. **An hour is the repeat threshold for a clock set back (review 1).** The first check after a step sees it less the time since the last check (up to a minute), so 59 minutes seen counts as an hour.
12. **A project added while the app runs is read like one at the start**: missed times of its last 24 hours count from its run log, so it may get one catch-up run (or skipped rows).
13. **Failed-before-start rows are throttled (second review 1).** SPEC 6.2 keeps the schedule running and flags a pipeline after three failures, so the schedule isn't paused; instead the Runner writes the first row of a failure, then at most one an hour while the same failure (same text, same revision) repeats. That row's text ends "; the same failure 59 more times since 2026-09-27T08:00:00Z", the times since the last row that got none. An every-minute schedule with a lasting input error writes 25 rows a day instead of 1,440. A different failure, a new revision, or a start that works ends the streak. Between rows the streak is kept in memory (the Runner's `notStarted`), and the scheduler's own next time moves on in memory as for any time it handled; after a restart, the start counts from the newest row, up to an hour old, so the times since give one catch-up try, which writes a row if it fails the same way. **For P4-11's flag after three failures:** take the pipeline's newest scheduled and catch-up rows, newest first, while they are failed-before-start or failed runs, and add up `NotStartedFailures(row.Error)` (1 for any other row, 1 + the count for a row with one); three or more is the flag. No run-log schema change.
14. **A restart after a small step back (second review 7).** At the start, a newest scheduled run or last change ahead of the clock by less than an hour is taken as the base, so that minute doesn't run again; an hour or more ahead counts from now, as the check does.

## Tests

`internal/cron`:

| Test | Covers |
|---|---|
| `TestSpikeCases` | SPIKE-014's 67 `want` cases, the DST days in Berlin, New York, Santiago and Tehran among them |
| `TestSpikeInvalid` | SPIKE-014's 33 invalid and accepted expressions (two changed, decision 2) |
| `TestLookahead` | 29 Feb from 2096 passes; never-matching days and 29 Feb on a weekend from 2033 (next 2048) are refused |
| `TestLongSteps` | `*/60`, `*/24`, `0-10/11`, `*/7` in day of week … refused with what to write; the longest allowed steps pass |
| `TestFixed` | fixed-time detection, macros included |
| `TestTehranOldDST` | Tehran's 2021 DST days: a skipped midnight runs at 01:00, a repeated 23:30 runs once, a `*` job twice |
| `TestDSTDays` | every run of a whole DST day in Berlin, New York and Tehran (25 hourly runs on fall-back day) |
| `TestLeapDays` | 29 Feb: the 2096–2104 gap (from 2096-02-29 and from the last minute of 2099), 2000 and 2400 are leap years, 2100 isn't (`28-29 2` gives 2101-02-28); in Berlin, Tehran and New York; `29 2 1` (either day field) gives a Monday in February, `29 2 */6` (both) the next 29 Feb on a weekend |
| `TestDST2027` | 2027's DST days: a fixed 02:00 or 02:15 in the skipped hour runs at 03:00, `*/20 2` skips the day, a repeated 01:15 runs once while `15 *` runs in both passes, Tehran (no DST since 2022) runs normally |
| `TestSearchMatchesBruteForce` | Jenab's own day-by-day search against a minute-by-minute brute force, random expressions and start times |
| `TestCheckConcurrent` | `Check` from 8 goroutines |

`internal/pipeline` (fake clock, a fake power source, the real Runner and project manager):

| Test | Covers |
|---|---|
| `TestScheduledRun` | a run at 08:00 with trigger `schedule`, source `app`; `NextRun` before and after |
| `TestCatchUpAfterSleep` | **a missed 08:00 caught up once after a 3-hour sleep**, at the resume event, before any timer; the suspend and resume times and "the computer was asleep 07:54–10:54" in the log; the next day's 08:00 runs on time |
| `TestCatchUpWithoutPowerEvents` | no events: the late timer finds 12 missed times and gives one catch-up run; the gap is logged |
| `TestCatchUpAfterDaysClosed` | **three days closed give one run** at the start, for the last 24 hours only (a 6-hourly job: 4 missed, 1 run; a weekly one from 4 days ago: none) |
| `TestCatchUpSkip` | **`skip` records each missed time** with its text, each row stamped with its missed time; a time on time still runs |
| `TestCatchUpSkipCapped` | 177 missed: 24 rows, the oldest says "153 earlier" |
| `TestScheduledWhileRunning` | **a run still going at the next time: recorded `skipped`** |
| `TestPauseResume` | **pause and resume** through the config events: no runs, no catch-up after a sleep while paused, `ErrPaused` from the Runner, manual runs work, nothing caught up after resume |
| `TestSaveAndDelete` | a save registers at once, a new zone moves the next time, a delete takes it out |
| `TestClockSetBack` | **the clock moved back an hour**: the fixed job doesn't run 08:00 again, the hourly one does |
| `TestDSTOnTheClock` | minute by minute over Berlin's two DST days 2026: fixed `30 2` runs at 03:00, then once on fall-back; `*/30` runs in both passes |
| `TestStartupTwentyProjects` | **20 projects: triggers registered, no project open** afterwards; a save through the manager's events updates a trigger |
| `TestClockSmallStepBack` | the clock 5 s and 30 s back: a `* * * * *` job doesn't run its minute again; an hour back: it does |
| `TestProjectsComeAndGo` | a project added to the projects folder is read at the next look at the list; one renamed keeps its schedule; one whose folder went away is dropped when its run can't start (one log line, no warning each minute); one deleted is dropped when it leaves the list; one the app opens is read at once through the manager's events |
| `TestRefreshSlowOrFailingOpen` | a changed pipeline whose project is slow to open: another pipeline's 08:00 runs on time, the change applies when the open is done; an open that fails is tried again at the next check |
| `TestStopWhileStarting` | `Stop` while `Start` registers the power watch: the watch is stopped |
| `TestScheduledStartFails` | a pipeline that doesn't load: a `failed` row with the reason, `LastScheduled` counts it, one warning over two days |
| `TestRecordSkippedPaused` | a skipped row for a paused pipeline is `ErrPaused` |
| `TestSkipRowsBase` | skipped rows at 08:00, 09:00, 10:00; a restart at 10:40 records nothing again, next 11:00 |
| `TestSkipLateAndOnTime` | `catch_up: skip`: two missed and one on time in one check give two skipped rows and one run |
| `TestUnknownTimeZone` | a saved pipeline with an unknown zone isn't registered at the start; a change to one takes the trigger out; both logged |
| `TestPreMigrationProject` | a project from before pipelines: no warning; after the migration a save registers |
| `TestStartupMovedFolder` | a stale registered folder with the project in the projects folder is registered; a folder that is nowhere is logged clearly |
| `TestScheduledRunQuiet` | a scheduled run doesn't mark its project opened (its open time stays) |
| `TestNotStartedThrottled` | an every-minute schedule failing before it starts, 08:00–09:05: rows at 08:00 and 09:00, the second "the same failure 59 more times since 08:00" (60 failures by `NotStartedFailures`); another failure gets a row at once; one warning per kind; `LastScheduled` is the newest row |
| `TestNotStartedFailures` | the count read back from a row's text; other texts count as one |
| `TestSaveDuringRead` | a save while its project's read is in flight applies when the read ends, without waiting for the next minute |
| `TestUpdateAfterDrop` | a change read just as its project was dropped doesn't bring a job back |
| `TestNotExistIsNotGone` | a start failing with a file not found inside a project that is there doesn't drop the project |
| `TestRefreshFailureWarnsOnce` | a project whose changes don't read three times: one warning, then debug lines, then it reads |
| `TestRestartAfterSmallStepBack` | a restart 31 s back counts from the newest run (no repeat of 10:01); a restart an hour back counts from now |
| `TestSleepLive` | the live check, opt-in (below) |

`internal/power`: `TestEvent` (codes to events), `TestWatchRegisters` (registers, refuses a second watch, unregisters, registers again: no settings touched, no sleep), `TestCallbackDispatch` (the registered callback with fake codes reaches the handler, nothing after stop), `TestCallbackDuringUnregister` (a callback gets through while an unregister is in progress: the callback's lock is not the one unregistering holds).

`internal/project`: `TestScanSkipsFolderOnce` (a non-project folder in the projects folder is logged once over several scans, and read again only after it changes).

`internal/cron` also has `TestSpaces`: a no-break or other Unicode space, or two spaces in a row, are refused with what to write.

`internal/store`: `TestLastScheduled`.

**Merged with main at P4-04 (fa1c852).** No textual conflicts. One clash git can't see: P4-04's `steps_data.go` declares a package-level `cmp`, so `scheduler.go` and `scheduler_test.go` import the standard package as `gocmp`. P4-04 didn't change the run log (`runs.go`) or the Runner's start, so skipped and failed rows are written as before; P4-10 adds no format step. **Then merged with main at P4-08 (c161343):** only `cmd/desktop/main.go`'s imports conflicted (both kept); the data steps, `view.SetModels` and the LLM steps are registered before the scheduler starts. All the checks below were run again on that merge.

Checks run: `go build ./...`, `go vet ./...`, `go vet -tags bench ./cmd/...`, `GOOS=linux go vet` on the new packages, gofmt on the committed content, and `GOPROXY=off GOMEMLIMIT=1500MiB go test -p 2 -short ./...`. The race detector can't run here (no cgo).

## Open items

- **The live check across Modern Standby wasn't run.** I didn't put the PC to sleep or change any power setting. `TestSleepLive` is ready: it runs a `*/2` schedule on the real clock with the real power events in a temporary data folder, and fails unless every nap over a scheduled time is followed by a run within a minute of waking. Run it, then let the PC nap (lock it and let the screen go off) at least once over an even minute:
  `$env:GOPROXY='off'; $env:JENAB_SLEEP_LIVE='15'; $env:JENAB_SLEEP_LOG='<scratch>\sleep.log'; go test ./internal/pipeline -run TestSleepLive -v -timeout 30m`
  Keep-awake isn't needed: the nap is the point.
- **The late run's reason is only in the log.** A run row has no field for "laptop asleep 16:54–17:19"; skipped rows carry it in their text. Showing it on the run page needs a field in `_jenab_runs` or the Runner's `Request` (P4-11/P4-12).
- **The Windows time zone is read when a pipeline is registered (review 9).** A pipeline without `timezone` keeps the zone it was registered in; a change of the Windows time zone while the app runs applies after a restart (or when the pipeline is saved again). Go's `time.Local` is read once per process, so following it would need the zone read from Windows again, for example on `WM_TIMECHANGE`.
- **A read-only project** (opened read-only after damage) can't take a failed row: its scheduled starts warn once and leave no row, so after a restart its missed times are caught up again.
- **The app has no project delete yet**; a project gone from the list or from disk is handled as above. When a delete is added, it can call the scheduler at once instead of waiting up to 5 minutes.
- **Failure notifications (6.2)** after scheduled runs are still open (P4-03's open item, for P4-12).
- **macOS and Linux** have no power events yet (`errors.ErrUnsupported`, logged once); the minute check and its gap detection cover them.

## SPEC text suggestions

- **6.2 (Syntax):** "A step longer than what it steps over is refused, since it matches only its start: write `0` for `*/60`."
- **6.2 (Catch-up):** "A time is missed when the check finds it more than 2 minutes late. Missed times count from the pipeline's last scheduled run or its last change (a save, pause or resume), whichever is later, and only those of the last 24 hours. With `catch_up: skip`, each is recorded as a skipped run, at most 24 per check, and a time that is on time still runs."
- **6.2 (Wall-clock check):** "A clock set back is treated as DST: a fixed-time job doesn't run its times again; a `*` job follows the clock when it went back an hour or more, and never repeats a time for a smaller correction. Without sleep events, two checks more than 2.5 minutes apart are logged as a gap."
- **6.2 (Failures):** "A scheduled run that can't start (its inputs, or a pipeline that doesn't load) is recorded as failed with the reason: the first time, then once an hour while the same failure repeats, with how many times it failed in between."
- **6.2 (Syntax):** "The 5 fields are separated by one plain space each."
- **6.10 (Pause schedule):** "Resuming doesn't catch up the times of the pause."
- **2.7:** "At startup the scheduler reads each project through a read-only connection and closes it; no project is opened. Scheduled runs open their project without marking it opened."
