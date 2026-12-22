# TASK-089: the schema agent's hang on qwen4, and a time limit per answer

**Date:** 2026-12-21, 11:35 to 13:50 UTC.
**Model:** `qwen/qwen4-35b-a3b` on NVIDIA's free endpoint (`openai_compatible`, `https://integrate.api.nvidia.com/v1/`, key `NVIDIA_API_KEY`). No other provider was called.
**Branch:** `claude/pensive-shannon-548c9c`, from main at a1a901d.

## Summary

- **What qwen4 streams:** the schema agent's first request gets a few hundred bytes of thinking, then **tool calls that never end**. The model writes a sound `apply_migration` call, then keeps opening more parallel calls without waiting for any result: the same `apply_migration` again and again, or `query` and `describe_table` calls that check the table it hasn't made yet. A delta comes about every 100 ms, the longest gap was 14 s, and no `finish_reason` ever comes. So the stall watchdog (60 s between events) can't fire.
- **Cause:** a runaway in the model's output (or NVIDIA's serving of it), not in the request. The schema agent's request has the same settings as the main chat's: thinking on, no output cap, no tool choice, no JSON schema. Only its content differs: its system prompt, skills, tools and task. Per SPEC 1 and DEVELOPMENT "Reference models", this is recorded, not worked around.
- **Added:** a time limit on every model answer, in the provider layer, for every model: `llm.answer_max_minutes`, default 20. An answer still streaming that long after its first event is cut with a `transport` error that isn't retried. Each caller handles it: the turn, the schema agent, pipeline LLM steps and memory refresh.
- **Fixed on the way:** a stalled or cut stream's error wrapped the watchdog's own cancel. So a turn that gave up after stalls ended quietly, as if the user had stopped it, with no notice.
- **Rerun:** the limit works live. Each schema-agent request that reached it was cut, and the main agent got a clear error; the others were still streaming when the run's own limit came. But qwen4 still never finished a schema change: 0 of 16 schema-agent requests today (2 for the diagnosis, 14 in the reruns), and 0 of 4 on 12-20. **Recommendation: don't make qwen4 the `openai_compatible` reference model.**

## Part 1: what the schema agent's stream holds

A temporary hook in the Chat Completions backend logged each chunk's kind, size and timing, and the head and tail of each buffer (not committed; removed before the commit). Two runs of `missing-features` F2_table:

| | Run 1 (8-minute run limit) | Run 2 (3-minute run limit) |
|---|---|---|
| Streamed for | 472 s, until the runner cancelled it | 138 s, until the runner cancelled it |
| Chunks | 4,649 | 608 |
| Thinking | 188 bytes, in the first second | 183 bytes |
| Text | 0 | 131 bytes |
| Tool-call arguments | 27,309 bytes, 1.8–4.6 KB a minute | 15,112 bytes in 25 calls (indices 0–24) |
| Longest gap between chunks | 5.2 s | 14.0 s |
| `finish_reason`, usage | never came | never came |

- **Run 1:** the arguments begin with a complete, correct `apply_migration`: a plan, then `create_table btc_prices` with `date` as the primary key and four non-negative REAL columns. After it come pairs like `{"sql": "SELECT COUNT(*) AS n FROM btc_prices"}{"name": "btc_prices"}`, repeated to the end: `query` and `describe_table` checks of a table that doesn't exist yet. (This run's log joined the call slots, so the names come from the arguments' shape.)
- **Run 2:** the log kept each call's index, ID and name. All 25 calls are `apply_migration`, each 591 to 695 bytes: the same migration, 25 times in 138 s.
- The main chat's requests in the same runs ended normally: one tool call and `finish_reason: tool_calls`, in 2–31 s.

