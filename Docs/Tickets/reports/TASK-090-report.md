# TASK-090 report: every migration step field is declared

**Base:** `main` at 9c875b3. **Branch:** `claude/vibrant-booth-512798`.
**Model requests:** none. **Dependencies:** none added.

## Summary

`apply_migration`'s schema now declares every field of every migration step, with types, enums and short descriptions. A test compares it with what the store's parser takes, both ways. Go's checks and their errors by path are unchanged. No other tool hides fixed fields in a text or a skill; what is left undeclared are free-form maps and one untyped value, listed below.

The change costs about 720 tokens in each schema-agent request, and only there.

**What it may not fix.** Undeclared fields being dropped is a guess about `inkling-2-small`'s bare steps, not a finding. Main-Session reports that `nvidia/nemotron-3-ultra-550b-a55b`, on the same endpoint and provider kind, sent complete steps with the old schema in both of its `apply_migration` calls. So the endpoint doesn't always drop undeclared fields, and the bare steps may be the model's own failure. The change is worth having either way: a model now sees the fields in the schema itself. No request was sent for this task; a live check is proposed at the end.

## What changed

| File | Change |
|---|---|
| `internal/store/stepschema.go` (new) | `StepSchema`, the schema of one step, next to the parser it describes, and `StepOpSchema`, its `op` |
| `internal/store/migrate.go` | The field lists of a column and a foreign key moved from two calls into named variables, so the test can read them. No change in behaviour |
| `internal/tool/tool.go` | New `Spec.Check`: what a call's arguments are checked against, when that is looser than the `Schema` the model sees. Empty means `Schema` |
| `internal/agent/schema.go` | `apply_migration` shows the full step schema and checks calls against the one it had before |

### Why the shown and the checked schema differ

`tool.Func` checks a call's arguments against the tool's schema before the tool runs. With the full step schema there, Go's behaviour would have changed:
- `"type": "DATE"` would fail with a generic "wrong arguments" text instead of `steps[0].columns[0].type: unknown type "DATE"`, and would no longer count as a try.
- Calls the store takes today would be refused: a type in lower case, `set_null` for `set null`, or `null` for a field left out.

So `Check` keeps the rules the tool had: `op` from the enum, nothing else about a step. The store stays the judge. Only the check in `Run` reads `Check`. The model's tool list, the subagent's, the MCP server's and the token count are all made from `Schema`. Only `apply_migration` sets a `Check`, and it is the shown schema with a step reduced to its `op`, so all that the shown one allows passes it. `additionalProperties` is as it was: `false` at the top and in `updates`, not set on a step or inside it.

## The form: one flat step object

All fields are optional except `op`, and each description names the ops that take the field.

- **Every provider kind sends a tool's schema unchanged** (new test `TestToolSchemaPerKind`), so one form has to suit all the APIs.
- **`oneOf`/`anyOf` per op was rejected.** It would repeat `table`, `column` and `columns` in many branches, and it rests on the API and the model's template handling a large union.
- **Three fields have two shapes**, so they need a small union each: `columns` (column objects, or names), `column` (an object, or a name) and `unique` (lists, or true/false). A column's `default` takes a string, a number or a boolean. These use `anyOf`.
- **Rules for the form**, checked by `TestStepSchemaForm`:
  - An `anyOf` stands alone. Google's structured-output page says the API ignores one that has a `type` beside it.
  - No type arrays. Google documents them only for `null`.
  - No `$ref`: a column is written out twice instead.
  - No empty string in an enum, so `kind`'s `""` is in its description. I recall Gemini refusing these, but found no page that says so.

### Support for the nested `anyOf`, by provider kind

I kept the `anyOf`, since each kind has some support for it. How strong that is differs:

