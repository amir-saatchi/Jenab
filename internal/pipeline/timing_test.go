package pipeline

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/store"
)

// timed is a pipeline's text with this trigger.
func timed(trigger string) store.Config {
	return store.Config{Kind: store.KindPipeline, ID: "p", YAML: `version: 1
id: p
trigger: ` + trigger + `
steps:
  - { id: tell, use: app.notify, with: { title: "Hi", message: "there" } }
`}
}

func clockAt(now time.Time) *fakeClock {
	c := newFakeClock()
	setNow(c, now)
	return c
}

// The next run of a text, told by a scheduler that was never started: with
// the pipeline's zone or the computer's, and over the changes to and from
// summer time (6.2).
func TestTiming(t *testing.T) {
	berlin := mustZone(t, "Europe/Berlin")
	for _, c := range []struct {
		name, trigger string
		now           time.Time
		want          string // the time with its offset; "" for none
		own           bool
	}{
		{"zone written", `{ schedule: "0 8 * * *", timezone: UTC }`, utc(2026, 12, 23, 9, 0), "2026-12-24T08:00:00Z", true},
		{"another zone written", `{ schedule: "0 8 * * *", timezone: Asia/Tehran }`, utc(2026, 12, 23, 9, 0), "2026-12-24T08:00:00+03:30", true},
		{"no zone", `{ schedule: "0 8 * * *" }`, utc(2026, 12, 23, 9, 0), "2026-12-24T08:00:00+01:00", false},
		{"no zone, later today", `{ schedule: "0 8 * * *" }`, utc(2026, 12, 23, 6, 59), "2026-12-23T08:00:00+01:00", false},
		// Berlin's clock goes from 02:00 to 03:00 on 2027-03-28.
		{"the day before summer time", `{ schedule: "0 8 * * *", timezone: Europe/Berlin }`, utc(2027, 3, 27, 12, 0), "2027-03-28T08:00:00+02:00", true},
		{"a time that summer time skips", `{ schedule: "30 2 * * *" }`, utc(2027, 3, 27, 12, 0), "2027-03-28T03:00:00+02:00", false},
		// And from 03:00 back to 02:00 on 2026-10-25.
		{"the day before winter time", `{ schedule: "0 8 * * *" }`, utc(2026, 10, 24, 12, 0), "2026-10-25T08:00:00+01:00", false},
		{"a time that comes twice", `{ schedule: "30 2 * * *" }`, utc(2026, 10, 24, 12, 0), "2026-10-25T02:30:00+02:00", false},
		{"between the two", `{ schedule: "30 2 * * *" }`, utc(2026, 10, 25, 0, 45), "2026-10-26T02:30:00+01:00", false},
		{"manual only", `{ manual: true }`, utc(2026, 12, 23, 9, 0), "", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := NewScheduler(SchedulerDeps{Clock: clockAt(c.now), Location: func() *time.Location { return berlin }})
			got := s.Timing(id.Project("x"), timed(c.trigger))
			if c.want == "" {
				if got != (Timing{}) {
					t.Errorf("got %+v, want no schedule", got)
				}
				return
			}
			if !got.Scheduled || got.Next.Format(time.RFC3339) != c.want || got.OwnZone != c.own || got.Paused || got.AllPaused {
				t.Errorf("got %+v, want %s, own zone %v", got, c.want, c.own)
			}
		})
	}
}

// A paused schedule has no next run, and Pause all says so for every one.
func TestTimingPaused(t *testing.T) {
	s := NewScheduler(SchedulerDeps{Clock: clockAt(utc(2026, 12, 23, 9, 0)), Paused: true})
	c := timed(`{ schedule: "0 8 * * *", timezone: UTC }`)
	if got := s.Timing("x", c); !got.Scheduled || !got.AllPaused || got.Paused || !got.Next.IsZero() {
		t.Errorf("under Pause all: %+v", got)
	}
	s.SetPaused(false)
	if got := s.Timing("x", c); !got.Scheduled || got.AllPaused || !got.Next.Equal(utc(2026, 12, 24, 8, 0)) {
		t.Errorf("after Resume all: %+v", got)
	}
	c.Paused = true
	if got := s.Timing("x", c); !got.Scheduled || !got.Paused || got.AllPaused || !got.Next.IsZero() {
		t.Errorf("paused by the user: %+v", got)
	}
}

