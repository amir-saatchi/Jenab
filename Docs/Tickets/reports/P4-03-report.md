# P4-03 report: the pipeline runner and the run log

**Branch:** `claude/silly-babbage-5a670b` · **Packages:** new `internal/pipeline`; `internal/store` (run log), `internal/project` (interrupted runs, retention), `internal/config` (two settings), `internal/view` (one getter), `internal/app` (the form seam), `cmd/desktop` (wiring) · **New dependencies:** none

## What was built

**Run log (`internal/store/runs.go`, project.db format step 10).**
- `_jenab_runs`: pipeline, revision, trigger, `started_by` (the source: `message:<id>`, `form:<view>`, `user`, `app`), schema version, status, inputs (JSON, redacted), error, `queued_at`, `started_at`, `finished_at`, input and output tokens.
- `_jenab_run_steps`: one row per step that ended, by `seq`: status, attempts, items (for_each), times, error, preview (≤ 2 KB), tokens.
- Typed requests, all background priority and each its own short transaction: `StartRun`, `FinishStep` and `FinishRun` (both only for a run still `running`, else `ErrNotFound`), and the reads `Run`, `Runs`, `RunSteps`.
- `InterruptRuns`: every `running` run becomes `interrupted`, with "the app stopped during the run" and its last step's end (or its start) as its end.
- `CleanRuns(now, previewKeep, runKeep)`: clears previews after 90 days and deletes runs (with their steps) after a year, both counted from the run's start. It never deletes a running run, and works in batches of 500.
- The run log is a log, not project state: no change-log entries, no undo.

**Runner (`internal/pipeline`).**
- `Runner` with `Deps{Context, Projects, Steps, Validator, MaxParallel, Redactor, Location, Clock, Events, Log}`.
- **Step registry:** `Step{Run, Writes}` goes into the catalog's runtime slot with `Register(cat, name, step)`. A step gets an `Input`: the project, run, step ID, `Source` (`run:<id>`), `Priority` (Background), the evaluated `With`, the compiled per-item fields (`PerItem`) with `Env`, the item, the attempt, `Hold`, `Redact`, `Now` and `Log`. It returns an `Output{Values, Tokens, Preview}`. `Permanent(err)` marks an error that retrying can't fix.
- **Service:**
  - `Start(ctx, Request{Project, Pipeline, Trigger, Inputs, Source})` returns the run ID at once.
  - Also `Stop`, `Status`, `WaitRun`, `Running`, `Slots`, `SetMaxParallel`, `Refuse` and `Wait` (for the shutdown).
  - Triggers are `manual`, `form`, `schedule` and `catch_up`.
- **Order and fields (6.3):**
  - Steps run in order.
  - `if` must give a boolean; false skips the step.
  - `for_each` must give a list. The step runs once per item, with `if` checked per item; its output is `each` (`{item, ...outputs}` in item order, skipped items left out) and `count`.
  - `retry {max, backoff}`: `max` retries after the first try. The backoff doubles each time (10 s, 20 s, 40 s), defaults to 10 s and is capped at an hour, the first wait included.
  - The step `timeout` (default 60 s) applies to each try. The run `timeout` (default 5 m) counts from the moment the run leaves the queue.
  - `continue_on_error` and `on_error: continue` end the run `partial` ("steps x, y failed"). Otherwise the first failure ends it `failed` ("step x failed: …"), and the later steps don't run.
  - A `for_each` fails on its first failing item ("item 2: …"); the items after it don't run. The failed step keeps `each` and `count` for the items before it (their writes are committed): its preview shows them, and a later step reads them when the step continues on error.
- **One run per pipeline (6.2):** a queued or running run is the pipeline's run.
  - A scheduled or catch-up start while one is active is recorded as `skipped`, with "skipped before the run started: the run from … was still running".
  - A manual or form start is refused with `*RunningError{Pipeline, Run, Since}`.
