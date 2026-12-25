package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/provider"
	"github.com/amir-saatchi/jenab/internal/provider/fake"
	"github.com/amir-saatchi/jenab/internal/store"
	"github.com/amir-saatchi/jenab/internal/tool"
)

// fakeTasks are the background tasks of a test's app: start and look are
// the chat's tools for them.
type fakeTasks struct {
	mu      sync.Mutex
	live    map[string]bool
	ends    map[string]tool.TaskEnd
	stopped []string
	fails   error // the next start's error
	onStart func(task string)
}

func (f *fakeTasks) end(task, text string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.live, task)
	f.ends[task] = tool.TaskEnd{Text: text, Outside: strings.Contains(text, "outside")}
}

func (f *fakeTasks) start() tool.Tool {
	s := tool.Spec{Name: "start", Description: "Starts a task.", Schema: json.RawMessage(`{"type": "object", "properties": {"id": {"type": "string"}}}`), Background: true}
	return tool.Func(s, func(ctx context.Context, env *tool.Env, a struct {
		ID string `json:"id"`
	}) (tool.Result, error) {
		err := env.Tasks.Start(ctx, tool.Task{ID: a.ID, Title: "title " + a.ID, Start: func() error {
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.fails != nil {
				return f.fails
			}
			f.live[a.ID] = true
			return nil
		}})
		if err == nil && f.onStart != nil {
			f.onStart(a.ID)
		}
		return tool.Result{Text: "started " + a.ID}, err
	})
}

func (f *fakeTasks) look() tool.Tool {
	s := tool.Spec{Name: "look", Description: "Looks at a task.", Schema: json.RawMessage(`{"type": "object", "properties": {"id": {"type": "string"}}}`)}
	return tool.Func(s, func(ctx context.Context, env *tool.Env, a struct {
		ID string `json:"id"`
	}) (tool.Result, error) {
		waits, notice, err := env.Tasks.Asked(ctx, a.ID)
		if err != nil {
			return tool.Result{}, err
		}
		if waits {
			return tool.Result{Text: fmt.Sprintf("waits, notice %v", notice)}, nil
		}
		f.mu.Lock()
		ended := !f.live[a.ID]
		f.mu.Unlock()
		env.Tasks.Told(a.ID, ended)
		return tool.Result{Text: fmt.Sprintf("ended %v, notice %v", ended, notice)}, nil
	})
}

func (f *fakeTasks) wire(h *harness) {
	h.o.d.TaskEnd = func(_ context.Context, _ *project.Project, task string) (*tool.TaskEnd, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.live[task] {
			return nil, nil
		}
		if e, ok := f.ends[task]; ok {
			return &e, nil
		}
		return &tool.TaskEnd{Text: task + " never started"}, nil
	}
	h.o.d.StopTask = func(_ id.Project, task string) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.stopped = append(f.stopped, task)
	}
}

// taskHarness has the two tools and any others.
func taskHarness(t *testing.T, root string, pid id.Project, f *fakeTasks, more ...tool.Tool) *harness {
	t.Helper()
	if f.live == nil {
		f.live, f.ends = map[string]bool{}, map[string]tool.TaskEnd{}
	}
	h := newHarness(t, root, pid, testSettings(), append(more, f.start(), f.look())...)
	f.wire(h)
	return h
}

func startCall(task string) fake.Reply {
	return fake.ToolCall("c_"+task, "start", map[string]string{"id": task})
}

func lookCall(n int, task string) fake.Reply {
	return fake.ToolCall(fmt.Sprintf("l_%s_%d", task, n), "look", map[string]string{"id": task})
}

// finishNotices are the chat's finish notices, "turn: text" each, and of
// an archived chat's kind too.
func (h *harness) finishNotices(c id.Chat) []string {
	var out []string
	for _, m := range h.messages(c) {
		for _, p := range m.Parts {
			if p.Notice != nil && (p.Notice.Kind == chat.NoticeTaskFinished || p.Notice.Kind == chat.NoticeRunFinished) {
				out = append(out, fmt.Sprintf("%d: %s", m.Turn, p.Notice.Text))
			}
		}
	}
	return out
}

