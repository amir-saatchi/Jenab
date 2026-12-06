package mcpserver

import (
	"os"
	"path/filepath"
	"testing"
)

// The bridge reads the setting as the app does: a missing file or one
// that can't be parsed gives the defaults, where the setting is off. It
// never writes the file.
func TestSettingOff(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	off := settingOff(path)
	if !off() {
		t.Error("no file: the setting reads as on")
	}
	for src, want := range map[string]bool{
		"mcp_server: true\n":  false,
		"mcp_server: false\n": true,
		"mcp_server: [oops\n": true, // can't be parsed
	} {
		if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := off(); got != want {
			t.Errorf("%q: off %v, want %v", src, got, want)
		}
		if b, _ := os.ReadFile(path); string(b) != src {
			t.Errorf("%q: the file changed to %q", src, b)
		}
	}
	if es, _ := os.ReadDir(dir); len(es) != 1 {
		t.Errorf("files in the folder: %d", len(es))
	}
}
