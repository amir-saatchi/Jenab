package state

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/uistate"
)

// The scenario runner's page steps write and read ui_state with
// internal/uistate, as the shell does (P3-13 review): a layout the runner
// writes is restored by the shell with its page and filter values, and
// one the shell saves reads back in the runner as the page docked.
func TestUIStateRoundTrip(t *testing.T) {
	// The runner's write, as its page step docks a page: DockPage, the
	// time used, Encode.
	var x uistate.Layout
	x.DockPage("bitcoin", json.RawMessage(`{"from":"2026-11-25"}`))
	x.Used = time.Now().UTC()
	js, err := x.Encode()
	if err != nil {
		t.Fatal(err)
	}
	fl := newFakeLayouts()
	fl.layouts["a"] = js
	s, _, _ := layoutStores(t, fl, time.Hour)
	a := ChatRef{"p1", "a"}
	same(t, s.Shell.Open[a], Docked{Kind: "page", Key: "bitcoin", Filters: `{"from":"2026-11-25"}`})
	same(t, s.lay.of[a].Tab, TabPages)
	same(t, s.lay.of[a].Used.Equal(x.Used), true)

	// The shell's save, as the user docks a page with filters; the
	// runner reads it with Decode and Page.
	b := show(s, "b")
	s.dockPage(b, "news", `{"q":"halving"}`, true)
	s.Close()
	got, err := uistate.Decode(fl.layout("b"))
	if err != nil {
		t.Fatalf("the shell's layout %q: %v", fl.layout("b"), err)
	}
	page, filters, ok := got.Page()
	if !ok || page != "news" || string(filters) != `{"q":"halving"}` {
		t.Errorf("the runner reads %q, %s, %v from %s", page, filters, ok, fl.layout("b"))
	}
	same(t, got.Tab, uistate.TabPages)
	if got.Used.IsZero() {
		t.Error("the shell saved no time used")
	}

	// Nothing docked: Page says so, and "" is no layout.
	if _, _, ok := (uistate.Layout{Tab: uistate.TabFiles}).Page(); ok {
		t.Error("a layout with no dock has a page")
	}
	if _, _, ok := (uistate.Layout{Dock: &uistate.Dock{Kind: "file", Key: "a.md"}}).Page(); ok {
		t.Error("a docked file is a page")
	}
	if _, err := uistate.Decode(""); err == nil {
		t.Error(`"" decoded as a layout`)
	}
}
