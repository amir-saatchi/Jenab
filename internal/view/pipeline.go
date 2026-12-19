package view

import (
	"strings"

	"github.com/amir-saatchi/jenab/internal/store"
)

// Pipeline is a saved pipeline (SPEC 6.1), for the runner (P4-03), the
// scheduler (P4-10) and the pipeline page (P4-12). Like a view, it is
// parsed only after it validated, so it holds what the schema allows;
// ParsePipeline reads a saved one without checking it again.
type Pipeline struct {
	Version     int              `json:"version"`
	ID          string           `json:"id"` // NFC (store.NormConfigID)
	Description string           `json:"description,omitempty"`
	Trigger     Trigger          `json:"trigger"`
	Inputs      map[string]Input `json:"inputs,omitempty"`
	Steps       []PipelineStep   `json:"steps"`
	OnError     string           `json:"on_error,omitempty"` // stop (the default) or continue
	Timeout     string           `json:"timeout,omitempty"`  // a Go duration; "" for the default, 5m
}

// Trigger is when a pipeline runs (SPEC 6.2).
type Trigger struct {
	Schedule string `json:"schedule,omitempty"` // 5-field cron
	Timezone string `json:"timezone,omitempty"` // IANA; "" for the user's local zone
	CatchUp  string `json:"catch_up,omitempty"` // once (the default) or skip
	Manual   bool   `json:"manual,omitempty"`
}

// Input is a pipeline input: its type, and a default that fits it.
type Input struct {
	Type        string `json:"type"`              // string, number, boolean or date
	Default     any    `json:"default,omitempty"` // string, int64, float64 or bool; nil for none
	Description string `json:"description,omitempty"`
}

// PipelineStep is one step (SPEC 6.3). With, If and ForEach are kept as
// the loader read them, expressions and all, for expr.CompileTemplate.
type PipelineStep struct {
	ID              string         `json:"id"`
	Use             string         `json:"use"`
	With            map[string]any `json:"with,omitempty"`
	If              any            `json:"if,omitempty"`
	ForEach         any            `json:"for_each,omitempty"`
	Retry           *Retry         `json:"retry,omitempty"`
	Timeout         string         `json:"timeout,omitempty"` // a Go duration; "" for the default, 60s
	ContinueOnError bool           `json:"continue_on_error,omitempty"`
}

// Retry is a step's retry rule.
type Retry struct {
	Max     int    `json:"max"`
	Backoff string `json:"backoff,omitempty"`
}

// Defaults of SPEC 6.1 and 6.3.
const (
	DefaultPipelineTimeout = "5m"
	DefaultStepTimeout     = "60s"
)

// ParsePipeline reads a saved pipeline without checking it: the runtime's
// view of a config that validated when it was saved.
func ParsePipeline(src []byte) (*Pipeline, error) {
	d, err := load(src)
	if err != nil {
		return nil, err
	}
	return parsePipeline(d.value)
}

func parsePipeline(v any) (*Pipeline, error) {
	var out Pipeline
	err := decodeInto(v, &out)
	out.ID = store.NormConfigID(out.ID)
	// decodeInto goes through JSON: the loader's values are kept as they
	// were, int64 numbers too.
	m, _ := v.(map[string]any)
	steps, _ := m["steps"].([]any)
	for i := range out.Steps {
		if i >= len(steps) {
			break
		}
		s, _ := steps[i].(map[string]any)
		out.Steps[i].With, _ = s["with"].(map[string]any)
		out.Steps[i].If = s["if"]
		out.Steps[i].ForEach = s["for_each"]
	}
	if ins, ok := m["inputs"].(map[string]any); ok {
		for name, in := range out.Inputs {
			if im, ok := ins[name].(map[string]any); ok {
				in.Default = im["default"]
				out.Inputs[name] = in
			}
		}
	}
	return &out, err
}

// isPipeline reports whether a loaded config is a pipeline: it has a
// field only pipelines have (steps, trigger, inputs, on_error, timeout),
// and no view type or page rows.
func isPipeline(m map[string]any) bool {
	_, typ := m["type"]
	_, rows := m["rows"]
	if typ || rows {
		return false
	}
	for _, f := range []string{"steps", "trigger", "inputs", "on_error", "timeout"} {
		if _, ok := m[f]; ok {
			return true
		}
	}
	return false
}

// TriggerText is a pipeline's trigger in a few words, for the project
// card: `schedule "0 8 * * *" (UTC), and manual`.
func TriggerText(t Trigger) string {
	var parts []string
	if t.Schedule != "" {
		s := "schedule " + `"` + t.Schedule + `"`
		if t.Timezone != "" {
			s += " (" + t.Timezone + ")"
		}
		if t.CatchUp == "skip" {
			s += ", missed runs skipped"
		}
		parts = append(parts, s)
	}
	if t.Manual {
		parts = append(parts, "manual")
	}
	return strings.Join(parts, ", and ")
}
