package llmstep

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/amir-saatchi/jenab/internal/pipeline"
	"github.com/amir-saatchi/jenab/internal/view"
)

// DefaultMaxInputTokens is max_input_tokens when a step gives none
// (SPEC 6.5).
const DefaultMaxInputTokens = 20000

// The bounds of max_input_tokens, as validation has them for a value
// written out (view's llm.select schema).
const (
	minInputTokens = 100
	maxInputTokens = 200000
)

// bytesPerToken is the provider layer's estimate for ASCII text
// (provider.EstimateTokens).
const bytesPerToken = 4

// tokens is a text's size as the steps count it against
// max_input_tokens: 4 bytes a token for ASCII, as the provider layer
// counts, and a token for each other character, since scripts such as
// Persian take many more tokens a byte than English. It is never below
// the provider layer's estimate, so a request within the budget is too.
func tokens(s string) int {
	ascii, other := 0, 0
	for _, r := range s {
		if r < utf8.RuneSelf {
			ascii++
		} else {
			other++
		}
	}
	return (ascii+bytesPerToken-1)/bytesPerToken + other
}

// frameMargin covers the numbers in the prompt that change once the
// items are picked (their count, the schema's bounds).
const frameMargin = 16

// inputBudget reads max_input_tokens.
func inputBudget(with map[string]any) (int, error) {
	budget, err := whole(with, "max_input_tokens", DefaultMaxInputTokens)
	if err != nil {
		return 0, err
	}
	if budget < minInputTokens || budget > maxInputTokens {
		return 0, pipeline.Permanent(fmt.Errorf("max_input_tokens gave %d; it must be %d to %d", budget, minInputTokens, maxInputTokens))
	}
	return budget, nil
}

// choose is llm.select (SPEC 6.5): the model sees the items and gives the
// indexes it chose, best first, with the add fields of each; the step
// returns the original items with those fields. With fewer items than
// count, all are ranked. Items that don't fit in max_input_tokens aren't
// sent, and the run log says how many.
func (s *steps) choose(ctx context.Context, in *pipeline.Input) (pipeline.Output, error) {
	items, ok := in.With["items"].([]any)
	if !ok {
		return pipeline.Output{}, pipeline.Permanent(fmt.Errorf("items gave %s, not a list", kindOf(in.With["items"])))
	}
	instruction, _ := in.With["instruction"].(string)
	count, err := whole(in.With, "count", 0)
	if err != nil {
		return pipeline.Output{}, err
	}
	if count < 1 {
		return pipeline.Output{}, pipeline.Permanent(fmt.Errorf("count gave %d; it must be at least 1", count))
	}
	budget, err := inputBudget(in.With)
	if err != nil {
		return pipeline.Output{}, err
	}
	add, err := fieldTypes(in.With, "add")
	if err != nil {
		return pipeline.Output{}, err
	}
	if len(add) > 0 {
		// The fields go on the items themselves, so an item must be an
		// object, and a field can't be one the item has: the model would
		// change it (SPEC 6.5).
		for i, it := range items {
			m, ok := it.(map[string]any)
			if !ok {
				return pipeline.Output{}, pipeline.Permanent(fmt.Errorf("item %d is %s: llm.select adds its add fields only to items that are objects", i, kindOf(it)))
			}
			for _, f := range slices.Sorted(maps.Keys(add)) {
				if _, has := m[f]; has {
					return pipeline.Output{}, pipeline.Permanent(fmt.Errorf("item %d has a field %s already, and llm.select never changes an item's fields; name the added field otherwise", i, f))
				}
			}
		}
	}
	if len(items) == 0 {
		return pipeline.Output{Values: map[string]any{"items": []any{}, "indexes": []any{}}}, nil
	}

	// The frame's size, with the schema for every item, counts first; the
	// items then go in, in order, each that fits. One too big to fit is
	// left out, and the items after it still go in, with their own
	// indexes.
	k0 := min(count, len(items))
	schema, err := selectSchema(k0, len(items), add)
	if err != nil {
		return pipeline.Output{}, err
	}
	frame := tokens(selectSystem(schema.raw)) + tokens(selectUser(instruction, k0, len(items), add, "")) + frameMargin
	left := budget - frame
	if left <= 0 {
		return pipeline.Output{}, pipeline.Permanent(fmt.Errorf("the instruction and the answer schema alone take about %d tokens, past max_input_tokens (%d); raise max_input_tokens or shorten the instruction", frame, budget))
	}
	var lines strings.Builder
	sent := map[int64]bool{}
	smallest := 0
	for i, it := range items {
		line, err := json.Marshal(map[string]any{view.SelectIndex: i, "item": it}) // HTML escapes: no </items>
		if err != nil {
			return pipeline.Output{}, pipeline.Permanent(fmt.Errorf("item %d can't be sent: %w", i, err))
		}
		cost := tokens(string(line)) + 1
		if smallest == 0 || cost < smallest {
			smallest = cost
		}
		if cost > left {
			continue
		}
		left -= cost
		lines.Write(line)
		lines.WriteByte('\n')
		sent[int64(i)] = true
	}
	n := len(sent)
	if n == 0 {
		return pipeline.Output{}, pipeline.Permanent(fmt.Errorf("none of the %d items fits in max_input_tokens (%d) with the instruction: the smallest takes about %d tokens, and %d are left for items; raise max_input_tokens or send smaller items", len(items), budget, smallest, budget-frame))
	}
	dropped := len(items) - n
	k := min(count, n)
	if k != k0 {
		if schema, err = selectSchema(k, len(items), add); err != nil {
			return pipeline.Output{}, err
		}
	}
	est := frameTokens + k*pickTokens
	for _, t := range add {
		est += k * fieldTokens[t]
	}
	q := question{model: modelOf(in.With), system: selectSystem(schema.raw),
		user: selectUser(instruction, k, n, add, lines.String()), schema: schema,
		tooBig: "lower count or give fewer add fields",
		check: func(doc map[string]any) []string {
			var problems []string
			seen := map[int64]bool{}
			for j, c := range doc["chosen"].([]any) {
				i := c.(map[string]any)[view.SelectIndex].(int64)
				switch {
				case !sent[i]:
					problems = append(problems, fmt.Sprintf("- at /chosen/%d/index: no item in the list has the index %d", j, i))
				case seen[i]:
					problems = append(problems, fmt.Sprintf("- at /chosen/%d/index: the index %d is chosen twice; each item at most once", j, i))
				}
				seen[i] = true
			}
			return problems
		}}
	if err := s.setCap(&q, est, fmt.Sprintf("count (%d) with the add fields asks for", k)); err != nil {
		return pipeline.Output{}, err
	}
	doc, used, err := s.ask(ctx, in, q)
	if err != nil {
		return pipeline.Output{Tokens: used}, err
	}
	chosen := doc["chosen"].([]any)
	outItems := make([]any, 0, len(chosen))
	indexes := make([]any, 0, len(chosen))
	for _, c := range chosen {
		pick := c.(map[string]any)
		i := pick[view.SelectIndex].(int64)
		it := items[i]
		if len(add) > 0 {
			m := maps.Clone(it.(map[string]any))
			for f := range add {
				m[f] = pick[f]
			}
			it = m
		}
		outItems = append(outItems, it)
		indexes = append(indexes, i)
	}
	out := pipeline.Output{Values: map[string]any{"items": outItems, "indexes": indexes}, Tokens: used}
	if dropped > 0 {
		warn := fmt.Sprintf("warning: %d of %d items were not sent to the model: they didn't fit in max_input_tokens (%d) with the instruction", dropped, len(items), budget)
		logger(in).Warn("pipeline: "+warn, "run", in.Run, "step", in.Step)
		out.Preview = warn + "\n" + selectPreview(indexes, outItems, in.Redact)
	}
	return out, nil
}

