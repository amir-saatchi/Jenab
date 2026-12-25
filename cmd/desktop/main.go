// Command desktop is the Jenab app on MyGo, with a native UI and no web
// view (SPIKE-048, TASK-061). It builds the services (internal/app); the
// screens are the stores (internal/native/state) shown with the kit
// (internal/native/kit): the frame (internal/native/shell), the chat
// (internal/native/chat) and the developer tools (internal/native/dev).
package main

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"

	"github.com/amir-saatchi/jenab/internal/agent"
	"github.com/amir-saatchi/jenab/internal/app"
	"github.com/amir-saatchi/jenab/internal/appinfo"
	"github.com/amir-saatchi/jenab/internal/config"
	"github.com/amir-saatchi/jenab/internal/crash"
	"github.com/amir-saatchi/jenab/internal/desktop"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/lifecycle"
	"github.com/amir-saatchi/jenab/internal/limit"
	"github.com/amir-saatchi/jenab/internal/logfile"
	"github.com/amir-saatchi/jenab/internal/login"
	"github.com/amir-saatchi/jenab/internal/mcpserver"
	"github.com/amir-saatchi/jenab/internal/native/chat"
	devtools "github.com/amir-saatchi/jenab/internal/native/dev"
	"github.com/amir-saatchi/jenab/internal/native/kit"
	settingsui "github.com/amir-saatchi/jenab/internal/native/settings"
	"github.com/amir-saatchi/jenab/internal/native/shell"
	"github.com/amir-saatchi/jenab/internal/native/state"
	"github.com/amir-saatchi/jenab/internal/pageworker"
	"github.com/amir-saatchi/jenab/internal/pipeline"
	"github.com/amir-saatchi/jenab/internal/pipeline/llmstep"
	"github.com/amir-saatchi/jenab/internal/pipeline/netstep"
	"github.com/amir-saatchi/jenab/internal/power"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/provider"
	"github.com/amir-saatchi/jenab/internal/provider/backends"
	"github.com/amir-saatchi/jenab/internal/secret"
	"github.com/amir-saatchi/jenab/internal/skill"
	"github.com/amir-saatchi/jenab/internal/sqlworker"
	"github.com/amir-saatchi/jenab/internal/store"
	"github.com/amir-saatchi/jenab/internal/tool"
	"github.com/amir-saatchi/jenab/internal/update"
	"github.com/amir-saatchi/jenab/internal/version"
	"github.com/amir-saatchi/jenab/internal/view"
	"github.com/amir-saatchi/jenab/internal/web"
)

func main() {
	// A query worker (SPEC 2.2) and a page worker (3.7) are this executable
	// started again; they must not take a lock or open a window.
	sqlworker.IfWorker()
	pageworker.IfWorker()
	// `Jenab.exe mcp` is the MCP server other apps start (SPEC 8.12), a
	// bridge to the running app; like a worker, it must not take the lock,
	// pass its command line on or open a window.
	if len(os.Args) > 1 && os.Args[1] == "mcp" {
		os.Exit(mcpserver.BridgeMain())
	}
	mygo.App.SetName(appinfo.Name)
	// A second launch passes its command line to the running app, which
	// shows its window, and ends here.
	if !mygo.App.RequestSingleInstanceLock() {
		return
	}
	if err := run(); err != nil {
		if errors.Is(err, lifecycle.ErrRunning) {
			lifecycle.Fatal(err.Error() + ".")
		} else {
			lifecycle.Fatal(fmt.Sprintf("%s couldn't start: %v", appinfo.Name, err))
		}
		os.Exit(1)
	}
}