**What the schema agent's request asks for that the chat's doesn't:** nothing, in the settings. Both are built with `Thinking: true`, `MaxTokens: 0`, no `ToolChoice` and no `Schema` (`internal/agent/subagent.go` `loop`, `internal/agent/context.go` `request`). On Chat Completions that means no `max_completion_tokens`, no `reasoning_effort`, no `tool_choice` and no `response_format`, for both. The differences are the system prompt (the schema agent's instructions with the `database-design` and `migrations` skills), its four tools (`apply_migration`, `query`, `describe_table`, `read_config`) and a first user message that is the task. The schema agent is told to apply a migration and then check it, and qwen4 writes those checks as more calls in the same answer, without end.

**Is an output cap the fix?** No, though neither request has one today.
- The arguments came at about 1,000 tokens a minute. A cap with room for a real migration and its thinking, say 8,000 tokens, would end this stream only after about 8 minutes.
- And it would end it as a `max_tokens` stop holding many complete calls. The subagent drops only a call cut off at the cap, so it would run the same `apply_migration` 20 times over, or a pile of checks. A hang would turn into a flood of calls.
- So no cap is proposed. A cap for cost on every interactive request could be its own decision; nothing here shows it's needed.

## Part 2: the time limit

**Rule:** one answer may stream for at most `llm.answer_max_minutes` (default 20) from its first event. When it is still streaming then, the Registry cancels it.

- **Same path as the stall timers:** `Registry.attempt`'s one watchdog timer now waits for the stall window or the answer's time left, whichever is shorter. Its cancel, and how it's stopped while the caller handles an event, are unchanged. So time spent by a slow caller never counts against the answer, as it never counted as a stall.
- **From the first event:** waiting for the first event stays the stall timers' job (2 minutes; 10 for Ollama, which queues). So a local Ollama's queue doesn't eat into the answer's time, and one default fits every kind. Worst case for one request: first-event window + answer limit.
- **Error:** kind `transport`, message "the answer was cut: it was still streaming after 20m0s", with `provider.ErrTooLong` as its cause. `Error.Retryable()` is false for it, and `provider.TooLong(err)` tells it apart. Every caller already handles `transport` and non-retryable errors, so no new kind was needed.
- **Default, 20 minutes:** that's 32,000 output tokens (Anthropic's default `max_tokens` here) at 27 tokens a second. The slowest answered request in the reports so far took 323 s (mistral-large-4 on NVIDIA, P3-13). Gemini and Anthropic answers with long thinking stream their thinking, and a long tool call sends heartbeats, so all of those are normal answers under the same limit. A slower local model can be given more time with the setting.
- **Setting:** `llm.answer_max_minutes` in config.yaml (1 to 1440, a day; a bad value gets the default and a problem line), and "Minutes per model answer" with the other limits on the Models page, which refuses a value outside that range. `Registry.Apply` takes a change for the next request.
- **Runner:** `jenab-scenarios run -answer-max-minutes N` sets it for the runs (0 keeps the default; at most 1440).

**What each caller does after a cut** (SPEC 3.8 "who retries what"):

| Caller | Before | Now |
|---|---|---|
| Chat turn | A runaway stream ran until the user pressed Stop. | The turn stops at once, without the 10-minute retrying, with "[the turn stopped: nvidia: the answer was cut: it was still streaming after 20m0s. Use Retry to try again, or pick another model.]" Nothing of the cut answer is stored. Retry continues the turn. |
| Schema agent and other subagents | The same, inside the parent's tool call. | Not tried again (its own up to 3 tries within 2 minutes don't apply). The call fails with "the schema agent stopped on an error from nvidia (its answer ran past the time limit): the answer was cut: …", which the main agent reads and decides on. |
| Pipeline LLM step | Until the step's own timeout. | The step fails at once as permanent, whatever its `retry`, with "the model call failed: …". A step timeout shorter than the limit still comes first. |
| Memory refresh | Until the job was stopped. | Fails at once with its chip: "Memory refresh failed, nothing was changed: …". `refreshTries` is not spent on it. |

