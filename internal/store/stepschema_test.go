package store

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// schemaNode is the part of a JSON Schema the step schema uses. Decoding
// refuses any other keyword: a new one must first be known to work on
// every kind of provider.
type schemaNode struct {
	Type        string                 `json:"type"` // no type arrays
	Description string                 `json:"description"`
	Enum        []string               `json:"enum"`
	Properties  map[string]*schemaNode `json:"properties"`
	Required    []string               `json:"required"`
	Items       *schemaNode            `json:"items"`
	AnyOf       []*schemaNode          `json:"anyOf"`
}

// text is the node's descriptions, its anyOf's included.
func (n *schemaNode) text() string {
	s := n.Description
	for _, a := range n.AnyOf {
		s += " " + a.Description
	}
	return s
}

// object is the node's object shape, its own or in its anyOf.
func (n *schemaNode) object(t *testing.T) *schemaNode {
	t.Helper()
	for _, a := range append([]*schemaNode{n}, n.AnyOf...) {
		if a.Type == "object" {
			return a
		}
	}
	t.Fatal("no object shape")
	return nil
}

func stepSchema(t *testing.T) *schemaNode {
	t.Helper()
	d := json.NewDecoder(bytes.NewReader(StepSchema))
	d.DisallowUnknownFields()
	var n schemaNode
	if err := d.Decode(&n); err != nil {
		t.Fatal(err)
	}
	return &n
}

func sameFields(t *testing.T, what string, n *schemaNode, want []string) {
	t.Helper()
	want = slices.Clone(want)
	slices.Sort(want)
	if got := sortedKeys(n.Properties); !slices.Equal(got, slices.Compact(want)) {
		t.Errorf("%s: the schema declares %v, the parser takes %v", what, got, want)
	}
}

// The schema the model sees declares every field the parser takes, and
// nothing else: some APIs drop what isn't declared (TASK-090).
func TestStepSchemaMatchesParser(t *testing.T) {
	n := stepSchema(t)
	all := []string{"op"}
	for _, op := range opNames {
		all = append(all, opFields[op]...)
	}
	sameFields(t, "a step", n, all)
	if !slices.Equal(n.Properties["op"].Enum, opNames) || len(opFields) != len(opNames) {
		t.Errorf("ops %v, want %v", n.Properties["op"].Enum, opNames)
	}
	if !slices.Equal(n.Required, []string{"op"}) {
		t.Errorf("required %v", n.Required)
	}
	for what, c := range map[string]*schemaNode{"columns": n.Properties["columns"].Items, "column": n.Properties["column"]} {
		c = c.object(t)
		sameFields(t, what, c, columnFields)
		if got := c.Properties["type"].Enum; !slices.Equal(got, columnTypes) {
			t.Errorf("%s: types %v, want %v", what, got, columnTypes)
		}
	}
	fk := n.Properties["foreign_keys"].Items
	sameFields(t, "foreign_keys", fk, foreignKeyFields)
	for _, k := range []string{"on_delete", "on_update"} {
		got := slices.Sorted(slices.Values(fk.Properties[k].Enum))
		if want := sortedKeys(fkActions); !slices.Equal(got, want) {
			t.Errorf("%s: actions %v, want %v", k, got, want)
		}
	}
	if s := n.Properties["rows"].Description; !strings.Contains(s, fmt.Sprintf("at most %d", maxSeedRows)) {
		t.Errorf("rows: %q doesn't give the limit %d", s, maxSeedRows)
	}

	// The parser itself, not only its lists: a field is refused exactly on
	// the ops that don't take it. null counts as left out.
	for _, op := range opNames {
		for f := range n.Properties {
			_, probs := parseSteps([]json.RawMessage{json.RawMessage(fmt.Sprintf(`{"op": %q, %q: null}`, op, f))})
			if f == "op" {
				continue
			}
			refused := slices.ContainsFunc(probs, func(p Problem) bool {
				return p.Path == "steps[0]."+f && strings.HasPrefix(p.Msg, "unknown field")
			})
			if refused == slices.Contains(opFields[op], f) {
				t.Errorf("%s: %s refused is %v", op, f, refused)
			}
		}
	}
}

// A field's description names the ops that take it, and no others, so the
// model can tell them apart in the flat object.
func TestStepSchemaNamesOps(t *testing.T) {
	n := stepSchema(t)
	word := regexp.MustCompile(`[a-z_]+`)
	for f, p := range n.Properties {
		if f == "op" || f == "table" { // most ops take table
			continue
		}
		var got, want []string
		for _, w := range word.FindAllString(p.text(), -1) {
			if _, ok := opFields[w]; ok {
				got = append(got, w)
			}
		}
		for op, fs := range opFields {
			if slices.Contains(fs, f) {
				want = append(want, op)
			}
		}
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("%s: described for %v, taken by %v", f, got, want)
		}
	}
}

