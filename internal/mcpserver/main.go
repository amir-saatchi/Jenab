package mcpserver

import (
	"context"
	"log/slog"
	"os"

	"github.com/amir-saatchi/jenab/internal/appinfo"
	"github.com/amir-saatchi/jenab/internal/config"
	"github.com/amir-saatchi/jenab/internal/version"
)

// BridgeMain is `Jenab.exe mcp`: it serves stdio until the client closes
// it or the app goes, and returns the exit code. It opens no window, takes
// no lock and opens no database, and writes no file: it finds the app's
// channel from the data root, and reads config.yaml only to tell a call
// that finds no app whether the setting is off. It logs to stderr only;
// stdout carries MCP messages alone.
func BridgeMain() int {
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	paths, err := config.DefaultPaths(appinfo.Name)
	if err != nil {
		log.Error("mcp bridge: the app's folders", "err", err)
		return 1
	}
	log.Info("mcp bridge: start", "pid", os.Getpid())
	why := RunBridge(context.Background(), BridgeOptions{In: os.Stdin, Out: os.Stdout, Log: log,
		Dialer: NewDialer(paths.Root), SettingOff: settingOff(paths.Settings), Version: version.Get().Version})
	log.Info("mcp bridge: end", "why", why)
	return 0
}

// settingOff reads the setting from config.yaml, without writing it, as
// the app reads it: a file that can't be read or parsed gives the
// defaults, where the setting is off.
func settingOff(path string) func() bool {
	return func() bool {
		s, _ := config.LoadSettingsOrDefaults(path)
		return !s.MCPServer
	}
}