// run builds everything in order and blocks until the app quits.
func run() (err error) {
	paths, err := config.DefaultPaths(appinfo.Name)
	if err != nil {
		return err
	}
	// One copy runs at a time. The copy an update restarts waits for the
	// old one to let go of the lock.
	lockStart := time.Now()
	lock, err := lockApp(paths.Root, os.Args[1:])
	if err != nil {
		return err
	}
	lockWaited := time.Since(lockStart)
	defer lock.Close()
	// Started at login, the window stays hidden (P4-11).
	background := login.Background(os.Args[1:])
	// A crash, a panic nothing recovers on any goroutine or a fatal
	// error, writes its stacks to a file in the logs folder; the next
	// start shows it (TASK-067). Without it a crash of the windowed app
	// left no trace: it has no console. stopCrash runs at the end of a
	// normal quit, not in a defer: a panic runs the defers before the
	// runtime writes it, so a deferred stop would turn the output off
	// first. A start that fails leaves an empty file, which the next start
	// removes.
	crashFile, stopCrash, crashErr := crash.Start(paths.Logs)
	if crashErr != nil {
		stopCrash = func() {}
	}
	// MyGo's App.Run sends the crash output to its own crash.log, which
	// keeps the keys in it, until WhenReady takes it back (crash.Resume,
	// TASK-084). That file is in this logs folder, where the next start
	// makes a crash log of it without the secrets, not in MyGo's.
	mygo.App.SetPath(mygo.PathLogs, paths.Logs)
	// The MCP settings of TASK-085 and TASK-086 become mcp (TASK-087).
	migrated, migrateErr := config.MigrateSettings(paths.Settings)
	settings, problems := config.LoadSettingsOrDefaults(paths.Settings)
	defaultData := paths.DataFolder
	paths = paths.WithDataFolder(settings.DataFolder)
	log, logClose, err := logfile.Open(paths.Logs, settings.DevTools)
	if err != nil {
		return err
	}
	closeLog := sync.OnceValue(logClose)
	defer closeLog()
	v := version.Get()
	log.Info("app: start", "ui", "native", "version", v.Version, "commit", v.Commit, "modified", v.Modified, "go", v.Go, "os", v.OS, "background", background)
	defer func() {
		if err != nil {
			log.Error("app: start", "err", err)
		}
	}()
	if lockWaited > 200*time.Millisecond {
		log.Info("app: waited for a copy that was quitting", "for", lockWaited.Round(time.Millisecond))
	}
	for _, p := range problems {
		log.Warn("setting ignored", "problem", p.String())
	}
	switch {
	case migrateErr != nil:
		log.Warn("app: the old MCP settings couldn't be rewritten; they are still read", "err", migrateErr)
	case migrated:
		log.Info("app: the MCP settings were rewritten as mcp", "mcp", settings.MCP)
	}
	// After an update the Apps entry still had the version installed.
	if wrote, err := refreshAppsEntry(v.Version); err != nil {
		log.Warn("app: apps entry", "err", err)
	} else if wrote {
		log.Info("app: apps entry", "version", v.Version)
	}
	if err := kit.RegisterFonts(); err != nil {
		return err
	}
	kit.SetThemeSource(settings.UI.Theme)
	ctx, cancel := context.WithCancel(context.Background()) // the app context (Q20)
	defer cancel()

	live := app.NewSettings(paths.Settings, settings, problems)
	secrets := secret.New(newKeyring())
	if crashErr != nil {
		log.Warn("app: crashes will not be kept", "err", crashErr)
	}
	// The crash output of earlier runs becomes crash logs, without the
	// secrets.
	crashes, err := crash.Collect(paths.Logs, crashFile, crashRedactor(live.Get(), secrets))
	if err != nil {
		log.Warn("app: crash logs", "err", err)
	}
	for _, c := range crashes.Logs {
		log.Warn("app: an earlier run crashed", "log", filepath.Base(c))
	}
	for _, c := range crashes.Lost {
		log.Warn("app: an earlier run crashed; its crash log couldn't be kept, and its output was deleted", "file", c)
	}
	registry, err := store.OpenRegistry(ctx, paths.Registry)
	if err != nil {
		return err
	}
	closeRegistry := sync.OnceValue(registry.Close)
	defer closeRegistry()
	moved, err := project.MoveProjects(ctx, paths, registry, log)
	if err != nil {
		log.Error("project: moving the projects to the new data folder failed", "err", err)
	}
	calls := limit.NewGate(settings.LLM.MaxParallelCalls)
	models := provider.NewRegistry(provider.Deps{Settings: settings.LLM, Secrets: secrets, Gate: calls, Backends: backends.All(), Log: log})
	live.OnChange(func(s config.Settings) {
		calls.SetSize(s.LLM.MaxParallelCalls)
		models.Apply(s.LLM)
	})

	// The Publisher sends the events to the stores, on the UI thread. The
	// mailbox keeps those sent before the window exists. Window.Update
	// returns without waiting, so the services never wait on the UI.
	var mailbox state.Mailbox
	var stores *state.Stores // set before the mailbox is attached
	pub := app.NewPublisher(func(name string, data any) {
		mailbox.Post(func() { stores.Apply(name, data) })
	})

	// The scheduler hears of pipeline saves, deletes and pauses through the
	// projects' events (P4-10); it is set once the runner exists.
	projectEvents := &pipeline.SchedulerEvents{Publisher: pub}
	tools := tool.NewRegistry()
	var orch *agent.Orchestrator // set below, before anything opens a project
	projects := project.NewManager(project.Deps{Paths: paths, Registry: registry, Log: log, Events: projectEvents,
		// Finish notices of runs that ended while the project was closed
		// (SPEC 8.3, P4-09).
		Opened:    func(p id.Project) { orch.TasksAtOpen(p) },
		OldTables: agent.OldTables(tools),
		Level: func() project.Level {
			l, err := project.ParseLevel(live.Get().Approvals.DefaultLevel)
			if err != nil {
				return project.Standard
			}
			return l
		},
		RunKeep: func() (time.Duration, time.Duration) {
			sc := live.Get().Scheduler
			return time.Duration(sc.RunPreviewDays) * 24 * time.Hour, time.Duration(sc.RunKeepDays) * 24 * time.Hour
		}})
	// Pipeline runs (SPEC 6.2, P4-03): max_parallel_runs applies at once.
	// The steps' runtimes come with P4-04 to P4-08.
	// TODO(P4-07): set Deps.Redactor to the project's connection secrets,
	// read at each use (6.7); until then nothing is redacted.
	var win *mygo.Window // set in WhenReady
	appNotify = notifier(func() *mygo.Window { return win }, pub)
	// Notifications from pipelines (P4-11) may come before the window is
	// ready, from a catch-up run: they wait for it, off the runner's
	// goroutines.
	ready := make(chan struct{})
	notifyLater := func(n app.Notification) error {
		go func() {
			select {
			case <-ready:
			case <-ctx.Done():
				return
			}
			if err := appNotify(n); err != nil {
				log.Warn("app: a desktop notification didn't show", "project", n.Project, "pipeline", n.Pipeline, "err", err)
				return
			}
			log.Info("app: desktop notification shown", "project", n.Project, "pipeline", n.Pipeline)
		}()
		return nil
	}
	// The data steps (P4-04); an app.notify entry shows on the desktop too.
	if err := pipeline.RegisterDataSteps(view.Steps, pipeline.DataSteps{Notify: func(p *project.Project, n store.Notification) {
		_ = notifyLater(app.Notification{Project: p.ID, Title: p.Name + ": " + n.Title, Body: n.Message})
	}}); err != nil {
		return err
	}
	// The alerts of scheduled runs (SPEC 6.2, 8.6, P4-11): a desktop
	// notification, Mother's notice and the rail's flags. Its Mother and
	// Flags are set below, before the scheduler starts.
	loginStarter := newLoginStarter()
	alerts := &app.RunAlerts{Notify: notifyLater, Settings: live, Login: loginStarter, Events: pub, Log: log}
	runs := pipeline.New(pipeline.Deps{Context: ctx, Projects: projects, MaxParallel: settings.Scheduler.MaxParallelRuns,
		Alerts: alerts, Log: log,
		Ended: func(p id.Project, rid id.Run) { orch.TaskEnded(p, tool.RunTask(rid)) }})
	// LLM steps (SPEC 6.5, P4-08): their model aliases are checked at
	// save and at a run's start, against llm.models as it is then.
	view.SetModels(llmstep.Aliases{Get: func() map[string]string { return live.Get().LLM.Models }, Resolve: models.Resolve})
	if err := llmstep.Register(view.Steps, models); err != nil {
		return err
	}
	// One web client for fetch_page, web_search, read_feed, the network
	// steps and Settings → Search's test. web_search's form and the check
	// of web.search's source follow the search provider set up now (SPEC
	// 6.5).
	webClient := web.NewClient(web.Options{})
	search := app.SearchFor(live.Get, secrets)
	view.SetSearchProvider(func() bool { return search.Kind() != "" })
	// The network steps (SPEC 6.5, 6.7, P4-06).
	if err := netstep.Register(view.Steps, netstep.Deps{Web: webClient, Search: search,
		Allows: func(mime string) bool { return live.Get().Downloads.Allows(mime) }}); err != nil {
		return err
	}
	live.OnChange(func(s config.Settings) { runs.SetMaxParallel(s.Scheduler.MaxParallelRuns) })
	// Scheduled pipelines (SPEC 6.2, P4-10): registered from every
	// project's _jenab_pipelines without opening them, checked every minute
	// and on every wake.
	// Pause all is kept in config.yaml (scheduler.paused, P4-11).
	sched := pipeline.NewScheduler(pipeline.SchedulerDeps{Context: ctx, Runs: runs, Projects: projects, Power: power.Watch,
		Paused: settings.Scheduler.Paused, Resumed: settings.Scheduler.ResumedAt, Scheduled: alerts.Scheduled, Log: log})
	projectEvents.Set(sched)
	alerts.Flags = sched
	tools.Add(tool.Builtin(tool.Deps{Web: webClient, Search: search, Runs: runs})...)
	tools.Add(agent.Tools()...)
	var chatReset func(id.Project, id.Chat)
	if runtime.GOOS == "windows" { // desktop control is Windows-only in v1 (SPEC 8.10)
		prog, _ := desktop.ProgramPath()
		dm := desktop.NewManager(desktop.Deps{
			Runner: &desktop.CLI{Path: prog, Home: filepath.Join(paths.Root, "agent-desktop")},
			On:     func() bool { return live.Get().DesktopControl },
			Self:   os.Getpid(), Class: desktop.WindowClass, Log: log, Store: registry,
		})
		tools.Add(dm.Tools()...)
		chatReset = dm.EndChat
	}
	skills, err := skill.Builtin()
	if err != nil {
		return err
	}
	var traces *agent.Traces
	if settings.DevTools {
		traces = agent.NewTraces()
	}
	orch = agent.New(agent.Deps{Context: ctx, Projects: projects, Models: models, Tools: tools,
		Settings: live.Get, Events: pub, Skills: skills, Traces: traces, Log: log, ChatReset: chatReset,
		// The chats' background tasks are pipeline runs (SPEC 8.3, P4-09).
		TaskEnd: func(ctx context.Context, p *project.Project, task string) (*tool.TaskEnd, error) {
			return tool.RunEnd(ctx, runs, p.ID, task)
		},
		StopTask: func(p id.Project, task string) {
			if rid, ok := tool.TaskRun(task); ok {
				runs.Stop(p, rid)
			}
		},
		Timing: sched.Timing,
		Card: func(ctx context.Context, p *project.Project) (string, error) {
			return tool.ProjectCard(ctx, p, time.Now())
		}})
	alerts.Mother = orch
	go func() {
		if err := sched.Start(); err != nil && ctx.Err() == nil {
			log.Error("pipeline: the scheduler didn't start", "err", err)
		}
	}()

	b := app.NewServices(app.Services{Orchestrator: orch, Projects: projects, Registry: registry, Models: models,
		Secrets: secrets, Settings: live, Traces: traces, Logs: paths.Logs, Log: log,
		Events: pub, Notify: appNotify, OpenFile: mygo.Shell.OpenPath, Pipelines: app.FormPipelines{Runner: runs},
		Runs: runs, Scheduler: sched, Login: loginStarter, Web: webClient,
		Started: app.Started{DataFolder: paths.DataFolder, DefaultDataFolder: defaultData, DevTools: settings.DevTools, Moved: moved,
			MCPCommand: mcpCommand(), MCPShell: mcpShell(runtime.GOOS)}})
	go b.CleanOpened()
	// Other apps read the projects over MCP while the setting is on (SPEC
	// 8.12); the setting applies at once.
	mcpHost := mcpserver.NewHost(paths.Root, b.MCP.Call, log)
	b.Settings.SetMCPStatus(mcpHost.Err)
	mcpHost.Set(settings.MCPOn())
	live.OnChange(func(s config.Settings) { mcpHost.Set(s.MCPOn()) })

	stores = state.NewStores(state.API{Projects: b.Project, Chats: b.Chat, Settings: b.Settings, System: b.System,
		Bucket: app.NativeBucket{BucketService: b.Bucket}, Status: barStatus{b.System, b.Settings}, Links: b.Links,
		Views: b.Views, Configs: b.Config, Forms: b.Forms, MCP: b.MCP, Pipelines: b.Pipelines}, mailbox.Post)
	defer stores.Close()
	if t, ok := crashNotice(crashes, mygo.Shell.OpenPath); ok {
		mailbox.Post(func() { stores.Toasts = append(stores.Toasts, t) })
	}
	// The window's buttons follow the app's theme, over the app's own
	// title bar (TASK-063).
	stores.Settings.OnTheme = func(s string) {
		kit.SetThemeSource(s)
		if win != nil {
			win.SetWindowButtonsTheme(kit.ThemeSourceOf(s))
		}
	}
	// Updates (SPEC 2.8, TASK-059): checked at start, then every 6 hours.
	// The automatic restart waits until no work goes on: every turn, with
	// its subagents, every memory refresh and call (the orchestrator), and
	// every project's leased work (TASK-067).
	appBusy = func() bool { return orch.Busy() || projects.Busy() }
	updates := update.New(update.Deps{
		Updater: mygoUpdater{}, Current: v.Version, Log: log, Relaunch: relaunch,
		Settings: func() config.UpdateSettings { return live.Get().Updates },
		CanRestart: func() bool {
			return !appBusy() && onUI(mailbox.Post, func() bool { return !stores.WindowActive() })
		},
		OnStatus: func(st update.Status) { mailbox.Post(func() { stores.UpdateStatus(st) }) },
	})
	stores.Updates.API = updates
	updateService = updates
	go updates.Run(ctx)
	stores.Actions.Upload = uploader(app.UploadHandler(projects))
	stores.Actions.PickFiles = func() []string {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Title: "Attach files", Multiple: true, Parent: win})
		if err != nil {
			log.Warn("attach: the file dialog failed", "err", err)
		}
		return paths
	}
	// The exports ask where to save off the UI thread (TASK-057).
	stores.Exports.Save = func(r state.SaveRequest) (string, error) {
		opts := mygo.SaveDialogOptions{Parent: win, Title: r.Title, DefaultPath: r.Name, CreateDirectories: true}
		if r.Ext != "" {
			opts.Filters = []mygo.FileFilter{{Name: r.FilterName, Extensions: []string{r.Ext}}}
		}
		return mygo.Dialog.Save(opts)
	}
	stores.Pages.PickFolder = func(title, start string) string {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Title: title, DefaultPath: start, Directory: true, Parent: win})
		if err != nil {
			log.Warn("data folder: the folder dialog failed", "err", err)
		}
		if len(paths) == 0 {
			return ""
		}
		return paths[0]
	}
	sh := shell.New(stores, chat.New(stores), mailbox.Post)
	sh.Settings = settingsui.New(stores, mailbox.Post)
	sh.Projects.ProjectMemory = settingsui.ProjectMemory(stores)
	sh.Dev = devtools.New(stores, state.NewDev(b.Dev, mailbox.Post))

	var quitting atomic.Bool
	// A second launch shows the window, except one started at login
	// while this copy runs already.
	mygo.App.OnSecondInstance(func(args []string, _ string) {
		if !login.Background(args) {
			show(win)
		}
	})
	// Closing the window hides it; the app keeps running for the chats
	// still working, and a second launch or a notification shows it again.
	mygo.App.OnWindowAllClosed(func() {})
	mygo.App.OnBeforeQuit(func(*mygo.QuitEvent) {
		quitting.Store(true)
		if win != nil {
			win.Hide() // so a slow shutdown shows no frozen window
		}
	})
	content := sh.View
	if benchContent != nil {
		content = benchContent(stores, content)
	}
	mygo.App.WhenReady(func() {
		// First, the crash output back from MyGo's crash.log.
		if crashErr == nil {
			if err := crash.Resume(crashFile); err != nil {
				log.Warn("app: crashes go to crash.log until the next start", "err", err)
			}
		}
		win = mygo.NewWindow(mygo.WindowOptions{
			// Started at login (login.Flag), the app runs its schedules with
			// the window hidden; the tray, a notification or a second
			// launch shows it.
			Hidden: background,
			Title:  appinfo.Name, Width: 1280, Height: 800,
			MinWidth: 640, MinHeight: 480, // SPEC 5.12
			StateKey: "main",
			// The app's top row is the title bar, under Windows' own
			// buttons (TASK-063). macOS and Linux keep the system's until
			// TASK-060.
			TitleBarStyle: titleBarStyle(),
			Content:       kit.View(content),
		})
		win.SetWindowButtonsTheme(kit.ThemeSourceOf(live.Get().UI.Theme))
		win.OnClose(func(e *mygo.CloseEvent) {
			if !quitting.Load() {
				e.PreventDefault()
				win.Hide()
				// The layouts save now, not after their wait (P3-10).
				mailbox.Post(stores.FlushLayouts)
			}
		})
		stores.WindowActive = func() bool { return win.IsVisible() && !win.IsMinimized() && win.IsFocused() }
		stores.Bar.Visible = func() bool { return win.IsVisible() && !win.IsMinimized() }
		stores.Schedules.Visible = stores.Bar.Visible
		mailbox.Attach(win.Update)
		sh.Start()
		if benchHook != nil {
			benchHook(stores, mailbox.Post, win)
		}
		// Closing the window only hides it, so the tray shows it again and
		// quits.
		if err := newTray(func() { show(win) }); err != nil {
			log.Warn("tray: not shown", "err", err)
		}
		close(ready)
	})

	err = mygo.App.Run()
	mcpHost.Close() // the bridges see the app go before the projects close
	// The UI is done: the layouts and page notices still waiting are saved
	// while the projects are open, before the shutdown closes them.
	stores.Close()
	_ = lifecycle.Shutdown{ // logged inside
		Refuse: []func(){sched.Stop, orch.Refuse, runs.Refuse},
		Cancel: cancel,
		Wait:   []func(context.Context) error{orch.Wait, runs.Wait},
		Close: func(ctx context.Context) error {
			pageworker.Close()
			return errors.Join(projects.CloseAll(ctx), closeRegistry())
		},
		Log: log,
	}.Run()
	closeLog()
	stopCrash()
	return err
}

