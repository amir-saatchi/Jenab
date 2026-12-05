# SPIKE-049 — Jenab as an MCP server
**Type:** Spike
**Status:** Open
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
