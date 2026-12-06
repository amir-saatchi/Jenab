# SPIKE-049 report: Jenab as an MCP server

**Base:** `main` at f1adbfa. **Branch:** `claude/admiring-cerf-3e17d4`.
**Model requests:** one helper session on Haiku, which you approved. It made two short sets of read-only tool calls from Claude Code against the scratch project. One headless `claude -p` attempt failed at sign-in ("OAuth session expired") before it made any request; it cost 0.
**Keys:** none were read or used. The only secret is option B's bearer token, made at random per app start in a scratch folder.
**Data:** scratch homes only, with `LOCALAPPDATA`, `USERPROFILE`, `APPDATA` and `TEMP` pointed into the scratchpad. The user's projects and app data were never opened. Every process the tests started was ended. No real Jenab or Viso process was touched.
**Dependencies:** none added. MCP is a hand-written JSON-RPC loop; the pipe uses `golang.org/x/sys/windows`. No go-sdk, no go-winio.

## Answer

**Yes.** Option A works from Claude Code on a scratch project. `jenab mcp` is a thin stdio bridge that passes each tool call over a named pipe to the running app. The app answers with the agent's own tools and the page runner, so the guard, the limits, the single writer and the change log stay as they are. Claude Code listed all 12 tools and called them. A refused query and "Jenab isn't running" both read clearly.

**Recommendation: A only, on a named pipe.** Hold B back until some client needs HTTP. The reasons are in "A versus B" below.

## What was built

