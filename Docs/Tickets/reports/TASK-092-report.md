# TASK-092 report: read web pages in a process of their own

## What was built

**A page worker** (`internal/pageworker`). `fetch_page` and `html.extract` give a page's bytes to a worker, which is the app's own executable started again with `--page-worker`, and get back its title, text and links. The app itself no longer parses a web page. A program that never calls `IfWorker` gets an error; there is no quiet fallback to reading in the app.

| Limit | Value | Why |
|---|---|---|
| Memory, hard | 384 MiB committed | The largest real page tried needs 183 MiB; a 5 MB table 226–283 MiB |
| Memory, soft (Go's collector) | 320 MiB | Garbage alone then doesn't reach the hard limit |
| Time | 15 s, from when a worker has the page | The slowest real page takes 1.1 s |

All three are in `internal/pageworker/limits.go`.

- **Pool:** one for the whole app, at most 2 workers, kept for 3 minutes. One is started when a page's request goes out, so it is ready when the page arrives.
- **Replaced** after anything but a page that was read: a panic, a broken frame, an answer over 32 MB, HTML the parser refuses, a selector that takes too long, a limit. A stop or time limit that comes at the same moment as the page's answer ends the worker too, before another page can get it.
- **Stop** (chat, run, app quit) returns at once and ends the worker, also while it reads, while it waits for a worker and while the process is still being made.
- **Waiting:** two hostile pages can hold both workers for 15 s. The next page waits as long as its caller allows. If that runs out, the error says so: "fetch_page timed out after 1s: the page waited 1s while other pages were being read". In a run: "the step took longer than its timeout (1s): the page waited …". Once a worker is free, pages are read again.
- **Errors** are plain and quote nothing of the page: "reading the page took more than 15s, the most one page gets, so it was stopped", and the same for 384 MiB. A run doesn't try such a page again. A worker that can't be *started* is tried again, since that says nothing about the page.
- **What a worker gets:** none of the app's environment (Windows adds `SYSTEMROOT`). Its stderr goes nowhere, and a panic's text is dropped, since both may hold the page's text. On Windows its job refuses to let it start a process.

**The parsing code** moved from `internal/web` to `internal/webpage`. A test checks that it and the worker's own code import nothing that opens a connection, file or database. The readability library itself imports `net/http`, for a function that isn't called.

**The process code** of the query worker moved to `internal/proc` (a commit of its own); both workers use it.

**Feeds and search results** stay in the app. 12 hostile feed shapes at 2.5 and 5 MB took time in step with their size: at most 0.86 s and 476 MB allocated in total. Search results are only split into tokens; I read that code and didn't measure it.

**Bounds that went** (a commit of its own), because they changed a page's text and copied what the library does:
- headings made `<h3>` when the title times the headings was large;
- attributes per element, pictures named by a `<figure>`'s attributes, and long or nested `<noscript>`s.

**Bounds that stay**, since they limit the size of the answer: tables, address cost, `MaxBase`, `MaxLinks`, `MaxLinkURL`, link texts and titles. The address cost now skips the text of a `<noscript>` unless that is a single picture, the only kind the readability library puts into the page. Otherwise a page with a lot of such text would have lost its relative links' addresses, now that long `<noscript>`s stay in.

**Changed for the query workers too, on Linux:** the memory watchdog of both workers reads the peak from `/proc/self/status` (`VmHWM`) instead of `getrusage`. Linux carries getrusage's value over an exec, and Go's children share the app's memory until then. So a new worker could start at the app's own peak: once the app had been over a worker's cap, every worker would have ended at once as over its limit. macOS keeps `getrusage`. On both systems a query worker, like a page worker, now also checks its peak before it writes an answer.

**`jenab-scenarios`** calls `IfWorker` too, since its runs use the real tools.

## Measured

On one Windows PC. It is about three times as fast as the one P4-06 was measured on.

**The ticket's pages**

| Page | Before, in the app | Now, in a chat | Now, in a run |
|---|---|---|---|
| An open `<b>` | 0.35 s, 797 MB allocated | refused for memory, 0.4 s | refused for memory, 0.5 s |
| Attributes in nested `<div>`s | 19.3 s, 428 MB | refused for time, 15.2 s | refused for time, 15.1 s |
| Nested `<object>`s (100) | 1.3 s, 2,060 MB | answered, 1.5 s | answered, 2.0 s |
| A `<meta>`'s property (100 KB) | 0.5 s | answered, 0.8 s | answered, 0.7 s |

- A `<meta>` of 700 KB took 26 s and 4 GB before; now it is refused at 15 s.
- The app itself allocated 0–2 MB for each page. The tests fail if it allocates more than 64 MB for all of them in a chat, or 128 MB in a run (that test also opens four projects).

**Time added to an ordinary page** (35 pages of SPIKE-015, median of 5 reads; a new worker once)

| | Median | Most |
|---|---|---|
| Kept worker | +2.0 ms | +55 ms (5 MB HTML standard) |
| New worker | +27 ms | +78 ms |

**Results for SPIKE-015's pages:** the 35 pages in 3 modes (fetch_page, html.extract readable, html.extract with a selector) give 105 answers. They are the same with main's code (a5bedf6), in the worker, after the bounds went, and after the change to the address cost.

**The 22 hostile pages of the removed bounds**, with the real limits: 17 answered in 2 ms to 9.5 s; 5 refused at 15 s (a 30 KB title with 6,000 headings, in five forms). None reached the memory limit. A 23rd, 400 nested `<noscript>`s around 1.9 MB of text, was added with the address cost's change: refused at 15 s. The committed test runs them with a limit of 2 s, to stay short.

**A slow start:** a newly built program can take seconds to load while the disk and the virus scanner are busy: 4.3 s was traced, against the usual 0.1 s, and one test run took 18.5 s. I didn't trace that run, but this fits it. The page's 15 s don't run during the start; the start has 30 s of its own, and Stop doesn't wait for it. So the first page after an update may be slow once.

## Checks

- Build, vet, `vet -tags bench ./cmd/...`, vet for Linux and macOS of the touched packages and their main users, gofmt, `jenab-scenarios check scenarios`: clean.
- Tests of the touched packages and of everything that imports them: all 35 packages with tests pass.
- 18 fixes taken out one at a time, and the test meant for each fails. One wasn't caught at first (the memory limit doubled); there is an exact test for it now.
- The late stop: a test holds the stop, or the time limit, up while the answer comes, so it fails every time without the fix. A stress test that stops pages at random moments never met the fault, even without the fix (384 rounds in 25 s), so it isn't in the suite. The fix for the same case of a worker that starts too slowly has no test.
- Relative links next to 5 MB of `<noscript>` text, in four forms: all lose their address without the change to the address cost, and none with it.
- The real `Jenab.exe`, started with `--page-worker` and no input, says it is ready and exits without opening anything.

## Not checked

- **Linux and macOS** were only vetted, not run. The memory limit there is a watchdog in the worker that checks every 20 ms, so a page can go over it for a moment. The worker also checks once before it writes each answer, so that the limit is never counted against the next page or query. That check does nothing on Windows: only its comparison is tested, and where it is called is compiled and vetted. The peak from `/proc/self/status` was compiled, and its parsing tested on Windows, but never read on Linux. That macOS starts `getrusage`'s peak anew for a new program is my understanding, not checked. Nothing there keeps the worker from starting a process.
- `fetch_page` and `html.extract` were tested with the test programs, not in the running app with its window.
- The worker isn't in a sandbox: that it opens no connection or file rests on what the code imports, not on the OS. On Linux it reads its own `/proc/self/status`.
- No live web page was read.

## For the docs

- **SPEC 3.7, Size:** replace "Before the readability library runs, Go also bounds … until TASK-092 (P4-06)" with: "Go also bounds the addresses written out for relative links; a page address over 2 KB without its query isn't used for them. The page is parsed and read in a **page worker**: the app's own executable, started again, without the app's environment, which opens no connection, file or database (on Linux it reads its own `/proc/self/status`). The app has up to 2, stopped after 3 minutes idle. A page may take 384 MiB and 15 s, counted from when a worker has it. Past either, or when the chat or step stops, the worker is ended. The error is plain, and a run doesn't try the page again. A page whose caller's time ran out while it waited for a worker says so."
- **SPEC 2.2:** the process code (`internal/proc`) is shared by the query worker and the page worker. On Linux the watchdog reads the peak (`VmHWM`) from `/proc/self/status`.
- **Where the MCP bridge branches off in `main()`** ("right after the query-worker check"): it is now after the query-worker and page-worker checks.
- **Code outline:** `internal/webpage` (a page's title, text and links; opens nothing), `internal/pageworker` (the pool and the worker), `internal/proc` (capped worker processes), `internal/webpage/webpagetest` (the hostile pages). `internal/web` keeps the requests, feeds and search.
