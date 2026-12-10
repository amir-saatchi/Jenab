package app

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/config"
)

// The UI read the settings, then another app created a project over MCP,
// which turned its writes switch on; the user then changed the theme
// without reading the settings again. The save keeps the new project's
// switch, and the theme changes.
func TestSaveChangesKeepsAProjectMadeOverMCP(t *testing.T) {
	e, _ := mcpEnv(t)
	ctx := context.Background()
	if _, _, err := e.settings.update(func(c *config.Settings) error { c.MCPCreateProjects = true; return nil }); err != nil {
		t.Fatal(err)
	}
	ui, err := e.svc.Settings.Get(ctx) // what the UI has
	if err != nil {
		t.Fatal(err)
	}
	res := callAsync(e, "claude-code", "create_project", `{"name":"PhD opportunities"}`)
	card := nextCard(t, e)
	if err := e.svc.MCP.Answer(ctx, card.ID, 0, chat.GrantOnce, ""); err != nil {
		t.Fatal(err)
	}
	if r := result(t, res); r.IsError {
		t.Fatal(r.Text())
	}
	made := e.settings.Get().MCPWrites
	if len(made) != 1 {
		t.Fatalf("writes on: %v", made)
	}
	next := ui.Settings
	next.UI.Theme = "dark"
	v, err := e.svc.Settings.SaveChanges(ctx, ui.Settings, next)
	if err != nil {
		t.Fatal(err)
	}
	if got := e.settings.Get(); got.UI.Theme != "dark" || !slices.Equal(got.MCPWrites, made) || !got.MCPCreateProjects {
		t.Errorf("after the save: theme %q, writes %v, create %v", got.UI.Theme, got.MCPWrites, got.MCPCreateProjects)
	}
	if !slices.Equal(v.Settings.MCPWrites, made) {
		t.Errorf("the view: %v", v.Settings.MCPWrites)
	}
	// Save, which replaces every setting, would have dropped it.
	if _, err := e.svc.Settings.Save(ctx, next); err != nil {
		t.Fatal(err)
	}
	if got := e.settings.Get().MCPWrites; len(got) != 0 {
		t.Errorf("Save kept %v", got)
	}
}

// MergeSettings writes only what changed from base to next.
func TestMergeSettings(t *testing.T) {
	base := config.Defaults()
	base.MCPWrites = []string{"a", "b"}
	base.LLM.Models = map[string]string{"mother": "x", "worker": "y"}
	cur := base
	cur.MCPWrites = []string{"a", "b", "c"} // added meanwhile
	cur.UI.Theme = "light"                  // changed meanwhile
	cur.LLM.Models = map[string]string{"mother": "x", "worker": "y", "schema": "z"}
	next := base
	next.MCPWrites = []string{"b", "d"} // a off, d on
	next.LLM.Models = map[string]string{"mother": "x2"}
	got, err := MergeSettings(base, next, cur)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got.MCPWrites, ",") != "b,c,d" {
		t.Errorf("mcp_writes: %v", got.MCPWrites)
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
	if same, _ := MergeSettings(base, base, cur); same.UI.Theme != "light" || len(same.MCPWrites) != 3 {
		t.Errorf("no change: %+v", same)
	}
}
