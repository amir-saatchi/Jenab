package app

import (
	"context"
	"errors"
	"log/slog"

	"github.com/amir-saatchi/jenab/internal/agent"
	"github.com/amir-saatchi/jenab/internal/config"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/login"
	"github.com/amir-saatchi/jenab/internal/pipeline"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/store"
)

// The pipelines' app-wide side (SPEC 6.2, 5.12, P4-11): the rail's
// schedules with Pause all, the runs in progress for the bottom bar, the
// pipelines' flags, the alerts of scheduled runs, and Start at login.

// EventLoginAsk asks the user once whether the app starts at login: sent
// when a save gives a pipeline its first schedule while start at login is
// off and wasn't asked yet (LoginAsk).
const EventLoginAsk = "app:login_ask"

// LoginAsk is EventLoginAsk's data: the pipeline whose schedule asked.
type LoginAsk struct {
	Project  id.Project `json:"project"`
	Pipeline string     `json:"pipeline"`
}

// UpcomingMax is how many next runs the rail's schedules list shows.
const UpcomingMax = 20

// Schedules is the rail's schedules item and the bottom bar's runs.
type Schedules struct {
	// Paused is Pause all.
	Paused bool `json:"paused"`
	// Next is the next scheduled runs across projects, soonest first, at
	// most UpcomingMax; Pause all keeps them, the times after a resume.
	Next []pipeline.Upcoming `json:"next"`
	// Running is the runs queued or running in every project, the
	// oldest first.
	Running []pipeline.Status `json:"running"`
	// Flagged is every flagged pipeline with a schedule, without a cap,
	// those whose schedule the user paused included.
	Flagged []pipeline.Upcoming `json:"flagged"`
}

// PipelineService is what the UI asks of the pipelines across projects.
// Without a runner or a scheduler (tests, a start that failed to make
// them) it lists nothing and refuses Pause all.
type PipelineService struct {
	base
	runs     *pipeline.Runner
	sched    *pipeline.Scheduler
	settings *Settings
	projects *project.Manager
}

// errNoScheduler refuses Pause all without a scheduler.
var errNoScheduler = errors.New("app: the scheduler didn't start")

// Schedules reads the rail's and the bottom bar's lists; the bottom bar
// reads it about every 2 s while the window shows, so it reads only what
// the runner and the scheduler hold, no project.
func (s *PipelineService) Schedules(ctx context.Context) (sc Schedules, err error) {
	defer s.guard("pipelines.schedules", &err)
	if s.sched != nil {
		sc.Paused = s.sched.Paused()
		sc.Next = s.sched.Upcoming(UpcomingMax)
		sc.Flagged = s.sched.Flagged()
	}
	if s.runs != nil {
		sc.Running = s.runs.Active()
	}
	return sc, nil
}

// PauseAll is Pause all (on) and Resume all in the rail: no scheduled or
// catch-up run starts while it is on; manual and form runs still do. It is
// kept in config.yaml (scheduler.paused) with the resume's time, so a
// restart keeps it and doesn't catch up the pause.
func (s *PipelineService) PauseAll(ctx context.Context, on bool) (sc Schedules, err error) {
	defer s.guard("pipelines.pause_all", &err)
	if s.sched == nil || s.settings == nil {
		return Schedules{}, errNoScheduler
	}
	// The scheduler follows the settings (NewServices), so another save that
	// applies its own at the same moment never resumes what this paused. A
	// pause applies also when it can't be saved, and err says so.
	if s.sched.Paused() != on || s.settings.Get().Scheduler.PausedUnread {
		_, _, err = s.settings.update(func(c *config.Settings) error {
			c.Scheduler.Paused = on
			return nil
		}, []string{"scheduler", "paused"})
	}
	sc, serr := s.Schedules(ctx)
	return sc, errors.Join(err, serr)
}

// Flags returns how many times in a row each of the project's pipelines
// failed on its schedule, for the Pipelines tab (P4-12); a pipeline is
// flagged at store.FlagAfter. Pipelines with no failure aren't in it.
func (s *PipelineService) Flags(ctx context.Context, p id.Project) (fs map[string]int, err error) {
	defer s.guard("pipelines.flags", &err)
	err = open(ctx, s.projects, p, func(proj *project.Project) error {
		fs, err = proj.DB.FailureStreaks(ctx)
		return err
	})
	return fs, err
}

// LoginState is Start at login in Settings → General.
type LoginState struct {
	// Supported is false where the app can't start at login yet (macOS
	// and Linux wait for TASK-060); the toggle doesn't show.
	Supported bool `json:"supported"`
	On        bool `json:"on"`
	// Asked is true once the ask that comes with the first schedule was
	// shown, or the user set it (ui.start_at_login_asked): it isn't shown again.
	Asked bool `json:"asked"`
}

// StartAtLogin reads Start at login.
func (s *SettingsService) StartAtLogin(ctx context.Context) (st LoginState, err error) {
	defer s.guard("settings.start_at_login", &err)
	return s.loginState()
}

