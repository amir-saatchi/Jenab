# P3-13 — Phase 3 acceptance
**Type:** Task
**Status:** Done
**Gate:** 3 (Phase 3)
**Needs:** P3-01 to P3-12, P3-14
**Requirements:** R-40 to R-49, R-53, R-72, R-110 to R-114

## Goal
Check Phase 3's "done when" in the built app (PROPOSAL 9): the Bitcoin page opens without any LLM involvement, and a page with six blocks paints in under 1.5 s.

## Scope
- **Scenario, as P2-14 did for Phase 2,** on the reference models, starting from the Phase 2 Bitcoin project (tables and some days of data):
  1. The user asks for a page with the price, a chart, today's price and the news. The agent saves the views and the page (some failed saves fixed in the repair loop) and opens it.
  2. The user adds a keyword with the form and deletes one with a row action.
  3. The app restarts. The page opens from the Pages tab with its filter value, with no provider call and no network request.
  4. *Undo turn* on the turn that saved the page reverts it.
  5. A migration renames a column a view uses; the view keeps working.
- **"Refresh now"** (`run_pipeline`) waits for Phase 4, so the page leaves it out; P4's acceptance adds it.
- **Numbers:** P3-12's six-block page.
- **Built app:** the same steps by hand in the native build on a scratch data folder, with screenshots of the page, the form, a row action's undo and the narrow layout, kept outside the repo.

## Done when
- The scenario passes on the reference models with 3 reps, and the manual run in the built app is recorded.

## Result
Done on 2026-12-04. Report: [P3-13-report](reports/P3-13-report.md).

- **Phase 3's "done when" holds:** the Bitcoin page opens without any LLM involvement, and the six-block page paints far below 1.5 s.
- **Scenario:** `scenarios/phase3-acceptance`, `P3_bitcoin_page`, 11 messages and 2 model turns on a Phase 2-style Bitcoin project.
  - Turn 1 builds the page and opens it: 6 views and the page. A refused save was fixed in 3 of Gemini's and Haiku's 6 runs, and in every mistral-large-4 run that finished turn 1.
  - The user then opens it from the Pages tab with From a week back, adds a keyword with the form, and deletes one with its row action.
  - After a restart the chat brings the page back with its filter value, with 0 provider requests. The offline test also sees no request through the default transport and no lookup through the default resolver; the built-app run's TCP watch is the evidence that the app made no connection.
  - The filter narrows the price table to 1–12 of its 14 days.
  - *Undo turn* takes away the 6 views and the page, and *Redo turn* brings them back.
  - Turn 2 renames `btc_prices.price` to `close_usd`, and the schema agent updates the three views in the same migration.
  - New runner steps act as the user does, through the app's services: `page`, `form`, `row_action` and `redo`, with a `step_shows` assert. They use the shell's own `ui_state` type (`internal/uistate`), wait for the app to be idle, and count model lists as requests. `TestPhase3Acceptance` plays the set offline.
- **Live runs, 3 reps each, the same settings for every model:**

  | Model | Passed | Requests a run | Time a run | Cost |
  |---|---|---|---|---|
  | gemini-3.5-flash-lite | 3/3 | 16–25 | 71 s | free |
  | claude-haiku-5-5 | 3/3 | 9–11 | 34 s | $0.0217 (both rounds: $0.0434) |
  | mistral-large-4 (NVIDIA) | 1/3, in both of 2 rounds | 10–14 | 9 min 44 s and 9 min 59 s | free |

  mistral-large-4's other runs broke on the runner's 10-minute run limit, because NVIDIA's free endpoint was slow (requests up to 323 s), not on the model. The user accepted that result (2026-12-04), keeping one limit for every model.
- **Numbers:** P3-12's six-block page took 136–254 ms cold and 49–81 ms warm. Rerun on the shell surface: 148–215 ms cold, 64–95 ms warm, and filter changes 54–74 ms.
- **Built app:** the same steps ran by hand on a scratch home with Gemini, with screenshots kept outside the repo. After the restart the page came back with its filter. The app opened no connection but the bench's loopback through the restart, *Undo turn* and *Redo turn*.
- **Bench build:** every route of the loopback port needs the run's token (`JENAB_BENCH_TOKEN`, header `X-Jenab-Bench-Token`), and `jenab-bench -home` takes only a scratch folder it made and marked, never one in the user's own folders.
- **Review:** five Medium points (the `-home` guard accepted the real data folder; the no-network and no-request checks claimed more than they saw; no assert that the filter narrows a block; the restart check read back its own layout) and six Low ones are fixed.
- **Left for later:**
  - The page-speed bench's scroll misses the table at 125 % display scaling; it should aim at the table block.
  - After *Undo turn*, the `open_page` chip still offers *Open* for a page that is gone.
  - Two runs that start in the same second write the same report name.
  - Models often put `format_options` under a stat's `change`; accepting it there, or one line in `config-guide`, would save a retry.
