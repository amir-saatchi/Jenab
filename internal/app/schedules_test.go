package app

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/agent"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/login"
	"github.com/amir-saatchi/jenab/internal/pipeline"
	"github.com/amir-saatchi/jenab/internal/store"
)

// Pause all is kept in config.yaml with its resume, a save of the
// Settings screen opened before it doesn't undo it, and the lists show
// it.
func TestPauseAllService(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, t.TempDir())
	appCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	runs := pipeline.New(pipeline.Deps{Context: appCtx, Projects: e.pm})
	sched := pipeline.NewScheduler(pipeline.SchedulerDeps{Context: appCtx, Runs: runs, Projects: e.pm})
	if err := sched.Start(); err != nil {
		t.Fatal(err)
	}
	defer sched.Stop()
	ps := NewServices(Services{Projects: e.pm, Registry: e.reg, Settings: e.settings, Runs: runs, Scheduler: sched}).Pipelines
	stale, err := e.svc.Settings.Get(ctx) // the Settings screen, opened before the pause
	if err != nil {
		t.Fatal(err)
	}
	sc, err := ps.PauseAll(ctx, true)
	if err != nil || !sc.Paused || !sched.Paused() || !e.settings.Get().Scheduler.Paused {
		t.Fatalf("pause all: %+v, %v", sc, err)
	}
	next := stale.Settings
	next.UI.Theme = "dark"
	if _, err := e.svc.Settings.SaveChanges(ctx, stale.Settings, next); err != nil {
		t.Fatal(err)
	}
	if s := e.settings.Get(); !s.Scheduler.Paused || s.UI.Theme != "dark" {
		t.Errorf("a stale save: paused %v, theme %s", s.Scheduler.Paused, s.UI.Theme)
	}
	src, _ := os.ReadFile(e.paths.Settings)
	if !strings.Contains(string(src), "paused: true") {
		t.Errorf("config.yaml:\n%s", src)
	}
	before := time.Now().Add(-time.Second)
	if sc, err = ps.PauseAll(ctx, false); err != nil || sc.Paused || sched.Paused() {
		t.Fatalf("resume all: %+v, %v", sc, err)
	}
	if s := e.settings.Get(); s.Scheduler.Paused || s.Scheduler.ResumedAt.Before(before) {
		t.Errorf("after the resume: paused %v, resumed %s", s.Scheduler.Paused, s.Scheduler.ResumedAt)
	}
	if src, _ = os.ReadFile(e.paths.Settings); !strings.Contains(string(src), "resumed_at:") {
		t.Errorf("config.yaml has no resume:\n%s", src)
	}
	// Without a scheduler nothing is listed and Pause all is refused.
	if sc, err := e.svc.Pipelines.Schedules(ctx); err != nil || sc.Paused || len(sc.Next)+len(sc.Running) != 0 {
		t.Errorf("no scheduler: %+v, %v", sc, err)
	}
	if _, err := e.svc.Pipelines.PauseAll(ctx, true); err == nil {
		t.Error("Pause all without a scheduler")
	}
}

// values is login.Values in memory.
type values struct {
	mu sync.Mutex
	m  map[string]string
}

func (v *values) Get(n string) (string, bool, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	s, ok := v.m[n]
	return s, ok, nil
}

func (v *values) Set(n, s string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.m[n] = s
	return nil
}

func (v *values) Delete(n string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	delete(v.m, n)
	return nil
}

func fakeStarter(v *values) login.Starter {
	return login.Starter{
		Open: func() (login.Values, func(), error) { return v, func() {}, nil },
		Exe:  func() (string, error) { return `C:\Apps\Jenab\jenab.exe`, nil },
	}
}

