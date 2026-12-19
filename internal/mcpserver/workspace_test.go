package mcpserver

import "testing"

// The workspace tools stay inside Jenab: another app over MCP gets none
// of them, so it can't read the linked folder (SPEC 8.5, 8.12).
func TestNoWorkspaceTools(t *testing.T) {
	for _, tl := range ToolList() {
		switch tl.Name {
		case "list_files", "read_file", "search_code":
			t.Errorf("MCP offers %s", tl.Name)
		}
	}
}
