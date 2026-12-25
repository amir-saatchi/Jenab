package tool

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/pipeline"
	"github.com/amir-saatchi/jenab/internal/store"
)

// stillClock is a scheduler's clock that stands at now.
type stillClock struct{ now time.Time }

func (c *stillClock) Now() time.Time                                   { return c.now }
func (c *stillClock) AfterFunc(time.Duration, func()) pipeline.Stopper { panic("not started") }

// timedYAML is localYAML with this trigger.
func timedYAML(trigger string) string {
	return strings.Replace(localYAML, "trigger: { manual: true }", "trigger: "+trigger, 1)
}

// newTimed is a turn whose times come from a scheduler that isn't started,
// at 2026-12-23 09:00 UTC on a computer in zone.
func newTimed(t *testing.T, zone string) (*runTurn, *pipeline.Scheduler, *stillClock) {
	t.Helper()
	loc, err := time.LoadLocation(zone)
	if err != nil {
		t.Fatal(err)
	}
	rt := newRunTurn(t)
	clock := &stillClock{time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC)}
	s := pipeline.NewScheduler(pipeline.SchedulerDeps{Clock: clock, Location: func() *time.Location { return loc }})
	rt.env.Timing = func(c store.Config) pipeline.Timing { return s.Timing(rt.env.Project.ID, c) }
	return rt, s, clock
}

// save_pipeline and dry_run say when the pipeline runs next, in which zone,
// and whose zone that is (TASK-099).
func TestTimingLine(t *testing.T) {
	const saved, tried = "Next scheduled run: ", "Next scheduled run if you save it like this: "
	const written = ", the time zone written in the pipeline."
	const own = ", the computer's own time zone, as the pipeline has no timezone; write one if the user named a zone."
	const manual = "It has no schedule: it runs only when someone starts it."
	for _, c := range []struct {
		name, trigger, zone string
		now                 time.Time
		when, whose         string // when "": whose is the whole line
	}{
		{"UTC written", `{ schedule: "0 8 * * *", timezone: UTC }`, "Asia/Tehran", time.Time{}, "Thu 2026-12-24 08:00 UTC", written},
		{"a zone written", `{ schedule: "0 8 * * *", timezone: Europe/Berlin }`, "Asia/Tehran", time.Time{}, "Thu 2026-12-24 08:00 Europe/Berlin (UTC+01:00)", written},
		{"none", `{ schedule: "0 8 * * *" }`, "Asia/Tehran", time.Time{}, "Thu 2026-12-24 08:00 Asia/Tehran (UTC+03:30)", own},
		{"to summer time", `{ schedule: "30 2 * * *" }`, "Europe/Berlin", time.Date(2027, 3, 27, 12, 0, 0, 0, time.UTC), "Sun 2027-03-28 03:00 Europe/Berlin (UTC+02:00)", own},
		{"to winter time", `{ schedule: "30 2 * * *" }`, "Europe/Berlin", time.Date(2026, 10, 24, 12, 0, 0, 0, time.UTC), "Sun 2026-10-25 02:30 Europe/Berlin (UTC+02:00)", own},
		{"manual only", `{ manual: true }`, "Asia/Tehran", time.Time{}, "", manual},
	} {
		t.Run(c.name, func(t *testing.T) {
			rt, _, clock := newTimed(t, c.zone)
			if !c.now.IsZero() {
				clock.now = c.now
			}
			line := func(head string) string {
				if c.when == "" {
					return c.whose
				}
				return head + c.when + c.whose
			}
			y := timedYAML(c.trigger)
			hasLine(t, rt.ok(t, "dry_run", dry(y, nil)).Text, 1, line(tried))
			hasLine(t, rt.ok(t, "save_pipeline", cfg(y)).Text, 1, line(saved))
			hasLine(t, rt.ok(t, "save_pipeline", cfg(y)).Text, 1, line(saved)) // No change
			hasLine(t, rt.ok(t, "dry_run", dry("note_it", nil)).Text, 1, line(saved))
		})
	}
}

// hasLine checks line n of a result, and that no other says when it runs.
func hasLine(t *testing.T, text string, n int, want string) {
	t.Helper()
	ls := strings.Split(text, "\n")
	if len(ls) <= n || ls[n] != want {
		t.Errorf("line %d isn't %q:\n%s", n+1, want, text)
	}
	if strings.Count(text, "scheduled run") > 1 {
		t.Errorf("told twice:\n%s", text)
	}
}

