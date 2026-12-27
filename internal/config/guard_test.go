package config

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/amir-saatchi/jenab/internal/id"
)

// said is every problem as Settings lists it.
func said(ps []Problem) string {
	var out []string
	for _, p := range ps {
		out = append(out, p.String())
	}
	return strings.Join(out, "\n")
}

// themed loads the file at path, changes the theme and saves, as a click
// on another setting does.
func themed(t *testing.T, path string) (Settings, error) {
	t.Helper()
	s, _, err := LoadSettings(path)
	if err != nil {
		t.Fatal(err)
	}
	s.UI.Theme = "light"
	return s, SaveSettings(path, s)
}

// mcp_ask and approvals.default_level guard access: one that is there and
// can't be used is the strictest, not the default. One that is missing is
// the default (TASK-102).
func TestAPermissionInDoubtIsStrict(t *testing.T) {
	for _, c := range []struct{ text, ask, level, says string }{
		{"mcp: change\nmcp_ask: allways\n", MCPAskEvery, "standard", `"allways" is not one of`},
		{"mcp: change\nmcp_ask: [always]\n", MCPAskEvery, "standard", "mcp_ask: it can't be read"},
		{"mcp: change\nmcp_ask:\n", MCPAskEvery, "standard", "mcp_ask: it has no value"},
		{"mcp: change\nmcp_ask: ''\n", MCPAskEvery, "standard", "mcp_ask"},
		{"mcp: change\nmcp_aks: always\n", MCPAskEvery, "standard", `"mcp_aks" on line 2`},
		{"mcp: change\nMCP_ASK: always\n", MCPAskEvery, "standard", `"MCP_ASK" on line 2`},
		{"x: &m {mcp_ask: [always]}\n<<: *m\nmcp: change\n", MCPAskEvery, "standard", "mcp_ask: it can't be read"},
		{"mcp: change\nmcp_ask: always\n", MCPAskAlways, "standard", ""},
		{"mcp: change\n", MCPAskNever, "standard", ""},
		{"approvals:\n  default_level: strickt\n", MCPAskNever, "strict", `"strickt" is not one of`},
		{"approvals:\n  default_level: {a: b}\n", MCPAskNever, "strict", "it can't be read"},
		{"approvals: strict\n", MCPAskNever, "strict", "it can't be read"},
		{"approvals:\n  default_levle: strict\n", MCPAskNever, "strict", `"approvals.default_levle" on line 2`},
		{"aprovals:\n  default_level: strict\n", MCPAskNever, "strict", `"aprovals" on line 1`},
		{"default_level: strict\n", MCPAskNever, "strict", `"default_level" on line 1`}, // not indented
		{"approvals:\n  default_level: auto\n", MCPAskNever, "auto", ""},
		{"approvals:\n", MCPAskNever, "standard", ""},
	} {
		s, probs, err := ParseSettings([]byte(c.text))
		if err != nil || s.MCPAsk != c.ask || s.Approvals.DefaultLevel != c.level {
			t.Errorf("%q: ask %q, level %q, %v", c.text, s.MCPAsk, s.Approvals.DefaultLevel, err)
		}
		if got := said(probs); !strings.Contains(got, c.says) || c.says != "" && (!strings.Contains(got, "strictest") || strings.Contains(got, "mcp_ask") && strings.Contains(got, "the default is used")) {
			t.Errorf("%q: Settings says:\n%s", c.text, got)
		} else if c.says == "" && got != "" {
			t.Errorf("%q: Settings says:\n%s", c.text, got)
		}
	}
}

