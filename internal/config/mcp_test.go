package config

import (
	"os"
	"reflect"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"
)

// p1 is a project's ID.
const p1 = "01KA0000000000000000000001"

// The MCP settings (SPEC 8.12, TASK-087).
func TestMCPDefaults(t *testing.T) {
	d := Defaults()
	if d.MCP != MCPModeOff || d.MCPAsk != MCPAskNever || len(d.MCPOff) != 0 || d.MCPOn() || d.MCPWrites() || !d.MCPProjectOn(p1) {
		t.Errorf("defaults: %q %q %v", d.MCP, d.MCPAsk, d.MCPOff)
	}
	s, probs, err := ParseSettings([]byte("mcp: change\nmcp_ask: every\nmcp_off: [" + p1 + "]\n"))
	if err != nil || len(probs) != 0 || !s.MCPOn() || !s.MCPWrites() || s.MCPAsk != MCPAskEvery || s.MCPProjectOn(p1) || !s.MCPProjectOn("p2") {
		t.Errorf("%+v %v %v", s, probs, err)
	}
	// Plain off reads as text, not as a YAML 1.1 bool.
	if s, probs, _ := ParseSettings([]byte("mcp: off\n")); s.MCP != MCPModeOff || len(probs) != 0 {
		t.Errorf("mcp: off: %q %v", s.MCP, probs)
	}
	s, probs, _ = ParseSettings([]byte("mcp: write\nmcp_ask: sometimes\n"))
	if s.MCP != MCPModeOff || s.MCPAsk != MCPAskEvery || len(probs) != 2 {
		t.Errorf("bad values: %q %q %v", s.MCP, s.MCPAsk, probs)
	}
}

// The old keys of TASK-085 and TASK-086 map to mcp while the file has
// none of its own, and they are no unknown settings.
func TestMCPLegacyKeys(t *testing.T) {
	for _, c := range []struct{ file, want string }{
		{"mcp_server: false\nmcp_writes: []\nmcp_create_projects: false\n", MCPModeOff},
		{"mcp_server: false\nmcp_writes: [" + p1 + "]\nmcp_create_projects: true\n", MCPModeOff},
		{"mcp_server: true\nmcp_writes: []\nmcp_create_projects: false\n", MCPModeRead},
		{"mcp_server: true\n", MCPModeRead},
		{"mcp_server: true\nmcp_writes: [" + p1 + "]\nmcp_create_projects: false\n", MCPModeChange},
		{"mcp_server: true\nmcp_writes: []\nmcp_create_projects: true\n", MCPModeChange},
		{"mcp_server: true\nmcp_writes: [p1, p2]\nmcp_create_projects: true\n", MCPModeChange},
		{"mcp_server: yes please\n", MCPModeOff}, // the wrong type counts as off
		{"mcp_writes: [" + p1 + "]\n", MCPModeOff},
		// mcp wins over the old keys, as after an older build saved them
		// again.
		{"mcp: read\nmcp_server: true\nmcp_writes: [" + p1 + "]\n", MCPModeRead},
	} {
		s, probs, err := ParseSettings([]byte(c.file))
		if err != nil || s.MCP != c.want || s.MCPAsk != MCPAskNever || len(probs) != 0 {
			t.Errorf("%q: mcp %q, ask %q, %v %v", c.file, s.MCP, s.MCPAsk, probs, err)
		}
	}
}

// At the start, the old keys become mcp, in the place of mcp_server, with
// default.yaml's comments; the user's other values and comments stay,
// and the old keys go. A file without them is left alone.
func TestMigrateSettings(t *testing.T) {
	path := writeConfig(t, "# mine\nui:\n  theme: dark   # I like it\n"+
		"mcp_server: true                     # old comment\n"+
		"mcp_writes: ["+p1+"]\n"+
		"mcp_create_projects: false\n"+
		"future_key: 1\n")
	migrated, err := MigrateSettings(path)
	if err != nil || !migrated {
		t.Fatalf("%v %v", migrated, err)
	}
	raw, _ := os.ReadFile(path)
	text := string(raw)
	for _, want := range []string{"# mine", "theme: dark", "# I like it", "future_key: 1",
		"mcp: change", "mcp_ask: never", "mcp_off: []", "read only) or change (read and change)"} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in\n%s", want, text)
		}
	}
	for _, gone := range []string{"mcp_server", "mcp_writes", "mcp_create_projects", "old comment"} {
		if strings.Contains(text, gone) {
			t.Errorf("%q stays in\n%s", gone, text)
		}
	}
	if i, j := strings.Index(text, "mcp: change"), strings.Index(text, "future_key"); i > j {
		t.Errorf("mcp isn't where mcp_server was:\n%s", text)
	}
	s, probs, err := LoadSettings(path)
	if err != nil || s.MCP != MCPModeChange || s.UI.Theme != "dark" || len(probs) != 1 || probs[0].Path != "future_key" {
		t.Errorf("%+v %v %v", s.MCP, probs, err)
	}
	if migrated, err := MigrateSettings(path); migrated || err != nil {
		t.Errorf("again: %v %v", migrated, err)
	}
	// A file that can't be parsed is left as it is.
	broken := writeConfig(t, "mcp_server: [\n")
	if migrated, err := MigrateSettings(broken); migrated || err != nil {
		t.Errorf("broken: %v %v", migrated, err)
	}
	if raw, _ := os.ReadFile(broken); string(raw) != "mcp_server: [\n" {
		t.Errorf("broken file changed: %q", raw)
	}
	// A missing file too.
	if migrated, err := MigrateSettings(path + ".none"); migrated || err != nil {
		t.Errorf("missing: %v %v", migrated, err)
	}
}

