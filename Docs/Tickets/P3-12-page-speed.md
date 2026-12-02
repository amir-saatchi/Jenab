# P3-12 — Page speed: six blocks in under 1.5 s
**Type:** Task
**Status:** Done
**Gate:** 3 (Phase 3)
**Needs:** P3-09
**Requirements:** N-03, N-04, N-05

## Goal
Measure Phase 3's numbers in the native app and keep them in tests: a page with six blocks, including a 10,000-row table and a chart, paints in under 1.5 s (Gate 2, PROPOSAL 9).

## Scope
- **The page:** six blocks on a fixture project: a 10,000-row table, a line chart over 10,000 rows, a stat, a bar chart, a form and a text block, with a page filter.
- **Measures:** from the click to the first frame with every block filled, on the SPIKE-022/SPIKE-048 PC (N-05); scrolling the 10,000-row table at 60 fps and a 500-row page from Go in under 50 ms (N-03); the 10,000-row chart in under 1 s (N-04); changing the filter; resizing the window; memory.
- **A benchmark** in the repo (like the chat's) that a later change can rerun, and a short test with a looser limit for CI.
- **SPEC:** the numbers for SPEC 5.3's transfer and rendering lines, which still describe React. 5.4's size rules were rewritten from P3-08's chart numbers; check them on the whole page. Main-Session rewrites from the report.

## Done when
- The six-block page paints in under 1.5 s, or the report shows what takes the time and a fix is filed.

## Result
Done on 2026-12-02. Report: [P3-12-report](reports/P3-12-report.md).

- **Speed:** a page of six blocks over 10,000 rows shows every block filled 49–81 ms after the click when warm, and 136–254 ms cold, against the 1.5 s goal. The page has a 500-row table of 12 columns, a 10,000-point line chart, a stat, a bar chart, a form and a text block, with a page filter. Measured on the SPIKE-022/SPIKE-048 laptop at 1280×800. "Shown" is the end of the first frame whose build saw every block filled, found by polling.
- **The fix:** inside the page's scroll, the table block laid out and built all 500 rows every frame. That held scrolling at 17 fps and the app at 650 MB after the page closed. A table on a page now shows at most 15 rows, fewer in a short window (60 % of the visible height, at least 6), and scrolls the rest itself. Afterwards:
  - scrolling ran at 52–60 fps;
  - a filter change took about 40–80 ms;
  - memory after close was about 320 MB;
  - a 500-row table page took 22–43 ms in Go;
  - the 10,000-point chart's block took about 30 ms warm.
- **Kit:** `kit.TableRowsHeight`, `TableRowsIn`, `TableSpec.MaxHeight` and `LaidOutHeight`. A page filter now starts the tables it reruns from the first page.
- **Tools:** `go run ./cmd/jenab-bench -page` (the app built with `-tags bench`) reruns the measures and fails when the page shows the wrong data. `TestPageSpeed` and `TestPageTableCap` keep the content, the cap and loose limits in CI.
- **Left for later:**
  - Rerun the bench with `-surface shell` now that pages dock in the shell (P3-10).
  - The memory explanations are hypotheses; a 100-cycle run or a heap profile would test them.
  - At 640×480 the 6-row floor leaves 29 px of the next block showing.
- **Review:** four Medium points (the bench counted failed blocks as filled; the cap trapped the wheel in short windows; report numbers; copied kit sizes) and six Low ones are fixed.