// The form every kind of provider takes: an anyOf stands alone, since
// Gemini ignores one beside a type, every other node has a type, and no
// enum has an empty value. The decoder refuses every other keyword.
func TestStepSchemaForm(t *testing.T) {
	var walk func(path string, n *schemaNode)
	walk = func(path string, n *schemaNode) {
		if len(n.AnyOf) > 0 {
			if n.Type != "" || n.Description != "" || n.Enum != nil || n.Properties != nil || n.Items != nil || n.Required != nil {
				t.Errorf("%s: an anyOf with other keywords beside it", path)
			}
		} else if n.Type == "" {
			t.Errorf("%s: no type", path)
		}
		if slices.Contains(n.Enum, "") {
			t.Errorf("%s: an empty enum value", path)
		}
		if (n.Type == "array") != (n.Items != nil) {
			t.Errorf("%s: %s with items %v", path, n.Type, n.Items)
		}
		for _, r := range n.Required {
			if n.Properties[r] == nil {
				t.Errorf("%s: requires %s, which isn't declared", path, r)
			}
		}
		for k, p := range n.Properties {
			walk(path+"."+k, p)
		}
		if n.Items != nil {
			walk(path+"[]", n.Items)
		}
		for i, a := range n.AnyOf {
			walk(fmt.Sprintf("%s|%d", path, i), a)
		}
	}
	walk("step", stepSchema(t))
}

// fullSteps are one or two steps of each op, with every field it takes.
var fullSteps = []string{
	`{"op": "create_table", "table": "prices", "columns": [{"name": "coin", "type": "TEXT", "not_null": true, "default": "BTC", "check": "coin <> ''"},
		{"name": "close", "type": "REAL", "default": 0.5}, {"name": "live", "type": "INTEGER", "default": true}], "primary_key": ["coin"], "unique": [["coin", "close"]],
		"foreign_keys": [{"columns": ["coin"], "table": "coins", "to": ["symbol"], "on_delete": "set null", "on_update": "no action"}], "match_on": ["coin"]}`,
	`{"op": "add_column", "table": "prices", "column": {"name": "volume", "type": "REAL"}, "value": "NULL"}`,
	`{"op": "rename_table", "from": "prices", "to": "closes"}`,
	`{"op": "rename_column", "table": "prices", "from": "close", "to": "price"}`,
	`{"op": "create_index", "table": "prices", "columns": ["close"], "name": "by_close", "unique": true}`,
	`{"op": "drop_index", "name": "by_close"}`,
	`{"op": "annotate_column", "table": "prices", "column": "page", "kind": "object_ref"}`,
	`{"op": "annotate_column", "table": "prices", "column": "page", "kind": ""}`,
	`{"op": "insert_rows", "table": "prices", "rows": [{"coin": "BTC", "close": 1, "live": null}]}`,
	`{"op": "copy_data", "into": "prices", "columns": ["coin", "close"], "from": "SELECT coin, close FROM old"}`,
	`{"op": "rebuild_table", "table": "prices", "columns": [{"name": "coin", "type": "TEXT"}], "primary_key": ["coin"], "unique": [["coin"]],
		"foreign_keys": [{"columns": ["coin"], "table": "coins"}], "mapping": {"coin": "'BTC'"}}`,
	`{"op": "widen_table", "table": "prices", "column": {"name": "coin", "type": "TEXT"}, "value": "'BTC'", "to": "all_prices"}`,
	`{"op": "drop_column", "table": "prices", "column": "volume"}`,
	`{"op": "drop_table", "table": "prices"}`,
	`{"op": "set_match_on", "table": "prices", "match_on": []}`,
}

// Steps the parser takes fit the schema, so an API that holds a model to
// it can still write them. With other shapes for a field, both refuse it.
func TestStepSchemaTakesFullSteps(t *testing.T) {
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(StepSchema))
	if err != nil {
		t.Fatal(err)
	}
	c := jsonschema.NewCompiler()
	if err := c.AddResource("step", doc); err != nil {
		t.Fatal(err)
	}
	sch, err := c.Compile("step")
	if err != nil {
		t.Fatal(err)
	}
	fits := func(raw string) error {
		v, err := jsonschema.UnmarshalJSON(strings.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		return sch.Validate(v)
	}
	seen := map[string]map[string]bool{}
	for _, raw := range fullSteps {
		if err := fits(raw); err != nil {
			t.Errorf("%s: %v", raw, err)
		}
		if _, probs := parseSteps([]json.RawMessage{json.RawMessage(raw)}); len(probs) > 0 {
			t.Errorf("%s: %v", raw, probs)
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			t.Fatal(err)
		}
		op := m["op"].(string)
		if seen[op] == nil {
			seen[op] = map[string]bool{}
		}
		for k := range m {
			seen[op][k] = true
		}
	}
	for op, fs := range opFields {
		for _, f := range fs {
			if !seen[op][f] {
				t.Errorf("no full step of %s with %s", op, f)
			}
		}
	}
	for _, raw := range []string{
		`{"table": "prices"}`,
		`{"op": "drop_everything"}`,
		`{"op": "create_table", "table": "p", "columns": [{"name": "a"}], "primary_key": ["a"]}`,
		`{"op": "create_table", "table": "p", "columns": [{"name": "a", "type": "DATE"}], "primary_key": ["a"]}`,
		`{"op": "create_table", "table": "p", "columns": [{"name": "a", "type": "TEXT"}], "primary_key": "a"}`,
		`{"op": "create_index", "table": "p", "columns": "a"}`,
		`{"op": "create_index", "table": "p", "columns": ["a"], "unique": "yes"}`,
	} {
		if fits(raw) == nil {
			t.Errorf("the schema takes %s", raw)
		}
		if _, probs := parseSteps([]json.RawMessage{json.RawMessage(raw)}); len(probs) == 0 {
			t.Errorf("the parser takes %s", raw)
		}
	}
}
