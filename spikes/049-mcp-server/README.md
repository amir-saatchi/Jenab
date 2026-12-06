# SPIKE-049: Jenab as an MCP server

`jenab mcp` is a stdio MCP bridge to the running app over a user-only named pipe (option A). The app also serves the same tools over loopback TCP with a token file, and over Streamable HTTP (option B), for comparison. Everything is off unless the app is built with `-tags mcpspike` and started with `JENAB_MCP_SPIKE=pipe,tcp,http`.

The findings, numbers and recommendation are in `SPIKE-049-report.md` at the branch root (Main-Session moves them into the docs).

- `go test -p 2 -v ./spikes/049-mcp-server/`: tools and their marks, write and undo, the channels and their limits, the bridge (watch, stdin end, cancellation), HTTP checks, and the pipe and token-file security probes.
- `cmd/probe`: real processes in a scratch home (see the report's "How to rerun"). `-home` must be new or empty, or hold the probe's `.jenab-mcp-probe` marker.
