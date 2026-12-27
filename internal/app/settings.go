package app

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/amir-saatchi/jenab/internal/config"
	"github.com/amir-saatchi/jenab/internal/login"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/provider"
	"github.com/amir-saatchi/jenab/internal/secret"
	"github.com/amir-saatchi/jenab/internal/store"
	"github.com/amir-saatchi/jenab/internal/web"
)

// Settings holds the user settings while the app runs. Readers get the
// settings now, and a save applies at once (SPEC 7.6), except the data
// folder, which takes a restart.
type Settings struct {
	path string
	load func(path string) (config.Settings, []config.Problem, error) // config.LoadSettings; for tests

	mu       sync.Mutex
	s        config.Settings
	problems []config.Problem
	apply    []func(config.Settings)
	// For a config.yaml that gives no data folder (SPEC 2.1): folder is
	// the one in use, or "" when that is the default and nothing is in
	// doubt; sure tells that every project is in it, and unread that the
	// settings aren't from the file, which couldn't be read.
	folder string
	sure   bool
	unread bool

	applying sync.Mutex // runs the OnChange functions one save at a time
}

// NewSettings holds s, as loaded from path with problems.
func NewSettings(path string, s config.Settings, problems []config.Problem) *Settings {
	return &Settings{path: path, load: config.LoadSettings, s: s, problems: problems}
}

// started tells the settings the data folder in use, for when config.yaml
// gives none (MoveAtStart).
func (s *Settings) started(folder string, sure, unread bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.folder, s.sure, s.unread = folder, sure, unread
	s.problems = s.withFolder(s.s, s.problems)
}

// withFolder adds to ps what became of the projects when the settings give
// no data folder.
func (s *Settings) withFolder(cur config.Settings, ps []config.Problem) []config.Problem {
	if !cur.DataFolderUnset || s.folder == "" {
		return ps
	}
	return append(slices.Clone(ps), config.Problem{Path: "data_folder", Msg: folderNote(s.folder)})
}

// Get returns the settings now. Callers must not change its maps.
func (s *Settings) Get() config.Settings {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.s
}

// OnChange adds fn, called with the new settings after each save, e.g. to
// resize the call gates and apply provider changes. fn runs without the
// lock, so it may call Get, or wait on the main thread.
func (s *Settings) OnChange(fn func(config.Settings)) {
	s.mu.Lock()
	s.apply = append(s.apply, fn)
	s.mu.Unlock()
}

// save writes next to config.yaml, keeping its comments, and reads it back,
// so values out of range come back as problems with their defaults used.
// What the app keeps there itself, not the Settings screen (Pause all and
// its resume, the Start at login ask), stays as it is now: a screen
// opened before a change doesn't undo it.
func (s *Settings) save(next config.Settings) (config.Settings, []config.Problem, error) {
	return s.update(func(cur *config.Settings) error {
		paused, resumed, asked := cur.Scheduler.Paused, cur.Scheduler.ResumedAt, cur.UI.StartAtLoginAsked
		*cur = next
		cur.Scheduler.Paused, cur.Scheduler.ResumedAt, cur.UI.StartAtLoginAsked = paused, resumed, asked
		return nil
	})
}

// update changes the settings with fn and saves them, holding the lock
// from reading to saving, so two changes never undo each other. fn gets a
// copy whose LLM maps it may change; an error from fn saves nothing.
func (s *Settings) update(fn func(*config.Settings) error) (config.Settings, []config.Problem, error) {
	loaded, problems, err := s.write(fn)
	if err != nil {
		return loaded, problems, err
	}
	s.applyLatest()
	return loaded, problems, nil
}

// errReadBack is a save that wrote config.yaml but couldn't read it again:
// the file has the change, and Get doesn't yet.
var errReadBack = errors.New("the settings were saved, but reading them back failed")

