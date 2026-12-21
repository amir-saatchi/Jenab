package pipeline

import (
	"fmt"
	"io/fs"
	"strings"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/store"
)

// An every-minute schedule that keeps failing before it starts writes a
// row for the first failure, one for the failure that reaches the flag
// (P4-11), then one an hour saying how many it stands for; a different
// failure gets a row at once. One warning per kind.
func TestNotStartedThrottled(t *testing.T) {
	e := newSchedEnv(t, utc(2026, 9, 27, 7, 59), scheduled("p", "* * * * *", ""))
	e.exec(`UPDATE _jenab_pipelines SET config = ? WHERE id = 'p'`, "version: 1\nid: p\nsteps: [")
	e.to(utc(2026, 9, 27, 9, 5)) // 66 failures, 08:00 to 09:05
	rs := e.runs("p", 3)
	want := "; the same failure 59 more times since 2026-09-27T08:02:00Z"
	if !rs[0].QueuedAt.Equal(utc(2026, 9, 27, 8, 0).Add(checkMargin)) || !rs[1].QueuedAt.Equal(utc(2026, 9, 27, 8, 2).Add(checkMargin)) ||
		!rs[2].QueuedAt.Equal(utc(2026, 9, 27, 9, 2).Add(checkMargin)) ||
		strings.Contains(rs[0].Error, "the same failure") || !strings.HasSuffix(rs[2].Error, want) {
		t.Fatalf("rows %s", runList(rs))
	}
	if a, b, c := NotStartedFailures(rs[0].Error), NotStartedFailures(rs[1].Error), NotStartedFailures(rs[2].Error); a != 1 || b != 2 || c != 60 {
		t.Errorf("failures %d, %d and %d, want 1, 2 and 60", a, b, c)
	}
	// Another failure: a row at the next time.
	e.exec(`UPDATE _jenab_pipelines SET config = ? WHERE id = 'p'`, "- a list, not a pipeline\n")
	e.tick()
	rs = e.runs("p", 4)
	if strings.Contains(rs[3].Error, "the same failure") || rs[3].Error == rs[2].Error {
		t.Errorf("rows %s", runList(rs))
	}
	if n := strings.Count(e.logs.String(), `level=WARN msg="pipeline: scheduled run: not started"`); n != 2 {
		t.Errorf("%d warnings, want one per failure", n)
	}
	if last, _ := e.proj.DB.LastScheduled(e.ctx); !last["p"].Equal(rs[3].QueuedAt) {
		t.Errorf("last scheduled %v", last)
	}
}

// NotStartedFailures reads the count back; other texts count as one.
func TestNotStartedFailures(t *testing.T) {
	for text, want := range map[string]int{
		"failed before the run started: p doesn't load: x":                                                           1,
		"failed before the run started: p doesn't load: x" + store.SameFailures(7, "2026-09-27T08:00:00Z"):           8,
		"skipped: the scheduled time … was missed":                                                                   1,
		"failed before the run started: the same failure 3 more times since then; the same failure x":                1,
		"failed before the run started: p doesn't load: x; the same failure 1 more times since 2026-09-27T08:00:00Z": 2, // a row from before P4-11
		"failed before the run started: p doesn't load: x; the same failure 1 more time since 2026-09-27T08:00:00Z":  2,
	} {
		if got := NotStartedFailures(text); got != want {
			t.Errorf("%q: %d, want %d", text, got, want)
		}
	}
}

// A save that comes in while its project's changes are being read waits
// for that read, and applies as soon as it ends, not at the next minute.
func TestSaveDuringRead(t *testing.T) {
	e := newSchedEnv(t, utc(2026, 9, 27, 7, 58), scheduled("q", "30 8 * * *", ""))
	e.proj.DB.OnConfigs(func(cs []store.ConfigChange) { e.s.Changed(project.ConfigsChanged{Project: e.pid, Changes: cs}) })
	e.s.mu.Lock()
	e.s.reading[e.pid] = true // a read of the project in flight
	e.s.mu.Unlock()
	e.save(scheduled("q", "10 8 * * *", ""))
	e.checked() // the save's check: the change waits for the read
	if next, _ := e.s.NextRun(e.pid, "q"); !next.Equal(utc(2026, 9, 27, 8, 30)) {
		t.Fatalf("next during the read %s", next)
	}
	now := e.clock.Now()
	e.s.readDone(e.pid, false) // the read ends within its check's wait
	e.checked()
	if next, _ := e.s.NextRun(e.pid, "q"); !next.Equal(utc(2026, 9, 27, 8, 10)) || !e.clock.Now().Equal(now) {
		t.Errorf("next %s at %s", next, e.clock.Now())
	}
}