func (s *SettingsService) loginState() (LoginState, error) {
	st := LoginState{Supported: s.login.Supported(), Asked: s.settings.Get().UI.StartAtLoginAsked}
	if !st.Supported {
		return st, nil
	}
	var err error
	st.On, err = s.login.Enabled()
	return st, err
}

// SetStartAtLogin turns Start at login on or off: on starts this copy of
// the app with the window hidden when the user signs in to Windows, so
// schedules run. The ask doesn't come again after it.
func (s *SettingsService) SetStartAtLogin(ctx context.Context, on bool) (st LoginState, err error) {
	defer s.guard("settings.set_start_at_login", &err)
	if err := s.login.Set(on); err != nil {
		if errors.Is(err, login.ErrUnsupported) {
			return LoginState{}, &UIError{Kind: KindInvalid, Message: "This computer can't start Jenab at login yet.", Cause: err}
		}
		return LoginState{}, err
	}
	if err := s.loginAsked(); err != nil {
		return LoginState{}, err
	}
	return s.loginState()
}

// LoginAskShown records that the ask was shown, whatever the user does
// with it: it isn't shown again; Settings → General keeps the toggle.
func (s *SettingsService) LoginAskShown(ctx context.Context) (st LoginState, err error) {
	defer s.guard("settings.login_ask_shown", &err)
	if err := s.loginAsked(); err != nil {
		return LoginState{}, err
	}
	return s.loginState()
}

func (s *SettingsService) loginAsked() error {
	if s.settings.Get().UI.StartAtLoginAsked {
		return nil
	}
	_, _, err := s.settings.update(func(c *config.Settings) error {
		c.UI.StartAtLoginAsked = true
		return nil
	}, []string{"ui", "start_at_login_asked"})
	return err
}

// RunAlerts takes the runner's alerts of scheduled runs (pipeline.Alerts)
// to the user: a failure, and a success that clears a flag, show a desktop
// notification; Mother gets a notice (8.6); the scheduler's flags follow.
// It also asks once for Start at login when a save gives a pipeline its
// first schedule (Scheduled).
type RunAlerts struct {
	// Notify shows a desktop notification; nil shows none.
	Notify func(Notification) error
	// Mother gets the notices; nil gives none.
	Mother interface {
		RunEnded(p id.Project, n agent.RunNotice)
	}
	// Flags is the scheduler's copy of the flags, for the rail; nil keeps
	// none.
	Flags interface {
		SetFailures(p id.Project, pipeline string, n int)
	}
	// Settings and Login decide the ask; Events sends it. Any nil asks
	// nothing.
	Settings *Settings
	Login    login.Starter
	Events   *Publisher
	Log      *slog.Logger
}

// RunAlert is pipeline.Alerts.
func (r *RunAlerts) RunAlert(a pipeline.Alert) {
	log := r.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	if r.Flags != nil {
		r.Flags.SetFailures(a.Project, a.Pipeline, a.Failures)
	}
	if a.Quiet {
		return // the same failure within the hour: the count only
	}
	scheduled := a.Trigger == pipeline.TriggerSchedule || a.Trigger == pipeline.TriggerCatchUp
	if r.Mother != nil && (scheduled || a.Cleared()) {
		r.Mother.RunEnded(a.Project, agent.RunNotice{Pipeline: a.Pipeline, Run: a.Run, Trigger: string(a.Trigger),
			State: string(a.State), At: a.At, Error: a.Error, Outside: a.Outside, Failures: a.Failures, Before: a.Before, Flag: store.FlagAfter,
			Repeats: a.Repeats, Since: a.Since, Chat: a.Chat})
	}
	// A failure the user ran by hand shows where they ran it; a success
	// is shown only when it clears a flag, from any trigger (SPEC 6.2:
	// the flag was told on the desktop, so its end is too).
	if r.Notify == nil || !(scheduled && a.Failed() || a.Cleared()) {
		return
	}
	n := Notification{Project: a.Project, Pipeline: a.Pipeline, Title: a.Title(), Body: a.Message()}
	if a.ProjectName != "" {
		n.Title = a.ProjectName + ": " + n.Title
	}
	if err := r.Notify(n); err != nil {
		log.Warn("app: the run's desktop notification didn't show", "project", a.Project, "pipeline", a.Pipeline,
			"run", a.Run, "err", err)
	}
}

// Scheduled is pipeline.SchedulerDeps.Scheduled: the first schedule asks
// once whether the app starts at login, when it doesn't already.
func (r *RunAlerts) Scheduled(p id.Project, pl string) {
	if r.Settings == nil || r.Events == nil || !r.Login.Supported() || r.Settings.Get().UI.StartAtLoginAsked {
		return
	}
	if on, err := r.Login.Enabled(); err != nil || on {
		return
	}
	r.Events.emit(EventLoginAsk, LoginAsk{Project: p, Pipeline: pl})
}
