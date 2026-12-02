# P3-10 — Pages in the shell: the Pages tab, the dock and the layout per chat
**Type:** Feature
**Status:** Done
**Gate:** 3 (Phase 3)
**Needs:** P3-09, P3-03
**Requirements:** R-46, R-49

## Goal
Pages are listed in the right sidebar, open in the main area with the chat in the dock, and each chat remembers its own layout (SPEC 5.9, 5.12).

## Scope
- **Pages tab:** the list of pages (title, description), live as they change. A click opens the page in the main area with the chat in the dock, as a file does now (`kit.Split`). Saved views aren't listed.
- **Dock:** left or right, hide, resize (width saved with the side), close the page for the full chat back. Below 900 px the chat is a drawer over the page (5.12).
- **Layout per chat (5.9):** `chats.ui_state` keeps the open page or file, its filter values, the dock side and width, the right-sidebar tab and whether the chat list shows. Switching chats restores it. Opening a project opens its last active chat (Mother the first time). A new chat starts full width or with its `default_page`. The same page can be open in several chats with their own filter values. A deleted page closes and the chat goes back to full width.
- **The agent knows the open page:** opening a page or changing its filters adds a notice (3.1), e.g. `[user opened page bitcoin: from_date = 2026-07-01]`, batched as other notices are.
- **`open_page`:** the tool from P3-03 opens the page in the agent's own chat.
- **Rail and shortcuts (5.12):** while a page is open the chat list moves to the rail as tiles; *Ctrl+Tab* and *Alt+←/→* include pages.
- **Pipelines tab:** its icon stays, with an empty state until Phase 4.

## Done when
- Headless tests: open and close a page, dock side and width, restore on chat switch and after a restart, `default_page`, the notice text, `open_page`, a deleted page, the narrow drawer.

## Result
Done on 2026-12-02. Report: [P3-10-report](reports/P3-10-report.md).

- **Pages tab:** it lists the project's pages by title, with their descriptions, live as they change. A click docks the page next to the chat, with the same side, hide, resize and close controls as files. The chat becomes a drawer below 900 px. Pipelines show an empty state until Phase 4.
- **Layout per chat:** `chats.ui_state` keeps the docked page or file with its filter values, the side and width, whether the chat is hidden, the right tab and whether the chat list shows. It comes back on a chat switch, with Ctrl+Tab and Alt+←/→, and after a restart.
  - A project opens at the chat used last (Mother the first time).
  - A new chat starts full width or with its `default_page`.
  - The same page can be open in several chats with their own filters.
  - A deleted page closes everywhere and leaves the history.
  - Layouts save 300 ms after the last change and at once on close or quit; a failed save is retried after 1, 5 and 30 s, then every 30 s. An archived chat is never the one a project opens at.
- **Notices:** opening a page or changing its filters tells the chat's agent once, with the bound values (`[user opened page bitcoin: from_date = 2026-07-01]`). The notice is cleaned and bounded, sent before the next message and dropped when the page closes.
- **`open_page`:** it docks the page at once only next to the agent's chat, when that chat is shown, the turn was started by the user there and is trusted, it is the turn's first, and no user file is docked. Otherwise its chip docks it, and the result says which.
- **Tests:** headless tests cover each Done-when item in light and dark, with Persian text.
- **Left for later:** `go test -count=2 ./internal/agent/` crashes in a second synctest bubble (a DNS lookup); `-count=1` passes.
- **Review:** six Medium points are fixed: quit lost saves; a background `open_page` changed the shown chat, as did one with no chat shown; auto-docking was too wide; notices were late or stale; and notice text could be spoofed. Ten Low ones are fixed too. A second round fixed an archived chat reopening at start and finished the archive, retry and notice-text fixes.
