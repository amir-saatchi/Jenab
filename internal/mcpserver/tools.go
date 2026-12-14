package mcpserver

import (
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/amir-saatchi/jenab/internal/tool"
)

// Tool is one MCP tool as tools/list gives it.
type Tool struct {
	Name        string
	Title       string
	Description string
	InputSchema json.RawMessage
	// Writes: the tool changes something, when the user's setting allows
	// it and, if it asks, after the user approves it in the app (SPEC
	// 8.12). The others only read.
	Writes bool
	// Replaces: a write that can replace what is there, such as a view
	// saved again, so its destructiveHint is true.
	Replaces bool
}

// ApprovalWait is how long a write's call waits for the user's answer in
// the app before it returns an error that says it waits for approval
// (SPEC 8.12); the card stays open for the same call again. The bridge
// waits this long more than for a read.
const ApprovalWait = 5 * time.Minute

// WriteTools are the tools that change a project or make one, in their
// order in the list.
var WriteTools = []string{"create_project", "create_table", "insert", "update_memory", "save_view", "save_page"}

// IsWrite reports whether name is a write tool.
func IsWrite(name string) bool { return slices.Contains(WriteTools, name) }

// approvalNote ends each write tool's description. The bridge lists the
// tools while the app is closed, so it can't depend on the user's setting.
const approvalNote = " Depending on the user's setting in Jenab, the write runs at once, or Jenab first asks the user to approve it in the app, " +
	"never over MCP: then the call waits for the answer, up to 5 minutes, and a denial comes back as an error with the user's note. " +
	"If no one answers in time, the card stays open: call again with the same arguments to get the answer, and the write runs at most once. " +
	"The user can undo it in Jenab, under the project's changes from other apps."

// projectProp is the project argument every tool but list_projects takes.
const projectProp = `"project": {"type": "string", "description": "The project's name or ID, as list_projects gives them. May be left out when there is one project."}`

