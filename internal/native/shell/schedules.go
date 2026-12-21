package shell

import (
	"fmt"

	"github.com/amir-saatchi/jenab/internal/native/kit"
	"github.com/amir-saatchi/jenab/internal/native/state"
	"github.com/amir-saatchi/jenab/internal/store"
)

// The rail's schedules and the bottom bar's runs (SPEC 5.12, P4-11).

// schedules is the rail's Schedules item: the runs in progress and the
// next scheduled runs across projects, flagged pipelines marked, with
// Pause all. Choosing a run opens its project's Pipelines tab. A count
// on the button is the flagged pipelines.
func (s *Shell) schedules(c *kit.Context) {
	st := s.Stores
	sc := st.Schedules
	flagged := sc.FlaggedCount()
	label := "Schedules"
	switch {
	case sc.Paused:
		label = "Schedules: every schedule is paused"
	case flagged > 0:
		label = fmt.Sprintf("Schedules: %d flagged", flagged)
	}
	b := kit.Tooltip(kit.IconButton(c, kit.IconSchedules, label, kit.Ghost), label)
	b.Children(func() {
		if flagged > 0 {
			kit.Count(c, flagged, kit.Red)
		}
	})
	kit.MenuOn(b, func(m *kit.Menu) {
		if sc.Paused {
			m.Item("Every schedule is paused").Subtitle("No scheduled run starts until Resume all; manual runs still do.").Disabled(true)
		}
		for _, r := range sc.Running {
			if m.Item(r.Pipeline + " · " + s.projectName(r.Project)).Subtitle("Running: " + sc.RunText(r)).Chosen() {
				st.OpenPipelines(r.Project)
			}
		}
		for _, u := range sc.Next {
			sub := sc.NextText(u.Next)
			if u.Flagged() {
				sub += fmt.Sprintf(" · flagged: failed %d times in a row", u.Failures)
			}
			if m.Item(u.Pipeline + " · " + s.projectName(u.Project)).Subtitle(sub).Chosen() {
				st.OpenPipelines(u.Project)
			}
		}
		elsewhere := sc.FlaggedElsewhere()
		for _, u := range elsewhere {
			when := "later"
			switch {
			case u.Paused:
				when = "its schedule is paused"
			case u.Next.IsZero():
				when = "no next time"
			}
			sub := fmt.Sprintf("Flagged: failed %d times in a row · %s", u.Failures, when)
			if m.Item(u.Pipeline + " · " + s.projectName(u.Project)).Subtitle(sub).Chosen() {
				st.OpenPipelines(u.Project)
			}
		}
		switch {
		case sc.Err != "" && !sc.Read:
			m.Item("The schedules can't be read.").Subtitle(sc.Err).Disabled(true)
		case len(sc.Running)+len(sc.Next)+len(elsewhere) == 0 && sc.Read:
			m.Item("No pipeline runs on a schedule.").Disabled(true)
		}
		if !sc.Read {
			return
		}
		m.Separator()
		if sc.Paused {
			if m.Item("Resume all").Chosen() {
				sc.PauseAll(false)
			}
		} else if m.Item("Pause all").Subtitle(fmt.Sprintf("Until you resume; flagged after %d failures", store.FlagAfter)).Chosen() {
			sc.PauseAll(true)
		}
	})
}

// pipelineStatus is the bottom bar's pipelines for the project shown: its
// runs in progress with their time so far, else its next scheduled run.
// A click opens its Pipelines tab.
func (s *Shell) pipelineStatus(c *kit.Context, place *state.Place) {
	st := s.Stores
	sc := st.Schedules
	if place == nil || place.Project == "" {
		return
	}
	p := place.Project
	if runs := sc.RunningIn(p); len(runs) > 0 {
		for _, r := range runs {
			if kit.StatusButton(c.Key(string(r.Run)), "▶ "+sc.RunText(r)).Clicked() {
				st.OpenPipelines(p)
			}
		}
		return
	}
	u, ok := sc.NextIn(p)
	if !ok {
		return
	}
	text := "Next: " + u.Pipeline + " " + sc.NextText(u.Next)
	if sc.Paused {
		text = "Schedules paused"
	}
	if kit.StatusButton(c, text).Clicked() {
		st.OpenPipelines(p)
	}
}
