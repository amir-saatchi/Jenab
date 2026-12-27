package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strings"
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
// folder, which takes a restart. A save starts from config.yaml as it is
// then, so what the user wrote there meanwhile applies with it; nothing
// watches the file.
type Settings struct {
	path string
	load func(path string) (config.Settings, []config.Problem, error) // config.LoadSettings; for tests

	mu       sync.Mutex
	s        config.Settings
	problems []config.Problem
	apply    []func(config.Settings)
	// For a config.yaml that gives no data folder (SPEC 2.1): folder is
	// the one in use, or "" when that is the default and nothing is in
	// doubt; sure tells that every project is in it.
	folder string
	sure   bool
	// replaced are the files a save of this run replaced, since they
	// couldn't be used.
	replaced []config.Problem
	// waiting are the restrictions in force that couldn't be saved yet
	// (restrict).
	waiting []restriction
	// pausedOnDoubt: every schedule is paused only since the start couldn't
	// tell whether it is to be.
	pausedOnDoubt bool

	applying sync.Mutex // runs the OnChange functions one save at a time
}

// NewSettings holds s, as loaded from path with problems.
func NewSettings(path string, s config.Settings, problems []config.Problem) *Settings {
	return &Settings{path: path, load: config.LoadSettings, s: s, problems: problems, pausedOnDoubt: s.Scheduler.PausedUnread}
}

// started tells the settings the data folder in use, for when config.yaml
// gives none (MoveAtStart).
func (s *Settings) started(folder string, sure bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.folder, s.sure = folder, sure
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

// update changes the settings with fn and saves them, holding the lock
// from reading to saving, so two changes never undo each other. fn gets a
// copy whose LLM maps it may change; an error from fn saves nothing. fn can
// run more than once, each time on a new copy, when config.yaml changes
// under the save or can't be saved. chosen are the paths of what the user
// chose: they are written even if the value in force is that one already,
// since the file may have one that can't be used. What fn makes stricter
// applies also when the save fails (restrict); the error says so.
func (s *Settings) update(fn func(*config.Settings) error, chosen ...[]string) (config.Settings, []config.Problem, error) {
	loaded, problems, changed, err := s.write(fn, chosen)
	if changed {
		s.applyLatest()
	}
	return loaded, problems, err
}

// errReadBack is a save that wrote config.yaml but couldn't read it again:
// the file has the change, and Get doesn't yet.
var errReadBack = errors.New("the settings were saved, but reading them back failed")

// saveTries is how often a save starts again because config.yaml changed
// under it.
const saveTries = 5

// write is update without the OnChange functions, under the lock. changed
// tells that the settings in force did.
func (s *Settings) write(fn func(*config.Settings) error, chosen [][]string) (_ config.Settings, _ []config.Problem, changed bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for range saveTries {
		if err = s.tryWrite(fn, chosen); !errors.Is(err, config.ErrChanged) {
			break
		}
	}
	if errors.Is(err, config.ErrChanged) {
		err = &UIError{Kind: KindBusy, Message: "Nothing was saved: config.yaml keeps changing. Close the program that writes it, then try again."}
	}
	changed = err == nil
	if err != nil {
		changed, err = s.restrict(fn, chosen, err)
	}
	return s.s, s.allProblems(), changed, err
}

// read reads config.yaml for a save, with the settings in it, or those in
// use if it has none that can be used. Its errors are for the user.
func (s *Settings) read() (f *config.File, cur config.Settings, own bool, err error) {
	if f, err = config.ReadFile(s.path); err != nil {
		return nil, cur, false, heldError(err, "read")
	}
	cur, own, err = f.Settings()
	if err != nil {
		return nil, cur, false, fileError(err)
	}
	if !own {
		cur = s.s
	}
	return f, cur, own, nil
}

// savable tells whether config.yaml can be saved now, as far as that can be
// known, for a change that has another part to do first, such as storing a
// key.
func (s *Settings) savable() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, _, _, err := s.read()
	if err != nil {
		return err
	}
	return heldError(f.Replaceable(), "written")
}

// has tells whether path is one of paths.
func has(paths [][]string, path ...string) bool {
	return slices.ContainsFunc(paths, func(p []string) bool { return slices.Equal(p, path) })
}

// cloned is c with LLM maps of its own.
func cloned(c config.Settings) config.Settings {
	c.LLM.Providers = maps.Clone(c.LLM.Providers)
	c.LLM.Models = maps.Clone(c.LLM.Models)
	c.LLM.ProviderMaxParallelCalls = maps.Clone(c.LLM.ProviderMaxParallelCalls)
	if c.LLM.Providers == nil {
		c.LLM.Providers = map[string]config.ProviderSettings{}
	}
	if c.LLM.Models == nil {
		c.LLM.Models = map[string]string{}
	}
	return c
}

