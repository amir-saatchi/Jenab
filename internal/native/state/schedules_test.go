package state

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/app"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/pipeline"
)

// pipelinesFake lists one run and two next runs; PauseAll fails while
// fail is set.
type pipelinesFake struct {
	mu     sync.Mutex
	paused bool
	reads  atomic.Int32
	fail   atomic.Bool
}

func (f *pipelinesFake) Schedules(context.Context) (app.Schedules, error) {
	f.reads.Add(1)
	f.mu.Lock()
	defer f.mu.Unlock()
	at := time.Date(2026, 9, 27, 8, 0, 0, 0, time.UTC)
	return app.Schedules{Paused: f.paused,
		Next: []pipeline.Upcoming{{Project: "p1", Pipeline: "daily", Next: at, Failures: 3}, {Project: "p2", Pipeline: "hourly", Next: at.Add(time.Hour)}},
		Running: []pipeline.Status{{Project: "p1", Run: "r1", Pipeline: "fetch", State: "running", StartedAt: at.Add(-125 * time.Second)},
			{Project: "p2", Run: "r2", Pipeline: "slow", State: "queued"}},
		Flagged: []pipeline.Upcoming{{Project: "p1", Pipeline: "daily", Next: at, Failures: 3}, {Project: "p3", Pipeline: "paused", Failures: 5, Paused: true}}}, nil
}

func (f *pipelinesFake) PauseAll(ctx context.Context, on bool) (app.Schedules, error) {
	if f.fail.Load() {
		return app.Schedules{}, errors.New("config.yaml can't be written")
	}
	f.mu.Lock()
	f.paused = on
	f.mu.Unlock()
	return f.Schedules(ctx)
}

// The schedules read while the window shows; Pause all shows at once, and
// one that fails shows a toast and the lists as they are.
func TestSchedulesStore(t *testing.T) {
	defer func(d time.Duration) { BarEvery = d }(BarEvery)
	BarEvery = 5 * time.Millisecond
	l := newLoop()
	f := &pipelinesFake{}
	var errs []error
	s := NewSchedules(f, l.post, func(err error) { errs = append(errs, err) })
	at := time.Date(2026, 9, 27, 8, 0, 0, 0, time.UTC)
	s.Now = func() time.Time { return at }
	var shown atomic.Bool
	s.Visible = shown.Load
	s.Start()
	defer s.Stop()
	time.Sleep(30 * time.Millisecond)
	l.drain()
	if s.Read || f.reads.Load() != 0 {
		t.Fatal("read while the window was hidden")
	}
	shown.Store(true)
	until(t, l, func() bool { return s.Read })
	same(t, s.FlaggedCount(), 2) // a flagged pipeline outside Next counts too
	if fe := s.FlaggedElsewhere(); len(fe) != 1 || fe[0].Pipeline != "paused" {
		t.Errorf("flagged elsewhere %+v", fe)
	}
	runs := s.RunningIn("p1")
	same(t, len(runs), 1)
	same(t, s.RunText(runs[0]), "fetch 2m 05s")
	same(t, s.RunText(s.RunningIn("p2")[0]), "slow queued")
	u, ok := s.NextIn("p2")
	if !ok || u.Pipeline != "hourly" {
		t.Fatalf("next in p2: %+v %v", u, ok)
	}
	if _, ok := s.NextIn("p3"); ok {
		t.Error("a project with no schedule has a next run")
	}
	s.PauseAll(true)
	until(t, l, func() bool { return s.Paused })
	f.fail.Store(true)
	s.PauseAll(false)
	until(t, l, func() bool { return len(errs) == 1 })
	if !s.Paused {
		t.Error("a resume that failed shows as resumed")
	}
}

func TestSchedulesTexts(t *testing.T) {
	loc := time.FixedZone("Tehran", 3*3600+1800)
	now := time.Date(2026, 9, 27, 22, 0, 0, 0, loc)
	s := &Schedules{Now: func() time.Time { return now }}
	same(t, s.NextText(time.Date(2026, 9, 27, 23, 30, 0, 0, loc)), "today 23:30")
	same(t, s.NextText(time.Date(2026, 9, 27, 21, 0, 0, 0, time.UTC)), "tomorrow 00:30") // in the user's zone
	same(t, s.NextText(time.Date(2026, 9, 29, 8, 0, 0, 0, loc)), "Tue 29 Sep 08:00")
	same(t, elapsed(45*time.Second), "45s")
	same(t, elapsed(time.Hour+2*time.Minute+30*time.Second), "1h 02m")
	same(t, elapsed(-time.Second), "0s")
}