// write is update without the OnChange functions, under the lock.
func (s *Settings) write(fn func(*config.Settings) error) (config.Settings, []config.Problem, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.s
	next.LLM.Providers = maps.Clone(next.LLM.Providers)
	next.LLM.Models = maps.Clone(next.LLM.Models)
	next.LLM.ProviderMaxParallelCalls = maps.Clone(next.LLM.ProviderMaxParallelCalls)
	if next.LLM.Providers == nil {
		next.LLM.Providers = map[string]config.ProviderSettings{}
	}
	if next.LLM.Models == nil {
		next.LLM.Models = map[string]string{}
	}
	if err := fn(&next); err != nil {
		return s.s, s.problems, err
	}
	// Settings that give no data folder keep giving none until the user
	// picks one: the file's lines stay. A file without a line gets the
	// folder in use, if every project is there; else it stays without one,
	// so the next start moves nothing either.
	picked := next.DataFolder != s.s.DataFolder
	next.DataFolderUnset = s.s.DataFolderUnset && !picked
	switch lines := config.DataFolderLines(s.path); {
	case lines == 0 && next.DataFolderUnset && s.sure:
		next.DataFolder, next.DataFolderUnset = s.folder, false
	case lines > 1 && !picked:
		// Added while the app runs: all stay, and as at a start with such
		// a file, the user is to say which one it is.
		next.DataFolder, next.DataFolderUnset = "", true
	}
	if s.unread {
		if err := config.CopyUnread(s.path); err != nil {
			return s.s, s.problems, err
		}
	}
	if err := config.SaveSettings(s.path, next); err != nil {
		return s.s, s.problems, err
	}
	loaded, problems, err := s.load(s.path)
	if err != nil {
		return s.s, s.problems, fmt.Errorf("%w: %w", errReadBack, err)
	}
	problems = s.withFolder(loaded, problems)
	s.s, s.problems, s.unread = loaded, problems, false
	return loaded, problems, nil
}

// applyLatest calls the OnChange functions with the settings now, one save
// at a time, so a slower earlier save never applies older settings last.
func (s *Settings) applyLatest() {
	s.applying.Lock()
	defer s.applying.Unlock()
	s.mu.Lock()
	cur, fns := s.s, slices.Clone(s.apply)
	s.mu.Unlock()
	for _, fn := range fns {
		fn(cur)
	}
}

func (s *Settings) view() SettingsView {
	s.mu.Lock()
	defer s.mu.Unlock()
	return settingsView(s.s, s.problems)
}

func settingsView(s config.Settings, ps []config.Problem) SettingsView {
	if ps == nil {
		ps = []config.Problem{}
	}
	// withFolder, or the value's own problem, tells when that matters.
	noted := slices.ContainsFunc(ps, func(p config.Problem) bool { return p.Path == "data_folder" })
	return SettingsView{Settings: s, Problems: ps, FolderUnset: s.DataFolderUnset && noted}
}

// SettingsView is the settings with the problems found reading them.
type SettingsView struct {
	Settings config.Settings  `json:"settings"`
	Problems []config.Problem `json:"problems"`
	// FolderUnset: config.yaml gives no data folder, so the projects stay
	// where they are and Started.DataFolder is in use (SPEC 2.1).
	FolderUnset bool `json:"folder_unset"`
	// LocalKeys are the providers on this computer with a key in the
	// keychain; the others always have one (TASK-074).
	LocalKeys []string `json:"local_keys"`
}

// SettingsService is *Settings* (SPEC 5.12): the settings, the providers
// and their models (connect.go), and usage (usage.go).
type SettingsService struct {
	base
	settings *Settings
	models   *provider.Registry
	secrets  *secret.Store // nil in tests that keep no keys
	registry *store.Registry
	web      *web.Client // tests a search provider; nil can't
	// searchMu serialises the search provider's saves and removals, so the
	// key in the keychain and the setting always agree.
	searchMu sync.Mutex
	started  Started
	login    login.Starter              // Start at login; empty where unsupported
	ollamaUp func(context.Context) bool // whether Ollama runs on this machine
	now      func() time.Time
	// mcpErr is why other apps can't reach Jenab while the MCP setting is
	// on; cmd/desktop sets it to the channel host's Err.
	mcpErr atomic.Pointer[func() error]
}

// SetMCPStatus gives MCPStatus the MCP channel's error (mcpserver.Host's
// Err).
func (s *SettingsService) SetMCPStatus(err func() error) { s.mcpErr.Store(&err) }

