# TASK-084 — Move to MyGo v0.11.1
**Type:** Task
**Status:** Done
**Gate:** 3
**Needs:** TASK-082

## Goal
Jenab is on MyGo v0.10.0. The user asked on 2026-12-04 to upgrade to MyGo's newest release, v0.11.1 (2026-12-02), and approved the download. There is no v1 yet. v0.11 has breaking changes for native UI: read the release notes for [v0.11.0](https://github.com/egoist/mygo/releases/tag/v0.11.0) and [v0.11.1](https://github.com/egoist/mygo/releases/tag/v0.11.1), and the [v0.11 migration guide](https://github.com/egoist/mygo/blob/v0.11.0/docs/ui/migration.md#v011).

## Scope
1. **The update.** Move `github.com/egoist/mygo` in `go.mod` to v0.11.1 (the `tool` line follows it) and tidy. Record what `go.sum` pulls in.
2. **The breaking changes**, each fixed or shown not to apply:
   - **`Element.Key` after a state read** (`Local`, `Clicked`, `Hovered`, `FocusBind`, `OnUnmount`, `ContextMenu`, …) panics in a `ui.Tester` and is logged in the app. Find every such element in `internal/native` and key it first. A full `go test ./...` without a panic is the check, but also search the code: a path no test reaches still logs.
   - **Unfocused lists turn gray.** A List, Table or Outline without the focus shows its chosen rows in `Theme.SurfacePressed`. Where the kit colors a chosen row's text `AccentText`, test `row.Emphasized()` / `ListState.Emphasized(c)` instead, or set `KeepAccent` where the focus is elsewhere by design. Check the sidebar's accent fix (`kit/sidebar.go`) and the kit's lists and tables, in light and dark.
   - **`Element.AutoFocus` takes `FocusOptions`.** Only a method value typed `func() ui.Element` breaks.
   - **The element identity rework** (#1955, #1974): follow the migration guide; say what the kit needed.
   - **The crash log.** `App.Run` now writes a panic that ends a packaged app to `crash.log` in `PathLogs`, unless the app calls `debug.SetCrashOutput` once it is ready (`App.WhenReady`). Jenab sends crash output to its own `.raw` file and redacts keys from it (TASK-067, 073, 076, 078; SPEC 2.1, 6.7). Make sure that still holds: no crash output may reach an unredacted `crash.log`. Show it with a test or a bench crash, as TASK-067 did.
   - **Windows:** `Clipboard.ReadText` returns LF line endings (check paste and the Dev page's CR handling); pages no longer zoom with Ctrl+wheel (the app has no web pages; say if anything else is affected).
   - **The updater and the installer:** the updater refuses HTTP redirects, keeps an update's archive inside the app and stops at 8 GB; the Windows installer installs into a folder of its own when the folder chosen holds other files. Check them against TASK-059 and 067 (`cmd/desktop`, `appsentry.go`), and say whether the Installed apps entry and the update flow still work.
   - **`ui/markdown/parser`:** `GFM` and `Default` now escape `<script>`, `<style>` and the rest. Check the chat's Markdown and its tests.
   - **`audio`:** decoders now fail on a damaged file rather than return a truncated sound. Note it for TASK-083.
3. **The v0.10.0 workarounds.** Check each comment that says "still so in v0.10.0" (`grep -rn "v0\.10\." internal cmd`). Drop what v0.11 fixes, such as through `SplitGap`, `SplitLimits` or the gray rows, and update the version in the rest.
4. **The 20 samples.** Picture them again with `jenab-bench -samples`, as in TASK-082's report, and compare with the v0.10.0 run: say for each whether it changed.
5. **New things worth using later** (frozen and virtual table columns, split limits, `ui/command`'s palette, focus rings brought into view, `Element.Truncated`): list them in the report with where the app could use them. Don't build them here.

## Rules
- The only download is MyGo v0.11.1; ask before any other.
- **Phase 3 is being built at the same time** (P3 tickets, other sessions, in `internal/native`). Cut your branch from the newest `main` when you start, keep the change to what the upgrade needs, and don't restyle or refactor beyond it. Before you report, rebase on the newest `main` and run the checks again.
- No model requests. Live checks use a scratch profile, with no system dialogs.
- Don't edit Docs/. Put the DEVELOPMENT.md and Gate-2 version lines and any SPEC wording in the report.
- No personal paths or IDs in commits.

## Done when
- `go build ./...`, `go vet ./...`, `go vet -tags bench ./cmd/desktop` and `go test ./...` pass on v0.11.1, the kit's pixel tests included, with no `Element.Key` panic.
- Phase 3's checks pass too: `go test ./internal/scenario/ -run Phase3`, `go run ./cmd/jenab-scenarios check scenarios`, `go test -tags bench ./cmd/desktop ./cmd/jenab-bench`, and `TestPageSpeed` and `TestPageTableCap` in `internal/native/pages`.
- A crash in the bench build still ends in a redacted crash log of Jenab's, and in no `crash.log` of MyGo's.
- The report covers items 2 to 5.

## Result
Done. MyGo is v0.11.1; `go.sum` changed only MyGo's lines.
- **The crash log was a real leak.** v0.11's `App.Run` took the crash output for MyGo's `crash.log`, in a folder Jenab never read, so a bench crash left the key there unredacted. Now MyGo's logs folder is Jenab's, `crash.Resume` takes the output back at `WhenReady`, the next start collects a leftover `crash.log` into a redacted log, and a normal quit leaves neither file. Tests in `internal/crash` and a bench crash show it.
- **`Element.Key` after a state read:** 26 sites in chat, dev, projects, the shell's dock and rail, and the kit's table now key first. No panic in the full run. The rail tiles' tooltips now show, as they should have on v0.10.
- **Gray lists:** the kit's table keeps its look with `KeepAccent`; the sidebar's fix stays. The other breaking changes needed nothing, or only test changes (clipped `Tester` boxes, the split's wider divider box, menus reaching disabled items, code block tab stops).
- **Workarounds:** the table's Enter fix is dropped; the rest still apply and name v0.11.1. `appsentry.go` stays for copies built on v0.10.
- **Samples:** messages are unchanged; the composer is 1 px narrower, so in sample 2 "at" wraps.
- Phase 3's checks pass.

Follow-ups: remove `appsentry.go` later, MyGo's sortable headings for the table, and the rail tooltip's first Escape in the narrow overlay. DEVELOPMENT.md, Gate 2 and the SPEC now say v0.11.1, and the SPEC and DEVELOPMENT.md describe MyGo's `crash.log`. Report: [reports/TASK-084-report.md](reports/TASK-084-report.md).
