# P4-10 — The scheduler and catch-up
**Type:** Feature
**Status:** Done
**Gate:** 4 (Phase 4)
**Needs:** P4-03
**Requirements:** R-56

## Goal
Scheduled pipelines run at their time, in their time zone, also after the laptop slept or the app was closed (SPEC 6.2, 2.7, SPIKE-004, SPIKE-014).

## Scope
- **Cron (SPIKE-014):** `adhocore/gronx` for matching and the next run, behind Jenab's strict 5-field check, with cronie's DST rule. It's a new dependency: ask Main-Session first, as P4-01 does. The app imports `time/tzdata`.
  - The check accepts and refuses what 6.2 lists, and refuses an expression with no run in the next 9 years.
  - Day matching is classic cron, as 6.2 says.
  - DST: a fixed-time job whose time is skipped runs once, at the first minute after the gap; one whose time repeats runs only the first time; jobs with `*` in minute or hour follow the real clock.
  - Use SPIKE-014's `want` cases as tests.
- **Wall clock (SPIKE-004):**
  - A check every minute compares the wall clock with each job's next time. Job times are never long timers.
  - On Windows it also checks on resume events from `PowerRegisterSuspendResumeNotification`, through `golang.org/x/sys/windows`, with no cgo.
  - Suspend and resume times are logged, so a late run can say "laptop asleep 16:54–17:19".
- **Catch-up:** with `catch_up: once` (the default), one or more times missed in the last 24 hours give one run as soon as possible, with trigger `catch_up`. With `skip`, missed times are recorded as `skipped`.
- **Registration (2.7):** at startup, read `_jenab_pipelines` of every project, register the triggers, and close the connections again. Open a project when its run starts. Saving, deleting or pausing a pipeline updates its trigger at once.
- **Pause schedule:** stops scheduled and catch-up runs until resumed; manual runs still work. The flag is in the change log (6.10).
- **One run per pipeline and the queue** come from P4-03.

## Done when
- SPIKE-014's cases pass, also the DST days in `Europe/Berlin`, `America/New_York` and `Asia/Tehran`.
- Tests on a fake clock for: a missed 08:00 caught up once after a 3-hour sleep; three missed days giving one run; `skip` recording them; a run still going at the next time recorded as `skipped`; pause and resume; and a clock moved back an hour.
- The resume hook is tested with a fake source. One live check on this PC: a 2-minute schedule across a Modern Standby nap runs within a minute of waking, with the suspend and resume times in the log. Request keep-awake only around the parts that need it.
- Startup with 20 projects registers their triggers and leaves no project open.

## Result
Done on 2026-12-20. Report: [P4-10-report](reports/P4-10-report.md).

- **Cron:** `internal/cron` with Jenab's own search instead of `adhocore/gronx`. The user approved gronx v1.20.17, then chose the own search: no new dependency, and one parser, so the check and the search can't disagree. It passes SPIKE-014's 67 and 33 cases, the DST days in Berlin, New York, Santiago and Tehran, leap days to 2400 and a brute-force comparison. It also refuses steps longer than their range (`*/60`) and any spacing but single plain spaces.
- **Scheduler:** `pipeline.NewScheduler` in `internal/pipeline/scheduler.go`. A wall-clock check each minute, resume events from `internal/power` on Windows, gaps logged elsewhere. Catch-up `once` or `skip` over the last 24 hours, counted from the run log and the pipeline's last change. Clock steps back are handled like DST. Saves, deletes, pauses and resumes come through the config events; projects added or removed are picked up within 5 minutes.
- **Startup:** projects are read through read-only connections and closed; scheduled runs open their project quietly. A run that can't start gets a `failed` row, at most one an hour for the same failure.
- **Review:** two rounds (3 Medium and 9 Low, then 2 Medium and 5 Low), all fixed.
- **Open:** the live check across Modern Standby (`TestSleepLive`) wasn't run; the late run's reason is only in the log; a change of the Windows time zone applies after a restart; failure notifications and the flag after three failures are P4-11's (the report says how to count failed-before-start rows).
