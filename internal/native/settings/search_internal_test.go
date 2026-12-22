package settings

import "testing"

// An answer for a form that was closed, or replaced by a new one, is
// dropped (P4-05 review L5); a save still running keeps others off (round
// 2, N12).
func TestSearchPageGeneration(t *testing.T) {
	var p searchPage
	p.open("tavily", "")
	test, save := p.ask(false), p.ask(true)
	p.reset() // left Settings
	p.open("searxng", "http://127.0.0.1:8888")
	if p.busy || !p.saving {
		t.Errorf("a new form: %+v", p)
	}
	now := p.ask(false)
	if test() || !p.busy || !p.saving {
		t.Errorf("a late test: %+v", p)
	}
	if save() || !p.busy || p.saving || p.pick != "searxng" {
		t.Errorf("a late save: %+v", p)
	}
	if !now() || p.busy {
		t.Errorf("the open form's answer: %+v", p)
	}
}