// titleBarStyle hides the system's title bar on Windows, where the
// window keeps its buttons over the app's top row; elsewhere the system's
// stays (TASK-060).
func titleBarStyle() mygo.TitleBarStyle {
	if runtime.GOOS == "windows" {
		return mygo.TitleBarHidden
	}
	return mygo.TitleBarDefault
}

// show brings the window to the front.
func show(win *mygo.Window) {
	if win == nil {
		return
	}
	if win.IsMinimized() {
		win.Restore()
	}
	win.Show()
	win.Focus()
}

// notifier shows desktop notifications. A click shows the window and sends
// app:open, so the stores open the chat, or the pipeline's project on its
// Pipelines tab, or the project of an app.notify entry. A pipeline's
// notification replaces its earlier one; an app.notify entry's stays.
func notifier(win func() *mygo.Window, pub *app.Publisher) func(app.Notification) error {
	var notes atomic.Int64
	return func(n app.Notification) error {
		nid := "chat-" + string(n.Chat)
		switch {
		case n.Pipeline != "":
			nid = "pipeline-" + string(n.Project) + "-" + n.Pipeline
		case n.Chat == "":
			nid = fmt.Sprintf("notify-%s-%d", n.Project, notes.Add(1))
		}
		note := mygo.NewNotification(mygo.NotificationOptions{ID: nid, Title: n.Title, Body: n.Body})
		note.OnClick(func() {
			show(win())
			pub.Open(app.Open{Project: n.Project, Chat: n.Chat, Pipeline: n.Pipeline})
		})
		return note.Show()
	}
}

