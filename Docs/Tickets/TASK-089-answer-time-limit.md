# TASK-089 — The schema agent's hang on qwen4, and a time limit per answer
**Type:** Task
**Status:** Done
**Gate:** 4
**Needs:** –

## Goal
On `qwen/qwen4-35b-a3b` (NVIDIA) every schema-agent request streamed until the scenario runner's 8-minute limit ([QWEN4-SUITE-report](reports/QWEN4-SUITE-report.md)). Events kept coming, so the stall timeouts (SPEC 3.8) never fired, and the app had no limit on a whole answer. Decided on 2026-12-20: find the cause, and add a limit for every model.

## Scope
1. Find out what qwen4 streams on the schema agent's request, and whether the request causes it.
2. A time limit per answer in the provider layer, the same for every model, with a setting. Check what each caller does after a cut, and that none tries again in a loop.
3. Rerun `missing-features` and `project-card` on qwen4, and recommend whether it can be the `openai_compatible` reference model.

## Done when
- The cause is known and recorded.
- An answer that never ends is cut, with tests on a fake stream and a fake clock for each caller.
- The report has the rerun and a recommendation.

## Result
Done on 2026-12-22. Report: [TASK-089-report.md](reports/TASK-089-report.md).

- **Cause:** the model. It writes a correct `apply_migration`, then adds parallel tool calls without end. The schema agent's request has the same settings as the chat's. Recorded, not worked around.
- **Limit:** `llm.answer_max_minutes`, default 20, from 1 to 1,440 (SPEC 3.8, 7.6), also on *Settings → Models* and as the scenario runner's `-answer-max-minutes`. No caller retries a cut answer.
- **Also fixed:** a turn that gave up after repeated stalls ended silently, as if the user had pressed *Stop*. It now ends with its notice.
- **Rerun:** all 14 schema-agent requests ran away again; 7 were cut by the limit (set to 3 minutes for the runs) and 7 ended at the run's own limit.
- **Recommendation:** qwen4 is not fit as the reference model. Which model to probe next is open.
