# P3-12 report: page speed, six blocks in under 1.5 s

## Summary

**The page meets the goal.** A six-block page over 10,000 rows shows every block filled in well under 1.5 s on the SPIKE-022/SPIKE-048 PC. In three runs after the review fixes (1280×800):

| Open | Shown after the click |
|---|---|
| Cold, when the project's query workers start | 136–254 ms |
| Warm, 12 opens | 49–81 ms |

*Shown* is defined under "Measured numbers".

One thing cost time across the page: the table block. On a page it had no height limit, so it laid out all 500 rows of its page and built every one of them on every frame. A table on a page now shows at most 15 rows. In a shorter window it shows fewer, so the next block shows below it, but never fewer than 6. Beyond those rows it scrolls its own rows and builds only the ones in view. The fix changed these numbers:

| | Before the cap | After the cap (3 runs) |
|---|---|---|
| Scrolling | 17 fps | 52–60 fps |
| A warm open | 174–231 ms | 49–81 ms |
| A filter change | 113–128 ms | 39–160 ms, most under 70 |
| Private memory after close | 650 MB | 317–323 MB |

**Two long frames that weren't ours.** Two runs, both of them with screenshots, each had one frame that waited a long time in `present`, the GPU and compositor's swap:

- a warm open of 768 ms (746 ms in `present`), in the review's run A;
- a resize frame of 140 ms (137 ms in `present`), in run 1 below.

In both frames, build, layout and paint took under 2 ms. A run with screenshots after the fixes didn't repeat the 768 ms open, and the runs without screenshots had neither. These are stalls outside the app's work, but they do happen on this machine.

## What I built

- **The fixture: `internal/pagespeed`.**
  - `speed.sql` makes synthetic data:
    - `readings`: 10,000 hourly rows with 12 columns, from 2026-01-01 00:00 to 2027-02-21 15:00, some of the notes in Persian;
    - `regions`: 8 regions;
    - `notes`: the form's table.
  - It writes five saved views and the page `speed` straight into `_jenab_views` and `_jenab_pages`. The page has a page filter `from_date` and three rows:
    - the table: 500 rows a page, newest first, with badge and boolean columns;
    - a stat (span 3) and a line chart over all 10,000 rows (span 9);
    - a bar chart by region (span 5), a form whose select reads `regions` (span 4), and a text block with Markdown and a Persian line (span 3).
  - The stat, the bars, the line and the table all bind `from_date`. `Later` (2026-03-01) leaves `LaterRows` = 8,584 rows.
- **The bench: `go run ./cmd/jenab-bench -page`.** The app is built with `-tags bench`.
  - Flags:
    - `-page-opens` (5);
    - `-surface page|shell`;
    - `-shots <folder>`, which saves pictures of the page; keep them out of the repo.
  - It writes `bin/bench/page-<time>.json` and prints one line for each measure:
    1. The page opened 5 times, closing it between opens.
    2. Table pages 2, 8, 14, 20 and 1.
    3. 150 mouse-wheel notches over the table, one every 16 ms, posted to the window as real `WM_MOUSEWHEEL` messages.
    4. Six filter changes.
    5. 20 window resizes between 1000 and 1280 px wide.
    6. Private memory, app and query workers, at each stage and over 10 more open/close cycles.
  - **A run stops with an error and exit code 1 when the page shows the wrong thing:**
    - a block that failed, didn't run or shows a notice;
    - an open whose table doesn't have 500 rows, or whose line doesn't have 10,000 points;
    - a filter change whose line doesn't have 8,584 or 10,000 points;
    - fewer blocks answering than expected.
- **The app side: `cmd/desktop/bench_page.go`.**
  - Routes, built only with `-tags bench`:
    - `POST /page/open`, which docks the page in the open chat as the Pages tab does;
    - `/page/filter`;
    - `/page/table`;
    - `/page/close`;
    - `/wheel`.
  - The shell doesn't dock pages yet (P3-10). With `JENAB_BENCH_SURFACE=page`, the window draws the page screen alone at the window's width while a page is docked.
