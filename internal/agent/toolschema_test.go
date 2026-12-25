package agent

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/desktop"
	"github.com/amir-saatchi/jenab/internal/mcpserver"
	"github.com/amir-saatchi/jenab/internal/provider"
	"github.com/amir-saatchi/jenab/internal/provider/fake"
	"github.com/amir-saatchi/jenab/internal/tool"
)

// freeForm are the arguments whose fields a schema can't declare: maps
// keyed by the user's column names or parameters, and a dependent's
// config, which has no type.
var freeForm = []string{
	"apply_migration.steps[].mapping",
	"apply_migration.steps[].rows[]",
	"apply_migration.updates[].config",
	"dry_run.inputs",
	"insert.rows[]",
	"mcp insert.rows[]",
	"mcp query.params",
	"mcp read_page.filters",
	"open_page.filters",
	"query.params",
	"run_pipeline.inputs",
}

// undeclared lists the places in a schema where an object has no declared
// fields, or a value no type.
func undeclared(path string, n map[string]any) []string {
	var out []string
	if alts, ok := n["anyOf"].([]any); ok {
		for _, a := range alts {
			out = append(out, undeclared(path, a.(map[string]any))...)
		}
		return out
	}
	props, _ := n["properties"].(map[string]any)
	switch {
	case n["type"] == nil && n["enum"] == nil,
		n["type"] == "object" && n["properties"] == nil:
		out = append(out, path)
	}
	for k, p := range props {
		out = append(out, undeclared(path+"."+k, p.(map[string]any))...)
	}
	if it, ok := n["items"].(map[string]any); ok {
		out = append(out, undeclared(path+"[]", it)...)
	} else if n["type"] == "array" {
		out = append(out, path+"[]")
	}
	return out
}

// Every tool declares the fields of its objects in its schema, not only
// in a text or a skill, since some APIs drop what isn't declared
// (TASK-090). A new free-form argument is added to freeForm on purpose.
func TestToolSchemasDeclareFields(t *testing.T) {
	schemas := map[string]json.RawMessage{}
	add := func(prefix string, ts ...tool.Tool) {
		for _, tl := range ts {
			schemas[prefix+tl.Spec().Name] = tl.Spec().Schema
		}
	}
	add("", tool.Builtin(tool.Deps{})...)
	add("", Tools()...)
	add("", (&schemaChange{}).applyTool())
	add("", desktop.NewManager(desktop.Deps{}).Tools()...)
	for _, m := range mcpserver.ToolList() {
		schemas["mcp "+m.Name] = m.InputSchema
	}
	var got []string
	for name, raw := range schemas {
		var n map[string]any
		if err := json.Unmarshal(raw, &n); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		got = append(got, undeclared(name, n)...)
	}
	slices.Sort(got)
	if !slices.Equal(got, freeForm) {
		t.Errorf("arguments without declared fields:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(freeForm, "\n"))
	}
	n := 0
	for _, raw := range schemas {
		n += len(raw)
	}
	t.Logf("%d tools, %d bytes of schema", len(schemas), n)
}

// The schema agent's request declares the step fields, while a call that
// strays from the schema still reaches the store: what the store takes,
// such as a type in lower case or null for a field left out, is applied,
// and what it doesn't is reported by path and counts as a try.
func TestSchemaAgentStepsAreCheckedByTheStore(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := schemaHarness(t)
		defer h.stop()
		c := h.newChat(chat.Chat{Title: "Prices"})
		h.fp.Push(schemaGoal("a prices table"),
			applyCall("s1", "Add prices.", `{"op": "create_table"}`),
			applyCall("s2", "Add prices.", `{"op": "create_table", "table": "prices", "columns": [{"name": "date", "type": "text", "default": null}], "primary_key": ["date"], "unique": null, "foreign_keys": null}`),
			read(fake.Text("done"), 5000))
		h.turn(c.ID, "make a prices table")

		calls := h.fp.Calls()
		if len(calls) != 4 {
			t.Fatalf("%d requests, want 4", len(calls))
		}
		i := slices.IndexFunc(calls[1].Tools, func(d provider.ToolDef) bool { return d.Name == "apply_migration" })
		if got, want := string(calls[1].Tools[i].Schema), string((&schemaChange{}).applyTool().Spec().Schema); got != want {
			t.Errorf("the request has the schema\n%s\nwant\n%s", got, want)
		}
		second := texts(calls[2].Messages)
		got := second[len(second)-1]
		for _, want := range []string{"4 tries left", "steps[0].table: is required", "steps[0].columns: is required", "steps[0].primary_key: is required"} {
			if !strings.Contains(got, want) {
				t.Errorf("the failed try has no %q: %s", want, got)
			}
		}
		if got := h.columns("prices"); !slices.Equal(got, []string{"date"}) {
			t.Errorf("columns %v", got)
		}
	})
}

// apply_migration is sent with every request of the schema agent, so its
// size is held down (SPEC 3.1).
func TestApplyMigrationSize(t *testing.T) {
	d := toolDef((&schemaChange{}).applyTool())
	n := provider.EstimateTokens(provider.Request{Tools: []provider.ToolDef{d}})
	t.Logf("apply_migration: about %d tokens", n)
	if n > 1200 {
		t.Errorf("apply_migration takes about %d tokens, over 1,200", n)
	}
}

// Only apply_migration checks calls against a looser schema than the one
// it shows. The two differ in the steps alone, where the looser one keeps
// what the shown one says about op and leaves the rest to the store, so
// every call the shown one allows passes it.
func TestApplyMigrationCheckIsLooser(t *testing.T) {
	all := append(append(tool.Builtin(tool.Deps{}), Tools()...), desktop.NewManager(desktop.Deps{}).Tools()...)
	for _, tl := range all {
		if s := tl.Spec(); len(s.Check) > 0 {
			t.Errorf("%s has a schema of its own for its check", s.Name)
		}
	}

	spec := (&schemaChange{}).applyTool().Spec()
	decode := func(raw json.RawMessage) (whole, steps, step map[string]any) {
		if err := json.Unmarshal(raw, &whole); err != nil {
			t.Fatal(err)
		}
		steps = whole["properties"].(map[string]any)["steps"].(map[string]any)
		return whole, steps, steps["items"].(map[string]any)
	}
	shown, steps, step := decode(spec.Schema)
	check, _, _ := decode(spec.Check)
	steps["items"] = map[string]any{
		"type":       step["type"],
		"properties": map[string]any{"op": step["properties"].(map[string]any)["op"]},
		"required":   step["required"],
	}
	if !reflect.DeepEqual(shown, check) {
		t.Errorf("the check is\n%v\nwant the shown schema with only a step's op\n%v", check, shown)
	}

	// The model and the token count get the shown one.
	d := toolDef((&schemaChange{}).applyTool())
	if string(d.Schema) != string(spec.Schema) || len(spec.Schema) <= len(spec.Check) {
		t.Errorf("the model sees %s", d.Schema)
	}
}
