# P4-02 report — Pipeline storage and validation

**Branch:** `claude/confident-bun-0d653e` · **Packages:** `internal/store`, `internal/view`, `internal/tool`, plus small changes in `agent`, `app`, `native`, `scenario` · **New dependencies:** none

## What was built

**Storage (`internal/store`).**
- New project.db format step 9: `_jenab_pipelines`. It has the columns of `_jenab_views` and `_jenab_pages`, plus `paused INTEGER NOT NULL DEFAULT 0` (the Pause schedule flag).
- `KindPipeline` joins `ConfigKinds`. Saves, deletes, revisions, conflicts, the change log, Undo turn, rewind and `project:configs` all work for pipelines the same way they work for views and pages.
- `Config.Paused` is new. `SetPipelinePaused(PipelinePause)` pauses or resumes a pipeline:
  - it raises the revision and writes a change-log entry with op `pause` or `resume`;
  - Undo turn reverts it;
  - a save keeps the flag as it was.
- Pipelines are counted in `ConfigStamp`. Undo text names them ("1 pipeline").
- **Project card:**
  - full form: a `Pipelines:` section, one line per pipeline with its ID, trigger, "schedule paused by the user" when paused, its description, and `— broken: <first issue>; read_config shows it, save_pipeline fixes it`;
  - each table line ends with `; pipelines X`;
  - short form: `Pipelines (n; read_config shows one): …` and `Broken pipelines (…)`.

**Validation (`internal/view`).** Pipelines use the views' validator: the same loader and its limits, `Issue`/`Result`, `Env`, line:col and the cap of 50 issues. `Validator.Pipeline(ctx, src)` runs SPEC 10's checks 1 to 8, and `Validator.Config` detects pipelines.

| Step | What it checks | Where |
|---|---|---|
| 1 Parse, schema | `schema/pipeline.json` for the top level, with custom formats `cron`, `iana-tz` and `go-duration`. It also checks input names and defaults (a default must fit the input's type; dates use the filters' forms), step IDs (ASCII identifiers, unique) and the shared ID space. | `pipeline_check.go`, `formats.go` |
| 2 Steps | Every `use` is in the catalog ("did you mean"). Each step's `with` is checked against that step's own schema. Fields that must be written out (`db.query.sql`, `db.insert.table`, `on_conflict`, `llm.extract.output`, …) refuse expressions. Per-step rules come from the step type's `Check`. | `catalog.go`, `pipeline_steps.go` |
| 3 References | `CompileTemplate` with a `Scope`: only earlier steps and their declared outputs, only declared inputs, and `item` only inside `for_each`, `transform.map` fields and `transform.filter` conditions. Connections go through a seam (below). A `run_pipeline` target from a view, form, page button or action is checked against the saved pipeline. | `pipeline_check.go`, `check.go` |
| 4 Schema | For `db.*` steps: the table exists, `_jenab_*` tables are refused, the columns exist, and pipeline columns (`_run_id`, `_fetched_at`) and generated columns are refused. A row must cover the table's NOT NULL columns that have no default; this also checks the fields of the `transform.map` step whose `${{ steps.X.items }}` a `db.insert_many` writes. A table with match columns refuses `conflict_key`. Otherwise `conflict_key` must be the primary key or a non-partial unique index. `db.update` refuses key columns in `set`. | `pipeline_steps.go` |
| 5 SQL | `db.query` goes through the views' text check and prepare. `db.update`'s `where` is checked as `SELECT 1 FROM t WHERE (…)`. A `:name` with no value in `params` is an error; a param the SQL doesn't use is a warning. | `pipeline_steps.go` |
| 6 Expressions | `expr.CompileTemplate` on every value. Line:col points into the expression itself, past the opening quote of a one-line value. | `pipeline_check.go` |
| 7 Trigger | Needs `schedule`, `manual: true`, or both. Checks the cron (seam below) and the IANA zone (`time/tzdata` is embedded; `Local` and `""` are refused). `timezone` or `catch_up` without a schedule is a warning. | `formats.go`, `pipeline_check.go` |
| 8 Network | Only `http`/`https`. Hosts that are written out go in `Result.Hosts` (lower case, sorted). A URL whose host comes from an expression can't send headers. A URL can't carry a user name or password. `api.get` paths start with `/`, written out, and stay on the connection's host (no `//`, no `://`). | `pipeline_steps.go` |

