package mcpserver

import (
	"encoding/json"
	"fmt"
	"slices"
	"sync"

	"github.com/amir-saatchi/jenab/internal/tool"
)

// Tool is one MCP tool as tools/list gives it. Every tool is read-only.
type Tool struct {
	Name        string
	Title       string
	Description string
	InputSchema json.RawMessage
}

// projectProp is the project argument every tool but list_projects takes.
const projectProp = `"project": {"type": "string", "description": "The project's name or ID, as list_projects gives them. May be left out when there is one project."}`

// AgentTools are the agent's own tools (internal/tool) offered over MCP,
// by name, with their descriptions and schemas and the project argument
// added. search_history keeps only the project scope: an outside client
// has no chat of its own.
var AgentTools = []string{"query", "describe_table", "read_config", "search_history", "read_ref", "search_ref"}

var (
	builtinOnce sync.Once
	builtin     map[string]tool.Tool
)

// Builtins are the agent's tools by name, made without a web client:
// fetch_page is never offered here.
func Builtins() map[string]tool.Tool {
	builtinOnce.Do(func() {
		builtin = map[string]tool.Tool{}
		for _, t := range tool.Builtin(tool.Deps{}) {
			builtin[t.Spec().Name] = t
		}
	})
	return builtin
}

var (
	listOnce sync.Once
	list     []Tool
)

// ToolList is the tools/list answer. The bridge gives it from the binary,
// so a client sees the tools before the app runs; the app runs the same
// tools by these names.
func ToolList() []Tool {
	listOnce.Do(func() { list = makeToolList() })
	return slices.Clone(list)
}

func makeToolList() []Tool {
	out := []Tool{
		{Name: "list_projects", Title: "List projects", Description: "The Jenab projects: name, ID and when each was last opened.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`)},
		{Name: "project_card", Title: "Project card",
			Description: "The project card the app's own agent reads first: the tables with their columns and row counts, the views and pages, and what each uses.",
			InputSchema: projectOnly()},
		{Name: "read_memory", Title: "Read project memory",
			Description: "The project's memory: what the user and the app's agent keep about the project, by section, with each section's revision.",
			InputSchema: projectOnly()},
		{Name: "list_views", Title: "List views", Description: "The project's saved views (tables, charts, stats, forms): ID, type, title and revision. read_config gives one's YAML.",
			InputSchema: projectOnly()},
		{Name: "list_pages", Title: "List pages", Description: "The project's pages: ID, title and revision. read_page gives a page's data.",
			InputSchema: projectOnly()},
		{Name: "read_page", Title: "Read a page's data",
			Description: "Runs a page's blocks as the page screen does, with the page's filters, and returns JSON: the filters with the values they bound, " +
				"then each block with a table's columns and first page of rows, a chart's series, a stat's value, or why the block can't show.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{` + projectProp + `,
				"id": {"type": "string", "minLength": 1, "description": "The page's ID, from list_pages."},
				"filters": {"type": "object", "description": "Filter values by param, such as {\"coin\": \"BTC\"}; leave out for the page's defaults."}
			},"required":["id"],"additionalProperties":false}`)},
	}
	for _, n := range AgentTools {
		t, ok := Builtins()[n]
		if !ok {
			panic(fmt.Sprintf("mcpserver: the agent has no tool %s", n))
		}
		s := t.Spec()
		desc := s.Description
		if n == "search_history" {
			desc = "Search the messages of every chat in the project for words. Returns snippets with chat IDs, turns and message IDs. " +
				"Words match at the start of words. substring: true also finds words inside longer words, more slowly."
		}
		out = append(out, Tool{Name: n, Description: desc, InputSchema: withProject(s.Schema, n == "search_history")})
	}
	for i := range out {
		var check any
		if err := json.Unmarshal(out[i].InputSchema, &check); err != nil {
			panic(fmt.Sprintf("mcpserver: %s's schema: %v", out[i].Name, err))
		}
		compact, _ := json.Marshal(check)
		out[i].InputSchema = compact
	}
	return out
}

// Known reports whether name is one of the tools.
func Known(name string) bool {
	return slices.ContainsFunc(ToolList(), func(t Tool) bool { return t.Name == name })
}

func projectOnly() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{` + projectProp + `},"additionalProperties":false}`)
}

// withProject adds the project argument to an agent tool's schema; noScope
// drops search_history's scope.
func withProject(schema json.RawMessage, noScope bool) json.RawMessage {
	var m map[string]any
	if err := json.Unmarshal(schema, &m); err != nil {
		panic(err)
	}
	props, _ := m["properties"].(map[string]any)
	if props == nil {
		props = map[string]any{}
		m["properties"] = props
	}
	var p map[string]any
	if err := json.Unmarshal([]byte(`{`+projectProp+`}`), &p); err != nil {
		panic(err)
	}
	props["project"] = p["project"]
	if noScope {
		delete(props, "scope")
		if req, ok := m["required"].([]any); ok {
			m["required"] = slices.DeleteFunc(req, func(v any) bool { return v == "scope" })
		}
	}
	b, _ := json.Marshal(m)
	return b
}
