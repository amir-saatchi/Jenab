# TASK-084 report: MyGo v0.11.1

**Commit 3fdfe78** on `claude/task-084-mygo-0-11-1967f2`, rebased onto `main` at a9de990 (P3-13: Phase 3 acceptance). It was 387a90e on fba1143. The rebase applied cleanly and the diff is unchanged. Not merged, not pushed.

## 1. The update

- `go.mod`: `github.com/egoist/mygo` v0.10.0 → v0.11.1. The `tool github.com/egoist/mygo/cmd/mygo` line follows the `require`.
- `go mod tidy` changed nothing else. `go.sum` swaps MyGo's two lines and nothing more: v0.11.1's `go.mod` has new hash `h1:iAc9i/…`, but the same dependencies, so nothing else was downloaded. It still needs Go 1.27.3.
- The only download was MyGo v0.11.1.

## 2. The breaking changes

### The crash log: this was a real leak, now closed

**What v0.11 does.** `App.Run` calls `debug.SetCrashOutput` itself (`crash.go`, `logCrashes`). The runtime has one crash output, so this replaced Jenab's. From `App.Run` on, a crash went to MyGo's `crash.log` in MyGo's `PathLogs`: `%APPDATA%\Jenab\logs`. Jenab's logs folder is `%LOCALAPPDATA%\Jenab\logs`, so nothing ever collected or redacted that file. MyGo skips this for `go run`, `go test` and `mygo dev`, so only built apps do it.

**I showed the leak with a bench build of plain `main` on v0.11.1** (scratch profile, fake key):
- I sent `POST /panic` with the key in the text.
- Jenab's `crash-….raw` stayed at 0 bytes.
- `roaming/Jenab/logs/crash.log` got 13 KB, starting `panic: bench: the key sk-bench-FAKE… leaked`: the key, unredacted, in a folder Jenab never reads.

**The fix** (`cmd/desktop/main.go`, `internal/crash`):
1. **MyGo's logs folder is Jenab's.** `mygo.App.SetPath(mygo.PathLogs, paths.Logs)` runs before `App.Run`, so MyGo's `crash.log` is created in Jenab's own logs folder. MyGo uses `PathLogs` for nothing else.
2. **Jenab takes the output back.** `crash.Resume(crashFile)` runs first in `App.WhenReady`. It sends the crash output back to the `.raw` file `crash.Start` made. If it fails, the app logs a warning, and the crash goes to `crash.log`, which step 3 handles.
3. **A leftover `crash.log` is collected.** A crash between `App.Run` and `WhenReady` still lands in `crash.log`. The next start's `crash.Collect` renames it to `crash-<mtime>-mygo.raw` and turns it into a redacted `.log`, like Jenab's own output. An empty one is deleted.
4. **A normal quit cleans up.** `stop` also deletes MyGo's empty `crash.log`, so a normal quit leaves no file.

**Tests** (`internal/crash/mygo_test.go`). Each test runs the test binary again as a child process that does what `App.Run` now does:
- `TestResumeTakesTheCrashBackFromMyGo`: with `Resume`, the panic is in Jenab's `.raw` and `crash.log` stays empty. `Collect` then gives one log with `[secret:provider:test]` and no key.
- `TestCollectTakesMyGosCrashLog`: without `Resume`, the panic is in `crash.log`. `Collect` gives `crash-…-mygo.log`, redacted, and leaves no `crash.log` and no `.raw`.
- `TestMyGosEmptyCrashLogGoes` and `TestMyGosCrashLogKeepsAnEarlierOne` cover the empty file and two crashes in the same second.

**Bench check with this branch** (`jenab-bench -hold -keep`, scratch profile, fake key in `JENAB_BENCH_KEY_BENCH`, no system dialogs):
1. **While running:** `local/Jenab/logs` held this run's empty `.raw` and MyGo's empty `crash.log`. Nothing was under `roaming`.
2. **Crash** (`POST /panic`, key in the text): the `.raw` got 13 KB, `panic: bench: the key sk-bench-FAKE… leaked`, with every goroutine's stack. `crash.log` stayed empty.
3. **Next start, same profile:** the `.raw` became `crash-…-20124.log`. Its first line is `panic: bench: the key [secret:provider:bench] leaked`, and the key appears 0 times. `jenab.log` says "app: an earlier run crashed".
4. **Normal quit** (`POST /quit`): no `.raw` and no `crash.log` left. Only the redacted log remains.

### `Element.Key` after a state read

