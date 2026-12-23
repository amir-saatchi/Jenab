# TASK-090 — Every migration step field in `apply_migration`'s schema
**Type:** Task
**Status:** Done
**Gate:** 4
**Needs:** –

## Goal
On 2026-12-23 `thinkingmachines/inkling-2-small` (NVIDIA) sent all its `apply_migration` calls with steps that held only `op`, even after errors that named the missing fields. The tool's schema declared only `op`; the other fields were in the `migrations` skill. An API or a model may leave out what isn't declared, so declare every field, the same way for every model.

## Scope
1. Declare every field of the 14 step ops in a form that every provider kind takes. Go stays the judge, with its errors by path.
2. A test that keeps the schema and the store's parser together.
3. Check every other tool for fields that only a text or a skill describes.
4. Measure what it adds to a request.

## Done when
- The schema and the parser agree, by a test, and Go's errors are unchanged.
- The report lists every tool with a verdict.
- The reference models take the schema in a live check.

## Result
Done on 2026-12-23. Report: [TASK-090-report.md](reports/TASK-090-report.md).

- **Form:** one flat step object with only `op` required. `columns`, `column`, `unique` and a column's `default` have more than one shape, each a small nested `anyOf`. A plainer form without `anyOf` is in the report's appendix, in case an API refuses it.
- **Checks:** the new `tool.Spec.Check` is the looser schema a call is checked against, so the store's errors and the count of tries are as before.
- **Other tools:** 60 schemas checked, no other gap. Maps keyed by the user's names (`insert`'s rows, `query`'s parameters, page filters, `rebuild_table`'s mapping) can't be declared.
- **Size:** `apply_migration` is about 1,080 tokens instead of 410, only in the schema agent's requests.
- **Live check:** on 2026-12-23 `gemini-3.5-flash-lite`, `claude-haiku-5-5` and `nemotron-3-ultra` took the schema and sent complete steps. `inkling-2-small` never got that far: three requests broke off after almost 4 minutes, and their retries had no answer at the 8-minute limit.
- **No effect on the design:** Gemini often leaves the news key at `url` when it adds a coin (schema-widen T4). The same three goals, 10 times each per schema, gave the right key in 9 of 23 migrations with the old schema and 8 of 21 with the new one. The wording of the main agent's goal decides it: one goal always led to the right key, two rarely did. A hint in the schema gave 11 of 25, so it was left out.
- **Not checked live:** the `openai` kind (no key) and local Ollama (not running).
