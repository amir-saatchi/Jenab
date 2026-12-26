# TASK-105 — A pipeline keeps whole numbers exact, and schedules come back after a wrong clock is corrected
**Type:** Task
**Status:** Open
**Gate:** 4
**Needs:** P4-04, P4-10

## Goal
A code review on 2026-12-25 found two faults in pipelines: a data step that changes large numbers, and a scheduler that goes silent after a clock correction. Both were found by reading the code; none was run or reproduced.

## Scope
1. **Large numbers from text.** `http.get` returns `{"id": 1234567890123456789}`, and `json.extract` reads `steps.get.body` with `$.id` (6.5). The run stores a rounded number with no error. Two neighbouring IDs can become one, so `on_conflict: skip` drops a row. `runJSONExtract` (`internal/pipeline/steps_data.go`) reads text with plain `json.Unmarshal`, which makes every number a float. Text input must give the same numbers as `http.get`'s `json` output (`parseJSON` in `internal/pipeline/netstep/get.go`), and text with anything after the JSON value must still fail the step.
2. **A clock that was far ahead.** The PC's clock is a month ahead while the app runs, and time sync then corrects it. A `0 9 * * *` pipeline had moved its next time to a month from now, so it stays silent until then or until an app restart. Saving it again doesn't help. `Scheduler.check` (`internal/pipeline/scheduler.go`) computes the next time again only for schedules that aren't fixed-time. After the clock goes back by more than about a day, fixed-time schedules must count from now, as a restart does (`readDB`). The last fired time kept in memory must not stay in the future either, since `nextTime` counts from it when the schedule is edited.

## Rules
- A smaller step back keeps today's behaviour: a fixed-time job doesn't run its times again (6.2).
- No new dependency.

## Done when
- A test that `json.extract` on text gives `9007199254740993` and `1234567890123456789` exactly.
- A test that text with something after the JSON value still fails the step.
- A test that sets the clock a month ahead, lets a check run, sets it back, and sees a fixed-time job run at its next real time.
- A test that after the same correction, editing the schedule gives a next time counted from now.
- `TestClockSetBack` and `TestClockSmallStepBack` still pass.
- SPEC 6.2 says what a fixed-time job does after a large step back.
