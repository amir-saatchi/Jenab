# TIMING-TESTS report: two load-sensitive tests

**Base:** `main` at a1a901d. **Branch:** `claude/nice-wescoff-fefdb6`.
**Model requests:** none. **Network:** none. Only test files changed.

Both tests failed once during `go test -p 2 -short ./...` and passed alone. Each had a wall-clock limit that is far above what the work takes on a quiet machine, but a loaded machine missed it.

## TestAnalyticQueries (internal/sqlworker)

**Cause.** Each of the five queries ran under a 10 s context. That context also covers the worker's start, since every query gets a new pool. On a quiet machine, a query and its start take 0.3–1.2 s (moving averages is the slowest). Under the full suite, with packages building and other tests running at the same time, one took more than 10 s. The test never checked the time: it only logs it. So the deadline was the only thing that could fail, and it measured the machine's load, not the query.

**Fix.**
- The deadline is now 1 minute. It is only there to stop a query that hangs, and the comment says so. `BenchmarkAnalytic` is where the time is measured.
- The test now checks the work instead. Each query has its expected column and row counts on the fixed 50 × 2000 data: 6/100000, 7/198, 4/45, 5/50 and 24/2000. It also checks that `Cut` is set exactly when there are more than 100 rows. Before this, a query that returned the wrong shape still passed.

## TestAgentQueryPrepareCost (internal/store)

**Cause.** The test had two wall-clock bounds:
- **100 ms** for the layer 1 refusals. They are in-process and take about 1 ms.
- **1 s** for the two queries the budget lets through, which run in the warm worker with the view's 2 s deadline. They take 5–35 ms.

Under the same load I measured at most 1.5 ms for the first bound and 33 ms for the second. Neither came close, so I could not tell which bound missed in the original failure. Both are wall clock on a busy machine. A stall of 100 ms is enough to miss the first one.

**Fix.** The time bounds are the point of the test, so they now run only without `-short`, with their numbers unchanged (100 ms, 1 s, and the 2 s view deadline). The test's comment says so. With `-short`, the test checks the work instead:
- **Refusals:** a refusal at layer 1 already means SQLite never prepared the text. Layer 1 runs before SQLite, both in the store and in the worker. The test now also swaps in a closed `sqlworker.Pool` for these queries, so any query that reaches a worker gets `ErrClosed` instead of a refusal. This shows that the store refuses the query on its own, with no worker round trip. That round trip is what the 100 ms bound stood for.
- **Queries the budget lets through:** they run, and their results are now checked (`cteChain(100)` gives 1, `cteDoubling(8)` gives 256). With `-short`, their deadline is 1 minute, only to stop a hang.

**Review fix (L1):** the closed pool is swapped in, and `t.Cleanup` is registered right after the swap to put the live pool back. If the loop stops the test, the project's own cleanup still closes the live pool. Cleanups run last-in-first-out, so this one runs before the project closes. The closed pool needs no second Close, and the comment says so.

**Tried, didn't use:** counting the instructions in the program SQLite builds (`EXPLAIN`), as a measure of what a prepare costs. It doesn't track the cost: `cteChain(100)` and `cteChain(300)` both build 12 instructions, because the cost is in copying the parse tree, not in the program. Fake clocks and `synctest` don't help either. The time is spent in SQLite, in a worker process.

## How I checked

All runs used `GOPROXY=off GOMEMLIMIT=1500MiB`, with at most two test binaries at a time.

- **Before the fix**, each test ran 20 times next to another package's tests (`go test -count=3` of `./internal/store/` or `./internal/sqlworker/`). Both passed 20 out of 20, so I did not reproduce the failure. The measured timings are the ones given above.
- **After the fix**, under the same load:
  - `TestAnalyticQueries`: 20 out of 20 passed.
  - `TestAgentQueryPrepareCost` with `-short`: 20 out of 20 passed.
  - `TestAgentQueryPrepareCost` without `-short`, with the time bounds: 20 out of 20 passed.
- **Mutation checks:**
  - With the store's `sqlguard.Check` turned off, `-short` fails: "database is closed, want layer 1".
  - With a wrong row count for one analytic query, the test fails: "drawdowns: … want 5, 51".
  - Both changes were reverted.
- **Whole repo:** `go build ./...` and `go vet ./...` are clean. `go test -p 2 -short ./...` passed: 59 packages ok, none failed. This was true both before and after the review fixes. gofmt is clean on the changed files.

## TestBudgetBoundsPrepare (internal/sqlguard), from the review (L2)

**Cause.** The test had the same kind of check: each of the eight dearest shapes the budget lets through had to prepare within 300 ms of wall clock, even with `-short`. The dearest takes about 12 ms on a quiet machine. It hadn't failed yet, but a loaded run could miss the bound in the same way.

**Fix.**
- The 300 ms bound now runs only without `-short`.
- In every run, the test counts the work: the small allocations SQLite makes to prepare each shape. The driver's `sqlite3_db_status` lookaside counters report them (`DBStatusLookasideHit`, `MissSize` and `MissFull` together).
- **The count is deterministic:** repeated runs give the same number. It also follows the cost. In `cteDoubling(n)`, each level doubles both the count and the time: 8,857, 17,596, 35,039, 69,890 and 139,557 allocations for n = 8–12.
- **The bound:** the dearest allowed shape (`cteChain(100)` plus 18 `UNION ALL`s) makes 25,863 allocations, and the bound is 50,000. The test also checks that `cteDoubling(11)`, which the budget refuses, makes more than 50,000. That shows the measure can tell a cheap prepare from a dear one.
- **SQLite updates:** an update that changes the counts fails this test, and the comment says to recheck the times, then the bound.
- **What the count misses:** a CTE chain's cost is mostly name lookups, not allocations. `cteChain(1000)` makes 23,000 allocations but takes 47 ms. The budget's limit of 100 CTEs covers that case, and `TestCheck` tests that limit.

**Checked.**
- 20 out of 20 passed under load, both with and without `-short`.
- With the bound lowered to 20,000, the test fails: "25863 allocations, want 1 to 20000". I restored the bound.
