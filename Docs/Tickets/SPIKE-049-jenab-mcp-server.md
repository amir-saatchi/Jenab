# SPIKE-049 — Jenab as an MCP server
**Type:** Spike
**Status:** Done (option A, decided 2026-12-06)
**Gate:** 3
**Needs:** none

## Question
Can an outside agent, such as Claude Code or Claude Desktop, work with a Jenab project over MCP? It would read the tables, memory, views and pages, and later write through the same rules the app's own agent follows. SPEC 8.7 and 11 list "Jenab as an MCP server" as later work. This spike checks the design before a build ticket.

**The design to try (option A):** `jenab.exe mcp` is a thin bridge.
- The MCP client starts it over stdio, as it starts any local MCP server.
- In this mode Jenab opens no window, takes no lock and opens no database.
- It passes each MCP message over a local channel to the **running** Jenab app. The app answers with the same services its screens and agent tools use, so the lock, the single writer, the change log, undo, approvals and live updates all stay as they are.
- If the app isn't running, the bridge says so in a clear tool error.

**The option to compare (option B):** the running app serves MCP itself over Streamable HTTP on `127.0.0.1`, with a token. No bridge process, but it needs a port and token set up in the client.

**Ruled out (option C):** a separate program that opens the project databases itself. It would clash with the single writer and `jenab.lock`, bypass undo and live updates, and duplicate the services.

## Scope
Windows 11 only. The code lives in `spikes/049-mcp-server/` in the main module, so it can import `internal/` packages. The spike may add a small hook in `cmd/desktop` to start its listener. Keep that hook behind a build tag or an environment variable, off by default.

1. **The mode:**
   - `jenab mcp` must branch off in `main()` before `mygo.App.RequestSingleInstanceLock()`, as `sqlworker.IfWorker()` does. Otherwise it would hand its command line to the running app and end.
   - Check that it opens no window, takes no lock, writes nothing to stdout but MCP messages, and logs only to stderr or its own log file.
   - It must exit when the client closes stdin, and when the app goes away.
2. **The channel to the app:** compare two channels and pick one.
   - A Windows named pipe with an ACL for the current user only. Use `golang.org/x/sys/windows`, already in `go.mod`. No `go-winio` without asking.
   - Loopback TCP with a random token in a file in the app's data folder, as the bench port does with `JENAB_BENCH_TOKEN`.

   For each, record:
   - What another local user, or a process with no token, can do. The answer must be nothing.
   - The latency of one call.
   - How the bridge finds the app.
   - What happens when the app restarts mid-session.
3. **Read tools first:** the tools Claude would get, with the same limits as the agent's tools (3.7, 8.1).
   - `list_projects`, plus a way to pick the project, for example a `project` argument on each tool.
   - `query` (read-only, the same row and token limits) and `describe_table`.
   - `read_memory`, and the project card's table list.
   - `list_views` and `list_pages`, `read_config`, and a page's block data with its filters as `jenab-bench -page` reads it.
   - Optionally `search_history`.
   - Mark every result as untrusted data where the agent's tools do (8.8).
4. **Writes, to check and not to ship:**
   - Try one write, `insert` or `update_memory`, through the app's service.
   - Check what it needs: a change-log source for an outside agent (for example `mcp:<client name>`, 2.5 and 4.2), undo through the app's history, and the approval card in the app (8.8). An outside agent must never approve its own write.
   - Write down the rules a build would need. Don't build them.
5. **Real clients:**
   - Connect **Claude Code** to the bridge on a scratch project, with a scratch data folder.
   - If it's easy, connect Claude Desktop as well.
   - Record the config each client needs, and whether the tools show and work.
   - Record whether a change in Jenab while Claude reads shows up, and whether a refused or failing call reads clearly.
6. **Option B:** add the same read tools over Streamable HTTP in the app, behind the same off-by-default switch. Compare it with A on:
   - setup in each client;
   - security: token, Origin and Host checks, DNS rebinding;
   - working when the app is closed;
   - the code each needs.

## Rules
- **Dependency:** the official `modelcontextprotocol/go-sdk` is the SDK SPEC 8.7 already chose (SPIKE-024 tested v1.8.0). v1.9.0 is in the module cache. **Ask the user before adding it to `go.mod`.** Until then, a hand-written stdio JSON-RPC loop in the spike is fine. Use `GOPROXY=off`. No other new dependency without asking.
- **Data:** only scratch data folders the spike makes. Never the user's projects (`C:\Users\<user>\Jenab`) or app data (`%LOCALAPPDATA%\Jenab`). Never start the built app against them.
- **Clients:** add the spike server to Claude Code at project or local scope only, and remove it at the end. Don't change the user's global Claude settings without asking.
- **Network:** no live third-party pages, and the listener only on loopback or a local pipe. No model requests are needed. If one is, ask first.
- **Repo:** the repo is public, so no personal identifiers or user-name paths in code, logs or the report.
- **Docs:** don't edit `Docs/`. Main-Session writes the docs from the report.