func wantNotices(t *testing.T, when string, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s: finish notices %q, want %q", when, got, want)
	}
}

func (h *harness) tasks(c id.Chat) []string {
	h.t.Helper()
	var out []string
	h.open(func(p *project.Project) {
		ts, err := p.Chats.ChatTasks(context.Background(), c)
		if err != nil {
			h.t.Fatal(err)
		}
		for _, t := range ts {
			out = append(out, t.ID)
		}
	})
	return out
}

// A task that ends while its chat is idle starts one turn with its finish
// notice, however often its end is told (8.3).
func TestFinishTurn(t *testing.T) {
	f := &fakeTasks{}
	h := taskHarness(t, t.TempDir(), "", f)
	defer h.stop()
	c := h.newChat(chat.Chat{Title: "Prices"})
	h.fp.Push(startCall("a"), fake.Text("it runs"))
	h.turn(c.ID, "run it")
	wantNotices(t, "while it runs", h.finishNotices(c.ID))
	h.o.TaskEnded(h.pid, "a") // it hasn't: nothing
	h.o.TaskEnded(h.pid, "b") // nobody's
	h.wait()
	if n := len(h.fp.Calls()); n != 2 {
		t.Fatalf("%d requests before the end, want 2", n)
	}

	f.end("a", "a finished: [ok]\nwell")
	h.fp.Push(fake.Text("it is done"))
	for range 3 {
		h.o.TaskEnded(h.pid, "a")
	}
	h.wait()
	h.o.TasksAtOpen(h.pid)
	h.wait()
	wantNotices(t, "at the end", h.finishNotices(c.ID), "2: [a finished: (ok) well]")
	ms := h.messages(c.ID)
	if last := ms[len(ms)-1]; last.Turn != 2 || last.Role != chat.RoleAssistant || last.Parts[0].Text.Text != "it is done" {
		t.Errorf("the finish turn's answer = %+v", last)
	}
	calls := h.fp.Calls()
	if len(calls) != 3 || !slices.Contains(userTexts(calls[2]), "[a finished: (ok) well]") {
		t.Errorf("%d requests; the last one's texts %q", len(calls), userTexts(calls[len(calls)-1]))
	}
	validHistory(t, calls[2].Messages)
	if got := h.tasks(c.ID); len(got) != 0 {
		t.Errorf("tasks left %v", got)
	}
}

// Ends that come in the middle of a turn, one of them before the call that
// started it has its result, wait for the turn's end and share one turn.
func TestFinishNoticesShareATurn(t *testing.T) {
	f := &fakeTasks{}
	h := taskHarness(t, t.TempDir(), "", f)
	defer h.stop()
	f.onStart = func(task string) {
		f.end(task, task+" finished")
		h.o.TaskEnded(h.pid, task)
	}
	c := h.newChat(chat.Chat{Title: "Prices"})
	h.fp.Push(startCall("a"), startCall("b"), fake.Text("both run"), fake.Text("both are done"))
	h.turn(c.ID, "run both")
	wantNotices(t, "after the turn", h.finishNotices(c.ID), "2: [a finished]", "2: [b finished]")
	calls := h.fp.Calls()
	if len(calls) != 4 {
		t.Fatalf("%d requests, want 4", len(calls))
	}
	for i, r := range calls {
		validHistory(t, r.Messages)
		if got := slices.Contains(userTexts(r), "[a finished]"); got != (i == 3) {
			t.Errorf("request %d has the notice: %v", i, got)
		}
	}
	ms := h.messages(c.ID)
	if n := ms[len(ms)-2]; len(n.Parts) != 2 || n.Parts[0].Notice.Target != "a" {
		t.Errorf("the notices' message = %+v, want both in one", n)
	}
}

