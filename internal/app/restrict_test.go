package app

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/amir-saatchi/jenab/internal/config"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/pipeline"
	"github.com/amir-saatchi/jenab/internal/provider"
	"github.com/amir-saatchi/jenab/internal/secret"
)

// schedRun is an env with a scheduler, built from its config.yaml as
// cmd/desktop does.
type schedRun struct {
	*env
	sched *pipeline.Scheduler
	ps    *PipelineService
	ss    *SettingsService
}

func newSchedRun(t *testing.T) *schedRun {
	r := &schedRun{env: newEnv(t, t.TempDir())}
	r.build()
	return r
}

func (r *schedRun) build() {
	ctx := context.Background()
	cur := r.settings.Get().Scheduler
	runs := pipeline.New(pipeline.Deps{Context: ctx, Projects: r.pm})
	r.sched = pipeline.NewScheduler(pipeline.SchedulerDeps{Context: ctx, Runs: runs, Projects: r.pm, Paused: cur.Paused, Resumed: cur.ResumedAt})
	b := NewServices(Services{Projects: r.pm, Registry: r.reg, Settings: r.settings, Runs: runs, Scheduler: r.sched})
	r.ps, r.ss = b.Pipelines, b.Settings
}

// restart is the next start of the app: it reads config.yaml again.
func (r *schedRun) restart() {
	st := config.LoadStart(r.paths)
	r.settings = NewSettings(r.paths.Settings, st.Settings, st.Problems)
	r.build()
}

func (r *schedRun) change(fn func(*config.Settings)) error {
	v := r.settings.view()
	next := v.Settings
	fn(&next)
	_, err := r.ss.SaveChanges(context.Background(), v.Settings, next)
	return err
}

func (r *schedRun) theme(name string) {
	r.t.Helper()
	if err := r.change(func(s *config.Settings) { s.UI.Theme = name }); err != nil {
		r.t.Fatal(err)
	}
}

// line writes config.yaml with new in place of its line old.
func (r *schedRun) line(old, new string) {
	r.t.Helper()
	text := read(r.t, r.paths.Settings)
	if !strings.Contains(text, old) {
		r.t.Fatalf("no %q in config.yaml:\n%s", old, text)
	}
	write(r.t, r.paths.Settings, strings.Replace(text, old, new, 1))
}

// paused checks the scheduler and the settings.
func (r *schedRun) paused(when string, want bool) {
	r.t.Helper()
	if got := r.settings.Get().Scheduler.Paused; r.sched.Paused() != want || got != want {
		r.t.Errorf("%s: the scheduler is paused %v, the settings %v; want %v", when, r.sched.Paused(), got, want)
	}
}

func (r *schedRun) says() string {
	var out []string
	for _, p := range r.settings.view().Problems {
		out = append(out, p.String())
	}
	return strings.Join(out, "\n")
}

// What the user chooses in the app is written, also where the value in
// force is the same already since the file's can't be used: it is still
// there once the rest of the file is corrected (TASK-102).
func TestAClickIsWrittenThoughItIsInForce(t *testing.T) {
	list := "mcp: change\nmcp_off: MyProject\n"
	for name, c := range map[string]struct {
		set       func(*config.Settings) // in force before the edit by hand
		text      string
		click     func(*config.Settings)
		want      string
		untouched string
	}{
		"other apps off": {func(s *config.Settings) { s.MCP = config.MCPModeChange }, list,
			func(s *config.Settings) { s.MCP = config.MCPModeOff }, `mcp: "off"`, "mcp_off: MyProject"},
		"ask": {nil, "mcp_ask: allways\n", func(s *config.Settings) { s.MCPAsk = config.MCPAskEvery }, "mcp_ask: every", ""},
		"level": {nil, "approvals:\n  default_level: strickt\n",
			func(s *config.Settings) { s.Approvals.DefaultLevel = "strict" }, "default_level: strict\n", ""},
		"runs kept": {nil, "scheduler:\n  run_keep_days: 200000\n  run_preview_days: 0\n",
			func(s *config.Settings) { s.Scheduler.RunKeepDays = config.MaxKeepDays }, "run_keep_days: 36500", "run_preview_days: 0"},
		"types": {nil, "downloads:\n  allowed_mime: image/png\n",
			func(s *config.Settings) { s.Downloads.AllowedMIME = []string{} }, "allowed_mime: []", ""},
		"a default": {func(s *config.Settings) { s.UI.Theme = "dark" }, "ui:\n  theme: drak\nupdates:\n  mode: of\n",
			func(s *config.Settings) { s.UI.Theme = "system" }, "theme: system", "mode: of\n"},
		"a limit": {func(s *config.Settings) { s.LLM.TurnMaxRequests = 9 }, "llm:\n  turn_max_requests: lots\n",
			func(s *config.Settings) { s.LLM.TurnMaxRequests = config.Defaults().LLM.TurnMaxRequests }, "turn_max_requests: 25", ""},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			paths, dir, _ := custom(t, root)
			r := startApp(t, root)
			defer r.stop()
			if c.set != nil {
				if err := r.change(c.set); err != nil {
					t.Fatal(err)
				}
			}
			write(t, paths.Settings, folderLine(dir)+c.text+"context:\n  history_max_tokens: lots # ask Sam\n")
			if err := r.change(c.click); err != nil {
				t.Fatal(err)
			}
			r.has(c.want, c.untouched, "history_max_tokens: lots # ask Sam")
		})
	}
}