// benchHook is set by a build with the bench tag (bench.go), to let
// cmd/jenab-bench drive the app.
var benchHook func(*state.Stores, state.Post, *mygo.Window)

// mcpCommand adds this copy of the app to Claude Code as an MCP server
// (SPEC 8.12): `claude mcp add jenab -- <path> mcp`, the path quoted for
// the shell mcpShell names (shellQuote); "" when the app's path is
// unknown.
func mcpCommand() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if p, err := filepath.EvalSymlinks(exe); err == nil {
		exe = p
	}
	return "claude mcp add jenab -- " + shellQuote(runtime.GOOS, exe) + " mcp"
}

// mcpShell is the shell the copy command is quoted for: PowerShell, the
// default terminal on Windows, and bash or zsh on macOS and Linux. On
// Windows, cmd.exe isn't covered: it reads single quotes as text.
func mcpShell(goos string) string {
	if goos == "windows" {
		return "PowerShell"
	}
	return "bash or zsh"
}

// psQuotes are the characters PowerShell takes as a single quote: the
// ASCII one and the typographic ones. Inside single quotes each is
// written twice.
const psQuotes = "'\u2018\u2019\u201a\u201b"

// shellQuote quotes path so the shell mcpShell names passes it as it is.
// On macOS and Linux it is single-quoted; a single quote in it ends the
// quotes, is escaped with a backslash, and starts them again. On Windows
// it is single-quoted for PowerShell, where nothing inside is special
// ($, backticks and %VAR% stay as they are) but the quotes of psQuotes,
// each written twice.
func shellQuote(goos, path string) string {
	if goos != "windows" {
		return "'" + strings.ReplaceAll(path, "'", `'\''`) + "'"
	}
	var b strings.Builder
	b.WriteByte('\'')
	for _, r := range path {
		if strings.ContainsRune(psQuotes, r) {
			b.WriteRune(r)
		}
		b.WriteRune(r)
	}
	b.WriteByte('\'')
	return b.String()
}