`go test ./...` on the bare bump panicked in 6 packages. Each panic stops its package's tests at the first one, so I also went through every non-test `.Key(` call by hand (40 of them).

**Pattern.** Every risky one was a kit helper that reads state (`Hovered`, `FocusVisible`) or builds children before `.Key`: `Button`, `SmallButton`, `RailTile`, `NavItem`, `DataRow`, `DataSpan`, `ItemRow`, `Record`, `LaneBar`, `StatusText`, the bubble, and the table's `button`.

**Fix.** Each one now gets the key first, `helper(c.Key(k), …)`, which keys the helper's outermost element. Each of those helpers builds its returned element first.

**Sites (production code):**
- `chat/cards.go`: 4
- `chat/rows.go`: 1
- `chat/screen.go`: 1
- `dev/inspector.go`: 7
- `dev/runtime.go`: 3
- `projects/settings.go`: 1
- `shell/dock.go`: 2
- `shell/rail.go`: 2
- `kit/tableblock.go`: 2

**Tests:** 3 in kit tests (`components_test`, `datatable_test`, `frame_test`).

**Left alone:** keys on a fresh `Column`/`Row`/`Box`/`Text` before any read.

The full run has no `Element.Key` panic.

**A side effect, and a fix of an old bug.** On v0.10 the rail's project tiles lost their hover state to the late `Key` on every frame, so their tooltips never showed. Now they do. In `TestTheNarrowWindow`, the overlay's first tile opens right under the pointer that clicked ☰, its tooltip shows, and the first Escape closes the tooltip rather than the overlay, which is the usual Escape order. The test now moves the pointer off the tile first. In the app, a user who opens the sidebar and presses Escape without moving the mouse needs two presses. That follows from the tooltip and is not a regression. If it's unwanted, `RailTile` could leave out its tooltip inside an overlay.

### Unfocused lists turn gray

- **The kit's table** (`TableBlock`) shows its keyboard cursor row in shadcn's muted gray. v0.11 would show it in `SurfacePressed` without the focus, a slightly darker mix. `st.rows.KeepAccent = true` keeps the v0.10 look, with or without the focus.
- **The sidebar:** MyGo's `ui/sidebar.go` changed only in `refTo` and type-ahead. It still fills the focused chosen item with `Theme.Accent`, so the kit's fix stays (comment now says v0.11.1). The kit already sets `SurfacePressed` to the sidebar accent, so the unfocused gray is the same color. `TestSidebar` passes in light and dark.
- **No other list needed a change.** Nothing else in the app uses a `List`, `Table` or `Outline` with a selection and colors the text `AccentText`. `LinesView` has no selection, and the chat list and inspector rows are the kit's own.

### `AutoFocus` takes `FocusOptions`

Doesn't apply. The three calls are `.AutoFocus()`, and there are no method values.

### The element identity rework (#1955, #1974)

Beyond the `Key` order above, the kit needed no change. One side effect showed in tests: `Tester.AccessByRole` and `Tester.Find` now give only the part of an element that shows, clipped by scroll containers (`ui/tester_access.go`). Two tests measured a table that ran past its page's edge:
- **`TestTableRowsHeight`**: its largest case is now 12 rows instead of 15, so the table fits in the 560 px page.
- **`TestPageTableCap`** (pages, P3-12): it now scrolls the table's block to the top first, which its comment already assumed. It then reads exactly what v0.10.0 read: 6 rows, 251 px, a block of 355.2 px with 28.8 px to spare at 640×480.

No layout changed. I checked both against v0.10.0 builds.

### Behavior changes that only tests saw

- **Code blocks:** MyGo's code body now sets `TabSize(4)` itself, which overrode the kit's 2-column stops. `kit/markdown.go` sets them on the body again (`TestMarkdownKeepsTabs`).
- **The split's divider:** its accessible box is now 6 px wide and centred on the same line. v0.10's was 1 px. The line itself didn't move (checked on both versions). `TestSplit` now measures the box's middle.
- **Menus:** on Windows the keys now reach a menu's disabled items. The approvals picker's first item is its disabled title, so Home stops there. `TestTheApprovalsPickerSetsTheLevel` now uses End, Up, Up, which reaches Strict on every platform. `kit.KeyUp` is added for it. For users: Home in that menu now lands on the title.

### Windows, the updater, the installer, Markdown, audio