| Kind | Source | What it says |
|---|---|---|
| `anthropic` | [Schema rules](https://platform.claude.com/docs/en/build-with-claude/structured-outputs/schema-rules) | `anyOf` is supported, but not beside `type` or `properties`. The rules are for strict tools and JSON outputs; Jenab's tools aren't strict, and no page gives rules for those |
| `openai` | [Structured outputs](https://developers.openai.com/api/docs/guides/structured-outputs) | `anyOf` is supported below the root, by a summary of the page; I didn't get to read that section's exact words. The function-calling page doesn't mention it |
| `gemini` | [`Schema` in the API reference](https://aistudio.google.com/api-reference/caching), [structured outputs](https://aistudio.google.com/docs/structured-output) | `Schema`, the type of a function's `parameters`, has `anyOf`. That is the generateContent API; Jenab uses the Interactions API, whose page says only "a subset of JSON Schema". Vertex AI's table of `Schema` fields doesn't list it |
| `ollama` | `api/types.go` at v0.23.0 | A tool's property has an `AnyOf` field, and `items` can be anything |
| `openai_compatible` | [xgrammar](https://raw.githubusercontent.com/mlc-ai/xgrammar/main/cpp/json_schema_converter.cc), [llguidance](https://raw.githubusercontent.com/guidance-ai/llguidance/main/docs/json_schema.md), [vLLM](https://raw.githubusercontent.com/vllm-project/vllm/main/vllm/v1/structured_output/backend_xgrammar.py) | xgrammar parses `anyOf`, and llguidance lists it; vLLM uses these two, and `anyOf` isn't on its list of what xgrammar can't do. NVIDIA's pages say nothing about it, and other servers may differ |

`TestToolSchemaPerKind` shows that Jenab sends the nested `anyOf` unchanged on every kind. It can't show that an API takes it. No tool schema in this repo used `anyOf` before, so the live check is what settles it, `gemini` and `openai_compatible` first.

### The plainer form, ready if an API refuses `anyOf`

The appendix has it as a patch, and its tests passed. `columns`' items, `column`, `unique` and `default` lose their type, and their descriptions say both shapes. It takes about 1,036 tokens. It has two weak points:
- A column's fields stay declared (`properties` without a `type`), but a server that builds a grammar from the schema may then read `column` as an object only. A model couldn't write a column's name there.
- `unique` and `default` are untyped, so nothing in the schema holds a model to a shape.

## The other tools

All 60 tool schemas were checked:

- **Built-in (28):** `search_history`, `read_messages`, `list_chats`, `read_ref`, `search_ref`, `fetch_page`, `save_link`, `web_search`, `read_feed`, `bucket_list`, `bucket_read`, `bucket_put`, `bucket_delete`, `update_memory`, `update_session_notes`, `query`, `describe_table`, `insert`, `save_view`, `save_page`, `save_pipeline`, `validate`, `read_config`, `open_page`, `delete_config`, `list_files`, `read_file`, `search_code`
- **Agent (3):** `ask_user`, `load_skill`, `request_schema_change`
- **Subagents (1):** the schema agent is the only one. `apply_migration` is its own tool; its others are built-in ones.
- **Desktop (8):** `desktop_start`, `desktop_snapshot`, `desktop_act`, `desktop_wait`, `desktop_end`, `desktop_run_macro`, `desktop_save_macro`, `desktop_save_recipe`
- **MCP server (20):** `list_projects`, `project_card`, `read_memory`, `list_views`, `list_pages`, `read_page`, `query`, `describe_table`, `read_config`, `validate`, `search_history`, `read_ref`, `search_ref`, `config_guide`, `create_project`, `create_table`, `insert`, `update_memory`, `save_view`, `save_page`

`TestToolSchemasDeclareFields` walks all of them, and fails when a tool gets an object without declared fields that isn't on its list.

**Objects or arrays of objects with fixed fields**

| Tool | Argument | Verdict |
|---|---|---|
| `apply_migration` | `steps[]` | **Fixed** |
| `apply_migration` | `updates[]` | Declared already |
| `ask_user` | `questions[]`, `options[]` | Declared already |
| `desktop_save_macro` | `log[]` | Declared already |
| MCP `create_table` | `columns[]` | Declared already; the app reads the same three fields |

**Can't be declared; not changed**

| Tool | Argument | Why | A safer shape |
|---|---|---|---|
| `insert`, MCP `insert` | `rows[]` | Keyed by the user's column names | `columns` as a list of names and `rows` as lists of values |
| `apply_migration` | `insert_rows`' `rows[]` | Same | Same |
| `apply_migration` | `rebuild_table`'s `mapping` | Keyed by the new columns' names | A list of `{column, value}` |
| `query`, MCP `query` | `params` | Keyed by the query's parameters | A list of `name=value` texts, as `desktop_run_macro` has, though that loses the types; or `{name, value}` objects |
| `open_page`, MCP `read_page` | `filters` | Keyed by the page's filters | Same as `params` |
| `apply_migration` | `updates[].config` | Declared, but without a type: the app takes YAML as a string, and an object too | `"type": "string"` in the shown schema only |

An API that dropped undeclared fields would empty these maps. `insert` matters most: every row would arrive as `{}`. If fields turn out to be dropped somewhere, `insert` is the next one to look at.

**Everything else** takes only texts, numbers, booleans and lists of texts or numbers, all declared: the history, bucket, memory, notes, link, web, workspace and config tools, `describe_table`, `load_skill`, `request_schema_change`, the other desktop tools and the other MCP tools. `search_history`'s `scope` has an enum but no `type`.

## Size

Estimated as `provider.EstimateTokens` does, at 4 bytes a token.

| | Before | After |
|---|---|---|
| `apply_migration`, as sent (JSON without spaces) | 354 | 1,078 |
| `apply_migration`, as the app estimates it | 410 | 1,078 |
| All four tools of the schema agent, as the app estimates them | 841 | 1,509 |

- The app's estimate counted the old schema's tabs and line breaks. The new one is built without them, so the two figures now agree.
- For comparison, the schema agent's instructions and two skills are about 2,960 tokens.
- The main agent's requests don't change: it never has `apply_migration`.
- `TestApplyMigrationSize` fails above 1,200.

**The `migrations` skill** doesn't contradict the schema. Its table of ops and fields, and the lines on a column and a foreign key, now say much of the same. The skill still says which fields each op requires, and the rules behind them. Its text is unchanged.

## Tests

- **`internal/store/stepschema_test.go`**
  - `TestStepSchemaMatchesParser`: fields, ops, column types, foreign-key actions and the row limit are the same in the schema and the parser. It also sends each field on each op through the parser.
  - `TestStepSchemaNamesOps`: each description names exactly the ops that take the field. `table` is left out, as most ops take it.
  - `TestStepSchemaForm`: the rules above.
  - `TestStepSchemaTakesFullSteps`: steps of every op with every field pass both the schema and the parser, and seven wrong ones fail both.
- **`internal/agent/toolschema_test.go`**
  - `TestToolSchemasDeclareFields` and `TestApplyMigrationSize`.
  - `TestApplyMigrationCheckIsLooser`: no other tool has a `Check`; `apply_migration`'s is the shown schema with a step reduced to `op`; the model and the token count get the shown one.
  - `TestSchemaAgentStepsAreCheckedByTheStore`: the subagent's request has the shown schema; a step with only `op` gives the store's errors by path and counts as a try; a lower-case type and `null` optionals still apply.
- **`internal/tool/tool_test.go`**: `TestFuncCheck`: calls are checked against `Check`, or against `Schema` when it is empty, and the tool shows `Schema` either way.
- **`internal/provider/backends/toolschema_test.go`**: `TestToolSchemaPerKind`, for all five kinds.

To check the tests, I broke the code in five ways: a new op field, a new column field, a field missing from the schema, a wrong op in a description and a missing action. Each one failed a test.

**Checks run on the finished code, all passing:** `go build ./...`, `go vet ./...`, `go vet -tags bench ./cmd/...`, `gofmt` on the changed files, `go run ./cmd/jenab-scenarios check scenarios`, and `go test -p 1` for `internal/store`, `tool`, `agent`, `provider/...`, `mcpserver`, `desktop` and `scenario`. The other packages' tests were not run.

## Open items

1. **Live check:** run by Main-Session on 2026-12-23; see [the ticket](../TASK-090-step-schema.md)'s Result.
2. **The `openai` kind** can't be checked live without an OpenAI key; only the request's form is tested.
3. **Field order on `openai_compatible`:** that kind decodes the schema into a map, so the fields go out in alphabetical order and `op` isn't first. It did so before too. It could matter for an API that makes a model write fields in the schema's order.

### Proposed live check

One run a time through the scenario runner, stopping at the first refused schema. A run takes about 4 requests, more if tries fail.

| Model | Runs | Requests | What it shows |
|---|---|---|---|
| `gemini-3.5-flash-lite` | `schema-design` t1, `schema-widen` t4 | about 8 | Gemini takes the nested `anyOf`, and nothing got worse |
| `claude-haiku-5-5` (paid) | the same two | about 8 | The same for Anthropic |
| `thinkingmachines/inkling-2-small` on NVIDIA | `schema-design` t1, three times | about 12 to 25 | Whether its steps are complete now. If so, that still doesn't tell dropping from the model reading the schema better |
| Local Ollama, `lfm3:1.7b` | one request with the tool | 1 | Ollama takes the schema |

## Suggested SPEC text

- **8.1 or 1, for all tools:** "A tool's schema declares every field with a fixed name, since some APIs may drop what isn't declared. Free-form maps, such as a row by column names, are the exception."
- **8.2, after "Migration steps":** "`apply_migration`'s schema declares every field of every step as one flat object, with only `op` required, since every provider gets the same schema. Go checks a call against a looser schema and then checks the steps itself, so its errors keep their paths."
- **8.2, the table of ops** is behind the code: `create_table` also takes `match_on`, `set_match_on` (`table`, `match_on`) is missing, and `rebuild_table`'s mapping is the field `mapping`.

## Appendix: the plainer form as a patch

Not applied. To apply it from the repo's root in Git Bash:

```sh
sed -n '/^```diff$/,/^```$/p' TASK-090-report.md | sed '1d;$d' | git apply --ignore-whitespace
```

```diff
diff -ru a/internal/agent/toolschema_test.go b/internal/agent/toolschema_test.go
--- a/internal/agent/toolschema_test.go
+++ b/internal/agent/toolschema_test.go
@@ -17,11 +17,16 @@
 )
 
 // freeForm are the arguments whose fields a schema can't declare: maps
-// keyed by the user's column names or parameters, and a dependent's
-// config, which has no type.
+// keyed by the user's column names or parameters, and values without a
+// type: a dependent's config, and what two step ops take in two shapes.
 var freeForm = []string{
+	"apply_migration.steps[].column",
+	"apply_migration.steps[].column.default",
+	"apply_migration.steps[].columns[]",
+	"apply_migration.steps[].columns[].default",
 	"apply_migration.steps[].mapping",
 	"apply_migration.steps[].rows[]",
+	"apply_migration.steps[].unique",
 	"apply_migration.updates[].config",
 	"insert.rows[]",
 	"mcp insert.rows[]",
diff -ru a/internal/store/stepschema.go b/internal/store/stepschema.go
--- a/internal/store/stepschema.go
+++ b/internal/store/stepschema.go
@@ -11,10 +11,10 @@
 // fields of a tool call, so none may be left to the description or a skill.
 //
 // It is one flat object rather than a oneOf per op, since not every API
-// takes that. Three fields have another shape for some ops; each is an anyOf
-// without a type or description beside it, which Gemini would read instead.
-// For the same reason there are no type arrays and no $ref, and kind's ""
-// isn't an enum value.
+// takes that. Three fields have another shape for some ops; each has no
+// type, and its description says both shapes, since not every API takes an
+// anyOf. For the same reason there are no type arrays and no $ref, and
+// kind's "" isn't an enum value.
 //
 // The model sees it, nothing checks a call against it: parseSteps is the
 // judge, takes more (a type in lower case, null for a field left out) and
@@ -27,14 +27,11 @@
 		"columns": {
 			"type": "array",
 			"description": "create_table, rebuild_table: column objects. create_index, copy_data: column names.",
-			"items": {"anyOf": [` + columnSchema("") + `, {"type": "string"}]}
+			"items": ` + columnSchema("A column object, or a column's name.") + `
 		},
-		"column": {"anyOf": [` + columnSchema("add_column, widen_table: the new column.") + `, {"type": "string", "description": "annotate_column, drop_column: the column's name."}]},
+		"column": ` + columnSchema("add_column, widen_table: the new column, an object. annotate_column, drop_column: the column's name, a string.") + `,
 		"primary_key": {"type": "array", "items": {"type": "string"}, "description": "create_table, rebuild_table: the key's columns; required."},
-		"unique": {"anyOf": [
-			{"type": "array", "items": {"type": "array", "items": {"type": "string"}}, "description": "create_table, rebuild_table: a list of column lists."},
-			{"type": "boolean", "description": "create_index: a unique index."}
-		]},
+		"unique": {"description": "create_table, rebuild_table: a list of column lists. create_index: true for a unique index."},
 		"foreign_keys": {
 			"type": "array",
 			"description": "create_table, rebuild_table.",
@@ -65,17 +62,14 @@
 
 const fkActionSchema = `{"type": "string", "enum": ["cascade", "set null", "set default", "restrict", "no action"]}`
 
-// columnSchema is a column's definition (columnDef), with a description if
-// there is one.
+// columnSchema is a column's definition (columnDef) or its name, as desc
+// says: without a type, the fields are those of an object, if it is one.
 func columnSchema(desc string) string {
-	if desc != "" {
-		desc = `"description": "` + desc + `", `
-	}
-	return `{"type": "object", ` + desc + `"properties": {
+	return `{"description": "` + desc + `", "properties": {
 		"name": {"type": "string"},
 		"type": {"type": "string", "enum": ["TEXT", "INTEGER", "REAL", "BLOB"]},
 		"not_null": {"type": "boolean"},
-		"default": {"anyOf": [{"type": "string"}, {"type": "number"}, {"type": "boolean"}]},
+		"default": {"description": "A string, a number, true or false."},
 		"check": {"type": "string", "description": "An SQL condition."}
 	}, "required": ["name", "type"]}`
 }
diff -ru a/internal/store/stepschema_test.go b/internal/store/stepschema_test.go
--- a/internal/store/stepschema_test.go
+++ b/internal/store/stepschema_test.go
@@ -22,28 +22,6 @@
 	Properties  map[string]*schemaNode `json:"properties"`
 	Required    []string               `json:"required"`
 	Items       *schemaNode            `json:"items"`
-	AnyOf       []*schemaNode          `json:"anyOf"`
-}
-
-// text is the node's descriptions, its anyOf's included.
-func (n *schemaNode) text() string {
-	s := n.Description
-	for _, a := range n.AnyOf {
-		s += " " + a.Description
-	}
-	return s
-}
-
-// object is the node's object shape, its own or in its anyOf.
-func (n *schemaNode) object(t *testing.T) *schemaNode {
-	t.Helper()
-	for _, a := range append([]*schemaNode{n}, n.AnyOf...) {
-		if a.Type == "object" {
-			return a
-		}
-	}
-	t.Fatal("no object shape")
-	return nil
 }
 
 func stepSchema(t *testing.T) *schemaNode {
@@ -82,7 +60,6 @@
 		t.Errorf("required %v", n.Required)
 	}
 	for what, c := range map[string]*schemaNode{"columns": n.Properties["columns"].Items, "column": n.Properties["column"]} {
-		c = c.object(t)
 		sameFields(t, what, c, columnFields)
 		if got := c.Properties["type"].Enum; !slices.Equal(got, columnTypes) {
 			t.Errorf("%s: types %v, want %v", what, got, columnTypes)
@@ -128,7 +105,7 @@
 			continue
 		}
 		var got, want []string
-		for _, w := range word.FindAllString(p.text(), -1) {
+		for _, w := range word.FindAllString(p.Description, -1) {
 			if _, ok := opFields[w]; ok {
 				got = append(got, w)
 			}
@@ -146,18 +123,14 @@
 	}
 }
 
-// The form every kind of provider takes: an anyOf stands alone, since
-// Gemini ignores one beside a type, every other node has a type, and no
-// enum has an empty value. The decoder refuses every other keyword.
+// The form every kind of provider takes: no anyOf, every node has a type or
+// says its shapes in its description, and no enum has an empty value. The
+// decoder refuses every other keyword.
 func TestStepSchemaForm(t *testing.T) {
 	var walk func(path string, n *schemaNode)
 	walk = func(path string, n *schemaNode) {
-		if len(n.AnyOf) > 0 {
-			if n.Type != "" || n.Description != "" || n.Enum != nil || n.Properties != nil || n.Items != nil || n.Required != nil {
-				t.Errorf("%s: an anyOf with other keywords beside it", path)
-			}
-		} else if n.Type == "" {
-			t.Errorf("%s: no type", path)
+		if n.Type == "" && n.Description == "" {
+			t.Errorf("%s: no type and no description", path)
 		}
 		if slices.Contains(n.Enum, "") {
 			t.Errorf("%s: an empty enum value", path)
@@ -176,9 +149,6 @@
 		if n.Items != nil {
 			walk(path+"[]", n.Items)
 		}
-		for i, a := range n.AnyOf {
-			walk(fmt.Sprintf("%s|%d", path, i), a)
-		}
 	}
 	walk("step", stepSchema(t))
 }
@@ -261,7 +231,6 @@
 		`{"op": "create_table", "table": "p", "columns": [{"name": "a", "type": "DATE"}], "primary_key": ["a"]}`,
 		`{"op": "create_table", "table": "p", "columns": [{"name": "a", "type": "TEXT"}], "primary_key": "a"}`,
 		`{"op": "create_index", "table": "p", "columns": "a"}`,
-		`{"op": "create_index", "table": "p", "columns": ["a"], "unique": "yes"}`,
 	} {
 		if fits(raw) == nil {
 			t.Errorf("the schema takes %s", raw)
```
