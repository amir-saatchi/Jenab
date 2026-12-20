package store

import (
	"context"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/id"
)

// LastScheduled is the newest scheduled or catch-up run per pipeline,
// skipped ones included; manual and form runs don't count.
func TestLastScheduled(t *testing.T) {
	ctx := context.Background()
	p, err := OpenProject(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(ctx)
	at := time.Date(2026, 9, 27, 8, 0, 0, 0, time.UTC)
	add := func(pipeline, trigger string, status RunStatus, when time.Time) {
		t.Helper()
		r := Run{ID: id.Run(id.New()), Pipeline: pipeline, Trigger: trigger, StartedBy: id.SourceApp, Status: status,
			QueuedAt: when, StartedAt: when}
		if status != RunRunning {
			r.FinishedAt = when
		}
		if err := p.StartRun(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	add("a", "schedule", RunRunning, at)
	add("a", "catch_up", RunSkipped, at.Add(time.Hour))
	add("a", "manual", RunRunning, at.Add(2*time.Hour))
	add("b", "schedule", RunSkipped, at.Add(-time.Hour))
	add("c", "form", RunRunning, at)
	got, err := p.LastScheduled(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || !got["a"].Equal(at.Add(time.Hour)) || !got["b"].Equal(at.Add(-time.Hour)) {
		t.Errorf("last %v", got)
	}
}
