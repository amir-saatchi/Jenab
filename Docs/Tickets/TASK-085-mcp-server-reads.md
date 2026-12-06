# TASK-085 — Jenab as an MCP server: read tools
**Type:** Task
**Status:** Open
**Gate:** 3
**Needs:** SPIKE-049

## Goal
Other agents on this computer, such as Claude Code, can read a Jenab project over MCP, as SPEC 8.12 describes. SPIKE-049 showed the design works ([report](reports/SPIKE-049-report.md)), and the user accepted "option A only" on 2026-12-06. This ticket turns the spike into the product, read tools only. Writes are TASK-086.

## Scope
1. **SDK:** the official `modelcontextprotocol/go-sdk`, as the user chose on 2026-12-06. SPIKE-024 tested v1.8.0, and v1.9.0 is in the module cache.
   - **Ask the user before adding it to `go.mod`.** Say which version, and what `go.sum` pulls in.
   - The SDK serves the stdio side. Check that its server can hand `tools/call` on to the pipe, with cancellation (`notifications/cancelled`) reaching the app.
   - If a part of the SDK can't do that, write down where, and keep the spike's code for that part only.
2. **The package:** move the spike's `channel`, `pipe_windows` and `bridge` into `internal/mcpserver`, and the tools into an app service that uses `tool.Builtin` and `ViewService`. Keep the spike's fixes:
   - overlapped I/O;
   - the owner and label in the SDDL;
   - the caps that refuse without reading as "app gone";
   - the first-line deadline and the 256 KiB request limit;
   - a `Close` that never blocks.
3. **The mode:** `Jenab.exe mcp` in `main()` right after `sqlworker.IfWorker()`, in every build. Remove the `mcpspike` hook and the spike's environment switches.
4. **The setting:** *Settings → Let other apps read my projects (MCP)*, off by default, with the `claude mcp add` command to copy (the app's own path filled in). While it is off, the app creates no pipe and a call says how to turn it on.
5. **The tools of 8.12**, with the marks and limits it gives. `read_page` returns lower-case JSON, or a text form like `query`'s.
6. **macOS and Linux:** a Unix socket in the data root, mode 0600, with an owner check. Build and test it there if a machine is at hand; otherwise build it behind the platform split and record that it is untested.
7. **Tests:** port the spike's tests:
   - `TestPipeSecurity`: the DACL, a deny-only user, low integrity (read-only and read-write), reject-remote, and a name taken first.
   - Bridge exit on stdin EOF and on app quit, also for a bridge started before the app.
   - Cancel on disconnect and on `notifications/cancelled`.
   - The channel limits, and a full cap leaving the watch alone.
   - The not-running and setting-off texts, and stdout purity.
8. **Checks to run and record:**
   - Claude Code against a scratch project with the built app.
   - A graceful quit while a call runs.
   - An update with a bridge running: the bridge exits, and the new copy starts.
   - SPIKE-049's one unexplained failure: the first call after an app restart timed out at 90 s in 1 of 11 runs. Run the restart step at least 20 times with logs.
   - An elevated app with a non-elevated bridge, if the user agrees to a UAC prompt.
   - Two logons of one user, if possible.

## Rules
- Ask before adding go-sdk or any other dependency. `GOPROXY=off` otherwise.
- Only scratch data folders. Never the user's projects or app data, and never the built app against them.
- Add a test server to Claude Code at local scope only, and remove it at the end. No change to the user's global client settings without asking.
- No model requests are needed; ask before any.
- The repo is public: no personal identifiers or user-name paths.
- Don't edit `Docs/`; Main-Session writes the docs from the report.

## Done when
- Claude Code reads a scratch project through the built app with the setting on, and gets the setting-off text with it off.
- The tests above pass, and the checks are recorded with what failed.
- The SDK is in, or the report says which part it couldn't do and why.
- A report at the branch root, `TASK-085-report.md`.