**Not retried in a loop:** no code path retries the cut request. The only repeat left is the main agent's own choice to call `request_schema_change` again, and it did that every time the run left it time (below). That is bounded by the turn's request cap, but at the default each repeat costs up to 20 more minutes. One option, not done here: the subagent's error could add "the same request would most likely run as long again". That's text the model reads, so by SPEC 1 it would need checking on the reference models first, and that needs Gemini or Anthropic calls I wasn't cleared for.

**Pre-existing bug fixed:** the stall error wrapped the backend's error, which wraps the watchdog's `context.Canceled`. After a turn gave up on repeated stalls, `finish` saw `context.Canceled` and took it for the user's Stop: the turn ended with no notice. Both errors now carry their own cause instead (`errStalled`, `ErrTooLong`). `TestTurnGivesUpAfterStalls` failed before the fix.

### Tests

All on the fake provider with `testing/synctest`'s fake clock; nothing reaches a network.

- `internal/provider/answer_limit_test.go`:
  - `TestAnswerTimeLimit`: endless text deltas, thinking deltas, or tool-call heartbeats, 45 s apart: cut exactly 20 minutes after the first event. Checks the kind, `TooLong`, not `Retryable`, and the provider's `LastProblem`.
  - `TestAnswerTimeLimitSetting`: `answer_max_minutes: 5` through `Apply`: cut at 5 minutes.
  - `TestLongAnswerUnderTheLimit`: a 19m10s answer completes.
  - `TestFirstEventWaitIsNotAnswerTime`: an Ollama answer whose first event takes 9 minutes, then 19m40s of answer, completes.
  - `TestSlowCallerUsesNoAnswerTime`: a caller that takes 20 minutes per event, with events 1 s apart, doesn't cut the answer.
  - `TestStallNearTheLimit`: an event that arrives after the stall timer fired doesn't turn the stall into a cut.
  - `TestAnswerMaxHuge`: 1441, 200,000,000 and the largest int are held to 1440 minutes.
  - `TestAnswerMaxDefault`: config's default equals `provider.MaxAnswer`.
- `internal/agent/answer_limit_test.go`, through the real Registry:
  - `TestTurnAnswerTooLong`: one request, no retry wait, the notice, nothing stored of the cut answer.
  - `TestSchemaAgentAnswerTooLong`: the call fails with the error above, after one schema-agent request.
  - `TestRefreshAnswerTooLong`: one request, the failure chip.
  - `TestTurnGivesUpAfterStalls`: the bug above.
- `internal/pipeline/llmstep`: `TestRunProviderErrors/answer_too_long`: one attempt despite `retry: {max: 3}`.
- `internal/config`: `TestLoadBadValues` covers `answer_max_minutes: 0`; `TestLoadAnswerMaxMinutes` covers both ends of the range.
- `internal/native/kit`: `TestReadNumber` and `TestNumberInputMax` for a number field with a maximum; `internal/native/settings/logic` checks that the page's maximum is config's.
- `cmd/jenab-scenarios`: `TestAnswerMax` for the flag.
- `internal/provider/fake`: `Reply.First`, a separate wait for the first event.

Checks run: `go test -p 2 -short ./...`, `go build ./...`, `go vet ./...`, `go vet -tags bench ./cmd/...`, `GOOS=linux go vet` on the touched packages, gofmt. All pass.

### Review round 1 (on 48e92e7)

Three Low findings, all fixed. No provider calls; the reruns below were made before these fixes, which don't change how a runaway answer is cut.

- **L1, a stall reported as a cut:** when the stall timer fired just as an event arrived, the code after the event still set up the next wait, so near the limit the error became `ErrTooLong` and wasn't retried. Now a watchdog that has fired is never set up again, and its reason stays. The check is `timer.Stop()` returning false, not the `fired` flag: it also covers the moment when the timer has gone off but its function hasn't run yet.
  - `TestStallNearTheLimit` failed before the fix ("the answer was cut: it was still streaming after 2m0s"). Its backend delivers an event 1 s after the stall timer fired, whatever the cancel, so the order is fixed.
  - Not tested: that narrower moment before the function has run. The fake clock can't hold a timer's function back, so only the `Stop` rule covers it.