// Start at login through the seam: on writes the quoted command, either
// answer ends the ask, and a computer without it says so.
func TestStartAtLogin(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, t.TempDir())
	v := &values{m: map[string]string{}}
	ss := e.svc.Settings
	ss.login = fakeStarter(v)
	if st, err := ss.StartAtLogin(ctx); err != nil || st != (LoginState{Supported: true}) {
		t.Fatalf("at first: %+v, %v", st, err)
	}
	st, err := ss.SetStartAtLogin(ctx, true)
	if err != nil || st != (LoginState{Supported: true, On: true, Asked: true}) {
		t.Fatalf("on: %+v, %v", st, err)
	}
	if got := v.m[login.ValueName]; got != `"C:\Apps\Jenab\jenab.exe" --background` {
		t.Errorf("the Run value %q", got)
	}
	if src, _ := os.ReadFile(e.paths.Settings); !strings.Contains(string(src), "start_at_login_asked: true") {
		t.Errorf("config.yaml:\n%s", src)
	}
	if st, err = ss.SetStartAtLogin(ctx, false); err != nil || st.On || len(v.m) != 0 {
		t.Fatalf("off: %+v, %v, %v", st, err, v.m)
	}

	e2 := newEnv(t, t.TempDir())
	e2.svc.Settings.login = fakeStarter(&values{m: map[string]string{}})
	if st, err := e2.svc.Settings.LoginAskShown(ctx); err != nil || st != (LoginState{Supported: true, Asked: true}) {
		t.Fatalf("shown: %+v, %v", st, err)
	}

	e3 := newEnv(t, t.TempDir()) // no Starter: macOS and Linux for now
	if st, err := e3.svc.Settings.StartAtLogin(ctx); err != nil || st.Supported {
		t.Errorf("unsupported: %+v, %v", st, err)
	}
	_, err = e3.svc.Settings.SetStartAtLogin(ctx, true)
	if ue, ok := errors.AsType[*UIError](err); !ok || ue.Kind != KindInvalid || !errors.Is(err, login.ErrUnsupported) {
		t.Errorf("unsupported on: %v", err)
	}
}

type mother struct {
	mu sync.Mutex
	ns []agent.RunNotice
}

func (m *mother) RunEnded(p id.Project, n agent.RunNotice) {
	m.mu.Lock()
	m.ns = append(m.ns, n)
	m.mu.Unlock()
}

type flags map[string]int

func (f flags) SetFailures(p id.Project, pl string, n int) { f[pl] = n }