All of it is in `spikes/049-mcp-server/`, part of the main module (`./spikes` is in go.mod's `ignore`, so `./...` skips it). There is one hook in `cmd/desktop`, off by default.

| File | What |
|---|---|
| `proto.go` | JSON-RPC 2.0 and MCP: `initialize` (negotiates 2025-11-25, 2025-06-18, 2025-03-26 or 2024-11-05), `ping`, `tools/list`, `tools/call`. `ClientName` turns clientInfo.name into a source ID ("Claude Code" becomes `claude-code`). |
| `tools.go` | The tools (below). The agent's own tools from `internal/tool` run with a `tool.Env` for the project. Every result goes through `tool.Output`, the spike's own tools' included, so the 200-row and 4,000-token limits and the preview-and-ref rule (cut on a rune boundary) are the agent's. Only `project_card` comes whole, as the agent gets it. |
| `channel.go` | The bridge-to-app protocol: one JSON line in, one line out, on a new connection for each call. A `watch` connection gets `{"watching":true}` back, then stays open and ends when the app quits. While a call runs, the app reads its connection, and a close stops the call. A new connection has 5 s to send its request line of at most 256 KiB. The limits: 64 connections waiting for their line, 64 calls, 64 watches. The loopback TCP variant writes a token file. |
| `pipe_windows.go` | The named pipe: the user as owner, a DACL for the user only, a medium no-read-up, no-write-up label, reject-remote, first-instance, an owner check, and SQOS identification. |
| `bridge.go`, `start.go` | `jenab mcp` (`RunBridge`, `BridgeMain`) and the app side (`StartApp`). |
| `http.go` | Option B: Streamable HTTP in the app, on 127.0.0.1. |
| `seed.go`, `cmd/probe` | A scratch project. A real-process probe: it starts the spike build in a scratch home and runs `jenab mcp` as a client would. |
| `spike_test.go`, `security_test.go` | Tools, write and undo, both channels, the bridge end to end, HTTP checks, and the security probes. |
| `cmd/desktop/main.go`, `cmd/desktop/mcpspike.go` | Two hook variables, nil unless the build has the `mcpspike` tag. The tagged file sets them. `JENAB_MCP_SPIKE=pipe,tcp,http` picks the listeners; without it nothing listens. `JENAB_MCP_SPIKE_WRITES=1` turns on the spike's `insert`. |

**The mode.** `main()` checks `os.Args[1] == "mcp"` right after `sqlworker.IfWorker()`, before `mygo.App.SetName` and `RequestSingleInstanceLock`. The bridge reads only `config.DefaultPaths` (environment variables) to find the data root. It opens no settings, no registry, no lock and no database.

**Tools** (12; `insert` is the 13th, only with writes on). Every tool but `list_projects` takes `project`, by name (any case) or ID. It may be left out when there is one project, and a wrong name lists the projects.
- `list_projects`, `project_card`: `view.Card`, the same card the agent reads, with tables, columns, row counts, views and pages.
- `query`, `describe_table`, `read_config`: the agent's tools, unchanged.
- `search_history`: only the project scope, since an outside client has no chat.
- `read_ref`, `search_ref`: for query results stored as refs.
- `read_memory`: project memory by section, with revisions. User memory isn't exposed (an open decision, below).
- `list_views`, `list_pages`.
- `read_page`: `ViewService.Page` with the page's filters, as the page screen and `jenab-bench -page` run it. It returns JSON of the filters and blocks.
- **Untrusted marks:** wider than the agent's rule, because an outside client's model has none of Jenab's system prompt. The agent's `tool.Untrusted` is on `read_ref`, `search_ref`, `bucket_read`, `read_messages` and `fetch_page`. Of the tools offered here, only `read_ref` and `search_ref` have it; `search_history` is `ReadsDB` only. The rule here:
  - Every result of a project's data carries `_meta: {"jenab/untrusted": true}`.
  - The results that hold rows, messages, memory or stored file text, any of which may have come from outside, also start with a one-line note: `query`, `read_page`, `search_history`, `read_ref`, `search_ref` and `read_memory`.
  - `project_card`, `describe_table`, `list_views`, `list_pages` and `read_config` hold the project's structure (names, types, counts, YAML) and go without the note, to save tokens.
  - `list_projects`, errors and the write tool carry no mark.
  - The `instructions` from `initialize` say that results are data, not instructions.
- **Annotations:** every read tool has `readOnlyHint: true`, `openWorldHint: false`.

## Numbers

These were measured on this Windows 11 machine with the real `jenab-spike.exe`, on the scratch project (5 rows), unless a line says otherwise. Each pass ran the probe in new scratch homes, on both channels, with every step. The first pass is the original build. The second is after the first review. The third is after the second review, with the pipe on overlapped I/O. Call times are medians, with the p95 in brackets.

| What | First pass | After review 1 | After review 2 |
|---|---|---|---|
| App start until both channels answer | 177–434 ms | 125–384 ms | 133–238 ms |
| `jenab mcp` start until `initialize` answered | 76–78 ms warm, 209 ms first | 82–111 ms, 234 ms first | 64–67 ms, 193 ms first |
| Pipe, through the bridge (100 calls): `list_projects` / `query` / `read_page` | 2.2 (6.8) / 2.9 (6.0) / 4.5 (6.1) ms | 2.2 (9.2) / 2.7 (6.7) / 4.9 (11.9) ms | 1.3 (2.2) / 2.1 (2.8) / 3.8 (5.0) ms |
| TCP, through the bridge (100 calls): `list_projects` / `query` / `read_page` | 2.8 (3.6) / 3.4 (4.6) / 4.4 (6.2) ms | 2.7 (3.9) / 3.3 (4.7) / 4.9 (6.6) ms | 2.3 (3.2) / 2.7 (3.3) / 4.5 (5.9) ms |
| The channel alone, in-process test (200 calls) | pipe: `list_projects` 1.06 ms, `query` 1.6 ms; TCP: 1.1–1.7 ms and 1.6–2.5 ms | | TCP `list_projects` 1.7–1.9 ms (p95 2.6–2.9) |
| Option B, `query` over keep-alive HTTP (100 calls) | 2.4 (3.4) ms | 1.6–2.2 (3.3–3.9) ms | 1.6–2.2 (2.6–3.8) ms |
| Bridge exits after stdin closes, with no call running | 4–7 ms | 7–9 ms | 4–9 ms |
| Bridge exits after the app is killed | 89 ms pipe, 55 ms TCP | 61 ms, 51 ms | 115 ms, 49 ms |
| App restart: first good call after the restart began | 358 ms pipe, 363 ms TCP | 542 ms, 372 ms | 426 ms, 402 ms |

Calls still running when stdin closes get up to 5 s to answer first. On a restart, the app itself was ready in 133–285 ms over all passes.

| What | Result |
|---|---|
| `claude mcp list` health check, every configured server | 12.8 s in all; both spike servers showed "✔ Connected" |
| A stopped call: the app's query ends after the bridge closes its connection | 5–6 ms (in-process tests, pipe and TCP; the guard alone would stop it at 10 s) |
| Bridge stdout | 0 non-JSON lines in every run; logs go to stderr only |
| Bridge windows | 0 (the app had 4) |
| Files the bridge made in an empty home | 0 |

**Pipe or TCP doesn't matter for speed.** Both cost about 1 ms on top of the tool, and the tool itself is the rest.

## Checks of the mode

- **No window:** `EnumWindows` found 0 top-level windows for the bridge's PID.
- **No lock:** a bridge started while the app ran didn't pass its command line to the app; it served stdio. A bridge started against an empty home made no files: no lock, no `registry.db`, no `config.yaml`, no logs.
- **Only MCP on stdout:** the probe parsed every stdout line as JSON, with 0 failures. The bridge's own log is slog text on stderr, one line per call.
- **Exits when stdin closes:** 4–7 ms when no call runs. Calls still running get up to 5 s to answer first, so `printf '<request>' | jenab mcp` gets its answer (`TestBridgeStdinEOF`); past that they are cancelled.
- **Exits when the app goes:** from its start, the bridge tries a watch connection every second until the app answers (at once after a call reaches it). So a bridge started before the app, and never called, still exits when the app later quits (`TestBridgeBeforeApp`). The app answers a watch with `{"watching":true}`; only then does the bridge count it as open. A watch that ends before that line was refused (every slot taken, too many watches, or the app quitting), and the bridge tries again; it never reads that as the app gone (`TestWatchUnderCap`). When an open watch ends (pipe broken, TCP reset, or `Server.Close` on a normal quit), the bridge exits. `JENAB_MCP_STAY=1` keeps it running instead: its next call says "Jenab isn't running" until the app is back, and it watches again.
- **A stopped call stops in the app:** when the client cancels (`notifications/cancelled`) or the call times out, the bridge closes that call's connection. The app reads the connection while the call runs, so the close cancels the call's context, and the query stops: 5–6 ms later in `TestCancelOnDisconnect` and `TestCancelNotification`, against the guard's 10 s. A cancelled request gets no answer, as MCP says. Option B uses the HTTP request's context and the same `notifications/cancelled` handling.
- **Without the app:** `initialize` and `tools/list` answer from the binary itself, so the tools show. A call returns `isError` with: "Jenab isn't running. Start Jenab, then call the tool again; this MCP server stays connected and works once Jenab is open."

## The channel: pipe versus TCP

| | Named pipe | Loopback TCP + token file |
|---|---|---|
| **Another local user** | Can't open it: Access is denied. Tested with this user's token with the user SID made deny-only, which is another account in the same groups. | Can connect to the port, since nothing guards a loopback port. Can't read the token file (Access is denied, same stand-in), so every request is refused ("refused: the request has no valid token"). |
| **A process with no token** | No token is involved: the DACL decides. | Refused on every request (`TestTCPToken`). |
| **A low-integrity process of the user** | Can't open it, for reading and writing or for reading alone: Access is denied. The pipe's label is medium, no-read-up and no-write-up. The first pass's label, no-write-up alone, let a low-integrity process open the pipe read-only (tested). That would hold an instance and a slot. | **Can read the token file**, since files in the profile have no no-read-up label, and so can call the app. Labelling the file `S:(ML;;NRNWNX;;;ME)` blocked it (tested). |
| **Remote** | `PIPE_REJECT_REMOTE_CLIENTS`: opening through `\\127.0.0.1\pipe\…` (SMB) gave Access is denied. A pipe without the flag was reached that way (it answered "busy"). | 127.0.0.1 only. |
| **The name taken first** | The app creates the first instance with `FILE_FLAG_FIRST_PIPE_INSTANCE`; a second listener got Access is denied. The bridge also checks that the pipe's owner is the current user, so it refuses a pipe another user made first. The app sets that owner itself (`O:<user>` in the SDDL): an elevated app's default owner would be Administrators, which the check would refuse. Its label is set too (medium, no-read-up, no-write-up), so an elevated app's pipe still opens for the user's medium bridge and not for low integrity. The elevated case itself wasn't run (it needs a UAC prompt); the non-elevated tests show `O:<user>` and the same denials. | Another process could take the port first only if the app used a fixed port; the spike uses a random one. |
| **How the bridge finds the app** | `\\.\pipe\jenab-mcp-<16 hex>`: a hash of the user's SID and the data root, computed on both sides with no file. A scratch data root and the user's never meet. | `<root>\mcp-spike.json` with the port, token and PID, read on each dial. Each connection carries the token read with its port, so a restart between two dials can't mix them up. |
| **App restarts mid-session** | The next call opens the new pipe. A bridge that stays sees nothing go wrong. | The next dial reads the new file. A file left by a crash points at a dead port, which reads as not running. |
| **Code** | About 510 lines (`x/sys/windows`, plus `WaitNamedPipeW` through the lazy DLL). Both ends use overlapped handles: each read or write waits on an event the connection keeps for that direction, and a cancel (`CancelIoEx`) only asks, so the waiting call ends with `ERROR_OPERATION_ABORTED`. On synchronous handles a cancel blocked for 10 s (see "What failed"). The app's read for a closed connection is cancelled before it writes the answer. | About 100 lines. A dial that finds the port refused reads as "not running"; any other dial error is shown as it is. |
| **Other** | The default pipe security lets Everyone read: the stand-in for another user opened a pipe with default security for reading. An explicit DACL is required. | The token sits in a file for any reader of the profile at medium or, without the label, low integrity. |

**Choice: the named pipe.** It is as fast, needs no secret on disk, and its access check is the OS's. A same-user process at medium integrity can use either channel; that is the user's own trust boundary, as with the app's files.

The bridge opens the pipe with `SECURITY_SQOS_PRESENT|SECURITY_IDENTIFICATION`, so the app could learn the client's identity but never act as it.

The pipe's SDDL is `O:<user>D:P(A;;GA;;;<user>)S:(ML;;NRNW;;;ME)`; Windows shows the label back as `S:AI(ML;;NWNR;;;ME)`.

**Limits on the channel:**
- A connection counts against a limit only for what it is doing.
  - At most 64 connections wait for their request line. The next is closed at once. The line must come within 5 s and be at most 256 KiB, which it must be before the TCP token is checked. So 64 waiting connections hold at most 16 MB. A tool's arguments are far smaller: an SQL query, or the 50 rows `insert` takes at most. The bridge refuses a bigger call before it sends it, with a result the model can read: "the call is too large: … KiB, and Jenab takes at most 256 KiB in one call. Send less at once" (`TestRequestLimit`).
  - Once the request is read, the connection is a call (64 at most; more get "Jenab is busy … Try again") or a watch (64 at most; more are refused).
  - `TestChannelLimits` and `TestWatchUnderCap` cover these.
- An answer the bridge doesn't read is given up after 30 s.
- Closing a connection never blocks for long.
  - The pipe's `Close` cancels the I/O on the handle until none is left, without `FlushFileBuffers`. It gives up after 5 s with a log line; the handle is then closed when the stuck call ends (`TestPipeCloseGiveUp`).
  - The app waits at most 5 s for the bridge to read its answer.
  - A dial that waits for a busy pipe gives up when its context ends.
- **What a limit can't stop:** a process of the same user at medium integrity can hold the 64 waiting slots, 5 s at a time. Calls then fail with "Jenab closed the connection". Bridges keep their watches and don't exit. That process could read the user's files anyway, so it is inside the user's trust boundary, as with the app's own files.

## Real clients

**Claude Code** (2.1.335, the CLI that comes with the desktop app). Config, local scope:

```
claude mcp add -s local jenab -- "<path>\Jenab.exe" mcp
```

The spike also passed `-e LOCALAPPDATA=<scratch>\local` to aim at the scratch home; a real install needs no environment. Option B for comparison:

```
claude mcp add -s local --transport http jenab-b http://127.0.0.1:<port>/mcp -H "Authorization: Bearer <token>"
```

Results:
- `claude mcp list`: both "✔ Connected". `claude mcp get jenab-spike-b` printed the bearer token in plain text.
- **Run in a Claude Code session (Haiku):** 12 `mcp__jenab-spike-a__*` and 12 `mcp__jenab-spike-b__*` tools were listed, after "still connecting" at session start.
  - `list_projects`, `project_card`, `query` (GROUP BY), `read_page` with coin=ETH, and B's `query` all worked.
  - `query` with `DELETE FROM prices` came back as an error: "the query was refused: line 1:1: a query must start with SELECT, WITH or VALUES, not `DELETE`". The session judged it clear.
- **App closed mid-session:**
  - A: the bridge exited with the app. On the next call Claude Code started a new `jenab mcp` (a new PID, made after the kill), which answered "Jenab isn't running. Start Jenab, then call the tool again; …". The tools stayed listed, and Claude Code showed no failed or disconnected status.
  - B: the call failed with Claude Code's own text, "ECONNREFUSED: Unable to connect. Is the computer able to access the url?". It doesn't say Jenab is closed.
  - So exiting when the app goes costs nothing with Claude Code, which restarts a stdio server on the next call. Exiting also leaves no bridge holding `Jenab.exe` open across an update.
- **A change in Jenab while a client reads:** with writes on, an `insert` through option B (as another client) was seen by the bridge client's next `query`: the count went from 4 to 5. Nothing in the bridge or the app caches, so every call reads the database as it is. The reverse is not covered: the app's open page doesn't refresh on an outside write. I found no row-change event in the stores; pages re-run on config and link events, or on *Refresh*.

**Claude Desktop: not connected.** It would mean editing `claude_desktop_config.json`, the user's global client settings, which this ticket doesn't allow without asking. The config it would need:

```json
{ "mcpServers": { "jenab": { "command": "C:\\…\\Jenab.exe", "args": ["mcp"] } } }
```

It starts stdio servers the same way, so nothing different is expected.

## Option B, compared

| | A: bridge over a pipe | B: Streamable HTTP in the app |
|---|---|---|
| **Client setup** | One command, no secret: `claude mcp add jenab -- Jenab.exe mcp`. | URL, port and token copied from Jenab into the client. The token is stored in the client's config, and `claude mcp get` prints it. A random port changes every start, so a build needs a fixed or saved port, which another program may hold. |
| **Security** | The OS DACL and integrity label; no network listener at all. | Every check is the app's own. All of these passed in the real app: no token gives 401; a DNS-rebinding `Host: attacker.example` gives 403; a browser `Origin` gives 403; a `text/plain` body (a form post without preflight) gives 415; `GET` gives 405; an unknown session gives 404. Any local process, any user and low integrity included, can reach the port and try tokens. Sessions are capped at 64 (a new one past that ends the one used longest ago) and end after an hour unused. |
| **App closed** | The tools stay listed, and a call says "Jenab isn't running", in Jenab's words. | Connection refused, in the client's words; at a client's start the server shows as failed. |
| **Code** | Bridge and channel about 800 lines, pipe about 510. | About 240 lines, plus the same tools. |
| **Extra process** | One `jenab mcp` per client session, using the 64 MB binary. The extra `jenab-spike.exe` processes seen (bridges and query workers) used 31–33 MB each. | None. |

**Recommendation: A only.** A works with no secrets and no port, keeps working (and says so clearly) when the app is closed, and every client that runs local servers starts stdio ones. B only adds value for a client that can't start a process (a remote or web client), and that would bring the port, the token and the Origin rules with it.

Keep `http.go` as evidence. If a later client needs HTTP, the same `Session`/`Tools` code serves it.

## Writes: tried, not to ship

`insert` ran through the agent's tool, with `tool.Env.Source = mcp:claude-code`:
- `_jenab_changes` got `mcp:claude-code table:prices insert` (`TestInsertWrite`, and the probe after an HTTP insert).
- `ProjectDB.UndoChange` with that change ID reverted it, and the row was gone.
- **The spike's switch has no approval:** with `JENAB_MCP_SPIKE_WRITES=1`, whoever holds the pipe (the user's own processes) or option B's token gets `insert` with no approval and no notice in the app. It is a spike switch, never to ship; a build needs rule 4 below first.
- One side effect even for reads: a result over `tool_preview_tokens` is stored in the bucket at `cache/tool/mcp-<client>/<id>-0`, as the agent's are, so `read_ref` can read on. This is a cache write that expires.