// An mcp_off that can't be read could name any project: other apps are off
// until it is corrected, and a save keeps the line (TASK-102).
func TestAnUnreadableMCPOffTurnsMCPOff(t *testing.T) {
	p := id.New()
	for _, c := range []struct{ off, says string }{
		{"mcp_off: " + p, "it can't be read"},
		{"mcp_off: {" + p + ": true}", "it can't be read"},
		{"mcp_off: [" + p + ", [x]]", "it can't be read"},
		{"mcp_off:\n  - " + p + "\n  - a: b", "it can't be read"},
		{"mcp_off:", "it has no value"},
		{"mcp_off: ~", "it has no value"},
		{"mcp_off: [Coins]", `"Coins" is not a project's ID`},
		{"mcp_off: [" + p[1:] + "]", "is not a project's ID"},
		{"mcp_off: [~]", "is not a project's ID"},
		{"mcp_of: [" + p + "]", `"mcp_of" on line 2`},
		{"mcp-off: [" + p + "]", `"mcp-off" on line 2`},
		{"mcp_off: []\nmcp_offf: [" + p + "]", `"mcp_offf" on line 3`},
		{"x: &m {mcp_off: " + p + "}\n<<: *m", "it can't be read"},
	} {
		text := "mcp: change\n" + c.off + "\nui:\n  theme: dark\n"
		path := writeConfig(t, text)
		for range 3 { // the first load, and after each of two saves
			s, probs, err := LoadSettings(path)
			if err != nil || s.MCPOn() || s.MCPProjectOn(p) {
				t.Errorf("%q: mcp %q, project on %v, %v", c.off, s.MCP, s.MCPProjectOn(p), err)
			}
			if got := said(probs); !strings.Contains(got, c.says) || !strings.Contains(got, "other apps (MCP) are off until") || strings.Contains(got, "the default is used") {
				t.Errorf("%q: Settings says:\n%s", c.off, got)
			}
			if _, err := themed(t, path); err != nil {
				t.Fatal(err)
			}
			b, _ := os.ReadFile(path)
			if got := string(b); !strings.HasPrefix(got, "mcp: change\n") || !strings.Contains(got, "theme: light") ||
				!strings.Contains(got, strings.Split(c.off, "\n")[0]) || strings.Count(got, "\nmcp_off:") != strings.Count("\n"+c.off, "\nmcp_off:") {
				t.Errorf("%q saved as:\n%s", c.off, got)
			}
		}
		// Corrected, the file says what it says.
		if err := os.WriteFile(path, []byte("mcp: change\nmcp_off: ["+p+"]\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if s, probs, _ := LoadSettings(path); !s.MCPOn() || s.MCPProjectOn(p) || !s.MCPProjectOn(id.New()) || len(probs) != 0 {
			t.Errorf("corrected: %q, %v", s.MCP, probs)
		}
	}
	// The old switch doesn't open what mcp_off can't tell either.
	if s, _, _ := ParseSettings([]byte("mcp_server: true\nmcp_off: " + p + "\n")); s.MCPOn() {
		t.Errorf("with mcp_server: %q", s.MCP)
	}
	if s, probs, _ := ParseSettings([]byte("mcp: change\nmcp_off: []\n")); !s.MCPOn() || len(probs) != 0 {
		t.Errorf("an empty list: %q, %v", s.MCP, probs)
	}
}

// How long history is kept has a maximum, and a value that can't be used
// is that maximum: nothing is deleted on a doubt (TASK-102).
func TestRetentionInDoubtKeepsEverything(t *testing.T) {
	for _, c := range []struct {
		value string
		want  int
		says  string
	}{
		{" 30", 30, ""},
		{" 36500", MaxKeepDays, ""},
		{" 36501", MaxKeepDays, "36501 is above 36500"},
		{" 106752", MaxKeepDays, "is above"}, // the first to overflow
		{" 200000", MaxKeepDays, "is above"},
		{" 213504", MaxKeepDays, "is above"}, // overflows to a short time
		{" 99999999999999999999", MaxKeepDays, "it can't be read"},
		{" 0", MaxKeepDays, "0 is below 1"},
		{" -1", MaxKeepDays, "-1 is below 1"},
		{" forever", MaxKeepDays, "it can't be read"},
		{" 3650 days", MaxKeepDays, "it can't be read"},
		{" [3650]", MaxKeepDays, "it can't be read"},
		{"", MaxKeepDays, "it has no value"},
	} {
		for _, key := range []string{"run_keep_days", "run_preview_days"} {
			text := "scheduler:\n  " + key + ":" + c.value + "\n"
			path := writeConfig(t, text)
			for range 2 {
				s, probs, err := LoadSettings(path)
				previews, runs := s.Scheduler.Keep()
				got, days := runs, s.Scheduler.RunKeepDays
				if key == "run_preview_days" {
					got, days = previews, s.Scheduler.RunPreviewDays
				}
				if err != nil || days != c.want || got != time.Duration(c.want)*24*time.Hour || previews <= 0 || runs <= 0 {
					t.Errorf("%q: %d days, %v and %v, %v", text, days, previews, runs, err)
				}
				if said := said(probs); !strings.Contains(said, c.says) || strings.Contains(said, "default") || (c.says == "") != (said == "") {
					t.Errorf("%q: Settings says:\n%s", text, said)
				}
				// A save of another setting leaves the user's value.
				if _, err := themed(t, path); err != nil {
					t.Fatal(err)
				}
				if b, _ := os.ReadFile(path); !strings.HasPrefix(string(b), text) {
					t.Errorf("%q saved as:\n%s", text, b)
				}
			}
		}
	}
	// What holds it can't be read, or its name has a typo.
	for _, text := range []string{
		"scheduler: 3650\n",
		"scheduler:\n  run_keep_days: 3650\n  run_preview_days: 3650\n  paused: true\n  paused: true\n",
		"schedular:\n  run_keep_days: 3650\n",
		"scheduler:\n  run_keep_day: 3650\n  run_preview_day: 3650\n",
		"run_keep_days: 3650\nrun_preview_days: 3650\n",
	} {
		s, probs, err := ParseSettings([]byte(text))
		if previews, runs := s.Scheduler.Keep(); err != nil || previews < 3650*24*time.Hour || runs < 3650*24*time.Hour || len(probs) == 0 {
			t.Errorf("%q: %v and %v, %v, %v", text, previews, runs, probs, err)
		}
	}
	// Settings that don't come from a file.
	for _, days := range []int{200000, 213504} {
		if previews, runs := (SchedulerSettings{RunPreviewDays: days, RunKeepDays: days}).Keep(); previews != MaxKeepDays*24*time.Hour || runs != previews {
			t.Errorf("%d days: %v and %v", days, previews, runs)
		}
	}
}

// A list of allowed types that can't be read allows none, not the default
// ones, which may be more (TASK-102).
func TestUnreadableDownloadsAllowNothing(t *testing.T) {
	for _, text := range []string{
		"downloads:\n  allowed_mime: image/png\n",
		"downloads:\n  allowed_mime: [image/png, [text/csv]]\n",
		"downloads:\n  allowed_mime:\n",
		"downloads: [image/png]\n",
		"downloads:\n  allowed_mimes: [image/png]\n",
		"downloads:\n  allow_mime: [image/png]\n",
		"download:\n  allowed_mime: [image/png]\n",
	} {
		path := writeConfig(t, text)
		s, probs, err := LoadSettings(path)
		if err != nil || len(s.Downloads.AllowedMIME) != 0 || !strings.Contains(said(probs), "no file type is allowed") {
			t.Errorf("%q: %q, %v, %v", text, s.Downloads.AllowedMIME, probs, err)
		}
		if _, err := themed(t, path); err != nil {
			t.Fatal(err)
		}
		if b, _ := os.ReadFile(path); !strings.HasPrefix(string(b), text) {
			t.Errorf("%q saved as:\n%s", text, b)
		}
	}
	if s, _, _ := ParseSettings([]byte("downloads:\n")); !s.Downloads.Allows("image/png") {
		t.Error("without a list, not the default one")
	}
}

// A save leaves every value it couldn't use as the user wrote it, and
// writes the one the user chose.
func TestSaveKeepsValuesItCantUse(t *testing.T) {
	text := `context:
  history_max_tokens: lots # ask Sam
scheduler:
  resumed_at: yesterday
updates:
  mode: of # no updates
search:
  provider: searxng
  url: searx.test
`
	path := writeConfig(t, text)
	s, err := themed(t, path)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	for _, want := range []string{"history_max_tokens: lots # ask Sam", "resumed_at: yesterday", "mode: of # no updates", "provider: searxng", "url: searx.test", "theme: light"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("no %q in:\n%s", want, b)
		}
	}
	s.Updates.Mode = "off"
	if err := SaveSettings(path, s); err != nil {
		t.Fatal(err)
	}
	if b, _ = os.ReadFile(path); !strings.Contains(string(b), "mode: off # no updates") && !strings.Contains(string(b), `mode: "off" # no updates`) {
		t.Errorf("chosen:\n%s", b)
	}
}

