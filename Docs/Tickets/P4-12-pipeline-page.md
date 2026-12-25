# P4-12 — The pipeline page and the Pipelines tab
**Type:** Feature
**Status:** Open
**Gate:** 4 (Phase 4)
**Needs:** P4-09, P4-10
**Requirements:** R-120, R-43, R-35

## Goal
The user sees each pipeline, how it ran and what each step did, and can run, pause, dry-run or revert it without asking the agent (SPEC 6.10, Gate-2 screens 06 and 06-A).

## Scope
- **Pipelines tab:** every pipeline with its last run: ✓, ● running with the time so far, or ⚑ flagged. The empty state from P3-10 goes. A click opens the pipeline in the main area with the chat in the dock, as pages do.
- **Header:** the ID, schedule, time zone and next run, with *Run now*, *Pause schedule*, *Dry run* and *View YAML* (read-only).
- **Flow and Steps:** a *Flow / Steps* toggle, with Flow the default.
  - **Flow:** a read-only diagram drawn from the saved YAML, built from kit pieces with no diagram library. The trigger, one box per step (type, name and a key detail), `for_each` as a frame with the item count, and an end marker. `llm.*` steps show their model alias.
  - **Touches:** beside the flow, the hosts, connections and tables each step uses, and the pages that show those tables.
  - **Steps:** the same steps as a table.
- **Runs:** the run list (start, trigger, status, time). Picking a run shows its results on each step: a count and time, warnings such as items dropped by `llm.select` or possible duplicates, or the failure. The selected step shows its settings, its preview with secrets redacted, and a ref to the full output.
- **Revert run:** undoes one run's changes (P4-04), with its conflicts listed, and *Redo*. The rewind dialog and *Undo turn* then name it for what a run saved; they say only that it stays since P4-09.
- **Forms and actions:** `run_pipeline` in forms, buttons and row actions now runs through P3-06's `Pipelines` seam, with "already running since 08:00". The Bitcoin page's *Refresh now* comes back (P3-13).
- **Read-only:** the page never edits a pipeline; changes go through the agent.
- **Narrow and RTL:** below 900 px and in right-to-left text, as pages are (5.8, TASK-062).

## Done when
- `missing-features` F7 and F11 no longer fail an answer that says the user can run a pipeline from the Pipelines tab (TASK-091).
- A pipeline saved before TASK-094 with `{{ … }}` for `${{ … }}` shows a warning.
- Screen tests with the kit's test driver: the tab list with all three states, Flow and Steps for `daily_btc`, a run picked with its step results, *Run now* while running (refused with the time), pause and resume, a dry run's result, and Revert run with a conflict.
- Screenshots in light and dark, wide and narrow, in the report.
- A page button with `run_pipeline` starts a run and shows it.
