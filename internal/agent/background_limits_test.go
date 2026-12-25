package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/provider"
	"github.com/amir-saatchi/jenab/internal/provider/fake"
	"github.com/amir-saatchi/jenab/internal/tool"
)

// A task's notice is its own chat's: another chat that looks at the task
// and answers with its end leaves it (8.3).
func TestFinishNoticeOfTheStartingChat(t *testing.T) {
	f := &fakeTasks{}
	h := taskHarness(t, t.TempDir(), "", f)
	defer h.stop()
	a, b := h.newChat(chat.Chat{Title: "Starts"}), h.newChat(chat.Chat{Title: "Looks"})
	h.fp.Push(startCall("a"), fake.Text("it runs"))
	h.turn(a.ID, "run it")
	f.end("a", "a finished")
	h.fp.Push(lookCall(1, "a"), fake.Text("it is done"))
	h.turn(b.ID, "is it done?")
	h.o.TaskEnded(h.pid, "a")
	h.wait()
	wantNotices(t, "the chat that started it", h.finishNotices(a.ID), "2: [a finished]")
	wantNotices(t, "the chat that looked", h.finishNotices(b.ID))
}

// The app starts at most maxAppTurns turns in a row, also over restarts.
// The last one is told, the next notice comes without a turn, and a
// message of the user starts the count again.
func TestFinishTurnsInARow(t *testing.T) {
	for _, restart := range []bool{false, true} {
		t.Run(fmt.Sprintf("restart %v", restart), func(t *testing.T) {
			f := &fakeTasks{}
			root := t.TempDir()
			h := taskHarness(t, root, "", f)
			defer func() { h.stop() }()
			c := h.newChat(chat.Chat{Title: "Prices"})
			// end ends a task; the turn it starts, if any, starts the next.
			end := func(task, next string) (requests int) {
				f.end(task, task+" finished")
				if restart {
					h.stop()
					h = taskHarness(t, root, h.pid, f)
				}
				h.fp.Replace(startCall(next), fake.Text("it runs"))
				n := len(h.fp.Calls())
				if restart {
					h.o.TasksAtOpen(h.pid)
				} else {
					h.o.TaskEnded(h.pid, task)
				}
				h.wait()
				return len(h.fp.Calls()) - n
			}
			told := func() bool {
				calls := h.fp.Calls()
				return slices.Contains(userTexts(calls[len(calls)-1]), lastAppTurn)
			}
			h.fp.Push(startCall("t1"), fake.Text("it runs"))
			h.turn(c.ID, "run it")
			for i := 1; i <= maxAppTurns; i++ {
				if n := end(fmt.Sprint("t", i), fmt.Sprint("t", i+1)); n != 2 {
					t.Fatalf("turn %d in a row made %d requests, want 2", i, n)
				}
				if told() != (i == maxAppTurns) {
					t.Errorf("turn %d in a row was told that it is the last: %v", i, told())
				}
			}
			if n := end("t4", "never"); n != 0 {
				t.Errorf("a turn over the limit made %d requests", n)
			}
			wantNotices(t, "at the limit", h.finishNotices(c.ID), "2: [t1 finished]", "3: [t2 finished]", "4: [t3 finished]", "4: [t4 finished]")
			h.fp.Replace(startCall("u1"), fake.Text("it runs"))
			h.turn(c.ID, "go on")
			if n := end("u1", "u2"); n != 2 {
				t.Errorf("after the user's message the turn made %d requests, want 2", n)
			}
		})
	}
}