// MCPStatus is why other apps can't reach Jenab while the MCP setting is
// on: the channel couldn't be made, and the app keeps trying. "" when
// they can, or the setting is off.
func (s *SettingsService) MCPStatus(ctx context.Context) (status string, err error) {
	defer s.guard("settings.mcp_status", &err)
	if f := s.mcpErr.Load(); f != nil {
		if e := (*f)(); e != nil {
			return e.Error(), nil
		}
	}
	return "", nil
}

// Started is what this start of the app used, for the settings that apply
// at the next start: the data folder and the developer tools.
type Started struct {
	DataFolder        string `json:"data_folder"`         // in use
	DefaultDataFolder string `json:"default_data_folder"` // used when data_folder is ""
	DevTools          bool   `json:"dev_tools"`
	// Moved is what moving the projects to a changed data folder did at
	// this start (SPEC 2.1); nil if the folder didn't change.
	Moved *project.MoveResult `json:"moved"`
	// MCPCommand adds this copy of the app to Claude Code as an MCP
	// server, with its own path (SPEC 8.12); "" when the path is unknown.
	MCPCommand string `json:"mcp_command,omitempty"`
	// MCPShell is the shell MCPCommand is quoted for: "PowerShell" on
	// Windows, "bash or zsh" elsewhere.
	MCPShell string `json:"mcp_shell,omitempty"`
}

// Started returns what this start used.
func (s *SettingsService) Started(ctx context.Context) (st Started, err error) {
	defer s.guard("settings.started", &err)
	return s.started, nil
}

// CheckFolder checks a folder chosen as the data folder: it must be a full
// path, and gets the warning of SPEC 2.1 if it is on a network drive or in
// a synced folder.
func (s *SettingsService) CheckFolder(ctx context.Context, dir string) (w *project.FolderWarning, err error) {
	defer s.guard("settings.check_folder", &err)
	if err := s.dataFolderError(ctx, dir); err != nil {
		return nil, err
	}
	return project.CheckFolder(dir), nil
}

// Get returns the settings and the problems found in config.yaml.
func (s *SettingsService) Get(ctx context.Context) (v SettingsView, err error) {
	defer s.guard("settings.get", &err)
	return s.withKeys(s.settings.view()), nil
}

// Save stores the settings and applies them.
func (s *SettingsService) Save(ctx context.Context, next config.Settings) (v SettingsView, err error) {
	defer s.guard("settings.save", &err)
	if dir := next.DataFolder; dir != "" && dir != s.settings.Get().DataFolder {
		// A folder the projects can't move to is refused, not reset to the
		// default (TASK-068).
		if err := s.dataFolderError(ctx, dir); err != nil {
			return s.withKeys(s.settings.view()), err
		}
	}
	loaded, problems, err := s.settings.save(next)
	return s.withKeys(settingsView(loaded, problems)), err
}

// ProviderStatus is a connected provider's state, for the bottom bar
// (SPEC 5.12).
type ProviderStatus struct {
	Name        string `json:"name"`
	Kind        string `json:"kind"`
	PausedMS    int64  `json:"paused_ms"` // how long it stays paused; 0 if not
	Limit       int    `json:"limit"`     // background calls at once
	Current     int    `json:"current"`   // the limit now, halved after a rate limit
	Running     int    `json:"running"`   // calls running now
	Waiting     int    `json:"waiting"`   // calls waiting for a slot
	LastProblem string `json:"last_problem,omitempty"`
}

// Providers lists the connected providers.
func (s *SettingsService) Providers(ctx context.Context) (ps []ProviderStatus, err error) {
	defer s.guard("settings.providers", &err)
	return providerStatus(s.models, s.redact), nil
}

func providerStatus(r *provider.Registry, redact func(string) string) []ProviderStatus {
	out := []ProviderStatus{}
	for _, st := range r.Status() {
		out = append(out, ProviderStatus{
			Name: st.Name, Kind: string(st.Kind), PausedMS: st.PausedFor.Milliseconds(),
			Limit: st.Limit, Current: st.Current, Running: st.Calls.InUse, Waiting: st.Calls.Waiting,
			LastProblem: redact(st.LastProblem),
		})
	}
	return out
}
