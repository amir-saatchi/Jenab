package scenario

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/tool"
)

// TestRuleAfter: a rule with after applies only once the run's earlier
// fake calls matched its regexes in order, so a fake can keep state, such
// as a browser window that shows results only after a search.
func TestRuleAfter(t *testing.T) {
	s, err := Load(writeSet(t, map[string]string{
		"_set.yaml": `title: Window
tools:
  - name: look
    description: Read the window.
  - name: act
    description: Do something.
    schema: {type: object, properties: {text: {type: string}, press: {type: boolean}}}
rules:
  look:
    - after: ['^act .*"text":"lamps"', '^act .*"press":true']
      result: results for lamps
    - after: ['^act .*"press":true']
      result: the search page
    - result: a new tab
  act:
    - result: done
`,
		"a.yaml": `id: a
context: main
messages: [{text: Find lamps}]
asserts:
  - {type: tool_called, test: x, tool: look}
`,
	}))
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "_plays.yaml")
	if err := os.WriteFile(p, []byte(`scenarios:
  a:
    - calls: [{name: look, args: {}}]
    - calls: [{name: act, args: {press: true}}]
    - calls: [{name: look, args: {}}]
    - calls: [{name: act, args: {text: lamps}}]
    - calls: [{name: look, args: {}}]
    - calls: [{name: act, args: {press: true}}]
    - calls: [{name: look, args: {}}]
    - text: Found them.
`), 0o644); err != nil {
		t.Fatal(err)
	}
	sc, err := ReadScript(p)
	if err != nil {
		t.Fatal(err)
	}
	// A generous timeout: a slow or sleeping machine must not cut the run
	// short (review L11); a run that ends in an error says so.
	rep, err := RunSet(context.Background(), s, Options{Models: ScriptedModels(sc), Script: sc, Scale: 0.01, Timeout: 10 * time.Minute, Temp: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if run := rep.Runs[0]; run.Error != "" {
		t.Fatalf("the run failed: %s\n%s", run.Error, run.Transcript)
	}
	tr := rep.Runs[0].Transcript
	var got []string
	for _, l := range strings.Split(tr, "\n") {
		if prev, ok := strings.CutPrefix(l, "> "); ok && (prev == "a new tab" || prev == "the search page" || prev == "results for lamps") {
			got = append(got, prev)
		}
	}
	want := []string{"a new tab", "the search page", "the search page", "results for lamps"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("results %q, want %q\n%s", got, want, tr)
	}
	// A bad after regex is a load error.
	if _, err := Load(writeSet(t, map[string]string{
		"_set.yaml": "tools: [{name: look, description: x}]\nrules: {look: [{after: ['('], result: x}]}\n",
		"a.yaml":    "id: a\ncontext: main\nmessages: [{text: hi}]\nasserts: [{type: tool_called, test: x, tool: look}]\n",
	})); err == nil || !strings.Contains(err.Error(), "after[0]") {
		t.Errorf("bad after: %v", err)
	}
}

// Calls of the fakes without rules, of kinds sql, describe and config,
// count for after too, through the fakes themselves (review L10, round 2
// N13).
func TestRuleAfterOtherKinds(t *testing.T) {
	s, err := Load(writeSet(t, map[string]string{
		"_set.yaml": `title: Kinds
fixture: db.sql
configs: configs
tools:
  - {name: ask_db, description: Query., kind: sql, arg: sql, schema: {type: object, properties: {sql: {type: string}}}}
  - {name: show_table, description: Describe., kind: describe, arg: name, schema: {type: object, properties: {name: {type: string}}}}
  - {name: show_config, description: Config., kind: config, arg: id, schema: {type: object, properties: {id: {type: string}}}}
  - {name: look, description: Look.}
rules:
  look:
    - {after: ['^ask_db .*SELECT 1', '^show_table .*"t"', '^show_config .*"c1"'], result: all three}
    - {after: ['^ask_db ', '^show_table '], result: two}
    - {after: ['^ask_db '], result: one}
    - result: none
`,
		"db.sql":          "CREATE TABLE t (a INTEGER);",
		"configs/c1.yaml": "a: 1\n",
		"a.yaml":          "id: a\ncontext: main\nmessages: [{text: hi}]\nasserts: [{type: tool_called, test: x, tool: look}]\n",
	}))
	if err != nil {
		t.Fatal(err)
	}
	db, err := openFixture(t.Context(), s.Fixture)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	r := &run{sc: s.Scenarios[0], db: db}
	call := func(name, args string) string {
		res, err := r.fake(s.tool(name)).Run(t.Context(), tool.Call{Args: json.RawMessage(args), Env: &tool.Env{}})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return res.Text
	}
	for _, step := range []struct{ name, args, look string }{
		{"look", "{}", "none"},
		{"ask_db", `{"sql":"SELECT 1"}`, "one"},
		{"show_table", `{"name":"t"}`, "two"},
		{"show_config", `{"id":"c1"}`, "all three"},
	} {
		call(step.name, step.args)
		if got := call("look", "{}"); got != step.look {
			t.Errorf("after %s: %q, want %q", step.name, got, step.look)
		}
	}
}
