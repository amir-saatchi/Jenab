//go:build bench

package main

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/native/state"
	"github.com/amir-saatchi/jenab/internal/view"
	"github.com/amir-saatchi/jenab/internal/viewrun"
)

// TestBenchUIWaitsForFn: a UI thread slower than uiWait fails the run,
// and ui doesn't return before fn has run, so fn never writes the
// caller's values after it went on (P3-12 review).
func TestBenchUIWaitsForFn(t *testing.T) {
	wait, stuck := uiWait, benchStuck
	t.Cleanup(func() { uiWait, benchStuck = wait, stuck })
	var called atomic.Int32
	uiWait = 10 * time.Millisecond
	benchStuck = func(time.Duration) { called.Add(1) }
	b := &bench{post: func(fn func()) { go func() { time.Sleep(100 * time.Millisecond); fn() }() }}
	wrote := 0
	b.ui(func() { wrote = 1 })
	if wrote != 1 {
		t.Fatal("ui returned before fn ran")
	}
	if called.Load() != 1 {
		t.Fatalf("a stuck UI thread was reported %d times", called.Load())
	}
	// In time, nothing is reported.
	b.post = func(fn func()) { go fn() }
	b.ui(func() { wrote = 2 })
	if wrote != 2 || called.Load() != 1 {
		t.Fatalf("a quick UI thread: wrote %d, reported %d", wrote, called.Load())
	}
}

// TestBenchPageFilled: a block that didn't run, failed or has a notice,
// or a form that can't be read, isn't filled, and says why at once
// (P3-12 review).
func TestBenchPageFilled(t *testing.T) {
	page := func(mod func(p *state.OpenPage)) *state.OpenPage {
		p := &state.OpenPage{Page: &view.Page{}, Blocks: map[string]*state.PageBlock{
			"0.0": {Place: "0.0", Block: &viewrun.Block{Type: "table"}},
			"1.0": {Place: "1.0", Block: &viewrun.Block{Type: "form"}, Form: &state.PageForm{}},
		}}
		if mod != nil {
			mod(p)
		}
		return p
	}
	if p := page(nil); !pageFilled(p) || pageFailed(p) != "" {
		t.Fatalf("a filled page: filled %v, failed %q", pageFilled(p), pageFailed(p))
	}
	for name, c := range map[string]struct {
		mod  func(p *state.OpenPage)
		fail string // in pageFailed's answer; "" while it waits
	}{
		"not run":     {func(p *state.OpenPage) { p.Blocks["0.0"].Block.Error = state.NotRun }, state.NotRun},
		"query error": {func(p *state.OpenPage) { p.Blocks["0.0"].Block.Error = "no such column: x" }, "no such column"},
		"notice":      {func(p *state.OpenPage) { p.Blocks["0.0"].Block.Notice = "Only the first 10,000 rows" }, "10,000"},
		"run error":   {func(p *state.OpenPage) { p.RunErr = "database is locked" }, "locked"},
		"form error":  {func(p *state.OpenPage) { p.Blocks["1.0"].Form.Err = "no view add_note" }, "add_note"},
		"loading":     {func(p *state.OpenPage) { p.Blocks["0.0"].Loading = true }, ""},
		"form loads":  {func(p *state.OpenPage) { p.Blocks["1.0"].Form.Loading = true }, ""},
		"no answer":   {func(p *state.OpenPage) { p.Blocks["0.0"].Block = nil }, ""},
	} {
		p := page(c.mod)
		if pageFilled(p) {
			t.Errorf("%s: filled", name)
		}
		if got := pageFailed(p); (c.fail == "") != (got == "") || !strings.Contains(got, c.fail) {
			t.Errorf("%s: failed %q, want %q", name, got, c.fail)
		}
	}
}
