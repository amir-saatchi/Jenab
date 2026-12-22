package settings

import (
	"strings"

	"github.com/amir-saatchi/jenab/internal/app"
	"github.com/amir-saatchi/jenab/internal/config"
	"github.com/amir-saatchi/jenab/internal/native/kit"
	"github.com/amir-saatchi/jenab/internal/native/settings/logic"
	"github.com/amir-saatchi/jenab/internal/native/state"
)

// searchPage is what Settings › Search has typed: the provider picked,
// Tavily's key (dropped once saved) and SearXNG's URL.
type searchPage struct {
	pick, key, url string
	busy           bool   // a call from this form runs
	result         string // the last test's result
	edit           bool   // the form is open
	// gen counts the forms opened; a call's answer for an earlier form,
	// such as one closed by leaving Settings, is dropped.
	gen int
	// saving is set while a save or removal runs, from any form: a second
	// one could finish first and be overridden, so reset and open keep it.
	saving bool
}

// reset closes the form and starts a new generation.
func (p *searchPage) reset() { *p = searchPage{gen: p.gen + 1, saving: p.saving} }

// open opens the form, in a new generation.
func (p *searchPage) open(pick, url string) {
	*p = searchPage{edit: true, pick: pick, url: url, gen: p.gen + 1, saving: p.saving}
}

// ask starts a call from the form as it is now. The function it returns
// ends the call, when its answer comes, and reports whether that form is
// still the one open; else the answer isn't for it. Call ask before the
// request, never in its callback.
func (p *searchPage) ask(save bool) (done func() bool) {
	gen := p.gen
	p.busy = true
	p.saving = p.saving || save
	return func() bool {
		if save {
			p.saving = false
		}
		if p.gen != gen {
			return false
		}
		p.busy = false
		return true
	}
}

func (p *searchPage) form() app.SearchForm {
	return app.SearchForm{Provider: p.pick, Key: strings.TrimSpace(p.key), URL: strings.TrimSpace(p.url)}
}

// searchProviderPage is Settings › Search (SPEC 6.5): an optional search
// provider, for users who have one. Without one, agents search keyless
// sources, read feeds, and use the browser with desktop control.
func (s *Screen) searchProviderPage(c *kit.Context) {
	pages := s.st.Pages
	kit.SettingsSection(c, "Search", logic.SearchIntro, func() {
		set := pages.Search
		if set == nil {
			kit.Spinner(c, "Reading the search settings")
			return
		}
		p := &s.search
		if set.Provider == "" && !p.edit {
			// Closed by default: most users have no provider and need none.
			kit.FactRow(c, "Provider", func() {
				kit.Muted(c, logic.SearchProviderLine(*set))
			}, func() {
				if kit.Button(c, "Set up a provider", kit.Outline).Height(32).PaddingX(12).Clicked() {
					p.open("", "")
				}
			})
			return
		}
		if set.Provider != "" && !p.edit {
			kit.FactRow(c, "Provider", func() {
				kit.Muted(c, logic.SearchProviderLine(*set))
			}, func() {
				kit.Row(c).Gap(8).Children(func() {
					if kit.Button(c, "Change", kit.Outline).Height(32).PaddingX(12).Clicked() {
						p.open(set.Provider, set.URL)
					}
					b := kit.Disable(kit.Button(c, "Remove", kit.Outline).Height(32).PaddingX(12), p.saving)
					if b.Clicked() && !p.saving {
						done := p.ask(true)
						pages.RemoveSearch(func(err error) {
							done()
							if err != nil {
								s.st.Error(err)
								return
							}
							s.st.Toasts = append(s.st.Toasts, state.Toast{Text: "The search provider was removed."})
						})
					}
				})
			})
			if set.Provider == config.SearchTavily && !set.HasKey {
				kit.Alert(c, kit.Red, "Tavily's key isn't in the keychain", "Paste it again with Change, or remove the provider.")
			}
			return
		}
		s.searchForm(c, set)
	})
}

func (s *Screen) searchForm(c *kit.Context, set *app.SearchSetup) {
	p, pages := &s.search, s.st.Pages
	if p.pick == "" {
		p.pick = config.SearchTavily
	}
	kit.Column(c).Gap(16).AlignItems(kit.Stretch).Children(func() {
		field(c, "Provider", func() {
			pick := p.pick
			choices := []kit.Choice{{Value: config.SearchTavily, Label: "Tavily"}, {Value: config.SearchSearXNG, Label: "SearXNG"}}
			// Not while a test runs: its result is for the provider picked.
			seg := kit.Disable(kit.Segmented(c, &pick, choices, "Provider"), p.busy)
			if seg.Changed() && !p.busy && pick != p.pick {
				// A key typed for one provider never goes to another.
				p.pick, p.key, p.result = pick, "", ""
			}
		})
		switch p.pick {
		case config.SearchTavily:
			field(c, "Tavily key", func() {
				kit.TextInput(c, &p.key, "Tavily key").Password()
				hint := "Tested with one search, then stored in the OS keychain"
				if set.Provider == config.SearchTavily && set.HasKey {
					hint = "Leave it empty to keep the saved key"
				}
				kit.Hint(c, hint)
			})
		case config.SearchSearXNG:
			field(c, "SearXNG address", func() {
				kit.TextInput(c, &p.url, "SearXNG address").Placeholder("http://127.0.0.1:8888").Direction(kit.LeftToRight)
				kit.Hint(c, logic.SearXNGHint)
			})
		}
		if p.result != "" {
			kit.Muted(c, p.result)
		}
		ready := !p.busy && !p.saving && logic.SearchFormReady(p.pick, p.key, p.url, set.Provider == config.SearchTavily && set.HasKey)
		kit.Row(c).Gap(8).Children(func() {
			test := kit.Disable(kit.Button(c, "Test", kit.Outline), !ready)
			if test.Clicked() && ready {
				p.result = ""
				done := p.ask(false)
				pages.TestSearch(p.form(), func(t app.SearchTest, err error) {
					here := done()
					if err != nil {
						s.st.Error(err)
						return
					}
					if here {
						p.result = logic.SearchTestText(t.Results)
					}
				})
			}
			save := kit.Disable(kit.Button(c, "Save", kit.Default), !ready)
			if p.busy || p.saving {
				save.Label("Save, working")
			}
			if save.Clicked() && ready {
				done := p.ask(true)
				pages.SetSearch(p.form(), func(err error) {
					here := done()
					if err != nil {
						s.st.Error(err)
						return
					}
					if here {
						p.reset()
					}
					s.st.Toasts = append(s.st.Toasts, state.Toast{Text: "The search provider was saved. Agents can search the web with it."})
				})
			}
			// Not while a call runs: its answer belongs to this form.
			cancel := kit.Disable(kit.Button(c, "Cancel", kit.Ghost), p.busy)
			if cancel.Clicked() && !p.busy {
				p.reset()
			}
		})
	})
}