// The runner's alerts: a scheduled failure shows a desktop notification
// that opens the pipeline, and a success only when it clears a flag,
// from any trigger; Mother hears of every scheduled end and of a manual
// success that clears a flag; the flags follow every alert, a quiet one
// too.
func TestRunAlerts(t *testing.T) {
	var notes []Notification
	m, fs := &mother{}, flags{}
	ra := &RunAlerts{Notify: func(n Notification) error { notes = append(notes, n); return nil }, Mother: m, Flags: fs}
	at := time.Date(2026, 9, 27, 8, 0, 0, 0, time.UTC)
	base := pipeline.Alert{Project: "p1", ProjectName: "Prices", Run: "r1", Pipeline: "daily", Trigger: pipeline.TriggerSchedule, At: at}
	with := func(f func(*pipeline.Alert)) pipeline.Alert { a := base; f(&a); return a }

	ra.RunAlert(with(func(a *pipeline.Alert) {
		a.State, a.Error, a.Outside, a.Failures = store.RunFailed, "step fetch failed", true, 3
	}))
	if len(notes) != 1 || notes[0].Project != "p1" || notes[0].Pipeline != "daily" || notes[0].Chat != "" ||
		notes[0].Title != "Prices: daily failed" || !strings.Contains(notes[0].Body, "step fetch failed") {
		t.Fatalf("notifications %+v", notes)
	}
	if fs["daily"] != 3 || len(m.ns) != 1 || m.ns[0].Flag != store.FlagAfter || m.ns[0].State != "failed" || !m.ns[0].Outside || m.ns[0].Failures != 3 {
		t.Fatalf("flags %v, notices %+v", fs, m.ns)
	}
	// A scheduled success with no flag before: Mother only.
	ra.RunAlert(with(func(a *pipeline.Alert) { a.State, a.Before = store.RunSuccess, 1 }))
	if len(notes) != 1 || len(m.ns) != 2 || fs["daily"] != 0 {
		t.Fatalf("a plain success: %d notifications, %d notices, flags %v", len(notes), len(m.ns), fs)
	}
	// A quiet failure (the same within the hour): the flags only.
	ra.RunAlert(with(func(a *pipeline.Alert) {
		a.State, a.Error, a.Failures, a.Quiet = store.RunFailed, "step fetch failed", 7, true
	}))
	if len(notes) != 1 || len(m.ns) != 2 || fs["daily"] != 7 {
		t.Fatalf("a quiet failure: %d notifications, %d notices, flags %v", len(notes), len(m.ns), fs)
	}
	// A manual success that ends a flagged streak: Mother and a
	// notification, worded for a run the user started.
	ra.RunAlert(with(func(a *pipeline.Alert) {
		a.Trigger, a.State, a.Before, a.Chat = pipeline.TriggerManual, store.RunSuccess, 4, "c1"
	}))
	if len(notes) != 2 || len(m.ns) != 3 || m.ns[2].Trigger != "manual" || m.ns[2].Chat != "c1" || notes[1].Title != "Prices: daily ran again" ||
		!strings.HasPrefix(notes[1].Body, "The run you started at") {
		t.Fatalf("a manual clear: notifications %+v, notices %+v", notes, m.ns)
	}
	// A manual failure: neither (the user sees it where they ran it).
	ra.RunAlert(with(func(a *pipeline.Alert) { a.Trigger, a.State, a.Failures = pipeline.TriggerManual, store.RunFailed, 1 }))
	if len(notes) != 2 || len(m.ns) != 3 || fs["daily"] != 1 {
		t.Fatalf("a manual failure: %d notifications, %d notices, flags %v", len(notes), len(m.ns), fs)
	}
	// One that ends a short streak: the flags only.
	fs["daily"] = 2
	ra.RunAlert(with(func(a *pipeline.Alert) { a.Trigger, a.State, a.Before = pipeline.TriggerForm, store.RunSuccess, 2 }))
	if len(notes) != 2 || len(m.ns) != 3 || fs["daily"] != 0 {
		t.Fatalf("a form success: %d notifications, %d notices, flags %v", len(notes), len(m.ns), fs)
	}
	// A catch-up success that clears the flag: both, "ran again".
	ra.RunAlert(with(func(a *pipeline.Alert) { a.Trigger, a.State, a.Before = pipeline.TriggerCatchUp, store.RunSuccess, 5 }))
	if len(notes) != 3 || notes[2].Title != "Prices: daily ran again" || !strings.HasPrefix(notes[2].Body, "The catch-up run") || len(m.ns) != 4 {
		t.Fatalf("a catch-up clear: notifications %+v, %d notices", notes, len(m.ns))
	}
	// A notification that doesn't show is logged, nothing else.
	ra.Notify = func(Notification) error { return errors.New("no toast") }
	ra.RunAlert(with(func(a *pipeline.Alert) { a.State, a.Failures = store.RunPartial, 1 }))
	if len(m.ns) != 5 || fs["daily"] != 1 {
		t.Errorf("after a failed notification: %d notices, flags %v", len(m.ns), fs)
	}
}

// The first schedule asks once for Start at login: not when it is on, nor
// after an answer.
func TestLoginAsk(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, t.TempDir())
	v := &values{m: map[string]string{}}
	e.svc.Settings.login = fakeStarter(v)
	ra := &RunAlerts{Settings: e.settings, Login: fakeStarter(v), Events: &Publisher{emit: e.sink.emit}}
	asks := func() int {
		return len(slices.DeleteFunc(e.sink.names(), func(n string) bool { return n != EventLoginAsk }))
	}
	ra.Scheduled("p1", "daily")
	if asks() != 1 {
		t.Fatalf("events %v", e.sink.names())
	}
	if _, err := e.svc.Settings.SetStartAtLogin(ctx, true); err != nil {
		t.Fatal(err)
	}
	ra.Scheduled("p1", "other")
	// On, then off: answered, so it isn't asked again.
	if _, err := e.svc.Settings.SetStartAtLogin(ctx, false); err != nil {
		t.Fatal(err)
	}
	ra.Scheduled("p1", "third")
	if asks() != 1 {
		t.Errorf("asked again: %v", e.sink.names())
	}
	// No Starter asks nothing.
	(&RunAlerts{Settings: e.settings, Events: ra.Events}).Scheduled("p1", "x")
	if asks() != 1 {
		t.Errorf("asked without a Starter: %v", e.sink.names())
	}
}