// benchContent is set by a build with the bench tag (bench_page.go): it
// may draw the window's content otherwise than the shell does, as the
// page screen alone for the page-speed benchmark (P3-12).
var benchContent func(st *state.Stores, shell func(*kit.Context)) func(*kit.Context)

// appNotify and updateService are the notifier and the updater, which the
// bench build drives too (TASK-059).
var (
	appNotify     func(app.Notification) error
	updateService *update.Service
	// appBusy reports whether any work goes on, which an automatic
	// restart must not cut off.
	appBusy func() bool
)

// newLoginStarter is Start at login: the current user's Run key on
// Windows (login.Windows), or in memory in a bench build, which never
// writes the registry.
var newLoginStarter = login.Windows

// newKeyring is where the app keeps its secrets: the OS keychain, or in a
// build with the bench tag a keyring in memory, so that the bench never
// reads or writes the user's.
var newKeyring = func() secret.Keyring { return secret.OSKeyring(strings.ToLower(appinfo.Name)) }

//go:embed tray.png
var trayIcon []byte

// newTray puts Jenab in the notification area: a click shows the window,
// and its menu shows it or quits.
func newTray(open func()) error {
	tray, err := mygo.NewTray(mygo.TrayOptions{ID: "jenab", Icon: trayIcon, ToolTip: appinfo.Name,
		Menu: mygo.NewMenu([]*mygo.MenuItem{
			{ID: "show", Label: "Show " + appinfo.Name, Click: func(*mygo.MenuItem, *mygo.Window) { open() }},
			mygo.Separator(),
			{ID: "quit", Label: "Quit " + appinfo.Name, Role: mygo.RoleQuit},
		})})
	if err != nil {
		return err
	}
	tray.OnClick(open)
	return nil
}