// A changed schedule is told anew, and a paused one says so instead, also
// for a text that would replace a paused pipeline.
func TestTimingLineChangedAndPaused(t *testing.T) {
	rt, s, _ := newTimed(t, "UTC")
	ctx := context.Background()
	rt.ok(t, "save_pipeline", cfg(timedYAML(`{ schedule: "0 8 * * *", timezone: UTC }`)))
	later := timedYAML(`{ schedule: "30 21 * * 5", timezone: UTC }`)
	hasLine(t, rt.ok(t, "save_pipeline", cfg(later)).Text, 1, "Next scheduled run: Fri 2026-12-25 21:30 UTC, the time zone written in the pipeline.")

	s.SetPaused(true)
	const all = "The user paused all schedules in the app, so no run is planned until they resume them."
	hasLine(t, rt.ok(t, "save_pipeline", cfg(later)).Text, 1, all)
	hasLine(t, rt.ok(t, "dry_run", dry(later, nil)).Text, 1, all)
	s.SetPaused(false)

	if _, err := rt.env.Project.DB.SetPipelinePaused(ctx, store.PipelinePause{ID: "note_it", Paused: true, Source: id.SourceUser}); err != nil {
		t.Fatal(err)
	}
	const paused = "Its schedule is paused, so no run is planned until the user resumes it."
	hasLine(t, rt.ok(t, "save_pipeline", cfg(timedYAML(`{ schedule: "0 9 * * *" }`))).Text, 1, paused)
	hasLine(t, rt.ok(t, "dry_run", dry(later, nil)).Text, 1, paused)
	hasLine(t, rt.ok(t, "dry_run", dry("note_it", nil)).Text, 1, paused)

	// Both: resuming one of them alone starts nothing.
	s.SetPaused(true)
	const both = "Its schedule is paused, and so are all schedules in the app: no run is planned until the user resumes both."
	hasLine(t, rt.ok(t, "save_pipeline", cfg(timedYAML(`{ schedule: "0 9 * * *" }`))).Text, 1, both)
	hasLine(t, rt.ok(t, "dry_run", dry(later, nil)).Text, 1, both)
}

// The computer's zone as Go has it on Windows has no IANA name: its short
// name is told when it is one, and the offset always.
func TestTimingLineLocalZone(t *testing.T) {
	at := func(name string, off int) time.Time {
		return time.Date(2026, 12, 24, 8, 0, 0, 0, time.FixedZone(name, off))
	}
	for _, c := range []struct {
		t    time.Time
		want string
	}{
		{at("CET", 3600), "Thu 2026-12-24 08:00 CET (UTC+01:00)"},
		{at("+0330", 12600), "Thu 2026-12-24 08:00 (UTC+03:30)"},
		{at("-03", -10800), "Thu 2026-12-24 08:00 (UTC-03:00)"},
		{at("UTC", 0), "Thu 2026-12-24 08:00 UTC"},
		{at("", 0), "Thu 2026-12-24 08:00 (UTC+00:00)"},
	} {
		if got := zoned(c.t); got != c.want {
			t.Errorf("got %q, want %q", got, c.want)
		}
	}
}

// Without a scheduler to ask no time is told, and a view has none.
func TestTimingLineLeftOut(t *testing.T) {
	rt, _, _ := newTimed(t, "UTC")
	rt.approveHosts(t, chat.GrantAlways, "api.example.com")
	if r := rt.ok(t, "save_view", cfg(chartYAML)); strings.Contains(r.Text, "schedule") {
		t.Errorf("a view: %s", r.Text)
	}
	y := timedYAML(`{ schedule: "0 8 * * *" }`)
	for name, timing := range map[string]func(store.Config) pipeline.Timing{
		"without a scheduler":     nil,
		"one that couldn't start": func(store.Config) pipeline.Timing { return pipeline.Timing{Scheduled: true, Down: true} },
	} {
		rt.env.Timing = timing
		for _, text := range []string{rt.ok(t, "save_pipeline", cfg(y)).Text, rt.ok(t, "dry_run", dry(y, nil)).Text} {
			if strings.Contains(text, "schedule") {
				t.Errorf("%s: %s", name, text)
			}
		}
	}
}