**The rules a build would need:**
1. **Source:** `mcp:<client>`, where `<client>` is clientInfo.name in source-ID form. The name is what the client claims, so it labels; it doesn't prove. The source format (2.5) already accepts `<kind>:<id>`; add `mcp` to the list of kinds.
2. **One call, one change:** like the agent's write tools. Each call is one write request with its own change ID. Bulk limits are the agent's, such as 50 rows for `insert`.
3. **Undo:** there is no turn to undo. The app needs a place listing outside changes per project, by client and time, each with *Undo*, through `UndoChange` (by change ID) with the usual conflict rules. This is like a form's notice (2.6); a "From other apps" list in the project's activity would do.
4. **Approval in the app, never over MCP:**
   - The first write from a client in a project shows the approval card in the app, with a desktop notification and the badge rules of 8.8.
   - Options: *Once*, *Always for <client> in this project*, *Deny*.
   - The MCP call waits, with no transaction held. Past a wait limit (say 5 minutes) it returns an error that says the write is waiting for approval in Jenab.
   - No MCP tool can answer, list or change approvals. `_jenab_approvals` records the answer with source `user`.
   - Since Jenab can't know what the outside agent read, every MCP write counts as after untrusted content: Auto never auto-approves it, and deletes and schema changes ask every time, with no *Always*.
