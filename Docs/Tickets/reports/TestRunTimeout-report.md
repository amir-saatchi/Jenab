# TestRunTimeout: flaky under load

## Cause

`run.play` (internal/scenario/run.go) starts the run's clock before the
setup: temp folder, registry, project, settings and the imported history.
`TestRunTimeout` gives each run 2 s and expects it to hang at the fake's
last reply. With nothing else running, setup takes about 70 to 130 ms. In a
full `go test -p 2 -short ./...` run, other heavy packages slowed it past
2 s, so the deadline hit during setup. The run was still reported as
"took longer than 2s" (that check passed), but the refresh never reached the
model, so the call count check failed with `0 calls`.

## Fix (test only)

Each case runs in a loop that starts at 2 s:

- Every attempt still asserts the timeout error ("took longer than
  <limit>", not passed, one error in the summary) and that the run ended
  soon after its limit. So a deadline during setup must also be reported
  correctly.
- If the fake got all its replies, the case reached its hang point and
  passes.
- If it got fewer, the time ran out before that point (setup was slow). The
  attempt is logged and run again with twice the limit, up to 16 s.
- More calls than replies, or still not reached at 16 s, fails the test.

The test still checks the same things: a hang in a turn, while waiting for
a message, and in a refresh's map or merge ends with the timeout error, and
the run's model calls are the scripted ones. It never passes unless the case
really hung where it meant to. With no load it costs nothing extra (about
8 s, as before). The limit only grows when the test can show that setup
used it up. That is why this is not a plain raise of the limit. Other
options needed production changes: a test hook to start the clock later, or
a clock that skips setup, which would change what `Timeout` bounds.

## Results

- Retry path: with the first limit set to 1 ms for one run (not committed),
  every case retried from 1 ms to 64 ms and passed at 128 ms. Every early
  attempt that ran out during setup still reported "took longer than".
- 10 runs in a row of `TestRunTimeout`, alongside
  `go test -p 2 -short -count=1 ./...`: 10/10 passed, about 8.1 to 8.5 s
  each. The load in these runs did not slow setup past 2 s, so none needed
  a retry.
- That full suite run itself: exit 0, 52 packages ok, none failed
  (internal/scenario included).
- `go build ./...`, `go vet ./...`: clean. gofmt on the staged (LF) content:
  clean.

All with GOPROXY=off, GOMEMLIMIT=1500MiB, -p 2.
