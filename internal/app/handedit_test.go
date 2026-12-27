package app

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/config"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/pipeline"
	"github.com/amir-saatchi/jenab/internal/provider"
	"github.com/amir-saatchi/jenab/internal/secret"
)

// has checks that config.yaml has every part.
func (r *appRun) has(parts ...string) {
	r.t.Helper()
	got := read(r.t, r.paths.Settings)
	for _, p := range parts {
		if !strings.Contains(got, p) {
			r.t.Errorf("no %q in config.yaml:\n%s", p, got)
		}
	}
}

// refused checks a save that was refused with a message saying want, and
// config.yaml as it was.
func (r *appRun) refused(err error, text, want string) {
	r.t.Helper()
	var ue *UIError
	if !errors.As(err, &ue) || !strings.Contains(ue.Message, want) {
		r.t.Errorf("err = %v, want %q", err, want)
	}
	if got := read(r.t, r.paths.Settings); got != text {
		r.t.Errorf("config.yaml is now:\n%s", got)
	}
}

// What the user wrote in config.yaml while the app runs stays when another
// setting is saved, and applies with it (TASK-102).
func TestASaveKeepsHandEdits(t *testing.T) {
	root := t.TempDir()
	paths, dir, _ := custom(t, root)
	r := startApp(t, root)
	defer r.stop()
	var applied config.Settings
	r.live.OnChange(func(s config.Settings) { applied = s })
	write(t, paths.Settings, folderLine(dir)+`llm:
  max_parallel_calls: 3 # slow line
  providers:
    zai: # mine
      kind: openai_compatible
      base_url: https://zai.test/v1
      models: [{id: glm}]
`)
	if err := r.change(dark); err != nil {
		t.Fatal(err)
	}
	r.has("theme: dark", "max_parallel_calls: 3 # slow line", "zai: # mine", "base_url: https://zai.test/v1")
	for _, s := range []config.Settings{r.live.Get(), applied} {
		if s.UI.Theme != "dark" || s.LLM.MaxParallelCalls != 3 || len(s.LLM.Providers["zai"].Models) != 1 {
			t.Errorf("in use: %+v, %+v", s.UI, s.LLM)
		}
	}
	if r.problems() != "" {
		t.Errorf("Settings says %s", r.problems())
	}
}