// MigrateSettings, then LoadSettings, on a real file for each old
// combination: the value read back is the mapped one, not the "off"
// default.yaml's node brings in, and the old keys are gone from the file.
func TestMigrateSettingsOnDisk(t *testing.T) {
	for _, c := range []struct{ name, old, want string }{
		{"on with writes", "mcp_server: true\nmcp_writes: [p1, p2]\nmcp_create_projects: false\n", MCPModeChange},
		{"on with create", "mcp_server: true\nmcp_writes: []\nmcp_create_projects: true\n", MCPModeChange},
		{"on alone", "mcp_server: true\nmcp_writes: []\nmcp_create_projects: false\n", MCPModeRead},
		{"on, no other keys", "mcp_server: true\n", MCPModeRead},
		{"off with writes", "mcp_server: false\nmcp_writes: [" + p1 + "]\nmcp_create_projects: true\n", MCPModeOff},
		{"missing", "mcp_writes: [" + p1 + "]\nmcp_create_projects: true\n", MCPModeOff},
	} {
		t.Run(c.name, func(t *testing.T) {
			path := writeConfig(t, "ui:\n  theme: dark\n"+c.old+"context:\n  tool_preview_tokens: 900\n")
			migrated, err := MigrateSettings(path)
			if err != nil || !migrated {
				t.Fatalf("migrated %v, %v", migrated, err)
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			for _, gone := range legacyKeys {
				if strings.Contains(string(raw), gone) {
					t.Errorf("%s stays in\n%s", gone, raw)
				}
			}
			s, probs, err := LoadSettings(path)
			if err != nil || len(probs) != 0 {
				t.Fatalf("load: %v %v\n%s", probs, err, raw)
			}
			if s.MCP != c.want || s.MCPAsk != MCPAskNever || len(s.MCPOff) != 0 {
				t.Errorf("read back mcp %q, ask %q, off %v; want %q\n%s", s.MCP, s.MCPAsk, s.MCPOff, c.want, raw)
			}
			if s.UI.Theme != "dark" || s.Context.ToolPreviewTokens != 900 {
				t.Errorf("other values lost:\n%s", raw)
			}
			if again, err := MigrateSettings(path); again || err != nil {
				t.Errorf("again: %v %v", again, err)
			}
		})
	}
	// A file with none of the old keys isn't touched.
	path := writeConfig(t, "ui:\n  theme: dark\n")
	if migrated, err := MigrateSettings(path); migrated || err != nil {
		t.Errorf("no old keys: %v %v", migrated, err)
	}
	if raw, _ := os.ReadFile(path); string(raw) != "ui:\n  theme: dark\n" {
		t.Errorf("a file with no old keys changed: %q", raw)
	}
}

// Any save drops the old keys, even when mcp is there already.
func TestSaveDropsLegacyKeys(t *testing.T) {
	path := writeConfig(t, "mcp: read          # mine\nmcp_server: true\nmcp_writes: ["+p1+"]\n")
	s, _, err := LoadSettings(path)
	if err != nil {
		t.Fatal(err)
	}
	s.MCPAsk = MCPAskEvery
	if err := SaveSettings(path, s); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	if text := string(raw); strings.Contains(text, "mcp_server") || strings.Contains(text, "mcp_writes") ||
		!strings.Contains(text, "mcp: read") || !strings.Contains(text, "# mine") || !strings.Contains(text, "mcp_ask: every") {
		t.Errorf("saved:\n%s", text)
	}
}

// oldSettings is Settings as a build before TASK-087 had it: the old MCP
// keys, and none of the new.
type oldSettings struct {
	DataFolder        string            `yaml:"data_folder"`
	Context           ContextSettings   `yaml:"context"`
	LLM               LLMSettings       `yaml:"llm"`
	Scheduler         SchedulerSettings `yaml:"scheduler"`
	Approvals         ApprovalSettings  `yaml:"approvals"`
	UI                UISettings        `yaml:"ui"`
	Updates           UpdateSettings    `yaml:"updates"`
	DevTools          bool              `yaml:"dev_tools"`
	DesktopControl    bool              `yaml:"desktop_control"`
	MCPServer         bool              `yaml:"mcp_server"`
	MCPWrites         []string          `yaml:"mcp_writes"`
	MCPCreateProjects bool              `yaml:"mcp_create_projects"`
}

// An older build reads a file this one wrote as it reads any file with
// keys it doesn't know: mcp, mcp_ask and mcp_off, and search (P4-05),
// are unknown settings, ignored, and its MCP setting is off. Its decode is this one's: the
// struct, then unknownKeys.
func TestOlderBuildReadsTheNewFile(t *testing.T) {
	path := writeConfig(t, "")
	s := Defaults()
	s.MCP, s.MCPAsk, s.MCPOff = MCPModeChange, MCPAskAlways, []string{p1}
	if err := SaveSettings(path, s); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	var doc yaml.Node
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	var old oldSettings
	if err := docRoot(&doc).Decode(&old); err != nil {
		t.Fatalf("the older build's decode: %v", err)
	}
	probs := unknownKeys(docRoot(&doc), reflect.TypeFor[oldSettings](), "")
	var paths []string
	for _, p := range probs {
		paths = append(paths, p.Path+": "+p.Msg)
	}
	if !strings.Contains(string(raw), "mcp_off: # projects (by ID) kept from other apps") {
		t.Errorf("mcp_off's comment went:\n%s", raw)
	}
	if strings.Join(paths, "; ") != "search: unknown setting, ignored; downloads: unknown setting, ignored; mcp: unknown setting, ignored; mcp_ask: unknown setting, ignored; mcp_off: unknown setting, ignored" ||
		old.MCPServer || len(old.MCPWrites) != 0 {
		t.Errorf("%v, %+v", paths, old)
	}
}