// AgentTools are the agent's own tools (internal/tool) offered over MCP,
// by name, with their descriptions and schemas and the project argument
// added. search_history keeps only the project scope: an outside client
// has no chat of its own.
var AgentTools = []string{"query", "describe_table", "read_config", "validate", "search_history", "read_ref", "search_ref"}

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
	out = append(out, Tool{Name: "config_guide", Title: "Guide to views and pages",
		Description: "How to write views (table, chart, stat, form) and pages as YAML for save_view and save_page: the fields, filters, formats and page blocks. Read it before your first view or page.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`)})
	out = append(out, writeTools()...)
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

// writeTools are the write tools of SPEC 8.12.
func writeTools() []Tool {
	return []Tool{
		{Name: "create_project", Title: "Create a project", Writes: true,
			Description: "Create a new, empty Jenab project with this name. Only when the user asked for a new project; " +
				"Jenab must allow other apps to make changes. Other apps can then use the new project as any other." + approvalNote,
			InputSchema: json.RawMessage(`{"type":"object","properties":{
				"name": {"type": "string", "minLength": 1, "maxLength": 100, "description": "The project's name, such as \"PhD opportunities\"."}
			},"required":["name"],"additionalProperties":false}`)},
		{Name: "create_table", Title: "Create a table", Writes: true,
			Description: "Create a new table in the project, with column types, NOT NULL, a primary key, unique columns and match columns. " +
				"Only a new table: a table can't be changed or dropped over MCP, so its match columns are set here. " +
				"Every table needs a primary key. For items that come back on re-runs, such as rows found on the web, name match columns (match_on): " +
				"what identifies an item, such as title, organisation and date, not a link that may be missing or change. " +
				"Jenab then keeps one row per item, comparing those values folded (case, accents, spacing, punctuation and Persian and Arabic letter variants aside), " +
				"and insert with on_conflict skip adds only the new ones. " +
				"It goes through the same checks as the app's own schema changes." + approvalNote,
			InputSchema: json.RawMessage(`{"type":"object","properties":{` + projectProp + `,
				"name": {"type": "string", "minLength": 1, "maxLength": 64, "description": "The table's name: lower case letters, digits and _, such as opportunities."},
				"columns": {"type": "array", "minItems": 1, "maxItems": 100, "description": "The columns, in order.",
					"items": {"type": "object", "properties": {
						"name": {"type": "string", "minLength": 1, "maxLength": 64},
						"type": {"type": "string", "enum": ["TEXT", "INTEGER", "REAL", "BLOB"], "description": "Dates are TEXT as YYYY-MM-DD."},
						"not_null": {"type": "boolean", "description": "The column must have a value."}
					}, "required": ["name", "type"], "additionalProperties": false}},
				"primary_key": {"type": "array", "minItems": 1, "items": {"type": "string"}, "description": "The primary key's columns, such as [\"id\"]. An INTEGER key alone is filled in when a row leaves it out."},
				"unique": {"type": "array", "items": {"type": "array", "minItems": 1, "items": {"type": "string"}},
					"description": "Sets of columns whose values can't repeat, each a list, such as [[\"code\"]]."},
				"match_on": {"type": "array", "items": {"type": "string"}, "description": "The match columns: the columns that identify an item, such as [\"title\", \"institution\"]."}
			},"required":["name","columns","primary_key"],"additionalProperties":false}`)},
		{Name: "insert", Title: "Add rows", Writes: true,
			Description: "Add rows to a table, at most 50 a call. Each row is an object of column names and values. " +
				"Every row is checked against the column types and NOT NULL first; then all errors come back at once and nothing is written. " +
				tool.InsertMatching + " A call that would write nothing asks nothing." + approvalNote,
			InputSchema: json.RawMessage(`{"type":"object","properties":{` + projectProp + `,
				"table": {"type": "string", "minLength": 1, "description": "The table's name."},
				"rows": {"type": "array", "minItems": 1, "maxItems": 50, "items": {"type": "object"}, "description": "The rows, each an object of column names and values, such as {\"title\": \"PhD in Ecology\", \"deadline\": \"2027-01-15\"}."},
				` + tool.OnConflictSchema + `
			},"required":["table","rows"],"additionalProperties":false}`)},
		{Name: "update_memory", Title: "Edit project memory", Writes: true, Replaces: true,
			Description: "Edit one section of the project's memory, which every chat in the project reads: its goals, preferences, decisions and conventions. " +
				"content replaces the whole section, so keep what should stay; empty content deletes it. Memory holds intent, never values that live in tables. " +
				"expected_revision is the section's revision as read_memory shows it, 0 for a new section; if it changed since, the edit is refused with its current content." + approvalNote,
			InputSchema: json.RawMessage(`{"type":"object","properties":{` + projectProp + `,
				"section": {"type": "string", "minLength": 1, "description": "The section's name, such as goals."},
				"content": {"type": "string", "description": "The whole new text of the section; empty deletes it."},
				"expected_revision": {"type": "integer", "minimum": 0, "description": "The section's revision as read_memory shows it; 0 if it isn't there."}
			},"required":["section","content","expected_revision"],"additionalProperties":false}`)},
		{Name: "save_view", Title: "Save a view", Writes: true, Replaces: true,
			Description: "Save a view: a table, chart, stat or form that pages show, as YAML (read config_guide first). Its id names it; " +
				"saving an id that exists replaces that view, and then revision must be the one read_config showed. " +
				"The view is validated first and saved only without errors; the result lists every error with its line." + approvalNote,
			InputSchema: json.RawMessage(`{"type":"object","properties":{` + projectProp + `,
				"config": {"type": "string", "minLength": 1, "description": "The whole view as YAML."},
				"revision": {"type": "integer", "minimum": 1, "description": "The revision read_config showed; leave out for a new view."}
			},"required":["config"],"additionalProperties":false}`)},
		{Name: "save_page", Title: "Save a page", Writes: true, Replaces: true,
			Description: "Save a page: rows of views, headings, text and filters that the user opens in Jenab, as YAML (read config_guide first). " +
				"Every view it shows must be saved first. Its id names it; saving an id that exists replaces that page, and then revision must be the one read_config showed. " +
				"The page is validated first and saved only without errors." + approvalNote,
			InputSchema: json.RawMessage(`{"type":"object","properties":{` + projectProp + `,
				"config": {"type": "string", "minLength": 1, "description": "The whole page as YAML."},
				"revision": {"type": "integer", "minimum": 1, "description": "The revision read_config showed; leave out for a new page."}
			},"required":["config"],"additionalProperties":false}`)},
	}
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