- **Catalog.** The catalog (`view.Steps`, type `Catalog`) registers every step of SPEC 6.5 with its input schema and outputs, so validation covers all of them:
  - the steps that come later are registered too. `llm.decide` and `script.starlark` are marked `Later` and refused with a message saying what to use instead;
  - `Catalog.SetRuntime` / `Runtime` is the slot where P4-03 onwards hang each step's runtime.
- **Migrations.**
  - Pipelines are migration dependents of kind `pipeline` (`pipeline_migrate.go`): `Reached`, `Update`, `Check` with the before/after "uses X, which the migration renamed or dropped" logic, and `List`.
  - `ColumnsUsed` covers pipelines: row keys, `conflict_key`, `set`, and SQL names.
  - `apply_migration`'s `updates.kind` description and `prompts/schema.md` now mention pipelines.
- **Broken marks.** `BrokenPipelines` sits next to `BrokenViews`. Both share one cache keyed by schema version, config stamp and object stamp, and the project card marks broken pipelines.
- **Uses.**
  - `Uses.Pipelines` holds `run_pipeline` targets: view actions, a form's submit, page actions and buttons;
  - `UsersOf(KindPipeline)` finds the views, forms and pages that run a pipeline;
  - `MissingRefs` reports a pipeline deleted between validate and save;
  - `UsesOf` gives a pipeline's tables from its `db.*` steps;
  - `CardRefs` gives a pipeline's trigger.

**Tools (`internal/tool`).**
- `save_pipeline` is new: `Areas: Pipelines`, `WritesDB`, and it shares the turn's repair counts and early-stop notice with `save_view` and `save_page`. A failed save produces the notice "save_pipeline daily_btc failed validation (3 errors) and was not saved. Fix and save it, or tell the user why not.". A successful save ends with "Its steps call: host, host.".
- The chip says "Pipeline saved/deleted: id".
- `validate` takes pipelines and lists their hosts.
- `read_config` shows `pipeline X, revision N:` and adds "the user paused its schedule" when paused.
- `delete_config` deletes a pipeline. It refuses while a view, form or page runs the pipeline, and names that user.
- Not-found errors now say "No view, page or pipeline".
- `CheckConfig` takes pipelines.

**Elsewhere.**
- Block 1's first line now names pipelines, because a registered tool has `Areas: Pipelines`.
- `app.ConfigService.List("")` stays views and pages only. `Read` with kind `""` answers not-found for a pipeline.
- Undo text names "the pipeline X".
- The scenario harness lists `save_pipeline` among the config tools.

## Decisions

1. **The code lives in `internal/view`.** It shares the loader, schemas, `Issue`/`Result`, `Env`, `Check` and the SQL check with views. A separate package would have had to export most of that.
2. **Views, pages and pipelines share one ID space.** `run_pipeline: x` and the change-log target `pipeline:x` are unambiguous, `read_config`/`delete_config` take only an ID, and the error says "views, pages and pipelines share their IDs".
3. **A pipeline's `Title` column stores its `description`.** The `Type` column is `pipeline`.
4. **Pause is a change of the pipeline.** It raises the revision, so a stale save conflicts. It is in the change log as `pause`/`resume`, and Undo turn reverts it. Pausing a paused pipeline writes nothing.
5. **Cron (step 7) is a minimal strict check behind a seam:** `var CronCheck = checkCron` in `formats.go`.
   - It checks exactly 5 fields, ranges, steps only on `*` or a range, month and day names, and `7` as Sunday.
   - It accepts the macros `@yearly`…`@hourly`, and refuses `@reboot`, `@every`, `TZ=`/`CRON_TZ=`, and `L W # ? H`.
   - It refuses a day of month that none of the chosen months has (30 in February), when the day-of-week field starts with `*`.
   - It doesn't do the 9-year lookahead: P4-10 replaces `CronCheck`.