// With a key there twice nobody can say which value counts, so a save is
// refused and the file stays (TASK-102).
func TestAKeyTwiceIsNotSavedOver(t *testing.T) {
	p := id.New()
	for _, c := range []struct{ text, says string }{
		{"ui: {}\nllm:\n  turn_max_requests: 7\nui:\n  theme: dark\n", `line 4: "ui"`},
		{"llm:\n  turn_max_requests: 7\n  turn_max_requests: 8\n", `line 3: "turn_max_requests"`},
		{"llm:\n  providers:\n    a: {kind: ollama}\n    a: {kind: gemini}\n", `line 4: "a"`},
		{"mcp_server: true\nui: {}\nui: {}\n", `line 3: "ui"`},
		{"mcp: change\nmcp_off: [" + p + "]\nmcp_off: []\n", `line 3: "mcp_off"`},
	} {
		path := writeConfig(t, c.text)
		s, probs, err := LoadSettings(path)
		if got := said(probs); err != nil || !strings.Contains(got, "already defined") || !strings.Contains(got, "can't be saved") {
			t.Errorf("%q: Settings says:\n%s\n%v", c.text, got, err)
		}
		if s.MCPOn() {
			t.Errorf("%q: mcp %q", c.text, s.MCP)
		}
		if migrated, err := MigrateSettings(path); migrated || err != nil {
			t.Errorf("%q: migrated %v, %v", c.text, migrated, err)
		}
		if _, err := themed(t, path); err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%q: %v", c.text, err)
		}
		if b, _ := os.ReadFile(path); string(b) != c.text {
			t.Errorf("%q is now:\n%s", c.text, b)
		}
	}
}