// What Timing tells of a text before the scheduler has read it is what the
// scheduler then has: for a new pipeline, a changed schedule or zone, a
// save that keeps the schedule, and a clock that was set back after a run.
func TestTimingIsTheSchedulers(t *testing.T) {
	e := newSchedEnv(t, utc(2026, 12, 23, 7, 59))
	e.proj.DB.OnConfigs(func(cs []store.ConfigChange) { e.s.Changed(project.ConfigsChanged{Project: e.pid, Changes: cs}) })
	step := func(name, trigger string, want time.Time) {
		t.Helper()
		c := timed(trigger)
		before := e.s.Timing(e.pid, c)
		if !before.Next.Equal(want) {
			t.Errorf("%s: told %v before the save, want %v", name, before.Next, want)
		}
		e.save(c.YAML)
		waitFor(t, func() bool { next, ok := e.s.NextRun(e.pid, "p"); return ok && next.Equal(before.Next) })
		if after := e.s.Timing(e.pid, c); !after.Next.Equal(before.Next) || after.OwnZone != before.OwnZone {
			t.Errorf("%s: told %+v after the save, %+v before", name, after, before)
		}
	}
	step("new", `{ schedule: "0 8 * * *", timezone: UTC }`, utc(2026, 12, 23, 8, 0))
	step("another time", `{ schedule: "30 8 * * *", timezone: UTC }`, utc(2026, 12, 23, 8, 30))
	step("another zone", `{ schedule: "30 8 * * *", timezone: Asia/Tehran }`, utc(2026, 12, 24, 5, 0))
	step("same schedule", `{ schedule: "30 8 * * *", timezone: Asia/Tehran, manual: true }`, utc(2026, 12, 24, 5, 0))

	e = newSchedEnv(t, utc(2026, 12, 23, 7, 59), timed(`{ schedule: "0 8 * * *" }`).YAML)
	e.to(utc(2026, 12, 23, 8, 1))
	setNow(e.clock, utc(2026, 12, 23, 7, 58))
	if got := e.s.Timing(e.pid, timed(`{ schedule: "0 8 * * *", timezone: Europe/London }`)); !got.Next.Equal(utc(2026, 12, 24, 8, 0)) {
		t.Errorf("a time that ran before the clock was set back: told %v", got.Next)
	}
}

// A time that is due but that no check has handled yet isn't the next run:
// between the time and its check, and after the clock jumped over it.
func TestTimingNeverPast(t *testing.T) {
	const daily = `{ schedule: "0 8 * * *", timezone: UTC }`
	e := newSchedEnv(t, utc(2026, 12, 23, 7, 59), timed(daily).YAML)
	for _, now := range []time.Time{utc(2026, 12, 23, 8, 0), utc(2026, 12, 23, 8, 0).Add(100 * time.Millisecond), utc(2026, 12, 25, 7, 0), utc(2026, 12, 26, 9, 0)} {
		setNow(e.clock, now) // the minute's timer hasn't fired
		want := time.Date(now.Year(), now.Month(), now.Day(), 8, 0, 0, 0, time.UTC)
		if !want.After(now) {
			want = want.AddDate(0, 0, 1)
		}
		if got := e.s.Timing(e.pid, timed(daily)); !got.Next.Equal(want) {
			t.Errorf("at %v: told %v, want %v", now, got.Next, want)
		}
	}
}

// An id is looked up as the store keeps it, however the caller spells it.
func TestTimingSpelledID(t *testing.T) {
	const composed, decomposed = "\u0622\u0628", "\u0627\u0653\u0628"
	c := timed(`{ schedule: "0 8 * * *", timezone: UTC }`)
	c.YAML = strings.Replace(c.YAML, "id: p\n", "id: "+composed+"\n", 1)
	e := newSchedEnv(t, utc(2026, 12, 23, 7, 59), c.YAML)
	e.to(utc(2026, 12, 23, 8, 1))
	setNow(e.clock, utc(2026, 12, 23, 7, 58)) // its job knows that today's ran
	for _, id := range []string{composed, decomposed} {
		c.ID = id
		if got := e.s.Timing(e.pid, c); !got.Next.Equal(utc(2026, 12, 24, 8, 0)) {
			t.Errorf("%+q: told %v", id, got.Next)
		}
	}
}

type noList struct{ ScheduleProjects }

func (noList) List(context.Context) ([]store.ProjectEntry, error) { return nil, errors.New("no list") }

// A scheduler that couldn't start runs nothing, and says so.
func TestTimingNotStarted(t *testing.T) {
	s := NewScheduler(SchedulerDeps{Clock: clockAt(utc(2026, 12, 23, 9, 0)), Projects: noList{}})
	c := timed(`{ schedule: "0 8 * * *", timezone: UTC }`)
	if got := s.Timing("x", c); got.Down || got.Next.IsZero() {
		t.Errorf("before Start: %+v", got)
	}
	if err := s.Start(); err == nil {
		t.Fatal("it started")
	}
	if got := s.Timing("x", c); !got.Scheduled || !got.Down || !got.Next.IsZero() {
		t.Errorf("after Start failed: %+v", got)
	}
}