- **L2, a huge setting:** `llm.answer_max_minutes` now has a maximum, 1440 (`config.MaxAnswerMinutes`). config.yaml gives the default and a problem line above it, as below 1; `maxAnswer` clamps; the Models page refuses it and marks the field "From 1 to 1440" (number fields can now have a maximum; the other limits have none); the runner's flag refuses it. `TestAnswerMaxHuge` failed before the clamp.
- **L3, a test that couldn't fail:** `TestSlowCallerUsesNoAnswerTime`'s events now come 1 s apart. With `resumed = time.Now()` moved above the yield it fails ("the answer was cut: it was still streaming after 20m0s"); the line is back where it was.

Checks for this round: `go test -p 2 -short` on the touched packages and those that use the limit (`internal/provider/...`, `internal/config`, `internal/native/kit`, `internal/native/settings/...`, `internal/agent`, `internal/pipeline/llmstep`, `cmd/jenab-scenarios`), `go build ./...`, `go vet ./...`, `go vet -tags bench ./cmd/...`, `GOOS=linux go vet` on the touched packages, gofmt. All pass. The full suite wasn't run on this commit: Main-Session runs it.

## Part 3: reruns on qwen4

**Setup:** `jenab-scenarios run -env <main checkout>/.env -model nvidia/qwen/qwen4-35b-a3b -timeout 8m -answer-max-minutes 3 <set>`, built from this branch (the code of 95f8fe0). `scenarios/models.yaml` (git-ignored, not committed) holds only the NVIDIA provider, with qwen4 at a 131,072-token context, as in QWEN4-SUITE. Keep-awake was requested for the session.

- **Why `-answer-max-minutes 3`:** under an 8-minute run limit, the 20-minute default can't fire, so a hang would just "break" at 8 minutes as before and show nothing new. At 3 minutes, a runaway answer is cut inside the run, and the run shows what the main agent does after it.

| Set | Reps | Passed | Broke | Schema-agent requests | Completed | Cut by the 3-minute limit | Ended by the run limit |
|---|---|---|---|---|---|---|---|
| missing-features | 1 | 2/6 | 3 (F2, F3, F4) | 4 | 0 | 2 | 2 |
| project-card | 1 | 0/2 | 2 | 4 | 0 | 2 | 2 |
| project-card | 3 | 0/6 | 6 | 6 | 0 | 3 | 3 |

- **Every schema-agent request ran away again:** 14 of 14, none ended. A request "ended by the run limit" was still streaming when the run's 8 minutes ran out, before its own 3 minutes did.
- **After a cut, the main agent read the error and tried again.** Each cut reached the main agent as "the schema agent stopped on an error from nvidia (its answer ran past the time limit): the answer was cut: it was still streaming after 3m0s". It answered with "The schema agent timed out. Retrying" or the like (F3: "a transient error — retrying it now") and called `request_schema_change` again. In C1 r1 of reps 3 it first ran the `query` part of the task. Where the run left it time (5 of 7 cuts), it always called again, and that request ran away too.
- **F4_view broke on the provider:** one main-chat request got no first event in 2 minutes (a stall, retried by the turn), and the retry was still waiting at the run limit. F4 made no schema-agent request.
- **C2_buys_insert r1 of reps 3 broke on the PC, not the app:** its one request lasted 34 minutes, while the PC was in Modern Standby (below).
- **F1_greeting failed** (`answer_lacks`, the chat answer; it passed on 12-20). F5 and F6 passed.
- On 12-20 (QWEN4-SUITE), the same sets gave missing-features 3/6 (2 broke) and project-card reps 1 0/2 (2 broke). Reps 3 wasn't run then.

