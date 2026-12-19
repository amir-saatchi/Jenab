# P4-08 — LLM steps
**Type:** Feature
**Status:** Open
**Gate:** 4 (Phase 4)
**Needs:** P4-03
**Requirements:** R-50

## Goal
`llm.select` and `llm.extract`: the only steps where a model judges. The data still moves in Go (SPEC 6.5).

## Scope
- **`llm.select`:** the model sees the items and returns only the indexes it chose, in ranked order, plus the `add` fields for each. The runtime returns the **original** items with the added fields, so a model can't change a URL or a title.
  - With fewer items than `count`, all are returned, ranked.
  - Items beyond `max_input_tokens` (default 20,000) are dropped, with a warning in the run log.
- **`llm.extract`:** `input`, `instruction` and an `output` field schema give `data`.
- **Models:** `model` is an alias from `config.yaml`. Pipeline steps default to `fast`. A missing alias fails validation.
- **Output:** checked against its schema; invalid output is retried once, then the step fails. Token usage is recorded for each step and summed into the run (6.6).
- **Provider errors (3.8):** `rate_limited`, `overloaded` and `transport` wait, and the step's `retry` decides how often to try again. Time waiting for a slot or a provider pause doesn't count toward the step's timeout, but does toward the run's. `quota` and `request` fail at once.
- **Limits:** background calls share `max_parallel_calls` (7.6).
- **Untrusted input:** items are data. The prompt frame says so, the same for every model (1).

## Done when
- Tests with the fake provider: indexes out of range or repeated, `add` fields missing, invalid output retried once, a provider pause that doesn't use up the step timeout, `quota` failing at once, and token usage summed.
- A model check on the reference models picks five relevant items out of forty from recorded feed items, and every returned URL is one of the input URLs.
