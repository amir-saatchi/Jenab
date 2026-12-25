package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/provider"
	"github.com/amir-saatchi/jenab/internal/provider/fake"
	"github.com/amir-saatchi/jenab/internal/tool"
)

// atOpen opens the project again after a restart, with replies for the
// turns that start by themselves, and returns their requests.
func (h *harness) atOpen(replies ...fake.Reply) []provider.Request {
	h.t.Helper()
	h.fp.Replace(replies...)
	n := len(h.fp.Calls())
	h.o.TasksAtOpen(h.pid)
	h.wait()
	return h.fp.Calls()[n:]
}

// lastNotice is the chat's last message as a notice; nil if it is none.
func (h *harness) lastNotice(c id.Chat) *chat.Notice {
	h.t.Helper()
	ms := h.messages(c)
	ps := ms[len(ms)-1].Parts
	return ps[len(ps)-1].Notice
}

// used is r with n output tokens.
func used(r fake.Reply, n int) fake.Reply {
	for i := range r.Events {
		if u := r.Events[i].Usage; u != nil {
			u.Output = n
		}
	}
	return r
}

// A finish turn goes on by itself once, over all restarts: one that the
// app's end cuts short again waits for the user and says so.
func TestFinishTurnGoesOnOnce(t *testing.T) {
	f := &fakeTasks{}
	root := t.TempDir()
	started, release := make(chan string, 1), make(chan struct{})
	open := func(pid id.Project) *harness { return taskHarness(t, root, pid, f, blocker(started, release)) }
	h := open("")
	defer func() { h.stop() }()
	c := h.newChat(chat.Chat{Title: "Prices"})
	h.fp.Push(startCall("a"), startCall("b"), fake.Text("both run"))
	h.turn(c.ID, "run both")
	f.end("a", "a finished")
	h.fp.Push(fake.ToolCall("b1", "block", struct{}{}))
	h.o.TaskEnded(h.pid, "a")
	<-started
	h.stop()

	h = open(h.pid)
	h.fp.Push(fake.ToolCall("b2", "block", struct{}{}))
	h.o.TasksAtOpen(h.pid)
	<-started // it goes on, and is cut short again
	h.stop()

	f.end("b", "b finished")
	for i := range 2 {
		h = open(h.pid)
		if got := h.atOpen(fake.Text("never sent")); len(got) != 0 {
			t.Errorf("open %d after it: %d requests", i+1, len(got))
		}
		if n := h.lastNotice(c.ID); n == nil || n.Kind != chat.NoticeTurnFailed || !strings.Contains(n.Text, "Retry") {
			t.Errorf("open %d after it: the chat doesn't say that it waits: %+v", i+1, n)
		}
		if i == 0 {
			h.stop()
		}
	}
	var says int
	for _, m := range h.messages(c.ID) {
		for _, p := range m.Parts {
			if p.Notice != nil && p.Notice.Kind == chat.NoticeTurnFailed {
				says++
			}
		}
	}
	if says != 1 {
		t.Errorf("the chat says %d times that it waits", says)
	}
	// Cut again after Retry, it says so once more, in words that still fit.
	h.fp.Replace(fake.ToolCall("b3", "block", struct{}{}))
	if err := h.o.Retry(context.Background(), h.pid, c.ID); err != nil {
		t.Fatal(err)
	}
	<-started
	h.stop()
	h = open(h.pid)
	if got := h.atOpen(fake.Text("never sent")); len(got) != 0 {
		t.Errorf("after a Retry that was cut: %d requests", len(got))
	}
	if n := h.lastNotice(c.ID); n == nil || n.Kind != chat.NoticeTurnFailed || !strings.Contains(n.Text, "the app closed during it again") {
		t.Errorf("after a Retry that was cut the chat says %+v", n)
	}
	// Retry goes on, and what ended meanwhile comes after it.
	h.fp.Replace(fake.Text("a is done"), fake.Text("b is done"))
	if err := h.o.Retry(context.Background(), h.pid, c.ID); err != nil {
		t.Fatal(err)
	}
	h.wait()
	for _, r := range h.fp.Calls() {
		validHistory(t, r.Messages)
	}
	wantNotices(t, "after Retry", h.finishNotices(c.ID), "2: [a finished]", "3: [b finished]")
}