// A file that can't be parsed may ask for less than the defaults allow, so
// what guards access or deletes history is strict, and stays so in the file
// a save then writes. The projects it keeps from other apps aren't known:
// MCP stays off until the user lists them again (TASK-102).
func TestAFileThatCantBeParsedOpensNothing(t *testing.T) {
	p := id.New()
	for _, c := range []struct {
		off   string
		known bool
	}{
		{"", true}, {"mcp_off: []   # none\n", true}, {"mcp_off: [" + p + "]\n", false}, {"mcp_off:\n  - " + p + "\n", false}, {"mcp_off: [" + p + "\n", false}, {"mcp_off:\n  - " + p + "\n  - [\n", false}, {"mcp_off: " + p + "\n", false},
		{"mcp-off: [" + p + "]\n", false}, {"mpc_off: [" + p + "]\n", false}, {"McpOff: [" + p + "]\n", false}, {"mcp_offf: [" + p + "]\n", false},
		{"mcp_off [" + p + "]\n", false}, {"mcp_off: []\n- " + p + "\n", false}, {"x: {mcp_off: [" + p + "]}\n", false}, {"# mcp_off: [" + p + "]\n", true},
	} {
		path := writeConfig(t, "mcp: change\nmcp_ask: every\n"+c.off+"scheduler:\n  run_keep_days: 3650\nui:\n  theme: 'dark\n")
		s, probs := LoadSettingsOrDefaults(path)
		if !strings.Contains(said(probs), "strictest") {
			t.Errorf("Settings says %s", said(probs))
		}
		for range 2 {
			if _, runs := s.Scheduler.Keep(); runs < 3650*24*time.Hour || s.MCPAsk != MCPAskEvery || s.Approvals.DefaultLevel != "strict" || s.MCPOn() {
				t.Errorf("%q: %v, %q, %q, %q", c.off, runs, s.MCPAsk, s.Approvals.DefaultLevel, s.MCP)
			}
			s.MCP = MCPModeOff
			if err := SaveSettings(path, s); err != nil {
				t.Fatal(err)
			}
			s, probs, _ = LoadSettings(path)
			if s.MCPProjectOn(p) != c.known || strings.Contains(said(probs), "mcp_off") == c.known {
				t.Errorf("%q: project on %v, %s", c.off, s.MCPProjectOn(p), said(probs))
			}
		}
		// The user turns MCP on by hand.
		b, _ := os.ReadFile(path)
		if s, _, _ := ParseSettings([]byte(strings.Replace(string(b), "\nmcp: \"off\"", "\nmcp: change", 1))); s.MCPOn() != c.known {
			t.Errorf("%q: turned on: %q\n%s", c.off, s.MCP, b)
		}
	}
}

