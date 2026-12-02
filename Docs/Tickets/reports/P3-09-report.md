# P3-09 report — The page screen

Branch `claude/sad-matsumoto-8d319b`. Nothing in `Docs/` was edited. Only `internal/native/kit` imports MyGo's `ui`.

## What was built

A page opened next to a chat now draws:
- its header (title in the bar, description, page filters, actions);
- its rows of blocks on a 12-column grid.

Each block loads on its own, and its type is looked up in the view registry.

### Store: `state.OpenPages` (`internal/native/state/openpages.go`)

Plain Go. It is touched on the UI thread only, and its tests run without a window.

- **One open page per chat** (`ChatRef`). `Show(ref, pageID, filtersJSON)` is idempotent for the same page and filters. A new page or new filters read it again.
- **Loading:**
  - `load` reads the page through `ConfigService.Read`, parses it with `view.ParsePage`, and places its blocks by `viewrun.Places`.
  - It then runs the whole page with `ViewService.Start`, under the key `project/chat`.
  - A missing page reads "There is no page X." A page that doesn't parse shows why. Both replace the rows (`OpenPage.Err`).
  - A run that fails as a whole (the database locked, say) is kept apart, in `OpenPage.RunErr`. It shows over the blocks, and the page stays (see Review fixes, 1).
- **Answers:** each block has its own `Loading` (no data yet), `Refreshing` (data shown, running again) and `Block` (the answer). Answers of a stopped run, and answers for another view than the block's, are dropped.
- **Re-running** (`run(p, only)`):
  - `Only` is the places asked for, plus every block still waiting.
  - Start stops the run before it, so a block that hadn't answered would otherwise never answer.
- **Filters:**
  - `SetFilter` re-runs only the blocks whose `Params` hold that param. A param no block binds, with no block waiting, starts no run at all; its value goes with the next run.
  - `SetBlockFilter` and `SetTable` re-run one block. A block filter change also sends the table back to page 1.
- **Live** (`Changed`, called by `Stores.Apply` on `project:configs`):
  - A page saved elsewhere is read again. A block that shows the same view at the same place keeps its data while it refreshes.
  - A page deleted elsewhere closes (the Shell already undocks it).
  - A view saved or deleted elsewhere re-runs the places that show it. A deleted view's block then shows the runtime's error and issues.
  - An open form is read again.
- **Actions** (`Action`), for header actions and button blocks:
  - `open_page` goes through `Stores.OpenPage` in the same chat.
  - `open_form` opens the form in a dialog.
  - `run_pipeline` shows the warning toast "Pipelines can't run yet." (`state.NoPipelines`), as `FormService` says until Phase 4.
  - `confirm` asks first: "Run btc_daily?", or "Label?" for the others. The Yes button is named for the action.