// What a finish turn used before the app ended counts when it goes on, its
// subagents' part too, and one with nothing left waits for the user.
func TestFinishTurnGoesOnWithItsCaps(t *testing.T) {
	sub := tool.Func(tool.Spec{Name: "sub", Description: "Delegates.", Schema: json.RawMessage(`{"type": "object"}`)},
		func(ctx context.Context, env *tool.Env, _ struct{}) (tool.Result, error) {
			res, err := env.Subagent(ctx, tool.Subagent{Name: "helper", System: "Help.", Task: "help", Tools: []tool.Tool{echo()}})
			return tool.Result{Text: "helped: " + res.Text}, err
		})
	args := map[string]string{"text": "x"}
	for _, x := range []struct {
		name             string
		requests, tokens int
		replies          []fake.Reply // before the call that the app's end cuts short
		want             string       // the request that goes on: its output limit, * for one without tools
	}{
		{"some left", 8, 20000, []fake.Reply{used(fake.ToolCall("e", "echo", args), 9000)}, "6000"},
		{"the last request", 3, 20000, []fake.Reply{fake.ToolCall("e", "echo", args)}, "0*"},
		{"no request left", 2, 20000, []fake.Reply{fake.ToolCall("e", "echo", args)}, ""},
		{"few tokens left", 8, 20000, []fake.Reply{used(fake.ToolCall("e", "echo", args), 12500)}, "6500*"},
		{"no tokens left", 8, 20000, []fake.Reply{used(fake.ToolCall("e", "echo", args), 17000)}, ""},
		{"little of a low cap", 8, 4000, nil, "4000"},
		{"a low cap used up", 8, 1000, nil, ""},
		{"a subagent's requests", 5, 20000, []fake.Reply{fake.ToolCall("s", "sub", args), fake.ToolCall("e", "echo", args), fake.Text("helped")}, "0*"},
		{"a subagent's tokens", 8, 20000, []fake.Reply{used(fake.ToolCall("s", "sub", args), 0), used(fake.Text("helped"), 9000)}, "6000"},
	} {
		t.Run(x.name, func(t *testing.T) {
			f := &fakeTasks{}
			root := t.TempDir()
			started, release := make(chan string, 1), make(chan struct{})
			h := taskHarness(t, root, "", f, sub, echo(), blocker(started, release))
			defer func() { h.stop() }()
			c := h.newChat(chat.Chat{Title: "Prices"})
			h.fp.Push(startCall("a"), fake.Text("it runs"))
			h.turn(c.ID, "run it")
			f.end("a", "a finished")
			h.set.LLM.SystemTurnMaxTokens = 100000 // so the call that is cut short runs
			h.fp.Push(append(x.replies, used(fake.ToolCall("b", "block", struct{}{}), 1000))...)
			h.o.TaskEnded(h.pid, "a")
			<-started
			h.stop()

			h = taskHarness(t, root, h.pid, f, sub, echo(), blocker(started, release))
			h.set.LLM.SystemTurnMaxRequests, h.set.LLM.SystemTurnMaxTokens = x.requests, x.tokens
			var got []string
			for _, r := range h.atOpen(fake.Text("a is done")) {
				s := fmt.Sprint(r.MaxTokens)
				if r.ToolChoice == provider.ToolsNone {
					s += "*"
				}
				got = append(got, s)
			}
			if strings.Join(got, " ") != x.want {
				t.Errorf("requests %q, want %q", got, x.want)
			}
			if n := h.lastNotice(c.ID); (n != nil && n.Kind == chat.NoticeTurnFailed) != (x.want == "") {
				t.Errorf("the chat ends with %+v", n)
			}
		})
	}
}

// A finish turn's last answer can have a call, which isn't run: with text
// it is an answer, and the turn has ended.
func TestFinishTurnEndedWithCall(t *testing.T) {
	f := &fakeTasks{}
	root := t.TempDir()
	h := taskHarness(t, root, "", f, echo())
	defer func() { h.stop() }()
	c := h.newChat(chat.Chat{Title: "Prices"})
	h.fp.Push(startCall("a"), fake.Text("it runs"))
	h.turn(c.ID, "run it")
	f.end("a", "a finished")
	h.set.LLM.SystemTurnMaxRequests = 2
	last := toolCalls(oneCall("e2", "echo", map[string]string{"text": "y"}))
	last.Events = append([]provider.Event{{Kind: provider.EventPart, Part: &chat.Part{Kind: chat.PartText, Text: &chat.Text{Text: "a is done"}}}}, last.Events...)
	h.fp.Push(fake.ToolCall("e1", "echo", map[string]string{"text": "x"}), last)
	h.o.TaskEnded(h.pid, "a")
	h.wait()
	n := len(h.messages(c.ID))
	h.stop()
	h = taskHarness(t, root, h.pid, f, echo())
	if got := h.atOpen(fake.Text("again")); len(got) != 0 {
		t.Errorf("%d requests at the open", len(got))
	}
	if ms := h.messages(c.ID); len(ms) != n {
		t.Errorf("the open wrote %q", texts(ms[n:]))
	}
}