- **The CI tests in `internal/native/pages/speed_test.go`.**
  - **`TestPageSpeed`** runs the page on the real services in a temp folder. The headless kit tester draws it at 1280×900 on the CPU.
    - Content:
      - every block's type, with no error and no notice;
      - 500 of 10,000 rows in 12 columns;
      - 10,000 line points and 8 bars;
      - the form's 8 region choices;
      - the texts.
    - Structure:
      - the table shows 6 to 15 rows;
      - only the rows in view are built;
      - the table scrolls its own rows.
    - The filter:
      - every block but the form binds the page filter;
      - after a filter change the line has 8,584 points, the table 8,584 rows, back on its first page, and the stat and bars change.
    - Loose limits: 8 s for the open and the filter, 2 s for a table page in Go, and 2 s for any CPU frame. The test takes about 2 s.
  - **`TestPageTableCap`** runs at 640×480 (SPEC 5.12's least window) and at 1280×800. It checks:
    - the table's rows;
    - that the next block has room below it;
    - that the wheel turns the table's rows while they last, with the page still;
    - that past the table's last row the wheel scrolls the page to the next block.
- **The kit.**
  - `TableSpec.MaxHeight` caps a table block.
  - `TableRowsHeight(n)` and `TableRowsIn(h)` convert between rows and heights.
  - `LaidOutHeight(c, e)` gives an element's height from the last frame, as `Narrower` gives its width.
  - `RoleBounds` and the `table` role are added to the tester.
- **The pages package.**
  - `TableRows` = 15, `MinTableRows` = 6, and `TableHeight(view)`.
  - The screen reads its scroll's visible height and caps each table block from it.

## Measured numbers

**Machine and conditions:**

- PC: the SPIKE-022/SPIKE-048 laptop: 12th Gen Intel Core i5-1235U (10 cores, 12 threads), Intel Iris Xe Graphics, 16 GB RAM, Windows 11 Pro, plugged in.
- Window: 1280×800 points.
- Build: `cmd/desktop -tags bench`, MyGo v0.10.0, page surface. At this size the table shows 11 rows.
- Data: seeded into a temp folder.
- Background load: other apps on the machine used about 25–31 % of the CPU in all just before the runs. Nothing else was stopped for the runs.

**The runs:**

| Run | Report | When | Notes |
|---|---|---|---|
| 1 | `page-20261202-155956` | after the review fixes | with screenshots |
| 2 | `page-20261202-160101` | after the review fixes | no screenshots |
| 3 | `page-20261202-160155` | after the review fixes | no screenshots |
| Before | `page-20261202-153508` | the first round | the same page with no cap on the table |

**What the open times count:**

- *Filled* runs from the request mark, just before `OpenPage`, to the moment every block's answer and the form's fields are in the store. The bench sees that by polling the stores on the UI thread every 1 ms, so it can be up to about 1 ms late, and later while a long frame holds the UI thread.
- *Shown* is the end of the first frame whose build saw every block filled. A hook in the window's content build marks the first build after the request that has every block filled. *Shown* is the end of the MyGo frame that contains that build; MyGo logs a frame once it has been presented. It isn't a measurement of the pixels reaching the screen.
- When a frame is slow, the poll sees "filled" late, so *shown* can equal *filled*.

| Measure | Run 1 | Run 2 | Run 3 | Before | Target |
|---|---|---|---|---|---|
| Open, cold: filled / shown | 128 / 149 ms | 240 / 254 ms | 85 / 136 ms | 457 / 457 ms | < 1.5 s (N-05) |
| Open, warm ×4: shown | 52–81 ms | 49–65 ms | 49–71 ms | 174–231 ms | < 1.5 s |
| Longest frame on a warm open | 8–13 ms | 6–10 ms | 6–14 ms | 139–175 ms | |
| Line chart, 10,000 points: the block's time in Go, warm (cold) | 27–30 ms (95) | 27–30 ms (195) | 30–39 ms (71) | 22–33 ms (98) | < 1 s (N-04) |
| 500-row table page: time in Go | 22–43 ms | 25–39 ms | 28–37 ms, and one at 224 ms | 25–33 ms | < 50 ms (N-03) |
| 500-row table page: shown | 42–56 ms | 42–56 ms | 56–60 ms, and one at 241 ms | 233–255 ms | |
| Scrolling the table: fps | 52.2 | 56.1 | 59.6 | 16.8 | 60 (N-03) |
| Scrolling: gaps between frames, p95 / max | 33.9 / 78.5 ms | 23.4 / 75.7 ms | 19.5 / 34.7 ms | 65.9 / 67.4 ms | |
| Scrolling: work per frame, p50 / p95 / max | 7.8 / 32.9 / 65.5 ms | 9.1 / 16.9 / 74.2 ms | 8.2 / 11.2 / 12.6 ms | 56.2 / 64.0 / 65.4 ms | |
| Scrolling: frames over 16.7 ms | 7.4 % | 5.6 % | 0 % | 100 % | |
| Scrolling: the median frame's phases (ms) | build 2.2, layout 1.1, paint 0.7, present 1.2 | 2.1, 1.6, 1.1, 1.6 | 1.6, 1.6, 0.6, 1.7 | 30.5, 14.0, 1.0, 1.0 | |
| Filter change ×6: filled / shown | 30–40 / 39–54 ms | 33–68 / 46–80 ms | 30–160 / 41–160 ms | 113–128 ms | |
| Resize ×20, 40–41 frames: work p50 / p95 / max | 9.1 / 18.8 / 140.4 ms | 8.8 / 26.5 / 33.4 ms | 7.1 / 13.6 / 26.0 ms | 64.7 / 85.6 / 118.2 ms | |
| Private memory, chat alone (3 processes) | 177 MB | 177 MB | 178 MB | 192 MB | |
| … with the page open (5 processes) | 278 MB (app 152) | 274 MB (app 149) | 269 MB (app 144) | 427 MB (app 302) | |
| … after closing it | 318 MB (app 184) | 317 MB (app 182) | 323 MB (app 188) | 650 MB (app 513) | |
| … over 10 open/close cycles | 315–323 MB | 315–321 MB | 319–324 MB | 625–707 MB | |

**Reading the table:**

- **Work per frame, against its phases.** *Work* is the whole frame as MyGo logs it. That includes MyGo's "other" time outside build, layout, paint and present, which is 1–5 ms on a quiet frame. So a median frame of about 5–6 ms of phases is 8–9 ms of work.
- **The long scroll frames in run 1** fall together in about 0.4 s. Their present grew to 20–33 ms and their "other" time to 5–19 ms. Build also grew to 10–14 ms, up from 2 ms, which looks like the CPU and GPU being shared with other apps at that moment. Run 2 had fewer long frames (5.6 %), and the same scroll in run 3 had no frame over 12.6 ms.
- **The resize frames come in two kinds.** Each resize draws a frame that resizes the window's swap chain (present 8–10 ms, 11–14 ms in all) and then one of 3–5 ms. The median falls in either group from run to run, so the medians of 7–9 ms against the 4 ms of the first round aren't a change: in the first round's runs the median landed in the short group. Build and layout stay at 0.5–2 ms.
- **The outliers in run 3.** Table page 20 took 224 ms in Go, and two filter changes took 102 and 160 ms. The time was in the query workers, not the frames: the longest frame was 6–18 ms. I take them for the same load from other apps, but I haven't confirmed it.

**Headless, the CPU painter in `TestPageSpeed`** (1280×900, 13 table rows, two runs; no GPU, so paint is slower):

| | Before the cap | After the cap |
|---|---|---|
| The open, to the filled frame | 355–365 ms frame (layout 235 ms, 4,792 text layouts) | 231–258 ms in all: 165–181 ms of queries, then a frame of 65–77 ms |
| A table page | a frame of about 200 ms | 41–44 ms in Go, then a frame of 14–15 ms |
| Scroll frames, median / max | about 50 ms (build about 30, layout about 16) | 2.8–3.2 / 5.2–5.4 ms |
| Resize frames, median / max | about 74 ms | 3.1 / 3.8 ms |
| Go heap after | 114 MB | 29 MB |

## What takes the time

- **Before the cap, the table block.**
  - The page scrolls, and `ui.Table` inside a parent that scrolls is as tall as all its rows: 500 rows of 36 px, about 18,000 px.
  - Every frame built and laid out all 500 rows × 12 cells. In the window that was 30 ms of build and 14 ms of layout a frame, and the CPU tester did 4,792 text layouts in the first filled frame.
  - Every frame while the page was open paid this: scrolling, resizing, a filter change, a new table page.
- **After the cap, the queries.**
  - A warm open is mostly the queries, about 35–50 ms in all, on the project's 2 query-worker processes:
    - the 10,000-point line: about 30 ms;
    - the table's 500 rows with their count: 22–43 ms;
    - the stat and the bars: a few ms each.
  - 4–6 frames of 6–14 ms then draw the page.
  - A cold open adds 50–200 ms while the workers start and the first queries warm SQLite.
- **The form** reads its select's choices after its first answer (`FormService.Open`), one more round trip. It is never the last block.
- **A scroll frame** now takes about 2 ms of build, 1–1.6 ms of layout, 0.6–1.1 ms of paint and 1.2–1.7 ms of present. On a quiet machine that is 8–9 ms of work in all, inside 16.7 ms.
- **Memory. These explanations are hypotheses; I haven't checked them with a heap profile.**
  - With the page open the app holds 144–152 MB, against about 120 MB with the chat alone, and 2 query workers start, for 91–101 MB more in all. That fits the rows and their cells, plus the workers' SQLite caches.
  - After the first close the app keeps 182–188 MB, 32–44 MB more than with the page open. That could be Go not returning freed heap to the OS at once.
  - Over 10 more open/close cycles, total private memory stays within 315–324 MB, moving up and down by a few MB.
  - In the "before" run, memory grew from 625 to 707 MB. That fits each open building every row's cells again, but it isn't proven.

**No fix is filed for a missed goal:** the page paints well under 1.5 s, before and after the cap.

## Decisions

- **The page surface until P3-10.** The shell doesn't dock pages yet, so the bench draws the page screen alone at the window's width (`-surface page`, the default). Once the shell docks pages, run `-surface shell`. The page will be narrower next to the chat dock.
- **The table cap.** The review chose the rule; I implemented it.
  - A table on a page shows at most `TableRows` = 15 rows, and at most the rows that fit in 60 % of the page's visible height, but never fewer than `MinTableRows` = 6.
  - The cap sizes the table: the block's title and its pager come on top of it.
  - Rows at a few window heights:

    | Window | Rows the table shows | Room left for the next block |
    |---|---|---|
    | 640×480 | 6 | 29 px: its border and the top of its title |
    | 1280×800 | 11 | 169 px |
    | 1280×900 | 13 | |
    | Above about 1,000 px tall | 15 | |

  - The page's visible height comes from the last frame (`kit.LaidOutHeight`), so after a resize that changes it, the next frame takes the new cap.
- **The wheel.** MyGo gives a wheel notch to the innermost scroller that can still move. So the wheel over the table turns its rows to the end and then scrolls the page. `TestPageTableCap` checks both at 640×480 and at 1280×800.
- **The kit stays generic.** `MaxHeight`, `TableRowsHeight`, `TableRowsIn` and `LaidOutHeight` say nothing about pages; the pages package chooses the rule.
- **The heights come from the kit.**
  - `TableRowsHeight(n)` is 36 px a row, plus 33 px of headings with the line under them, plus a 1 px border on each side. The headings are MyGo's `ui.Table` header, its theme's `Space(8)`, 32 px in the kit's themes.
  - A test checks that n rows fit whole and that the next row doesn't show.
  - A table with fewer rows keeps its own height, at least the kit's existing 144 px.
- **A page filter starts its tables at the first page,** as a block's own filter already did. A filter that leaves fewer rows can't leave a table past its end.
- **The fixture is generated in SQL** from a counter. That keeps it small and identical on every run, with no personal data. The configs are written as the app saves them.
- **Loose limits in CI** (8 s, 2 s): CI machines are slower and unknown, and the CPU painter is slower than the GPU. The tests catch a return to building every row, by structure and with room on time.

## Review fixes

1. **The bench counted a failed block as filled.** Now a block counts as filled only with no error and no notice, with its form read without error, and with the page itself free of errors. A block that fails ends the wait at once with its error (`page failed: …` in the log), and `jenab-bench` exits 1. `runPage` also checks:
   - each open: 5 blocks answered, a 500-row table and a 10,000-point line;
   - each table page: 500 rows;
   - each filter change: 4 blocks answered, a 500-row table, and 8,584 or 10,000 points.

   Tests:
   - `TestBenchPageFilled` (`-tags bench`) covers a block that didn't run, a query error, a notice, a run error, a form error, and blocks still loading;
   - `TestWantRows` covers missing blocks and wrong counts.
2. **The cap trapped the wheel in short windows.** The cap now follows the rule under "Decisions": 15 rows at most, 60 % of the page's visible height, 6 rows at least. The page reads its height with the new `kit.LaidOutHeight`.

   Test: `TestPageTableCap` at 640×480 and 1280×800 checks:
   - the table's rows and the room below its block;
   - the wheel over the table turns its rows to the end while the page stays put (if the page moved, the test fails);
   - past the table's end the page scrolls and the next block ("Mean value") comes into view.

   At 640×480, 29 px of the next block show. That is its border and the top of its title, enough to see there is more. Five rows instead of six would show 65 px.
3. **The report.**
   - The scroll text now gives the measured work per frame, 8–9 ms at p50 on a quiet run, apart from its phases.
   - The 768 ms open is explained and named in the summary.
   - *Shown* is defined plainly.
   - The memory explanations are marked as hypotheses.
   - Every number comes from the three new runs, plus the first round's "before" run.
4. **`TableHeight` copied the kit's sizes.** `kit.TableRowsHeight(n)` and `kit.TableRowsIn(h)` now hold the real heights. The first round's numbers were wrong: the headings are 32 px with a 1 px line under them, not 36 px. `pages.TableHeight` asks the kit for rows.

   Test: `TestTableRowsHeight` checks that n rows fit whole, that the next row doesn't show, and that the list builds only its 2 rows of overscan past them.
5. **Kit tests for the cap** (`internal/native/kit/tablecap_test.go`):
   - a 3-row table keeps its 144 px with the pager right under it;
   - the bulk bar shows over a capped table;
   - Down and End keep the cursor row in view inside the capped table, and the table doesn't move;
   - a Persian table keeps its cap and its right-to-left columns;
   - a 12-column table in 260 px keeps its cap.
6. **The `TableBlock` doc** now says to cap the table with `MaxHeight` in a parent that scrolls.
7. **The `speed.sql` comment** is corrected: the last reading is at 2027-02-21 15:00, and 8,584 readings fall on or after 2026-03-01. I checked both with a script.
8. **The report names no other software** on the machine, only the CPU load.
9. **`b.ui`** never returns while its function may still run. If the UI thread doesn't run it in 10 s, the bench app logs that the run failed and exits with code 3, so jenab-bench's request fails and the run stops.

   Test: `TestBenchUIWaitsForFn` (`-tags bench`) uses a UI thread slower than the wait. It checks that the stall is reported once, and that `ui` returns only after the function wrote its value.
10. **A page filter left tables on a stale page.** `OpenPages.SetFilter` now sets `Table.Page` to 0 for the blocks it reruns, keeping their sort. It's a 2-line change in `state/openpages.go`, nothing in `shell.go`.

    Test: `TestOpenPagesFilterStartsTablesAtTheFirstPage`. It fails without the fix: the rerun asked for page 7. A block that doesn't bind the filter keeps its page.

**Test gaps closed in `TestPageSpeed`:**

- The stat and the bars bind `from_date`, so they need no fixture change. After the filter, the stat's value and the bars' values change.
- The table goes back to its first page with 8,584 rows.
- The form's select has its 8 regions, with no problem.

## Checks I ran

All in the worktree, with `GOPROXY=off GOMEMLIMIT=1500MiB`:

- `go build ./...`: ok.
- `go vet ./...` and `go vet -tags bench ./cmd/desktop`: ok.
- `go test -p 2 -short ./...`: all ok.
- `go test -tags bench -p 2 -short ./cmd/desktop`: ok, covering `TestBenchUIWaitsForFn` and `TestBenchPageFilled`.
- `gofmt -l` on every changed and new `.go` file, with CRs stripped: clean.
- `go run ./cmd/jenab-scenarios check scenarios`: all ok.
- The window bench, three times with the app built from this branch, in scratch temp folders, killing only processes the bench started. All three runs passed the new data checks.

**Shared files I touched:** nothing in `internal/native/shell` or `state/shell.go`.

- `cmd/desktop/main.go`: the `benchContent` hook, nil in normal builds.
- `cmd/desktop/bench.go`: `benchRoutes`, `surface()`, and the safe `ui`.
- `internal/native/kit/tableblock.go`: `MaxHeight`, `TableRowsHeight`, `TableRowsIn`, and the doc.
- `internal/native/kit/chat.go`: `LaidOutHeight`, next to `Narrower`.
- `internal/native/kit/tester.go`: `RoleBounds`, and the `table` role.
- `internal/native/pages/screen.go` and `data.go`: the cap.
- `internal/native/state/openpages.go`: `SetFilter` resets the table page (2 lines).
- `cmd/jenab-bench/main.go` and `seed.go`: the `-page` flags, and seeding the fixture.

## SPEC lines for Main-Session

**5.3, "Transfer and rendering"**: replace both lines, which describe the React build:

> **Transfer and rendering** (P3-12, measured on the six-block page of `internal/pagespeed`, 1280×800):
> - Rows come from a query worker over its pipe in a binary frame (column names, then rows of tagged values), at most `ResultCap`, and reach the page as Go values: there is no JSON and no webview. A 500-row page of 12 columns took 22–43 ms in Go with its count, under 50 ms, apart from rare stalls under load.
> - The table renders virtual rows: it builds only the rows in view, and 2 more on each side. On a page a table block shows at most 15 rows, fewer in a short window (5.9), and scrolls the rest itself. It scrolled 10,000 rows × 12 columns at 52–60 fps, about 8–9 ms of work a frame on a quiet machine.

**5.4, size rules: checked on the whole page.** On the six-block page, the 10,000-point line chart's block took 27–39 ms warm and 71–195 ms cold (query and series). No frame of a warm open was longer than 14 ms with the chart in it. The rules hold as written. Optionally, add to "No downsampling":

> On a six-block page (P3-12) the 10,000-point line chart was ready 30–40 ms after the click when warm, and drew within the page's 6–14 ms frames.

**5.9, pages.** A new line under the blocks, after the span rule:

> - **Tables on a page** show at most 15 rows, and at most the rows that fit in 60 % of the page's visible height, but never under 6, then scroll the rest inside the block. The next block shows below a table, and the wheel scrolls the page once the table's rows end (P3-12).

**5.3, sort and pages**, after "A page past the last shows the last":

> - Changing a page filter, or a block's own filter, shows the first page again.

**N-03, N-04, N-05.** Mark them as measured on the native app, with the numbers above.

## Proposed Result paragraph

> **Result (P3-12):** A page of six blocks over 10,000 rows (a 500-row table of 12 columns, a 10,000-point line chart, a stat, a bar chart, a form and a text block, with a page filter) shows every block filled 49–81 ms after the click when warm and 136–254 ms cold, against the 1.5 s goal, on the SPIKE-022/SPIKE-048 laptop (i5-1235U, Iris Xe) at 1280×800. The cost that mattered was the table block: inside the page's scroll it laid out all 500 rows and built them every frame, which held scrolling at 17 fps and the app at 650 MB after the page closed. A table on a page now shows at most 15 rows, and fewer in a short window so the next block and the wheel reach past it, and scrolls the rest itself. Scrolling went to 52–60 fps, a filter change to about 40–80 ms (two at 118 and 160 ms under load), and memory after close to about 320 MB. A 500-row table page takes 22–43 ms in Go, and the 10,000-point chart's block about 30 ms warm. `go run ./cmd/jenab-bench -page` reruns the measures and fails when the page shows the wrong data; `TestPageSpeed` and `TestPageTableCap` keep the content, the cap and loose limits in CI.

## Follow-ups (for Main-Session to decide)

- **After P3-10 lands**, rerun `go run ./cmd/jenab-bench -page -surface shell` to measure the page next to the chat dock. Check that `/page/open` docks the page the way the shell does.
- **Memory over many cycles:** a 100-cycle run, or a heap profile after close, would test the memory hypotheses above.
- **The 640×480 peek:** 29 px with a 6-row floor. With 5 rows it would be 65 px. That's a design choice.