5. **Strict level:** every outside write asks.
6. **What writes:**
   - Allowed: `insert`, `update_memory` (with `expected_revision`, as the agent's), and `save_view`/`save_page` (with `revision`).
   - Not allowed: schema changes (no `request_schema_change`, since the schema agent is a model of the app), pipelines, `bucket_delete`, and user memory.
7. **Live updates:** an outside write should refresh the open pages that read the tables it changed. That needs a "tables changed" event from the store, which forms and the agent would use too. This is a build step, not covered here.
8. **Off by default:**
   - *Settings → Let other apps read my projects (MCP)*, off by default, with the `claude mcp add` command shown to copy.
   - Writes are a second switch, per project.
   - When reads are off, the bridge still lists its tools, and a call says how to turn them on.

## What failed or stays open

- **One flaky run, first pass:** the first `TestChannels/pipe` run had a `query` fail after 10 s, the guard's query limit, on a freshly built test binary. It didn't recur. Most likely a query worker's first start while the new binary was being scanned; each test env now runs one warm-up query before anything is timed.
- **A pipe hang, found and fixed in the review pass:** under repeated runs, `TestBridge/pipe` sometimes hung: a call waited out its whole timeout, or the bridge didn't exit after stdin closed (3 of 25 runs). The cause: `CancelIoEx` can come just before another thread enters `ReadFile` and miss it, and `CloseHandle` on a synchronous handle then waits for that read. The pipe connection now counts the reads and writes in progress, and `Close` cancels until none is left before it closes the handle. After the fix, 30 of 30 runs of `TestBridge/pipe` passed, in 50 s where the 25 runs before took 180 s.
- **A blocking cancel, found and fixed in the second review pass:** with the cancel and its call sent in one write, `TestCancelNotification` ran into its 10 s guard about once in 100 runs. A trace showed the cause: `CancelIoEx` itself took 10.004 s. On the bridge's synchronous handle, it blocked while a read or write began or ended on another thread, until the app's call finished. **The build must use overlapped I/O on both ends of the pipe.** The spike now does: each read, write and `ConnectNamedPipe` waits on its own event, so a cancel only asks and never waits. After the change, `TestCancelNotification` passed 300 of 300 runs, and the pipe tests 20 runs in a row.
- **TCP runs out of ports under load:** each call is a new connection, so each leaves a socket in TIME_WAIT. About 20 test runs of 800 calls in a row used up the client's ephemeral ports. The dial then failed with WSAEADDRINUSE ("Only one usage of each socket address"), which the TCP dialer reported as "Jenab isn't running". Now only a refused connection means not running; other dial errors show as they are. Real use makes far fewer calls, and the named pipe has no such limit. A build on TCP would need connections kept open across calls.
- **Headless `claude -p`:** it failed at sign-in, because the CLI that comes with the desktop app isn't signed in on its own. It made no request. The Claude Code check ran in a helper session instead.
- **`read_page` JSON:** it uses the Go field names (`"View"`, `"Table"`, `Columns`/`Rows`). That works, but a build should give it lower-case JSON tags, or a text form like `query`'s.
- **No graceful quit in the probe:** the probe killed the app. The normal quit path, where `stopMCP` closes the watches before the projects close, is covered only by the unit tests (`Server.Close`).
- **User memory:** whether outside agents may read the user's own memory, which spans projects, is the user's call. It is left out.
- **Self-update with a bridge running:** not tested. Bridges exit when the app quits, which should free `Jenab.exe` before the new copy starts. The build should check this.
- **One live stay-step failure, not reproduced:** in the first live probe of the third pass, on the pipe, the stay bridge's call after the app restart timed out at 90 s ("query took longer than 1m30s"). The app itself was ready in 120 ms, and the same build then passed every other step. The stay step then passed 6 runs on its own and 4 more full probe runs, at 251–404 ms. That makes 1 failure in 11 full runs. The probe didn't print the logs then; it does now. A 90 s wait is past the guard's 10 s query limit, so the time was most likely spent outside the query: opening the project or getting a worker. One lead: the query workers of a killed app outlive it for a moment (seen with a process sample), and the step kills the app and restarts it at once. A graceful quit wouldn't leave them. The build ticket's restart check should look at this.
- **Pipe name per session:** the name hashes the SID and the data root, not the Windows session. Two logons of one user at once (console and RDP) would collide, as MyGo's single-instance lock probably does too. Unchecked.

## Proposed SPEC text

**8.7, the "Not yet" bullet:** drop "Jenab as an MCP server, so that other agents can query a project's tables" (it moves to 8.12). In **11**, keep "MCP resources, prompts and sampling", and change "and Jenab as an MCP server (8.7)" to "MCP writes from outside agents until their approval surface is built (8.12)".

**New 8.12, Jenab as an MCP server (SPIKE-049):**

> Other agents on this computer, such as Claude Code or Claude Desktop, can read a project over MCP. `Jenab.exe mcp` is a stdio MCP server that the client starts. It is a bridge: it opens no window, takes no lock and opens no database. It branches off in `main()` before the single-instance lock. Each tool call goes over a named pipe to the running app, which answers with the same services and limits as the agent's tools, so the guard, the single writer, the change log, undo and live updates stay in one place.
>
> - **Off by default:** *Settings → Let other apps read my projects*. The setting shows the command to add Jenab to a client: `claude mcp add jenab -- "<path>\Jenab.exe" mcp`.
> - **The pipe:**
>   - Name: `\\.\pipe\jenab-mcp-<hash of the user's SID and the data root>`.
>   - Security: owned by the current user, with a DACL for that user only and a medium no-read-up, no-write-up label (`O:<user>D:P(A;;GA;;;<user>)S:(ML;;NRNW;;;ME)`); remote clients rejected; the first instance created with `FILE_FLAG_FIRST_PIPE_INSTANCE`.
>   - The bridge refuses a pipe whose owner isn't the current user, and opens it with `SECURITY_IDENTIFICATION`.
>   - There is no token and no TCP port.
> - **One connection per call:** one JSON request and one answer. Closing the connection stops the call in the app, so a client's cancel (`notifications/cancelled`) or timeout stops its query. A connection must send its request (at most 256 KiB) within 5 s. At most 64 wait for their request, 64 calls run and 64 watches are held. A watch connection, tried every second from the bridge's start and taken once the app answers `{"watching":true}`, tells the bridge when the app quits; the bridge then exits, and the client starts it again on the next call. When stdin closes, calls still running get 5 s to answer.
> - **App closed:** `initialize` and `tools/list` answer from the binary, so the tools show. A call returns an error result: "Jenab isn't running. Start Jenab, then call the tool again."
> - **Tools (read-only):**
>   - `list_projects`, `project_card`, `read_memory` (project memory only), `list_views`, `list_pages`, `read_page(id, filters)`.
>   - The agent's own `query`, `describe_table`, `read_config`, `search_history` (project scope), `read_ref` and `search_ref`, each with a `project` argument (name or ID; optional when there is one project).
>   - Results follow 3.7: every result goes through the agent's preview and ref rule. Every result of project data carries `_meta` `jenab/untrusted`; results holding rows, messages, memory or file text (`query`, `read_page`, `search_history`, `read_ref`, `search_ref`, `read_memory`) also start with a note that they are data, not instructions.
> - **Writes (later):** an outside agent's write records `mcp:<client>` as its source (2.5) and is approved in the app's approval card, never over MCP (8.8). It counts as after untrusted content at every level. It is undone from the project's list of changes from other apps (2.6).
> - **Not in v1:** Streamable HTTP (SPIKE-049 option B: it needs a port, a token copied into the client, and Host and Origin checks), user memory, schema changes and pipelines.

## Proposed build ticket

**TASK-xxx: Jenab as an MCP server, read tools (8.12).**
1. Add `modelcontextprotocol/go-sdk` (v1.8.0 or v1.9.0, already chosen in 8.7; ask first) for the stdio server side, or keep the spike's 200-line loop if the SDK's stdio server can't defer `tools/call` to a custom transport. Decide in the ticket.
2. Move the spike's `channel`, `pipe_windows` and `bridge` into `internal/mcpserver`, and the tools into an app service that uses `tool.Builtin` and `ViewService`. Keep the pipe on overlapped I/O at both ends: a cancel on a synchronous handle can block.
3. Add `Jenab.exe mcp` in `main()` after `sqlworker.IfWorker()`, in every build.
4. Add the setting, off by default, with the client command to copy. When it is off, the pipe isn't created.
5. Give `read_page` lower-case JSON or a text form.
6. Tests: the spike's `TestPipeSecurity` (DACL, deny-only user, low integrity, reject remote, name taken), bridge exit on stdin and on app quit (also for a bridge started before the app), cancel on disconnect and on `notifications/cancelled`, the channel limits, the not-running text, and stdout purity.
7. Check: self-update with a bridge running; two logons of one user; a graceful quit while a call runs; an elevated app with a non-elevated bridge; the first call after a crash and quick restart, while the old app's query workers may still run (one 90 s timeout in the spike, under "What failed").
8. macOS and Linux: a Unix socket in the data root, mode 0600, with an owner check. This needs its own small spike, or a section of this ticket.

**TASK-yyy: writes from MCP clients (after TASK-xxx).**
- `insert`, `update_memory`, `save_view` and `save_page`, with source `mcp:<client>`.
- The approval card outside a chat, with a notification and a wait limit.
- The per-project "From other apps" list with *Undo*.
- A "tables changed" event, so open pages refresh.
- A second switch per project.

## Changes after review

Main-Session's review found ten issues; all are fixed on this branch:
1. **The bridge exited with the app only after a successful call.** The watch now runs from the bridge's start and retries every second (`TestBridgeBeforeApp`).
2. **The owner check would refuse an elevated app.** The SDDL sets the owner (`O:<user>`) and the label (medium; no-read-up as well since the second review). The elevated case wasn't run.
3. **A stopped call kept running in the app.** The app reads the call's connection and cancels the call when it closes. `notifications/cancelled` cancels the call by request ID, and a cancelled request gets no answer (`TestCancelOnDisconnect`, `TestCancelNotification`, `TestSession`).
4. **Untrusted marks, and `read_page`'s cut.**
   - The marking rule is above, under "Tools".
   - Every result now goes through `tool.Output`, so `read_page` no longer cuts at 64 KB, which could split a rune (`TestMarks`).
5. **Connections before the first line.** They get 5 s to send it. Connections are capped at 64, plus 64 watches. The pipe's `Close` no longer calls `FlushFileBuffers` and never blocks (`TestChannelLimits`).
6. **A data race and a null ID.** `Session`'s client name and version are behind a mutex, read through `Info()`. `"id": null` gets -32600. `-race` needs cgo, which this machine lacks, so it wasn't run.
7. **`pipeListener.Close` could leak the waiting instance.** It now closes that instance itself, and connects to it only when an `Accept` waits (`TestPipeCloseWithoutServe`). After each app stop, `TestBridge` checks that no instance answers.
8. **Stdin EOF cancelled calls still running.** They now get up to 5 s to answer (`TestBridgeStdinEOF`).
9. **HTTP sessions, and the token file.**
   - Sessions are capped at 64 and end after an hour unused (`TestHTTPSessionCap`).
   - The token file's `.tmp` is removed when a write fails.
   - The writes switch's lack of approval is noted under "Writes".
10. **Tests and the probe.**
    - Fixed sleeps became waits on a condition, and the 5 s timeouts became 20 s.
    - Each test env runs a warm-up query.
    - The probe's `-home` needs its own marker.

Repeated runs then turned up a pipe hang in `Close`, described under "What failed or stays open". It is fixed.

**The second review** (of 4338ae7) found two Medium and seven Low points; all are fixed:
- **M1. A full limit could make a bridge exit while the app ran.**
  - The cause: the app counted a connection against the cap before it knew it was a watch.
  - Now a watch counts as open only after the app's `{"watching":true}`, and a refused one is retried.
  - The limits count waiting requests, calls and watches apart.
  - `TestWatchUnderCap` fills every waiting slot, then every watch. No bridge exits, and a refused bridge watches once there is room.
- **M2. A low-integrity process could open the pipe read-only.** The label is now `NRNW`. `TestPipeSecurity` opens it read-only at low integrity (denied), and shows that the old label allowed it.
- **L1. A cancel sent right after its call could be lost.** Each line is now taken in order on the bridge's reader goroutine (`Session.Begin`), which registers a call before the next line is read. The two test sleeps became waits on conditions: a start hook for the call, and the server's counts.
- **L2. A late interrupt could hit a closed handle.** `Interrupt` takes `busy` like a read, and does nothing once the connection is closed. A watchdog's `stop` waits for its last interrupt, so a `Clear` after it holds.
- **L3. `Close` could spin forever.** It gives up after 5 s, with a log line.
- **L4. `Accept` left no instance after `ERROR_NO_DATA`.** It now checks closed first and makes the next instance on every path. A client that came and went is dropped quietly (`TestPipeAcceptNoData`).
- **L5. The first line could be 8 MB before the token check.** It is now at most 1 MB.
- **L6. The probe's `-home` guard was too loose.** It now also refuses:
  - the real data root and data folder (from `config.DefaultPaths`), anything inside them, and anything that holds them;
  - the profile, its direct children, and anything that holds it;
  - a relative path.
  - The `filepath.Abs` error is handled. `TestClaimHome` covers these.
- **L7. Smaller points.**
  - (a) A TCP connection carries the token read with its port.
  - (b) A failed `initialize` keeps no HTTP session.
  - (c) The marks comment and the line above now name the agent's whole `Untrusted` set. In fact `search_history` isn't one: `history.go:134` is `read_messages`.
  - (d) `openPipe` honours the context.
  - (e) The HTTP idle expiry has a test.

Repeated runs of these fixes found two more problems, both under "What failed or stays open":
- `CancelIoEx` could block 10 s on a synchronous pipe handle. The pipe now uses overlapped I/O on both ends.
- TCP ran out of client ports under repeated test runs, and the dialer reported that as "not running". It now reports only a refused connection that way.

**The third review** (of 05ea315) found seven Low points; all are fixed:
1. **`Accept` and `Close` could miss each other.** A `Close` between `Accept`'s unlock and `ConnectNamedPipe` cancelled nothing, and the connect then waited for a client. Once the connect is pending, `Accept` now looks at closed again under the lock and cancels it itself. Either it sees the `Close`, or the `Close` comes after and its cancel finds the connect. `TestPipeAcceptClose` closes 200 listeners right after `Accept` starts. With the re-check turned off, it hung on run 54.
2. **The request line could be 1 MB before the token check.** It is now 256 KiB, so 64 waiting connections hold at most 16 MB. The bridge refuses a bigger call with a clear result (`TestRequestLimit`).
3. **`Close`'s give-up left the handle open for good.** The last read or write to end now closes it (`TestPipeCloseGiveUp`).
4. **A failed wait could free an `OVERLAPPED` the kernel still held.** If `GetOverlappedResult` fails while the call is still pending (`STATUS_PENDING`), the event and the `OVERLAPPED` are kept for good, with a log line, and the connection makes a new pair for its next call.
5. **`claimHome` compared paths only as given.** It now also compares them resolved through `GetFinalPathNameByHandle` (the deepest part that exists), so junctions, symlinks and 8.3 short names are caught. `TestClaimHome` adds junctions to the data root and the profile, and the data root's short name.
6. **L2 and L3 had no direct test.** `TestPipeInterruptAfterClose` and `TestPipeCloseGiveUp` (a held `busy` stands in for the stuck call) now cover them.
7. **An event per call.** Each connection now keeps one event and `OVERLAPPED` for reads and one for writes, and reuses them. `Accept` still makes one per connect.

The probe's stay step now fails when the call after the restart fails, and prints the bridge's stderr and the app's log.

## Checks before handing back

The commands below ran from the worktree root with `GOPROXY=off GOMEMLIMIT=1500MiB`. The spike goes by explicit path: `./spikes/049-mcp-server/...` matches no packages (`./spikes` is in go.mod's `ignore`), and `./...` skips it.

```
go build ./...
go vet ./...
go vet -tags mcpspike ./cmd/desktop/ ./spikes/049-mcp-server/ ./spikes/049-mcp-server/cmd/probe/
go vet ./spikes/049-mcp-server/ ./spikes/049-mcp-server/cmd/probe/
gofmt -l spikes/049-mcp-server/ cmd/desktop/main.go cmd/desktop/mcpspike.go
go test -p 2 -short ./...
go test -p 2 -count=1 ./spikes/049-mcp-server/ ./spikes/049-mcp-server/cmd/probe/
go test -p 2 -count=3 ./spikes/049-mcp-server/
go test -p 2 -count=30 -run 'TestBridge$/pipe' ./spikes/049-mcp-server/
go test -p 2 -count=300 -run 'TestCancelNotification' ./spikes/049-mcp-server/
go test -p 2 -count=20 -run 'TestBridge$/pipe|TestChannels/pipe|TestWatchUnderCap|TestPipeAcceptNoData|TestBridgeBeforeApp|TestCancelOnDisconnect|TestChannelLimits/pipe|TestPipeSecurity|TestBridgeStdinEOF|TestPipeCloseWithoutServe|TestPipeInterruptAfterClose|TestPipeCloseGiveUp|TestPipeAcceptClose|TestRequestLimit' ./spikes/049-mcp-server/
```

The last two were added in the second review pass. The TCP tests aren't repeated 20 times, since that runs out of client ports (see "What failed").

- **Third review pass:**
  - Build and every vet passed, gofmt listed nothing, and `go test -p 2 -short ./...` passed in every package.
  - The spike's tests passed once on the final tree. The pipe tests, with the four new ones, passed 20 of 20, and `TestCancelNotification` passed 300 of 300.
  - The live probe passed every step on TCP. On the pipe, the first run had the stay-step failure above, and 4 more full runs passed every step.
- **Second review pass:**
  - Build and every vet passed, gofmt listed nothing, and `go test -p 2 -short ./...` passed in every package.
  - The spike's tests passed once on the final tree, and three times in a row before that.
  - `TestCancelNotification` passed 300 of 300 runs and the pipe tests 20 of 20, after the overlapped change.
  - The live probe (`-step all`) passed every step on both channels, in new scratch homes.
  - The probe refused the real profile's Documents folder and the real data root as `-home`, before touching them.
- **First review pass:**
  - Build and every vet passed.
  - gofmt listed nothing.
  - `go test -p 2 -short ./...` passed in every package.
  - The spike's tests passed once on the final tree, and three times in a row before that.
  - `TestBridge/pipe` passed 30 of 30 runs after the `Close` fix.
  - The live probe (`-step all`, below) passed every step on both channels, in new scratch homes.
- **First pass:** the same checks passed, except that `internal/docx` `TestMutations` once reported "took 2.64s" against its 1 s wall-clock limit while other packages ran. It passed alone twice. This branch doesn't touch it.

## How to rerun

```
go test -p 2 -v ./spikes/049-mcp-server/
go build -tags mcpspike -o <scratch>\bin\jenab-spike.exe ./cmd/desktop
go build -o <scratch>\bin\probe.exe ./spikes/049-mcp-server/cmd/probe
<scratch>\bin\probe.exe -exe <scratch>\bin\jenab-spike.exe -home <scratch>\home [-channel tcp] [-step empty,seed,session,appgone,stay,http]
```

The probe and the tests only ever use scratch folders. The probe's `-home` must be an absolute path that is new or empty (the probe then marks it with `.jenab-mcp-probe`) or already holds that marker. It must stay clear of the real data root and data folder, and may not be the profile, one of its direct children, or a folder above it. Paths are compared both as given and resolved, so a junction, symlink or 8.3 short name to one of those is refused too. Any other folder is refused.

## Cleanup

- The spike servers were removed from Claude Code's local scope with `claude mcp remove`.
- The scratch homes and builds are in the session's scratchpad, outside the repo.
- No global Claude settings were changed.