// A chat's tasks that ended while the app was closed are told at the next
// open, once.
func TestFinishNoticeAfterRestart(t *testing.T) {
	f := &fakeTasks{}
	root := t.TempDir()
	h := taskHarness(t, root, "", f)
	c := h.newChat(chat.Chat{Title: "Prices"})
	h.fp.Push(startCall("a"), fake.Text("it runs"))
	h.turn(c.ID, "run it")
	h.stop()

	f.end("a", "a finished: interrupted")
	for range 2 {
		h = taskHarness(t, root, h.pid, f)
		h.o.TasksAtOpen(h.pid)
		h.wait()
		wantNotices(t, "after a restart", h.finishNotices(c.ID), "2: [a finished: interrupted]")
		h.stop()
	}
}

// Clear and archiving don't lose the notice, but it starts no turn: the
// user put the work away. A task the cleared chat starts later has its turn.
func TestFinishNoticeClearedAndArchived(t *testing.T) {
	f := &fakeTasks{}
	h := taskHarness(t, t.TempDir(), "", f)
	defer h.stop()
	ctx := context.Background()
	c, a := h.newChat(chat.Chat{Title: "Cleared"}), h.newChat(chat.Chat{Title: "Archived"})
	h.fp.Push(startCall("c"), fake.Text("it runs"), startCall("a"), fake.Text("it runs"))
	h.turn(c.ID, "run it")
	h.turn(a.ID, "run it")
	if err := h.o.Clear(ctx, h.pid, c.ID); err != nil {
		t.Fatal(err)
	}
	h.open(func(p *project.Project) {
		if _, err := p.Chats.Archive(ctx, a.ID, true); err != nil {
			t.Fatal(err)
		}
	})
	h.wait()
	n := len(h.fp.Calls())
	f.end("a", "a finished")
	f.end("c", "c finished")
	h.o.TaskEnded(h.pid, "a")
	h.wait()
	if got := len(h.fp.Calls()); got != n {
		t.Errorf("an archived chat's notice made %d requests", got-n)
	}
	h.o.TaskEnded(h.pid, "c")
	h.wait()
	wantNotices(t, "archived", h.finishNotices(a.ID), "1: [a finished]")
	wantNotices(t, "cleared", h.finishNotices(c.ID), "1: [c finished]")
	if got := len(h.fp.Calls()); got != n {
		t.Errorf("%d requests for the cleared chat, want none", got-n)
	}
	h.fp.Push(startCall("e"), fake.Text("it runs"), fake.Text("it is done"))
	h.turn(c.ID, "run another")
	f.end("e", "e finished")
	h.o.TaskEnded(h.pid, "e")
	h.wait()
	if got := len(h.fp.Calls()); got != n+3 {
		t.Errorf("%d requests after the next task, want 3", got-n)
	}

	// Archiving writes the notice a failed turn held back.
	b := h.newChat(chat.Chat{Title: "Failed"})
	h.fp.Push(startCall("b"), fake.Fail(&provider.Error{Kind: provider.Quota, Provider: "p", Message: "no credit"}))
	h.turn(b.ID, "run it")
	f.end("b", "b finished")
	h.o.TaskEnded(h.pid, "b")
	h.wait()
	wantNotices(t, "held back", h.finishNotices(b.ID))
	h.open(func(p *project.Project) {
		if _, err := p.Chats.Archive(ctx, b.ID, true); err != nil {
			t.Fatal(err)
		}
	})
	h.o.Archived(h.pid, b.ID)
	h.wait()
	wantNotices(t, "archived with a failed turn", h.finishNotices(b.ID), "1: [b finished]")
}

