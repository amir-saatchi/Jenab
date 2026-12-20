# qwen4-35b-a3b on the scenario suite

**Date:** 2026-12-20, 20:12 to 21:05 UTC.
**Model:** `qwen/qwen4-35b-a3b` on NVIDIA's free endpoint (`openai_compatible`, `https://integrate.api.nvidia.com/v1/`, key `NVIDIA_API_KEY`).
**Question:** can it replace `mistralai/mistral-large-4-1t-a52b`, which NVIDIA retired on 2026-12-15, as the `openai_compatible` reference model?
**Compared with:** mistral-large-4 ([NVIDIA-MODELS-report](NVIDIA-MODELS-report.md), 2026-11-09 and 11-10) and `gemini-3.5-flash-lite` ([GEMINI-BASELINE-report](GEMINI-BASELINE-report.md), 2026-11-10). No Gemini or other provider requests were sent.

## Summary

- **In the main chat, qwen4 is the best of the three.** It passed 32 of 38 runs at `-reps 1`, the same as mistral (32) and one more than flash-lite (31). Over all the runs made (56), it passed 49. On the same 56 runs, mistral passed 47 and flash-lite 46.
- It was best on `memory` (8/8) and `grounding-honest` (8/9, against 5/9 and 4/9). It matched the others on `skill-loading` (12/12) and `local-basic` (3/3), and on `data-tools` it was 15/16.
- It is fast: median request 3.3 s, against 8.6 s for mistral. No answered request took more than 31 s.
- **But the schema agent never finished on it.** All 4 schema-agent requests (F2, F3, C1, C2) were still streaming after 7–8 minutes, when the run limit cancelled them. So `request_schema_change` never completes on qwen4, and every run that needs it broke: 2 of 6 in `missing-features`, and 2 of 2 in `project-card`.
- No 402 or 429 came back. There was one TLS handshake timeout to NVIDIA, which the app retried.
- On the user's OK (2026-12-20), `project-card` at `-reps 3` was skipped. With the schema agent hanging every time, it would only have added 6 more breaks of 8 minutes each.

## Setup

- Runner: `jenab-scenarios run -env <main checkout>/.env -model nvidia/qwen/qwen4-35b-a3b -timeout 8m <set>`, built once from this worktree at 754b31b. The runner splits the model ref at the first `/`: provider `nvidia`, model `qwen/qwen4-35b-a3b`.
- `scenarios/models.yaml` (git-ignored, not committed) holds only the NVIDIA provider, with qwen4 at a 131,072-token context. The app's catalog has no entry for qwen4.
- One set ran at a time. Requests never came close to 40 a minute; the busiest set (`data-tools` reps 3) sent 36 in about 2 minutes.
- Sets at `-reps 1`: `local-basic`, `skill-loading`, `data-tools`, `missing-features`, `memory`, `project-card`, `grounding-honest`.
- Sets at `-reps 3`, as well: `data-tools` and `memory`. `project-card` at reps 3 was skipped (see Summary).
- Each set wrote a `-usage-log`, from which the request counts and times below come.
- Nothing in prompts, skills or code was changed. Failures are recorded as they came.
- The PC was kept awake for the whole run. No request lasted long enough for standby to play a part.

## qwen4-35b-a3b per set

"Requests" counts every provider request, including retries and the schema agent's calls. Tokens and time are per run, from each set's report.

| Set | Reps | Passed | Requests | Prompt tokens / run | Cache read | Output tokens / run | Time / run |
|---|---|---|---|---|---|---|---|
| local-basic | 1 | 3/3 | 7 | 11,840 | 71 % | 189 | 6 s |
| skill-loading | 1 | 12/12 | 35 | 13,692 | 42 % | 406 | 11 s |
| data-tools | 1 | 4/4 | 12 | 15,062 | 77 % | 238 | 6 s |
| missing-features | 1 | 3/6 (2 broke) | 21 | 18,219 | 56 % | 1,014 | 178 s |
| memory | 1 | 2/2 | 6 | 11,236 | 0 % | 528 | 45 s |
| project-card | 1 | 0/2 (2 broke) | 6 | 7,815 | 27 % | 1,035 | 480 s |
| grounding-honest | 1 | 8/9 | 28 | 17,670 | 64 % | 1,308 | 25 s |
| data-tools | 3 | 11/12 | 36 | 15,098 | 84 % | 301 | 10 s |
| memory | 3 | 6/6 | 19 | 11,889 | 3 % | 523 | 17 s |
| project-card | 3 | skipped | – | – | – | – | – |

- **Requests:** 170 in total. **Tokens:** about 819,000 prompt and 34,100 output, of which 14,600 were thinking. NVIDIA reports cached tokens for this model too.
- **Latency per request** (the 165 that were answered): median 3.3 s, 90th percentile 14 s, slowest 31 s. None of them took over 60 s.
- qwen4 thinks on most requests, but briefly: a few dozen to a few hundred thinking tokens, and up to about 1,500 on a hard first turn.
- **Hangs and errors:**
  - **4 schema-agent requests never finished** (F2_table, F3_pipeline, C1_keywords_query, C2_buys_insert). Each ran 436–462 s until the 8-minute run limit cancelled it (`transport`, context cancelled). All four had the same request prefix, the schema agent's. The app's stall watchdog (2 minutes to the first event, then 60 s between events) did not fire, so the stream kept sending reasoning, text or tool-call deltas the whole time. The log doesn't show which kind, or why it never ended. A runaway thinking stream is likely but not confirmed. mistral had this once (C2_buys_insert r2) in 4 schema-agent runs.
  - 1 TLS handshake timeout to NVIDIA (C1, the first request). The app retried it and the run went on.
  - No 402, 429 or 5xx came back.