## Done when
- The bridge works read-only from Claude Code on a scratch project, with the numbers and checks above recorded, including what failed.
- The pipe-or-TCP choice, with its security checks.
- The A-versus-B comparison, and a recommendation: A only, B only, or both.
- The rules writes would need (source, undo, approvals), and SPEC text proposed for 8.7 or a new section.
- A build ticket proposed: read tools first, then writes.
- A report at the branch root, `SPIKE-049-report.md`, as the other ticket sessions write theirs.

## Result
Ran on 2026-12-05 and 2026-12-06. **Option A works, and the spike recommends A only, on a named pipe.** The code is in `spikes/049-mcp-server/` (with a `mcpspike`-tagged hook in `cmd/desktop`, off by default). The report is [reports/SPIKE-049-report.md](reports/SPIKE-049-report.md). No dependency was added: MCP is a hand-written JSON-RPC loop, and the pipe uses `golang.org/x/sys/windows`.

- **Claude Code:** a session listed all 12 read tools and called them on a scratch project. A `DELETE` sent as a query came back refused, with a clear reason.
- **The mode:** `jenab mcp` branches off in `main()` before the single-instance lock. It opens no window, takes no lock, makes no files, and writes only MCP JSON to stdout.
  - It exits 7–9 ms after stdin closes; calls still running get up to 5 s to answer.
  - It exits 51–89 ms after the app quits, also when it was started before the app and never called.
  - With the app closed, the tools stay listed and a call says "Jenab isn't running". Claude Code starts a new bridge by itself on the next call.
- **Speed:** a call through the bridge takes 2–5 ms (median), about 1 ms more than the tool itself, on a pipe or TCP alike.
- **The tools:** the agent's own `query`, `describe_table`, `read_config`, `search_history`, `read_ref` and `search_ref`, plus `list_projects`, `project_card`, `read_memory` (project memory only), `list_views`, `list_pages` and `read_page`.
  - Every result goes through the agent's preview-and-ref rule.
  - Every result of project data is marked untrusted, and the ones holding rows, messages, memory or file text also start with a note.
- **Pipe, not TCP:**
  - The pipe is owned by the user, with a DACL for the user only, a medium no-write-up label, remote clients rejected, and the first instance claimed.
  - Another user, a low-integrity process, an SMB client and a second listener were all refused.
  - With TCP, a low-integrity process could read the token file unless the file gets a no-read-up label.
- **A only, not B:**
  - Streamable HTTP in the app (option B) passed its token, Host, Origin, content-type and method checks.
  - But it needs a port and a token copied into the client (`claude mcp get` prints the token), and with the app closed the client only sees a refused connection.
- **A stopped call stops in the app:** closing a call's connection, or `notifications/cancelled`, ends the app's query 5–6 ms later.
- **Writes, tried and not to ship:**
  - A test `insert` was recorded in the change log as `mcp:claude-code`, and undoing it by change ID reverted it.
  - The report lists the rules a build needs: approval in the app's card, never over MCP; every outside write counted as after untrusted content; a per-project list of changes from other apps, with *Undo*; and a "tables changed" event so open pages refresh.
- **Review:**
  - The first review's three Medium points are fixed:
    - a bridge started before the app didn't exit when the app quit;
    - the owner check would refuse an elevated app;
    - a stopped call kept running in the app.
  - Its seven Low ones are fixed too.
  - A second review found two Medium points, now fixed:
    - a full connection cap could make a bridge exit while the app still ran; a connection now counts only once its op is read, and a refused watch is retried;
    - the label let a low-integrity process open the pipe for reading; it is now `S:(ML;;NRNW;;;ME)`.
  - Its seven Low points are fixed too.
  - Repeated runs found two pipe problems on synchronous handles: a hang in `Close`, and `CancelIoEx` blocking for 10 s. The pipe now uses overlapped I/O on both ends: `TestCancelNotification` passed 300 of 300 runs. The build ticket keeps overlapped I/O.
  - One connection per call over TCP can run out of client ports in tight loops (TIME_WAIT), another reason for the pipe.
  - A third review found no High or Medium points. Its seven Low points are fixed: a lost cancel between `Accept` and `Close`, a 256 KiB limit for one call, handles closed after a give-up, junctions and short names in the probe's folder guard, and tests for each.
- **One unexplained failure:** in 1 of 11 full live probe runs on the pipe, the first call after an app restart timed out at 90 s, though the app was ready in 120 ms. It didn't recur in 10 more runs. The probe now prints the bridge's and the app's logs when it fails, and the build ticket lists it as a check.
- **Not tested:**
  - Claude Desktop, because it needs the user's global client config.
  - An elevated app, because it needs a UAC prompt.
  - Self-update with a bridge running.
  - Two logons of one user.
  - `-race`, because it needs cgo.
- **Open for the user:**
  - Whether to accept "A only" and add SPEC 8.12.
  - The two proposed build tickets, read tools first and then writes.
  - Adding `modelcontextprotocol/go-sdk`, or keeping the spike's loop.
  - Whether outside agents may read user memory.

**Decided on 2026-12-06:**
- The user accepted option A only.
- The build uses the official `modelcontextprotocol/go-sdk`.
- User memory is left out of v1, as Main-Session recommended. The user can still decide otherwise.

SPEC 8.12 has the design. The build is [TASK-085](TASK-085-mcp-server-reads.md) for reads and [TASK-086](TASK-086-mcp-server-writes.md) for writes.
