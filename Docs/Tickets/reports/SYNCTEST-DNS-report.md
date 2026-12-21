# synctest DNS crash in internal/agent

## The crash

`go test ./internal/agent/` could die with

```
fatal error: select on synctest channel from outside bubble

goroutine 57956 [running, synctest bubble 120]:
net.acquireThread(...)
	C:/Program Files/Go/src/net/net.go:815
net.(*Resolver).lookupIP.func1()
	C:/Program Files/Go/src/net/lookup_windows.go:109
net.(*Resolver).lookupIP.func2()
	C:/Program Files/Go/src/net/lookup_windows.go:165
created by net.(*Resolver).lookupIP in goroutine 57955
	C:/Program Files/Go/src/net/lookup_windows.go:164
```

Reproduced on main (a5bdeb7, Go 1.27.3, Windows) with
`GOMEMLIMIT=1500MiB agent.test -test.count=5` next to `store.test -test.count=3`:
3 of 3 runs crashed. It isn't load: the test alone,
`-test.run '^TestFetchPageAsksForTheHost$' -test.count=2`, crashed 3 of 3 times,
always on the second run.

## The cause

`TestFetchPageAsksForTheHost` (internal/agent/approve_test.go) runs inside
`synctest.Test` with `web.NewClient(web.Options{})`, so its resolver is
`net.DefaultResolver`. The fetch_page preflight calls `web.Client.Private`
for `example.com`, which resolves the name through the real DNS.

On Windows that lookup goes through `net.acquireThread`, which makes the
package-level `threadLimit` channel once, on first use. Made inside a
bubble, the channel belongs to that bubble. The next real lookup in the
process, here from the next run's bubble, selects on it from outside its
bubble, and the runtime stops the process.

So it needs two real lookups in one test process, the first inside a bubble.
That is why a default `go test` run (count 1) usually passed and `-count` > 1,
as in the load runs, crashed. The test also reached the real DNS, which no
test should.

The product code already has the seam: `web.Options.Resolver` (nil means
`net.DefaultResolver`). No product code changed.

## The fix

- internal/agent/private_test.go: `testWeb(names lookup)`, a web client
  that resolves only the names it is given, with the fake `lookup` resolver
  the private-network tests already use. Its comment says why.
- `TestFetchPageAsksForTheHost` uses
  `testWeb(lookup{"example.com": "203.0.113.7"})`: a public address
  (TEST-NET-3), as the real name is, so the preflight still asks the host
  card. The test checks the same things.
- The other agent tests that built a client with the real resolver
  (`TestAnswerSaveLinkWithoutInsert`, `TestBlockOneBuiltin`,
  `TestMemoryEditAfterUntrusted`) use `testWeb(nil)`. They do no lookups
  today; this keeps a future fetch in them off the real DNS.
- internal/tool/page_test.go: `TestFetchPagePreflight` looked up
  `news.example.com` for real too. Not in a bubble, so no crash, but it
  touched the network; it now uses the package's fake `resolver`, with the
  name at a public address.

No other bubbled test package (lifecycle, limit, llmstep, project, provider,
store, tool) builds a client or resolves a name; their URLs are strings for
fake providers. `web.NewClient(web.Options{})` is left in two tests that
don't resolve: tool_test.go (registers the tools) and cmd/jenab-fakesite
(fetches 127.0.0.1 only).

## Checks

- Before: the single-test repro above crashed 3/3. After: the four changed
  agent tests at `-count=5` and `TestFetchPagePreflight` at `-count=3` pass.
- Load: the fixed agent test binary, 4 runs of `-test.count=5` (20 package
  runs), with `store.test -test.count=3` looping alongside and
  `GOMEMLIMIT=1500MiB`: all pass, no crash (253 to 347 s a run). The same
  setup on main crashed 3 of 3 runs.
- `go test -p 2 -short ./...`: every package passes.
- `go build ./...`, `go vet ./...`, `go vet -tags bench ./cmd/...`,
  `GOOS=linux go vet ./internal/agent/ ./internal/tool/`: clean.
- gofmt: the changed files are clean.

GOPROXY=off throughout; no new dependencies, no network calls.