// Keys that aren't text, or aren't known, put nothing in doubt.
func TestOtherKeysPutNothingInDoubt(t *testing.T) {
	for _, text := range []string{
		"2027: x\nmcp: read\n", "true: x\nmcp: read\n", "~: x\nmcp: read\n", "1.5: x\nmcp: read\n",
		"mcp: read\nmcp_new: [a]\nscheduler:\n  7: x\n  run_max_age: 3\n",
		"mcp_off: &off []\nx: *off\nmcp: read\n",
	} {
		s, probs, err := ParseSettings([]byte(text))
		previews, runs := s.Scheduler.Keep()
		if err != nil || !s.MCPOn() || s.MCPAsk != MCPAskNever || s.Approvals.DefaultLevel != "standard" || previews != 90*24*time.Hour || runs != 365*24*time.Hour {
			t.Errorf("%q: %+v, %v, %v", text, s, probs, err)
		}
	}
}

// Settings that came through a merge key or an alias are judged as the
// decoder reads them, and a save leaves them alone.
func TestGuardsThroughAnAlias(t *testing.T) {
	p := id.New()
	text := "x: &m\n  mcp_ask: always\n  mcp_off: [" + p + "]\n<<: *m\nmcp: change\nscheduler: &s\n  run_keep_days: 3650\n"
	path := writeConfig(t, text)
	for range 2 {
		s, probs, err := LoadSettings(path)
		if err != nil || !s.MCPWrites() || s.MCPAsk != MCPAskAlways || s.MCPProjectOn(p) || s.Scheduler.RunKeepDays != 3650 {
			t.Errorf("%+v, %v, %v", s, probs, err)
		}
		if _, err := themed(t, path); err != nil {
			t.Fatal(err)
		}
	}
}

// Pause all in doubt is on, so that nothing starts, and says how to go on; a
// save keeps the line. A file without one isn't in doubt (TASK-102).
func TestPausedInDoubtIsPaused(t *testing.T) {
	for _, c := range []struct {
		text  string
		on    bool
		doubt bool
	}{
		{"scheduler:\n  paused: true\n", true, false},
		{"scheduler:\n  paused: false\n", false, false},
		{"scheduler:\n  paused: ture\n", true, true},
		{"scheduler:\n  paused:\n", true, true},
		{"scheduler:\n  paused: [true]\n", true, true},
		{"scheduler:\n  pasued: true\n", true, true},
		{"schedular:\n  paused: true\n", true, true},
		{"scheduler: paused\n", true, true},
		{"paused: true\n", true, true}, // not indented
		{"scheduler:\n  run_keep_days: 5\n", false, false},
		{"scheduler:\n", false, false},
		{"dev_tools: false\n", false, false},
	} {
		path := writeConfig(t, c.text)
		for range 2 {
			s, probs, err := LoadSettings(path)
			if err != nil || s.Scheduler.Paused != c.on {
				t.Errorf("%q: paused %v, %v", c.text, s.Scheduler.Paused, err)
			}
			if got := said(probs); strings.Contains(got, "scheduler.paused: ") != c.doubt || c.doubt && !strings.Contains(got, "Resume all") {
				t.Errorf("%q: Settings says:\n%s", c.text, got)
			}
			if _, err := themed(t, path); err != nil {
				t.Fatal(err)
			}
			if b, _ := os.ReadFile(path); !strings.HasPrefix(string(b), strings.TrimSuffix(c.text, "\n")) {
				t.Errorf("%q saved as:\n%s", c.text, b)
			}
		}
	}
	// A file that can't be parsed, or has a key twice.
	for text, on := range map[string]bool{
		"scheduler:\n  paused: true\n": true, "scheduler:\n  paused: ture\n": true, "scheduler:\n  pasued: true\n": true,
		"scheduler: {paused: true}\n": true, "scheduler:\n  paused true\n": true,
		"scheduler:\n  paused: false  # Pause all: no scheduled run starts\n": false, "": false,
	} {
		path := writeConfig(t, text+"ui:\n  theme: 'dark\n")
		s, probs := LoadSettingsOrDefaults(path)
		for range 2 {
			if s.Scheduler.Paused != on {
				t.Errorf("%q, broken: paused %v", text, s.Scheduler.Paused)
			}
			if err := SaveSettings(path, s); err != nil {
				t.Fatal(err)
			}
			if s.Scheduler.Paused && probs != nil && !strings.Contains(said(probs), "Resume all") {
				t.Errorf("%q, broken: Settings says:\n%s", text, said(probs))
			}
			s, _, _ = LoadSettings(path)
			probs = nil
		}
	}
	if s, probs, _ := ParseSettings([]byte("ui: {}\nui: {}\nscheduler:\n  paused: true\n")); !s.Scheduler.Paused || !strings.Contains(said(probs), "paused") {
		t.Errorf("a key twice: paused %v, %s", s.Scheduler.Paused, said(probs))
	}
}

