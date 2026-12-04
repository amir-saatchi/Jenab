# P3-13 report: Phase 3 acceptance

Branch `claude/mystifying-bartik-1e6e6c`, 2026-12-02.

## What was built

- **The set `scenarios/phase3-acceptance`**, one scenario, `P3_bitcoin_page`, on a Phase 2-style Bitcoin project:
  - `data.sql` has `btc_prices` with 14 days, `btc_news` with 5 items and a reason each, and `watch_keywords` with ETF, mining and regulation. Its dates are relative (`date('now','-N days')`), so the "From" filter always has data.
  - There are 11 messages and 2 model turns:
    1. The user asks for the page: the price, a chart, today's price, the news, the keywords with a Delete button, a form to add one, and a "From" filter. The agent saves the views and the page, fixing what the validator refuses, and calls `open_page`.
    2. The page opens from the Pages tab, with From set a week back.
    3. A keyword is added with the page's form.
    4. One is deleted with its row action.
    5. After a restart, the page opens from the chat's layout with its filter value.
    6. *Undo turn* 1, then 7. the page is gone.
    8. *Redo turn* 1, then 9. it opens again.
    10. Turn 2 renames `btc_prices.price` to `close_usd`.
    11. The page still opens, with every block filled.
  - `run_pipeline` is left out, as the ticket says.
  - The asserts cover each of the ticket's steps, with tests named `built`, `opened`, `form`, `row_action`, `restart`, `undo`, `migration` and `still_works`. "No provider call" is asserted on every page step as `provider requests: 0`.
- **New runner steps** (`internal/scenario/steps.go`) run what the user does through the app's own services (`app.NewServices`), as the screens call them, with no model:
  - `page: {id, filters}` opens the chat's docked page, or else the newest page in the Pages tab. With `id` (a regex) it opens the page that matches; one other than the docked page opens from the Pages tab, and a page the tab doesn't list fails the step. It sets filters by their param or their label, case-insensitively. A date may be relative (`today-7d`). The step saves the chat's layout and tells the agent, as the screen does (`ChatService.SaveLayout`, `PageOpened`), with the shell's own `ui_state` type (`internal/uistate`). It records the Pages tab, each block's content, failed blocks, whether a turn ran, and the provider requests made during the step, model lists included. Every step first waits until the app has no work left.
  - `form: {table, values}` finds the page's insert form into that table (`FormService.Open`) and saves it (`Submit`). A field the form lacks fails the step, naming the form's fields.
  - `row_action: {action, row}` runs a row action on the first row whose cells match, by the columns the table shows (`FormService.RowAction`). A column the table doesn't show fails the step, naming its columns. If the action asks to confirm, it answers yes, as the dialog does.
  - `redo: N` runs *Redo turn* on turn N, the pair of P2-14's `undo: N`.
  - `restart: true` may go with a page step. Undo and redo are steps too.
  - A new assert, `step_shows {step, match}`, matches a step's record.
  - The transcript has a "Steps" section. The steps are documented in `scenarios/README.md`, like P2-14's `undo:`.
- **The offline test** `TestPhase3Acceptance` runs the set on `provider/fake` from `_offline.yaml`.
  - The scripted model builds 6 views and the page. One save is refused (no `default_sort` on the price table) and then fixed.
  - It checks every assert, 2 turns, 10 model requests, and the undo and redo summaries ("6 views, 1 page").
  - It checks that turn 2's request tells the agent the user opened the page with its filter, and that turn 1 was undone and redone.
  - It replaces `http.DefaultTransport` and `net.DefaultResolver` with counters and asserts no request through the default transport and no name lookup through the default resolver. That is all it shows of the network: the run's provider is the in-process fake and the runner builds no web client, but a client with its own transport dialing an IP address wouldn't be seen. The built-app run's TCP watch is the evidence for the app.
  - Also added: `TestStepsWithoutAPage`, `TestStepLoadErrors` (19 bad sets), `TestFilterValueAndRelativeDay` and `TestPageFilter`.
