package settings_test

import (
	"testing"

	"github.com/amir-saatchi/jenab/internal/config"
	"github.com/amir-saatchi/jenab/internal/native/kit"
	"github.com/amir-saatchi/jenab/internal/native/settings"
)

// Settings › General has one row for other apps (SPEC 8.12, TASK-087): a
// three-way choice, and with Read and change, Ask before changes with a
// line for each option. The command row shows while it is on.
func TestOtherAppsSetting(t *testing.T) {
	s := seed()
	s.Start.MCPCommand = `claude mcp add jenab -- 'C:\Apps\Jenab.exe' mcp`
	x := start(t, false, s)
	shows(t, x.tt, "Other apps (MCP)", "Read only", "Read and change")
	hides(t, x.tt, "Ask before changes", "Add to Claude Code")
	x.click(t, "Read and change")
	x.settle(func() bool { return x.saved().MCP == config.MCPModeChange })
	if got := x.saved().MCP; got != config.MCPModeChange {
		t.Fatalf("mcp = %q", got)
	}
	shows(t, x.tt, "Ask before changes", "Add to Claude Code")
	for _, o := range settings.MCPAsks {
		shows(t, x.tt, o.Label, o.Text)
	}
	x.click(t, "Ask every time")
	x.settle(func() bool { return x.saved().MCPAsk == config.MCPAskEvery })
	if got := x.saved().MCPAsk; got != config.MCPAskEvery {
		t.Errorf("mcp_ask = %q", got)
	}
	x.click(t, "Read only")
	x.settle(func() bool { return x.saved().MCP == config.MCPModeRead })
	if got := x.saved(); got.MCP != config.MCPModeRead || got.MCPAsk != config.MCPAskEvery {
		t.Errorf("mcp = %q, ask %q", got.MCP, got.MCPAsk)
	}
	hides(t, x.tt, "Ask before changes", "Let other apps change these projects", "Let other apps create projects (MCP)")
	shows(t, x.tt, "Add to Claude Code")
}

// A project's settings have its own switch for other apps, on by
// default: off keeps the project from them (mcp_off), on again takes it
// out of the list.
func TestOtherAppsCanUseThisProject(t *testing.T) {
	x := start(t, false, seed())
	x.click(t, "Project settings")
	shows(t, x.tt, "Other apps can use this project")
	x.focus(t, "Other apps can use this project")
	x.tt.Key(0, kit.KeySpace)
	x.settle(func() bool { return len(x.saved().MCPOff) == 1 })
	if got := x.saved().MCPOff; len(got) != 1 || got[0] != string(x.project) {
		t.Fatalf("mcp_off = %v", got)
	}
	x.tt.Key(0, kit.KeySpace)
	x.settle(func() bool { return len(x.saved().MCPOff) == 0 })
	if got := x.saved().MCPOff; len(got) != 0 {
		t.Errorf("mcp_off = %v", got)
	}
}

// With an mcp_off that can't be read, a project's settings say so and have
// no switch: it would change nothing (TASK-102).
func TestOtherAppsWithAnUnreadableMCPOff(t *testing.T) {
	s := seed()
	s.View.Settings.MCPOffUnread = true
	x := start(t, false, s)
	x.click(t, "Project settings")
	shows(t, x.tt, "Other apps can use this project",
		"Off for every project: mcp_off in config.yaml, the projects kept from other apps, can't be read. Settings lists what to correct.")
}