// Stop leaves a turn's tasks running, but their notices wait for the
// user's next message, also of one that ended during the stopped turn, and
// after a restart. A deleted chat's tasks go with it.
func TestFinishNoticeAfterStop(t *testing.T) {
	f := &fakeTasks{}
	root := t.TempDir()
	h := taskHarness(t, root, "", f)
	defer func() { h.stop() }()
	c := h.newChat(chat.Chat{Title: "Prices"})
	f.onStart = func(task string) {
		if task == "b" {
			f.end("a", "a finished")
			h.o.TaskEnded(h.pid, "a")
			h.o.Stop(h.pid, c.ID)
		}
	}
	h.fp.Push(startCall("a"), startCall("b"), fake.Text("done"))
	h.turn(c.ID, "run both")
	if got := h.tasks(c.ID); !slices.Equal(got, []string{"a", "b"}) || len(f.stopped) != 0 {
		t.Fatalf("after Stop: tasks %v, stopped %v", got, f.stopped)
	}
	wantNotices(t, "after Stop", h.finishNotices(c.ID))
	h.stop()
	h = taskHarness(t, root, h.pid, f)
	h.o.TasksAtOpen(h.pid)
	h.wait()
	f.end("b", "b finished")
	h.o.TaskEnded(h.pid, "b")
	h.wait()
	wantNotices(t, "after a restart", h.finishNotices(c.ID))
	if n := len(h.fp.Calls()); n != 0 {
		t.Errorf("%d requests before the user wrote", n)
	}
	h.fp.Push(fake.Text("hello"), fake.Text("both are done"))
	h.turn(c.ID, "go on")
	wantNotices(t, "after the next message", h.finishNotices(c.ID), "3: [a finished]", "3: [b finished]")

	d := h.newChat(chat.Chat{Title: "Deleted"})
	f.onStart = nil
	h.fp.Push(startCall("d"), fake.Text("it runs"))
	h.turn(d.ID, "run it")
	if err := h.o.Delete(context.Background(), h.pid, d.ID); err != nil {
		t.Fatal(err)
	}
	f.end("d", "d finished")
	n := len(h.fp.Calls())
	h.o.TaskEnded(h.pid, "d")
	h.wait()
	if got := len(h.fp.Calls()); got != n || len(h.tasks("")) != 0 {
		t.Errorf("a deleted chat: %d requests, tasks %v", got-n, h.tasks(""))
	}
}

// A chat whose turn stopped on an error keeps the notice until Retry has
// finished the turn.
func TestFinishNoticeWaitsForRetry(t *testing.T) {
	f := &fakeTasks{}
	h := taskHarness(t, t.TempDir(), "", f)
	defer h.stop()
	c := h.newChat(chat.Chat{Title: "Prices"})
	h.fp.Push(startCall("a"), fake.Fail(&provider.Error{Kind: provider.Quota, Provider: "p", Message: "no credit"}))
	h.turn(c.ID, "run it")
	f.end("a", "a finished")
	h.o.TaskEnded(h.pid, "a")
	h.wait()
	wantNotices(t, "after the failed turn", h.finishNotices(c.ID))
	h.fp.Push(fake.Text("it runs"), fake.Text("it is done"))
	if err := h.o.Retry(context.Background(), h.pid, c.ID); err != nil {
		t.Fatalf("Retry: %v", err)
	}
	h.wait()
	wantNotices(t, "after Retry", h.finishNotices(c.ID), "2: [a finished]")
}

// The notice is dropped only when the agent answered after it was told the
// end; and a second look at a running task isn't one (8.3, Polling).
func TestFinishNoticeAnswered(t *testing.T) {
	f := &fakeTasks{}
	h := taskHarness(t, t.TempDir(), "", f)
	defer h.stop()
	c := h.newChat(chat.Chat{Title: "Prices"})
	results := func() []string {
		var out []string
		for _, m := range h.messages(c.ID) {
			for _, p := range m.Parts {
				if p.ToolResult != nil {
					out = append(out, p.ToolResult.Text)
				}
			}
		}
		return out
	}
	h.fp.Push(startCall("a"), lookCall(1, "a"), lookCall(2, "a"), fake.Text("it runs"))
	h.turn(c.ID, "run it")
	if got, want := results(), []string{"started a", "ended false, notice true", "waits, notice true"}; !slices.Equal(got, want) {
		t.Errorf("results %q, want %q", got, want)
	}
	// The next turn looks again, and answers with the end.
	f.end("a", "a finished")
	h.fp.Push(lookCall(3, "a"), fake.Text("it is done"))
	h.turn(c.ID, "is it done?")
	if got := results(); got[len(got)-1] != "ended true, notice true" {
		t.Errorf("results %q", got)
	}
	h.o.TaskEnded(h.pid, "a")
	h.wait()
	wantNotices(t, "answered already", h.finishNotices(c.ID))

	// Told, but the turn was stopped before it answered: the notice comes.
	h.fp.Push(startCall("b"), fake.Text("it runs"))
	h.turn(c.ID, "run b")
	f.end("b", "b finished")
	h.fp.Push(lookCall(1, "b"), fake.Fail(&provider.Error{Kind: provider.Quota, Provider: "p", Message: "no credit"}))
	h.turn(c.ID, "is b done?")
	h.fp.Push(fake.Text("sorry"), fake.Text("b is done"))
	h.turn(c.ID, "go on")
	wantNotices(t, "told in a failed turn", h.finishNotices(c.ID), "6: [b finished]")
}

