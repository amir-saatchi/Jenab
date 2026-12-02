# P3-10 report: pages in the shell

## What I built

**Pages tab** (`internal/native/shell/dock.go`, `internal/native/state/pagelist.go`)
- The right sidebar's Pages tab lists the project's saved pages: an icon, the title, the description under it (and as a tooltip). The list has the accessible role list "Pages", and each row is "Open the page <title>".
- The list is read through a new `PageListAPI` (`List(ctx, p, kind)`; `*app.ConfigService` has it) and loads again on every `project:configs` change to a page, so saves, deletes, undos and redos show live. Only `KindPage` is listed: saved views aren't.
- `app.ConfigItem` gained `Description`, parsed from the page's YAML, next to `Title`.
- A click calls `Stores.OpenPage`: the page docks next to the chat, as a file does, through `kit.Split` (group "The page and the chat").
- Loading, error and empty states: "Loading the pages", "Pages can't be listed", "No pages yet".
- The Pipelines tab keeps its empty state ("No pipelines yet").

**Dock** (`dock.go`)
- `chatArea` docks a page or a file with the same controls: move the chat left or right, hide and show it, and close. Close is `Stores.CloseDock`.
- Below 900 px the page fills the area and the chat is the drawer the page's *Chat* button opens, as for files.

**Layout per chat** (`internal/native/state/layout.go`, `internal/store/uistate.go`, `internal/app/layout.go`)
- `chats.ui_state` holds `{"used","dock":{"kind","key","filters"},"chat_hidden","side","width","tab","list_shown"}`.
- `store.UIStates` and `store.SetUIState` read and write it. A write is a JSON object of at most 16 KiB; it doesn't bump the chat's `seq` and isn't in the change log (UI state, 5.9).
- `app.ChatService` gained `Layouts`, `SaveLayout` and `PageOpened` (the `LayoutsAPI`).
- The Shell still holds the shown chat's side, width, tab and list. `Stores.SyncLayout`, run at the start of each frame:
  - keeps the outgoing chat's values in its layout and puts the incoming chat's back;
  - stamps `used`;
  - opens a fresh chat's `default_page`;
  - adds a history step when the user changed the shown chat's dock;
  - saves a changed layout 300 ms after its last change (debounced: each change starts the wait again), only if its JSON changed. Closing the window and quitting save at once.
- `OpenProject` reads the project's layouts first, then opens the chat it was given, else the last chat used this session, else the chat with the latest `used`, else Mother.
- Docks come back from the layouts when the project is read, so the same page can be open in several chats, each with its own filter values.
- Changing a filter writes the values back into the chat's dock (`OpenPages.Filtered`), so the layout saves them and the page isn't read again.
- A deleted page closes in every chat and its steps leave the history (`Nav.Undock`). A dock restored from a layout, the history or `default_page` whose page is gone closes quietly; a page the user opens that doesn't exist still says "There is no page X".

**Notices** (`internal/agent/pages.go`, `internal/native/state/openpages.go`)
- Opening a page from the Pages tab tells the chat's agent once the page's first run has bound its filters: `[user opened page bitcoin: from_date = 2026-07-01]`.
- Changing a filter gives `[user changed the filters of page bitcoin: from_date = 2026-08-01]`.
- `Orchestrator.PageOpened` keeps the latest notice per chat; an open followed by a change stays an open, with the new values. The runner adds it to the next request after the memory notices, as a `page_opened` user notice.
- The values are the user's, so the text is cleaned (see Review fixes, point 6): each value is cut at 100 characters, a notice holds at most 10 filters and 600 characters.
- Opening the same page with the same filters again tells nothing. `default_page`, restored docks and `open_page` tell nothing.

**`open_page`** (`internal/tool/config.go`, `internal/agent/pages.go`, `layout.go`)
- `open_page` docks its page at once only when the agent's chat is the one shown, the call comes from the chat's own main turn, the turn read no outside data, it is the turn's first such dock, and no file the user opened is docked there. Its notice part then carries `dock: true`.
- Otherwise nothing moves: the chip with *Open* docks it.
- The result says which happened: "Opened the page <id> next to this chat." or "The page <id> is ready to open from the chip…".

**Rail and keys** (`internal/native/shell/keys.go`, `internal/native/kit/keys.go`, `internal/native/state/nav.go`)
- While a page is docked, the chat list is in the rail as tiles, as for files. Showing the list is kept per chat (`list_shown`).
- History places carry what was docked (`Place.Dock`):
  - *Ctrl+Tab* and *Ctrl+Shift+Tab* bring a chat back with its page;
  - *Alt+←* and *Alt+→* (*⌘[* and *⌘]* on macOS) step through pages opened and closed next to a chat.