// A hand edit between the read and the write of a save isn't lost either:
// the save starts again from the file as it is now.
func TestAHandEditDuringASave(t *testing.T) {
	root := t.TempDir()
	paths, dir, _ := custom(t, root)
	r := startApp(t, root)
	defer r.stop()
	calls := 0
	if _, _, err := r.live.update(func(s *config.Settings) error {
		if calls++; calls == 1 {
			write(t, paths.Settings, folderLine(dir)+"llm:\n  max_parallel_calls: 3\n")
		}
		s.UI.Theme = "dark"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if s := r.live.Get(); s.LLM.MaxParallelCalls != 3 || s.UI.Theme != "dark" {
		t.Errorf("in use: %d calls, theme %s", s.LLM.MaxParallelCalls, s.UI.Theme)
	}
	r.has("max_parallel_calls: 3", "theme: dark")

	// A file that never stops changing is left alone.
	text, n := "", 2
	_, _, err := r.live.update(func(s *config.Settings) error {
		n++
		text = folderLine(dir) + "llm:\n  max_parallel_calls: " + strings.Repeat("1", n%5+1) + "\n"
		write(t, paths.Settings, text)
		s.UI.Theme = "light"
		return nil
	})
	r.refused(err, text, "keeps changing")
	if got := r.live.Get().UI.Theme; got != "dark" {
		t.Errorf("theme = %s", got)
	}
}

// A setting edited by hand and changed in the app takes the app's value,
// the user's last act; only that one.
func TestTheClickWinsForItsOwnSetting(t *testing.T) {
	root := t.TempDir()
	paths, dir, _ := custom(t, root)
	r := startApp(t, root)
	defer r.stop()
	write(t, paths.Settings, folderLine(dir)+"ui:\n  theme: light\nllm:\n  turn_max_requests: 7\n  max_parallel_calls: 3\n")
	if err := r.change(func(s *config.Settings) { s.UI.Theme, s.LLM.TurnMaxRequests = "dark", 9 }); err != nil {
		t.Fatal(err)
	}
	if s := r.live.Get(); s.UI.Theme != "dark" || s.LLM.TurnMaxRequests != 9 || s.LLM.MaxParallelCalls != 3 {
		t.Errorf("in use: theme %s, %+v", s.UI.Theme, s.LLM)
	}
}

// A provider deleted from config.yaml stays deleted when another setting is
// saved. One the user then changes in the app is saved whole, and one they
// remove there is gone with its key.
func TestAProviderDeletedByHand(t *testing.T) {
	providers := "llm:\n  models:\n    default: a/m\n  providers:\n    a: {kind: openai_compatible, base_url: 'https://a.test/v1', models: [{id: m}]}\n    b: {kind: gemini, models: [{id: g}]}\n"
	start := func(t *testing.T) (*appRun, string) {
		root := t.TempDir()
		paths, dir, _ := custom(t, root)
		write(t, paths.Settings, folderLine(dir)+providers)
		r := startApp(t, root)
		r.svc.models = provider.NewRegistry(provider.Deps{Settings: r.live.Get().LLM})
		text, _, _ := strings.Cut(providers, "    a: ")
		write(t, paths.Settings, folderLine(dir)+text+"    b: {kind: gemini, models: [{id: g}]}\n")
		return r, dir
	}
	r, _ := start(t)
	if err := r.change(dark); err != nil {
		t.Fatal(err)
	}
	if ps := r.live.Get().LLM.Providers; len(ps) != 1 || ps["b"].Kind != "gemini" {
		t.Errorf("another setting: %+v", ps)
	}
	r.stop()

	r, _ = start(t)
	if err := r.change(func(s *config.Settings) {
		ps := s.LLM.Providers["a"]
		ps.Models = []config.ModelSettings{{ID: "n"}}
		s.LLM.Providers = map[string]config.ProviderSettings{"a": ps, "b": s.LLM.Providers["b"]}
	}); err != nil {
		t.Fatal(err)
	}
	if p := r.live.Get().LLM.Providers["a"]; p.Kind != "openai_compatible" || p.BaseURL != "https://a.test/v1" || len(p.Models) != 1 || p.Models[0].ID != "n" {
		t.Errorf("changed in the app: %+v; Settings says %s", p, r.problems())
	}
	r.stop()

	r, _ = start(t)
	defer r.stop()
	keys := secret.New(&memKeyring{m: map[string]string{provider.KeyName("a"): testKey}})
	r.svc.secrets = keys
	v, err := r.svc.Remove(context.Background(), "a")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := keys.Get(provider.KeyName("a")); !errors.Is(err, secret.ErrNotFound) {
		t.Errorf("a's key: %v", err)
	}
	if llm := v.Settings.LLM; len(llm.Providers) != 1 || llm.Models["default"] == "a/m" {
		t.Errorf("removed: %+v", llm)
	}
}

// A data folder written by hand stays at a save, and waits for the next
// start.
func TestADataFolderWrittenWhileTheAppRuns(t *testing.T) {
	root := t.TempDir()
	paths, dir, ps := custom(t, root)
	next := dir + "2"
	r := startApp(t, root)
	write(t, paths.Settings, "data_folder: '"+next+"' # the new disk\n")
	if err := r.change(dark); err != nil {
		t.Fatal(err)
	}
	r.has("data_folder: '" + next + "' # the new disk")
	r.in(dir, r.create("Between")) // still the folder of this start
	r.in(dir, ps...)
	r.stop()
	r = startApp(t, root)
	defer r.stop()
	if r.moved == nil || r.moved.Moved != 3 {
		t.Errorf("moved: %+v", r.moved)
	}
	r.in(next, ps...)
}

// A data_folder line deleted by hand isn't written again, and moves
// nothing.
func TestADataFolderDeletedWhileTheAppRuns(t *testing.T) {
	root := t.TempDir()
	paths, dir, ps := custom(t, root)
	r := startApp(t, root)
	write(t, paths.Settings, "ui:\n  theme: light\n")
	if err := r.change(dark); err != nil {
		t.Fatal(err)
	}
	if got := read(t, paths.Settings); strings.Contains(got, "data_folder") || !strings.Contains(r.problems(), dir) {
		t.Errorf("saved:\n%s\nSettings says %s", got, r.problems())
	}
	r.stop()
	r = startApp(t, root)
	defer r.stop()
	if r.moved != nil {
		t.Errorf("moved: %+v", r.moved)
	}
	r.in(dir, ps...)
}

// scheduler.paused written by hand reaches the scheduler with the next
// save, both ways; a resume by hand counts from now, so a restart doesn't
// catch up the pause.
func TestPausedWrittenByHand(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, t.TempDir())
	runs := pipeline.New(pipeline.Deps{Context: ctx, Projects: e.pm})
	sched := pipeline.NewScheduler(pipeline.SchedulerDeps{Context: ctx, Runs: runs, Projects: e.pm})
	NewServices(Services{Projects: e.pm, Registry: e.reg, Settings: e.settings, Runs: runs, Scheduler: sched})
	save := func(theme string) {
		t.Helper()
		if _, _, err := e.settings.update(func(s *config.Settings) error { s.UI.Theme = theme; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	save("dark")
	text := read(t, e.paths.Settings)
	if !strings.Contains(text, "paused: false") {
		t.Fatal(text)
	}
	write(t, e.paths.Settings, strings.Replace(text, "paused: false", "paused: true", 1))
	save("light")
	if !sched.Paused() || !e.settings.Get().Scheduler.Paused {
		t.Errorf("paused by hand: the scheduler %v, the settings %v", sched.Paused(), e.settings.Get().Scheduler.Paused)
	}
	before := time.Now().Add(-time.Second)
	write(t, e.paths.Settings, strings.Replace(read(t, e.paths.Settings), "paused: true", "paused: false", 1))
	save("dark")
	if s := e.settings.Get().Scheduler; sched.Paused() || s.Paused || s.ResumedAt.Before(before) {
		t.Errorf("resumed by hand: the scheduler %v, %+v", sched.Paused(), s)
	}
}

// A config.yaml broken while the app runs is copied and then replaced by
// the settings in use, and Settings says so for the rest of the run.
func TestAConfigBrokenWhileTheAppRuns(t *testing.T) {
	root := t.TempDir()
	paths, dir, _ := custom(t, root)
	r := startApp(t, root)
	if err := r.change(func(s *config.Settings) { s.LLM.TurnMaxRequests = 7 }); err != nil {
		t.Fatal(err)
	}
	broken := folderLine(dir) + "llm:\n  max_parallel_calls: 3\nui:\n  theme: 'x\n"
	write(t, paths.Settings, broken)
	for _, theme := range []string{"dark", "light"} {
		if err := r.change(func(s *config.Settings) { s.UI.Theme = theme }); err != nil {
			t.Fatal(err)
		}
		if s := r.live.Get(); s.UI.Theme != theme || s.LLM.TurnMaxRequests != 7 || s.DataFolder != dir {
			t.Errorf("in use: %s, %d, %s", s.UI.Theme, s.LLM.TurnMaxRequests, s.DataFolder)
		}
		if got := r.problems(); !strings.Contains(got, "config.yaml:5: ") || !strings.Contains(got, "config.yaml.broken") || !strings.Contains(got, "the settings in use were saved") {
			t.Errorf("Settings says:\n%s", got)
		}
	}
	r.has("turn_max_requests: 7")
	if got := read(t, paths.Settings+".broken"); got != broken {
		t.Errorf("the copy has:\n%s", got)
	}
	r.stop()
	r = startApp(t, root)
	defer r.stop()
	if r.problems() != "" || r.moved != nil {
		t.Errorf("next start: %s, %+v", r.problems(), r.moved)
	}
}

// A file that couldn't be read at the start and is repaired while the app
// runs counts from the next save: its settings stay and apply.
func TestTheSettingsOfARepairedConfigApply(t *testing.T) {
	root := t.TempDir()
	paths, dir, ps := custom(t, root)
	write(t, paths.Settings, folderLine(dir)+"llm:\n  turn_max_requests: '7\n")
	r := startApp(t, root)
	defer r.stop()
	repaired := folderLine(dir) + "llm:\n  turn_max_requests: 7\n  providers:\n    b: {kind: gemini, models: [{id: g}]}\nmcp: read\n"
	write(t, paths.Settings, repaired)
	if err := r.change(dark); err != nil {
		t.Fatal(err)
	}
	if s := r.live.Get(); s.LLM.TurnMaxRequests != 7 || s.LLM.Providers["b"].Kind != "gemini" || !s.MCPOn() || s.MCPAsk != config.MCPAskNever || s.Approvals.DefaultLevel != "standard" || s.UI.Theme != "dark" {
		t.Errorf("in use: %+v", s)
	}
	r.has("turn_max_requests: 7", "b: {kind: gemini", "mcp: read", "theme: dark")
	if r.problems() != "" {
		t.Errorf("Settings says %s", r.problems())
	}
	r.in(dir, ps...)
}

// With a key there twice a save is refused, with what to do, at the start
// and when it is written while the app runs. The settings in use stay.
func TestAKeyTwiceRefusesTheSave(t *testing.T) {
	root := t.TempDir()
	paths, dir, ps := custom(t, root)
	r := startApp(t, root)
	if err := r.change(func(s *config.Settings) { s.LLM.TurnMaxRequests = 7 }); err != nil {
		t.Fatal(err)
	}
	text := folderLine(dir) + "ui:\n  theme: light\nllm:\n  turn_max_requests: 9\nui:\n  theme: system\n"
	write(t, paths.Settings, text)
	r.refused(r.change(dark), text, `line 6: "ui"`)
	if s := r.live.Get(); s.LLM.TurnMaxRequests != 7 || s.UI.Theme == "dark" {
		t.Errorf("in use: %d, %s", s.LLM.TurnMaxRequests, s.UI.Theme)
	}
	r.stop()
	r = startApp(t, root)
	defer r.stop()
	r.refused(r.change(dark), text, `line 6: "ui"`)
	if got := r.problems(); !strings.Contains(got, "can't be saved") || r.moved != nil {
		t.Errorf("Settings says %s; moved %+v", got, r.moved)
	}
	r.in(dir, ps...)
	// One of the two removed while the app runs.
	write(t, paths.Settings, strings.Replace(text, "ui:\n  theme: light\n", "", 1))
	if err := r.change(dark); err != nil {
		t.Fatal(err)
	}
	if s := r.live.Get(); s.LLM.TurnMaxRequests != 9 || s.UI.Theme != "dark" || r.problems() != "" {
		t.Errorf("repaired: %d, %s, %s", s.LLM.TurnMaxRequests, s.UI.Theme, r.problems())
	}
}

// A project kept from other apps by an mcp_off that can't be read stays
// out of reach: at the start, after a save, and when MCP is turned on
// (TASK-102).
func TestAnUnreadableMCPOffKeepsTheProjectPrivate(t *testing.T) {
	e, pid := mcpEnv(t)
	if r := mcpCall(e, "test", "project_card", `{}`); r.IsError {
		t.Fatalf("before: %s", r.Text())
	}
	line := "mcp_off: " + string(pid) + " # Coins"
	write(t, e.paths.Settings, "mcp: change\n"+line+"\n")
	private := func(when string) {
		t.Helper()
		for _, args := range []string{`{}`, `{"project":"` + string(pid) + `"}`} {
			if r := mcpCall(e, "test", "project_card", args); !r.IsError || strings.Contains(r.Text(), "prices") {
				t.Errorf("%s: %s", when, r.Text())
			}
		}
	}
	for _, theme := range []string{"dark", "light"} {
		if _, _, err := e.settings.update(func(s *config.Settings) error { s.UI.Theme = theme; return nil }); err != nil {
			t.Fatal(err)
		}
		private("after a save")
		if got := read(t, e.paths.Settings); !strings.HasPrefix(got, "mcp: change\n"+line+"\n") || !strings.Contains(got, "theme: "+theme) {
			t.Errorf("saved:\n%s", got)
		}
	}
	for name, fn := range map[string]func(*config.Settings){
		"MCP on":       func(s *config.Settings) { s.MCP = config.MCPModeRead },
		"another kept": func(s *config.Settings) { s.MCPOff = []string{id.New()} },
	} {
		v, err := e.svc.Settings.Get(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		next := v.Settings
		fn(&next)
		_, err = e.svc.Settings.SaveChanges(context.Background(), v.Settings, next)
		if uiErr(t, err, KindInvalid); !strings.Contains(err.Error(), "mcp_off") {
			t.Errorf("%s: %v", name, err)
		}
		private(name)
	}
	// Corrected, it counts with the next save.
	write(t, e.paths.Settings, "mcp: change\nmcp_off: ["+string(pid)+"]\n")
	if _, _, err := e.settings.update(func(s *config.Settings) error { s.UI.Theme = "dark"; return nil }); err != nil {
		t.Fatal(err)
	}
	private("corrected")
	if s := e.settings.Get(); !s.MCPOn() || s.MCPProjectOn(string(pid)) {
		t.Errorf("corrected: %q, %v", s.MCP, s.MCPOff)
	}
}

// A start with a broken file that keeps a project from other apps: the
// settings saved then don't open it, not even with MCP turned on.
func TestABrokenConfigDoesNotOpenAPrivateProject(t *testing.T) {
	root := t.TempDir()
	paths, dir, ps := custom(t, root)
	write(t, paths.Settings, folderLine(dir)+"mcp: change\nmcp_off: ["+string(ps[0])+"]\nui:\n  theme: 'x\n")
	r := startApp(t, root)
	if err := r.change(dark); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		text := read(t, paths.Settings)
		r.refused(r.change(func(s *config.Settings) { s.MCP = config.MCPModeChange }), text, "mcp_off")
		if s := r.live.Get(); s.MCPOn() || s.MCPProjectOn(string(ps[0])) || !strings.Contains(r.problems(), "mcp_off") {
			t.Errorf("mcp %q; Settings says %s", s.MCP, r.problems())
		}
		r.stop()
		r = startApp(t, root)
	}
	r.stop()
}
