package backends

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/amir-saatchi/jenab/internal/limit"
	"github.com/amir-saatchi/jenab/internal/provider"
)

// nestedSchema has what apply_migration's steps use: objects in arrays,
// and an anyOf in a property and in items.
const nestedSchema = `{"type":"object","properties":{"steps":{"type":"array","minItems":1,"items":{"type":"object","properties":{` +
	`"op":{"type":"string","enum":["a","b"]},` +
	`"column":{"anyOf":[{"type":"object","properties":{"name":{"type":"string"}},"required":["name"]},{"type":"string","description":"b: a name."}]},` +
	`"columns":{"type":"array","items":{"anyOf":[{"type":"object","properties":{"name":{"type":"string"}}},{"type":"string"}]}}` +
	`},"required":["op"]}}},"required":["steps"],"additionalProperties":false}`

// Each kind sends a tool's schema as it is given, nested fields and anyOf
// included, so one schema has to suit them all (TASK-090).
func TestToolSchemaPerKind(t *testing.T) {
	at := map[provider.Kind][]string{
		provider.KindCompatible: {"function", "parameters"},
		provider.KindOpenAI:     {"parameters"},
		provider.KindGemini:     {"parameters"},
		provider.KindOllama:     {"function", "parameters"},
		provider.KindAnthropic:  {"input_schema"},
	}
	for _, sk := range schemaKinds {
		t.Run(string(sk.kind), func(t *testing.T) {
			srv := newSchemaServer(t, sk, false)
			req := provider.Request{Model: "p/m1", MaxTokens: 100, System: []provider.Block{{Text: "Use the tool."}},
				Tools: []provider.ToolDef{{Name: "apply", Description: "Apply.", Schema: json.RawMessage(nestedSchema)}}}
			for _, err := range schemaRegistry(sk, srv).Stream(context.Background(), limit.Background, req) {
				if err != nil {
					t.Fatal(err)
				}
			}
			bodies := srv.sent()
			if len(bodies) != 1 {
				t.Fatalf("%d requests, want 1", len(bodies))
			}
			var tools []json.RawMessage
			if err := json.Unmarshal(bodies[0]["tools"], &tools); err != nil || len(tools) != 1 {
				t.Fatalf("tools %s: %v", bodies[0]["tools"], err)
			}
			var got, want any
			if err := json.Unmarshal(dig(t, tools[0], at[sk.kind]...), &got); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal([]byte(nestedSchema), &want); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("sent %v, want %v", got, want)
			}
		})
	}
}