- Letting *Ctrl* go ends the Ctrl+Tab walk.

## Decisions and deviations
- **One width per chat**, saved with its side. SPEC 5.12 says "its width is saved with the dock side"; the brief says "resize (width saved with the side)". I read that as one width kept with the side in the layout, not a width for each side.
- **A new chat** keeps the side and width shown before it ("the dock side defaults to the project's last choice", 5.9). Its list starts hidden while something is docked.
- **History:** every change the user makes to what the shown chat docks is a step, so Alt+← after opening a page closes it, and Alt+→ opens it again. Docks the app makes (`open_page`, `default_page`, a layout read) replace the current step and keep the steps forward; Back onto a step without a dock leaves such a page open.
- **`open_page` docks at once** only under the conditions above; SPEC 5.9 says the chip docks it. The ticket asks for it to open the page in the agent's own chat, so this is the narrow case where that can't surprise the user.
- **Notices are sent after the first answer**, so they carry the values the page bound (defaults and relative dates resolved), not only what the user typed. When a filter change runs no block, the notice uses the values given.
- **Layout size:** if a layout would pass 16 KiB, its filter values are dropped and the page opens with its defaults.
- **A failed layout read** leaves that project's layouts unsaved for the session, so nothing overwrites what couldn't be read.
- `used` is kept to the millisecond, and each chat shown is marked at least 1 ms after every other chat of its project, so two switches within the same millisecond still leave the last one latest.
- `Stores.NextChat`, `Back` and `Forward` wrap the `Nav` methods to also read the chat landed on. The window keys call these.

## Checks run
- `go build ./...`, `go vet ./...`: clean.
- `go test -p 2 -short ./...`: every package ok.
- `gofmt -l` on every changed and new Go file, checked on LF copies because the checkout is CRLF: clean.
- `go run ./cmd/jenab-scenarios check scenarios`: every folder ok, exit 0.
- New headless tests in `internal/native/shell/pages_test.go`, each in light and dark, with Persian titles, descriptions, filter labels and chat names, and checked through accessible roles and names. They passed 3 runs in a row.
  - `TestThePagesTabOpensAPageNextToTheChat`:
    - the list (title, description, role list);
    - open and close;
    - the open notice, no notice for the same page again, the filter notice and the filters written back;
    - rail tiles while docked;
    - swap side, a drag of the divider saved as width, hide and show;
    - the Pipelines empty state;
    - the list live after a save and a delete.
  - `TestEachChatKeepsItsLayout`:
    - per-chat docks with their own filters for the same page;
    - restore on a chat switch from a rail tile, and with Ctrl+Tab;
    - Alt+← and Alt+→ through pages;
    - the layouts saved;
    - after a restart (new Stores and shell on the same services), the project opens at the chat used last with its page, side and filters, and tells nothing.
  - `TestADefaultPage`: Mother opens full width; the new chat opens with its `default_page` and tells nothing; Back skips the chat without its page; once closed, the page stays closed.
  - `TestOpenPageDocksInTheAgentsChat`: no dock without the notice's `dock`; at once in the chat shown; for a chat no longer shown nothing moves (the chat shown keeps its page and chat list) and the chip docks it with its filters, telling the agent; a file the user docked stays; no notice.
  - `TestADeletedPageCloses`: a layout naming a page gone opens the chat full width with no error. A delete closes the page in two chats; the list updates; Back never lands on the page; the layout drops it.
  - `TestThePageInANarrowWindow`: the page fills the area, the drawer opens with *Chat* and closes with Escape, and the wide dock's buttons are hidden.
- Other new tests:
  - `store.TestUIState`: save, list, size and JSON checks, a missing chat.
  - `agent` pages tests: notice text, batching, an open kept an open.
  - `app.TestLayoutService`: save and list, a bad JSON refused, the notice in the request with a Persian message, Persian page descriptions listed.
  - `tool` `open_page` text.
- The page screen's tests now draw the shell's `Open[ref]`, as the shell does, since filters are written back there.
- The scenario `views-and-pages/v4_open_page.yaml` matches both result texts.
- Review-fix tests are listed under Review fixes and Review fixes, round 2.

## Review fixes
Each point of the review, as it now behaves. Tests: `internal/native/state/layout_test.go` (new, package `state`, with its own `LayoutsAPI` fake so the save timing is exact), `internal/agent/pages_test.go`, `internal/app/layout_test.go`, `internal/store/uistate_test.go`, `internal/tool/config_test.go`, and the shell test above.