// A problem with one setting hides none of another's, also on the same
// line (TASK-102).
func TestEveryProblemIsListed(t *testing.T) {
	for text, want := range map[string][]string{
		"scheduler:\n  run_keep_dayz: 5\n  max_parallel_runs: abc\n":                    {`"scheduler.run_keep_dayz" on line 2`, "`abc`"},
		"scheduler: {run_keep_days: x, max_parallel_runs: abc}\n":                       {"scheduler.run_keep_days: it can't be read", "`abc`"},
		"scheduler: {run_keep_days: x, run_preview_days: y, max_parallel_runs: x}\n":    {"scheduler.run_keep_days: it", "scheduler.run_preview_days: it", "`x`"},
		"{mcp_ask: [a], dev_tools: abc, mcp_off: 5, approvals: {default_level: [b]}}\n": {"mcp_ask: it", "`abc`", "mcp_off: it", "approvals.default_level: it"},
		"{data_folder: [a], dev_tools: abc}\n":                                          {"data_folder: ", "`abc`"},
	} {
		_, probs, err := ParseSettings([]byte(text))
		got := said(probs)
		for _, w := range want {
			if err != nil || !strings.Contains(got, w) {
				t.Errorf("%q: no %q, %v:\n%s", text, w, err, got)
			}
		}
		if n := strings.Count(got, "the default is used"); n != 1 {
			t.Errorf("%q: %d defaults:\n%s", text, n, got)
		}
	}
}

// A file that couldn't be read isn't said to be copied: nothing is wrong
// with it, and it counts once it can be read.
func TestAFileThatIsHeldIsNotCopied(t *testing.T) {
	s, probs := LoadSettingsOrDefaults(t.TempDir()) // a folder can't be read either
	if s.Downloads.Allows("image/png") {
		t.Error("downloads are allowed, though the file may restrict them")
	}
	if got := said(probs); strings.Contains(got, ".broken") || strings.Contains(got, "Fix it") || !strings.Contains(got, "another program") {
		t.Errorf("Settings says:\n%s", got)
	}
	_, probs = LoadSettingsOrDefaults(writeConfig(t, "ui: 'x\n"))
	if got := said(probs); !strings.Contains(got, "config.yaml.broken") {
		t.Errorf("Settings says:\n%s", got)
	}
}

