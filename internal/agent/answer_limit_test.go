package agent

import (
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/provider"
	"github.com/amir-saatchi/jenab/internal/provider/fake"
)

// endless is a stream that keeps sending text deltas within the stall
// timeout and never ends (TASK-089).
func endless(ev provider.Event) fake.Reply {
	evs := make([]provider.Event, 5000)
	for i := range evs {
		evs[i] = ev
	}
	return fake.Reply{Wait: 45 * time.Second, Events: evs, Hang: true}
}

// A turn whose answer streams past the limit stops once, with a notice
// that offers Retry, and isn't tried again.
func TestTurnAnswerTooLong(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t, t.TempDir(), "", testSettings())
		defer h.stop()
		c := h.newChat(chat.Chat{Title: "Prices"})
		h.fp.Push(endless(provider.Event{Kind: provider.EventDelta, PartKind: chat.PartText, Text: "and "}), fake.Text("not sent"))
		start := time.Now()
		h.turn(c.ID, "price?")
		if d, want := time.Since(start), 45*time.Second+provider.MaxAnswer; d != want {
			t.Errorf("stopped after %s, want %s", d, want)
		}
		if n := len(h.fp.Calls()); n != 1 || len(h.pub.retries()) != 0 {
			t.Errorf("%d requests, %d waits; want no retry", n, len(h.pub.retries()))
		}
		ms := h.messages(c.ID)
		n := ms[len(ms)-1].Parts[0].Notice
		if n == nil || n.Kind != chat.NoticeTurnFailed || !strings.Contains(n.Text, "p: the answer was cut: it was still streaming after 20m0s. Use Retry") {
			t.Fatalf("messages %q", texts(ms))
		}
		if got := texts(ms[:len(ms)-1]); !slices.Equal(got, []string{"user: price?"}) {
			t.Errorf("stored %q: the cut answer must leave nothing", got)
		}
	})
}

// A schema agent whose answer streams past the limit (qwen4's tool call
// in TASK-089) ends the call with an error the main agent reads, without
// trying the request again.
func TestSchemaAgentAnswerTooLong(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := schemaHarness(t)
		defer h.stop()
		c := h.newChat(chat.Chat{Title: "Prices"})
		h.fp.Push(schemaGoal("a prices table"), endless(provider.Event{Kind: provider.EventAlive}), read(fake.Text("sorry"), 5000))
		h.turn(c.ID, "make a prices table")
		res := schemaResult(t, h.messages(c.ID))
		if !res.IsError || !strings.Contains(res.Text, "the schema agent stopped on an error from p (its answer ran past the time limit): the answer was cut: it was still streaming after 20m0s") {
			t.Errorf("result %+v", res)
		}
		if n := len(h.fp.Calls()); n != 3 {
			t.Errorf("%d requests, want 3: the goal, the cut one, the answer", n)
		}
	})
}

// A turn that gives up after streams that stall every time ends with a
// notice, not quietly as if the user had stopped it: the stall cancels
// the request inside the Registry, which is not the caller's cancel.
func TestTurnGivesUpAfterStalls(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t, t.TempDir(), "", testSettings())
		defer h.stop()
		c := h.newChat(chat.Chat{Title: "Prices"})
		for range 10 {
			h.fp.Push(fake.Reply{Hang: true})
		}
		h.turn(c.ID, "price?")
		ms := h.messages(c.ID)
		n := ms[len(ms)-1].Parts[0].Notice
		if n == nil || n.Kind != chat.NoticeTurnFailed || !strings.Contains(n.Text, "p is not reachable; retried for") {
			t.Fatalf("messages %q", texts(ms))
		}
	})
}

// A memory refresh whose answer streams past the limit fails with its
// chip after one request: refreshTries is not spent on it.
func TestRefreshAnswerTooLong(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t, t.TempDir(), "", testSettings())
		defer h.stop()
		c := h.newChat(chat.Chat{Title: "Long"})
		h.addTurns(c.ID, 1, 1)
		before := len(h.fp.Calls())
		h.fp.Push(endless(provider.Event{Kind: provider.EventDelta, PartKind: chat.PartText, Text: "{"}), fake.Text("not sent"))
		h.refresh(c.ID, false)
		h.wait()
		chips := refreshChips(h.messages(c.ID))
		if len(chips) != 1 || !strings.HasPrefix(chips[0].Text, "Memory refresh failed, nothing was changed") || !strings.Contains(chips[0].Text, "still streaming after 20m0s") {
			t.Errorf("chips %+v", chips)
		}
		if n := len(h.fp.Calls()) - before; n != 1 {
			t.Errorf("%d requests, want 1", n)
		}
	})
}