// At most max_background_tasks_per_chat tasks run for a chat, and a task
// that didn't start leaves nothing behind.
func TestTaskLimit(t *testing.T) {
	f := &fakeTasks{}
	h := taskHarness(t, t.TempDir(), "", f)
	defer h.stop()
	h.set.LLM.MaxBackgroundTasksPerChat = 2
	c := h.newChat(chat.Chat{Title: "Prices"})
	h.fp.Push(startCall("a"), startCall("b"), startCall("c"), fake.Text("two run"))
	h.turn(c.ID, "run three")
	ms := h.messages(c.ID)
	res := ms[len(ms)-2].Parts[0].ToolResult
	if !res.IsError || !strings.Contains(res.Text, "2 background tasks of this chat still run") || f.live["c"] {
		t.Errorf("the third start: %+v", res)
	}
	f.end("a", "a finished")
	f.fails = tool.Errorf("no such pipeline")
	h.fp.Push(startCall("d"), fake.Text("it didn't start"), fake.Text("a is done"))
	h.turn(c.ID, "run d")
	if got := h.tasks(c.ID); !slices.Equal(got, []string{"b"}) {
		t.Errorf("tasks %v, want b alone", got)
	}
}

// A turn the app started has the lower caps, waits in the background
// queue, runs no tool for the user's own turns and docks no page. A
// message of the user in it lifts that.
func TestFinishTurnCaps(t *testing.T) {
	f := &fakeTasks{}
	type seen struct {
		dock     bool
		priority string
	}
	var got []seen
	onProbe := func() {}
	probe := tool.Func(tool.Spec{Name: "probe", Description: "Probes.", Schema: json.RawMessage(`{"type": "object"}`)},
		func(_ context.Context, env *tool.Env, _ struct{}) (tool.Result, error) {
			onProbe()
			got = append(got, seen{env.DockPage != nil, fmt.Sprint(env.Priority)})
			return tool.Result{Text: "probed"}, nil
		})
	own := tool.Func(tool.Spec{Name: "own", Description: "For the user's turns.", Schema: json.RawMessage(`{"type": "object"}`), UserTurns: true},
		func(context.Context, *tool.Env, struct{}) (tool.Result, error) { return tool.Result{Text: "ran"}, nil })
	h := taskHarness(t, t.TempDir(), "", f, probe, own)
	defer h.stop()
	h.set.LLM.SystemTurnMaxRequests = 3
	c := h.newChat(chat.Chat{Title: "Prices"})
	call := func(n int, name string) fake.Reply {
		return fake.ToolCall(fmt.Sprintf("x%d", n), name, map[string]string{})
	}
	h.fp.Push(startCall("a"), call(1, "probe"), call(2, "own"), fake.Text("it runs"))
	h.turn(c.ID, "run it")
	f.end("a", "a finished")
	h.fp.Push(call(3, "probe"), call(4, "own"), call(5, "probe"), fake.Text("never sent"))
	n := len(h.fp.Calls())
	h.o.TaskEnded(h.pid, "a")
	h.wait()
	if sent := len(h.fp.Calls()) - n; sent != 3 {
		t.Errorf("the finish turn made %d requests, want its cap of 3", sent)
	}
	if len(got) != 2 || !got[0].dock || got[1].dock || got[0].priority == got[1].priority {
		t.Errorf("the calls saw %+v", got)
	}
	ms := h.messages(c.ID)
	if last := ms[len(ms)-1].Parts[0].Notice; last == nil || last.Kind != chat.NoticeAnswerCut || !strings.Contains(last.Text, "3 requests for turns the app starts") {
		t.Errorf("the capped turn ends with %+v", ms[len(ms)-1])
	}
	var texts []string
	for _, m := range ms {
		for _, p := range m.Parts {
			if p.ToolResult != nil && (p.ToolResult.CallID == "x2" || p.ToolResult.CallID == "x4") {
				texts = append(texts, p.ToolResult.Text)
			}
		}
	}
	if len(texts) != 2 || texts[0] != "ran" || !strings.Contains(texts[1], "only in a turn the user started") {
		t.Errorf("own's results %q", texts)
	}
	h.fp.Replace()

	// The token cap: the request after an answer that reaches it is the
	// last one.
	h.fp.Push(startCall("b"), fake.Text("it runs"))
	h.turn(c.ID, "run b")
	f.end("b", "b finished")
	h.fp.Push(used(call(6, "probe"), 13000), fake.Text("b is done"))
	n = len(h.fp.Calls())
	h.o.TaskEnded(h.pid, "b")
	h.wait()
	calls := h.fp.Calls()
	lines := func(r provider.Request) int { // the earlier turn's line stays in the history
		return len(slices.DeleteFunc(userTexts(r), func(s string) bool { return s != lastRequest }))
	}
	if len(calls)-n != 2 || lines(calls[n+1]) != lines(calls[n])+1 {
		t.Errorf("%d requests after the token cap; the last one's texts %q", len(calls)-n, userTexts(calls[len(calls)-1]))
	}

	// With the user in it, the turn has the user's caps.
	h.fp.Push(startCall("d"), fake.Text("it runs"))
	h.turn(c.ID, "run d")
	f.end("d", "d finished")
	var once sync.Once
	h.fp.Push(call(7, "probe"), call(8, "probe"), call(9, "own"), call(10, "probe"), fake.Text("d is done"))
	onProbe = func() { once.Do(func() { h.send(c.ID, "and tell me more") }) }
	n = len(h.fp.Calls())
	h.o.TaskEnded(h.pid, "d")
	h.wait()
	if sent := len(h.fp.Calls()) - n; sent != 5 {
		t.Errorf("the turn the user joined made %d requests, want 5", sent)
	}
}