// What the user chose is in the file as they chose it: a field it leaves
// out goes, at every level, also where the file's entry can't be used or
// gives the field another way. What they didn't choose stays as written,
// as do keys the app doesn't know (TASK-102).
func TestAChosenEntryKeepsNoOldField(t *testing.T) {
	gemini := ProviderSettings{Kind: "gemini", Models: []ModelSettings{{ID: "m"}}}
	g := func(p ProviderSettings) func(*Settings) {
		return func(s *Settings) { s.LLM.Providers = map[string]ProviderSettings{"g": p} }
	}
	entry := []string{"llm", "providers", "g"}
	field := func(names ...string) []string { return append(slices.Clone(entry), names...) }
	in := func(entry string) string { return "llm:\n  providers:\n    g:" + entry }
	const old = "https://old.test/v1"
	for name, c := range map[string]struct {
		text   string
		set    func(*Settings)
		chosen []string
		stay   []string // in the file
		gone   []string
	}{
		"rejected": {in("\n      kind: anthropc # mine\n      base_url: " + old + "\n      note: x\n      models: []\n"), g(gemini), entry,
			[]string{"kind: gemini # mine", "note: x"}, []string{old}},
		"rejected, a field chosen": {in(" {kind: anthropc, base_url: " + old + ", note: x}\n"), g(gemini), field("models"), []string{"note: x"}, []string{old}},
		"a merge key":              {"x: &d {base_url: " + old + "}\n" + in("\n      <<: *d\n      kind: anthropc\n"), g(gemini), entry, []string{old}, nil},
		"a merge key, in use":      {"x: &d {base_url: " + old + "}\n" + in("\n      <<: *d\n      kind: gemini\n"), g(gemini), field("base_url"), []string{old}, nil},
		"an alias":                 {"x: &d {kind: anthropc, base_url: " + old + "}\n" + in(" *d\n"), g(gemini), entry, []string{old}, nil},
		"an address of no use":     {in(" {kind: gemini, base_url: [" + old + "], models: [{id: m}]}\n"), g(gemini), entry, nil, []string{old}},
		"an address chosen": {in(" {kind: gemini, base_url: [" + old + "], models: [{id: m, context: lots}]}\n"),
			func(*Settings) {}, field("base_url"), []string{"context: lots"}, []string{old}},
		"the address not chosen": {in(" {kind: gemini, base_url: [" + old + "], models: [{id: m, context: lots}]}\n"),
			g(ProviderSettings{Kind: "openai", Models: []ModelSettings{{ID: "m"}}}), field("kind"), []string{"kind: openai", old, "context: lots"}, nil},
		"the models": {in(" {kind: gemini, base_url: [" + old + "], models: [{id: m, context: lots, note: x}]}\n"),
			g(gemini), field("models"), []string{old, "note: x"}, []string{"lots"}},
		"a model's merge key": {"x: &d {context: 9000}\n" + in("\n      kind: gemini\n      models:\n        - <<: *d\n          id: m\n"),
			g(gemini), field("models"), []string{"context: 9000"}, nil},
		"a single value for it": {in(" anthropc\n"), g(gemini), entry, nil, []string{"anthropc"}},
		"no value for it":       {in("\n"), g(gemini), entry, nil, nil},
		"providers of no use":   {"llm:\n  providers: g\n", g(gemini), entry, nil, []string{"providers: g\n"}},
		"no providers":          {"llm:\n", g(gemini), entry, nil, nil},
		"a map": {"llm:\n  models: {a: g/m, bad: [1]}\n", func(s *Settings) { s.LLM.Models = map[string]string{"b": "g/m"} },
			[]string{"llm", "models"}, []string{"b: g/m", "bad: [1]"}, []string{" a: g/m"}},
		"a map of no use": {"llm:\n  models: g/m\n", func(*Settings) {}, []string{"llm", "models"}, nil, []string{"g/m"}},
		"a group":         {"scheduler:\n  resumed_at: yesterday\n  note: x\n", func(*Settings) {}, []string{"scheduler"}, []string{"note: x"}, []string{"yesterday"}},
	} {
		t.Run(name, func(t *testing.T) {
			path := writeConfig(t, c.text)
			f, err := ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			s, _, err := f.Settings()
			if err != nil {
				t.Fatal(err)
			}
			c.set(&s)
			if err := f.Save(s, c.chosen); err != nil {
				t.Fatal(err)
			}
			b, _ := os.ReadFile(path)
			for _, want := range c.stay {
				if !strings.Contains(string(b), want) {
					t.Errorf("no %q in:\n%s", want, b)
				}
			}
			for _, gone := range c.gone {
				if strings.Contains(string(b), gone) {
					t.Errorf("still %q in:\n%s", gone, b)
				}
			}
			got, _, err := LoadSettings(path)
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(s.LLM, got.LLM); diff != "" {
				t.Errorf("in use afterwards (-want +got):\n%s\n%s", diff, b)
			}
		})
	}
}

