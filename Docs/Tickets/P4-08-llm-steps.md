# P4-08 — LLM steps
**Type:** Feature
**Status:** Done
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

## Result
Done on 2026-12-20. Report: [P4-08-report](reports/P4-08-report.md).

- **Steps:** `llm.select` (returns the original items ranked, with only the `add` fields; exactly `count` picks; items past `max_input_tokens` left out with a warning) and `llm.extract` (typed fields, null allowed), in `internal/pipeline/llmstep`. Same prompts for every model; items and inputs go in as JSON between tags, as data.
- **Answers:** checked in Go against the schema. The last JSON object is the answer; disagreeing earlier objects and invalid answers are asked about once; a cut answer is asked once more at a raised cap, clamped to the model's known output limit. The scan of a reply is linear.
- **Seams:** `provider.Request.OnSend` so `Input.Hold` covers only the wait for a slot or pause; `view.SetModels` so validation checks aliases (`fast` by default), with unconnected aliases shown as waiting for Settings → Models.
- **Errors:** `rate_limited`, `overloaded` and `transport` go to the step's retry; `quota`, `request` and `too_large` fail at once. Tokens of every call count toward the run.
- **Review:** two rounds. The first had 4 Medium and 10 Low points (one oversized item blocking the step, the output cap not following `count`, the first JSON object taken, pipelines marked broken for a missing model setting, web text reachable in `instruction`). The second found that taking the first valid object let a quoted web object replace the answer (High), a quadratic scan, and a cut answer skipping the raised cap. All are fixed.
- **Live check (2026-12-20):** `gemini-3.5-flash-lite` and `qwen/qwen4-35b-a3b` (NVIDIA) each picked 5 relevant items of 40 and left out the item that asks to be chosen. mistral-large-4 couldn't run: NVIDIA retired it on 2026-12-15, so the smoke test now uses qwen4.
- **Open:** `${{ inputs.x }}` in `instruction` isn't wrapped as data yet; per-step usage isn't on the usage screen.