// A finish turn that waited for an approval when the app ended goes on
// once too: its card is closed, and the model can ask again.
func TestFinishTurnGoesOnAfterCard(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fakeTasks{}
		root := t.TempDir()
		n := newNeedy()
		h := taskHarness(t, root, "", f, n)
		defer func() { h.stop() }()
		c := h.newChat(chat.Chat{Title: "Prices"})
		h.fp.Push(startCall("a"), fake.Text("it runs"))
		h.turn(c.ID, "run it")
		f.end("a", "a finished")
		h.fp.Push(fake.ToolCall("n1", "needy", needs("", "a.example")))
		h.o.TaskEnded(h.pid, "a")
		h.waiting(c.ID)
		h.stop()

		h = taskHarness(t, root, h.pid, f, n)
		h.fp.Push(fake.ToolCall("n2", "needy", needs("", "a.example")), fake.Text("a is done"))
		h.o.TasksAtOpen(h.pid)
		w := h.waiting(c.ID)
		h.answer(c.ID, Answer{Message: w.Message, Index: w.Index, Grant: chat.GrantAlways})
		h.wait()
		if cs := cards(h.messages(c.ID)); len(cs) != 2 || !cs[0].Stopped || cs[1].Answer != chat.GrantAlways {
			t.Errorf("cards %+v", cs)
		}
		if n.runs.Load() != 1 {
			t.Errorf("the tool ran %d times", n.runs.Load())
		}
	})
}

// Retry takes a Stop back: what the retried turn started gets its turn.
func TestRetryAfterStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fakeTasks{}
		root := t.TempDir()
		h := taskHarness(t, root, "", f)
		defer func() { h.stop() }()
		c := h.newChat(chat.Chat{Title: "Prices"})
		h.fp.Push(fake.Fail(&provider.Error{Kind: provider.Quota, Provider: "p", Message: "no credit"}))
		h.turn(c.ID, "run it")
		// Stopped before the retried request answers, so the turn still
		// ends with its error after a restart.
		slow := fake.Text("late")
		slow.Wait = time.Second
		h.fp.Push(slow)
		if err := h.o.Retry(context.Background(), h.pid, c.ID); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		h.o.Stop(h.pid, c.ID)
		h.wait()
		h.stop()

		h = taskHarness(t, root, h.pid, f)
		h.fp.Push(startCall("a"), fake.Text("it runs"))
		if err := h.o.Retry(context.Background(), h.pid, c.ID); err != nil {
			t.Fatal(err)
		}
		h.wait()
		h.stop()
		f.end("a", "a finished")
		h = taskHarness(t, root, h.pid, f)
		if got := h.atOpen(fake.Text("a is done")); len(got) != 1 {
			t.Errorf("%d requests after the retried turn's task ended, want 1", len(got))
		}
		wantNotices(t, "after Retry", h.finishNotices(c.ID), "2: [a finished]")
	})
}

// A message sent while the stopped turn still closes takes the Stop back,
// also in the store.
func TestMessageRightAfterStop(t *testing.T) {
	f := &fakeTasks{}
	started, release := make(chan string, 1), make(chan struct{})
	h := taskHarness(t, t.TempDir(), "", f, blocker(started, release))
	defer h.stop()
	c := h.newChat(chat.Chat{Title: "Prices"})
	stopped := func() (got bool) {
		h.open(func(p *project.Project) {
			var err error
			if got, err = p.Chats.Stopped(context.Background(), c.ID); err != nil {
				t.Fatal(err)
			}
		})
		return got
	}
	h.fp.Push(fake.ToolCall("b1", "block", struct{}{}), fake.Text("ok"))
	h.send(c.ID, "run it")
	<-started
	h.o.Stop(h.pid, c.ID)
	h.turn(c.ID, "go on")
	if stopped() {
		t.Error("the chat counts as stopped after a message")
	}
	h.fp.Push(fake.ToolCall("b2", "block", struct{}{}))
	h.send(c.ID, "again")
	<-started
	h.o.Stop(h.pid, c.ID)
	h.wait()
	if !stopped() {
		t.Error("a Stop isn't stored")
	}
}