- **Writes** go through `FormService`:
  - Form blocks open their form after their first answer. `Submit` keeps the values on errors, and refills an insert form after a save.
  - `RowAction` handles confirm, `open_form` (a dialog with the row's key), a problem, and a done toast with Undo. Any write re-runs the page's data blocks.
  - One row action per block at a time (`PageBlock.Acting`). A confirmed action checks that its block is still there with the same view.
- **Wiring:**
  - `state.API` has `Views`, `Configs` and `Forms`; `cmd/desktop` passes `b.Views`, `b.Config` and `b.Forms`.
  - `Stores.OpenPages` is made in `NewStores`.
  - `Shell.Undocked` is a hook called after `Shell.Close`, `Prune`, `CloseFile`, `ClosePage`, and a `Dock` that puts something else in a chat's dock. `NewStores` sets it to `OpenPages.Keep(Shell.Open)`, so a page that is no longer docked is closed and its run stopped. (`Stores.listed` goes through `Shell.Prune`, so it no longer calls `Keep` itself.)
  - As a safety net, `Changed` and `written` close a page that no chat docks instead of running it (`OpenPages.docked`, which reads the Shell).

### Screen: `internal/native/pages`

- **`pages.Screen`:** `New(st)` uses `view.Default`; `NewWith(st, reg)` takes another registry.
- **`View(c, p, ch, docked, controls)`** draws what the shell hands it:
  - **The bar:** the page icon, the title (tooltip "Page <id>"), *Refresh the page*, then `controls`.
  - **A scroll area:** the error, or a spinner, or the header and the rows.
  - **The page's dialogs:** the form, and the confirm question.
- **Header:**
  - The description.
  - The page filters, except those a filter block shows, in a filter bar named "Filters of <title>".
  - The actions as outline buttons.
- **Grid:** `kit.GridRow` lays a row's blocks out by span (`Basis(0).Grow(span)`). A filler takes what the spans leave. Gaps are 16 px. A card's rows are a grid of their own.
- **Registry (R-47):**
  - `pages.Register(reg)` fills each built-in unit's `Component` slot, and `init` registers into `view.Default`.
  - Page blocks: view, heading, text, card, filter, button, image.
  - Data blocks: table, chart, stat, form.
  - The screen only looks components up. A type with no component shows an amber "No component draws X blocks." in its place.
- **Blocks:**
  - `view`: a `kit.BlockFrame` (a bordered card, a region named by the view's title, an h3 title, a small "Refreshing <title>" spinner). Inside: loading, the error with the view's issues one per line, or the block's own filters and then the data component.
  - `heading`: `kit.Heading`.
  - `text`: chat Markdown (`kit.Markdown`) with `state.MarkLinks`. Links go through SafeLink, and `jenab://` links go to `Stores.OpenLink`. MyGo's Markdown drops raw HTML.
  - `card`: `kit.TitledCard` around its rows.
  - `filter`: the page filter in a filter bar, "Filter <label>". A filter the page doesn't define shows the amber alert "This filter isn't defined on the page." (`pages.NoFilter`).
  - `button`: `kit.ToneButton` (the tone's soft fill and text) when `tone` is set, an outline button otherwise. Both go to `Action`.
  - `image`: see below.
- **Data components:**
  - `table` maps to `kit.TableBlock`. Sort and page go to `SetTable`; row actions go to `RowAction` with the rows' keys; thumbnails come through `Files.View`.
  - `chart` maps to `kit.ChartBlock`. The axis format uses `FormatValue`, and time axes stay as they are.
  - `stat` maps to `kit.StatBlock`.
  - `form` maps to `kit.FormBlock`. Submit and upload go to the store; Pick uses the file picker when the app has one.

### How an image block reads its picture

1. `imageBlock` calls `st.Files.View(project, key, Shell.Rev[project])`, the same store and call the file view uses.
2. That heads the object and reads its bytes through `BucketAPI` (`app.NativeBucket` over `BucketService`), off the UI thread.
3. It caches them per revision, so a change in the bucket reads them again.
4. The block draws the bytes with `kit.Picture`, decoded once per hash, because MyGo has no `<img>`. The picture is at most 480 px tall (`pages.PictureHeight`, the file view's size) and is labelled with `alt`, or else the file name.
5. Instead of a picture, it shows:
   - a spinner while loading;
   - "<key> no longer exists…" for a missing key;
   - "<key> is not a picture." for another kind of file;
   - "This picture is too large to show here." (`pages.TooLarge`) for a picture over `state.ImageLimit` (32 MB), which `Files.View` doesn't read;
   - the read error, or "The picture can't be read." for bytes that don't decode.

   All of these show as amber alerts in place.

### Kit additions (`internal/native/kit/pagegrid.go`)

- `GridColumns`, `GridRow(c, spans, cell)` and `GridRows(c, fn)`. Below 900 px (`kit.Narrow`, the window's width) a row stacks into one column, each block the row's width.
- `BlockFrame(c, title, busy, fn)`: the data block's frame. A Persian title is laid out right to left.
- `ToneButton(c, label, tone)`: colours only from `Tone`.
- `HasRole` now knows "region", "search" and "button".
- `kit.Heading` and `kit.TitledCard` start a right-to-left title (Persian) on the right. Until now they put it on the left; English titles are unchanged.
- `kit.Paragraph(c, s)`: text that wraps in its own direction (the page description). `kit.Title`, `kit.Heading`, `kit.TitledCard`'s title and description, and the labels of `kit.Button` and `kit.ToneButton` now take the direction of their text too (`dirText`, as `dir="auto"`).

## Decisions and deviations

1. **The store is `OpenPages`, not `Pages`.** `state.Pages` is already the Settings › Pages store (`stores.go`).
2. **`viewrun.Table` gained `Actions []RowAction{Label, Bulk, Delete}`**, filled from the view's `row_actions`. The runtime gave the screen no labels to show, and `FormService.RowAction` takes the action's index in that same order. `TestTable` now checks it.
3. **Header and button actions are handled in the client.** `open_page` and `open_form` need no service. `run_pipeline` shows the "Pipelines can't run yet." toast. When Phase 4 adds the pipeline service, `OpenPages.Action` is the one place to change.
4. **Narrow is the window's width** (`kit.Narrow`, as the rest of the shell), not the page area's. See the note for P3-10.
5. **The grid shares the row by spans, less the gaps between blocks.** 4 + 8 in 960 px gives about 315 and 629 px. CSS `grid-cols-12` would give 309 and 635, because it also counts the gaps inside a span. So block edges line up across rows with the same spans, but are a few pixels apart across rows with different spans (4+8 against 6+6). Using a real 12-track grid would need `GridRow` to place cells by track width, and I left that out.
6. **The page bar has its own *Refresh the page*.** It re-runs every block; a block's own refresh spinner shows while it runs.
7. **A form dialog's "Save changes"** is used for `update` forms, as the kit's default is "Submit".

## Review fixes

Main-Session's review of the first round, point by point. Each has a test.

1. **A run error no longer hides the page.**
   - `OpenPage.Err` is now only for a page that can't be read: missing, or not parsing. It still replaces the rows with "This page can't be shown".
   - A run that fails as a whole sets `OpenPage.RunErr`. The screen shows it as a red alert, "This page didn't run", over the header and the blocks. The blocks keep what they showed, and *Refresh the page* stays in the bar.
   - A block with no answer from that run says "The page didn't run." (`state.NotRun`), so the cause shows once, at the top.
   - `RunErr` is cleared when a run starts and when an answer arrives.
   - Tests: `TestOpenPagesRunErrorShowsOnThePage` (store) and `TestRunErrorKeepsThePage` (screen, light and dark). The screen test runs an error, then Refresh, then the answers: the rows show and the error is gone.
2. **Pages that aren't shown no longer run queries.**
   - The dock's *Close* (`shell/dock.go` calls `Shell.Close`) and `Shell.ClosePage` now close the page through the `Shell.Undocked` hook, which calls `OpenPages.Keep`. So do `Prune`, `CloseFile`, and docking a file or another page in its place.
   - As a safety net, `Changed` and `written` close a page no chat docks instead of running it.
   - Test: `TestStoresClosePagesNoLongerDocked`. Close, a file docked in its place and `ClosePage` each close the page and stop its run. Then a page undocked without the hook (and without `listed`) runs nothing on a view change or on another page's write, and is closed.
3. **Row actions can't be double-submitted.** `PageBlock.Acting` is set in `rowAction` and cleared in its post callback; a call while it is set does nothing. Test: `TestOpenPagesRowActionRunsOnceAtATime`, where two quick calls give one `FormService.RowAction`.
4. **A confirm can't act on an outdated block.** The Yes closure calls `confirmedRow`, which looks the block up again by place. If the page closed, or the block is gone or shows another view, it does nothing and shows the warning toast "The page changed; nothing was done." (`state.PageChanged`). Test: `TestOpenPagesConfirmOnAChangedBlockDoesNothing`, with the page saved under another view at that place, and saved without the block.
5. **Wrong-view answers are dropped.** `answer` drops an answer whose `Block.View` isn't the block's view. Test: `TestOpenPagesDropsAnswersOfAnotherView`.
6. **A filter block with an undefined filter now says so.** It shows the amber alert "Filter <param>" with "This filter isn't defined on the page." in its place.
   - Validation already refuses such a page on save: `view.Check.ShowFilter` reports "<param> is not a page filter…".
   - But the screen reads pages with `view.ParsePage`, which doesn't check, so a page saved before that rule, or written outside the services, can still have one. The alert covers that case.
   - Test: `TestBlocksThatCantShowSaySo`.
7. **Persian page titles and descriptions.**
   - The description is drawn with the new `kit.Paragraph`. `kit.Title` (the bar), `kit.Heading`, `kit.TitledCard` (title and description), and the labels of `kit.Button` and `kit.ToneButton` all set `Direction(RightToLeft)` for right-to-left text.
   - Filter labels already took it: `kit.Filter` sets the field's direction from its label. Block frame titles already did too.
   - The page bar is not mirrored. A Persian title sits after the page icon, with the bar's buttons on the right, as the kit keeps layouts unmirrored (SPEC 5.8, 11).
   - Test: `TestPersianPage` (light and dark), with a Persian title, description, filter label, action and button. It checks the title and its tooltip, the buttons' names, and, from the pixels, that the description and the filter label start on the right.
   - Note: MyGo 0.10 already takes a paragraph's direction from its first strong letter, so this test also passes on the old code. It guards the behaviour; the kit change makes the direction explicit for the parts that read an element's direction, such as tooltips.
8. **An oversized picture says so.** When `Files.View` skips the bytes for size (no data, the object over `state.ImageLimit`), the image block shows "This picture is too large to show here." instead of "The picture can't be read." Test: `TestBlocksThatCantShowSaySo`, with a 32 MB + 1 byte PNG.
9. **Idle filter changes don't restart runs.** `SetFilter` keeps the value but starts no run when no block binds the param and none is waiting. With a block waiting, it runs that one. Test: `TestOpenPagesFilterRunsOnlyTheBlocksThatUseIt`.

**Test gap (the real `ViewService` and `post`).** `TestRealViewsAnswerOnlyThroughPost` (`bitcoin_test.go`) opens the Bitcoin page on the real services and a scratch project database, with a `post` that only records.
- Between drains it waits for posts, then waits 20 ms more, and checks that the page in the store hasn't changed: the config read, the run and its answers happen on their own goroutines.
- Then it runs what was posted on the test goroutine, until every block has answered.
- I checked that it catches the bug: with `run`'s answer callback calling `s.answer` directly instead of through `s.post`, it fails with "the page changed outside a drain".

## For P3-10: placing the screen in the shell

- **Add a page branch to `shell.chatArea`.** It currently docks only `d.Kind == "file"`. Add `d.Kind == "page"` beside it, with `s.Pages = pages.New(st)` made in `shell.New` or by its caller:

  ```go
  page := func() {
      s.Pages.View(c, p, ch, d, func() {
          s.dockControls(c, ref, "Close the page")
          s.barEnd(c, fileEnd)
      })
  }
  ```

  Then use `page` where `file` is used: in `kit.Split`, in the hidden-chat case, and in the narrow drawer.
- **Opening:**
  - `Stores.OpenPage(p, ch, page, filters)` already docks it and switches to the Pages tab.
  - `View` calls `OpenPages.Show`, so the first frame starts the load.
  - Closing is done. The dock's *Close* already calls `Shell.Close`, which now closes the page and stops its run through the `Shell.Undocked` hook. So do `ClosePage`, `Prune`, and docking something else in its place. P3-10 needs no call of its own, as long as it closes or replaces the dock through the `Shell` methods rather than writing `Shell.Open` directly.
- **Filters per chat:**
  - `OpenPage.Values` holds what the user set (param → value).
  - P3-10 should write them back to `Docked.Filters` (JSON), which is what `ui_state` keeps, and send the "[user opened page …]" notice from the same place.
  - A changed `Docked.Filters` makes `Show` load the page again with them. So write them only when restoring, or keep `Docked.Filters` in step with `Values`; otherwise each change reloads the page.
- **The grid in a dock:** with the chat docked in a window over 900 px, the page area may be narrower than 900 px but still lays out 12 columns.

  If that looks cramped in the real app, a `kit.Narrow`-like check on the area's width (MyGo gives an element its laid-out width a frame later) would fix it. I left this alone because the SPEC says "below about 900 px" of the window.
- **Deleted pages:** `Shell.ClosePage` closes them in the shell and, through the hook, in `OpenPages`.

## Checks run

All with `GOPROXY=off GOMEMLIMIT=1500MiB`:
- `go build ./...` and `go vet ./...`: clean.
- `go test -p 2 -short -count=1 ./...`: all 48 packages with tests pass.
- `gofmt -l` on every changed file, with CRs stripped first: clean.
- `go run ./cmd/jenab-scenarios check scenarios`: every set passes, views-and-pages included (5 scenarios).

### Store tests (`internal/native/state/openpages_test.go`, no window)

| Test | What it covers |
|---|---|
| `RunsEveryBlockOnOpen` | The `open_page` filters are sent, every place loads, and the form opens after its answer. `Show` again doesn't re-run. |
| `FilterRunsOnlyTheBlocksThatUseIt` | `Only` is the binding blocks plus those still waiting. A filter no block binds, with none waiting, starts no run; its value goes with the next one. |
| `BlockFilterAndTableRunOneBlock` | One block runs, and its table returns to page 1. |
| `DropsAnswersOfAStoppedRun` | Cancellation. |
| `RunErrorShowsOnThePage` | A failed run sets `RunErr`, not `Err`, and its blocks say "The page didn't run."; Refresh and an answer clear it. A missing page sets `Err`. |
| `DropsAnswersOfAnotherView` | An answer for another view than the block's is dropped. |
| `RowActionRunsOnceAtATime` | Two quick row actions call `FormService.RowAction` once. |
| `ConfirmOnAChangedBlockDoesNothing` | A confirm after the block changed view, or went, does nothing and says so. |
| `LiveChange` | View saved, view deleted, page saved, page deleted. |
| `KeepClosesUndockedPages` | Undocked pages close. |
| `Actions` | `open_page`, `open_form`, and `run_pipeline` with confirm. |
| `RowActionAsksWritesAndUndoes` | A row action asks, writes and undoes. |
| `FormSubmit` | A form block submits. |
| `TestStoresApplyConfigsReachesOpenPages` | `project:configs` reaches the open pages. |
| `TestStoresClosePagesNoLongerDocked` | Close, a file docked in its place and `ClosePage` close the page and stop its run. A page no chat docks runs nothing on a view change or a write. |

### Kit tests (`pagegrid_test.go`)

- Light and dark: 4 + 8 spans in a 2:1 ratio, a 6-span block half the row, the refresh spinner, the tone button's green fill, Tab and Enter, and a Persian block title.
- Narrow at 600 px: the row stacks.

### Screen tests (`internal/native/pages/pages_test.go` on fake services, `bitcoin_test.go` on the real ones)

| Test | What it covers |
|---|---|
| `TestBitcoinPageFromFixtures` | `scenarios/views-and-pages/data.sql` in a temporary project on the real `ViewService`, `ConfigService` and `BucketService`, opened from 2026-09-01. Light and dark: the header, $63,020, the caption, the chart, all four news rows, three regions, and no block filter where the page's covers it. |
| `TestPageShowsEveryBlock` (light and dark) | Header, tooltip, heading, stat, chart, a card in a row holding a table and an image, the text, the filter block and the tone button. Also: filter hiding (Coin only in its block, From only in the header, the table's own Source in its block), the 4/8 grid, and the Persian card title starting on the right. |
| `TestTextBlockLinks` | Only the https link opens in the system; `javascript:` opens nothing. Raw `<b>` is no markup. |
| `TestSlowBlockHoldsNoOther` | Two blocks show data while the chart shows "Loading btc_price_chart", then the chart arrives. |
| `TestPageFilterRunsItsBlocks` | Tab to Coin, type, Enter: `Only = [2.0.0.0]` with `coin = BTC`. Only News shows a refresh spinner, and the other data stays. |
| `TestLiveChange` | A deleted view re-runs only its place and shows "There is no view…" with its issues while the others stay. A page saved elsewhere shows its new title; a page deleted elsewhere is dropped. |
| `TestButtonConfirms` (light and dark) | Tab to the tone button, Enter, the "Run btc_daily?" question, Enter on its default button: the "Pipelines can't run yet." toast. |
| `TestActionOpensForm` | The header's `open_form` action opens a form dialog. |
| `TestNarrowStacks` (light and dark, 700 px) | Blocks stack at full width. |
| `TestMissingPage` | A missing page says so. |
| `TestRegisterFillsEveryUnit` | Every registered unit has a component. |
| `TestRunErrorKeepsThePage` (light and dark) | A failed run shows "This page didn't run" over the kept blocks; Refresh runs the page and clears it, and the answers show the rows. |
| `TestBlocksThatCantShowSaySo` (light and dark) | An undefined filter block and a picture over 32 MB say so. |
| `TestPersianPage` (light and dark) | A Persian title, description, filter label, action and button; the description and label start on the right. |
| `TestRealViewsAnswerOnlyThroughPost` | On the real services, the page in the store changes only when the test runs what was posted. |

### Screenshots

Taken with `JENAB_SHOTS` into the scratchpad and not committed:

- **Bitcoin, dark, 1280 px:**
  - The bar reads "Bitcoin" with the page icon and a refresh button on the right.
  - Below it are "Price and news" and the From date picker (Sep 1, 2026).
  - Row 1: "Last price" at 4 columns ($63,020, a red ↓ -130, "USD, last close") beside "BTC price" at 8 columns, a blue line from Sep 21 to Sep 30 between 59,000 and 64,000.
  - Row 2: "News" across the width, a table sorted by date (descending) with badges and underlined links, and "Rows 1–4 of 4" with pager buttons.
- **Overview, light, 1280 px (fake data):**
  - The header has From on the left and *Add keyword* on the right.
  - Then the "Prices" heading, and the stat and chart at 4 and 8 columns.
  - A card whose Persian title "اخبار بیت‌کوین" sits at its right edge holds the News table (8 columns, with its Source filter) and the orange logo picture.
  - The text row shows "Read web or js. Bold", with blue links and no tags, and the Persian sentence aligned right. Beside it is the Coin filter block.
  - Last is the green-tinted *Refresh prices* button.
- **Overview, dark, 700 px:** the same blocks stacked one per row at full width, the card's table and picture stacked inside it, and the Coin filter under the text.
- **Confirm, light and dark:** an alert dialog "Run btc_daily?" with *Cancel* and *Refresh prices*.
- **Run error, dark, 1280 px:** the red "This page didn't run / The database is locked." alert under the bar, then the header, the stat that answered, and the chart and news blocks saying "The page didn't run."
- **Can't show, light, 1000 px:** the Coin filter, then the amber alerts "Filter nope / This filter isn't defined on the page." and "Can't show Big / This picture is too large to show here."
- **Persian, light, 1000 px:** the title "نمای کلی" after the page icon in the bar; the description at the right edge; the date filter with its label "از تاریخ" on the right of the field, its clear button on the left; the Persian action on the right; the green Persian button.

## SPEC lines Main-Session should change

- **5.9, the `image` row:** "Shown through `<img>`, as in 4.7"

  → "Read through the bucket service as the file view reads a picture (4.7) and drawn by the kit, at most 480 px tall. A missing key, or a file that is no picture, shows a warning in its place."
- **5.9, the `filters` row:** add "A filter shown by a `filter` block is left out of the header."
- **5.9, the `button` row and `actions`:** add "Until Phase 4, `run_pipeline` says 'Pipelines can't run yet.'"

  Also add "With `confirm` the page asks '<pipeline>?' or '<label>?' first, its Yes button named for the action."
- **5.9, Narrow windows:** "below about 900 px" → "below about 900 px of window width".
- **5.10, Block registry, first bullet:** "a kit component in Go (5.8)"

  → "a component in Go, in `internal/native/pages`, built from the kit (5.8), which `pages.Register` puts in the unit's `Component` slot."

  Also add "A type with no component shows a warning in its place."
- **5.10, data blocks:** add "A table's row actions reach the screen as `viewrun.Table.Actions` (label, bulk, delete), in the view's order."

## Proposed Result paragraph

> P3-09 is done. A page opened next to a chat draws its header (title, description, the page filters a filter block doesn't show, and its actions) and its rows on a 12-column grid, with cards on a grid of their own, stacking below 900 px. Every block type, page and data, is drawn by the component `pages.Register` puts in its unit's registry slot, so a new type needs no change to the screen. The `state.OpenPages` store runs a page through the `ViewService` and keeps each block's own loading, refreshing and error states, so a slow block holds no other. A page filter re-runs only the blocks that bind it (`PageRequest.Only`, plus any still waiting), and a block's own filter or table sort runs that block alone. Pages, views and forms changed in another chat refresh live, and a deleted view shows its error on its block. A run that fails shows its error over the blocks, which stay, with Refresh; a page closes, and stops running, when its dock closes. Header and button actions open pages and forms or, until Phase 4, say pipelines can't run yet, asking first with `confirm`; forms and row actions write through the `FormService`. An image block reads its picture through the bucket service as the file view does. Headless tests cover the Bitcoin page from its scenario fixture on the real services, every block, filter binding and hiding, a slow block, live changes, the narrow layout, light and dark, the keyboard, accessible names and Persian text. The store's tests run without a window. P3-10 places the screen in the shell's dock.