// A finish turn that the app's end cut short, or that never started, goes
// on at the next open, once. One the user stopped, or that failed, doesn't.
func TestFinishTurnAtOpen(t *testing.T) {
	f := &fakeTasks{}
	root := t.TempDir()
	started, release := make(chan string, 1), make(chan struct{})
	h := taskHarness(t, root, "", f, blocker(started, release))
	defer func() { h.stop() }()
	cut, never := h.newChat(chat.Chat{Title: "Cut short"}), h.newChat(chat.Chat{Title: "Never started"})
	stopped, failed := h.newChat(chat.Chat{Title: "Stopped"}), h.newChat(chat.Chat{Title: "Failed"})
	for _, x := range []struct {
		c    chat.Chat
		task string
	}{{stopped, "s"}, {failed, "f"}, {cut, "c"}} {
		h.fp.Push(startCall(x.task), fake.Text("it runs"))
		h.turn(x.c.ID, "run it")
		f.end(x.task, x.task+" finished")
		if x.c.ID == failed.ID {
			h.fp.Push(fake.Fail(&provider.Error{Kind: provider.Quota, Provider: "p", Message: "no credit"}))
			h.o.TaskEnded(h.pid, x.task)
			h.wait()
			continue
		}
		h.fp.Push(fake.ToolCall("b_"+x.task, "block", struct{}{}))
		h.o.TaskEnded(h.pid, x.task)
		<-started
		if x.c.ID == stopped.ID {
			h.o.Stop(h.pid, x.c.ID)
			h.wait()
		}
	}
	// A crash right after the notice was written.
	h.open(func(p *project.Project) {
		for _, m := range []chat.Message{
			{Chat: never.ID, Turn: 1, Role: chat.RoleUser, Parts: []chat.Part{{Kind: chat.PartText, Text: &chat.Text{Text: "run it"}}}},
			{Chat: never.ID, Turn: 2, Role: chat.RoleUser, Parts: []chat.Part{{Kind: chat.PartNotice, Notice: &chat.Notice{Kind: chat.NoticeTaskFinished, Text: "[n finished]"}}}},
		} {
			if _, _, err := p.Chats.AppendMessage(context.Background(), m); err != nil {
				t.Fatal(err)
			}
		}
	})
	h.stop()

	h = taskHarness(t, root, h.pid, f, blocker(started, release))
	h.fp.Push(fake.Text("it is done"), fake.Text("it is done"))
	for range 2 {
		h.o.TasksAtOpen(h.pid)
		h.wait()
	}
	if n := len(h.fp.Calls()); n != 2 {
		t.Errorf("%d requests at the open, want one for each of two chats", n)
	}
	for _, r := range h.fp.Calls() {
		validHistory(t, r.Messages)
	}
	for _, x := range []struct {
		c    chat.Chat
		want bool
	}{{cut, true}, {never, true}, {stopped, false}, {failed, false}} {
		ms := h.messages(x.c.ID)
		last := ms[len(ms)-1]
		if got := last.Role == chat.RoleAssistant && last.Turn == 2 && last.Parts[0].Text != nil; got != x.want {
			t.Errorf("%s: answered %v, want %v: %q", x.c.Title, got, x.want, texts(ms))
		}
	}
}

// While Refresh memory works in the chat, a task's end queues its turn,
// and one that comes just before the refresh is seen at the refresh's end.
func TestFinishNoticeAroundRefresh(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fakeTasks{}
		h := taskHarness(t, t.TempDir(), "", f)
		defer h.stop()
		c := h.newChat(chat.Chat{Title: "Prices"})
		slow := mapReply(mapItem("goal", "project", "Weekly"))
		slow.Wait = time.Second
		h.fp.Push(startCall("a"), fake.Text("it runs"), slow, mergeReply(edit("project", "goals", "Weekly."), "s"), fake.Text("it is done"))
		once := true
		orig := turnEnded
		turnEnded = func(*chatState) {
			if !once {
				return
			}
			once = false
			if err := h.o.Refresh(context.Background(), h.pid, c.ID, RefreshOptions{}); err != nil {
				t.Errorf("refresh: %v", err)
			}
			f.end("a", "a finished")
			h.o.TaskEnded(h.pid, "a")
			synctest.Wait() // the look finds the runner at work
		}
		defer func() { turnEnded = orig }()
		h.turn(c.ID, "run it")
		wantNotices(t, "after the refresh", h.finishNotices(c.ID), "2: [a finished]")
		if n := len(h.fp.Calls()); n != 5 {
			t.Errorf("%d requests, want 5", n)
		}
	})
}

