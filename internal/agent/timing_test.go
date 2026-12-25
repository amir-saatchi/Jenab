package agent

import (
	"strings"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/pipeline"
	"github.com/amir-saatchi/jenab/internal/provider/fake"
	"github.com/amir-saatchi/jenab/internal/store"
	"github.com/amir-saatchi/jenab/internal/tool"
)

// A chat's save_pipeline asks the scheduler for the chat's own project, and
// without a scheduler says nothing about the time (TASK-099).
func TestSaveTellsTheNextRun(t *testing.T) {
	for _, on := range []bool{true, false} {
		h := newHarness(t, t.TempDir(), "", testSettings(), onlyTools(tool.ConfigTools(), "save_pipeline")...)
		defer h.stop()
		var asked []id.Project
		if on {
			h.o.d.Timing = func(p id.Project, c store.Config) pipeline.Timing {
				asked = append(asked, p)
				return pipeline.Timing{Scheduled: true, OwnZone: true, Next: time.Date(2026, 12, 24, 8, 0, 0, 0, time.UTC)}
			}
		}
		c := h.newChat(chat.Chat{Title: "Bitcoin"})
		h.fp.Push(fake.ToolCall("c1", "save_pipeline", map[string]string{"config": "version: 1\nid: tell\ntrigger: { schedule: \"0 8 * * *\", timezone: UTC }\nsteps:\n" +
			"  - { id: say, use: app.notify, with: { title: Hello, message: Hi } }\n"}), fake.Text("done"))
		h.send(c.ID, "save it")
		h.wait()
		got := lastResult(h.messages(c.ID))
		if !strings.Contains(got, "Saved pipeline tell") {
			t.Fatalf("not saved: %q", got)
		}
		if strings.Contains(got, "Next scheduled run: Thu 2026-12-24 08:00 UTC, the time zone written in the pipeline.") != on {
			t.Errorf("with a scheduler %v: %q", on, got)
		}
		if on && (len(asked) != 1 || asked[0] != h.pid) {
			t.Errorf("asked for %v, want the project %v once", asked, h.pid)
		}
	}
}
