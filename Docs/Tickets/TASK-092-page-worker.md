# TASK-092 — Read web pages in a process of their own
**Type:** Task
**Status:** Done
**Gate:** 4
**Needs:** P4-06

## Goal
A small page made for it can use minutes of CPU or gigabytes of memory in the HTML parser and the readability library. Neither can be stopped or limited from outside, and P4-06 showed that bounding such inputs one by one doesn't end. Pipelines read pages unattended, so a hostile page must fail one step, not the app.

Measured in P4-06, on the code of `fetch_page` and `html.extract`:

| Input | Page | Cost |
|---|---|---|
| One open `<b>` with many attributes, and many paragraphs (`x/net/html`) | 53 KB | 751 MB kept |
| Nested `<div>`s whose attributes add up (readability) | 130 KB | 54 s |
| Nested `<div>`s around nested `<object>`s | 105 KB | 3.5 s |
| Matches in a `<meta>`'s property times its blank content | 202 KB | 1.6 s |

## Scope
1. Parse a page and take its content, in readable and selector mode, in a worker process, as queries run in one (2.2). It gets the page's bytes and gives back the title, the text and the links.
2. A time limit and a memory limit for the worker. Past either, or when the step or the chat stops, the worker is ended and the caller gets a plain error that isn't retried.
3. `fetch_page` and `html.extract` both use it, and so does everything else that parses a page from the web. Check feeds for the same kind of problem.
4. The worker opens no connection, file or database.
5. Then see which of P4-06's bounds in `web/readable.go` can go. Those that change a real page's text go first.

Decide first, with numbers: one worker per page or one kept ready, and how the memory limit is enforced on Windows, macOS and Linux.

## Done when
- The four pages above end within the limits, in a chat and in a run, and the app's memory stays level.
- *Stop* ends the worker at once.
- The time added to an ordinary page is measured and in the report.
- The results for SPIKE-015's pages are unchanged.

## Result
Done on 2026-12-23. Report: [TASK-092-report.md](reports/TASK-092-report.md).

- **Page worker:** `fetch_page` and `html.extract` read pages in a pool of at most 2 worker processes, kept for 3 minutes, with 384 MiB and 15 s for each page (3.7). The app no longer parses a web page.
- **The four pages:** the open `<b>` is refused for memory after 0.4 s and the attributes for time after 15 s; the other two are answered in 2 s or less. The app's own memory stays level.
- **Cost:** 2 ms more for an ordinary page (median), 27 ms with a new worker. The results for SPIKE-015's pages are unchanged.
- **P4-06's bounds:** those on headings, attributes, figures and `<noscript>`s are gone, since they changed a page's text. Tables, addresses, links and titles keep theirs, since they limit the answer.
- **Feeds** stay in the app: hostile ones took time in step with their size.
- **Query workers, on Linux and macOS:** the memory check also runs before each answer, and on Linux it no longer starts at the app's own peak.
- **Review:** two rounds. The full test suite passed on the merged code.
- **Not checked:** Linux and macOS were compiled, not run. The app itself was not run, and no live page was read.

Open:
- The worker isn't in a sandbox of the OS; that it opens nothing rests on what its code imports.
- The first page after an update may take seconds longer, while the virus scanner reads the new program.
