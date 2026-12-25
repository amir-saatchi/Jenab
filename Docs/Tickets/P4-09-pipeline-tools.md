# P4-09 — Agent tools for runs: dry runs, runs and finish notices
**Type:** Feature
**Status:** Done, live model runs open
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
Done on 2026-12-25, without the live model runs. Report: [P4-09-report.md](reports/P4-09-report.md).

- **`dry_run`** runs a pipeline, saved or not, on a copy of the database that is gone afterwards. It waits for a run slot first and checks that the drive has room.
- **`run_pipeline` and `run_status`** start a run and look at it. Both pass on or set the turn's mark for outside data (TASK-093).
- **Finish notices:** a run the agent started ends with one notice in its chat, also when the chat was in a turn or the app was closed. The app starts at most 3 turns in a row; after *Stop* the notices wait for the user.
- **Hosts:** the card of a save, also for hosts written in a call's inputs, at most 10 new ones per call.
- **Skill `pipelines`**, also loaded by the first `save_pipeline` or `dry_run`, with expressions shown with their `$` and quotes (TASK-094).
- **Scenarios:** the runner can run pipelines, against servers in memory. New set `daily-btc` (D1 to D3); F7 and F11 are up to date.
- **Review:** three rounds of review and fixes. The full test suite passed on the merged code after the second, and the packages the last fixes can affect again after the third.
- **Not checked:** no live model, no real network, and the app wasn't started: nobody has seen the notices, dialogs and cards on the screen.

Open:
- The live runs of `daily-btc`, F7 and F11 on the reference models, with their numbers here and in MODELS.md.
- A pipeline that takes a URL's host from its data asks nothing, at any approval level (6.8). The user decides whether it gets a card.
- Pipeline tokens, dry runs included, aren't on the Usage page.
- `request_schema_change` doesn't load `pipelines` or `config-guide` yet (8.9).
- `scenarios/skills/pipelines` is an old draft that replaces the built-in skill in `acceptance`, `role-skills` and `skill-loading`, so those sets don't test the new one.
- Until P4-12 has the button, only store code can revert a run. The error for an undo with too many rows names *Revert run* already.
- An import or *Save a copy* must leave out `chat_tasks`, as the export does.