// tryWrite changes the settings with fn, starting from config.yaml as it is
// now, so what the user wrote there while the app runs stays, and applies
// with this save. A file with no settings that can be used takes those in
// use, with what can be seen of the restrictions in it. It gives
// config.ErrChanged when the file changed meanwhile, with nothing saved.
func (s *Settings) tryWrite(fn func(*config.Settings) error, chosen [][]string) error {
	f, base, own, err := s.read()
	if err != nil {
		return err
	}
	kept := f.Heed(&base)
	// Pause all stays as it is while the file doesn't plainly say otherwise:
	// a line gone, as one that can't be read, is no wish to start every
	// schedule. Only a pause that came from a doubt ends with it.
	if own && (base.Scheduler.PausedUnread || s.s.Scheduler.Paused && !s.pausedOnDoubt && !f.Has("scheduler.paused")) {
		base.Scheduler.Paused = s.s.Scheduler.Paused
	}
	// The restrictions not saved yet go before this change, which can undo
	// them. Those on other apps wait while mcp_off is in doubt.
	var waiting []restriction
	for _, r := range s.waiting {
		if base.MCPOffUnread && (r.path == "mcp_off" || r.path == "mcp" && r.s.MCP != config.MCPModeOff) {
			waiting = append(waiting, r)
			continue
		}
		base.Tighten(r.s, r.path)
		chosen = append(slices.Clip(chosen), strings.Split(r.path, "."))
	}
	next := cloned(base)
	if err := fn(&next); err != nil {
		return err
	}
	chose := func(path ...string) bool { return has(chosen, path...) }
	// Settings that give no data folder keep giving none until the user
	// picks one: the file's lines stay. A file without a line gets the
	// folder in use, if every project is there; else it stays without one,
	// so the next start moves nothing either.
	next.DataFolderUnset = base.DataFolderUnset && next.DataFolder == base.DataFolder && !chose("data_folder")
	if next.DataFolderUnset && !f.HasFolder() && s.sure {
		next.DataFolder, next.DataFolderUnset = s.folder, false
	}
	// Which projects mcp_off keeps from other apps isn't known, so nothing
	// here may open them, nor replace the line.
	next.MCPOffUnread = base.MCPOffUnread
	if base.MCPOffUnread && (next.MCPOn() || chose("mcp_off") || !slices.Equal(next.MCPOff, base.MCPOff)) {
		return invalid("Nothing was saved: other apps (MCP) stay off, since mcp_off in config.yaml, the projects kept from them, can't be read. " +
			"Correct it there first: a list of projects' IDs, or [] for none.")
	}
	next.Scheduler.PausedUnread = base.Scheduler.PausedUnread && next.Scheduler.Paused == base.Scheduler.Paused && !chose("scheduler", "paused")
	// A resume counts from now, also one by hand, so the next start doesn't
	// catch up the pause.
	if sc := &next.Scheduler; s.s.Scheduler.Paused && !sc.Paused && !sc.ResumedAt.After(s.s.Scheduler.ResumedAt) {
		sc.ResumedAt = time.Now().UTC()
	}
	if err := f.Save(next, chosen...); err != nil {
		return heldError(fileError(err), "written")
	}
	loaded, problems, err := s.load(s.path)
	if err != nil {
		return fmt.Errorf("%w: %w", errReadBack, err)
	}
	if loaded.Scheduler.PausedUnread {
		loaded.Scheduler.Paused = next.Scheduler.Paused // it counts from the next start
	}
	if p := f.Unusable(); p != nil {
		p.Msg += "; the file couldn't be used, so the settings in use were saved in its place. What was in it is in " + f.Copy + ": copy what you need from there"
		if len(kept) > 0 {
			p.Msg += ". What it restricts is kept as far as it could be read: " + strings.Join(kept, ", ")
		}
		s.replaced = append(s.replaced, *p)
	}
	s.s, s.problems, s.waiting = loaded, append(s.withFolder(loaded, problems), s.replaced...), waiting
	s.pausedOnDoubt = s.pausedOnDoubt && loaded.Scheduler.PausedUnread
	return nil
}

// fileError is err for the user if it says what to change in config.yaml
// before it can be saved: a config.TwiceError or a config.UsedError.
func fileError(err error) error {
	var text string
	if te, ok := errors.AsType[*config.TwiceError](err); ok {
		text = te.Error()
	} else if ue, ok := errors.AsType[*config.UsedError](err); ok {
		text = ue.Error()
	} else {
		return err
	}
	return invalid("N" + strings.TrimPrefix(text, "n") + ".")
}

// heldError is err for the user if config.yaml couldn't be read or written,
// most often since another program holds it.
func heldError(err error, what string) error {
	if err == nil {
		return nil
	}
	_, path := errors.AsType[*fs.PathError](err)
	_, link := errors.AsType[*os.LinkError](err)
	if !path && !link {
		return err
	}
	return &UIError{Kind: KindBusy, Message: "Nothing was saved: config.yaml can't be " + what + ". If another program has it open, close it there, then try again.",
		Details: err.Error(), Cause: err}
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
	return settingsView(s.s, s.allProblems())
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
