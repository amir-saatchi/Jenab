# TASK-085 report: Jenab as an MCP server, read tools

Branch: `claude/youthful-einstein-d11b31`. Main-Session moves what it needs into the docs.

## Result

Other apps on this computer can read a Jenab project over MCP through `Jenab.exe mcp`, a stdio bridge to the running app over a user-only named pipe (option A of SPIKE-049). The setting is off by default. A Claude Code session in the desktop app (on Haiku) used the bridge from a bench build: with the setting off it got the setting-off text, and with it on it listed the project, read its card, ran a query, was refused an UPDATE and read a filtered page (see "Checks"). Every test listed in the ticket passes, and so do the live checks below.

## The SDK

- **`github.com/modelcontextprotocol/go-sdk v1.9.0`** serves the stdio side. The user approved adding it. `GOPROXY=off` throughout.
- **New `go.mod` lines:**
  - direct: the SDK;
  - indirect: `google/jsonschema-go v0.4.3`, `segmentio/asm v1.1.3`, `segmentio/encoding v0.5.4`, `yosida95/uritemplate/v3 v3.0.2`, `golang.org/x/oauth2 v0.35.0`, `golang.org/x/time v0.15.0`.
  - `go.sum` gained 16 lines.
- **How the bridge uses it:** `mcp.NewServer` plus `AddTool` (the low-level form) for each tool, with a handler that hands `tools/call` to the pipe. It runs on `mcp.IOTransport` over stdin and stdout. No JSON-RPC code from the spike is left.
- **Where the SDK fell short, and the thin wrappers that cover it** (all in `internal/mcpserver/bridge.go`):
  1. **Stdin EOF.** The SDK cancels in-flight calls at once on EOF, so a client that writes a request and closes stdin gets nothing. A `gate` reader holds the EOF back until every request has its answer, or `EndGrace` (5 s) has passed. The spike behaved the same way. A request the SDK never answers doesn't hold it for the whole grace: once no tool call runs and nothing has come or gone for 250 ms, the EOF goes through. The handler counts its call out in a `defer`, so a panic can't leave it counted. The SDK doesn't recover a handler's panic, which would end the whole bridge, so the handler recovers it, logs it and answers with an error result.
  2. **Cancelled requests.** On protocol versions before 2026-07-28, the SDK still answers a request the client cancelled. MCP says such a request gets no answer. A `tap` writer drops that answer (it tracks IDs from the gate). On 2026-07-28 and later the SDK drops it itself, so the tap reads the agreed version from the `initialize` answer and keeps a cancelled ID only on the older versions, where that answer comes and takes it off. Numeric IDs are keyed as the SDK makes them (`1.0` is `1`). Without the tap, `TestCancelNotification` failed.
  3. **Log noise.** The SDK logs its own life at Info, and logs `server run cancelled` at Error whenever the bridge ends its run. A level handler keeps Warn and above, minus that one message.
- **SDK behaviour to know, needing no workaround:**
  - The low-level `AddTool` doesn't check arguments against the schema. The app checks them: the agent tools through `tool.Run`, the others in `MCPService`.
  - An unknown tool name gets a JSON-RPC error (`-32602 unknown tool "insert"`), not a tool result.
  - `tools/list` comes back sorted by name.
  - Every result carries `_meta["io.modelcontextprotocol/serverInfo"]` next to Jenab's `jenab/untrusted`.
  - `tools/call` before `initialize` is refused (an MCP rule).
  - On the client side (used only in tests), `ClientSession.Close` waits for its own calls to finish, so it can't stand in for a client that disappears. The disconnect test closes the pipes instead.
