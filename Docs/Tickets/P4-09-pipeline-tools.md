# P4-09 — Agent tools for runs: dry runs, runs and finish notices
**Type:** Feature
**Status:** Open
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
  - The `pipelines` skill covers writing, dry-running, running once, then scheduling. It covers `for_each` misuse (SPIKE-021's most common error), `on_conflict` with match columns, and feeds rather than web search for trackers.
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