// The data folder too: the default one, chosen while the file's can't be
// used, is written.
func TestTheDefaultFolderChosenIsWritten(t *testing.T) {
	root := t.TempDir()
	paths, _, _ := custom(t, root)
	r := startApp(t, root)
	defer r.stop()
	write(t, paths.Settings, "data_folder: relative\n")
	if err := r.change(func(s *config.Settings) { s.DataFolder = "" }); err != nil {
		t.Fatal(err)
	}
	r.has(`data_folder: ""`)
	if s := r.live.Get(); s.DataFolderUnset {
		t.Error("still unset")
	}
}

// A provider or a search provider removed in the app is gone from the
// file, also where its entry there can't be used.
func TestARemovalIsWrittenThoughTheEntryIsBroken(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, t.TempDir())
	ss := e.svc.Settings
	if _, _, err := e.settings.update(func(s *config.Settings) error {
		s.Search = config.SearchSettings{Provider: config.SearchSearXNG, URL: "http://searx.test"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	text := read(t, e.paths.Settings)
	text = strings.Replace(text, "kind: openai_compatible", "kind: openai_compatibel", 1)
	text = strings.Replace(text, "provider: searxng", "provider: searxgn", 1)
	write(t, e.paths.Settings, text)
	if _, err := ss.Remove(ctx, "p"); err != nil {
		t.Fatal(err)
	}
	if _, err := ss.RemoveSearchProvider(ctx); err != nil {
		t.Fatal(err)
	}
	if got := read(t, e.paths.Settings); strings.Contains(got, "openai_compatibel") || strings.Contains(got, "searxgn") {
		t.Errorf("config.yaml:\n%s", got)
	}
}

// With Pause all on, a line for it that can't be read, or is gone, resumes
// nothing: not at a save, and not at the next start. Resume all still works
// and leaves a line that can be read (TASK-102).
func TestAPauseInDoubtStays(t *testing.T) {
	ctx := context.Background()
	for _, line := range []string{"paused: ture", "pasued: true", "paused:", "paused: [true]", "Paused: true", ""} {
		t.Run(line, func(t *testing.T) {
			r := newSchedRun(t)
			if _, err := r.ps.PauseAll(ctx, true); err != nil {
				t.Fatal(err)
			}
			r.line("paused: true", line)
			for _, theme := range []string{"dark", "light"} {
				r.theme(theme)
				r.paused("a save", true)
				if s := r.settings.Get().Scheduler; !s.ResumedAt.IsZero() {
					t.Errorf("resumed at %s", s.ResumedAt)
				}
				if got := r.says(); line != "" && (!strings.Contains(got, "scheduler.paused") || !strings.Contains(got, "Resume all")) {
					t.Errorf("Settings says:\n%s", got)
				}
				if line != "" && !strings.Contains(read(t, r.paths.Settings), "  "+line) {
					t.Errorf("the line is gone:\n%s", read(t, r.paths.Settings))
				}
			}
			r.restart()
			r.paused("the next start", true)
			if _, err := r.ps.PauseAll(ctx, false); err != nil {
				t.Fatal(err)
			}
			r.paused("Resume all", false)
			if got := read(t, r.paths.Settings); strings.Count(got, "\n  paused: false") != 1 {
				t.Errorf("config.yaml:\n%s", got)
			}
			r.theme("dark")
			r.restart()
			r.paused("the start after it", false)
			if strings.Contains(r.says(), "scheduler.paused:") {
				t.Errorf("Settings says:\n%s", r.says())
			}
		})
	}
}

// Without Pause all, a line that can't be read pauses nothing while the app
// runs, and counts as paused at the next start.
func TestAPauseInDoubtCountsFromTheNextStart(t *testing.T) {
	r := newSchedRun(t)
	r.line("paused: false", "paused: ture")
	r.theme("dark")
	r.paused("a save", false)
	if got := r.says(); !strings.Contains(got, "scheduler.paused") {
		t.Errorf("Settings says:\n%s", got)
	}
	r.restart()
	r.paused("the next start", true)
	// Corrected by hand, the file counts again.
	r.line("paused: ture", "paused: false")
	r.theme("light")
	r.paused("corrected", false)

	// Pause all in that doubt, with a file that can't be saved.
	r.line("paused: false", "paused: ture")
	r.theme("dark")
	r.paused("in doubt again", false)
	good := r.twice()
	if _, err := r.ps.PauseAll(context.Background(), true); err == nil || !strings.Contains(err.Error(), "until Jenab closes") {
		t.Errorf("err = %v", err)
	}
	r.paused("Pause all", true)
	write(t, r.paths.Settings, good)
	r.theme("light")
	r.paused("a later save", true)
	if got := read(t, r.paths.Settings); !strings.Contains(got, "paused: true") || r.says() != "" {
		t.Errorf("Settings says %s; config.yaml:\n%s", r.says(), got)
	}

	// In a file that can't be parsed either.
	if _, err := r.ps.PauseAll(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	r.line("paused: false", "paused: ture")
	r.line("theme: light", "theme: 'light")
	r.theme("dark")
	r.paused("a broken file", false)
	r.restart()
	r.paused("the start after it", true)
}

// A file broken while the app runs doesn't lose what the user was just
// restricting in it, as far as that can be seen (TASK-102).
func TestAConfigBrokenWhileTheUserRestricts(t *testing.T) {
	e, pid := mcpEnv(t)
	set := func(fn func(*config.Settings)) {
		t.Helper()
		if _, _, err := e.settings.update(func(s *config.Settings) error { fn(s); return nil }); err != nil {
			t.Fatal(err)
		}
	}
	set(func(s *config.Settings) { s.MCP = config.MCPModeChange })
	good := read(t, e.paths.Settings)
	for _, off := range []string{"mcp_off: [" + string(pid), "mcp-off: [" + string(pid), "mcp_off [" + string(pid) + "]", "mcp_off:\n  - " + string(pid) + "\n  - [", "x: '"} {
		write(t, e.paths.Settings, good)
		set(func(s *config.Settings) { s.MCP, s.MCPOff = config.MCPModeChange, nil })
		write(t, e.paths.Settings, strings.Replace(good, "mcp_off: []", off, 1))
		set(func(s *config.Settings) { s.UI.Theme = "dark" })
		s, on := e.settings.Get(), off == "x: '"
		if s.MCPOn() != on || s.MCPProjectOn(string(pid)) != on || s.UI.Theme != "dark" {
			t.Errorf("%q: mcp %q, project on %v, theme %s", off, s.MCP, s.MCPProjectOn(string(pid)), s.UI.Theme)
		}
		if r := mcpCall(e, "test", "project_card", `{"project":"`+string(pid)+`"}`); r.IsError == on {
			t.Errorf("%q: %s", off, r.Text())
		}
	}

	// Lines that can be read count as they are, and the project kept before
	// stays kept. Looser ones don't.
	other := id.New()
	write(t, e.paths.Settings, good)
	set(func(s *config.Settings) { s.MCP, s.MCPOff = config.MCPModeChange, []string{other} })
	text := read(t, e.paths.Settings)
	for _, c := range [][2]string{
		{"mcp: change", "mcp: read"}, {"mcp_ask: never", "mcp_ask: every"}, {"- " + other, "- " + string(pid)},
		{"default_level: standard", "default_level: strickt"}, {"run_keep_days: 365", "run_keep_days: 3650"},
		{"run_preview_days: 90", "run_preview_days: 9"}, {"paused: false", "paused: true"}, {"theme: system", "theme: 'light"},
	} {
		if !strings.Contains(text, c[0]) {
			t.Fatalf("no %q in:\n%s", c[0], text)
		}
		text = strings.Replace(text, c[0], c[1], 1)
	}
	write(t, e.paths.Settings, text)
	set(func(s *config.Settings) { s.LLM.TurnMaxRequests = 9 })
	for range 2 {
		s := e.settings.Get()
		if s.MCP != config.MCPModeRead || s.MCPAsk != config.MCPAskEvery || s.MCPProjectOn(string(pid)) || s.MCPProjectOn(other) ||
			s.Approvals.DefaultLevel != "strict" || s.Scheduler.RunKeepDays != 3650 || s.Scheduler.RunPreviewDays != 90 || !s.Scheduler.Paused || s.LLM.TurnMaxRequests != 9 {
			t.Errorf("in use: %+v", s)
		}
		set(func(s *config.Settings) { s.UI.Theme = "light" }) // from the file saved
	}
}

// twice makes config.yaml one that can't be saved over.
func (r *schedRun) twice() (good string) {
	good = read(r.t, r.paths.Settings)
	write(r.t, r.paths.Settings, good+"dev_tools: false\n")
	return good
}

// What makes the app safer takes effect at once also when it can't be
// saved, and says so; what loosens is refused as a whole. The next save
// that works writes it (TASK-102).
func TestARestrictionThatCantBeSavedIsInForce(t *testing.T) {
	ctx := context.Background()
	r := newSchedRun(t)
	kept, private := id.New(), id.New()
	if err := r.change(func(s *config.Settings) {
		s.MCP, s.MCPAsk, s.MCPOff = config.MCPModeChange, config.MCPAskNever, []string{kept}
	}); err != nil {
		t.Fatal(err)
	}
	var applied config.Settings
	r.settings.OnChange(func(s config.Settings) { applied = s })
	good := r.twice()
	refused := func(err error, inForce bool) {
		t.Helper()
		uiErr(t, err, KindInvalid)
		if !strings.Contains(err.Error(), "setting twice") || strings.Contains(err.Error(), "until Jenab closes") != inForce {
			t.Errorf("the user reads: %v", err)
		}
	}
	_, err := r.ps.PauseAll(ctx, true)
	refused(err, true)
	r.paused("Pause all", true)
	for _, step := range []struct {
		change func(*config.Settings)
		ok     func(config.Settings) bool
	}{
		{func(s *config.Settings) { s.MCPAsk = config.MCPAskEvery }, func(s config.Settings) bool { return s.MCPAsk == config.MCPAskEvery }},
		{func(s *config.Settings) { s.MCPOff = []string{kept, private} }, func(s config.Settings) bool { return !s.MCPProjectOn(private) && !s.MCPProjectOn(kept) }},
		{func(s *config.Settings) { s.Approvals.DefaultLevel = "strict" }, func(s config.Settings) bool { return s.Approvals.DefaultLevel == "strict" }},
		{func(s *config.Settings) { s.MCP = config.MCPModeRead }, func(s config.Settings) bool { return s.MCP == config.MCPModeRead }},
		{func(s *config.Settings) { s.MCP = config.MCPModeOff }, func(s config.Settings) bool { return s.MCP == config.MCPModeOff }},
	} {
		refused(r.change(step.change), true)
		if s := r.settings.Get(); !step.ok(s) || !step.ok(applied) {
			t.Errorf("in force: %+v", s)
		}
	}
	r.paused("the other restrictions", true)
	if got := r.says(); !strings.Contains(got, "scheduler.paused") || !strings.Contains(got, "until Jenab closes") {
		t.Errorf("Settings says:\n%s", got)
	}

	// Looser again, or anything else: refused, with nothing changed.
	before := r.settings.Get()
	_, err = r.ps.PauseAll(ctx, false)
	refused(err, false)
	refused(r.change(func(s *config.Settings) { s.MCP = config.MCPModeRead }), false)
	refused(r.change(func(s *config.Settings) { s.MCPOff = []string{kept} }), false)
	refused(r.change(func(s *config.Settings) { s.UI.Theme = "dark" }), false)
	r.paused("Resume all", true)
	if s := r.settings.Get(); s.MCP != before.MCP || len(s.MCPOff) != 2 || s.UI.Theme != before.UI.Theme {
		t.Errorf("in force: %+v", s)
	}

	// The file corrected, with another edit by hand, and something else saved.
	write(t, r.paths.Settings, strings.Replace(good, "- "+kept, "- "+pidOf(t, r), 1))
	r.theme("dark")
	r.paused("a later save", true)
	s := r.settings.Get()
	if s.MCP != config.MCPModeOff || s.MCPAsk != config.MCPAskEvery || s.MCPProjectOn(private) || !s.MCPProjectOn(kept) || len(s.MCPOff) != 2 || s.Approvals.DefaultLevel != "strict" {
		t.Errorf("saved: %+v", s)
	}
	if got := read(t, r.paths.Settings); !strings.Contains(got, "paused: true") || r.says() != "" {
		t.Errorf("Settings says %s; config.yaml:\n%s", r.says(), got)
	}
	// Saved, it is the user's to loosen again.
	if _, err = r.ps.PauseAll(ctx, false); err != nil {
		t.Fatal(err)
	}
	if err := r.change(func(s *config.Settings) { s.MCP = config.MCPModeRead }); err != nil {
		t.Fatal(err)
	}
	r.theme("light")
	r.paused("resumed", false)
	if s := r.settings.Get(); s.MCP != config.MCPModeRead {
		t.Errorf("mcp = %q", s.MCP)
	}
}

// pidOf is an ID the user lists by hand in place of another.
func pidOf(t *testing.T, r *schedRun) string {
	t.Helper()
	return string(seedCoins(t, r.pm, "Coins"))
}

// A restriction not saved yet, whose place in the file is in doubt, waits
// until that is corrected.
func TestARestrictionWaitsForMCPOff(t *testing.T) {
	r := newSchedRun(t)
	if err := r.change(func(s *config.Settings) { s.MCP = config.MCPModeChange }); err != nil {
		t.Fatal(err)
	}
	private, kept := id.New(), id.New()
	r.line("mcp_off: []", "mcp_off: Coins")
	if err := r.change(func(s *config.Settings) { s.MCPOff = []string{private} }); err == nil || !strings.Contains(err.Error(), "mcp_off") || !strings.Contains(err.Error(), "until Jenab closes") {
		t.Errorf("err = %v", err)
	}
	if err := r.change(func(s *config.Settings) { s.MCP = config.MCPModeRead }); err == nil {
		t.Error("no error")
	}
	if s := r.settings.Get(); s.MCP != config.MCPModeRead || s.MCPProjectOn(private) {
		t.Errorf("in force: %q, %v", s.MCP, s.MCPOff)
	}
	r.theme("dark")
	if s := r.settings.Get(); s.MCPOn() || s.MCPProjectOn(private) {
		t.Errorf("in doubt: %q, %v", s.MCP, s.MCPOff)
	}
	r.line("mcp_off: Coins", "mcp_off: ["+kept+"]")
	r.theme("light")
	if s := r.settings.Get(); s.MCP != config.MCPModeRead || s.MCPProjectOn(private) || s.MCPProjectOn(kept) {
		t.Errorf("corrected: %q, %v", s.MCP, s.MCPOff)
	}
}

// A provider's key isn't touched when config.yaml can't be saved, and goes
// back when the save fails after that: "Nothing was saved" is true.
func TestAKeyStaysWhenTheSaveIsRefused(t *testing.T) {
	ctx := context.Background()
	r := newSchedRun(t)
	ss := r.svc.Settings
	r.fp.Listed = []provider.ModelInfo{{ID: "gemini-3.8-flash"}}
	key := func(name, want string) {
		t.Helper()
		v, err := r.secrets.Get(provider.KeyName(name))
		if want == "" && !errors.Is(err, secret.ErrNotFound) || want != "" && v.Reveal() != want {
			t.Errorf("the key of %s changed, %v", name, err)
		}
	}
	connect := func(name, k string) error {
		_, err := ss.Connect(ctx, ConnectRequest{Name: name, Kind: string(provider.KindGemini), Key: k})
		return err
	}
	if err := connect("g", "g-key-0123456789"); err != nil {
		t.Fatal(err)
	}
	good := r.twice()
	uiErr(t, connect("g", "g-key-new-0123456789"), KindInvalid)
	uiErr(t, connect("h", "h-key-0123456789"), KindInvalid)
	_, err := ss.Remove(ctx, "g")
	uiErr(t, err, KindInvalid)
	key("g", "g-key-0123456789")
	key("h", "")

	// The file changes after the check: while the provider lists its models.
	write(t, r.paths.Settings, good)
	keys := &watchedKeys{memKeyring: &memKeyring{m: map[string]string{provider.KeyName("g"): "g-key-0123456789"}}}
	keys.set = func() { write(t, r.paths.Settings, good+"dev_tools: false\n") }
	r.secrets = secret.New(keys)
	ss.secrets = r.secrets
	ss.models = provider.NewRegistry(provider.Deps{Settings: r.settings.Get().LLM, Secrets: r.secrets,
		Backends: map[provider.Kind]provider.Factory{provider.KindGemini: r.fp.Factory()}})
	for name, was := range map[string]string{"g": "g-key-0123456789", "h": ""} {
		write(t, r.paths.Settings, good)
		if err := connect(name, "another-key-0123456789"); err == nil || !strings.Contains(err.Error(), "othing was saved") {
			t.Errorf("%s: %v", name, err)
		}
		key(name, was)
	}
	// If the old key can't go back, the user reads that.
	write(t, r.paths.Settings, good)
	keys.fail = true
	if err := connect("g", "another-key-0123456789"); err == nil || !strings.Contains(err.Error(), "keychain") || strings.Contains(err.Error(), "othing was saved") {
		t.Errorf("err = %v", err)
	}
}

// A provider connected is in the file and in use with the kind and the
// address the user connected, whatever the file had for that name by hand:
// the new key goes nowhere else (TASK-102).
func TestConnectUsesTheAddressTheUserSaw(t *testing.T) {
	ctx := context.Background()
	const old = "https://old-proxy.example/v1"
	models := "\n      models:\n        - id: mine\n          context: lots\n"
	for name, c := range map[string]struct {
		entry     string // the file's, by hand
		connected bool   // before that, with the kind's own address
		refused   bool
		stays     string
	}{
		"rejected":                   {"      kind: anthropc\n      base_url: " + old + "\n", false, false, ""},
		"rejected, connected before": {"      kind: anthropc\n      base_url: " + old + "\n", true, false, ""},
		"an address of no use":       {"      kind: gemini\n      base_url: [" + old + "]" + models, true, false, "context: lots"},
		"a merge key":                {"      <<: {base_url: " + old + "}\n      kind: anthropc\n", true, false, ""},
		"another address":            {"      kind: gemini\n      base_url: " + old + "\n", false, true, old},
		"another address since":      {"      kind: gemini\n      base_url: " + old + "\n", true, true, old},
		"one by a merge key":         {"      <<: {base_url: " + old + "}\n      kind: gemini\n", true, true, old},
		"the same":                   {"      kind: gemini # mine" + models, true, false, "context: lots"},
	} {
		for _, during := range []bool{false, true} {
			t.Run(name, func(t *testing.T) {
				r := newSchedRun(t)
				ss := r.svc.Settings
				r.fp.Listed = []provider.ModelInfo{{ID: "gemini-3.8-flash"}}
				connect := func(key string) error {
					_, err := ss.Connect(ctx, ConnectRequest{Name: "g", Kind: string(provider.KindGemini), Key: key})
					return err
				}
				was := ""
				if c.connected {
					if was = "g-key-0123456789"; connect(was) != nil {
						t.Fatal("not connected")
					}
				}
				text := read(t, r.paths.Settings)
				if i := strings.Index(text, "    g:\n"); i >= 0 {
					j := i + strings.Index(text[i:], "\nscheduler:") + 1
					text = text[:i] + text[j:]
				}
				edit := func() {
					write(t, r.paths.Settings, strings.Replace(text, "\nscheduler:", "\n    g:\n"+c.entry+"scheduler:", 1))
				}
				if during { // the edit comes once the key is checked and stored
					keys := &watchedKeys{memKeyring: &memKeyring{m: map[string]string{}}, set: func() {}}
					if was != "" {
						keys.m[provider.KeyName("g")] = was
					}
					keys.set = func() { keys.set = func() {}; edit() }
					r.secrets = secret.New(keys)
					ss.secrets = r.secrets
					ss.models = provider.NewRegistry(provider.Deps{Settings: r.settings.Get().LLM, Secrets: r.secrets,
						Backends: map[provider.Kind]provider.Factory{provider.KindGemini: r.fp.Factory()}})
				} else {
					edit()
				}
				const key = "g-key-new-0123456789"
				err := connect(key)
				got, _ := r.secrets.Get(provider.KeyName("g"))
				file := read(t, r.paths.Settings)
				if !strings.Contains(file, c.stays) {
					t.Errorf("no %q in:\n%s", c.stays, file)
				}
				if c.refused {
					uiErr(t, err, KindInvalid)
					if got.Reveal() != was {
						t.Error("the key changed")
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				if p := r.settings.Get().LLM.Providers["g"]; p.Kind != "gemini" || p.BaseURL != "" || got.Reveal() != key || len(p.Models) == 0 {
					t.Errorf("in use: %+v", p)
				}
				if s, _, err := config.LoadSettings(r.paths.Settings); err != nil || s.LLM.Providers["g"].BaseURL != "" || s.LLM.Providers["g"].Kind != "gemini" {
					t.Errorf("the file has %+v, %v:\n%s", s.LLM.Providers["g"], err, file)
				}
			})
		}
	}
}

// hand writes entries under llm.providers.
func (r *schedRun) hand(entries string) { r.line("\nscheduler:", "\n"+entries+"scheduler:") }

// Only a provider that was connected keeps its models at a new key: an
// entry written by hand that isn't in use yet gets those Connect found.
func TestConnectKeepsOnlyTheModelsOfAConnectedProvider(t *testing.T) {
	ctx := context.Background()
	for _, entry := range []string{"    g: {kind: gemini, base_url: [x]}\n", "    g: {kind: gemini, models: []}\n", "    g: {kind: gemini, models: g}\n"} {
		r := newSchedRun(t)
		r.fp.Listed = []provider.ModelInfo{{ID: "gemini-3.8-flash"}}
		r.hand(entry)
		req := ConnectRequest{Name: "g", Kind: string(provider.KindGemini), Key: "g-key-0123456789"}
		res, err := r.svc.Settings.Connect(ctx, req)
		if ms := r.settings.Get().LLM.Providers["g"].Models; err != nil || res.Models != 1 || len(ms) != 1 || ms[0].ID != "gemini-3.8-flash" {
			t.Errorf("%q: %d models, %v, %v", entry, res.Models, ms, err)
		}
		// Every model turned off by the user: they stay off.
		if err := r.change(func(s *config.Settings) {
			g := s.LLM.Providers["g"]
			g.Models = []config.ModelSettings{}
			s.LLM.Providers = map[string]config.ProviderSettings{"p": s.LLM.Providers["p"], "g": g}
		}); err != nil {
			t.Fatal(err)
		}
		if res, err = r.svc.Settings.Connect(ctx, req); err != nil || res.Models != 0 || len(r.settings.Get().LLM.Providers["g"].Models) != 0 {
			t.Errorf("%q, turned off: %d models, %v", entry, res.Models, err)
		}
	}
}

// Models written by hand with a provider that isn't in use yet stay: Connect
// gives it the key.
func TestConnectKeepsModelsWrittenByHand(t *testing.T) {
	r := newSchedRun(t)
	r.fp.Listed = []provider.ModelInfo{{ID: "gemini-3.8-flash"}}
	r.hand("    g: {kind: gemini, models: [{id: mine, context: 5000}]}\n")
	_, err := r.svc.Settings.Connect(context.Background(), ConnectRequest{Name: "g", Kind: string(provider.KindGemini), Key: "g-key-0123456789"})
	if ms := r.settings.Get().LLM.Providers["g"].Models; err != nil || len(ms) != 1 || ms[0].ID != "mine" || ms[0].Context != 5000 {
		t.Errorf("%v, %v", ms, err)
	}
}

// A save that would take out a value used in another place says which, and
// changes nothing.
func TestConnectOverAValueUsedElsewhere(t *testing.T) {
	r := newSchedRun(t)
	r.fp.Listed = []provider.ModelInfo{{ID: "gemini-3.8-flash"}}
	r.hand("    g: {kind: anthropc, base_url: &u https://a.test}\n    h: {kind: openai_compatible, base_url: *u}\n")
	text := read(t, r.paths.Settings)
	_, err := r.svc.Settings.Connect(context.Background(), ConnectRequest{Name: "g", Kind: string(provider.KindGemini), Key: "g-key-0123456789"})
	uiErr(t, err, KindInvalid)
	if got := err.Error(); !strings.Contains(got, "Nothing was saved") || !strings.Contains(got, "*u") || !strings.Contains(got, "line ") {
		t.Errorf("err = %v", err)
	}
	if read(t, r.paths.Settings) != text {
		t.Error("the file changed")
	}
	if _, err := r.secrets.Get(provider.KeyName("g")); !errors.Is(err, secret.ErrNotFound) {
		t.Errorf("the key: %v", err)
	}
}

// A provider that a shared block in config.yaml gives stays connected, so
// Remove keeps its key and says where to take it out.
func TestRemoveOfAProviderFromASharedBlock(t *testing.T) {
	ctx := context.Background()
	for _, own := range []string{"", "    g: {kind: gemini, models: [{id: own}]}\n"} {
		r := newSchedRun(t)
		r.hand("    <<: *shared\n" + own)
		write(t, r.paths.Settings, "x: &shared\n  g: {kind: gemini, models: [{id: m}]}\n"+read(t, r.paths.Settings))
		r.theme("dark")
		if err := r.secrets.Set(provider.KeyName("g"), "g-key-0123456789"); err != nil {
			t.Fatal(err)
		}
		_, err := r.svc.Settings.Remove(ctx, "g")
		uiErr(t, err, KindInvalid)
		if !strings.Contains(err.Error(), "shared block") || !strings.Contains(err.Error(), "config.yaml") {
			t.Errorf("err = %v", err)
		}
		if _, ok := r.settings.Get().LLM.Providers["g"]; !ok {
			t.Error("not in use")
		}
		if _, err := r.secrets.Get(provider.KeyName("g")); err != nil {
			t.Errorf("the key: %v", err)
		}
		// Taken out there, it can be removed, with its key.
		r.line("    <<: *shared\n", "")
		if _, err := r.svc.Settings.Remove(ctx, "g"); err != nil {
			t.Fatal(err)
		}
		if _, err := r.secrets.Get(provider.KeyName("g")); !errors.Is(err, secret.ErrNotFound) {
			t.Errorf("the key afterwards: %v", err)
		}
	}
}

// With a file that can't be saved, a click on something else restricts
// nothing, and Pause all counts also when every schedule is paused already
// for a doubt at the start.
func TestARestrictionIsWhatTheUserChose(t *testing.T) {
	ctx := context.Background()
	r := newSchedRun(t)
	text := read(t, r.paths.Settings)
	i, j := strings.Index(text, "    - image/png\n"), strings.Index(text, "dev_tools:")
	write(t, r.paths.Settings, text[:i]+"    - image/*\n    - image/png # logos\n    - image/png\n"+text[j:])
	r.line("paused: false", "paused: ture")
	r.restart()
	r.paused("the start", true)
	types := func() {
		t.Helper()
		if got := read(t, r.paths.Settings); !strings.Contains(got, "allowed_mime:\n    - image/*\n    - image/png # logos\n    - image/png\n") {
			t.Errorf("the types changed:\n%s", got)
		}
	}
	good := r.twice()
	fixed := strings.Replace(good, "paused: ture", "paused: false", 1)
	light := func(s *config.Settings) { s.UI.Theme = "light" }
	if err := r.change(light); err == nil || strings.Contains(err.Error(), "until Jenab closes") {
		t.Errorf("err = %v", err)
	}
	write(t, r.paths.Settings, fixed)
	r.theme("dark")
	r.paused("corrected, with nothing chosen", false)
	types()

	r.line("paused: false", "paused: ture")
	r.restart()
	good = r.twice()
	if _, err := r.ps.PauseAll(ctx, true); err == nil || !strings.Contains(err.Error(), "Every schedule is paused, but only until Jenab closes") {
		t.Errorf("err = %v", err)
	}
	write(t, r.paths.Settings, strings.Replace(good, "paused: ture", "paused: false", 1))
	r.theme("light")
	r.paused("Pause all chosen", true)
	r.has("paused: true")
	types()
	if _, err := r.ps.PauseAll(ctx, false); err != nil {
		t.Fatal(err)
	}
	r.paused("Resume all", false)
}

// has checks for text in config.yaml.
func (r *schedRun) has(want string) {
	r.t.Helper()
	if got := read(r.t, r.paths.Settings); !strings.Contains(got, want) {
		r.t.Errorf("no %q in:\n%s", want, got)
	}
}

// watchedKeys calls set after the first Set, and fails the later ones if
// fail.
type watchedKeys struct {
	*memKeyring
	set  func()
	fail bool
	n    int
}

func (k *watchedKeys) Set(name, v string) error {
	if k.fail {
		if k.n++; k.n > 1 {
			return errors.New("the keychain is locked")
		}
	}
	err := k.memKeyring.Set(name, v)
	k.set()
	return err
}

// Pause all isn't undone by another save that applies its settings at the
// same moment: once the scheduler is paused, it stays so.
func TestPauseAllDuringAnotherSave(t *testing.T) {
	ctx := context.Background()
	r := newSchedRun(t)
	// The functions of the other save run in this order: pause, then the
	// scheduler's, then last.
	r.settings.mu.Lock()
	fns := r.settings.apply
	r.settings.apply = nil
	r.settings.mu.Unlock()
	done := make(chan error, 1)
	var first, before, after bool
	first = true
	r.settings.OnChange(func(config.Settings) {
		if !first {
			return
		}
		go func() {
			_, err := r.ps.PauseAll(ctx, true)
			done <- err
		}()
		for !r.settings.Get().Scheduler.Paused { // saved; its own functions wait for these
			select {
			case err := <-done:
				t.Errorf("Pause all ended: %v", err)
				return
			default:
			}
		}
		before = r.sched.Paused()
	})
	for _, fn := range fns {
		r.settings.OnChange(fn)
	}
	r.settings.OnChange(func(config.Settings) {
		if first {
			first, after = false, r.sched.Paused()
		}
	})
	r.theme("dark")
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if before && !after {
		t.Error("the other save resumed the schedules")
	}
	r.paused("in the end", true)
}