// Stop on a finish turn that is queued drops it, and what ends later waits
// for the user, also after a restart.
func TestStopQueuedFinishTurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fakeTasks{}
		root := t.TempDir()
		h := taskHarness(t, root, "", f)
		defer func() { h.stop() }()
		c := h.newChat(chat.Chat{Title: "Prices"})
		h.fp.Push(startCall("a"), startCall("b"), fake.Text("both run"))
		h.turn(c.ID, "run both")
		slow := mapReply(mapItem("goal", "project", "Weekly"))
		slow.Wait = time.Second
		h.fp.Push(slow)
		h.refresh(c.ID, false)
		f.end("a", "a finished")
		h.o.TaskEnded(h.pid, "a")
		synctest.Wait()
		wantNotices(t, "during the refresh", h.finishNotices(c.ID), "2: [a finished]")
		n := len(h.fp.Calls())
		h.o.Stop(h.pid, c.ID)
		h.wait()
		f.end("b", "b finished")
		h.o.TaskEnded(h.pid, "b")
		h.wait()
		if got := len(h.fp.Calls()); got != n {
			t.Errorf("%d requests after Stop", got-n)
		}
		h.stop()
		h = taskHarness(t, root, h.pid, f)
		h.o.TasksAtOpen(h.pid)
		h.wait()
		wantNotices(t, "after a restart", h.finishNotices(c.ID), "2: [a finished]")
		if got := len(h.fp.Calls()); got != 0 {
			t.Errorf("%d requests at the open", got)
		}
		h.turn(c.ID, "go on")
		wantNotices(t, "after the next message", h.finishNotices(c.ID), "2: [a finished]", "4: [b finished]")
	})
}

// A message that comes while a finish turn is queued makes it the user's
// turn: Auto's marks go, unless the notice itself has outside data (8.8),
// and a restart reads the same.
func TestMessageJoinsQueuedFinishTurn(t *testing.T) {
	for _, outside := range []bool{false, true} {
		t.Run(fmt.Sprintf("outside %v", outside), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := &fakeTasks{}
				root := t.TempDir()
				docks := false
				probe := tool.Func(tool.Spec{Name: "probe", Description: "Probes.", Schema: json.RawMessage(`{"type": "object"}`)},
					func(_ context.Context, env *tool.Env, _ struct{}) (tool.Result, error) {
						docks = env.DockPage != nil
						return tool.Result{Text: "probed"}, nil
					})
				h := taskHarness(t, root, "", f, probe)
				defer func() { h.stop() }()
				c := h.newChat(chat.Chat{Title: "Prices"})
				h.fp.Push(startCall("a"), startCall("b"), fake.Text("both run"))
				h.turn(c.ID, "run both")
				f.end("a", "a failed: outside text")
				h.o.TaskEnded(h.pid, "a") // its turn is marked
				h.wait()
				marked := func(when string, want bool) {
					t.Helper()
					cs := h.o.state(h.pid, c.ID)
					h.open(func(p *project.Project) {
						cs.mu.Lock()
						defer cs.mu.Unlock()
						if err := h.o.load(context.Background(), cs, p); err != nil {
							t.Fatal(err)
						}
						if got := cs.untrusted || cs.savedRows; got != want {
							t.Errorf("%s: marked %v, want %v", when, got, want)
						}
					})
				}
				marked("after a's turn", true)

				slow := mapReply(mapItem("goal", "project", "Weekly"))
				slow.Wait = time.Second
				h.fp.Push(slow, mergeReply(edit("project", "goals", "Weekly."), "s"), fake.ToolCall("x", "probe", map[string]string{}), fake.Text("done"))
				h.refresh(c.ID, false)
				text := "b finished"
				if outside {
					text = "b failed: outside text"
				}
				f.end("b", text)
				h.o.TaskEnded(h.pid, "b")
				synctest.Wait()
				h.send(c.ID, "and what now?")
				marked("once the user joined", outside)
				h.wait()
				if !docks {
					t.Error("the user's turn can't dock a page")
				}
				if ms := h.messages(c.ID); ms[len(ms)-1].Turn != 3 {
					t.Errorf("the message didn't join turn 3: %q", texts(ms))
				}
				h.stop()
				h = taskHarness(t, root, h.pid, f, probe)
				marked("after a restart", outside)
			})
		})
	}
}

