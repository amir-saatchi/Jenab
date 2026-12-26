# TASK-101 — A chart must stay within its size limits, and a page filter's options must follow the data
**Type:** Task
**Status:** Open
**Gate:** 4
**Needs:** P3-05, P3-09

## Goal
A code review on 2026-12-25 found two faults in the page runtime (5.2, 5.4). Both were found by reading the code; none was run or reproduced. The memory sizes below are arithmetic, not measured.

## Scope
1. **A chart with many series must not allocate categories times series.** A bar chart, or a line along text, with `series_by` on an ID and 10,000 distinct rows takes about 800 MB on every run of the block. `Chart.categories` (`internal/viewrun/chart.go`) allocates a full slice for each new series, before the `MaxBars` cap, and a line along text has no cap. The cap also keeps at least one category, so 10,000 series are returned under a notice about the first 1,000 bars. Categories and series must be counted and limited before any slice is allocated, so that a bar chart never holds more than 1,000 bars. A cut or refused block says so, and 5.4 states the limits, for lines too.
2. **A page filter's options must follow a write to their table.** With `options: { query: "SELECT name FROM coins" }` and no block that reads `coins`, a coin added by the agent or a pipeline is not offered until something else runs the page. `OpenPages.tablesWritten` (`internal/native/state/openpages.go`) chooses only among blocks, by `Block.Reads` (`internal/viewrun/run.go`). The page filters' answer must say what its options queries read, so that such a write reads the filters again. This also covers a write during the first run, and options that failed to load. When a filter's bound value changes with them, as a required select's first option can (5.2), the blocks that use it run again.

## Rules
- A form on an open page keeps what is typed, as today.

## Done when
- A test with 10,000 distinct rows and `series_by` on the x field, for a bar chart and for a line along text: the result stays within the limits, the block says so, and the memory allocated stays small.
- A test that a bar chart with more than 1,000 series returns at most 1,000 bars.
- A test with a page filter whose table no block reads: after a write to it, the filter offers the new option, and no block runs again.
- A test that a write which changes a required select's first option also runs the blocks that bind it.
- A test for a write that lands during the page's first run.
