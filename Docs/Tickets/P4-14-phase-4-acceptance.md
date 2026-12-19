# P4-14 — Phase 4 acceptance
**Type:** Task
**Status:** Open
**Gate:** 4 (Phase 4)
**Needs:** P4-01 to P4-13

## Goal
PROPOSAL 9's bar for Phase 4: "the Bitcoin pipeline runs daily for a week unattended, including across laptop sleep, with every run visible in the log."

## Scope
- **Keyless price API:** SPIKE-020 left it open. Pick one that needs no key, allows this use in its terms, and answers from here. Record the choice in SPEC 9.2.
- **The example project (3.9, 9):** *Open the example* creates the Bitcoin project with its pipeline, with the feeds the user can change. The pipeline runs once a provider is set up.
- **The week:** `daily_btc` runs on this PC, scheduled at 08:00, for 7 days, in a scratch data folder, never the user's own. The PC sleeps and wakes as it normally would.
  - Check each day's run in the log: the trigger (scheduled or catch-up), the time, the suspend and resume times when it was late, and the rows.
  - Undo one day's run with Revert run, and redo it.
  - Request keep-awake only for set-up and checks, not for the week. Sleep is part of the test.
- **From the chat:** the reference model builds the pipeline from a request, dry-runs it, runs it once and schedules it (P4-09's scenario, run live once).
- **The Phase 3 page:** *Refresh now* on the Bitcoin page starts a run.
- **Optional, with the user's OK:** a scheduled re-check of the PhD listing page (TASK-086), on a copy of that project, using `html.extract`, `llm.extract` and `db.insert_many` with `on_conflict: skip` on its match columns.

## Done when
- Seven daily runs are in the log, none missing, each with its trigger and time. Any late run's report names the sleep that caused it.
- A report with the numbers, the screenshots of the pipeline page, and anything left for later.
