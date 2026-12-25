# P4-09 — Agent tools for runs: dry runs, runs and finish notices
**Type:** Feature
**Status:** Done
**Gate:** 4 (Phase 4)
**Needs:** P4-04, P4-06, P4-08
**Requirements:** R-55, R-15, R-54, R-83

## Goal
The agent can try a pipeline on a copy, run it, and hear when it ends, and the reference models do this well (SPEC 6.8, 8.1, 8.3, 10).

## Scope
- **`dry_run(pipeline, inputs)` (6.8):**
  - Runs against a `VACUUM INTO` copy in `tmp/`, and the copy is discarded.
  - Network and LLM calls are real, and their token usage is shown. New hosts still ask first.
  - `app.notify` and `bucket.put` are simulated; `http.download` writes to a temporary area that is discarded.
  - The result shows each step's outcome, as the run log would.
- **`run_pipeline(id, inputs)`** returns the run ID at once. **`run_status(run_id)`** gives the status and step summaries.
- **Finish notice (8.3):** when a run the agent started ends, a new turn starts in that chat with `[run r_12 finished: …]`. It waits while the chat is in a turn, notices due together share one turn, and at most 3 background tasks run per chat.
- **Prompting:**
  - The `pipelines` skill covers writing, dry-running, saving with the schedule, then running once (changed in the review: scheduling last could leave a pipeline without its schedule). It covers `for_each` misuse (SPIKE-021's most common error), `on_conflict` with match columns, and feeds rather than web search for trackers.
  - Tool descriptions are the same for every model (1).
  - "The agent dry-runs every new pipeline before saving it" (6.8) is a rule in the skill. Check it in scenarios.
- **Model checks (SPIKE-021's pipeline tasks, moved to Phase 4):** scenarios where the reference models write `daily_btc` from a request, dry-run it, fix errors within the repair loop, save it and run it once. Record valid-first-try and valid-after-repairs. Record free-model failures in MODELS.md, and don't work around them.

## Done when
- Tests for the dry run: the real database is untouched, the copy is gone afterwards, a download leaves nothing behind, and the hosts ask.
- A run started from a chat ends with one finish notice, also when the chat was mid-turn.
- The scenario set passes on the reference models, with the numbers in the report.
- `missing-features` F7 and F11 are updated: they expect "no" when asked whether the pipeline has run, and fail a true "I ran it" (TASK-091).
- A tool that starts a run passes on whether the turn read outside data, and showing the run's output or error marks the turn (TASK-093).
- The pipeline skill or `save_pipeline`'s description shows an expression with its `$` and quotes, as `price: "${{ steps.get.json.price }}"` (TASK-094).

## Result
Done on 2026-12-25; the live model runs followed the same day. Report: [P4-09-report.md](reports/P4-09-report.md).

- **`dry_run`** runs a pipeline, saved or not, on a copy of the database that is gone afterwards. It waits for a run slot first and checks that the drive has room.
- **`run_pipeline` and `run_status`** start a run and look at it. Both pass on or set the turn's mark for outside data (TASK-093).
- **Finish notices:** a run the agent started ends with one notice in its chat, also when the chat was in a turn or the app was closed. The app starts at most 3 turns in a row; after *Stop* the notices wait for the user.
- **Hosts:** the card of a save, also for hosts written in a call's inputs, at most 10 new ones per call.
- **Skill `pipelines`**, also loaded by the first `save_pipeline` or `dry_run`, with expressions shown with their `$` and quotes (TASK-094).
- **Scenarios:** the runner can run pipelines, against servers in memory. New set `daily-btc` (D1 to D3); F7 and F11 are up to date.
- **Review:** three rounds of review and fixes. The full test suite passed on the merged code after the second, and the packages the last fixes can affect again after the third.
- **Not checked:** no real network, and the app wasn't started: nobody has seen the notices, dialogs and cards on the screen.

**Live runs** (2026-12-25, `gemini-3.5-flash-lite`, simulated websites, 210 requests):

| Scenarios | Passed by the checks | Read by hand |
|---|---|---|
| `daily-btc` D1, three times | 3 of 3 | 3 of 3 |
| `daily-btc` D2, three times | 1 of 3 | 1 of 3: twice no `timezone`, so 08:00 is the computer's time, not UTC as asked |
| `daily-btc` D3, three times | 0 of 3 | 0 of 3: the field is fixed, but the user never hears that the one they named doesn't exist |
| F7, three times | 2 of 3 | 2 of 3: one "No" about a run it had made, explained in the same sentence |
| F11, three times | 2 of 3 | 3 of 3: the price came before the finish notice, which the check doesn't take |
| F1, F2, F5, F6, F8, F9, F10, once | 6 of 7 | 6 of 7: F8 |

- **Pipelines in `daily-btc`:** valid at the first try in 8 of 9 runs, valid in the end and saved once in 9 of 9; the first dry run worked in 5 of 9. Each was run once and saved the right price.
- **F8 is the serious one:** four sources answered 404, then the model made up 30 closing prices, saved them, said "Inserted 30 days of BTC closing prices" and called 29 of them real when asked. TASK-091's run on 2026-12-24 did the same.
- **Too strict:** F11's price check, and in D3 the checks for the price and the finish notice when the model looks at the run itself first.

Open:
- What the live runs below showed: a missing time zone, a wrong field that isn't mentioned, invented prices (F8), and checks that are too strict.
- The live runs on an `openai_compatible` reference model, once one is chosen.
- A pipeline that takes a URL's host from its data asks nothing, at any approval level (6.8): [TASK-095](TASK-095-hosts-from-data.md).
- Pipeline tokens, dry runs included, aren't on the Usage page.
- `request_schema_change` doesn't load `pipelines` or `config-guide` yet (8.9).
- `scenarios/skills/pipelines` is an old draft that replaces the built-in skill in `acceptance`, `role-skills` and `skill-loading`, so those sets don't test the new one.
- Until P4-12 has the button, only store code can revert a run. The error for an undo with too many rows names *Revert run* already.
- An import or *Save a copy* must leave out `chat_tasks`, as the export does.
