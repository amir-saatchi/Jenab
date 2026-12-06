//go:build mcpspike

package main

import (
	"context"

	"github.com/amir-saatchi/jenab/internal/appinfo"
	"github.com/amir-saatchi/jenab/internal/config"
	mcpserver "github.com/amir-saatchi/jenab/spikes/049-mcp-server"
)

// SPIKE-049: a build with the mcpspike tag has `jenab mcp`, the stdio
// bridge, and the app's MCP listeners, which serve only what
// JENAB_MCP_SPIKE asks for (off when it is unset).
func init() {
	mcpBridge = func() int {
		// The same data root the app uses, so the bridge finds its pipe
		// or its port file. No settings, lock or database are opened.
		paths, err := config.DefaultPaths(appinfo.Name)
		if err != nil {
			return 1
		}
		return mcpserver.BridgeMain(paths.Root)
	}
	mcpHook = func(ctx context.Context, d mcpDeps) func() {
		return mcpserver.StartApp(ctx, mcpserver.Deps{Projects: d.Projects, Views: d.Views, Log: d.Log,
			PreviewTokens: d.PreviewTokens}, d.Root)
	}
}
