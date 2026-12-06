# TASK-085 — Jenab as an MCP server: read tools
**Type:** Task
**Status:** Done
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

## Result
Done on 2026-12-07. Report: [TASK-085-report.md](reports/TASK-085-report.md).

- **Built:** `Jenab.exe mcp` in every build, on the official `modelcontextprotocol/go-sdk` v1.9.0 for the stdio side.
  - The user approved the SDK and the modules it brings: `google/jsonschema-go`, `segmentio/asm` and `segmentio/encoding`, `yosida95/uritemplate`, `golang.org/x/oauth2` and `golang.org/x/time`. `golang-jwt` is only in `go.sum`.
  - Two thin wrappers cover the SDK's gaps:
    - a gate holds stdin EOF until running calls answer;
    - a tap drops answers to cancelled requests on protocols before 2026-07-28.
  - The handler recovers from a panic, because the SDK doesn't.
- **Code:**
  - `internal/mcpserver` holds the channel, the pipe, the Unix socket (untested), the bridge and the `Host`.
  - `app.MCPService` has the 12 tools of 8.12 with their marks; `read_page` returns lower-case JSON.
  - *Settings → General* has the switch and the command. The spike's `mcpspike` hook is gone, and `spikes/049-mcp-server` is marked superseded.
  - `project.Manager.OpenQuietly` opens a project for a client without touching the recent list or Activity.
  - The dev tool `cmd/jenab-mcp-probe` (Windows) runs the live checks on a bench build in a scratch home under the temp folder. It reads none of the user's files.
- **Live checks** on a bench build in scratch homes:
  - first call after an app restart, 30 of 30 (median 135 ms, max 162 ms), and 10 of 10 after a kill; SPIKE-049's 90 s timeout didn't come back;
  - a quit while a call runs answers in 45 ms;
  - an update with a bridge running works;
  - an empty home stays empty, and stdout carries only JSON.
- **Claude Code**, in a helper session on `claude-haiku-5-5` (2 turns, 10 model requests, 6 tool calls), at local scope on a scratch home:
  - with the setting off, the setting-off text came back word for word;
  - with it on, `list_projects`, `project_card`, a `query`, a refused `UPDATE` and `read_page` with a filter all worked.
- **Review:** three rounds.
  - Medium points, all fixed:
    - a pipe that couldn't be made left the switch on with no retry;
    - a panic could keep a call counted, so stdin EOF waited 5 s;
    - the probe read the user's real `config.yaml`; it now refuses any home outside temp or under a folder that looks like Jenab data.
  - The Low ones are fixed too, among them:
    - a quit that lost the closing answer;
    - `read_page` dropping `false`, `""` and `null` filter values;
    - reads that reordered the recent list;
    - PowerShell quoting, typographic quotes included;
    - a retry timer race;
    - an owner check that read a just-closed pipe's empty owner as a stranger's. It now says Jenab may be busy or quitting.
- **Not checked:** an elevated app (the user skipped the UAC prompt); two logons of one user; the Unix socket on macOS and Linux; `-race`, which needs cgo.
- **Left for later:** cmd.exe quoting (the command is for PowerShell). A `projects` folder above the temp folder, such as `C:\projects`, makes the probe refuse every home.
