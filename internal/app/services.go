package app

import (
	"context"
	"log/slog"
	"time"

	"github.com/amir-saatchi/jenab/internal/agent"
	"github.com/amir-saatchi/jenab/internal/config"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/login"
	"github.com/amir-saatchi/jenab/internal/pipeline"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/provider"
	"github.com/amir-saatchi/jenab/internal/secret"
	"github.com/amir-saatchi/jenab/internal/store"
	"github.com/amir-saatchi/jenab/internal/viewwrite"
	"github.com/amir-saatchi/jenab/internal/web"
)

// Services are what the bound services work with.
type Services struct {
	Orchestrator *agent.Orchestrator
	Projects     *project.Manager
	Registry     *store.Registry
	Models       *provider.Registry
	Secrets      *secret.Store // removes secrets from error details; nil removes nothing
	Settings     *Settings
	Started      Started       // what this start used, for settings that wait for the next one
	Traces       *agent.Traces // the turns recorded for the inspector; nil with the developer tools off
	Logs         string        // the log folder, for the developer tools
	Log          *slog.Logger
	// What the UI layer gives; nil sends and opens nothing, as in tests.
	Events   *Publisher               // project:export, from ProjectService.Export
	Notify   func(Notification) error // shows a desktop notification
	OpenFile func(path string) error  // opens a file with the system's app
	// Pipelines starts the runs of forms and actions; nil until Phase 4
	// brings pipelines, so they say "Pipelines can't run yet.".
	Pipelines viewwrite.Pipelines
	// Runs and Scheduler are the pipeline runner and the scheduler, for
	// the rail's schedules and the bottom bar (P4-11); nil lists nothing.
	Runs      *pipeline.Runner
	Scheduler *pipeline.Scheduler
	// Login is Start at login (login.Windows); empty where unsupported.
	Login login.Starter
	// Web is the web client Settings → Search tests a provider with;
	// nil can't test.
	Web *web.Client
}

// Bound are the services the UI calls (Q31): one thin service per
// area. Every method takes ctx first, returns typed structs, and ends with
// guard, so its errors are *UIError values logged once. Later tickets add
// the methods their screens need.
type Bound struct {
	Project  *ProjectService
	Chat     *ChatService
	Settings *SettingsService
	Bucket   *BucketService
	Config   *ConfigService // views and pages
	Views    *ViewService   // runs views and pages
	Forms    *FormService   // form submits, uploads and row actions
	Links    *LinkService   // saved links
	// Pipelines is the schedules, the runs in progress and the flags
	// across projects (P4-11).
	Pipelines *PipelineService
	System    *SystemService
	Dev       *DevService // bound only with the developer tools on
	// MCP runs the tools other apps call over MCP (SPEC 8.12); the
	// channel calls it, not the UI.
	MCP *MCPService
}

// NewServices builds the services. They work without a UI, so tests
// drive them directly as cmd/desktop does.
func NewServices(s Services) Bound {
	if s.Log == nil {
		s.Log = slog.New(slog.DiscardHandler)
	}
	b := base{log: s.Log, redact: func(t string) string { return t }}
	if s.Secrets != nil {
		b.redact = s.Secrets.Redact
	}
	emit := func(string, any) {}
	if s.Events != nil {
		emit = s.Events.emit
	}
	views := &ViewService{base: b, projects: s.Projects, now: time.Now}
	waits := &mcpWaits{emit: emit}
	if s.Settings != nil {
		// The cards of writes from other apps follow the permission for
		// changes (mcp_ask) as it changes; none is answered by it.
		s.Settings.OnChange(func(c config.Settings) { waits.setMode(c.MCPAsk) })
		if s.Scheduler != nil {
			// Pause all (PauseAll), also written in config.yaml by hand.
			s.Settings.OnChange(func(c config.Settings) { s.Scheduler.SetPaused(c.Scheduler.Paused) })
		}
	}
	return Bound{
		Project: &ProjectService{base: b, projects: s.Projects, emit: emit},
		Chat:    &ChatService{base: b, orch: s.Orchestrator, projects: s.Projects, secrets: s.Secrets, settings: s.Settings, registry: s.Registry},
		Settings: &SettingsService{base: b, settings: s.Settings, models: s.Models, secrets: s.Secrets, registry: s.Registry, web: s.Web,
			started: s.Started, login: s.Login, ollamaUp: ollamaRunning, now: time.Now},
		Bucket: &BucketService{base: b, projects: s.Projects, openFile: s.OpenFile},
		Config: &ConfigService{base: b, projects: s.Projects},
		Views:  views,
		Forms:  &FormService{base: b, projects: s.Projects, now: time.Now, pipelines: s.Pipelines},
		Links:  &LinkService{base: b, projects: s.Projects},
		Pipelines: &PipelineService{base: b, runs: s.Runs, sched: s.Scheduler, settings: s.Settings,
			projects: s.Projects},
		System: &SystemService{base: b, notify: s.Notify},
		Dev:    &DevService{base: b, projects: s.Projects, models: s.Models, traces: s.Traces, logs: s.Logs, now: time.Now},
		MCP: &MCPService{base: b, projects: s.Projects, views: views, settings: s.Settings, log: s.Log,
			waits: waits, emit: emit},
	}
}

// CleanOpened removes the copies of bucket files opened more than a day
// ago (BucketService.OpenFile). The app runs it once at the start, in a
// goroutine of its own.
func (b Bound) CleanOpened() { b.Bucket.cleanOpened() }

// base is what every service shares.
type base struct {
	log    *slog.Logger
	redact func(string) string
}

// open leases a project for one call.
func open(ctx context.Context, pm *project.Manager, p id.Project, fn func(*project.Project) error) error {
	proj, err := pm.Open(ctx, p)
	if err != nil {
		return err
	}
	defer proj.Release()
	return fn(proj)
}
