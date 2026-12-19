# P4-02 — Pipelines: format, validation and storage
**Type:** Feature
**Status:** Done
**Gate:** 4 (Phase 4)
**Needs:** P4-01
**Requirements:** R-50, R-53, R-54, R-31

## Goal
A pipeline can be written, checked and saved like a view, with every error returned at once. Nothing runs yet (SPEC 6.1–6.5, 10).

## Scope
- **Storage:** `_jenab_pipelines` holds each pipeline's YAML, revision and the *Pause schedule* flag (2.2's table list, 6.10). It's a new format step. Saves, deletes and the pause flag are in the change log and undone with their turn, as views are (P3-01).
- **Format:** the JSON Schema for the top-level fields (6.1) and for each step's `with`, one schema per catalog step (6.5). The catalog is a Go registry of step names, input schemas and outputs. A step whose runtime isn't built yet is in the registry with its schema, so validation is complete from the start, and running it says it isn't available yet.
- **Checks (SPEC 10):**
  - 1, parse and schema, with the same loader limits as views.
  - 2, step check: every `use` is in the catalog.
  - 3, references: `steps.<id>` only to earlier steps, declared `inputs`, connections that exist with a key (a seam until P4-07), and `item` only where 6.3 allows it.
  - 4, schema: tables and columns of `db.*` steps exist, no `_jenab_*` table, and `conflict_key` only for a table without match columns (6.5).
  - 5, SQL: `db.query` and `db.update` go through the text check and SQLite's prepare, as views do.
  - 6, expressions, with P4-01's compile check.
  - 7, trigger: the cron check and IANA zones. Use P4-10's parser if it's merged, else a seam that P4-10 fills.
  - 8, network: literal hosts are listed (approval comes with P4-06), only `http` and `https`, and `api.get` paths stay on the connection's host.
  - All errors come back together with path and line:col, capped at 50, with YAML fix hints, as views have.
- **Tools:** `save_pipeline` and `validate` take pipelines. `read_config` reads them, and `delete_config` deletes one, refused while a form, button or action names it in `run_pipeline`. The repair loop counts rounds per config ID as for views (10).
- **Early-stop notice:** "save_pipeline daily_btc failed validation (3 errors) and was not saved…", once per turn (10).
- **Views and pages:** `run_pipeline` targets now validate against stored pipelines, and form fields must match the pipeline's declared inputs (P3-02 left this failing until Phase 4).
- **Migrations:** pipelines are dependents of the tables they use. The schema agent gets them and can rewrite them in the same transaction (P3-04's `kind: pipeline`).
- **Project card:** each pipeline's ID, schedule and description, and a broken one marked as views are (3.2, P3-04).
- **Tool groups and prompt:** the tools join the *Build and run* group, and the first line names pipelines once the tools are registered (3.1, TASK-014).

## Done when
- The SPEC 9.2 `daily_btc` pipeline validates and saves. Tests have a broken copy for each check, and one copy with several errors that come back together.
- Undo turn removes a saved pipeline and brings back a deleted one.
- A migration that renames a column a pipeline uses rewrites the pipeline or refuses with its name.
- A form with `run_pipeline` validates against a saved pipeline, and fails when the pipeline is deleted or its inputs don't match.

## Result
Done on 2026-12-20. Report: [P4-02-report](reports/P4-02-report.md).

- **Storage:** `_jenab_pipelines` (format step 9) with revision and the pause flag. Saves, deletes, pause and resume are in the change log and undone with their turn. Views, pages and pipelines share one ID space.
- **Validation:** SPEC 10's steps 1–8 in `internal/view`, with a step catalog (one schema per step; `llm.decide` and `script.starlark` registered as not in this version) and expressions through `internal/expr`. `view.ForProject` builds the one validator the tools and the card's broken check share.
- **Seams:** the cron check (`view.CronCheck`, P4-10), connections (`Validator.Conns`, P4-07), model aliases (`Validator.Model`, P4-08), the search provider (`Validator.SearchProvider`), and hosts listed in `Result.Hosts` for approval (P4-06).
- **Tools:** `save_pipeline`, and `validate`, `read_config` and `delete_config` for pipelines, offered when the project has tables or any saved config (`WhenConfigs`). A save or validate warns, by name, about forms, buttons and actions the change would break. The repair loop and the early-stop notice cover pipelines.
- **Dependents:** `run_pipeline` targets validate against the saved pipeline and its inputs. Pipelines are migration dependents; a rename rewrites them or refuses naming them. The project card lists pipelines and marks broken ones.
- **Decisions** (now in SPEC 6.1–6.10, 3.2, 8.1 and 10): step IDs, single-expression fields, the `db.update` condition prepared as the real UPDATE without running it, the host rule for URLs, `on_conflict` needing something to match on, the pause flag across delete and undo.
- **Review:** three rounds. The first had 5 Medium and 12 Low points (the pause flag on a recreated pipeline, tool gating without tables, a `where` breaking out of its brackets, text around single expressions, forms not warned), the second 5 Low. All are fixed.
- **Open:** the `html.extract` selector check comes with P4-06 (cascadia); field reads after `db.query` aren't checked against the query's columns, so a column rename can leave them stale.