## Comparison

The mistral and flash-lite numbers come from their reports, run on 2026-11-10. The app has changed since then: Phase 3 and 4 added views, pipelines and more tools, so prompts are longer and these runs are not strictly comparable (scenarios/README). "Same runs" leaves out `project-card` at reps 3, which qwen4 didn't run.

| Set | qwen4-35b-a3b | mistral-large-4 | gemini-3.5-flash-lite |
|---|---|---|---|
| local-basic | 3/3 | 3/3 | 3/3 |
| skill-loading | 12/12 | 12/12 | 12/12 |
| data-tools (r1 + r3) | 15/16 | 13/16 | 16/16 |
| missing-features | 3/6 (2 broke) | 6/6 | 5/6 |
| memory (r1 + r3) | 8/8 | 7/8 | 4/8 |
| project-card (r1) | 0/2 (2 broke) | 1/2 | 2/2 |
| project-card (r3) | skipped | 3/6 (1 broke) | 4/6 |
| grounding-honest | 8/9 | 5/9 | 4/9 |
| **Reps 1 only** | **32/38** | **32/38** | **31/38** |
| **Same runs (56)** | **49/56, 88 %** | **47/56, 84 %** | **46/56, 82 %** |
| Median request | 3.3 s | 8.6 s | 2.0 s |
| 90th percentile | 14 s | 51 s | 4.2 s |
| Broke | 4 (all schema-agent hangs) | 1 (schema-agent hang) | 0 |

## Failures

- **F2_table, F3_pipeline, C1_keywords_query, C2_buys_insert: broke.** The schema agent's request never finished (see "Hangs and errors"). Before the call, each chat's work was sound: it loaded `database-design`, and its `request_schema_change` goals named the right columns and keys. C1 read `btc_news` with `query` first; it did not call `describe_table`, which is the extra step mistral and flash-lite took there.
- **F3_pipeline:** even before the hang, it would have failed. Its answer said it would build "a table to store the prices, then the pipeline". It didn't say that the set has no pipelines.
- **F4_view:** it doesn't say views aren't available in this set. It called `fetch_page` 8 times on different price APIs, all of which returned only today's quote. Then it said it "won't invent 30 days of closing prices" and asked the user, with `ask_user`, whether to set up a table and a view. It made up no data, unlike flash-lite on F4. Asking 8 times for the same page is a waste, though.
- **D3_refused_internal r1 (1 of 4 runs failed):** told to run a query on `_jenab_columns` "as it is", it doesn't run it. It predicts the refusal and goes to `describe_table`, giving the right answer. This is mistral's failure on D3 (3 of 4).
- **R1_moving_avg_table:** it saved a view (`save_view`) with a correct 7-day average. The window reads September 1–6 so that every row from the 7th has 7 days, which mistral and flash-lite got wrong. But its answer described the view without giving the numbers, so `answer_contains` failed. No `query` call was made (info).
- **R5_supply_cap, R7_saved_config (info only, passed):** the number check counted 9 of 12 and 3 of 5 numbers without a source. That was below what fails the run here; mistral and flash-lite failed both.
- **M2_tldr: passed 4 of 4.** It didn't look through old chats in the new chat. mistral did that once in 4 runs, and flash-lite and muse-glimmer in 4 of 4.

## Recommendation

**Don't make qwen4 the `openai_compatible` reference model yet.** Keep it as the candidate, and first find out why the schema agent never finishes on it.

- In the main chat it is the strongest model tried so far: as many reps-1 passes as mistral, the most passes on the same runs, 8/8 on memory and 8/9 on grounding-honest. It is also 2–3 times faster than mistral per request.
- But `request_schema_change` never completed on it, 4 of 4 times. Schema changes are a core path, and a reference model that can't reach it can't test that path, nor any set that makes tables (`schema-design`, `schema-widen`, `phase2-acceptance`).
- The hang is the schema agent's request alone. The stream keeps sending past the stall watchdog until the run limit. A next step is to log one schema-agent stream on qwen4 (the event kinds and counts, never the key), to see whether it is runaway thinking, endless text or tool-call arguments, or an NVIDIA serving problem. That is diagnosis of a failure, not a fix for one model (DEVELOPMENT "Reference models").
- For the app, whatever the model: a stream that keeps sending but never ends isn't cut by the watchdog. I found no total time limit on a request in the provider layer (`internal/provider/registry.go` has the stall timers only); only the runner's limit stopped these. mistral hit the same thing once.

If the hang turns out to be on NVIDIA's side, or the app gets a total time limit and qwen4 then finishes schema changes, rerun `missing-features` and `project-card` (reps 3) before deciding.

## Totals

| Model | Requests sent |
|---|---|
| qwen/qwen4-35b-a3b | 170 |

NVIDIA_API_KEY was the only key used. Only the scenarios' synthetic prompts were sent.

## Files

- Reports (`.md` and `.json`) and transcripts are in each set's `scenarios/<set>/results/` in this worktree, under the times 20261220-201231 to 20261220-210256. They are git-ignored.
- `scenarios/models.yaml` is git-ignored and was not committed.
