package app

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/amir-saatchi/jenab/internal/config"
)

// The UI read the settings, then the project's own settings kept a
// project from other apps (mcp_off); the user then changed the theme
// without reading the settings again. The save keeps the project's
// switch, and the theme changes.
func TestSaveChangesKeepsAProjectKeptFromOtherApps(t *testing.T) {
	e, pid := mcpEnv(t)
	ctx := context.Background()
	ui, err := e.svc.Settings.Get(ctx) // what the UI has
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Settings.SaveChanges(ctx, ui.Settings, func() config.Settings {
		next := ui.Settings
		next.MCPOff = []string{string(pid)}
		return next
	}()); err != nil {
		t.Fatal(err)
	}
	made := e.settings.Get().MCPOff
	if len(made) != 1 {
		t.Fatalf("kept from other apps: %v", made)
	}
	next := ui.Settings
	next.UI.Theme = "dark"
	v, err := e.svc.Settings.SaveChanges(ctx, ui.Settings, next)
	if err != nil {
		t.Fatal(err)
	}
	if got := e.settings.Get(); got.UI.Theme != "dark" || !slices.Equal(got.MCPOff, made) || got.MCP != config.MCPModeRead {
		t.Errorf("after the save: theme %q, kept %v, mcp %q", got.UI.Theme, got.MCPOff, got.MCP)
	}
	if !slices.Equal(v.Settings.MCPOff, made) {
		t.Errorf("the view: %v", v.Settings.MCPOff)
	}
	// Save, which replaces every setting, would have dropped it.
	if _, err := e.svc.Settings.Save(ctx, next); err != nil {
		t.Fatal(err)
	}
	if got := e.settings.Get().MCPOff; len(got) != 0 {
		t.Errorf("Save kept %v", got)
	}
}

func TestMergeSettings(t *testing.T) {
	base := config.Defaults()
	base.MCPOff = []string{"a", "b"}
	base.LLM.Models = map[string]string{"mother": "x", "worker": "y"}
	cur := base
	cur.MCPOff = []string{"a", "b", "c"} // added meanwhile
	cur.UI.Theme = "light"               // changed meanwhile
	cur.LLM.Models = map[string]string{"mother": "x", "worker": "y", "schema": "z"}
	next := base
	next.MCPOff = []string{"b", "d"} // a taken out, d put in
	next.LLM.Models = map[string]string{"mother": "x2"}
	got, err := MergeSettings(base, next, cur)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got.MCPOff, ",") != "b,c,d" {
		t.Errorf("mcp_off: %v", got.MCPOff)
	}
	if got.UI.Theme != "light" {
		t.Errorf("theme: %q", got.UI.Theme)
	}
	if len(got.LLM.Models) != 2 || got.LLM.Models["mother"] != "x2" || got.LLM.Models["schema"] != "z" {
		t.Errorf("models: %v", got.LLM.Models)
	}
	// A map key removed meanwhile, which next left as it was, stays
	// removed, while next's change to another key counts.
	cur2 := base
	cur2.LLM.Models = map[string]string{"mother": "x"}
	next2 := base
	next2.LLM.Models = map[string]string{"mother": "x2", "worker": "y"}
	got2, err := MergeSettings(base, next2, cur2)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := got2.LLM.Models["worker"]; ok || len(got2.LLM.Models) != 1 || got2.LLM.Models["mother"] != "x2" {
		t.Errorf("models after a key removed meanwhile: %#v", got2.LLM.Models)
	}
	raw, _ := json.Marshal(got2.LLM.Models)
	if strings.Contains(string(raw), "null") || strings.Contains(string(raw), "worker") {
		t.Errorf("models: %s", raw)
	}
	// Nothing changed: cur as it is.
	if same, _ := MergeSettings(base, base, cur); same.UI.Theme != "light" || len(same.MCPOff) != 3 {
		t.Errorf("no change: %+v", same)
	}
}