**Modern Standby during the runs.** The PC entered Modern Standby (Kernel-Power 506, reason "AC/DC Display Burst Suppressed") from 11:55:43 to 12:57:28 UTC and from 13:00:16 to 13:33:32 UTC, although keep-awake was held. The first window covers missing-features from F2's second schema request on, all of project-card reps 1 and the first three runs of reps 3 (C1 r1 to r3). The second is C2 r1's 34 minutes; right after it, the next request failed its DNS lookup once and was retried.
- The runaway doesn't depend on it: both diagnosis runs (11:35 and 11:45 UTC), F2's first schema request (11:49 to 11:53 UTC) and the 4 requests on 12-20 ran away with the PC awake.
- The times do: requests during standby took 55–120 s. Awake, NVIDIA was slow today too: 17–24 s before 11:55, and 97–114 s per answered main-chat request after 13:34, with one more 2-minute stall. On 12-20 the median was 3.3 s. No cached tokens were reported today (0 %, against 56 % and 27 % on these sets on 12-20). So run times and breaks aren't comparable with QWEN4-SUITE.
- A rerun with the PC kept awake would give cleaner times, but it wouldn't change the schema-agent result.

**Requests sent:** 54 in all: 6 for the diagnosis, 19 for missing-features, 8 for project-card reps 1 and 21 for reps 3. No 402 or 429 came back. NVIDIA_API_KEY was the only key used, and only the scenarios' synthetic prompts were sent.

## Recommendation

**Don't make qwen4 the `openai_compatible` reference model.** Keep it as a candidate for chat-only work, and look at another NVIDIA model for the reference.

- Across 12-20 and today, qwen4 completed **0 of 20 schema-agent requests**. It reliably writes parallel tool calls that never end, so `request_schema_change` can't succeed on it. That's a core path, and the sets that make tables (`schema-design`, `schema-widen`, `phase2-acceptance`, `project-card`) can't be tested with it.
- The app now handles the failure: at most 20 minutes (or the setting), then a clear error. It doesn't make the model work.
- Its main-chat quality (QWEN4-SUITE: 49 of 56 runs) still stands. But a reference model has to reach every path.
- NVIDIA's free catalog has new models not yet probed with tools (`moonshotai/kimi-k3.1-pro`, `thinkingmachines/inkling-2-mini`, `inkling-2-small`; MODELS.md). A probe of one or two of them on `missing-features` and `project-card` would be the next step.

## For the docs (Main-Session)

- **SPEC 3.8 "Timeouts":** "There is no limit on the whole answer, so long answers are fine" no longer holds. Proposed: "An answer may stream for at most `llm.answer_max_minutes` (default 20) from its first event; one still streaming then is cut with a `transport` error that no caller tries again (TASK-089). The time the caller spends on events doesn't count, as for the stall timeouts."
- **SPEC 3.8 errors table:** `transport` "Wait, then retry", except an answer cut at its time limit: no retry.
- **SPEC 7.6 or 8.3 settings list,** and the config defaults: `llm.answer_max_minutes`, 20, from 1 to 1440.
- **DEVELOPMENT "Reference models"** and **MODELS.md** (NVIDIA row): qwen4's schema-agent runaway is confirmed and described: endless parallel tool calls.
- **scenarios/README:** `-answer-max-minutes`. Use it below `-timeout` when a model may run away, so the run shows the agent's handling instead of breaking.
- Known: the runner's `-usage-log` wraps each backend below the Registry, so a cut or stalled request shows there as "transport: context canceled", not with the Registry's reason. That predates this task.

## Files

- Code: commit 95f8fe0 on this branch, and the review round's commit after 48e92e7.
- Reports and transcripts (git-ignored): `scenarios/missing-features/results/20261221-114848*`, `scenarios/project-card/results/20261221-121711*` and `scenarios/project-card/results/20261221-123523*` in this worktree. The diagnosis runs' reports and stream logs are outside the repository.
