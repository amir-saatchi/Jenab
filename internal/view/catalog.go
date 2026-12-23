package view

import (
	"fmt"
	"maps"
	"slices"
	"sync"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// The step catalog (SPEC 6.5): every step a pipeline may use, with the
// JSON Schema of its with, its outputs, and the checks of its own. A step
// whose runtime isn't built yet is in the catalog all the same, so a
// pipeline is checked in full from the start; the runner (P4-03) puts each
// runtime in its slot (SetRuntime), and a step without one says it isn't
// available yet when it runs. A step that v1 leaves out is in the catalog
// with Later set, so validation names it instead of guessing another.

// StepType is one step of the catalog.
type StepType struct {
	// Name is the step's use, as http.get.
	Name string
	// Schema is the JSON Schema (2020-12) of the step's with. It may $ref
	// PipelineDefsURL and DefsURL.
	Schema []byte
	// Outputs are the step's outputs, which later steps read as
	// steps.<id>.<output>; nil when they can't be known (a script's).
	Outputs []string
	// PerItem are the with fields evaluated once per item, with item set:
	// transform.map's fields and transform.filter's condition (6.3).
	PerItem []string
	// Literal are the with fields that must be written out, without an
	// expression: a table, the SQL, a connection.
	Literal []string
	// Aside are the with fields whose text no later step can read, as it is
	// only sent, shown or matched, and the URL fields, whose hosts Check
	// lists: a URL in them needs no approval (6.7).
	Aside []string
	// Later, when set, says the step is not in this version: validation
	// refuses it with this text.
	Later string
	// Check is the step's own validator, run after its with passed its
	// schema, as far as with could be read.
	Check func(c *StepCheck)
	// Runtime is the step's runtime, set by the runner; nil until it is
	// built.
	Runtime any
}

// stepType is a registered StepType with its schema compiled.
type stepType struct {
	StepType
	schema *jsonschema.Schema
	mu     sync.RWMutex
}

// Catalog holds the step types. Its methods are safe for concurrent use.
type Catalog struct {
	mu    sync.RWMutex
	steps map[string]*stepType
}

// NewCatalog returns an empty catalog. Steps holds the built-in steps.
func NewCatalog() *Catalog { return &Catalog{steps: map[string]*stepType{}} }

// Add compiles t's schema and adds t. A name added twice, or a schema that
// doesn't compile, is an error.
func (cat *Catalog) Add(t StepType) error {
	if t.Name == "" {
		return fmt.Errorf("view: a step type needs a name")
	}
	if t.Schema == nil {
		t.Schema = []byte(`{"type": "object"}`)
	}
	s, err := compileSchema(schemaBase+"step-"+t.Name+".json", t.Schema)
	if err != nil {
		return fmt.Errorf("view: step %s: %w", t.Name, err)
	}
	cat.mu.Lock()
	defer cat.mu.Unlock()
	if _, dup := cat.steps[t.Name]; dup {
		return fmt.Errorf("view: the step %s is in the catalog already", t.Name)
	}
	cat.steps[t.Name] = &stepType{StepType: t, schema: s}
	return nil
}

func (cat *Catalog) get(name string) *stepType {
	cat.mu.RLock()
	defer cat.mu.RUnlock()
	return cat.steps[name]
}

// Has reports whether the catalog has the step name.
func (cat *Catalog) Has(name string) bool { return cat.get(name) != nil }

// Names lists the steps of this version, sorted, without the later ones.
func (cat *Catalog) Names() []string {
	cat.mu.RLock()
	defer cat.mu.RUnlock()
	var out []string
	for _, n := range slices.Sorted(maps.Keys(cat.steps)) {
		if cat.steps[n].Later == "" {
			out = append(out, n)
		}
	}
	return out
}

// Outputs are the outputs of the step name; nil for a step not in the
// catalog or one whose outputs can't be known.
func (cat *Catalog) Outputs(name string) []string {
	if t := cat.get(name); t != nil {
		return slices.Clone(t.Outputs)
	}
	return nil
}

// PerItem are the with fields of the step name that are evaluated once
// per item (transform.map's fields); nil for a step not in the catalog.
func (cat *Catalog) PerItem(name string) []string {
	if t := cat.get(name); t != nil {
		return slices.Clone(t.PerItem)
	}
	return nil
}

// SetRuntime puts rt in the slot of the step name, for the runner.
func (cat *Catalog) SetRuntime(name string, rt any) error {
	t := cat.get(name)
	if t == nil {
		return fmt.Errorf("view: no step %s in the catalog", name)
	}
	t.mu.Lock()
	t.Runtime = rt
	t.mu.Unlock()
	return nil
}

// Runtime is the runtime of the step name; nil when it isn't built yet,
// or the step isn't in the catalog.
func (cat *Catalog) Runtime(name string) any {
	t := cat.get(name)
	if t == nil {
		return nil
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.Runtime
}

// Steps is the catalog of the built-in steps (SPEC 6.5).
var Steps = BuiltinSteps()

// BuiltinSteps returns a new catalog of the built-in steps, for a caller
// that adds steps of its own without changing Steps.
func BuiltinSteps() *Catalog {
	cat := NewCatalog()
	for _, t := range builtinSteps() {
		if err := cat.Add(t); err != nil {
			panic(err)
		}
	}
	return cat
}

// withSchema is a step's with schema: its properties, the required ones,
// and no others.
func withSchema(required []string, props string) []byte {
	req := "[]"
	if len(required) > 0 {
		b := []byte("[")
		for i, r := range required {
			if i > 0 {
				b = append(b, ',')
			}
			b = append(b, '"')
			b = append(b, r...)
			b = append(b, '"')
		}
		req = string(append(b, ']'))
	}
	return []byte(`{"type": "object", "additionalProperties": false, "required": ` + req + `, "properties": {` + props + `}}`)
}

// def is a $ref to one of pipeline.json's definitions.
func def(name string) string { return `{"$ref": "pipeline.json#/$defs/` + name + `"}` }

// httpOutputs are http.get's and api.get's.
var httpOutputs = []string{"status", "headers", "body", "json"}

func builtinSteps() []StepType {
	return []StepType{
		// Network
		{
			Name: "http.get",
			Schema: withSchema([]string{"url"}, `"url": `+def("nonEmpty")+`, "query": `+def("params")+`, "headers": `+def("headers")+
				`, "fail_on_status": `+def("bool")),
			Outputs: httpOutputs,
			Aside:   []string{"url", "query", "headers"},
			Check:   checkHTTPGet,
		},
		{
			Name: "api.get",
			Schema: withSchema([]string{"connection", "path"}, `"connection": `+def("name")+`, "path": `+def("nonEmpty")+`, "query": `+def("params")+
				`, "headers": `+def("headers")+`, "fail_on_status": `+def("bool")),
			Outputs: httpOutputs,
			Literal: []string{"connection"},
			Aside:   []string{"path", "query", "headers"},
			Check:   checkAPIGet,
		},
		{
			Name: "http.download",
			Schema: withSchema([]string{"key"}, `"url": `+def("nonEmpty")+`, "connection": `+def("name")+`, "path": `+def("nonEmpty")+
				`, "key": `+def("nonEmpty")+`, "headers": `+def("headers")+`, "max_size": `+def("size")),
			Outputs: []string{"key", "size", "mime"},
			Literal: []string{"connection"},
			Aside:   []string{"url", "path", "headers"},
			Check:   checkDownload,
		},
		{
			Name: "web.search",
			Schema: withSchema([]string{"query"}, `"query": `+def("nonEmpty")+`, "limit": `+def("count")+
				`, "freshness": {"enum": ["day", "week", "month", "any"]}, "source": {"enum": ["web", "news", "wikipedia", "hn"]}`),
			Outputs: []string{"results"},
			Literal: []string{"freshness", "source"},
			Aside:   []string{"query"},
			Check:   checkWebSearch,
		},
		{
			Name: "feed.read",
			Schema: withSchema([]string{"urls"}, `"urls": {"anyOf": [{"type": "array", "minItems": 1, "items": {"type": "string", "minLength": 1}}, `+def("expr")+`]}`+
				`, "match": `+def("textList")+`, "since": `+def("since")+`, "limit": `+def("count")),
			Outputs: []string{"items"},
			Aside:   []string{"urls", "match"},
			Check:   checkFeedRead,
		},
		{
			Name: "html.extract",
			Schema: withSchema(nil, `"url": `+def("nonEmpty")+`, "html": `+def("text")+`, "mode": {"enum": ["readable", "selector"]}`+
				`, "selector": `+def("nonEmpty")),
			Outputs: []string{"title", "text", "links", "status"},
			Literal: []string{"mode"},
			Aside:   []string{"url", "selector"},
			Check:   checkHTMLExtract,
		},

		// Transform
		{
			Name:    "json.extract",
			Schema:  withSchema([]string{"input", "path"}, `"input": `+def("any")+`, "path": `+def("nonEmpty")),
			Outputs: []string{"value"},
			Aside:   []string{"path"},
			Check:   checkJSONExtract,
		},
		{
			Name:    "transform.map",
			Schema:  withSchema([]string{"items", "fields"}, `"items": `+def("list")+`, "fields": {"type": "object", "minProperties": 1}`),
			Outputs: []string{"items"},
			PerItem: []string{"fields"},
		},
		{
			Name:    "transform.filter",
			Schema:  withSchema([]string{"items", "condition"}, `"items": `+def("list")+`, "condition": `+def("bool")),
			Outputs: []string{"items"},
			PerItem: []string{"condition"},
			Aside:   []string{"condition"},
		},

		// Database
		{
			Name:    "db.query",
			Schema:  withSchema([]string{"sql"}, `"sql": `+def("nonEmpty")+`, "params": `+def("params")),
			Outputs: []string{"rows", "count"},
			Literal: []string{"sql"},
			Check:   checkDBQuery,
		},
		{
			Name: "db.insert",
			Schema: withSchema([]string{"table", "row"}, `"table": `+def("name")+`, "row": `+def("object")+
				`, "on_conflict": `+def("onConflict")+`, "conflict_key": `+def("columns")),
			Outputs: []string{"inserted", "updated", "skipped", "id"},
			Literal: []string{"table", "on_conflict", "conflict_key"},
			Check:   checkDBInsert,
		},
		{
			Name: "db.insert_many",
			Schema: withSchema([]string{"table", "rows"}, `"table": `+def("name")+`, "rows": {"anyOf": [{"type": "array", "items": {"type": "object"}}, `+def("expr")+`]}`+
				`, "on_conflict": `+def("onConflict")+`, "conflict_key": `+def("columns")),
			Outputs: []string{"inserted", "updated", "skipped", "duplicates", "duplicates_truncated"},
			Literal: []string{"table", "on_conflict", "conflict_key"},
			Check:   checkDBInsert,
		},
		{
			Name: "db.update",
			Schema: withSchema([]string{"table", "set", "where"}, `"table": `+def("name")+`, "set": {"type": "object", "minProperties": 1}`+
				`, "where": `+def("nonEmpty")+`, "params": `+def("params")),
			Outputs: []string{"updated"},
			Literal: []string{"table", "where"},
			Check:   checkDBUpdate,
		},

		// LLM
		{
			Name: "llm.select",
			Schema: withSchema([]string{"items", "instruction", "count"}, `"items": `+def("list")+`, "instruction": `+def("nonEmpty")+
				`, "count": `+def("count")+`, "add": `+def("fields")+`, "model": `+def("name")+
				`, "max_input_tokens": {"anyOf": [{"type": "integer", "minimum": 100, "maximum": 200000}, `+def("expr")+`]}`),
			Outputs: []string{"items", "indexes"},
			Literal: []string{"add", "model"},
			Aside:   []string{"instruction", "add"},
			Check:   checkLLMSelect,
		},
		{
			Name: "llm.extract",
			Schema: withSchema([]string{"input", "instruction", "output"}, `"input": `+def("any")+`, "instruction": `+def("nonEmpty")+
				`, "output": `+def("fields")+`, "model": `+def("name")+
				`, "max_input_tokens": {"anyOf": [{"type": "integer", "minimum": 100, "maximum": 200000}, `+def("expr")+`]}`),
			Outputs: []string{"data"},
			Literal: []string{"output", "model"},
			Aside:   []string{"instruction", "output"},
			Check:   checkLLMExtract,
		},
		{
			Name:    "llm.decide",
			Later:   "llm.decide is not in this version; use llm.select or llm.extract",
			Outputs: []string{"items"},
		},

		// Bucket
		{
			Name:    "bucket.put",
			Schema:  withSchema([]string{"key", "content"}, `"key": `+def("nonEmpty")+`, "content": `+def("any")+`, "mime": `+def("nonEmpty")),
			Outputs: []string{"key", "size"},
			Aside:   []string{"content", "mime"},
			Check:   checkBucketPut,
		},
		{
			Name:    "bucket.list",
			Schema:  withSchema(nil, `"prefix": `+def("text")),
			Outputs: []string{"objects"},
			Check:   checkBucketList,
		},

		// App
		{
			Name:    "app.notify",
			Schema:  withSchema([]string{"title", "message"}, `"title": `+def("nonEmpty")+`, "message": `+def("nonEmpty")+`, "level": {"enum": ["info", "warning"]}`),
			Outputs: []string{},
			Literal: []string{"level"},
			Aside:   []string{"title", "message"},
		},

		// Escape hatch
		{
			Name:  "script.starlark",
			Later: "script.starlark is not in this version; use db.query, transform.map and transform.filter for the work",
		},
	}
}

// typed reports whether the step's with field k takes a value that isn't
// text, or an expression: its schema refuses plain text. Such a field
// takes one expression and nothing else (step 6).
func (t *stepType) typed(k string) bool {
	if t.schema == nil {
		return false
	}
	p := t.schema.Properties[k]
	return p != nil && p.Validate("text") != nil
}