- **For the built-app run** (bench build only, `-tags bench`):
  - `cmd/desktop/bench_input.go` adds `POST /click?x&y` and `POST /type?text=`. They post mouse and character messages to the app's own surface window only, with x and y in DIP.
  - `jenab-bench` gains `-hold-sql <file>`, which seeds the held project from a set's `data.sql`, and `-home <dir>`, which starts the app again on an earlier `-hold -keep` folder, as after a quit. `-home` takes only a folder the bench made and marked (`.jenab-bench`), never the user's own folders, and the two flags exclude each other.
  - Every bench route needs the run's token (review point 11).

Commits:
- `79c55a0` adds the set, the steps and the test.
- `77c1aa9` adds filters named by label, `TestPageFilter` and the bench routes.
- `fd24c8c` and `f18f652` add this report and mistral-large-4's second round.
- The review commit fixes Main-Session's 12 points (see *Review fixes*).

## Checks

With `GOPROXY=off GOMEMLIMIT=1500MiB`:

- `go build ./...`: ok.
- `go vet ./...`: ok. `go vet -tags bench ./cmd/desktop ./cmd/jenab-bench`: ok.
- `go test -p 2 -short ./...`: 49 packages ok, none failed (rerun after the review fixes on 2026-12-04).
  - `go test -tags bench -p 2 -short ./cmd/desktop ./cmd/jenab-bench`: ok.
  - `TestPhase3Acceptance` takes about 1 s.
- gofmt: clean on the 16 Go files the review round changes or adds. They were checked as LF, since the worktree is CRLF.
- `go run ./cmd/jenab-scenarios check scenarios`: 39 sets ok, among them `phase3-acceptance: 1 scenarios, 1 run now`.

## Live runs

The same set, prompts and settings for every model, 3 reps each, from `scenarios/models.yaml`:

| Model | Passed | Requests a run | Time a run | Prompt tokens a run (cached) | Output a run | Cost |
|---|---|---|---|---|---|---|
| gemini-3.5-flash-lite (free) | **3/3** | 22, 16, 25 (63 in all) | 71 s (46–94) | 166,545 (65 %) | 5,386 (thinking 5,159) | $0 |
| claude-haiku-5-5 (paid) | **3/3** | 10, 9, 11 (30 in all) | 34 s (31–38) | 101,881 (72 %) | 4,208 | $0.0217 |
| mistral-large-4 (NVIDIA, free), round 1 | **1/3**, 2 broke on the provider | 2, 2, 14 (18 in all) | r3: 9 min 44 s; r1 and r2 hit the 10-minute run limit | r3: 104,613 (72 % over all runs) | r3: 4,188 | $0 |
| mistral-large-4 (NVIDIA, free), round 2 | **1/3**, 2 broke on the provider | 12, 11, 10 (33 in all) | r2: 9 min 59 s; r1 and r3 hit the 10-minute run limit | r2: 88,499 (71 %) | r2: 5,355 | $0 |

Requests count every call to the provider: the main agent, the schema agent and the chat title. They come from the runner's `-usage-log`.

mistral-large-4's round 2 was a rerun at 18:40–19:10 UTC with the runner built from this branch's last commit. Every request answered this time, but turn 1's long ones took 49–323 s each, so every run came close to the 10-minute limit:
- r1 finished turn 1, every page step, *Undo turn*, *Redo turn* and the migration, then was cut off waiting for turn 2's closing reply. The final page step didn't run.
- r2 passed every check, 0.9 s under the limit.
- r3 finished every page step, *Undo turn* and *Redo turn*. It was cut off in the schema agent's second request, so the column wasn't renamed.

The first round of Gemini and Haiku failed 0/3 on a runner bug, not on the models:
- Every model named the filter's param `from`, with the label "From". The step set `from_date`, the name the scripted model used, so the filter wasn't set and two `step_shows` failed.
- Every other check passed in that round: Gemini's 30 database queries, 9 tool checks and `views_valid`, and the same for Haiku.
- A page step now names a filter as the user sees it, by its label (or its param), and the set says `From`. That round cost 54 Gemini requests and 31 Haiku requests ($0.0217).