// A finish notice that can quote outside data marks its turn as reading
// it does, and a turn the app started doesn't clear the marks, also after
// a restart (8.8).
func TestFinishTurnMarks(t *testing.T) {
	f := &fakeTasks{}
	root := t.TempDir()
	h := taskHarness(t, root, "", f)
	marks := func(when string, c id.Chat, want bool) {
		t.Helper()
		cs := h.o.state(h.pid, c)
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
	c := h.newChat(chat.Chat{Title: "Prices"})
	h.fp.Push(startCall("a"), startCall("b"), startCall("c"), fake.Text("they run"))
	h.turn(c.ID, "run them")
	for i, end := range []string{"a finished", "b failed: outside text", "c finished"} {
		task := end[:1]
		f.end(task, end)
		h.o.TaskEnded(h.pid, task)
		h.wait()
		marks("after "+end, c.ID, i > 0)
	}
	h.stop()
	h = taskHarness(t, root, h.pid, f)
	defer h.stop()
	h.set.Context.HistoryMinTurns = 1 // the mark is two turns back
	marks("after a restart", c.ID, true)
	h.turn(c.ID, "thanks")
	marks("after the user's next turn", c.ID, false)
}

// A rewind stops the tasks of the turns that leave and says so, and which
// ended without a notice. Their notices come only after its undo. The
// notice of a turn that stays comes without a turn, so the undo stays open.
func TestRewindStopsTasks(t *testing.T) {
	f := &fakeTasks{}
	h := taskHarness(t, t.TempDir(), "", f)
	defer h.stop()
	ctx := context.Background()
	c := h.newChat(chat.Chat{Title: "Prices"})
	h.fp.Push(startCall("a"), fake.Text("a runs"), startCall("b"), fake.Text("b runs"))
	h.turn(c.ID, "run a")
	h.turn(c.ID, "run b")
	h.fp.Push(startCall("c"), fake.Fail(&provider.Error{Kind: provider.Quota, Provider: "p", Message: "no credit"}))
	h.turn(c.ID, "run c")
	f.end("c", "c finished")
	st, err := h.o.RewindState(ctx, h.pid, c.ID, 1)
	if err != nil || !slices.Equal(st.Tasks, []string{"title b"}) || !slices.Equal(st.Ended, []string{"title c"}) {
		t.Errorf("RewindState's tasks = %q, ended %q, %v", st.Tasks, st.Ended, err)
	}
	res, err := h.o.Rewind(ctx, h.pid, c.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.stopped, []string{"b"}) {
		t.Errorf("stopped %v, want b", f.stopped)
	}
	ms := h.messages(c.ID)
	want := "[the user took turns 2–3 out of this chat; what they started in the background was asked to stop: title b; what they started in the background had ended, not told here yet: title c; what these save stays]"
	if n := ms[len(ms)-1].Parts[0].Notice; n == nil || n.Kind != chat.NoticeRewound || n.Text != want {
		t.Errorf("the rewind's notice = %+v, want %s", n, want)
	}
	f.end("b", "b finished: stopped")
	h.o.TaskEnded(h.pid, "b")
	h.wait()
	wantNotices(t, "tasks that left", h.finishNotices(c.ID))
	n := len(h.fp.Calls())
	f.end("a", "a finished")
	h.o.TaskEnded(h.pid, "a")
	h.wait()
	wantNotices(t, "a task that stayed", h.finishNotices(c.ID), "1: [a finished]")
	if got := len(h.fp.Calls()); got != n {
		t.Errorf("%d requests while the rewind can be undone", got-n)
	}
	if err := h.o.UndoRewind(ctx, h.pid, c.ID, res.Rewind); err != nil {
		t.Fatal(err)
	}
	h.wait()
	wantNotices(t, "the failed turn is back", h.finishNotices(c.ID), "1: [a finished]")
	h.turn(c.ID, "go on")
	wantNotices(t, "after the undo", h.finishNotices(c.ID), "1: [a finished]", "5: [b finished: stopped]", "5: [c finished]")
}

// Mother isn't told of a run twice: one she started herself, whose success
// clears a flag, has its finish notice only, whichever comes first.
// Another chat's run is news to her (8.6).
func TestMotherToldOnce(t *testing.T) {
	f := &fakeTasks{}
	h := taskHarness(t, t.TempDir(), "", f)
	defer h.stop()
	ctx := context.Background()
	m, other := h.mother(), h.newChat(chat.Chat{Title: "Prices"})
	start := func(c id.Chat, run string) {
		h.fp.Push(startCall("run:"+run), fake.Text("it runs"))
		h.turn(c, "run it")
	}
	cleared := func(run string, c id.Chat) {
		h.o.RunEnded(h.pid, RunNotice{Pipeline: "p", Run: id.Run(run), Trigger: "manual", State: "success", Before: 4, Flag: store.FlagAfter, Chat: c})
		h.wait()
	}
	start(m.ID, "r1")
	cleared("r1", m.ID)
	wantNotices(t, "her own run", h.finishNotices(m.ID))
	start(m.ID, "r2")
	if err := h.o.Clear(ctx, h.pid, m.ID); err != nil {
		t.Fatal(err)
	}
	h.wait()
	f.end("run:r2", "r2 finished")
	h.o.TaskEnded(h.pid, "run:r2")
	h.wait()
	cleared("r2", m.ID)
	wantNotices(t, "her own run, cleared", h.finishNotices(m.ID), "1: [r2 finished]")
	start(other.ID, "r3")
	cleared("r3", other.ID)
	if got := h.finishNotices(m.ID); len(got) != 2 || !strings.Contains(got[1], "run p finished") {
		t.Errorf("another chat's run: %q", got)
	}
}
