package shell_test

import (
	"strings"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/app"
	"github.com/amir-saatchi/jenab/internal/native/state"
	"github.com/amir-saatchi/jenab/internal/pipeline"
)

// The rail's Schedules lists the runs in progress and the next runs with
// their projects, marks the flagged ones and pauses all; choosing one
// opens its project's Pipelines tab. The bottom bar shows the open
// project's run with its time so far (SPEC 5.12, P4-11).
func TestTheSchedules(t *testing.T) {
	x := start(t, false)
	p := x.f.Projects[0].ID
	now := time.Now()
	x.st.Schedules.Now = func() time.Time { return now }
	next := now.Add(2 * time.Hour)
	x.f.SetSchedules(app.Schedules{
		Next:    []pipeline.Upcoming{{Project: p, Pipeline: "daily_btc", Next: next, Failures: 3}},
		Running: []pipeline.Status{{Project: p, Run: "r1", Pipeline: "fetch", State: "running", StartedAt: now.Add(-65 * time.Second)}},
		Flagged: []pipeline.Upcoming{{Project: p, Pipeline: "daily_btc", Next: next, Failures: 3}, {Project: p, Pipeline: "weekly", Failures: 4, Paused: true}},
	})
	x.st.Schedules.Refresh()
	x.settle(func() bool { return x.st.Schedules.Read })
	x.settle(nil)
	if err := x.tt.Click("Schedules: 2 flagged"); err != nil {
		t.Fatal(err)
	}
	menu := strings.Join(x.tt.Menu(), "|")
	for _, want := range []string{"fetch · Demo", "daily_btc · Demo", "weekly · Demo", "Pause all"} {
		if !strings.Contains(menu, want) {
			t.Fatalf("the menu has no %q: %q", want, menu)
		}
	}
	if err := x.tt.ChooseMenuItem("daily_btc · Demo"); err != nil {
		t.Fatal(err)
	}
	x.settle(func() bool { cur := x.st.Nav.Current(); return cur != nil && cur.Project == p })
	x.settle(nil)
	if x.st.Shell.RightTab != state.TabPipelines || x.st.Shell.RightHidden {
		t.Errorf("the Pipelines tab isn't open: %s, hidden %v", x.st.Shell.RightTab, x.st.Shell.RightHidden)
	}
	shows(t, x.tt, "▶ fetch 1m 05s")

	if err := x.tt.Click("Schedules: 2 flagged"); err != nil {
		t.Fatal(err)
	}
	if err := x.tt.ChooseMenuItem("Pause all"); err != nil {
		t.Fatal(err)
	}
	x.settle(func() bool { return x.st.Schedules.Paused })
	if !x.f.Paused() {
		t.Error("Pause all didn't reach the service")
	}
	x.settle(nil)
	if err := x.tt.Click("Schedules: every schedule is paused"); err != nil {
		t.Fatal(err)
	}
	if menu := strings.Join(x.tt.Menu(), "|"); !strings.Contains(menu, "Resume all") || !strings.Contains(menu, "Every schedule is paused") {
		t.Errorf("the paused menu: %q", menu)
	}
}

// A flagged pipeline whose schedule the user paused, with nothing else
// scheduled: the menu lists it as paused, and doesn't say no pipeline
// runs on a schedule (review 2, L3).
func TestSchedulesOnlyAPausedFlag(t *testing.T) {
	x := start(t, false)
	p := x.f.Projects[0].ID
	x.f.SetSchedules(app.Schedules{Flagged: []pipeline.Upcoming{{Project: p, Pipeline: "weekly", Failures: 4, Paused: true}}})
	x.st.Schedules.Refresh()
	x.settle(func() bool { return x.st.Schedules.Read })
	x.settle(nil)
	if err := x.tt.Click("Schedules: 1 flagged"); err != nil {
		t.Fatal(err)
	}
	menu := strings.Join(x.tt.Menu(), "|")
	if !strings.Contains(menu, "weekly · Demo") || strings.Contains(menu, "No pipeline runs on a schedule.") {
		t.Errorf("the menu: %q", menu)
	}
}