6. **Connections (step 3) use a seam:** `Validator.Conns` (interface `Connections`, type `Connection{ID, Host, HasKey, Keyed}`).
   - Nil means the user has none, so a step that names a connection fails with "there is no connection X: the user has no connections yet".
   - The tools pass nil until P4-07.
   - A keyed connection without a key in the keychain is an error.
7. **Host approval (step 8)** only lists the hosts, in `Result.Hosts` and in the save, validate and read results. P4-06 adds the approval.
8. **`web.search`:**
   - `source: news` is refused as not in v1, with feed.read suggested instead (SPEC 9.2's note);
   - `Validator.SearchProvider` is a seam for "web needs a search provider". Nil skips that check until P4-05/P4-06 wire it.
9. **`on_conflict`** is `error`/`skip`/`update`, matched on the table's match columns when it has them; a `conflict_key` is then an error. Otherwise the key must be the primary key or a non-partial unique index. This is the 2026-12-19 decision.
10. **`run_pipeline` targets:**
    - a form's fields must be the pipeline's declared inputs ("did you mean"), with controls that fit the type:
      - string: text, textarea, select or file (the file's key);
      - number: number or select;
      - boolean: checkbox;
      - date: date;
    - inputs without a default need a field;
    - a button or an action needs every input to have a default.
11. **`save_pipeline` is offered without tables too** (`When` is 0), since a pipeline may only fetch and notify. `validate`, `read_config` and `delete_config` are offered when the project has tables **or any saved view, page or pipeline**: a new `tool.When` flag, `WhenConfigs`, set by the agent's tool list from `ProjectDB.HasConfigs`.
12. **Left for later tickets, with seams or TODOs:**
    - cascadia's check of a written-out CSS selector in `html.extract` (`TODO(P4-06)`). cascadia is an indirect dependency only, so I didn't promote it without approval. **Open for P4-06.**
    - JSONPath is checked only for its leading `$`;
    - model aliases in `llm.*`: config.yaml's aliases aren't reachable from the validator, so there is a **seam**, `Validator.Model func(name) string` ("" when usable, else why not), called for `llm.select`/`llm.extract`'s `model`. Nil skips the check; P4-08 sets it;
    - the dry run (SPEC 10 step 9) is P4-03's;
    - cron: `*/60` (a step larger than the field's span but within its max) and the 9-year lookahead are left to P4-10's full check.
14. **One validator for the project:** `view.ForProject(db)` is used by the config tools and by the project card's broken marks (`broken.go`). P4-06, P4-07 and P4-08 set `SearchProvider`, `Conns` and `Model` there once.
15. **Pause and delete:** a save carries the pause flag only from a live pipeline. A delete clears it on the tombstone, so a pipeline saved again after its delete starts with its schedule on. Undo of the delete restores the flag it had.
16. **A save re-checks the pipeline's users.** After validation, `save_pipeline` (and `validate`) checks each form, button and action that runs it (`UsersOf`) against the new pipeline. A new failure of a user is a warning naming it (`the page run_btc runs it and fails with it: …`). The save still goes through, as with views. Only the views and pages whose text names the pipeline's ID (in NFC, as IDs are stored) are parsed. A reference spelled with YAML escapes would be missed; that costs only the warning.
17. **`db.update`'s `where` is one condition.** A tokenizer pass (strings, quoted names, `[…]`, `--` and `/* */` comments skipped) refuses a `)` that closes a bracket the condition didn't open, a `(` left open, an unclosed string or comment, and `;`. A condition that is only comments and spaces gets the same "needs a condition" error as an empty one. The SQL check's position is mapped to the condition's own line and column. The condition is then prepared as the real `UPDATE "t" SET "c" = NULL, … WHERE (…)`, without running it, through an optional `view.WritePreparer` Env (`ProjectDB.PrepareWrite` on a reader in a read transaction; `DependentTx.PrepareWrite` in a migration).
18. **A field that takes a value or an expression takes one expression and nothing else** (`if`, `for_each`, and a `with` field whose schema refuses text, such as `count`, `limit`, `fail_on_status`). `expr.Whole` tells; text around an expression or two expressions are an error. Text before the expression already failed the schema; text after it, or between two, is this check.
19. **URLs:** spaces or line breaks around a URL get their own message. Spaces and control characters in it are refused (outside expressions). A port must be 1 to 65535. **A host written out in part and continued by an expression** (`https://api.com${{ x }}`) **is refused**: the request would go to a host that isn't the one listed. A host that comes whole from an expression (`https://${{ x }}/…`, or with a written-out port, `https://${{ x }}:8443/…`) is allowed, without headers, as before. **An expression followed by host text** (`https://${{ x }}.trusted.com/`) **is refused too**: a host is all written out or all from expressions. The text around expressions comes from expr's own scanner (`expr.Literals`, the one Template and Whole use), so a `}}` in a quoted string doesn't end an expression early.
20. **Cron:** whitespace around the schedule and tabs or line breaks in it are refused (they'd be stored as written). Macros must be lower case, as SPEC 6.2 lists them. A negative value says so.
21. **Config detection:** a config is a pipeline when it has `steps`, `trigger`, `inputs`, `on_error` or `timeout`, and no `type` or `rows`.
22. **Step IDs starting with `__`** are refused: expressions keep those names.
23. **`on_conflict`:** `skip` or `update` on a table with no match columns, primary key or unique index is an error. `conflict_key` with `on_conflict: error` or none is a warning.
24. **Over 50 steps,** the error adds "fix this first, other errors may follow".
25. **A form or button whose saved pipeline doesn't load** says the pipeline is broken.
26. **The migration repair hint** names `save_view`, `save_page` or `save_pipeline` by the broken dependents' kinds.
13. **Tool groups ("Build and run")** aren't in the app yet (SPEC 8.6 note). `save_pipeline` gets `Areas: Pipelines`, which is what block 1 reads.

## Open items

- **Field reads after `db.query` (review item 13):** a column rename leaves `item.keyword` reads after a `db.query` stale, and nothing flags them. Warning on them needs the item's source followed through `for_each` into the query's result columns. Not done; for the runner tickets or a later validation pass.
- **cascadia's selector check** in `html.extract` is P4-06's.
- **Undo of a first save doesn't check users** (as for views): undoing the first save of a pipeline deletes it without checking the forms or buttons that run it. They show as broken on the next card.
- **A save validated before a migration but written after it** is checked only for the references in the write (as for views).
- **`validate` isn't offered in the turn of the first `save_pipeline`** in a project with no tables: `WhenConfigs` joins the tool list at the next cut. No change, since the save runs the validator itself.

## Tests

- `store/pipelines_test.go`:
  - save, change log, shared IDs, "1 pipeline", Undo turn of a save (gone), redo, delete, and Undo turn of the delete (restored);
  - pause and resume: revision, change log, no-op, stale conflict, a view refused, a save keeping the flag, undo.
- `view/pipeline_test.go`:
  - **SPEC 9.2's `daily_btc`** validates against 9.1's tables, with hosts `api.example.com`, `markets.example.org`, `news.example.com`;
  - **a broken copy per check (23 cases, steps 1 to 8)**, each with its step, path, message parts and line;
  - **one copy with 7 errors** from 6 checks, in SPEC 10's order, each with a line;
  - network and connections with a fake `Connections`;
  - db steps (conflict key, update set and where, params, SQL from an expression);
  - cron (8 good, 17 bad);
  - **run_pipeline targets**: a form against the saved pipeline, wrong field, wrong control, missing input, a button without defaults, and **a form that fails after the pipeline is deleted**;
  - shared IDs;
  - a config that isn't a mapping.
- `view/pipeline_migrate_test.go`:
  - dependents list a pipeline's columns;
  - **a migration renaming `btc_news.reason` fails naming `pipeline:daily_btc`, and commits with the pipeline rewritten**;
  - a migration that doesn't reach the pipeline leaves it alone;
  - card lines, paused and broken;
  - `UsersOf`, `UsesOf` and `MissingRefs` for pipelines.
- `tool/config_pipeline_test.go`: save_pipeline end to end, the **early-stop notice text**, validate, read_config (paused too), the shared ID, delete refused while a page button runs it, delete, and a page save that fails once the pipeline is gone.
- Updated tests:
  - the old "pipelines can't be saved yet" expectations now expect "no pipeline daily_btc; save the pipeline first";
  - `TestNoEnv`: a `run_pipeline` target is a reference, so with no project it isn't checked;
  - tool spec and name lists;
  - block 1's line;
  - two store tests that open old formats now also drop or skip the new table.

Review round (tests added):

- `store`: `TestPipelinePauseAfterDelete` (pause, delete, save again: not paused; undo of the delete: paused again).
- `agent`: `TestConfigToolsWhenNeeded` (a project with no tables and one pipeline is offered validate, read_config and delete_config); `TestSaveTools`.
- `tool`: `TestSavePipelineChecksUsers` (a save that adds a required input warns about the page button that runs it; saving it back doesn't); `TestConfigToolSpecs` updated.
- `view`: `TestDBUpdateWhere` (the two escapes from the review and four more, brackets in strings and comments, the condition's own position, the prepared UPDATE and a SQLite error from it); `TestWholeExpressionFields`; `TestPipelineURLs`; `TestCronCheckStrict`; `TestOnConflictAndIDs`; `TestConfigDetectsPipelines`; `TestTooManySteps`; `TestRunBrokenPipeline`; `TestLLMModelSeam`.
- `expr`: `TestWhole`.

Second review round: `TestPipelineURLs` gains an expression followed by host text (refused), an expression host with a port and a `}}` in a quoted string (both fine); `TestDBUpdateWhereOnlyComments`; `expr.TestLiterals`.

Checks run: `go build ./...`, `go vet ./...`, `go vet -tags bench ./cmd/...`, gofmt on the committed content, and `GOPROXY=off GOMEMLIMIT=1500MiB go test -p 2 -short ./...`.

## SPEC text suggestions

- **10 / 8.1:** say that views, pages and pipelines share one ID space, and that `read_config` and `delete_config` take a pipeline's ID too. `delete_config` refuses while a form, button or action runs the pipeline.
- **6.10 (Pause schedule):** "Pausing or resuming raises the pipeline's revision and is in the change log as pause/resume; Undo turn reverts it. A save keeps the flag."
- **6.3:** "A step ID is ASCII letters, digits and `_`, starting with a letter or `_`, unique in the pipeline."
- **6.2 (inputs):** "A date input's default uses the filters' forms (ISO date, today, today-7d, start_of_month …). A button or an action can run only a pipeline whose inputs all have defaults; a form gives the rest, one field per input, with a control that fits its type."
- **10 step 7:** name the minimal check, for example "until the full check (P4-10), the schedule is a strict 5-field cron or one of @yearly, @monthly, @weekly, @daily, @hourly".
- **3.2 (card):** the pipeline line format: `- id: <trigger>; schedule paused by the user; "<description>" — broken: …`.
- **6.5 `db.update`:** "`set` can't change the key columns (primary key)."
- **6.5 `db.update`:** "`where` is one SQL condition: its brackets balance, and it has no `;`."
- **6.4:** "A field that takes a value or an expression (`if`, `count`) takes one `${{ … }}` and nothing else."
- **6.7:** "A URL's host is written out whole, or comes whole from an expression; a host written out in part is refused."
- **6.5 `db.insert`:** "`on_conflict: skip` or `update` needs match columns, a primary key or a unique index; `conflict_key` is used only with them."