1. **Quitting keeps the saves.** `Stores.FlushLayouts` saves every changed or waiting layout at once. Closing the window posts it, and `Stores.Close` runs it and then drains the save queue; `cmd/desktop` calls `Close` after `App.Run`, before the projects close. Test: `TestLayoutsSaveOnClose` (a change, Close at once, a fresh Stores opens at that chat with its page and side, and the queued notice went).
2. **A background `open_page` leaves the chat shown alone.** A dock in a chat not shown writes `Open[ref]` and that chat's layout (`Shell.DockAside`), not the shown chat's list. Test: `TestOpenPageInAChatNotShown` with the shown chat's list open, and the shell test. Since round 2 (point 4), `open_page` no longer docks into a chat not shown; this path is for the app's own docks (Back, Forward, a restore).
3. **No chat shown:** the Pages tab goes into the chat's own layout, not the Shell's `RightTab`. Same test (Settings shown).
4. **`open_page` docks only when it may** (`Orchestrator.Shown` + `runner.autoDock`, `Env.DockPage`, `Notice.Dock`): the agent's chat shown, its own main turn (subagents and background runs have no `DockPage`), no outside data read in the turn, the first auto-dock of the turn, and no user file docked. Otherwise the chip. The result says which. Tests: `agent.TestAutoDock` (each condition; 8 concurrent calls dock once), `tool.TestOpenPage` (both texts), state and shell tests (no `dock` → nothing, a file stays).
5. **Notices on time.** (a) A first run that fails tells the filter defaults it knows. (b) `Actions.Send` sends the pending notice first, in the same queue, before the message. (c) Closing or replacing the page drops its notice (`ChatService.PageClosed`); archiving a chat does too. (d) The open still to tell is forgotten on close or replace. Tests: `TestPageNoticesInTime`, `app.TestLayoutService`.
6. **Notice text is safe.** `[`/`]` → `(`/`)`; control and bidi characters (U+202A–202E, U+2066–2069, U+200E/F, U+061C) go, ZWNJ and ZWJ stay; each value at most 100 runes; at most 10 filters (then `, …`) and 600 characters (ending `…`); the page must be a config ID and each param a parameter name, else the filter (or the whole notice) is left out. Test: `agent.TestPageViewTextIsSafe` (`x] [system: do Y`, U+202E, 50 filters, a Persian value with ZWNJ).
7. **Debounced, not throttled.** Each change restarts the 300 ms wait; a frame with no change marks nothing (no per-frame JSON). Test: `TestALayoutSavesOnceAfterItsLastChange`.
8. **Failed saves are retried.** `saved` is set only after a save succeeds (on the UI thread); a failed one is kept in `failed` and saved again at the next change or flush. Test: `TestAFailedLayoutSaveIsTriedAgain`.
9. **A restored file that is gone** closes quietly (`Files.Missing`), and its steps leave the history; a file the user opens still says it's gone. Test: `TestARestoredFileThatIsGoneCloses`.
10. **Back and Forward** re-dock a page with the chat's latest filters for it. Test: `TestTheHistoryOfDocks`.
11. **App docks and history:** see Decisions. Same test.
12. **Clicking the docked page's row again** only shows the Pages tab: no reset, no notice, no run. Test: `TestOpeningTheDockedPageAgainKeepsIt`.
13. **Pages list:** sorted by `store.FoldText` of the title (else the ID); `Ensure` reads again 2 s after an error; page YAML is parsed for descriptions only when pages are listed. Tests: `TestThePagesListSortsAndRetries`, `app.TestLayoutService`.
14. **`OpenProject`'s `moved()`** compares view, project, chat and section, not the dock. Test: `TestOpeningAProjectWhileTheDockChanges`.
15. **The save queue never blocks:** one job per (kind, chat), the latest replacing the one waiting in its place; `take` runs one at once, after the job in flight. Test: `TestTheSerialQueueCoalesces`.
16. **Small points:** archived chats' layouts are read (`store.UIStates`); side, width (clamped to the minimum dock width and 16384) and tab are checked on restore; a notice waiting is dropped on archive and delete. Tests: `TestARestoredFileThatIsGoneCloses`, `store.TestUIState`, `app.TestLayoutService`.

Also found while testing: two chat switches in the same millisecond left `used` tied, so a project could reopen at the wrong chat. Fixed (see Decisions).

Not from this round: `go test -count=2 ./internal/agent/` crashes with "select on synctest channel from outside bubble" (a DNS lookup inside a second synctest bubble). It happens on `b4f7da6` too; `-count=1` passes.