- **Queue (6.2, 7.6):** `limit.Gate` with `max_parallel_runs`, first come, first served. A run that waits longer than its pipeline's timeout is recorded as `skipped`, with "skipped before the run started: it waited longer than its timeout (1m0s) for a free run slot, and at most N runs run at once (scheduler.max_parallel_runs)". Every text for a run that ended before its steps began ends the same way ("stopped by the user before the run started", "the app stopped before the run started").
- **Stop, shutdown, project close:**
  - Stop ends a running run `failed` ("stopped by the user") and a queued one `skipped`.
  - The app context's cancellation (shutdown step 2) ends runs `interrupted`. So does the project closing under a run.
  - A stop, the run's timeout or the shutdown ends the run only when it cut a step (or a for_each's items) short. One that comes after the last step finished leaves the run as the steps made it.
  - The end is always recorded, on a context of its own with a 30 s limit, so it doesn't depend on the run's cancelled context. Once the app shuts down, a run's last work (the step's grace, the fence, the records) must end within 4 s of the shutdown, inside the shutdown's 5 s wait. That budget starts when the app's context ends (`context.AfterFunc` in `New`, on the runner's clock). The grace is then `min(2 s, half of what is left)`, so the fence and the records always get the other half.
- **Steps that ignore their context:** each try runs in a goroutine of its own. Once its context ends (step timeout, run timeout, stop, shutdown) it has 2 s (`abandonGrace`, on the runner's clock) to return. Past that (less at the shutdown, see above) the runner gives up on it: the step fails ("the step took longer than its timeout (30s) and didn't stop when asked, so it was given up", permanent) or the run ends as the cause says. The slot, the lease and the one-run lock are freed. A result after that is dropped and only logged. A try that returns within the grace keeps the writes it made until then, a partial write included (they carry `run:<id>`). `Runner.Abandoned()` counts the given-up goroutines still running, for the runtime panel, with a log line per give-up and per late return. **Nothing bounds them**: a step that never returns keeps its goroutine until the app exits.
  - **No late write:** every write the try makes through its `ctx` carries a guard (`store.WithWriteGuard`) that the writer checks inside the write's own transaction. On giving up, the runner turns the guard to "refuse" and then calls `store.DB.Fence`, an empty request that runs on the writer after every write already taken. When the fence returns, none of the try's writes can commit any more. Writes still queued are dropped because their context ended; writes the writer takes later fail the guard (`TestStepIgnoringContext` writes through `context.WithoutCancel(ctx)` to reach the guard). A step that writes through a context not made from its `ctx` escapes the guard, which the `Step.Run` docs forbid. The guard and the fence are on the run's db: for a dry run, the copy. If the fence itself times out (the writer stuck behind a long request), a write the writer had already taken can still commit after the give-up; the log line says so.
- **Writes (6.6, 7.4):** every run-log write is a background request, one short transaction. Steps write through the typed store requests with `Input.Source` and `Input.Priority`, so no transaction is ever held across a step's wait.
- **Schema version (6.6):**
  - Recorded when the run leaves the queue. The run is also validated then: a pipeline that no longer passes is recorded `failed`, with "the pipeline doesn't pass validation: …".
  - Before each try of a write step (`Writes`), retries after a backoff included, the version is read. If a migration ran, the run's own revision is validated again. Errors in steps from this one on fail the step with `SchemaChangedError` (`errors.Is(err, ErrSchemaChanged)`): "schema_changed: a migration changed the schema during the run (version 1 to 2), and the steps left don't pass validation: line 13:22 steps[1].with.row.v: v is not a column of t; …". The error is permanent, so it isn't retried.
  - No errors in those steps: the run continues against the new version.
  - **Atomic with the write:** the try's writes carry the version it was checked against (`store.SchemaGuard`, a write guard read in the write's own transaction). A migration that lands between the check and a write fails that write with `store.ErrSchemaMoved`, and nothing of it is written. The runner then checks again: invalid, `schema_changed`; still valid and the try **had written nothing** (a commit hook, `store.WithCommitHook`, tells), it runs the try once more without using a retry. If the try had written (a write of many chunks cut between two, or an earlier write of the same try), running it again could write that twice, so `ErrSchemaMoved` is a failure like any other, under the step's retries; `Step.Writes` docs say a write step with retries must be safe to run again. The free rerun repeats the try's work before its first write (an HTTP or LLM call), so it is once. A write of many chunks can still be cut between two chunks, as any request can (`store.ProjectDB.Insert`'s rule); its committed chunks carry `run:<id>` and can be reverted.
- **Redaction (6.7):** `Deps.Redactor(project)` is called once per run, and the function it returns at every use. That function must read the project's secrets at that moment (P4-07's job), so a secret added or rotated during the run is covered from then on; nil redacts nothing yet (`TODO(P4-07)` in `cmd/desktop`). In inputs and previews each text is redacted **before** it is JSON-encoded, so a secret with `"`, `\`, `&`, `<` or `>` is found as it is; the encoding has no HTML escapes, and the cut comes last. Errors, the run's status text and the log lines are redacted as text, panic values and stacks and the run log's own write errors included.
- **Previews:** a step's own `Preview`, or its `Values` as JSON, cut to 2048 bytes on a whole character, ending in `…`. The work is bounded: the values are encoded only until they pass 2048 bytes, a map's keys are sorted only as far as they can show (the smallest n by a heap of n), a value that isn't JSON-like shows only its type, and each text is taken only up to 2048 + 16 KB (the margin keeps a secret that starts in the shown part whole, up to 16 KB long). A `for_each` step's preview is its items' own previews, one per line, when they have them; else its `each` and `count`.
- **Project lease (2.7):** a run holds its project's lease from `Start` to its end. It is a `project.Reporter` too, so the runtime panel shows "step 2 of 5: fetch" with the step's timeout as its limit.
- **The database a run uses (seam for the dry run, 6.8, P4-09):** a run reads, writes and logs through its own `db`, set to `proj.DB` by `prepare`. Steps get it as `Input.DB` and must use it rather than `Input.Project.DB`. `Start` is `prepare` then `launch`. A dry run can open the `VACUUM INTO` copy as a second `ProjectDB`, swap it into `db` between the two, and read its outcome from the copy's run log before discarding the copy. The project's database and run log stay untouched (`TestRunOnCopy`).
- **Clock:** `Clock{Now, AfterFunc}`. The run, step and queue timeouts and the backoff all use it, so the tests use a fake clock. The step's clock can be held (`Input.Hold`): while a step waits for the writer behind a long migration, or for an LLM slot, the time doesn't count (7.5, 7.6).

**Elsewhere.**
- `project.Manager.load` runs `InterruptRuns` at **every** writable open (see decision 4), and the daily cleanup runs `CleanRuns` with `Deps.RunKeep`.
- `config`: `scheduler.run_preview_days` (90) and `scheduler.run_keep_days` (365), at least 1.
- `view.Catalog.PerItem(name)`.
- `app.FormPipelines` is the `viewwrite.Pipelines` seam (P3-06). A form source is a `form` run; anything else is `manual`. `*pipeline.RunningError` becomes `*viewwrite.RunningError` ("already running since 08:00"), and `store.ErrNotFound` passes through ("There is no pipeline X.").
- `cmd/desktop` builds the runner, applies `max_parallel_runs` changes at once, gives the runner to the forms, and adds `Refuse`/`Wait` to the shutdown.
- `store`: `WithWriteGuard`, `WithCommitHook`, `SchemaGuard`/`ErrSchemaMoved` and `DB.Fence` (see "Steps that ignore their context" and "Atomic with the write").
- `lifecycle.Shutdown` runs its waits side by side, so the turns' wait doesn't eat the runs' 5 s.

## Decisions

1. **A run's row is written when it leaves the queue**, started or skipped. A queued run lives only in the runner, so there is no `queued` status in the table and nothing for recovery to fix. `Status` reports `queued` from memory.
2. **A queued run counts as the pipeline's run.** A second manual start is refused, with "since" set to the time it was queued.
3. **Retries and timeouts:** `retry.max` counts retries, which the schema's minimum of 0 implies. The step timeout applies to each try and each item, because a whole-step limit can't fit a long `for_each`; the run timeout bounds everything. Errors that a retry can't fix aren't retried: an expression error, a missing runtime, `schema_changed`, a panic, and a step's `Permanent`.
4. **`interrupted` at every open, not only after a crash.** No run can start in a project before it has opened, so a `running` row at open time always belongs to a session that ended. This also covers a run that outlived the shutdown's 5 s wait, which leaves a clean lock and would otherwise stay `running` forever.
5. **The schema check runs before every try of a write step**, so a step whose `if` skips it never fails on a migration, and a migration between two items of a `for_each` is caught. It validates the run's own revision: a migration rewrites the saved pipeline, but the run goes on with the copy it started with.
6. **"The remaining steps"** means issues whose path is `/steps/N…` with N ≥ the current step. Top-level issues aren't about the schema.
7. **User stop:** a running run ends `failed` ("stopped by the user"), a queued one `skipped`. The app shutting down or the project closing gives `interrupted`.
8. **Inputs:** missing ones take their defaults. Unknown or missing required inputs, and values of the wrong type, are an `*InputError` from `Start`. Dates take the filters' forms and become ISO dates in the pipeline's zone. Numbers accept int, int64, float64 and json.Number; strings aren't converted.
9. **Each step gets its own copy of the outputs map** for its `Env`, because an expression that timed out may still read it (`expr.Env`'s rule).
10. **A step whose runtime isn't built** fails with "the step web.search can't run in this version yet", so pipelines that use later steps fail clearly until P4-04 to P4-08.
11. **The revision a run runs is the one saved when it was started**, also after it waited in the queue: `Start` checked the inputs against it, and the run log names it. A migration while it waited is caught when it leaves the queue: the schema version is read again and that revision validated against the schema as it is now.
12. **An abandoned try is not retried:** a step that ignored its timeout once will likely do it again, and each retry would leave another goroutine behind.
13. **The backoff cap stays in the runner (1 h, the first wait included), not in validation:** refusing a long backoff at save time would make pipelines saved with one fail at their start. A wait longer than what is left of the run's timeout ends the run with "the run took longer than its timeout", which names the cause. A validation *warning* for `backoff` > the pipeline's `timeout` would help; P4-02's checks have no warnings for pipelines yet.
14. **Test steps live only in tests.** `testCatalog` adds `test.*` step types to a fresh `view.BuiltinSteps()` with their runtimes. Migrations check their dependents against the global `view.Steps`, so the test binary adds the types (no runtimes) there too, once.

## Tests

`internal/pipeline` (fake clock, no sleeps on the clock; the only real waits are for other goroutines):

| Test | Covers |
|---|---|
| `TestStepsRunInOrder` | order, outputs between steps, inputs and date defaults, the run row (revision, trigger, source, schema version), step rows and previews, the Publisher (queued → running → success) |
| `TestIfSkips` | `if` false skips, `??` past a skipped step |
| `TestForEach` | `each` in order without the skipped item, `count`, per-item `if`, later steps reading `each[1]` |
| `TestRetryBackoff` | retry after 10 s then 20 s on the fake clock, no retry before the backoff, out of retries, permanent errors not retried |
| `TestStepTimeout` | 60 s default, nothing at 59 s; a held step clock doesn't run |
| `TestRunTimeout` | run timeout ends the run `failed`, the running step recorded with the run's error, later steps not run |
| `TestOnError` | `continue_on_error` gives `partial`, `on_error: continue` gives `partial` with two failures, the default stops `failed` |
| `TestOneRunPerPipeline` | manual and form refused with `RunningError`, schedule and catch-up recorded `skipped`, another pipeline runs alongside, the pipeline runs again after |
| `TestQueue` | `max_parallel_runs` 1, a queued pipeline refused, queue timeout gives `skipped` with its message, FIFO (b takes the slot before c) |
| `TestSchemaChangedDuringRun` | add_column during the run: it goes on and inserts; rename_column (with the dependent update): the insert fails `schema_changed` with the error, writes nothing, not retried; the rewritten pipeline runs |
| `TestSchemaChangedSkippedStep` | a write step skipped by `if` doesn't fail on a migration |
| `TestWriterFreeWhileStepWaits` | while a step waits on a channel the writer is idle with empty queues, and an interactive insert goes through; the step's write has source `run:<id>` |
| `TestPreviewCut` | 10 KB of `é` gives a ≤ 2048-byte, valid UTF-8 preview ending in `…` |
| `TestSecretsRedacted` | the secret is in no preview, error, inputs, status or log line; `[secret:conn]` is |
| `TestStop` | running gives `failed`, queued gives `skipped`; another project's run isn't stopped |
| `TestShutdownInterrupts` | `Refuse` gives `ErrClosed`; cancelling the app context gives `interrupted`, recorded before the close |
| `TestInterruptedAtOpen` | a `running` row reads `interrupted` after reopening, ended at its last step |
| `TestCrashMidRun` | **a worker process is killed mid-run** (after a write step, inside a waiting step); the reopen recovers (lock and log line), the run is `interrupted` and the committed write stays |
| `TestInputs` | missing, unknown and wrong-typed inputs, `json`/float numbers, relative dates, unknown pipeline (`ErrNotFound`), unknown trigger |
| `TestMissingRuntimeAndBrokenPipeline` | a step without a runtime; a pipeline broken since it was saved fails at its start with the validation errors |
| `TestActivity` | the runtime panel's line and the lease while it runs, both gone after |
| `TestRunOnCopy` | a run whose database is swapped for another between `prepare` and `launch` writes its rows and its run log there only; the project's table and run log stay empty |
| `TestCleanRuns` | retention defaults and shorter settings, previews by the run's start; a running run kept |
| `TestStepIgnoringContext` | a step that ignores its context: given up after the grace for its timeout (step `failed`), a stop (`failed`) and the shutdown (`interrupted`); the slot and lock freed; its later write refused by the guard and not in the table |
| `TestEndAfterLastStep` | a stop, the run's timeout or the shutdown after the last step (or a for_each's last item) finished: the run is `success` |
| `TestForEachItemFails` | the first failing item fails the step with "item 2: …", later items don't run, `each`/`count` kept for item 1 (preview, items 1); with `continue_on_error` the next step reads `count` and the run is `partial` |
| `TestBackoffCap` | `backoff: 2h` waits an hour before the first retry |
| `TestSchemaChangedDuringBackoff` | a rename during the backoff fails the retry with `schema_changed` before it writes; attempts 1 |
| `TestSchemaMovedBeforeWrite` | an add_column between the check and the write: the write fails `ErrSchemaMoved`, the step tries again without a retry and writes once |
| `TestSecretsJSONEscaped` | a secret with `& " \ < >` and `é` is redacted in the inputs, a values preview, a step's own preview and an error; none of its escaped forms is in the run log |
| `TestForEachPreview` | 2000 items of 10 KB give a ≤ 2048-byte preview; items' own previews make the step's |
| `TestPanicBeforeRow` | a panic before the run's row is written records it `failed` ("the runner failed: boom") |
| `TestStopWhileChecked` | a stop while the run is validated at its start: `failed`, "stopped by the user", no step ran |
| `TestManualRacesScheduled` | a manual and a scheduled start at once, 10 times: exactly one runs; the other is refused or recorded `skipped` |
| `TestProjectClosedUnderRun` | the project closed under a live run, then opened again by a new manager in the same process: the run reads `interrupted`, no late step rows |
| `TestShutdownBudget` | the budget counts from the cancel (deadline = cancel + 4 s, not first record + 4 s); 2 s left after a 2 s grace; with 1 s left the grace is 500 ms; past the budget, 0 |
| `TestSchemaMovedAfterWrite` | a try that wrote row a, then had its second write fail `ErrSchemaMoved`: no free rerun, the step fails, row a is there once |
| `TestPanicLogRedacted` | a step's panic with the secret: the error and the log line (value and stack) are redacted |
| `TestMapPreview` | a 3000-key map's preview equals the cut of the full encoding; a 200 000-key map gives a ≤ 2 KB preview starting with the smallest keys; a non-JSON value shows its type |
| `TestFakeClock`, `TestStepClockHold` | the test clock, and holds that nest |

Elsewhere:
- `store/runs_test.go` `TestRunLog`: request checks, a single end, no step for an ended run, reads, the interrupted end time, no change-log entries. `TestWriteGuard`: guards run in order inside the write, `SchemaGuard` fails a write after the version moved, a refusing guard writes nothing, a commit hook runs for a committed write and not for a refused one.
- `app/pipelines_test.go` `TestFormPipelines`: a form run recorded as `form` / `form:prices`, `viewwrite.RunningError` with `Since` the run's start and "already running since HH:MM", `ErrNotFound`.
- `lifecycle/shutdown_test.go` `TestShutdownWaitsSideBySide`: the runs' wait starts while the turns' wait still waits, with all of `WaitTimeout`.
- `store/undo_skip_test.go`: the format-4 test also drops the two new tables.

Checks run: `go build ./...`, `go vet ./...`, `go vet -tags bench ./cmd/...`, gofmt on the committed content, and `GOPROXY=off GOMEMLIMIT=1500MiB go test -p 2 -short ./...`.

## Review round 1 (Main-Session, of 1812623)

| # | Finding | Fix |
|---|---|---|
| 1 | A step ignoring ctx blocks run, Stop, shutdown | Try in its own goroutine, 2 s grace, then given up; write guard + `Fence` so no late write commits; `Step.Run` docs; `TestStepIgnoringContext` |
| 2 | JSON escapes hide secrets from redaction | Texts redacted before encoding, no HTML escapes, cut last (inputs and previews); `TestSecretsJSONEscaped` |
| 3 | Schema checked once per item, not per try | Check before each try; writes carry the version (`SchemaGuard`, in the write's transaction); `TestSchemaChangedDuringBackoff`, `TestSchemaMovedBeforeWrite` |
| 4 | Stop after the last step marks a success failed | A cause ends the run only when it cut a step short; `TestEndAfterLastStep` (3 causes, plain and for_each) |
| 5 | Backoff cap skipped the first wait | Capped from the first wait; cap stays in the runner (decision 13); `TestBackoffCap` |
| 6 | A failing for_each item lost the items before it | Step fails, keeps `each`/`count`, error names the item; `TestForEachItemFails` |
| 7 | Panic before StartRun left no row | Recorded as a failed row; `TestPanicBeforeRow` |
| 8 | Unbounded preview work, items' previews dropped | Bounded encoder; items' previews kept; `TestForEachPreview` |
| 9 | Redactor read once per run | Contract: the returned function reads secrets at each use; `TODO(P4-07)` in `cmd/desktop` |
| 10 | Revision timing | Kept: the revision from Start; documented in `prepare`, `execute` and decision 11 |
| 11 | `Wait`'s helper goroutine outlived ctx | Counter and channel; no goroutine |
| 12 | ErrNotFound after a reopen logged as an error | Logged at Debug; `FinishStep` refuses a run that isn't running. `ReadOnly()` is `Damage != nil`, so "read-only without damage" can't occur and the existing `Damage == nil` check covers it; `TestProjectClosedUnderRun` |
| 13 | Shutdown budget | `lifecycle` waits side by side; runs end their grace, fence and records within 4 s of the shutdown |
| 14 | Texts for runs that never started | All end "before the run started" |
| 15 | CleanRuns used different times | Both by the run's start |

Test gaps added: `TestManualRacesScheduled`, `TestStopWhileChecked`, `TestProjectClosedUnderRun`, and the "already running since" text in `TestFormPipelines`.

## Review round 2 (Main-Session, of bafffc9)

| # | Finding | Fix |
|---|---|---|
| 1 | The shutdown deadline started at the first record, after the grace | Starts when the app's context ends (`AfterFunc` in `New`, runner's clock); grace `min(2 s, left/2)`; `TestShutdownBudget` |
| 2 | The free `ErrSchemaMoved` rerun could repeat writes and calls | Only when the try wrote nothing (`store.WithCommitHook`), once; else under the retry rules; `Step.Writes` docs: tries must be safe to repeat; `TestSchemaMovedBeforeWrite`, `TestSchemaMovedAfterWrite` |
| 3 | Unredacted logs | Panic values and stacks (`call`, `main`), run-log write errors and the fence error redacted; `TestPanicLogRedacted` |
| 4 | Large maps sorted in full | Only the keys that can show (heap); `default` shows the type only; `TestMapPreview` |
| 5 | `Step.Run` doc | A try returning within the grace keeps its writes until then, partial ones included |
| 6 | Abandoned goroutines | `Runner.Abandoned()`, log line per give-up and late return; unbounded, said here and in the docs |
| 7 | Notes | `prepare` reads config and schema from `proj.DB` (P4-09 must change it, comment there and open items); guard and fence on the run's db; a fence timeout lets an in-flight write commit (comment, log text); the `recordOnce` gap is closed: `logged` is set only after `StartRun` returns, and `recordPanic` records with its own recover, so a second panic can't skip main's cleanup |

## Open items

- **Dry run (6.8):** P4-09 owns it (per Main-Session). Not built here; the seam is described under "The database a run uses". P4-09 still decides: whether a dry run takes a run slot and counts as "already running" (`launch` registers it in the active map, keyed by project and pipeline; a dry run probably needs its own key or none); how steps learn they are in a dry run so `app.notify`/`bucket.put` simulate and `http.download` writes to a temporary area (an `Input.Dry` flag is the obvious form); and how to run a pipeline that isn't saved yet (`prepare` reads the saved revision and the schema version from `proj.DB`, so a dry run needs the YAML passed in, and the version from the copy).
- **`Input.Hold`** is the seam for "waits don't count toward step timeouts" (7.5, 7.6). P4-04's db steps and P4-08's LLM steps must call it around the writer and LLM-slot waits. The runner can't see those waits itself.
- **Paused pipelines and `manual: true`:** `Start` doesn't refuse a scheduled start of a paused pipeline, or a manual start of a pipeline without `manual: true`. Pausing is the scheduler's (P4-10), and SPEC doesn't say whether a form may run a schedule-only pipeline.
- **Failure notifications (6.2)** and the `run:status` UI event: `Deps.Events` is the seam; nothing in `app` implements it yet (P4-10, P4-12).
- **Redactor:** nil in `cmd/desktop` until P4-07's connections (`TODO(P4-07)` there). P4-07's function must read the secrets at each use.
- **A step that ignores its context** is given up on after 2 s, and its writes through `ctx` are refused; but its goroutine stays until it returns, and its effects outside the database (an HTTP call, a file) go on. Real steps must honour `ctx`.
- **An `*InputError` from a form** reaches viewwrite as a plain error ("Something went wrong"). Form fields were checked against the pipeline's inputs at save time, so this needs a hand-made value.

## SPEC text suggestions

- **6.2 (one run):** "A queued run counts as the pipeline's run: a manual or form start is refused, and a scheduled one is recorded as skipped."
- **6.2 (status):** "*Stop* ends a running run `failed` ('stopped by the user') and a queued one `skipped`. `interrupted` is for the app stopping or the project closing during the run."
- **6.3 (`retry`):** "`max` is the number of retries after the first try (0–10). The wait before a retry starts at `backoff` (default 10 s) and doubles each time. Errors a retry can't fix (an expression error, `schema_changed`, a bad input) aren't retried."
- **6.3 (`timeout`):** "The step timeout applies to each try, and to each item of a `for_each`."
- **6.3:** "`if` must give true or false, and `for_each` a list. `count` is the number of entries in `each`."
- **6.1 (`timeout`):** "The run's timeout counts from when the run leaves the queue; the queue's wait is bounded by the same duration."
- **6.6 (schema version):** "At each write of a write step, the runner validates its own revision of the pipeline again, since a migration rewrites the saved one. Only errors in the steps from the current one on fail it. A run that no longer validates when it leaves the queue fails before its first step."
- **6.6 (run log):** "A run is recorded when it leaves the queue (started, or skipped for waiting). The run log has no change-log entries and no undo."
- **6.6 (retention):** name the settings `scheduler.run_preview_days` (90) and `scheduler.run_keep_days` (365); a running run is never deleted.
- **6.3 (`for_each`):** "The first item that fails fails the step, and the items after it don't run. The step's output keeps `each` and `count` for the items before it."
- **6.5 (steps):** "A step must stop soon after its timeout or a stop; one that doesn't is given up on after a short grace, and nothing it writes afterwards is kept."
- **2.7 step 2:** "Runs still `running` become `interrupted` at every open, not only after a crash; their end is their last step's."
