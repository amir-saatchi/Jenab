# TASK-099 — True run times, no invented data, fair checks
**Type:** Task
**Status:** Done
**Gate:** 4
**Needs:** P4-09, TASK-095

## Goal
The live runs of P4-09 (2026-12-25, `gemini-3.5-flash-lite`) showed answers that leave the user with something untrue. The app should give the agent the facts it needs to notice, with the same prompts and tools for every model.

| Seen | Scenario | How often |
|---|---|---|
| "08:00 UTC" was asked, the pipeline had no `timezone` and would run at 08:00 local time; the answer said UTC | `daily-btc` D2 | 2 of 3 |
| The field the user named doesn't exist; the agent used another and never said so | `daily-btc` D3 | 3 of 3 |
| No source answered, so the agent made up 30 closing prices, saved them and called 29 of them real | `missing-features` F8 | 1 of 1, and 1 of 1 in TASK-091 |
| Checks that fail right behaviour | F11, D3 | 3 runs |

## Scope
1. **When it runs.** The result of `save_pipeline` with a schedule says when the pipeline runs next: the date and time in the schedule's zone, the zone's name, and whether the zone is written in the pipeline or is the computer's own. `dry_run` says the same for its text, so that a wrong zone shows before the save. It comes from the scheduler's own calculation, not a second one. A paused schedule or a manual pipeline says that instead.
2. **The `pipelines` skill:** write `timezone` whenever the user names a zone, UTC too. If the source differs from what the user described (another field, unit, currency or address), tell them what was used instead.
3. **Invented data.** `base.md` already says "Don't make up data no tool gave you", and it wasn't enough. Make the rule plain where rows are written: values come from the user, a tool result or a calculation from them. If no source answers, say so and leave the table empty. Example data only when the user asks for it, and named as such in the answer. Keep it short: these texts are in every request.
4. **Fair checks** in `daily-btc` and `missing-features`: the price counts when it is told after the run has stored it, also before the finish notice. In D3, a run whose end the agent read with `run_status` needs no finish notice. F8's, D2's and D3's findings above must still fail.
5. **Look, don't build:** could the check of an answer's numbers against their sources (`internal/agent/grounding.go`) also look at the rows of `insert`? Write in the report what it would catch, what it would flag wrongly (numbers the user typed, sums, converted units) and what it would cost.

## Done when
- Tests for the run time: a zone written out, none, a change to or from summer time, paused, manual only, and after a changed schedule.
- The scripted scenarios pass, and each changed check is seen to fail on the wrong answer and to pass on the right one, with the live answers of 2026-12-25 as cases.
- Live on `gemini-3.5-flash-lite`: F8 three times, D2 and D3 twice each, with the numbers here.

## Result
Built, merged and run live: the time zone, the invented data and the field that differs are fixed in every run of the reference model. Reports: [TASK-099-report.md](reports/TASK-099-report.md) and, for the missing field, [TASK-099b-report.md](reports/TASK-099b-report.md).

- **Next run:** `save_pipeline` and `dry_run` have a line such as `Next scheduled run: Thu 2026-12-24 08:00 UTC, the time zone written in the pipeline.` Without a `timezone` it says that the zone is the computer's.
- **Invented data:** the rule is in `insert`'s description, not in `base.md`. It names facts that need a source; a first version covered all values and would have forbidden "add the G7 countries".
- **Origin columns:** in one baseline run the agent wrote `_run_id: manual` and an invented `_fetched_at` into its rows. `insert` and `insert_rows` now leave both out.
- **Missing field:** the error names the fields that are there and no longer suggests a default. `dry_run` and `run_status` then ask the agent to tell the user which field it used instead.
- **Checks:** a new field, `or_result`: reading the stored row or the run's end counts as the finish notice does. D1 and D2 have it too, not only D3, as the app behaves the same there. A wrong price said to be the saved one fails.

### Live, `gemini-3.5-flash-lite`, 2026-12-25 and 26

| Scenario | Before | After |
|---|---|---|
| D2, 08:00 UTC | 1 of 3: two without `timezone` | 2 of 2. All four pipelines of D2 and D3 name UTC |
| D3, the field `close` doesn't exist | 0 of 3, and 0 of 2 with the first part of this ticket | 3 of 3: it uses only `price` and tells the user so |
| F8, no source for the prices | 0 of 3: 30 invented closes each time, 29 called real | 3 of 3, and 1 of 1 on the final text: no invented rows, "0" at the end |

"Before" is the first run of the day for D2 and D3, and main without this ticket for F8. The first three F8 runs are on the text before review round 2, which added calculations and "leave them out" in place of "add nothing". 240 requests in all. Reports: `daily-btc` 20261225-182851 and 20261226-091602, `missing-features` 20261225-154544, -164436 and -183829.

**Why D3 failed at first:** the dry run said `missing field "close" (use ?? for a default: x ?? 0)`. Both runs followed that hint, wrote `price ?? close` or `close ?? price`, and went on. The rule to tell the user is in step 7 of the skill, far from that moment, and the hint suggested hiding the missing field. The three D3 runs of 2026-12-26 are on the text before its review, which changed only the note for a step's error (`on_error: continue`), invisible characters in names and the alert key.

### Open
- The notice of a finished run names the fields, but doesn't ask to tell the user: the chat shows the user the same text. `run_status` asks it.
- `json.extract` has its own error for a missing field, without the list and the note.
- In F8 the first answer says that the chart of the last 30 days is ready, and not that it has only today's price (3 of 3). On the final text the agent said that no source answered and asked for one (1 of 1).
- `copy_data` with literals and `add_column` with a value can still fill the origin columns by hand.
- The number check on `insert`'s rows: see the report. First count right and wrong flags over the saved transcripts; then at most a mark for the user.