// uploader stores a file through the services' upload route, called
// in-process, so a file is stored as the route stores it.
func uploader(h http.Handler) state.Uploader {
	return func(ctx context.Context, p id.Project, path string) (app.Uploaded, error) {
		body, err := os.ReadFile(path)
		if err != nil {
			return app.Uploaded{}, err
		}
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, app.UploadRoute+string(p), bytes.NewReader(body))
		req.Header.Set(app.UploadNameHeader, url.PathEscape(filepath.Base(path)))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			var e struct{ Error string }
			if json.Unmarshal(rec.Body.Bytes(), &e) == nil && e.Error != "" {
				return app.Uploaded{}, errors.New(e.Error)
			}
			return app.Uploaded{}, fmt.Errorf("the upload failed (%d)", rec.Code)
		}
		var up app.Uploaded
		return up, json.Unmarshal(rec.Body.Bytes(), &up)
	}
}

// barStatus is what the bottom bar reads (TASK-056): the memory the system
// can still hand out, and the providers' pauses.
type barStatus struct {
	*app.SystemService
	settings *app.SettingsService
}

func (s barStatus) Providers(ctx context.Context) ([]app.ProviderStatus, error) {
	return s.settings.Providers(ctx)
}

// onUI runs fn on the UI thread and returns its answer, or false when the
// UI doesn't answer within 2 s, as while the app quits.
func onUI(post state.Post, fn func() bool) bool {
	answer := make(chan bool, 1)
	post(func() { answer <- fn() })
	select {
	case ok := <-answer:
		return ok
	case <-time.After(2 * time.Second):
		return false
	}
}