**Haiku's cost**, from the usage logs, at $0.10 input / $0.01 cache read / $0.125 cache write / $0.50 output per million tokens:
- 61 requests over both rounds: 170 input, 511,353 cache read, 182,435 cache write and 30,923 output tokens.
- That is **$0.0434** in all, against the $0.50 cap. No prompt went over 17,100 tokens, far below the 100K tier.

Gemini used 117 requests of the daily quota in the two rounds, plus the 2 turns of the built-app run, which the app doesn't count. No reserve key was used.

## What the models did

- **Turn 1** (both models, every rep):
  - The model loaded `config-guide` first.
  - It saved 6 views: a stat of the latest close with its change, a line chart and a table of the prices, a news table with the reason, a keywords table with a Delete row action, and an insert form into `watch_keywords`.
  - It saved a page with the filter `from` (label "From", default `today-30d`), then called `open_page`.
  - Haiku took 7–9 requests and Gemini 13–20.
- **Refused saves:** 3 of Gemini's and Haiku's 6 runs had one: Gemini r1 and r3, and Haiku r3.
  - All three were the same error, `change.format_options: unknown field; did you mean format?`. The model put `format_options` under a stat's `change`, as it may under `value`.
  - Each was fixed in the next call. Nothing was left invalid.
- **Turn 2:**
  - Both models went through `request_schema_change`. The schema agent loaded `migrations`, read the three price views and sent them updated in the same `apply_migration` (`rename_column`). `views_valid` passed in every run.
  - Gemini's main agent also read the three configs before asking. Haiku's main agent re-read one after the change, in one run.
  - Gemini called `open_page` again after the migration in every run, and in the built app too. That re-docks the page with its default filter, so the user's "From" goes back to 30 days. Haiku didn't.
- **mistral-large-4** finished turn 1 in 4 of its 6 runs over both rounds (round 1 r3, and all 3 of round 2), and passed it each time:
  - It described the three tables first, then saved the 6 views in one batch of `save_view` calls, a page, and called `open_page`.
  - Every one of those runs had a refused `save_page`: a stray space before `description:` made YAML read it as part of the title, and the validator asked to quote a value with ": ". 3 of the 4 also had the `change.format_options` error. Each was fixed in the next call.
  - It named the filter `from` too. Where turn 2 finished (round 1 r3, round 2 r1 and r2), its schema agent updated the three price views in the same migration, and `views_valid` passed.
- **No model needed the network or a model call for the page steps.** Every page step recorded `provider requests: 0`.

## The numbers

P3-12's six-block page (10,000-point line chart, 500-row table, stat, bar chart, form and text, on the shell surface) is the number for "a page with six blocks paints in under 1.5 s".

From P3-12's report:
- 136–254 ms cold;
- 49–81 ms warm;
- filter changes 39–160 ms, most under 70 ms;
- 500-row table pages 22–43 ms in Go;
- 0 % of scroll frames over 16.7 ms in its quietest run.

Rerun today with `go run ./cmd/jenab-bench -page -surface shell`, the app built with `-tags bench`, twice:

| | Run 1 | Run 2 |
|---|---|---|
| Open, cold: filled / shown | 215 / 215 ms | 118 / 148 ms |
| Open, warm ×4: shown | 67–75 ms | 64–95 ms |
| Longest frame on a warm open | 9–13 ms | 7–12 ms |
| Line chart, 10,000 points, warm | 27–38 ms | 33–41 ms |
| 500-row table page: in Go / shown | 31–43 / 39–72 ms | 40–56 / 52–104 ms |
| Filter change ×6: filled / shown | 42–48 / 54–62 ms | 41–54 / 55–74 ms |
| Resize ×20: work p50 / p95 / max | 5.4 / 12.8 / 21.8 ms | 7.5 / 22.2 / 23.2 ms |
| Memory: the chat alone, page open, closed | 177 / 264 / 303 MB | |