// A turn the app started can't pass system_turn_max_tokens by an answer:
// each request asks for no more than what is left, with room for the last
// answer, and a subagent's requests and tokens count.
func TestFinishTurnTokens(t *testing.T) {
	f := &fakeTasks{}
	sub := tool.Func(tool.Spec{Name: "sub", Description: "Delegates.", Schema: json.RawMessage(`{"type": "object"}`)},
		func(ctx context.Context, env *tool.Env, _ struct{}) (tool.Result, error) {
			res, err := env.Subagent(ctx, tool.Subagent{Name: "helper", System: "Help.", Task: "help", Tools: []tool.Tool{echo()}})
			return tool.Result{Text: "helped: " + res.Text}, err
		})
	h := taskHarness(t, t.TempDir(), "", f, sub, echo())
	defer h.stop()
	c := h.newChat(chat.Chat{Title: "Prices"})
	run := func(task string, replies ...fake.Reply) []provider.Request {
		h.fp.Replace(startCall(task), fake.Text("it runs"))
		h.turn(c.ID, "run "+task)
		f.end(task, task+" finished")
		n := len(h.fp.Calls())
		h.fp.Replace(replies...)
		h.o.TaskEnded(h.pid, task)
		h.wait()
		return h.fp.Calls()[n:]
	}
	// The limit of each request, with a * for one without tools.
	limits := func(rs []provider.Request) string {
		var out []string
		for _, r := range rs {
			s := fmt.Sprint(r.MaxTokens)
			if r.ToolChoice == provider.ToolsNone {
				s += "*"
			}
			out = append(out, s)
		}
		return strings.Join(out, " ")
	}
	call := func(i int, name string) fake.Reply {
		return fake.ToolCall(fmt.Sprintf("s%d", i), name, map[string]string{"text": "x"})
	}
	h.set.LLM.SystemTurnMaxRequests, h.set.LLM.SystemTurnMaxTokens = 8, 10000 // 2000 are kept for the last answer
	got := run("a", used(call(1, "echo"), 1000), used(call(2, "echo"), 6500), used(fake.Text("done"), 10))
	if want := "8000 7000 4000*"; limits(got) != want {
		t.Errorf("limits %s, want %s", limits(got), want)
	}
	// The user's own turns have none.
	if calls := h.fp.Calls(); calls[0].MaxTokens != 0 {
		t.Errorf("a user's turn asks for %d tokens", calls[0].MaxTokens)
	}
	// With each cap the first request has tools, the turn ends, and each
	// request may think and write, also when the ones before it used all
	// that they were allowed. So a low cap can be passed, by no more than
	// minAnswerTokens' comment says.
	for i, x := range []struct {
		cap  int
		tool string
		used []int
		want string
	}{
		{1000, "echo", []int{4000, 4000}, "4000 4000*"},
		{5000, "echo", []int{4000, 4000}, "4000 4000*"},
		{5000, "echo", []int{100, 100, 2900, 4000}, "4000 4000 4000 4000*"},
		{8000, "echo", []int{4000, 4000, 4000}, "6400 4000 4000*"},
		{20000, "echo", []int{12000, 4000, 4000}, "0 4000 4000*"}, // 0: over what the model is asked for at most
		{1000, "sub", []int{100, 4000, 4000, 4000}, "4000 4000 4000* 4000*"},
		{5000, "sub", []int{1000, 4000, 4000, 4000}, "4000 4000 4000* 4000*"},
		{8000, "sub", []int{3200, 4000, 4000, 4000}, "6400 4000 4000* 4000*"},
	} {
		h.set.LLM.SystemTurnMaxTokens = x.cap
		var replies []fake.Reply
		all, answers := 0, 2
		for j, n := range x.used {
			r := call(100*(i+1)+j, "echo")
			if j == 0 {
				r = call(100*(i+1), x.tool)
			}
			if j == len(x.used)-1 || x.tool == "sub" && j == len(x.used)-2 {
				r = fake.Text("done")
			}
			replies, all = append(replies, used(r, n)), all+n
		}
		if x.tool == "sub" {
			answers = 3
		}
		if got := run(fmt.Sprint("cap", i), replies...); limits(got) != x.want {
			t.Errorf("a cap of %d with %s: limits %s, want %s", x.cap, x.tool, limits(got), x.want)
		}
		if over := all - x.cap; over > max(0, answers*(minAnswerTokens-x.cap/5)) {
			t.Errorf("a cap of %d with %s is passed by %d", x.cap, x.tool, over)
		}
	}
	// The subagent: 20000 left and 7000 used by the call; its last request
	// leaves the parent's. The first limit is over what the model is asked
	// for at most, so it has none.
	h.set.LLM.SystemTurnMaxTokens = 20000
	got = run("b", used(call(3, "sub"), 7000), used(call(4, "echo"), 1500), used(fake.Text("helped"), 500), used(fake.Text("done"), 10))
	if want := "0 5000 7500* 7000"; limits(got) != want {
		t.Errorf("with a subagent: limits %s, want %s", limits(got), want)
	}
	// Its requests count too: 4 with the parent's own. A model whose own
	// limit isn't known is asked for no high one.
	h.set.LLM.SystemTurnMaxRequests, h.set.LLM.SystemTurnMaxTokens = 4, 20000
	got = run("d", call(5, "sub"), call(6, "echo"), call(7, "echo"), fake.Text("done"), fake.Text("done"))
	if len(got) != 4 || got[2].ToolChoice != provider.ToolsNone || got[3].ToolChoice != provider.ToolsNone || got[0].MaxTokens != 0 {
		t.Errorf("%d requests with a cap of 4: %s", len(got), limits(got))
	}
	// An answer cut at the limit says which one.
	h.set.LLM.SystemTurnMaxTokens = 10000
	cut := fake.Text("half an ans")
	cut.Events[len(cut.Events)-1] = fake.Done(provider.StopMaxTokens, chat.Usage{Input: 10, Output: 4000})
	run("e", cut)
	ms := h.messages(c.ID)
	if n := ms[len(ms)-1].Parts[0].Notice; n == nil || !strings.Contains(n.Text, "10000 output tokens for turns the app starts") {
		t.Errorf("the cut answer's notice = %+v", n)
	}
}

