package tool

import (
	"context"
	"errors"
	"time"

	"github.com/amir-saatchi/jenab/internal/store"
)

// timingLine tells the model when a pipeline runs by its schedule, with a
// line break before it: the time in the schedule's zone and whose zone that
// is, or why there is none (TASK-099). c is the pipeline as saved, or with
// tried a text that would be. It is "" where no scheduler is there to ask,
// or it couldn't start.
func timingLine(env *Env, c store.Config, tried bool) string {
	if env.Timing == nil {
		return ""
	}
	t := env.Timing(c)
	switch {
	case !t.Scheduled:
		return "\nIt has no schedule: it runs only when someone starts it."
	case t.Down:
		return ""
	case t.Paused && t.AllPaused:
		return "\nIts schedule is paused, and so are all schedules in the app: no run is planned until the user resumes both."
	case t.Paused:
		return "\nIts schedule is paused, so no run is planned until the user resumes it."
	case t.AllPaused:
		return "\nThe user paused all schedules in the app, so no run is planned until they resume them."
	case t.Next.IsZero():
		return "\nIts schedule has no time to come."
	}
	s := "\nNext scheduled run"
	if tried {
		s += " if you save it like this"
	}
	s += ": " + zoned(t.Next)
	if t.OwnZone {
		return s + ", the time zone written in the pipeline."
	}
	return s + ", the computer's own time zone, as the pipeline has no timezone; write one if the user named a zone."
}

// dryTiming is timingLine for the pipeline of a dry run. A text that isn't
// saved would keep the pause of the pipeline it replaces. When that can't be
// read the line is left out: the dry run's own result matters more.
func dryTiming(ctx context.Context, env *Env, r *runnable) string {
	c, err := env.Project.DB.Config(ctx, store.KindPipeline, r.id)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return ""
	}
	return timingLine(env, store.Config{Kind: store.KindPipeline, ID: r.id, YAML: r.yaml, Paused: c.Paused}, r.rev == 0)
}

// zoned is t in its zone, with the zone's name and offset. Go calls the
// computer's zone Local, and Windows has no IANA name for it, so its short
// name stands there when it has one.
func zoned(t time.Time) string {
	name := t.Location().String()
	if name == "Local" {
		name, _ = t.Zone()
	}
	s := t.Format("Mon 2006-01-02 15:04")
	if name == "UTC" {
		return s + " UTC"
	}
	if name != "" && name[0] != '+' && name[0] != '-' {
		s += " " + name
	}
	return s + " (UTC" + t.Format("-07:00") + ")"
}