// A value another place in the file uses isn't taken out from under it: not
// where the file couldn't be read afterwards, nor where the other place
// would get another value of that name.
func TestAValueUsedElsewhereIsNotTakenOut(t *testing.T) {
	const h = "    h: {kind: openai_compatible, base_url: *u}\n"
	for text, line := range map[string]int{
		"llm:\n  providers:\n    g: {kind: anthropc, base_url: &u https://a.test}\n" + h:                       4,
		"x: &u https://b.test\nllm:\n  providers:\n    g: {kind: anthropc, base_url: &u https://a.test}\n" + h: 5,
	} {
		path := writeConfig(t, text)
		f, err := ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		s, _, err := f.Settings()
		if err != nil {
			t.Fatal(err)
		}
		s.LLM.Providers["g"] = ProviderSettings{Kind: "gemini"}
		err = f.Save(s, []string{"llm", "providers", "g"})
		if ue, ok := errors.AsType[*UsedError](err); !ok || ue.Name != "u" || ue.Line != line {
			t.Errorf("err = %v, want one for u on line %d", err, line)
		}
		if b, _ := os.ReadFile(path); string(b) != text {
			t.Errorf("saved:\n%s", b)
		}
	}
}

// What Save leaves to the file stays as the file gives it: no empty line
// goes before a merge key's, and a group chosen whole doesn't take the line
// out.
func TestALineLeftToTheFileStays(t *testing.T) {
	path := writeConfig(t, "x: &d {data_folder: relative, mcp_off: Coins}\n<<: *d\nscheduler:\n  paused: ture\n")
	f, err := ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s, _, err := f.Settings()
	if err != nil || !s.DataFolderUnset || !s.MCPOffUnread || !s.Scheduler.PausedUnread {
		t.Fatalf("%+v, %v", s, err)
	}
	s.Scheduler.RunKeepDays = 9
	if err := f.Save(s, []string{"scheduler"}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	if got := string(b); strings.Contains(got, "\ndata_folder:") || strings.Contains(got, "\nmcp_off:") || !strings.Contains(got, "paused: ture") || !strings.Contains(got, "run_keep_days: 9\n") {
		t.Errorf("saved:\n%s", got)
	}
}

// Only a list that allows less is a restriction; any other keeps its order
// and text.
func TestOnlyFewerTypesAreARestriction(t *testing.T) {
	for _, c := range []struct{ own, other, want string }{
		{"image/* image/png", "image/* image/png", ""},
		{"image/png image/png", "image/png", ""},
		{"image/png image/*", "image/*", ""},
		{"text/csv image/PNG", "image/* text/*", ""},
		{"", "image/png", ""},
		{"image/*", "image/png", "image/png"},
		{"text/csv image/* image/png", "image/png text/csv", "text/csv image/png"},
		{"image/png", "", ""},
	} {
		s := Settings{Downloads: DownloadSettings{AllowedMIME: strings.Fields(c.own)}}
		less := c.want != "" || c.other == ""
		if !less {
			c.want = c.own
		}
		changed := s.Tighten(Settings{Downloads: DownloadSettings{AllowedMIME: strings.Fields(c.other)}}, "downloads.allowed_mime")
		if got := strings.Join(s.Downloads.AllowedMIME, " "); got != c.want || (len(changed) > 0) != less {
			t.Errorf("%q with %q: %q, changed %v", c.own, c.other, got, changed)
		}
	}
	// A list chosen as the file has it keeps its text.
	text := "downloads:\n  allowed_mime:\n    - image/png # pictures\n    - text/csv\n"
	path := writeConfig(t, text)
	f, err := ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s, _, _ := f.Settings()
	if err := f.Save(s, []string{"downloads", "allowed_mime"}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); !strings.HasPrefix(string(b), text) {
		t.Errorf("saved:\n%s", b)
	}
}

// Off for the doubt in mcp_off only, other apps come back once the line is
// corrected, so the problem says that.
func TestAnUnreadableMCPOffSaysWhatComesBack(t *testing.T) {
	for text, want := range map[string]string{
		"mcp: change\nmcp_off: x\n":      "mcp: change here applies again",
		"mcp: read\nmcp-off: [x]\n":      "mcp: read here applies again",
		"mcp_server: true\nmcp_off: x\n": "applies again",
		"mcp: off\nmcp_off: x\n":         "",
		"mcp: chnage\nmcp_off: x\n":      "",
		"mcp_off: x\n":                   "",
	} {
		_, probs, err := ParseSettings([]byte(text))
		got := said(probs)
		if err != nil || strings.Contains(got, "applies again") != (want != "") || !strings.Contains(got, want) || want != "" && !strings.Contains(got, "mcp: off") {
			t.Errorf("%q: Settings says:\n%s", text, got)
		}
	}
}