- Every open is far below 1.5 s, in line with P3-12.
- **The scroll figure is not a measurement this time**: 6.7–7.0 fps with 1.3–1.5 s gaps, while the work per frame was at most 6.5–9.1 ms.
  - The display ran at 125 % (the window's DPI is 120).
  - The bench turns the wheel at the fixed point (640, 520) DIP, which landed just right of the table's edge. The wheel scrolled the page to its end, and the rest of the 150 notches drew nothing.
  - The screenshot of run 2 shows the page at its bottom. P3-12's scroll numbers stand. The fix is a follow-up.

## The built-app run

**Setup:**
- The native build was `go build -tags bench`, run with `jenab-bench -hold -keep -hold-sql scenarios/phase3-acceptance/data.sql -gemini gemini-3.5-flash-lite`.
- It ran on a scratch home in a temp folder, with LOCALAPPDATA, APPDATA, USERPROFILE, TEMP and TMP all pointing there.
- The Gemini key went from `.env` into the process environment and the app's memory keyring. It was never printed or written to the Windows credential store.
- I drove only the app's own window, through its bench port: `/send`, `/page/filter`, `/click`, `/type`, `/size`, `/shot` and `/quit`.
- There were no system dialogs. The two confirms are the app's own.
- The 15 screenshots are in a temp folder outside the repo and are not committed.

**What happened:**

1. **Build:** the scenario's prompt went to a new chat. Gemini built the page in 26 s (6 views, the page and `open_page`), and it docked beside the chat.
2. **Filter:** setting From to a week back re-ran the three blocks that use it: the chart and the price table with 8 rows each, and the news with 3. The stat and the keyword blocks were left alone.
3. **Form:** I clicked the Keyword field, typed "halving" and pressed Save. The keywords table refreshed to 4 rows, and the toast said "Added a row to watch_keywords." with Undo.
4. **Row action:** Delete on "mining" asked "Delete this row?"; Confirm deleted it, with the toast "Deleted 1 row from watch_keywords." and Undo.
   - My first click on that Undo came after the toast had closed (a few seconds), so I repeated it on "halving": Delete, Confirm, then Undo.
   - The row came back, the toast said "Undone.", and the database agreed. The table ended at ETF, halving, regulation.
5. **Narrow layout:** at 820 × 900 DIP the page took the whole width, the stat and the chart stacked, and the header had a "Chat" button for the chat.
6. **Restart:**
   - Before quitting, the chat's layout held the docked page with `from = 2026-11-25`.
   - After `/quit` and a start on the same folder (`-home`), Call 1 came back with the page docked, From still Nov 25, every block filled, and the message count unchanged at 16. No turn ran.
   - A watcher sampled the TCP connections of the app's whole process tree every 100 ms for the 2 minutes of restart, page, *Undo turn* and *Redo turn*. It saw only the bench port's loopback connection.
   - As a check that the watcher works, the same watcher during the migration turn caught the HTTPS connection to Google (port 443) 8 s after the send.
7. **Undo turn:** the turn's *Undo turn* asked "Undo turn 1? This reverts 6 views, 1 page."
   - After Undo turn, the page closed, the Pages tab said "No pages yet", the cards were marked "· undone", and a divider read "turn 1 was undone: 6 views, 1 page".
   - *Redo turn* ("This puts back 6 views, 1 page.") brought them back at revision 3.
8. **Migration:** "In btc_prices, rename the column price to close_usd." ran in 16 s.
   - It loaded `migrations`, then `request_schema_change`, showing the card "Schema changed: btc_prices · version 1".
   - The three price views went to revision 4, the column is `close_usd`, and the page opened with every block filled.

The keyword form, the row action and its Undo, the restart and Undo/Redo turn all behaved as in the scenario.

## Notes and follow-ups

- **The page-speed bench's scroll needs a DPI-proof aim.** At 125 % its wheel point misses the table, so `scroll` measures nothing. It could aim at the table block's rectangle, which the bench can ask the app for, instead of a fixed point. P3-12's numbers are unaffected, since they were measured with the wheel on the table.
- **NVIDIA latency.** NVIDIA's free endpoint was slow and hung tonight. Single requests took 60–210 s for 4–8K-token prompts, and three requests hung until they were cancelled (483 s, 584 s and 89 s).
  - In round 1, r1 and r2 broke on the runner's 10-minute run limit while still in turn 1, after only `load_skill`.
  - Round 1's r3 passed in 9 min 44 s after one request was cut off and retried.
  - These are not model failures. I didn't raise the run limit for one model (no model-specific setup).
  - The rerun (round 2, 18:40 UTC) had no hung request, but the endpoint was still slow: the median request took 21 s, and each run's longest request in turn 1 took 214–323 s. It passed 1/3 again, with r2 0.9 s under the limit. The two broken runs passed every page step, *Undo turn* and *Redo turn* before the limit cut them off in turn 2.
  - At this speed one run of the set takes about 10 minutes on NVIDIA's free endpoint, so the 10-minute limit decides the result.
  - **Decided by the user (2026-12-04, through Main-Session):** mistral-large-4's 1/3 at the 10-minute limit is accepted and recorded as provider slowness, with the same limit for every model. No more mistral runs.
- **Two runs that start in the same second write the same report name.** Gemini's and NVIDIA's runs both started at 16:37:40, so `20261202-163740.md` holds only NVIDIA's overview. The per-run transcripts are in separate folders, and Gemini's averages here are from its overview before NVIDIA's replaced it. The fix: add the model or a counter to the name, or refuse an existing one.
- **`change.format_options`**: 3 of Gemini's and Haiku's 6 passing runs reached for it on a stat's change, and 3 of mistral-large-4's 4 runs that finished turn 1. The repair loop fixed each in one call, and I changed nothing. If it keeps coming up, accepting it, or one line in `config-guide`, would save a round. That's for Main-Session to weigh; it isn't a model failure.
- **Gemini's `open_page` after a migration** resets the user's filter to the page's default. That's open_page's contract (an agent opens a page as saved), so it's recorded, not changed.
- **Two things I saw in the UI and didn't follow up:**
  - After *Undo turn*, the chip "Page: bitcoin_page · Open" (from `open_page`) still offers Open while the page is gone. The "Page saved" chip is marked "· undone" correctly. I didn't click it to see what it does.
  - A model wrapped the price table in a card with the same title, so "Daily Prices" shows twice. That's the model's layout choice, but the guide could say a card's title shouldn't repeat its only view's.
- **The ticket's step 3** says the page opens "from the Pages tab" after the restart. In the app and in the set, the chat brings it back by itself from its saved layout, with its filter value, which is what a user sees. Steps 2 and 9 open it from the Pages tab.

## Review fixes

Main-Session's review (2026-12-04) had no High findings. Each point below is fixed, with a test where it is code. No live model ran again; `TestPhase3Acceptance` and the offline set pass. Nothing touches `internal/native/kit`, `shell/dock.go`, `shell/rail.go` or `cmd/desktop/main.go`.

**Medium**

1. **`-home` can't reach the real data folder.** A new user folder gets a `.jenab-bench` marker, and `-home` takes only a marked folder. It also refuses a folder that is, holds or lies inside the real `%LOCALAPPDATA%`, `%APPDATA%` or `%USERPROFILE%`, unless it is inside `os.TempDir()`, comparing names as Windows does. `-home %USERPROFILE%\AppData` now stops with "… is inside your own folder …" before anything is written. `TestCheckHome` (13 cases) uses fake profile and AppData folders in a test folder.
2. **"No HTTP request" is now worded as what it is.** The app has no seam that would make every dial fail: the web client has a resolver option, but the runner builds no web client, and provider clients are replaced by the fake. So the test now counts `http.DefaultTransport` requests and `net.DefaultResolver` lookups (it first proves the resolver hook sees a lookup), and the comments and this report say "no request through the default transport and no name lookup through the default resolver". The built-app TCP watch stays the real evidence.
3. **Page steps count model lists and wait for the app.** The runner counts `Models()` calls beside `Stream`, and a step's `provider requests` line counts both. Before every step the runner waits until the orchestrator has no work left (`Orchestrator.Wait`: turns, titles, memory refreshes, calls). The send loop's idle check only covers the chat under test. `TestStepsWaitForTheApp` starts a slow memory refresh as the step comes. With the wait, the step records 0 requests; with the wait taken out, the test fails with "provider requests: 1".
4. **The filter is shown to narrow a block.** Step 2 has a new assert: a table with a `price` column shows 1 to 12 rows of 1 to 12 (it shows 14 of 14 without the filter). It isn't an exact 8, because of UTC data against a local date (point 8). The `failed: 0` check stays.
5. **The restart check uses the shell's own `ui_state` code.** New package `internal/uistate`: `Layout`, `Dock`, `Decode`, `Encode`, `Page` and `DockPage`.
   - The shell's `layout` embeds `uistate.Layout`, keeping its private `hidden` field. `DockSide` and `RightTab` are aliases of `uistate.Side` and `uistate.Tab`, with the same constants.
   - The runner reads and writes through the same functions. It no longer keeps keys the shell doesn't know, which the shell drops too.
   - The existing state tests pass unchanged.
   - `TestUIStateRoundTrip`: a layout written as the runner writes it is restored by the shell (`layoutsRead`) with its page, filters and tab, and a layout the shell saves reads back in the runner as the page docked.
   - It was a small, mechanical change: 2 shell files, 24 lines added and 33 removed.

**Low**

6. **A page step's `id` wins over the docked page.** If it doesn't match the docked page, the step opens the matching page from the Pages tab. If the tab lists none, the step records "Failed: the Pages tab lists no page whose id matches …".
7. **Missing columns and fields fail.** A row field the table doesn't show no longer matches any cell. The step records "Failed: no table with a row action matching … shows the row …: X has no column Y (its columns are …)". A form field the form lacks records "Failed: the form X has no field Y; its fields are …". Both lines make the step's `step_shows` fail. `TestStepsNameWhatTheyUse` covers points 6 and 7 on a small set, and `TestRowMatchesAndMissingNames` covers the matching.
8. **UTC against local dates** is explained in `data.sql`, in `filterValue` and at the new assert. No code change.
9. **`-hold-sql` with `-home`** stops with "-hold-sql and -home exclude each other".
10. **`bench_input.go`:**
    - a bad `x` or `y` (empty, text, NaN, Inf) gets 400;
    - a point outside the window's client area is refused with 400, giving the window's size in DIP, instead of wrapping in `int16`;
    - text is posted as UTF-16 code units, so a character above U+FFFF goes as its surrogate pair.

    Tests: `TestClickPoint` and `TestCharUnits`.
11. **The bench port needs a token.** `jenab-bench` makes a random token for each app start (`crypto/rand.Text`) and passes it as `JENAB_BENCH_TOKEN`. The bench build reads it, removes it from its environment so the query workers don't inherit it, and requires it in `X-Jenab-Bench-Token` on every route; anything else gets 401. Without a token the port doesn't open. `-hold` prints the token for checks by hand. `TestBenchAuth` covers `/state`, `/send`, `/quit`, `/click` and `/type` with no token, a wrong one and the right one. Bench build only.
    - For Main-Session: `Docs/DEVELOPMENT.md` (the manual update check, step 4) and `Docs/Code-Design/CODE-OUTLINE.md` start the bench build with `JENAB_BENCH_PORT` alone. They now need `JENAB_BENCH_TOKEN` and the header too. I didn't edit Docs/.
12. **The "From" label** tied to the prompt: no change, as asked.

## SPEC lines for Main-Session

For SPEC 8.4, under *Scenario runner*:

- Scripted user steps run through the app's services as the screens call them, with no model (P3-13). `page` opens the chat's docked page, or the page its `id` names, or the newest page in the Pages tab; it sets filters by param or label, with relative dates such as `today-7d`. `form` saves an insert form on the open page. `row_action` runs a row action on the row whose shown columns match, and confirms it. A step that names a page, field or column that isn't there fails. `undo: N` and `redo: N` run *Undo turn* and *Redo turn*. Each step waits until the app has no work left. A page step records the blocks it showed and the provider requests made meanwhile (requests and model lists), and `step_shows` asserts on that record. The steps read and write the chat's layout with the shell's own `ui_state` type (`internal/uistate`).
- `scenarios/phase3-acceptance` is Phase 3's acceptance set (P3-13).
- For the bench build: every route of the loopback port needs the run's token (`JENAB_BENCH_TOKEN`, header `X-Jenab-Bench-Token`), and `jenab-bench -home` takes only a folder it made and marked.

For `Docs/MODELS.md`, if wanted: "NVIDIA, 2026-12-02: `mistral-large-4-1t-a52b` passed P3-13's page scenario 1 of 3, twice (2 rounds). The other 4 runs broke on the 10-minute run limit: in round 1 single requests hung for 8–10 min on the free endpoint; in round 2 none hung, but requests took 2–323 s (median 21 s), so a run takes about 10 minutes. Where it finished turn 1 (4 of 6 runs), it built a valid page every time."

## Proposed Result

Done on 2026-12-04. The Bitcoin page opens without any LLM involvement, and the six-block page paints far below 1.5 s. The scenario passes 3/3 on gemini-3.5-flash-lite and claude-haiku-5-5. It passes 1/3 on mistral-large-4 in each of two rounds; the other reps broke on the 10-minute run limit because NVIDIA's free endpoint is slow. The user accepted that as provider slowness, with the same limit for every model. The built-app run passed, and the review's 12 points are fixed. Report: [P3-13-report](reports/P3-13-report.md).

- **Scenario:** `scenarios/phase3-acceptance`, `P3_bitcoin_page`, 11 messages and 2 model turns on a Phase 2-style Bitcoin project.
  - Turn 1 builds the page (6 views and the page, with a refused save fixed in 3 of Gemini's and Haiku's 6 runs and in every mistral-large-4 run that finished turn 1) and opens it.
  - The user then opens it from the Pages tab with From a week back, adds a keyword with the form, and deletes one with its row action.
  - After a restart the chat brings the page back with its filter value, with 0 provider requests. The offline test also sees no request through the default transport and no name lookup through the default resolver; the built-app run's TCP watch is the evidence that the app made no connection.
  - The filter narrows the price table to 1–12 of its 14 days.
  - *Undo turn* 1 takes away 6 views and the page, and *Redo turn* brings them back.
  - Turn 2 renames `btc_prices.price` to `close_usd`, and the schema agent updates the three views in the same migration.
  - The runner has new steps that act as the user does, through the app's services: `page`, `form`, `row_action` and `redo`, with a `step_shows` assert. They read and write the chat's layout with the shell's own `ui_state` type, wait for the app to be idle, and count model lists as requests.
- **Live runs, 3 reps each:**

  | Model | Passed | Requests a run | Time a run | Cost |
  |---|---|---|---|---|
  | gemini-3.5-flash-lite | 3/3 | 16–25 | 71 s | free |
  | claude-haiku-5-5 | 3/3 | 9–11 | 34 s | $0.0217 (both rounds: $0.0434) |
  | mistral-large-4 (NVIDIA) | 1/3, in both of 2 rounds | 10–14 | 9 min 44 s and 9 min 59 s | free |

- **Numbers:** P3-12's six-block page: 136–254 ms cold and 49–81 ms warm. Rerun today: 148–215 ms cold, 64–95 ms warm, and filter changes 54–74 ms.
- **Built app:** on a scratch home with Gemini, the same steps ran by hand, with screenshots of the page, the form, a row action's Undo and the narrow layout, kept outside the repo.
  - After the restart the page came back with its filter.
  - The app's processes opened no connection but the bench port's loopback through the restart, *Undo turn* and *Redo turn*. The same watcher caught Gemini's connection during the migration turn.