// selectPreview is llm.select's outputs as the runner shows them, for a
// preview of its own: each text redacted before it is encoded, without
// HTML escapes, so a secret is found as it is (P4-03), and only as many
// items as can show in the run log.
func selectPreview(indexes, items []any, redact func(string) string) string {
	if redact == nil {
		redact = func(s string) string { return s }
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	write := func(v any) {
		_ = enc.Encode(redacted(v, redact)) // JSON-like values: no error
		b.Truncate(b.Len() - 1)             // Encode's newline
	}
	b.WriteString(`{"indexes":`)
	write(indexes)
	b.WriteString(`,"items":[`)
	for i, it := range items {
		if b.Len() > pipeline.PreviewMax {
			b.WriteString("…")
			break
		}
		if i > 0 {
			b.WriteByte(',')
		}
		write(it)
	}
	b.WriteString("]}")
	return b.String()
}

// redacted is v with each text, keys included, passed through redact.
func redacted(v any, redact func(string) string) any {
	switch x := v.(type) {
	case string:
		return redact(x)
	case []any:
		out := make([]any, len(x))
		for i, y := range x {
			out[i] = redacted(y, redact)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, y := range x {
			out[redact(k)] = redacted(y, redact)
		}
		return out
	}
	return v
}

// selectSchema is llm.select's answer: exactly k picks among n items,
// each an index and the add fields. An index of an item that wasn't sent
// is the step's own check.
func selectSchema(k, n int, add map[string]string) (answerSchema, error) {
	props := map[string]any{view.SelectIndex: map[string]any{"type": "integer", "minimum": 0, "maximum": n - 1}}
	required := []string{view.SelectIndex}
	for _, f := range slices.Sorted(maps.Keys(add)) {
		props[f] = fieldSchema(add[f], false)
		required = append(required, f)
	}
	return compileSchema(map[string]any{
		"type": "object",
		"properties": map[string]any{"chosen": map[string]any{
			"type": "array", "minItems": k, "maxItems": k,
			"items": map[string]any{"type": "object", "properties": props, "required": required},
		}},
		"required": []string{"chosen"},
	})
}

// extract is llm.extract (SPEC 6.5): the model reads the input and gives
// the output fields, null for one the input doesn't give.
func (s *steps) extract(ctx context.Context, in *pipeline.Input) (pipeline.Output, error) {
	instruction, _ := in.With["instruction"].(string)
	fields, err := fieldTypes(in.With, "output")
	if err != nil {
		return pipeline.Output{}, err
	}
	budget, err := inputBudget(in.With)
	if err != nil {
		return pipeline.Output{}, err
	}
	if len(fields) == 0 {
		return pipeline.Output{}, pipeline.Permanent(fmt.Errorf("output names no fields"))
	}
	input, err := json.Marshal(in.With["input"]) // HTML escapes: no </input>
	if err != nil {
		return pipeline.Output{}, pipeline.Permanent(fmt.Errorf("the input can't be sent: %w", err))
	}
	props := map[string]any{}
	required := make([]string, 0, len(fields))
	for _, f := range slices.Sorted(maps.Keys(fields)) {
		props[f] = fieldSchema(fields[f], true)
		required = append(required, f)
	}
	schema, err := compileSchema(map[string]any{"type": "object", "properties": props, "required": required})
	if err != nil {
		return pipeline.Output{}, err
	}
	q := question{model: modelOf(in.With), system: extractSystem(schema.raw),
		user: extractUser(instruction, fields, string(input)), schema: schema,
		tooBig: "give fewer output fields, or split them over two llm.extract steps"}
	if size := tokens(q.system) + tokens(q.user); size > budget {
		return pipeline.Output{}, pipeline.Permanent(fmt.Errorf("the input with the instruction takes about %d tokens, past max_input_tokens (%d); raise max_input_tokens (up to %d) or send a shorter input", size, budget, maxInputTokens))
	}
	est := frameTokens
	for _, t := range fields {
		est += fieldTokens[t]
	}
	if err := s.setCap(&q, est, "the output fields ask for"); err != nil {
		return pipeline.Output{}, err
	}
	doc, used, err := s.ask(ctx, in, q)
	if err != nil {
		return pipeline.Output{Tokens: used}, err
	}
	data := make(map[string]any, len(fields))
	for f := range fields {
		data[f] = doc[f] // only the fields asked for
	}
	return pipeline.Output{Values: map[string]any{"data": data}, Tokens: used}, nil
}

// modelOf is the step's model alias, view.DefaultModel when it names none.
func modelOf(with map[string]any) string {
	if m, _ := with["model"].(string); m != "" {
		return m
	}
	return view.DefaultModel
}

// whole reads a whole number of with, def when it is missing.
func whole(with map[string]any, field string, def int) (int, error) {
	v, ok := with[field]
	if !ok || v == nil {
		return def, nil
	}
	switch n := v.(type) {
	case int64:
		return int(n), nil
	case int:
		return n, nil
	case float64:
		if n == float64(int64(n)) {
			return int(n), nil
		}
	}
	return 0, pipeline.Permanent(fmt.Errorf("%s gave %s, not a whole number", field, kindOf(v)))
}

// fieldTypes reads a field schema of with (add, output): names and types.
func fieldTypes(with map[string]any, field string) (map[string]string, error) {
	v, ok := with[field]
	if !ok || v == nil {
		return nil, nil
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, pipeline.Permanent(fmt.Errorf("%s is %s, not field names and their types", field, kindOf(v)))
	}
	out := make(map[string]string, len(m))
	for k, t := range m {
		if field == "add" && k == view.SelectIndex {
			return nil, pipeline.Permanent(fmt.Errorf("add.%s: %s is the name of each chosen item's place in the list; name the field otherwise", k, k))
		}
		s, _ := t.(string)
		if _, ok := jsonTypes[s]; !ok {
			return nil, pipeline.Permanent(fmt.Errorf("%s.%s has the type %v; the types are string, number, integer, boolean, list and object", field, k, t))
		}
		out[k] = s
	}
	return out, nil
}

// kindOf names a value's kind for an error.
func kindOf(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case string:
		return "text"
	case bool:
		return "true or false"
	case int64, int, float64:
		return "a number"
	case []any:
		return "a list"
	case map[string]any:
		return "an object"
	default:
		return fmt.Sprintf("a %T", x)
	}
}

func logger(in *pipeline.Input) *slog.Logger {
	if in.Log != nil {
		return in.Log
	}
	return slog.New(slog.DiscardHandler)
}
