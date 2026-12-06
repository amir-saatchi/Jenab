// Package mcpserver is Jenab as an MCP server (SPEC 8.12): `Jenab.exe
// mcp`, a stdio MCP server that an outside client such as Claude Code
// starts, is a bridge. It opens no window, takes no lock and opens no
// database: each tool call goes over a local channel (a named pipe on
// Windows, a Unix socket elsewhere) to the running app, which answers with
// its own services (app.MCPService), so the guard, the limits and the
// single writer stay in one place.
//
// The stdio side is the official go-sdk (8.7). The channel, the pipe and
// the bridge's watch come from SPIKE-049.
//
//   - channel.go: one JSON line in and one out, on a connection per call,
//     and the watch connection that tells a bridge the app quit.
//   - pipe_windows.go, socket_other.go: the channel's transport.
//   - bridge.go, main.go: the stdio server (RunBridge, BridgeMain).
//   - host.go: the app's side, on while the setting is on (Host).
//   - tools.go, result.go: the tools as clients see them, and their results.
package mcpserver