// An answer written in the same message as the call that told a task's end
// can't have it, so the notice comes.
func TestFinishNoticeAnswerBeforeResult(t *testing.T) {
	f := &fakeTasks{}
	var got []string
	h := taskHarness(t, t.TempDir(), "", f, put(&got))
	defer h.stop()
	c := h.newChat(chat.Chat{Title: "Prices"})
	h.fp.Push(startCall("a"), fake.Text("it runs"))
	h.turn(c.ID, "run it")
	f.end("a", "a finished")
	h.fp.Push(toolCalls(oneCall("l", "look", map[string]string{"id": "a"}), oneCall("p", "put", map[string]string{"text": "x", "answer": "Saved x."})),
		fake.Text("a is done"))
	h.turn(c.ID, "save x, and look at a")
	wantNotices(t, "after the answer", h.finishNotices(c.ID), "3: [a finished]")

	// Told by an earlier message, the answer has it.
	h.fp.Push(startCall("b"), fake.Text("it runs"))
	h.turn(c.ID, "run b")
	f.end("b", "b finished")
	h.fp.Push(lookCall(1, "b"), fake.ToolCall("q", "put", map[string]string{"text": "y", "answer": "b is done, saved y."}))
	h.turn(c.ID, "look at b, then save y")
	wantNotices(t, "answered", h.finishNotices(c.ID), "3: [a finished]")
}