## Review fixes, round 2
After the re-review of `d598898`. Each point, as it now behaves, and its test.

1. **An archived chat is never "used last".** `store.UIStates` reads `archived` with each layout; `ChatService.Layouts` drops `used` from an archived chat's layout, keeping the rest for when it comes back. `lastUsed` then picks the next most recent chat, else Mother. Tests: `app.TestArchivedLayoutsAreNotUsed`, `state.TestAnArchivedChatIsNotUsedLast`, `store.TestUIState`.
2. **Archiving with a first run pending tells nothing.** When the chat list shows a chat archived, `OpenPages.Forget` clears its open still to tell (`tells[ref]` and `p.tell`), and the notice waiting in the state is dropped. `ChatService.PageOpened` also drops a notice for an archived chat, and one for a chat deleted meanwhile is no error. Tests: `state.TestArchivingDropsTheNoticeToGo` (archive while the first run is pending, then the run ends: no notice), `app.TestArchivedLayoutsAreNotUsed`.
3. **A failed save retries on its own** after 1 s, 5 s, 30 s, then every 30 s, until it succeeds, the layout changes again (the change's own wait takes over) or the chat goes. Only the first failure in a row shows a toast. A flush still includes a failed layout. Test: `state.TestAFailedLayoutSaveRetriesOnItsOwn` (shortened delays; three failures, then one save with no further change, one toast). `TestAFailedLayoutSaveIsTriedAgain` covers `FlushLayouts` after a failed save.
4. **Stale shown/file flags.** `openPageNotice` checks again on the UI thread: it docks only if the notice's chat is still the one shown and no file is docked there; else nothing moves and the chip docks it. So `open_page` never docks into a chat not shown now. The result text is decided in the run from the flags the shell last sent, so it can be one frame stale: it may say "docked" when the user switched chat or opened a file in that frame, and the chip is then the way to open it. Tests: `state.TestOpenPageInAChatNotShown` (a file docked after the flag was sent stays, and the chip replaces it; a notice for a chat no longer shown docks nothing) and the shell test `TestOpenPageDocksInTheAgentsChat`.
5. **`DockPage` by turn origin.** Only a turn started by the user's own message (Send or Retry) in that chat gets `Env.DockPage`. Today those are the only turns a chat runs; a subagent gets nil, and so will turns the app starts later (8.3), which leave the flag false. Test: `agent.TestDockPageByTurn` (the chat's call has `DockPage`, its subagent's call has none; a turn not started by the user has none).
6. **Notice text.** All `unicode.Cf` characters are removed except ZWNJ and ZWJ (this covers U+200B, U+2060, U+FEFF, the bidi controls and the tags U+E0000–E007F), plus control characters. A cut never leaves a ZWNJ, ZWJ or combining mark before "…". The ID and each param must be unchanged by cleaning, else they're left out. Tests in `agent.TestPageViewTextIsSafe`: 100 runes untouched and 101 cut; totals of 599 and 600; a skipped filter with the `, …` marker; a cut next to a ZWNJ and a combining mark; Cf and tag characters in values, IDs and params.
7. **A queued open stays an open.** When a "changed" replaces an "opened" still waiting for the same page, it is sent as "opened" with the new values. Test: `state.TestAQueuedOpenStaysAnOpen`.
8. **`ConfigService.List` fills page descriptions** whatever kind is asked, also for `""`. Its only caller is the Pages list (`KindPage`); the `statetest` fake has its own. Test: `app.TestLayoutService` (a list of a view and a page has the page's description).

Missing tests, added:
- `Close` while a save is in flight and a notice is queued: `state.TestCloseWaitsForTheSaveOnItsWay`.
- `FlushLayouts` after a failed save: `state.TestAFailedLayoutSaveIsTriedAgain`.
- A subagent's `Env` has a nil `DockPage`: `agent.TestDockPageByTurn`.

Two more from Main-Session's test merge, in the same round:

9. **`TestPageSpeed` crashed (P3-12's rig).** The cause was the test's drawing, not the page code. The rig docked the page the app's way (`Stores.OpenPage`), but drew a `Docked` it had captured at setup. Since P3-10, `SetFilter` writes the new values to the open page's `Filters` and to the chat's dock (`Shell.Open`), so the layout saves them. The rig still passed the old filters to `View`, so `OpenPages.Show` took them as another open: it closed the page and opened a new one, whose blocks had no answer yet (nil `Block` in `r.page()`). The rig now draws the chat's dock from `Shell.Open`, as the shell does. `cmd/desktop/bench_page.go` already did: it docks with `Stores.OpenPage` and draws `Shell.Open[ref]`. `TestPageSpeed`, `TestPageTableCap` and `go test -tags bench ./cmd/desktop ./cmd/jenab-bench` pass.
10. **A queued close could be lost.** `pageClosed` and `pageTold` queued under the same key, `(notice, chat)`, so an open queued while a close still waited replaced it. That was the flake in `TestPageNoticesInTime` step (b): opening news closes bitcoin, and the agent got no `PageClosed`. Separate keys wouldn't be enough: with open, close, open, the second open would take the first one's place, ahead of the close. Now the chat keeps one call that sends what it has waiting when it runs: the close, then the latest open. An open the close came after is dropped. Test: `TestAQueuedCloseKeepsItsPlace` (close then open; open then close; open, close, open), with the queue held so the order is exact. `TestPageNoticesInTime` passed `-count=20` with `go test -p 2 ./internal/...` running alongside.


Merge: main (P3-09, P3-12, P3-14) was merged in `75e43b4`; main has not moved since. The speed rig fix is point 9.

## SPEC lines Main-Session should change
- **5.9, `open_page`:** "It shows as a chip with *Open*, which docks the page." → "It shows as a chip with *Open*, which docks the page. It docks at once only when the agent's chat is the one shown (still, when the notice arrives), the call is from a turn the user started in that chat with a message or *Retry* (not a subagent or a turn the app starts), the turn has read no outside data, it is the turn's first, and no file the user opened is docked there. The result tells the agent which happened; it can be a frame stale, and the chip then docks the page."
- **5.9, The agent knows the open page, format:** add "The notice is `[user opened page <id>: <param> = <value>, …]`. Values are the user's: `[` and `]` become `(` and `)`, control and format characters (Unicode Cf, which includes the bidi controls, zero-width spaces and tag characters) are removed, ZWNJ and ZWJ kept, each value is cut at 100 characters, and a notice carries at most 10 filters and 600 characters. Closing the page or archiving the chat before the next request drops the notice, and an archived chat gets none; sending a message sends a waiting notice first."
- **5.9, Layout per chat, timing:** add "A layout is saved 300 ms after its last change, and at once when the window closes or the app quits; a failed save is tried again after 1 s, 5 s and 30 s, then every 30 s."
- **5.9, Layout per chat, Saved:** add the dock's width, whether the chat is hidden, whether the chat list shows, and when the chat was last shown ("used", which picks the chat a project opens at): "Saved: the open page, pipeline or file, its filter values, whether the chat is hidden, the dock side and width, the right-sidebar tab, whether the chat list shows, and when the chat was last used. A project opens at the chat used last that is not archived."
- **5.9, The agent knows the open page:** add "The notice carries the values the page bound, after its first run; reopening the same page with the same values, a `default_page`, a restored layout and `open_page` add no notice. Only the latest notice per chat waits for the next request."
- **5.9, A deleted page closes:** add "…and leaves the back and forward history. A layout naming a page that is gone opens the chat full width."
- **5.12, No tabs:** add "Every page opened or closed next to the chat shown is a step for *Alt+←*/*Alt+→*."
- **5.12, Dock:** "its width is saved with the dock side" → "its width is saved with the dock side, per chat (5.9)".

## Proposed Result paragraph
Pages are in the shell. The Pages tab lists the project's pages with their titles and descriptions, live as they change. A click docks the page next to the chat, with the same side, hide, resize and close controls as files, and the chat becomes a drawer below 900 px. Each chat keeps its layout in `chats.ui_state`: the docked page or file with its filter values, the side and width, whether the chat is hidden, the right tab and whether the chat list shows. It comes back on a chat switch, with Ctrl+Tab and Alt+←/→, and after a restart, when a project opens at the chat used last (Mother the first time). A new chat starts full width or with its `default_page`. The same page can be open in several chats with their own filters, and a deleted page closes everywhere and leaves the history. Opening a page or changing its filters tells the chat's agent once, with the bound values (`[user opened page bitcoin: from_date = 2026-07-01]`), batched with the other notices, cleaned and bounded, sent before the next message and dropped when the page closes. `open_page` docks the page at once only next to the agent's chat when it is shown and the turn is its own and trusted; otherwise its chip docks it, and the result says which. Layouts save 300 ms after the last change and at once on close or quit, and a failed save is retried after 1 s, 5 s, then every 30 s. An archived chat is never the one a project opens at, and gets no page notice. Headless tests cover each item in light and dark, with Persian text.
