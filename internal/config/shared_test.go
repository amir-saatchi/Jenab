package config

import (
	"os"
	"strings"
	"testing"
)

// A value two settings share in config.yaml, as &u and *u or <<, changes
// only for the one the user changed: another provider keeps its address, so
// its key doesn't go to the new host.
func TestASharedValueChangesOnlyWhereChosen(t *testing.T) {
	const one, two = "https://one.test/v1", "https://two.test/v1"
	g := []string{"llm", "providers", "g", "base_url"}
	address := func(s *Settings) { p := s.LLM.Providers["g"]; p.BaseURL = two; s.LLM.Providers["g"] = p }
	for name, c := range map[string]struct {
		text   string
		change func(*Settings)
		chosen []string
		want   func(Settings) bool
		keep   string // a line that stays
	}{
		"address": {
			"llm:\n  providers:\n    g:\n      kind: openai_compatible\n      base_url: &u " + one + "\n    h:\n      kind: openai_compatible\n      base_url: *u # mine\n",
			address, g, func(s Settings) bool {
				return s.LLM.Providers["g"].BaseURL == two && s.LLM.Providers["h"].BaseURL == one
			}, "# mine",
		},
		"rejected entry": {
			"llm:\n  providers:\n    g: {kind: anthropc, base_url: &u " + one + "}\n    h: {kind: openai_compatible, base_url: *u}\n",
			func(s *Settings) {
				s.LLM.Providers["g"] = ProviderSettings{Kind: "openai_compatible", BaseURL: two}
			}, g[:3], func(s Settings) bool {
				return s.LLM.Providers["g"].BaseURL == two && s.LLM.Providers["h"].BaseURL == one
			}, "",
		},
		"shared block": {
			"llm:\n  providers:\n    g: &g\n      kind: openai_compatible\n      base_url: " + one + "\n    h:\n      <<: *g\n      other: 1\n",
			address, g, func(s Settings) bool {
				return s.LLM.Providers["g"].BaseURL == two && s.LLM.Providers["h"].BaseURL == one
			}, "other: 1",
		},
		"block with an address of its own": {
			"llm:\n  providers:\n    g: &g\n      kind: openai_compatible\n      base_url: " + one + "\n    h:\n      <<: *g\n      base_url: https://three.test/v1\n",
			address, g, func(s Settings) bool {
				return s.LLM.Providers["g"].BaseURL == two && s.LLM.Providers["h"].BaseURL == "https://three.test/v1"
			}, "<<: *g",
		},
		"block that had no address": {
			"llm:\n  providers:\n    g: &g\n      kind: gemini\n    h:\n      <<: *g\n",
			address, g, func(s Settings) bool {
				h, ok := s.LLM.Providers["h"]
				return s.LLM.Providers["g"].BaseURL == two && ok && h.BaseURL == ""
			}, "<<: *g",
		},
		"history": {
			"scheduler:\n  run_preview_days: &d 300\n  run_keep_days: *d\n",
			func(s *Settings) { s.Scheduler.RunPreviewDays = 7 }, []string{"scheduler", "run_preview_days"},
			func(s Settings) bool { return s.Scheduler.RunPreviewDays == 7 && s.Scheduler.RunKeepDays == 300 }, "",
		},
		"nothing shared changes": {
			"scheduler:\n  run_preview_days: &d 300\n  run_keep_days: *d\n",
			func(s *Settings) { s.UI.Theme = "dark" }, []string{"ui", "theme"},
			func(s Settings) bool {
				return s.UI.Theme == "dark" && s.Scheduler.RunPreviewDays == 300 && s.Scheduler.RunKeepDays == 300
			}, "run_keep_days: *d",
		},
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
			c.change(&s)
			if err := f.Save(s, c.chosen); err != nil {
				t.Fatal(err)
			}
			b, _ := os.ReadFile(path)
			got, _, err := LoadSettings(path)
			if err != nil || !c.want(got) || !strings.Contains(string(b), c.keep) {
				t.Errorf("err = %v, saved:\n%s", err, b)
			}
		})
	}
}
