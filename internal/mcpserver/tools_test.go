package mcpserver

import (
	"encoding/json"
	"strings"
	"testing"
)

// The tools of SPEC 8.12, each with an object schema; every tool but
// list_projects takes project; search_history has no scope.
func TestToolList(t *testing.T) {
	want := []string{"list_projects", "project_card", "read_memory", "list_views", "list_pages", "read_page",
		"query", "describe_table", "read_config", "search_history", "read_ref", "search_ref"}
	tools := ToolList()
	if len(tools) != len(want) {
		t.Fatalf("%d tools, want %d", len(tools), len(want))
	}
	for i, tl := range tools {
		if tl.Name != want[i] {
			t.Errorf("tool %d is %s, want %s", i, tl.Name, want[i])
		}
		var s struct {
			Type       string                    `json:"type"`
			Properties map[string]map[string]any `json:"properties"`
			Required   []string                  `json:"required"`
		}
		if err := json.Unmarshal(tl.InputSchema, &s); err != nil || s.Type != "object" {
			t.Errorf("%s: schema %s: %v", tl.Name, tl.InputSchema, err)
		}
		_, hasProject := s.Properties["project"]
		if hasProject != (tl.Name != "list_projects") {
			t.Errorf("%s: project argument %v", tl.Name, hasProject)
		}
		if tl.Description == "" {
			t.Errorf("%s: no description", tl.Name)
		}
		if tl.Name == "search_history" {
			if _, ok := s.Properties["scope"]; ok {
				t.Error("search_history offers scope")
			}
			for _, r := range s.Required {
				if r == "scope" {
					t.Error("search_history requires scope")
				}
			}
		}
	}
	if !Known("query") || Known("insert") || Known("fetch_page") {
		t.Error("Known")
	}
}

// Project data carries _meta jenab/untrusted; the results that may hold
// outside text also start with the note; errors and list_projects carry
// no mark.
func TestMark(t *testing.T) {
	for _, name := range []string{"query", "read_page", "search_history", "read_ref", "search_ref", "read_memory",
		"project_card", "describe_table", "list_views", "list_pages", "read_config"} {
		r := Mark(name, TextResult("x", false))
		if r.Meta[UntrustedMeta] != true {
			t.Errorf("%s: meta %v", name, r.Meta)
		}
		if got := strings.HasPrefix(r.Text(), UntrustedNote); got != Noted(name) {
			t.Errorf("%s: note %v", name, got)
		}
	}
	if r := Mark("list_projects", TextResult("x", false)); r.Meta != nil || r.Text() != "x" {
		t.Errorf("list_projects is marked: %+v", r)
	}
	if r := Mark("query", TextResult("bad", true)); r.Meta != nil || r.Text() != "bad" {
		t.Errorf("an error is marked: %+v", r)
	}
	orig := TextResult("rows", false)
	Mark("query", orig)
	if orig.Text() != "rows" {
		t.Error("Mark changed its argument's content")
	}
}

func TestClientName(t *testing.T) {
	for in, want := range map[string]string{"Claude Code": "claude-code", "claude-ai": "claude-ai", "  ": "client",
		"Ünïcode Tool!!": "n-code-tool", strings.Repeat("ab", 30): strings.Repeat("ab", 20)} {
		if got := ClientName(in); got != want {
			t.Errorf("ClientName(%q) = %q, want %q", in, got, want)
		}
	}
}