- **Cancellation reaches the app both ways.** Both were checked with the real query engine and a recursive query that runs until stopped (`internal/app/mcp_test.go`):
  - SDK client `notifications/cancelled`: the app's query ended 11 ms after the cancel.
  - Client gone (stdin and stdout closed): the query ended 209 ms later (the test's `EndGrace` is 200 ms).

## What changed

- **`internal/mcpserver`** (new) holds the spike's channel, pipe and bridge, kept as they were except where noted. The spike's fixes are kept:
  - overlapped I/O on both ends;
  - an SDDL with the owner and a medium-integrity no-read-up/no-write-up label;
  - the dialer's owner check. Reading the owner of a pipe the app has already closed fails with `ERROR_PIPE_NOT_CONNECTED`. That is what made `TestChannelLimits` fail now and then: the connection past the cap is closed at once, and when the app's close came before the dialer's read, the read failure was reported as a stranger's pipe (owner `""`). Now such a read failure is `ErrClosedByApp` ("the app closed the connection at once; Jenab may be busy or quitting"). Any other failed read is tried again (3 times, 20 ms apart) and then refused with its error. Only an owner that was read and is the user's passes; an empty or unreadable one never does;
  - `FIRST_PIPE_INSTANCE` and `REJECT_REMOTE_CLIENTS`;
  - the caps (64 pending, 64 calls, 64 watches), which refuse without reading as "app gone";
  - the 5 s first-line deadline and the 256 KiB request limit;
  - a `Close` that never blocks.

  The files:
  - `channel.go`: the envelope, the server, `Roundtrip`. New since the spike: `Server.Close` also stops running calls, which answer `"<tool> was stopped: Jenab is closing, or stopped letting other apps read its projects."` (see "Bugs found by the live checks"). A Close that lands after the tool returned keeps the tool's own result.
  - `pipe_windows.go`: the pipe, `Listen`, `NewDialer`.
  - `socket_other.go`: macOS and Linux, untested (see below).
  - `bridge.go`: `RunBridge` on the SDK, the watch, the gate and tap.
  - `host.go`: the app side. It starts and stops the server as the setting changes. If the pipe can't be made, it tries again with backoff (250 ms doubling to 10 s) while the setting is on, and `Host.Err` says why. Each retry timer has a number, so one that fired while the setting went off and on again does nothing, and only one chain of retries runs. `Host.Close` waits up to 2 s for the calls it stopped to write their answers, without holding the lock, so `Err` and `Set` answer meanwhile. `Host.Ready` is a channel closed while the pipe listens, and closed for good by `Close`, so no one waits on it past the app's end (`On` then tells whether it listens). A second `Close` does nothing.
  - `tools.go`: the 12 tools, built from `tool.Builtin` for the six agent tools.
  - `result.go`: results and marks.
  - `main.go`: `BridgeMain`.
- **`internal/app/mcp.go`** (new): `MCPService.Call` runs the tools of SPEC 8.12 with the agent's own tools, `tool.Env` (source `mcp:<client>`, chat `mcp-<client>`) and `tool.Output`, so the guard, the limits and the preview-and-ref rule hold. Without settings it uses the default `tool_preview_tokens`: `tool.Output` has no default of its own, and 0 would store every result as a ref.
  - Projects are opened with the new `project.Manager.OpenQuietly`: a call doesn't move the project up the recent list (no `TouchProject`) and sends the UI no Activity event. The user's own Open still does both, once per load. That "once per load" isn't new: before this ticket (`35e2365`) `Open` sent Activity and touched the project only when it loaded it. The one change is that when a call loaded the project quietly, the user's first Open afterwards does it. No UI relies on an Activity per Open: the native `Stores.Apply` has no case for `project:activity` (nothing in `internal/native` reads it), `ProjectService.Activity` has no caller outside tests, and no JS front end uses the event (the rest are in the docs).
  - Results larger than the preview are stored as refs under `cache/tool/mcp-<client>/` in the project's cache, as the agent's are. That is the one thing a call writes; the Settings text says so.
  - `read_page` runs the page through `ViewService.Page` (without its own open) and gives lower-case JSON: snake_case keys, empty fields dropped, and the screen-only fields (`took`, `params`, `keys`, `actions`) left out. A `value` keeps `false`, `""` and `null`, so a filter bound to them doesn't lose it. A block that can't be turned into JSON fails the call with its view and block named, instead of being dropped.
  - `search_history` always searches the whole project, and refuses a `scope` argument.
- **Marks:**
  - `_meta["jenab/untrusted"]` is on every result of project data.
  - The untrusted note comes first in `query`, `read_page`, `search_history`, `read_ref`, `search_ref` and `read_memory`.
  - Neither mark is on `list_projects` or on errors.
- **`cmd/desktop/main.go`:**
  - `Jenab.exe mcp` runs right after `sqlworker.IfWorker()`, in every build.
  - The app runs `mcpserver.Host`, follows the setting live, and closes it after `mygo.App.Run` returns, before the projects close.
  - `Started.MCPCommand` carries the command to copy.
  - The `mcpspike` hook (`cmd/desktop/mcpspike.go`) and the spike's environment switches are gone.
- **The setting:**
  - `config.Settings.MCPServer` (`mcp_server`, off in `default.yaml`).
  - In *Settings → General*: "Let other apps read my projects (MCP)", with the text "While Jenab runs, agents on this computer, such as Claude Code, can read your projects: their tables, memory, views and pages. They can't change your data; Jenab only keeps their large results in the project's cache, as it does the agent's. Turning this off disconnects them until they reconnect."
  - While it is on, an "Add to Claude Code, in PowerShell" row (on macOS and Linux, "in bash or zsh") shows `claude mcp add jenab -- <Jenab.exe path> mcp` with a Copy button. On Windows the path is always single-quoted for PowerShell, the default terminal there, where nothing inside is special (`$`, backticks and `%VAR%` stay as they are) except the five characters PowerShell takes as a single quote, `'` `‘` `’` `‚` `‛`, each written twice. **cmd.exe isn't covered:** it reads single quotes as text, so the command fails there for a path with spaces. On macOS and Linux the path is in single quotes, with each `'` written `'\''`.
  - While the setting is on and the pipe can't be made, the row shows an amber alert with `Host.Err` ("Other apps can't reach Jenab yet: … Jenab keeps trying."), polled every 2 s.
  - While the setting is off there is no pipe.
  - The bridge reads `config.yaml` with `config.LoadSettingsOrDefaults`, which never writes. With the setting off, no settings file, or one that can't be parsed (the app then runs on the defaults, where it is off), a call answers: "Jenab doesn't let other apps read its projects: its setting is off. In Jenab, turn on Settings › General › Let other apps read my projects (MCP), starting Jenab first if it isn't running, then call the tool again."
  - With the setting on and no app answering, it answers: "Jenab doesn't answer: it isn't running, or it couldn't open its connection for other apps (Settings › General then says why). Start Jenab, then call the tool again; this MCP server stays connected and works once Jenab answers." The bridge can't tell those two cases apart: either way no pipe answers.
- **`cmd/jenab-mcp-probe`** (new, Windows only, a dev tool like `cmd/jenab-bench`): the live checks below with real processes in a scratch home.
  - It reads none of the user's files. `-home` must lie in the temp folder (`os.TempDir`), as Windows finds both, so a junction inside temp that leads out of it doesn't pass. It is refused if a folder above it holds `registry.db`, `config.yaml`, `app.lock` (a data root), `projects` (a data folder) or `jenab.lock` (a project), which covers a new subfolder of a data folder the user chose anywhere; only whether those names exist is checked. This refuses every home when such a name sits above the temp folder, for example a `C:\projects` folder for a temp folder on C:. That is on purpose; the refusal names the folder and the name, and says to point TEMP and TMP elsewhere to run the probe. It is also refused if it is, holds or lies in the default data root or data folder, or sits directly in the profile, and, as before, if it isn't new, empty or marked by the probe.
  - It refuses an `-exe` that isn't the app built with `-tags bench`, from the build info Go writes into the exe, without starting it: another build would use the user's keychain, and the update step would run the real updater on it.
  - Its quit sends `POST /quit` again while the bench port refuses it, for up to 10 s (the port opens after the pipe), and kills its own app if it can't ask it. Once the app has ended, it stops asking and says so. The first rerun after the review failed on that: run 1 of the restart step quit too soon, so its app stayed up and run 2 found it. That copy, from the scratch build, was stopped by hand.
  - Main-Session may drop it if it isn't wanted in the repo.
- **`spikes/049-mcp-server`:** its README, `start.go` and `cmd/probe` now say they are superseded by `internal/mcpserver`, and that the spike build no longer works as written (the `mcpspike` hook is gone). The package still builds and tests by its path.

## Tests

All in `go test -p 2 -short ./...`.

- **`internal/mcpserver`:**
  - Pipe and security:
    - `TestPipeSecurity`, ported: the DACL; a deny-only "other" user and low integrity, each for read-only and read-write; reject-remote; a name taken first.
    - `TestPipeName`, `TestPipeAcceptNoData`, `TestPipeCloseWithoutServe`, `TestPipeInterruptAfterClose`, `TestPipeCloseGiveUp`, `TestPipeAcceptClose`.
  - The bridge:
    - `TestBridge`: a session, latency, the client's name, an unknown tool, exit on app quit.
    - `TestBridgeBeforeApp`: a bridge started before the app.
    - `TestBridgeStdinEOF` and `TestBridgeStdinEOFGrace`.
    - `TestBridgeAppQuitDuringCall` (new), `TestCloseAfterResult` (a Close after the tool returned keeps its result; it fails with the old code).
    - `TestBridgeSettingOff`, `TestBridgeCallsSideBySide`, `TestBridgeCallTooLarge`.
  - Cancellation: `TestCancelOnDisconnect`, and `TestCancelNotification` with string and numeric IDs, the cancel arriving after the call reached the app or in the same write.
  - Limits: `TestChannelLimits` (the connection past the cap is closed at once, seen at the dial as `ErrClosedByApp` or at the first read), `TestOwnerAfterAppClosed` (the owner read after the app closed fails with `ERROR_PIPE_NOT_CONNECTED`, which is `ErrClosedByApp`; the user's open pipe passes), `TestCallCap`, `TestWatchUnderCap` (a full cap leaves the watch alone), `TestRequestLimit`, `TestBadEnvelope`.
  - The host: `TestHost`; `TestHostListenFails` (three failed listens, then it works; turning the setting off stops the tries); `TestHostStaleRetry` (a timer that fires late does nothing); `TestHostOffOnDuringCall`; `TestHostCloseWaitsForAnswers`; `TestHostCloseUnlocked` (`Err` and `Set` answer while Close waits); `TestHostReady`, `TestHostReadyAfterClose`.
  - The handler: `TestHandlerPanicCountsOut` (after a panic no call stays counted, and an unanswered request then lets the EOF through in about 250 ms; it fails without the `defer`), `TestBridgeHandlerPanic` (the panic is an error result through the bridge).
  - The tracker: `TestTracker`; `TestTrackerCancelled` (a cancelled ID is kept only before 2026-07-28, and its answer takes it off); `TestTrackerNeverAnswered` (a request no one answers holds the EOF for about 250 ms, a running call for as long as it runs); `TestIDKey`.
  - The Unix socket (macOS and Linux only; vetted here, not run): `TestListenTightensRoot` (a 0755 root becomes 0700, the socket 0600) and `TestListenStaleSocket`. The tests' channel folders are short folders in `/tmp` there, as a socket's path must fit `sun_path` (104 bytes on macOS).
  - Others: `TestServerPanic`, `TestToolList`, `TestMark`, `TestClientName`, `TestSettingOff` (no file, on, off, a file that can't be parsed; the file is never changed).
  - Stdout purity: every bridge test reads stdout through a helper that fails on any line that isn't JSON.
- **`internal/app`:**
  - `TestMCPReadTools` (every tool, the guard, the errors), `TestMCPWhichProject`, `TestMCPReadPageJSON`, `TestSnake`.
  - `TestMCPLargeResultRef`: a 3000-row result becomes a ref under `cache/tool/mcp-<client>/`, and `read_ref` and `search_ref` read it.
  - `TestMCPMarks`.
  - `TestMCPReadsOnly`: no change-log, view, page or memory row is added; the project's open time stays and no Activity event goes out; a later Open by the user marks it.
  - `TestLowerJSONValues`, `TestMCPPreviewDefault`, `TestMCPStatus` (the Settings error).
  - `TestMCPLive`: SDK client → bridge → pipe → `Host` → services. It covers the annotations; the setting turned off ends the bridge, a new bridge gets the setting-off text, and turning the setting back on works on that same bridge (it checks that `Host` is on with no error). The app's MCP tests have no sleeps: `TestMCPReadsOnly` sets a known open time (2001) before the calls, and `TestMCPLive` waits on `Host.Ready`.
- **`internal/project`:** `TestOpenQuietly`.
- **`internal/native/state`:** `TestPollMCP`. **`cmd/desktop`:** `TestShellQuote`. **`cmd/jenab-mcp-probe`:** `TestBenchBuild` (the test binary and a non-Go file are refused; run by hand against a bench build, taken, and a plain build, refused) and `TestClaimHome` (a home outside the temp folder, under a folder holding each of the five names, or in a full folder is refused, and nothing is made; a new one is marked), `TestClaimHomeJunction` (a junction in temp that leads out of it is refused) and `TestQuitAfterEnd`.
  - `TestMCPLiveCancel` and `TestMCPLiveDisconnect`, with a real slow query.
- **Repeat runs** (after the third review round):
  - `internal/mcpserver` ×20, the whole package under `-p 2`, with `internal/app` ×3 running beside it for load: no failures. `TestOwnerAfterAppClosed` ×200. The first ×20 run under load hung in that new test: a client that connected and closed before `Accept` reached `ConnectNamedPipe` was dropped as "came and went", as `Accept` means to, and the test waited for it. The test now takes the app's end first, and every wait has a timeout. The owner flake didn't show in either run.
  - Before that (second round): `internal/mcpserver` ×20.
  - App MCP tests ×10, `TestOpenQuietly` ×3.
  - No failures.
- **Static checks:**
  - `go vet ./...` and `gofmt` (on the changed files) are clean.
  - `GOOS=linux` and `GOOS=darwin` vets of `./internal/...` pass, and so does a darwin/arm64 build of `internal/mcpserver` and `internal/app`.
  - `staticcheck` is clean on the new and changed code. It still reports issues in code this ticket didn't touch: `cmd/desktop` `updateService` used only under the bench tag, error strings in `internal/app/views.go` and `internal/native/state/openpages.go`, and a few unused helpers and test values in `internal/native` and `internal/project`.

## Checks with the built app

These were run with `cmd/jenab-mcp-probe` against the bench build (`go build -tags bench -ldflags -H=windowsgui ./cmd/desktop`; the bench build keeps keys in memory, never in the keychain). Each run used a scratch home in the session's temp folder: LOCALAPPDATA, USERPROFILE, APPDATA, TEMP and TMP all pointed inside it, so MyGo's single-instance lock stayed apart from any real Jenab. The project was a seeded scratch project, Coins.

| Check | Result |
|---|---|
| Bridge in an empty home | initialize in 50–220 ms; 12 tools; the setting-off text (no settings file reads as the defaults); no window; **0 files** made in the home; 0 non-JSON lines on stdout; exit 7 ms after stdin closed |
| Setting off, app running | no pipe (`no Jenab listens`); a call gets the setting-off text |
| Session, setting on | the app's pipe answered 90–134 ms after start; every tool answered as expected (UPDATE refused by the guard, an unknown project lists the projects, `insert` is an unknown tool); latency through the bridge over 100 calls: `list_projects` median 1.1 ms / p95 2.0 ms, `query` 1.6 / 2.8 ms, `read_page` 2.7 / 4.5 ms; the bridge has no window; 0 non-JSON lines |
| **Graceful quit while a call runs** | a recursive query running; `POST /quit`: the call answered 45 ms later ("query was stopped: Jenab is closing…"), the bridge exited at 79 ms, the app at 78 ms |
| **App restart, first call** (SPIKE-049's open failure), 30 runs | a bridge started with the app down gets the not-running text; the app starts; its first call through that same bridge: median 94 ms, max 111 ms; then the app quits and the bridge exits (median 88 ms, max 120 ms after `/quit`). **0 of 30 failed**, no 90 s timeout |
| The same with the app killed (crash), 10 runs | first call median 110 ms, max 141 ms; bridge exit 56–66 ms after the kill; the next app took the pipe name each time. 0 of 10 failed |
| **Update with a bridge running** | v1 0.1.1 and v2 0.1.2, bench builds signed with a scratch test key; local feed folder; no installer, so no registry entries. Check, install, restart: the old copy ended 250 ms after restart, and the bridge exited with it (`the app quit`); the new copy's pipe answered 303 ms after restart; a new bridge read from it. The updater started the new copy; it was stopped afterwards (its path checked first) |
| **Claude Code** (2.1.335, the CLI the desktop app ships) | `claude mcp add -s local` from a scratch folder, with the scratch home in `-e`; `claude mcp get`: **✔ Connected**. A `claude -p` run (the user agreed to two short runs), with `--strict-mcp-config` and only this server allowed: the init showed the server `connected` with all 12 `mcp__jenab-task085__*` tools, but the model turn failed with "OAuth session expired and could not be refreshed". That CLI has no login of its own outside the desktop app, and logging it in would change the user's Claude settings, so the setting-off run wasn't tried. Removed with `claude mcp remove -s local`; Claude Code keeps an empty project entry for the scratch folder in its config |
| **Claude Code in the app, after the third review round** (the user approved one helper session on Haiku) | A bench build of the third round, a new scratch home in the temp folder seeded with Coins, and the server added at local scope only (`claude mcp add -s local jenab-task085`, scratch home in `-e`): **✔ Connected**. A Claude Code session in the desktop app, model `claude-haiku-5-5`, working folder the scratch folder, told to use only the `mcp__jenab-task085__*` tools and short synthetic prompts. 2 turns, 10 model requests (3 and 7), 6 tool calls. Setting off, app running: `list_projects` is an error with the setting-off text, word for word. Then the app was quit and started again with the setting on, and the same bridge (it had never reached the app) stayed connected: `list_projects` lists Coins; `project_card` gives the `prices` table (4 rows, key day+coin), the views `prices` and `trend`, the page `coins` and an empty bucket; `query` `SELECT coin, max(price) AS top FROM prices GROUP BY coin` gives BTC 91000, ETH 3100; `UPDATE prices SET price = 0` is an error: "the query was refused: line 1:1: a query must start with SELECT, WITH or VALUES, not `UPDATE`"; `read_page` `coins` with `coin: BTC` gives the two BTC rows in the table and the same two points in the chart. Afterwards the server was removed with `claude mcp remove -s local` (`claude mcp list` shows no Jenab server), the helper session was archived, and no scratch app is left running. No sign-in was made |
| Elevated app, normal bridge | not run: the user chose to skip the UAC prompt. `TestPipeSecurity` covers the DACL and the integrity label |
| **Rerun after the review fixes** (bench build of the second review round, a new scratch home in the temp folder) | empty home: initialize 120 ms, 12 tools, the setting-off text, 0 files made, 0 non-JSON lines, exit 9 ms after stdin closed, no window. Setting off: no pipe, the setting-off text. Session: pipe 180 ms after start, the guard refused UPDATE, 100 calls each: `list_projects` median 2.2 ms / p95 3.1 ms, `query` 2.8 / 3.5 ms, `read_page` 5.5 / 8.6 ms. Graceful quit during a call: the answer 63 ms after `/quit`, the app and the bridge gone at 109 ms. Restart ×30: first call median 135 ms, max 162 ms, bridge exit median 118 ms, **0 of 30 failed**. Kill ×10: first call median 176 ms, max 187 ms, bridge exit 61–78 ms, **0 of 10 failed**. The probe refused a plain build and a home outside the temp folder, and made nothing. Not rerun: the update check (it needs two signed builds; the fixes don't touch the updater) and Claude Code (not signed in; checked after the third round, in its own row) |
| Two logons of one user | not run: a second logon needs the account's password (e.g. `runas` as the same user), which this session can't enter. Note: the DACL grants the user's SID, so a second logon of the same user would reach the pipe. The pipe's name hashes the SID and the data root, so both logons find the same name, and `FIRST_PIPE_INSTANCE` lets only one app hold it |

To run the Claude Code check by hand with the user's own login:

```powershell
claude mcp add -s local jenab-test -e LOCALAPPDATA=<scratch>\h\l -e USERPROFILE=<scratch>\h\u -e APPDATA=<scratch>\h\r -e TEMP=<scratch>\h\t -e TMP=<scratch>\h\t -- "<scratch>\Jenab.exe" mcp
```

Before running it, start the app with `jenab-mcp-probe -step hold -hold 10m`, and pass `-on=false` for the setting-off run. Afterwards, `claude mcp remove -s local jenab-test`.

To rerun the probe:

```
go build -tags bench -ldflags -H=windowsgui -o <scratch>/b/Jenab.exe ./cmd/desktop
go build -o <scratch>/b/probe.exe ./cmd/jenab-mcp-probe
<scratch>/b/probe.exe -exe <scratch>/b/Jenab.exe -home <scratch>/h -step empty,seed,off,session,quit,restart -n 30
```

`-home` must lie in the temp folder. Keep it short: MyGo's socket lives in TEMP, and Windows refuses a socket path over about 100 characters. The update step also needs `-feed <folder>` and `-want <version>`, and builds signed as in DEVELOPMENT.md's "Testing updates".

## Bugs found by the live checks, fixed here

1. **Quit while a call runs left the client without an answer.** `Server.Close` ended only the watches: the bridge saw the app go and ended its session at once, and the SDK couldn't write the call's answer ("connection is closing"). A slow call also kept running in the app until the guard's 10 s limit. The fixes:
   - `Server.Close` now stops running calls with their own cause, and each answers with the closing text. A client that goes away is still told apart, and its call gets no answer, as before.
   - When the app goes, the bridge waits for open requests to get their answers (up to `EndGrace`) before it exits.
   - Covered by `TestBridgeAppQuitDuringCall` and the live "graceful quit" check.
2. `read_page` left empty objects (`"options":{}`) behind once their empty fields were dropped. Fixed, and the test checks it.

## Open points

- **The Unix socket (macOS, Linux) is untested on a real machine.** It is `<data root>/mcp.sock`:
  - created with mode 0600; `Listen` makes the data root 0700 even if it already existed, and fails if it can't;
  - a stale socket is removed only when a dial to it is refused or finds no file; any other dial error fails `Listen` rather than remove a socket that may be another copy's;
  - the dialer checks that the socket's owner is the user (`Lstat` uid).

  It builds and vets for linux and darwin, and its two tests are written, but no such machine was at hand.
- **Turning the setting off and on again within a moment can fail at first.** `FIRST_PIPE_INSTANCE` fails while a call's last connection (up to its 5 s end wait) still holds an instance. `Host` now tries again by itself (250 ms, doubling to 10 s) until it works or the setting goes off, and Settings shows the error meanwhile.
- **Turning the setting off ends running bridges,** as an app quit does (`the app quit`). Claude Code then shows the server as failed until it reconnects; the Settings text says so. A bridge started while the setting is off stays and works once it is turned on.
- **The bridge's stderr carries one Info line per call** (tool, time, error). Claude Code keeps stderr in its MCP logs.