- **`Clipboard.ReadText` LF:** the app never reads the clipboard itself. Pastes go through MyGo's text inputs, and `state/dev.go`'s CRLF handling still applies. No change.
- **Ctrl+wheel zoom:** the app has no web pages (no `Page` or `WebView`). Nothing affected.
- **The updater:**
  - It refuses redirects to plain HTTP. GitHub's release downloads redirect to HTTPS, and Jenab's updater already demanded HTTPS (loopback HTTP for the bench), so that's fine.
  - It keeps the archive inside the app, and stops unpacking at 8 GB. Nothing in the app depends on either.
  - New: it now sets `DisplayVersion` in Installed apps itself after an update (`updater.go:293`, egoist/mygo#1952). Jenab's `appsentry.go` is redundant for updates made by a v0.11 updater. I kept it, because a copy built on v0.10 updates with the old updater, and updated its comment. It can go once no v0.10-built copy is out there.
  - Not run live: the full signed update flow of DEVELOPMENT.md needs keys and builds beyond this ticket.
- **The installer:** it installs into a folder of its own only when the chosen folder holds other files. The default folder and TASK-059's `/D=…\Jenab` are empty, so nothing changes. `appsentry` compares against `InstallLocation`, which the installer writes for the folder it actually used.
- **Markdown `ExtTagFilter`:** it only affects HTML written from Markdown, and the app writes none. I rendered `<script>`, `<style>`, `<textarea>` and `<b>` in the kit's Markdown view on both versions: the texts are identical. Markdown tests pass.
- **`audio`:** nothing uses it yet. **For TASK-083:** `DecodeSound` and `ReadSound` now fail on a damaged file instead of returning a truncated sound, and a damaged MP3 returns an error instead of panicking. A player should show that error.

## 3. The v0.10.0 workarounds

`grep -rn "v0\.10\." internal cmd`, each checked against v0.11.1:

| Where | Gap | On v0.11.1 | Change |
|---|---|---|---|
| `kit/tableblock.go` `pressed` | A table took Enter from the buttons in its rows (#2145) | Fixed in v0.11 (#2149, commit 54bca49, in v0.11.1) | **Dropped** the Enter shortcut: `pressed` is `Clicked()`. The tests for Enter on a row action, a file link, a heading and *Next page* pass. |
| `kit/tableblock.go` `heading` | MyGo's sortable headings took only a click (#2146) | Fixed in v0.11 (same commit) | Kept the kit's own headings, because switching would restyle them. The comment says v0.11 fixed MyGo's. |
| `kit/sidebar.go` | MyGo fills the focused chosen item with `Accent` | Unchanged | "v0.11.1" |
| `kit/split.go` | The divider is named "Divider", with no setting | Unchanged (`split.go:520`) | "still so in v0.11.1" |
| `kit/tester.go` | `HasText`/`Find` don't see a text field's text | `HasText` is byte-identical | "still so in v0.11.1" |
| `cmd/desktop/appsentry.go` | The updater left `DisplayVersion` | Fixed (#1952) | Kept for v0.10-built copies. Comment explains. |
| `files/view.go` | No player controls | Still none in `ui/video` | "(v0.11.1)" |

`SplitGap` and `SplitLimits` replace no workaround comment. They are listed in item 5.

## 4. The 20 samples

**The run:**
- `jenab-bench -samples` on 2026-12-04, with the bench app built from this branch (v0.11.1).
- A second run with a v0.10.0 bench build of the same `main` (fba1143). The app runs at 1600×1000 in dark mode.
- I compared the two runs pixel by pixel: the message area (x 390–1240) and the composer separately.
- The screenshots are uncommitted, in `bin/bench-0111/samples` and `bin/bench-0100/samples`.

**What differs between every pair, from the runs, not from MyGo:**
- the message time ("09:05 PM" against "09:06 PM");
- the order of the seeded chats in the chat list;
- the status bar's free memory;
- the composer's caret blink.

**What differs from MyGo:** the composer's text area is 1 px narrower on the end side. Every full line's end edge moves from x 1193 to 1192, and right-to-left text moves 1 px left. In sample 2 this makes "at" wrap to the second line. The messages themselves don't move.

| # | Sample | Messages | Composer |
|---|---|---|---|
| 1 | Persian | Same | Same lines, 1 px left |
| 2 | English | Same | **"at" wraps to the second line** (1 px narrower) |
| 3 | Persian with English | Same | Same lines, 1 px left |
| 4 | English with Persian | Same | Same (caret only) |
| 5 | Digits and punctuation | Same | Same lines, 1 px left |
| 6 | ZWNJ and joining | Same | Same lines, 1 px left |
| 7 | Brackets in RTL | Same | Same lines, 1 px left |
| 8 | Heading, Persian | Same, except sub-pixel anti-aliasing on a few pixels of «هفتگی» in the heading. You can't see it at 6× zoom. | Same lines, 1 px left |
| 9 | Persian quote | Same | Same lines, 1 px left |
| 10 | English quote with Persian | Same | Same lines, 1 px left (the Persian line) |
| 11 | Go code with tabs | Same | Same (caret only) |
| 12 | Inline code | Same | Same lines, 1 px left |
| 13 | English table | Same | Identical |
| 14 | Persian table | Same | Same lines, 1 px left |
| 15 | Persian list | Same | Same lines, 1 px left |
| 16 | Mixed numbered list | Same | Same lines, 1 px left |
| 17 | Nested list | Same | Identical |
| 18 | Link and email | Same | Same lines, 1 px left |
| 19 | Harakat | Same (the marks as in v0.10.0, like Chromium) | Same lines, 1 px left |
| 20 | Emphasis and emoji | Same | Same lines, 1 px left |

The style gaps of TASK-054 and TASK-082 remain: links not underlined, the table's frame and column lines, and the code block's corner *Copy*. MyGo's `ui/markdown/theme.go` still has no underline or row-lines setting.

## 5. New in v0.11 worth using later (not built)

| Feature | Where the app could use it |
|---|---|
| `TableColumn.Frozen`, `VirtualColumns` (#1973) | `kit/tableblock.go` for wide data tables on pages (P3): keep the first column and the check box column in view, and build only the columns in view. |
| `SplitLimits`, `SplitSecond`, `SplitGap` (#2051, #1969, #1997) | `kit/split.go` does both panes' least widths by hand (`fitSide`), and puts the side pane on the end by laying the split out right to left. `SplitLimits{FirstMin, SecondMin}` and `SplitSecond` would replace both. |
| `ui/command` `Palette` (#1612) | The rail's disabled *Search* ("comes with a later version") or a Ctrl+K command palette. |
| `Element.Truncated` (#1968) | `kit/table.go` `cut` measures text and compares it with the last frame's box, to show a tooltip on a cut heading or cell (5 call sites). `Truncated` reports the ellipsis directly. |
| `ListState.SelectionColor`, `SelectionTextColor` (#2510) | `TableBlock` themes `Accent`, `InactiveAccent` and `AccentText` around the table to get its muted row. A `SelectionColor` would do it on the list itself. |
| `AlertDialogWith` and destructive `AlertButton`s (#1981) | Delete confirmations (projects, chats, pages) with a red button. |
| Focus rings brought into view (#2492) | Automatic. Tabbing to a button at a scroll's edge now shows its ring whole. |
| Disabled elements show tooltips (#1982) | The rail's disabled *Search* and *Schedules* already have tooltips that say why. They now show. |
| `Tester.DragFiles`, `TesterOptions.Now` | Upload tests (drop a file on the composer) and time-dependent tests without the fake clock. |
| `Element.Selecting`, physical padding edges, `richtext` Markdown tables | Smaller conveniences. Nothing in the app needs them now. |

## For DEVELOPMENT.md, Gate-2 and the SPEC (not edited)

- **`Docs/DEVELOPMENT.md` line 14:** `- MyGo comes through \`go.mod\`, pinned (v0.11.1), and its CLI is a \`tool\` there, so \`go tool mygo\` needs no install.`
- **`Docs/DEVELOPMENT.md` line 157:** `- MyGo is pinned in \`go.mod\` (v0.11.1). It is pre-v1 …` (rest unchanged).
- **`Docs/DEVELOPMENT.md` line 98**, add after "…shows *Jenab closed unexpectedly*.": `MyGo v0.11's App.Run sends the crash output to its own crash.log until the app takes it back at WhenReady; that file is in the same logs folder, and the next start makes a redacted log of it too (TASK-084).`
- **`Docs/Gates/Gate-2-Technical-Design.md` line 31:** "MyGo v0.10.0" → "MyGo v0.11.1".
- **`Docs/Gates/Gate-2-Technical-Design.md` line 72:** "(v0.10.0) and needs Go 1.27.3" → "(v0.11.1) and needs Go 1.27.3". v0.11.1 still needs 1.27.3.
- **`Docs/SPEC.md` line 84 (Crashes).** After "…as well as to stderr; the windowed app has no console." add: `MyGo's App.Run sends the crash output to its own crash.log in the same logs folder until the app takes it back as it becomes ready; a crash in between is kept there, and the next start treats it as the app's own (TASK-084).`
- **`Docs/SPEC.md` line 85.** After "A run that quits normally leaves no file." add: `, neither the app's nor MyGo's.`
- **`Docs/SPEC.md` line 1170:** "the kit can't rename it in v0.10.0" → "in v0.11.1".

## Checks

These ran on 3fdfe78, after the rebase onto `main` at a9de990, on v0.11.1:
- `go build ./...`: passes.
- `go vet ./...`: passes.
- `go vet -tags bench ./cmd/desktop`: passes.
- `go test -count=1 ./...`: passes (exit 0, 92 packages ok). No "after the element's state was read" panic anywhere. That includes the kit's pixel tests (`TestSidebar`, `TestSplit`, the light and dark shots) and P3-13's new tests.
- Phase 3's checks:
  - `go test ./internal/scenario/ -run Phase3`: `TestPhase3Acceptance` passes.
  - `go run ./cmd/jenab-scenarios check scenarios`: passes. That includes `phase3-acceptance`.
  - `go test -tags bench ./cmd/desktop ./cmd/jenab-bench`: passes. That includes P3-13's token and `-home` tests.
  - `TestPageSpeed` passes. Opening a page takes 346 ms to the filled frame, a table page 88 ms, a filter 262 ms. Scroll frames have a median of 3.8 ms, resize frames 3.0 ms. These ran while the bench app was being built. On fba1143 with an idle machine, they were 280, 73 and 60 ms, and 2.7 and 2.1 ms.
  - `TestPageTableCap` passes: at 640×480, 6 rows, 251 px, a 355.2 px block with 28.8 px left, the same as v0.10.0. At 1280×800, 11 rows, 431 px, 168.8 px left.
- Flaky under full-suite load, not MyGo. Each passes on its own, 3 of 3, here and on v0.10.0. Each failed once in the full run on fba1143, and neither failed in the two full runs after it.
  - `internal/desktop` `TestCLIKill`: "starting agent-desktop: context canceled".
  - `internal/native/shell` `TestAFileIsDeletedAndPutBack/light`: "the deleted file is still listed". It waits on an async folder reload.
  - Earlier in this work: `internal/project` `TestCrashExport`.

**What the rebase changed.** P3-13's files don't overlap with this commit's: `internal/native/state`, `internal/uistate`, `internal/scenario`, `cmd/jenab-bench`, and in `cmd/desktop` only `bench.go`, `bench_input.go` and `bench_test.go`. P3-13's diff adds no `.Key(` call and doesn't use MyGo under `internal/native`.

The one effect on this work is `bench.go`: the bench port now needs `JENAB_BENCH_TOKEN`. So I repeated the bench crash on a bench build of 3fdfe78. `jenab-bench -hold -keep`, then `jenab-bench -hold -home <same folder>`; scratch profile, fake key in `JENAB_BENCH_KEY_BENCH`, no system dialogs:
1. **While running:** `local/Jenab/logs` held this run's empty `.raw` and MyGo's empty `crash.log`.
2. **Without the token,** `POST /panic` gets 401 and nothing happens.
3. **With the token,** `POST /panic` with the key in the text gets 204. The `.raw` got 13 KB, `panic: bench: the key sk-bench-FAKE… leaked`. `crash.log` stayed empty. Nothing under `roaming` or `user`.
4. **Next start, same profile:** `crash-…-27656.log` (13 KB). Its first line is `panic: bench: the key [secret:provider:bench] leaked`. The key appears 0 times. `jenab.log` says "app: an earlier run crashed".
5. **Normal quit** (`POST /quit` with the token): only the redacted `.log` and `jenab.log` are left. No `.raw`, no `crash.log`, and no file in the profile holds the key.

**The rules:**
- No model requests. The bench used its local fake model.
- The only download was MyGo v0.11.1.
- Live checks used `jenab-bench` scratch profiles, with no system dialogs. Nothing ran against the user's own profile.
- No personal paths or IDs in the commit.
- The probes and the comparison tools were temporary, in the scratch folder, not committed.

## Follow-ups

- `appsentry.go` can be removed once no v0.10-built copy updates with the old updater.
- The kit's table headings could move to MyGo's sortable headings, now that they work from the keyboard.
- `RailTile`'s tooltip under the pointer in the narrow overlay takes the first Escape. It could be left out there if that's unwanted.
