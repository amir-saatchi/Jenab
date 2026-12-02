# P3-14 — The `save_link` tool
**Type:** Feature
**Status:** Done
**Gate:** 3 (Phase 3)
**Needs:** P3-11
**Requirements:** R-72

## Goal
The agent saves a source it used with `save_link(url, title, note, tags)`, and the link shows in the Links tab at once (SPEC 4.6, 8.1). P3-11 built the tab and the store; nothing calls the store's merge save yet.

## Scope
- **The tool** in `internal/tool`, next to `fetch_page`: it calls the store's `SaveLink` with `Merge` and the source `message:<id>`, so saving a URL that is there already updates it instead of failing. An empty title, note or tags keeps the old value.
- **Its result:** the link's ID and whether it was new or updated, short, as the other tools answer.
- **Undo:** the save is in the change log and undone with its turn; no approval card, since it can be undone.
- **Tool groups (8.6):** in the Web group, with `fetch_page`. Every model gets the same tool and description; check the tool list's size with the tool-index tests.
- **The project card:** "Saved links: N." already shows when N > 0 (P3-11).
- **Scenario:** a turn that fetches a page and saves it as a link, in an existing scenario set or a new one.

## Rules
- Only http, https and mailto URLs are saved by the agent; others are refused with a message, so the model can fix the call.
- No network call in the tool itself.

## Done when
- Tool tests: a new link, the same URL again (merge keeps the user's note), an unsafe URL refused, and undo of the turn.
- The scenario passes on the reference models with 3 reps, or the failures are recorded.
- The report lists the SPEC lines to change (8.1, 8.6).

## Result
Done on 2026-12-02. Report: [P3-14-report](reports/P3-14-report.md).

- **Tool:** `save_link(url, title, note, tags)` sits next to `fetch_page`, for every chat and subagent. It saves through `SaveLink` with `Merge` and the turn's message source. The save is in the change log, is undone with its turn, and updates the Links tab at once. There is no approval card and no network call, and the call can carry the turn's answer.
- **Saving again:** a URL saved already is updated. A title given replaces the title, tags are added, and a note is saved only when the link has none, so the user's note stays. The result gives the link's ID, whether it was new, and what it replaced, added and kept, from the link before and after the save.
- **Safety:** the agent saves only http and https URLs with a host, and mailto URLs. Other schemes, a missing scheme or host, a backslash, and a user name before the host are refused with a message the model can act on. The store refuses a user name or password for every link, so the user's dialog does too. Hosts stay as written.
- **Size:** the tool adds 799 characters to every tool list, or 1,054 with its `answer` argument; tests bound both.
- **Scenarios:** `scenarios/links` reads a canned page and saves it (L1), and saves a user's link again with a title (L2).
- **Live runs:** with the final code, gemini-3.5-flash-lite, mistral-large-4 and claude-haiku-5-5 each pass 6/6, every turn ending on the save in 2 requests. Before the fix, Haiku replaced the user's note in 4 of 6 runs. Haiku cost $0.0092 over all three rounds.
- **Review:** two Medium points (the user's note and tags weren't protected; userinfo URLs were accepted) and six Low ones are fixed.
