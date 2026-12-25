package pipeline

import (
	gocmp "cmp"
	"slices"
	"time"

	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/store"
)

// The rail's schedules (SPEC 5.12, P4-11): the next runs across projects,
// each pipeline's flag, and Pause all.

// Upcoming is a pipeline's next scheduled run, for the rail's list.
type Upcoming struct {
	Project  id.Project `json:"project"`
	Pipeline string     `json:"pipeline"`
	Next     time.Time  `json:"next"`
	// Failures is how many times in a row its scheduled runs failed; it
	// is flagged at store.FlagAfter.
	Failures int `json:"failures"`
	// Paused is a schedule the user paused (6.10); only Flagged lists
	// those.
	Paused bool `json:"paused,omitempty"`
}

// Flagged reports a pipeline flagged after store.FlagAfter failures.
func (u Upcoming) Flagged() bool { return u.Failures >= store.FlagAfter }

// Upcoming lists the pipelines' next scheduled runs, soonest first, at
// most max (all for 0). Pipelines whose schedule the user paused are left
// out; under Pause all the times are those that come after a resume.
func (s *Scheduler) Upcoming(max int) []Upcoming {
	s.mu.Lock()
	out := make([]Upcoming, 0, len(s.jobs))
	for _, j := range s.jobs {
		if j.paused || j.next.IsZero() {
			continue
		}
		out = append(out, Upcoming{Project: j.key.project, Pipeline: j.key.pipeline, Next: j.next, Failures: j.failures})
	}
	s.mu.Unlock()
	slices.SortFunc(out, func(a, b Upcoming) int {
		return gocmp.Or(a.Next.Compare(b.Next), gocmp.Compare(a.Project, b.Project), gocmp.Compare(a.Pipeline, b.Pipeline))
	})
	if max > 0 && len(out) > max {
		out = out[:max]
	}
	return out
}

// Flagged lists every flagged pipeline with a schedule, by project and
// pipeline, without a cap: those the user paused too (Paused, and Next
// zero).
func (s *Scheduler) Flagged() []Upcoming {
	s.mu.Lock()
	var out []Upcoming
	for _, j := range s.jobs {
		if j.failures < store.FlagAfter {
			continue
		}
		u := Upcoming{Project: j.key.project, Pipeline: j.key.pipeline, Failures: j.failures, Paused: j.paused}
		if !j.paused {
			u.Next = j.next
		}
		out = append(out, u)
	}
	s.mu.Unlock()
	slices.SortFunc(out, func(a, b Upcoming) int {
		return gocmp.Or(gocmp.Compare(a.Project, b.Project), gocmp.Compare(a.Pipeline, b.Pipeline))
	})
	return out
}

// Timing is when a pipeline runs by its schedule, as the scheduler counts
// it (TASK-099): what save_pipeline and dry_run tell the agent.
type Timing struct {
	// Scheduled is false for a pipeline without a schedule, or with one
	// that doesn't load; the other fields are empty then.
	Scheduled bool
	// Next is the next scheduled time, in the schedule's zone. It is zero
	// while the schedule doesn't run (Paused, AllPaused, Down).
	Next time.Time
	// OwnZone: the pipeline names its zone; else it is the computer's.
	OwnZone bool
	// Paused: the user paused this pipeline's schedule. AllPaused: Pause
	// all is on.
	Paused, AllPaused bool
	// Down: the scheduler couldn't start, so it runs nothing.
	Down bool
}

// Timing is when c runs by its schedule once it is what is saved. A save
// reaches the registered jobs a moment later, and a text that is only tried
// never does, so the time is counted from c, the way update will count it.
// It works on a scheduler that wasn't started too.
func (s *Scheduler) Timing(p id.Project, c store.Config) Timing {
	now := s.now()
	c.ID = store.NormConfigID(c.ID)
	j := s.newJob(p, c, now)
	if j == nil {
		return Timing{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t := Timing{Scheduled: true, OwnZone: j.ownZone, Paused: j.paused, AllPaused: s.paused, Down: s.down}
	if t.Paused || t.AllPaused || t.Down {
		return t
	}
	next := nextTime(s.jobs[j.key], j, now)
	// A job that is due and not handled yet runs within a minute, but the
	// line names the time after that one: a past time never reads as next.
	if !next.After(now) {
		next = j.sched.Next(now, j.loc)
	}
	if !next.IsZero() {
		t.Next = next.In(j.loc)
	}
	return t
}

// Paused reports Pause all.
func (s *Scheduler) Paused() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.paused
}

// SetPaused is Pause all and Resume all (P4-11): while paused, no
// scheduled or catch-up run starts and the times that come are handled
// without one; manual and form runs still work. A resume counts from
// now, so nothing of the pause is caught up; it returns the resume's
// time, which the app keeps for the next start (SchedulerDeps.Resumed).
// changed is false when it was so already.
func (s *Scheduler) SetPaused(on bool) (resumed time.Time, changed bool) {
	now := s.now()
	s.mu.Lock()
	if s.paused == on {
		s.mu.Unlock()
		return time.Time{}, false
	}
	s.paused = on
	if !on {
		s.resumed = now
		for _, j := range s.jobs {
			j.next = j.sched.Next(later(now, j.fired), j.loc)
		}
	}
	s.mu.Unlock()
	if on {
		s.d.Log.Info("pipeline: scheduler: every schedule paused (Pause all)")
		return time.Time{}, true
	}
	s.d.Log.Info("pipeline: scheduler: every schedule resumed (Resume all); nothing of the pause is caught up")
	s.poke()
	return now, true
}

// SetFailures keeps a pipeline's failures in a row for the rail's flag:
// the runner's alerts give it after each scheduled run, and any success
// gives 0.
func (s *Scheduler) SetFailures(p id.Project, pipeline string, n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if j := s.jobs[runKey{p, store.NormConfigID(pipeline)}]; j != nil {
		j.failures = n
	}
}
