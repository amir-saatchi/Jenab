# P3-09 — The page screen
**Type:** Feature
**Status:** Done
**Gate:** 3 (Phase 3)
**Needs:** P3-05, P3-06, P3-07, P3-08
**Requirements:** R-45, R-47, R-110, R-111, R-112

## Goal
A page draws its header and its rows of blocks on a 12-column grid, each block loading on its own, with the block types looked up in the registry (SPEC 5.9, 5.10).

## Scope
- **Header:** title, description, page filters and actions (`run_pipeline`, `open_page`, `open_form`).
- **Rows:** 1–4 blocks a row, spans with the default of 12 divided by the count, `card` with its own rows, and the page blocks `heading`, `text` (Markdown as in the chat, no raw HTML, links by 4.5's rules), `filter` (a page filter shown in place), `button` (with `tone` and `confirm`) and `image` (a bucket key, read through the services as the file view does; SPEC 5.9's "`<img>`" is from the WebView and Main-Session updates it).
- **The registry:** the screen draws each block by looking up its unit (P3-02), so a new type needs no change here (R-47).
- **Filters:** a page filter binds to the same parameter in every block that has it and hides the block's own filter; changing one re-runs only the blocks that use it.
- **Loading:** each block shows its own loading, error and empty state; a slow block doesn't hold the others (5.7).
- **Live:** a page changed by another chat refreshes; a deleted view shows an error on its block.
- **Narrow windows:** below about 900 px, rows stack into one column.
- **Store:** a `Pages` store in `internal/native/state` (plain Go, UI thread only, tested without a window) holds the open pages, their filter values and their blocks' results.

## Done when
- Headless tests: the Bitcoin page from fixtures, every page block, a card in a row, filter binding and hiding, one slow block, a live change, the narrow layout.
- Store tests without a window for filter changes, cancellation and a live change.

## Result
Done on 2026-12-02. Report: [P3-09-report](reports/P3-09-report.md).

- **Screen:** a page opened next to a chat draws its header (title, description, the page filters no filter block shows, and its actions) and its rows on a 12-column grid. Cards get a grid of their own, and rows stack below 900 px of window width.
- **Blocks:** every block type, page and data, is drawn by the component `pages.Register` puts in its unit's registry slot, so a new type needs no change to the screen.
- **Store:** `state.OpenPages` runs a page through the `ViewService`. Each block has its own loading, refreshing and error states, so a slow block holds no other. A page filter re-runs only the blocks that bind it; a block's own filter or sort runs that block alone.
- **Live changes:** pages, views and forms changed in another chat refresh live, and a deleted view shows its error on its block. A run that fails shows its error over the blocks, which stay, with *Refresh*. A page stops running when its dock closes (the `Shell.Undocked` hook).
- **Actions:** header and button actions open pages and forms or, until Phase 4, say pipelines can't run yet, asking first with `confirm`. Forms and row actions write through the `FormService`, one row action at a time per block. An image block reads its picture through the bucket service.
- **Persian:** titles, descriptions, headings, card titles and button labels set the right-to-left direction from their first strong letter.
- **Tests:** headless tests cover the Bitcoin page on the real services, every block, filter binding, a slow block, live changes, the narrow layout, light and dark, the keyboard, accessible names and Persian text. The store's tests run without a window, and one test checks the real services reach the store only through `post`.
- **Left for later:** the grid splits by spans less the gaps between blocks, so block edges a few pixels apart across rows with different spans. Pages read with `ParsePage` skip validation, so a filter block pointing at an undefined filter shows a warning instead.
- **Review:** two Medium points (a run error hid the page; undocked pages kept running) and seven Low ones are fixed.
