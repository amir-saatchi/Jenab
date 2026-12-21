package statetest

import (
	"context"
	"slices"

	"github.com/amir-saatchi/jenab/internal/app"
)

// pipelines is the rail's schedules and the bottom bar's runs: the
// Fake's Schedules, and Pause all on them.
type pipelines struct{ f *Fake }

func (p pipelines) Schedules(context.Context) (app.Schedules, error) {
	p.f.mu.Lock()
	defer p.f.mu.Unlock()
	sc := p.f.Schedules
	sc.Next, sc.Running, sc.Flagged = slices.Clone(sc.Next), slices.Clone(sc.Running), slices.Clone(sc.Flagged)
	return sc, nil
}

func (p pipelines) PauseAll(ctx context.Context, on bool) (app.Schedules, error) {
	p.f.mu.Lock()
	p.f.Schedules.Paused = on
	p.f.mu.Unlock()
	return p.Schedules(ctx)
}

// SetSchedules sets what the schedules read.
func (f *Fake) SetSchedules(sc app.Schedules) {
	f.mu.Lock()
	f.Schedules = sc
	f.mu.Unlock()
}

// Paused reports Pause all as the fake holds it.
func (f *Fake) Paused() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.Schedules.Paused
}
