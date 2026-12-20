# P4-03 — The pipeline runner and the run log
**Type:** Feature
**Status:** Done
**Gate:** 4 (Phase 4)
**Needs:** P4-02
**Requirements:** R-50, R-57, R-15

## Goal
A saved pipeline runs, step by step, with every run and step recorded. Steps themselves come in P4-04 to P4-08. This ticket builds the engine with test steps (SPEC 6.2, 6.3, 6.6, 2.7).

## Scope
- **Order and fields (6.3):** steps run in order; `if` skips a step; `for_each` runs it once per item and gives `each` and `count`; `retry` with `max` and `backoff`; the step `timeout` (default 60 s) and the run `timeout` (default 5 m); `continue_on_error` and the pipeline's `on_error`.
- **Status:** `success`, `failed`, `partial`, `skipped` and `interrupted` (6.2). A run still marked running when a project opens after a crash becomes `interrupted` (2.7 step 2, which P1-04 left for Phase 4).
- **One run per pipeline:** a scheduled or catch-up run that would start while one runs is recorded as `skipped`; a manual or form run is refused with "already running since 08:00" (6.2, the P3-06 seam).
- **Parallel runs:** `max_parallel_runs` across the app, then a FIFO queue. A run that waits longer than its pipeline's timeout is `skipped` (6.2, 7.6).
- **Writes:** background priority on the project's writer, one short transaction per write step, never held across a network call, an LLM call or a wait (6.6, 7.4).
- **Schema version:** recorded when the run starts. At a write step after a migration, the remaining steps are validated again: still valid, the run goes on; else the step fails with `schema_changed` and the errors (6.6).
- **Run log:** `_jenab_runs` with the pipeline revision, trigger, schema version, times and token usage; `_jenab_run_steps` with each step's result and a preview of at most 2 KB. Retention: previews 90 days and runs a year, both settings (6.6).
- **Redaction:** secret values become `[secret:NAME]` in previews, errors and logs. The seam takes its values from connections (P4-07).
- **Source:** every change a run makes carries `run:<id>` in the change log, so Revert run can undo it (2.6, P4-04).
- **Service:** start a run with inputs and a trigger, cancel it, and report its status, as a seam for the tools (P4-09), the scheduler (P4-10) and the page (P4-12). The project stays open while a run uses it (2.7).

## Done when
- Tests with test steps for every rule above: `if`, `for_each` with `each`, retry with backoff on a fake clock, both timeouts, `continue_on_error` giving `partial`, `on_error: continue`, a second run of a running pipeline (skipped or refused), the FIFO queue and its timeout, a crash mid-run that reads `interrupted` after reopening, and `schema_changed` after a migration during a run.
- No transaction is open while a step waits: a test holds a step on a channel and checks the writer is free.
- A preview over 2 KB is cut, and a secret value given to the redactor never appears in the run log.

## Result
Done on 2026-12-20. Report: [P4-03-report](reports/P4-03-report.md).

- **Runner:** new `internal/pipeline` with Start, Stop, Status, WaitRun, Refuse and Wait. Steps register in the catalog's runtime slot (`pipeline.Register`, `Step{Run, Writes}`); real steps come in P4-04 to P4-08.
- **Step rules:** `if`, `for_each` (`each`, `count`), retry with doubling backoff (capped at 1 h), step and run timeouts on a fake-able clock, `continue_on_error` and `on_error` giving `partial`. One run per pipeline, and a FIFO queue for `max_parallel_runs`.
- **Stuck steps:** each try runs in its own goroutine; one that ignores its context is given up after a grace. A write guard checked inside the write's transaction, then a fence on the writer, make sure nothing it writes afterwards commits. `Runner.Abandoned()` counts them.
- **Schema changes:** checked before every try and inside each write's transaction (`store.SchemaGuard`); a try that wrote nothing gets one free rerun.
- **Run log:** `_jenab_runs` and `_jenab_run_steps` (format step 10), previews redacted per value before encoding and cut to 2 KB, runs marked `interrupted` at every open, and daily cleanup by `scheduler.run_preview_days` and `run_keep_days`.
- **Seams:** `Redactor` for connection secrets (P4-07), `Input.Hold` for approvals and LLM waits (P4-04, P4-08), a run's own database for the dry run on a copy (P4-09), and `app.FormPipelines` for forms and buttons.
- **Review:** three rounds. The first had 4 Medium and 11 Low points (stuck steps, secrets escaped by JSON, the schema check once per step, a finished run marked failed), the second 2 Medium and 5 Low (the shutdown budget, a free rerun repeating writes). All are fixed.
- **Open:** P4-09 must read the config and schema version from the copy for a dry run; abandoned goroutines are unbounded; `Redactor` is nil until P4-07.
