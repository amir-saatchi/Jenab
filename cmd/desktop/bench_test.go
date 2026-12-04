//go:build bench

package main

import (
	"net/http"
	"net/http/httptest"
	"slices"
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

// TestBenchAuth: every route answers only a request with the run's
// token; one without it, or with another, gets 401 and reaches nothing
// (P3-13 review).
func TestBenchAuth(t *testing.T) {
	reached := 0
	mux := http.NewServeMux()
	for _, route := range []string{"GET /state", "POST /send", "POST /quit", "POST /click", "POST /type"} {
		mux.HandleFunc(route, func(w http.ResponseWriter, r *http.Request) { reached++ })
	}
	h := benchAuth("s3cret", mux)
	for _, path := range []string{"/state", "/send", "/quit", "/click", "/type"} {
		method := "POST"
		if path == "/state" {
			method = "GET"
		}
		for token, want := range map[string]int{"": http.StatusUnauthorized, "wrong": http.StatusUnauthorized, "s3cret": http.StatusOK} {
			req := httptest.NewRequest(method, path, nil)
			if token != "" {
				req.Header.Set(benchTokenHeader, token)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != want {
				t.Errorf("%s %s with token %q: %d, want %d", method, path, token, rec.Code, want)
			}
		}
	}
	if reached != 5 {
		t.Errorf("the routes were reached %d times, want 5", reached)
	}
	// No token set: nothing is served.
	rec := httptest.NewRecorder()
	benchAuth("", mux).ServeHTTP(rec, httptest.NewRequest("GET", "/state", nil))
	if rec.Code != http.StatusUnauthorized || reached != 5 {
		t.Errorf("an empty token served: %d, reached %d", rec.Code, reached)
	}
}

// TestClickPoint: a point inside the window is scaled to pixels; one
// that isn't a number or lies outside the window is refused, never sent
// wrapped (P3-13 review).
func TestClickPoint(t *testing.T) {
	pt, err := clickPoint("100", "40.5", 1.25, 1600, 1000)
	if err != nil || pt != uintptr(125)|uintptr(50)<<16 {
		t.Fatalf("clickPoint = %#x, %v", pt, err)
	}
	if pt, err := clickPoint("1279.9", "799.9", 1.25, 1600, 1000); err != nil || pt != uintptr(1599)|uintptr(999)<<16 {
		t.Errorf("the last pixel: %#x, %v", pt, err)
	}
	for _, c := range [][2]string{{"", "1"}, {"x", "1"}, {"1", "NaN"}, {"Inf", "1"}, {"-1", "1"}, {"1", "-0.5"},
		{"1280", "1"}, {"1", "800"}, {"40000", "1"}, {"1e9", "1e9"}} {
		if _, err := clickPoint(c[0], c[1], 1.25, 1600, 1000); err == nil {
			t.Errorf("clickPoint(%q, %q) was accepted", c[0], c[1])
		}
	}
}

// TestCharUnits: a character above U+FFFF goes as its surrogate pair.
func TestCharUnits(t *testing.T) {
	got := charUnits("aب😀")
	want := []uint16{'a', 0x0628, 0xD83D, 0xDE00}
	if !slices.Equal(got, want) {
		t.Errorf("charUnits = %#x, want %#x", got, want)
	}
}