// A change read just as its project was dropped doesn't bring a job back.
func TestUpdateAfterDrop(t *testing.T) {
	e := newSchedEnv(t, utc(2026, 9, 27, 7, 58), scheduled("p", "0 9 * * *", ""))
	cfg, err := e.proj.DB.Config(e.ctx, store.KindPipeline, "p")
	if err != nil {
		t.Fatal(err)
	}
	j := e.s.newJob(e.pid, cfg, e.clock.Now())
	e.s.dropProject(e.pid, "a test")
	e.s.update(runKey{e.pid, "p"}, j)
	if _, ok := e.s.NextRun(e.pid, "p"); ok {
		t.Error("a dropped project's job came back")
	}
}

// A start that fails with a file not found inside a project that is there
// doesn't drop the project.
func TestNotExistIsNotGone(t *testing.T) {
	e := newSchedEnv(t, utc(2026, 9, 27, 7, 58), scheduled("p", "0 9 * * *", ""))
	req := Request{Project: e.pid, Pipeline: "p", Trigger: TriggerSchedule}
	e.s.failure(req, "pipeline: scheduled run: not started", fmt.Errorf("a step's file: %w", fs.ErrNotExist))
	if _, ok := e.s.NextRun(e.pid, "p"); !ok {
		t.Error("the project was dropped")
	}
	if !strings.Contains(e.logs.String(), `level=WARN msg="pipeline: scheduled run: not started"`) {
		t.Errorf("no warning:\n%s", e.logs.String())
	}
}

// Changes of a project that keeps failing to open warn once, then log at
// debug level, until a read works.
func TestRefreshFailureWarnsOnce(t *testing.T) {
	fp := &flakyProjects{}
	e := newSchedEnvWith(t, utc(2026, 9, 27, 7, 58), schedOpts{
		projects: func(m *project.Manager) ScheduleProjects { fp.Manager = m; return fp },
	}, scheduled("q", "30 8 * * *", ""))
	e.proj.DB.OnConfigs(func(cs []store.ConfigChange) { e.s.Changed(project.ConfigsChanged{Project: e.pid, Changes: cs}) })
	fp.mu.Lock()
	fp.fail = 3
	fp.mu.Unlock()
	e.save(scheduled("q", "45 8 * * *", ""))
	e.checked()
	e.tick()
	e.tick()
	e.tick() // the fourth try reads it
	waitFor(t, func() bool { next, _ := e.s.NextRun(e.pid, "q"); return next.Equal(utc(2026, 9, 27, 8, 45)) })
	logs := e.logs.String()
	if w, d := strings.Count(logs, `level=WARN msg="pipeline: scheduler: changed pipelines not read`), strings.Count(logs, `level=DEBUG msg="pipeline: scheduler: changed pipelines not read`); w != 1 || d != 2 {
		t.Errorf("%d warnings and %d debug lines, want 1 and 2:\n%s", w, d, logs)
	}
}

// A small step back, then a restart: the start counts from the newest
// scheduled run, so its minute doesn't run again. After an hour or more
// back, it counts from now.
func TestRestartAfterSmallStepBack(t *testing.T) {
	e := newSchedEnv(t, utc(2026, 9, 27, 9, 59), scheduled("each", "* * * * *", ""))
	e.tick() // 10:00
	e.tick() // 10:01
	e.runs("each", 2)
	e.restart(utc(2026, 9, 27, 10, 0).Add(30 * time.Second))
	if next, _ := e.s.NextRun(e.pid, "each"); !next.Equal(utc(2026, 9, 27, 10, 2)) {
		t.Errorf("next after a restart 31 s back %s", next)
	}
	e.to(utc(2026, 9, 27, 10, 3))
	rs := e.runs("each", 4)
	if !rs[2].QueuedAt.Equal(utc(2026, 9, 27, 10, 2).Add(checkMargin)) {
		t.Errorf("runs %s", runList(rs))
	}
	e.restart(utc(2026, 9, 27, 9, 0))
	if next, _ := e.s.NextRun(e.pid, "each"); !next.Equal(utc(2026, 9, 27, 9, 1)) {
		t.Errorf("next after a restart an hour back %s", next)
	}
}