// loginFake is Start at login in memory.
type loginFake struct {
	mu    sync.Mutex
	st    app.LoginState
	fail  bool
	shown int
}

func (f *loginFake) StartAtLogin(context.Context) (app.LoginState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.st, nil
}

func (f *loginFake) SetStartAtLogin(_ context.Context, on bool) (app.LoginState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail {
		return app.LoginState{}, errors.New("no")
	}
	f.st.On, f.st.Asked = on, true
	return f.st, nil
}

func (f *loginFake) LoginAskShown(context.Context) (app.LoginState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.shown++
	f.st.Asked = true
	return f.st, nil
}

// The ask shows a toast whose action turns Start at login on, and counts
// as shown; a notification of a pipeline opens its Pipelines tab.
func TestLoginAskAndPipelinesOpen(t *testing.T) {
	f, fp, l := &fakeServices{}, &fakeProjects{}, newLoop()
	lf := &loginFake{st: app.LoginState{Supported: true}}
	s := NewStores(API{Projects: fp, Chats: f, Settings: &fakeSettings{}, System: f, Login: lf}, l.post)
	defer s.Close()
	s.Apply(app.EventLoginAsk, app.LoginAsk{Project: "p1", Pipeline: "daily"})
	ts := s.TakeToasts()
	if len(ts) != 1 || ts[0].Action != "Start at login" || !ts[0].Sticky {
		t.Fatalf("toasts %+v", ts)
	}
	until(t, l, func() bool { return s.Login.State != nil && s.Login.State.Asked })
	ts[0].OnAction()
	on := func() bool {
		lf.mu.Lock()
		defer lf.mu.Unlock()
		return lf.st.On
	}
	until(t, l, func() bool { return on() && s.Login.State.On })
	l.drain()
	same(t, lf.shown, 1)
	// A failed switch shows the old state again, and a toast.
	lf.mu.Lock()
	lf.fail = true
	lf.mu.Unlock()
	s.Login.Set(false)
	if s.Login.State.On {
		t.Error("the switch doesn't show the change at once")
	}
	until(t, l, func() bool { return s.Login.State.On && len(s.Toasts) == 1 })

	s.Shell.RightHidden = true
	s.Apply(app.EventOpen, app.Open{Project: "p1", Pipeline: "daily"})
	if s.Shell.RightTab != TabPipelines || s.Shell.RightHidden {
		t.Errorf("right sidebar %s hidden %v", s.Shell.RightTab, s.Shell.RightHidden)
	}
	until(t, l, func() bool { cur := s.Nav.Current(); return cur != nil && cur.Project == id.Project("p1") })
}

// An ask that comes while the window is hidden (a start with
// --background, or closed to the tray) waits, and isn't counted as
// shown, until the window shows; it shows once (review 1, L7).
func TestLoginAskWaitsForTheWindow(t *testing.T) {
	defer func(d time.Duration) { BarEvery = d }(BarEvery)
	BarEvery = 5 * time.Millisecond
	f, fp, l := &fakeServices{}, &fakeProjects{}, newLoop()
	lf := &loginFake{st: app.LoginState{Supported: true}}
	s := NewStores(API{Projects: fp, Chats: f, Settings: &fakeSettings{}, System: f, Login: lf}, l.post)
	defer s.Close()
	var visible atomic.Bool
	s.Schedules.Visible = visible.Load
	s.Schedules.Start()
	s.Apply(app.EventLoginAsk, app.LoginAsk{Project: "p1", Pipeline: "daily"})
	s.Apply(app.EventLoginAsk, app.LoginAsk{Project: "p1", Pipeline: "hourly"})
	time.Sleep(30 * time.Millisecond)
	l.drain()
	shown := func() int {
		lf.mu.Lock()
		defer lf.mu.Unlock()
		return lf.shown
	}
	if ts := s.TakeToasts(); len(ts) != 0 || shown() != 0 {
		t.Fatalf("asked while hidden: toasts %+v, shown %d", ts, shown())
	}
	visible.Store(true)
	until(t, l, func() bool { return len(s.Toasts) == 1 })
	until(t, l, func() bool { return shown() == 1 })
	if ts := s.TakeToasts(); len(ts) != 1 || ts[0].Action != "Start at login" {
		t.Fatalf("toasts %+v", ts)
	}
	time.Sleep(30 * time.Millisecond)
	l.drain()
	s.Apply(app.EventLoginAsk, app.LoginAsk{Project: "p1", Pipeline: "weekly"})
	if ts := s.TakeToasts(); len(ts) != 0 || shown() != 1 {
		t.Errorf("asked twice: toasts %+v, shown %d", ts, shown())
	}
}
