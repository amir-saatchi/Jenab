package settings_test

import (
	"slices"
	"testing"

	"github.com/amir-saatchi/jenab/internal/app"
	"github.com/amir-saatchi/jenab/internal/native/kit"
	"github.com/amir-saatchi/jenab/internal/native/state"
)

// Settings › Search (SPEC 6.5): optional; a key is tested, then saved,
// and the provider can be removed.
func TestSearchProviderPage(t *testing.T) {
	both(t, func(t *testing.T, x *fixture) {
		x.set.Lock(func() { x.set.SearchKey = "tvly-right" })
		x.reveal("Set up a provider")
		shows(t, x.tt, "Optional. If you have a key for Tavily", "None")
		hides(t, x.tt, "Tavily key")
		x.click(t, "Set up a provider")
		shows(t, x.tt, "Tavily key", "Tested with one search, then stored in the OS keychain")
		// A wrong key: the error shows, nothing is saved.
		x.focus(t, "Tavily key")
		x.tt.Type("tvly-wrong")
		x.settle(nil)
		x.click(t, "Save")
		x.settle(nil)
		shows(t, x.tt, "Tavily refused the key. Check it and paste it again.")
		x.focus(t, "Tavily key")
		x.tt.Key(kit.Ctrl, kit.KeyA)
		x.tt.Type("tvly-right")
		x.settle(nil)
		x.click(t, "Test")
		x.settle(func() bool { return kit.Shows(x.tt, "It works: a test search found 3 results.") })
		x.click(t, "Save")
		var got app.SearchSetup
		x.settle(func() bool { x.set.Lock(func() { got = x.set.Search }); return got.Provider != "" })
		if got != (app.SearchSetup{Provider: "tavily", HasKey: true}) {
			t.Fatalf("saved %+v", got)
		}
		var forms []app.SearchForm
		x.set.Lock(func() { forms = slices.Clone(x.set.SearchForms) })
		if len(forms) != 3 || forms[2] != (app.SearchForm{Provider: "tavily", Key: "tvly-right"}) {
			t.Errorf("forms %+v", forms)
		}
		x.settle(nil)
		shows(t, x.tt, "Tavily, with its key in the OS keychain", "Change", "Remove")
		hides(t, x.tt, "Tavily key")
		x.click(t, "Remove")
		x.settle(func() bool { x.set.Lock(func() { got = x.set.Search }); return got.Provider == "" })
		x.settle(nil)
		shows(t, x.tt, "None", "Set up a provider")
		hides(t, x.tt, "Tavily key")
		// Cancel closes the form without a call.
		x.click(t, "Set up a provider")
		x.click(t, "Cancel")
		hides(t, x.tt, "Tavily key")
		x.set.Lock(func() { forms = slices.Clone(x.set.SearchForms) })
		if len(forms) != 3 {
			t.Errorf("cancel sent a form: %+v", forms)
		}
	})
}

// While a test runs, Cancel is off: the answer belongs to the open form
// (P4-05 review L5).
func TestSearchFormBusy(t *testing.T) {
	x := start(t, false, seed())
	hold := make(chan struct{})
	x.set.Lock(func() { x.set.HoldSearch = hold })
	x.reveal("Set up a provider")
	x.click(t, "Set up a provider")
	x.focus(t, "Tavily key")
	x.tt.Type("tvly-any")
	x.settle(nil)
	x.click(t, "Test")
	x.click(t, "Cancel")  // off: nothing happens
	x.click(t, "SearXNG") // off too: the result is Tavily's (round 2, N11)
	shows(t, x.tt, "Tavily key")
	hides(t, x.tt, "SearXNG address")
	close(hold)
	x.settle(func() bool { return kit.Shows(x.tt, "It works: a test search found 3 results.") })
	x.click(t, "Cancel")
	hides(t, x.tt, "Tavily key")
}

// A save whose answer comes after the user left Settings and opened the
// form again neither closes that form nor clears it, and until it comes no
// other save starts (review round 2, N2 and N12).
func TestSearchFormLateSave(t *testing.T) {
	for _, fails := range []bool{false, true} {
		x := start(t, false, seed())
		hold := make(chan struct{})
		x.set.Lock(func() {
			x.set.HoldSearch = hold
			if fails {
				x.set.SearchKey = "tvly-other"
			}
		})
		forms := func() (n int) { x.set.Lock(func() { n = len(x.set.SearchForms) }); return n }
		open := func(key string) {
			x.reveal("Set up a provider")
			x.click(t, "Set up a provider")
			x.focus(t, "Tavily key")
			x.tt.Type(key)
			x.settle(nil)
		}
		open("tvly-first")
		x.click(t, "Save")
		x.st.Nav.Go(state.Place{View: state.ViewChat, Project: x.project})
		x.settle(nil)
		x.open(state.Place{View: state.ViewSettings})
		open("tvly-second")
		x.click(t, "Save, working") // off while the first runs
		x.click(t, "Test")
		close(hold)
		x.settle(func() bool { return forms() > 0 })
		x.settle(func() bool { return !kit.Shows(x.tt, "Save, working") })
		shows(t, x.tt, "Tavily key")
		if n := forms(); n != 1 {
			t.Fatalf("fails %v: %d calls, want the first save only", fails, n)
		}
		// The form still has what was typed: its own save sends it.
		x.set.Lock(func() { x.set.SearchKey = "" })
		x.click(t, "Save")
		x.settle(func() bool { return forms() == 2 })
		x.settle(nil)
		var last app.SearchForm
		x.set.Lock(func() { last = x.set.SearchForms[len(x.set.SearchForms)-1] })
		if last.Key != "tvly-second" {
			t.Errorf("fails %v: saved %+v", fails, last)
		}
		hides(t, x.tt, "Tavily key")
	}
}
