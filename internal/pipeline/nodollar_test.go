package pipeline

import (
	"testing"

	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/store"
)

// A pipeline saved with {{ … }} before the validator refused it runs as it
// always did, with the text as it is written: an update of the app doesn't
// stop a schedule (TASK-094).
func TestSavedNoDollarRuns(t *testing.T) {
	for _, own := range []bool{false, true} {
		o := opts{}
		if own { // a Validator of the Deps, not ForProject's
			o.validator = func() {}
		}
		e := newEnv(t, o)
		const src = `version: 1
id: old
trigger: { schedule: "0 8 * * *", manual: true }
steps:
  - { id: a, use: test.echo, with: { value: "{{ today() }}" } }
`
		if _, err := e.proj.DB.SaveConfig(e.ctx, store.ConfigSave{Kind: store.KindPipeline, ID: "old", YAML: src, Source: id.SourceUser}); err != nil {
			t.Fatal(err)
		}
		for _, tr := range []Trigger{TriggerManual, TriggerSchedule} {
			row, steps := e.wait(e.start("old", tr, nil))
			if row.Status != store.RunSuccess || len(steps) != 1 || steps[0].Preview != `{"value":"{{ today() }}"}` {
				t.Errorf("%s: run %+v steps %+v", tr, row, steps)
			}
		}
	}
}
