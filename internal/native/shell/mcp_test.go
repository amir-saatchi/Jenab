package shell_test

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/app"
	jc "github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/native/kit"
	"github.com/amir-saatchi/jenab/internal/native/state"
)

// mcpAnswers keeps the answers given to the writes of other apps.
type mcpAnswers struct {
	state.MCPAPI
	mu  sync.Mutex
	got []string
}

func (m *mcpAnswers) Answer(_ context.Context, wid string, _ int, g jc.Grant, _ string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.got = append(m.got, wid+" "+string(g))
	return nil
}

func (m *mcpAnswers) all() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.got)
}

func write(wid, ask string) app.MCPApproval {
	return app.MCPApproval{ID: wid, ProjectName: "Demo", Client: "claude-code", Version: 1, Card: jc.Approval{Ask: ask,
		Options: []jc.ApprovalOption{{Label: "Allow once", Grant: jc.GrantOnce}, {Label: "Deny", Grant: jc.GrantDeny}}}}
}

// waiting is the shell on answers it keeps, with the clock of its window.
func waiting(t *testing.T) (*fixture, *mcpAnswers, func(ws ...app.MCPApproval)) {
	t.Helper()
	x := start(t, false)
	first := x.tt.Now()
	x.sh.Now = func() time.Time { return time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC).Add(x.tt.Now().Sub(first)) }
	api := &mcpAnswers{}
	x.st.MCP = state.NewMCP(api, x.loop.Post, x.st.Error)
	return x, api, func(ws ...app.MCPApproval) {
		x.st.MCP.Set(ws)
		x.tt.Frame()
	}
}

// told is how often the window says now that a click was ignored.
func told(x *fixture) int {
	n := 0
	for _, s := range x.tt.Texts() {
		if s == kit.MoveGuardText {
			n++
		}
	}
	return n
}

// TASK-109: what allows another app's write counts only on a card that was
// there, as it is, for 500 ms.
func TestAClickOnAnotherAppsCardCountsOnlyAtRest(t *testing.T) {
	x, api, set := waiting(t)
	// click wants the answers want in the end; the clock stands still.
	click := func(name, when string, want ...string) {
		t.Helper()
		if err := x.tt.Click(name); err != nil {
			t.Fatal(err)
		}
		if busy := len(x.st.MCP.Answering) > 0; busy != (len(want) > 0) {
			t.Fatalf("%s: a click on %s was sent: %v", when, name, busy)
		}
		if len(want) == 0 {
			if n := told(x); n != 1 {
				t.Errorf("%s: it says %d times that nothing was chosen, want once", when, n)
			}
			return
		}
		if !x.loop.Drain(func() bool { return len(x.st.MCP.Answering) == 0 }) {
			t.Fatal("the answer did not go in")
		}
		if got := api.all(); !slices.Equal(got, want) {
			t.Errorf("%s: answered %q, want %q", when, got, want)
		}
	}
	a, b := write("a", "Add a page?"), write("b", "Delete a page?")
	set(a, b)
	click("Allow once", "just shown")
	x.tt.Advance(499 * time.Millisecond)
	click("Allow once", "499 ms on")
	x.tt.Advance(time.Millisecond)
	click("Allow once", "500 ms on", "a once")

	set(b) // the next card takes its place
	click("Allow once", "just after the card before it")
	x.tt.Advance(500 * time.Millisecond)
	b.Version, b.Card.Ask = 2, "Delete all pages?"
	set(b)
	click("Allow once", "just changed")
	click("Deny", "just changed", "a once", "b deny")
}

// A key that answers one card and stays down answers no other: not the
// next card, which takes its place, once its button has the focus.
func TestAKeyHeldDownAnswersOneCardOfAnotherApp(t *testing.T) {
	for _, c := range []struct {
		name string
		key  kit.Key
	}{{"Enter", kit.KeyEnter}, {"Space", kit.KeySpace}} {
		t.Run(c.name, func(t *testing.T) {
			x, api, set := waiting(t)
			reach := func() {
				t.Helper()
				for range 60 {
					if x.tt.Focused("Allow once") {
						return
					}
					x.tt.Key(0, kit.KeyTab)
				}
				t.Fatal("Tab did not reach the button")
			}
			held := func() {
				for range 60 {
					x.tt.Advance(30 * time.Millisecond)
					x.tt.KeyRepeat(0, c.key)
				}
				x.tt.Frame()
			}
			answered := func(want ...string) {
				t.Helper()
				x.loop.Drain(func() bool { return len(x.st.MCP.Answering) == 0 })
				if got := api.all(); !slices.Equal(got, want) {
					t.Fatalf("answered %q, want %q", got, want)
				}
			}
			a, b := write("a", "Add a page?"), write("b", "Delete a page?")
			set(a, b)
			reach()
			x.tt.Advance(time.Second)
			x.tt.KeyDown(c.key)
			x.tt.Frame()
			answered("a once")
			set(b)
			reach()
			held()
			answered("a once")
			x.tt.KeyUp(c.key)
			x.tt.Frame()
			answered("a once")

			b.Version, b.Card.Ask = 2, "Delete all pages?" // changed in place
			set(b)
			x.tt.KeyDown(c.key)
			held()
			x.tt.KeyUp(c.key)
			x.tt.Frame()
			answered("a once")
			if n := told(x); n != 1 {
				t.Errorf("it says %d times that nothing was chosen, want once", n)
			}

			x.tt.Key(0, c.key)
			x.tt.Frame()
			answered("a once", "b once")
		})
	}
}
