package agent

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/provider/fake"
)

// runNotices are the run notices stored in c, in order.
func (h *harness) runNotices(c chat.Chat) []chat.Message {
	var out []chat.Message
	for _, m := range h.messages(c.ID) {
		if slices.ContainsFunc(m.Parts, func(p chat.Part) bool { return p.Notice != nil && p.Notice.Kind == chat.NoticeRunFinished }) {
			out = append(out, m)
		}
	}
	return out
}

// A scheduled run's failure is written into Mother's chat at once, as an
// aside in her last turn; a success waits for her next request, folded
// per pipeline; another chat gets none (SPEC 8.6, 3.1, P4-11).
func TestRunNoticesInMother(t *testing.T) {
	h := newHarness(t, t.TempDir(), "", testSettings())
	defer h.stop()
	m := h.mother()
	other := h.newChat(chat.Chat{Title: "Other"})
	at := time.Date(2026, 9, 27, 8, 0, 0, 0, time.Local)
	h.o.RunEnded(h.pid, RunNotice{Pipeline: "daily_btc", Run: "r1", Trigger: "schedule", State: "failed", At: at,
		Error: "step fetch failed: HTTP 503 [x]", Failures: 3, Before: 2, Flag: 3})
	h.wait()
	ns := h.runNotices(m)
	if len(ns) != 1 || ns[0].Turn != 1 || ns[0].Role != chat.RoleUser {
		t.Fatalf("Mother's run notices %d", len(ns))
	}
	want := "[run daily_btc finished 2026-09-27 08:00: failed: step fetch failed: HTTP 503 (x); its scheduled runs failed 3 times in a row, so it is flagged; its schedule keeps running; run_status r1 has the details]"
	if got := ns[0].Parts[0].Notice.Text; got != want {
		t.Errorf("notice\n%s\nwant\n%s", got, want)
	}

	// Successes wait, one line per pipeline, for Mother's next request.
	for i := range 3 {
		h.o.RunEnded(h.pid, RunNotice{Pipeline: "daily_btc", Run: "r2", Trigger: "schedule", State: "success", At: at.Add(time.Duration(i+1) * time.Hour)})
	}
	h.o.RunEnded(h.pid, RunNotice{Pipeline: "news", Run: "r3", Trigger: "catch_up", State: "success", At: at.Add(time.Hour)})
	h.wait()
	if n := len(h.runNotices(m)); n != 1 {
		t.Errorf("successes written before Mother's request: %d notices", n)
	}
	h.fp.Push(fake.Text("ok"), fake.Text("ok"))
	h.turn(other.ID, "hi")
	h.turn(m.ID, "how are the pipelines?")
	calls := h.fp.Calls()
	texts := userTexts(calls[len(calls)-1])
	for _, w := range []string{want,
		"[run news finished 2026-09-27 09:00: success (a catch-up run for missed times); run_status r3 has the details]",
		"[run daily_btc finished 2026-09-27 11:00: success; 2 earlier scheduled runs since 2026-09-27 09:00 worked too; run_status r2 has the details]"} {
		if !slices.Contains(texts, w) {
			t.Errorf("Mother's request has no %q:\n%q", w, texts)
		}
	}
	for _, s := range userTexts(calls[0]) {
		if strings.Contains(s, "[run ") {
			t.Errorf("another chat got a run notice: %q", s)
		}
	}
	if n := len(h.runNotices(m)); n != 2 {
		t.Errorf("%d run notice messages in Mother's chat, want 2", n)
	}

	// A success that clears a flag is written at once.
	h.o.RunEnded(h.pid, RunNotice{Pipeline: "daily_btc", Run: "r4", Trigger: "schedule", State: "success", At: at.Add(5 * time.Hour), Before: 4, Flag: 3})
	h.wait()
	ns = h.runNotices(m)
	if last := ns[len(ns)-1].Parts[0].Notice.Text; len(ns) != 3 || !strings.Contains(last, "this ends 4 failures in a row, and the flag is cleared") {
		t.Errorf("the clearing success: %d notices, last %q", len(ns), last)
	}
}

// A failure while Mother is in a turn waits for her next request, so it
// never comes between a call and its result; a turn that ends without
// one writes it at its end.
func TestRunNoticeDuringTurn(t *testing.T) {
	h := newHarness(t, t.TempDir(), "", testSettings())
	defer h.stop()
	m := h.mother()
	slow := fake.Text("done")
	slow.Wait = 400 * time.Millisecond
	h.fp.Push(slow)
	h.send(m.ID, "hello")
	for deadline := time.Now().Add(10 * time.Second); len(h.fp.Calls()) == 0; {
		if time.Now().After(deadline) {
			t.Fatal("no request")
		}
		time.Sleep(5 * time.Millisecond)
	}
	h.o.RunEnded(h.pid, RunNotice{Pipeline: "p", Run: "r1", Trigger: "schedule", State: "failed", At: time.Now(), Error: "boom", Flag: 3, Failures: 1})
	time.Sleep(50 * time.Millisecond)
	if n := len(h.runNotices(m)); n != 0 {
		t.Errorf("written during the turn: %d", n)
	}
	h.wait()
	ns := h.runNotices(m)
	if len(ns) != 1 || !strings.Contains(ns[0].Parts[0].Notice.Text, "run p finished") {
		t.Fatalf("after the turn: %d notices", len(ns))
	}
}

// A success that waits is dropped when a newer failure of its pipeline
// comes, so Mother never reads the pipeline as healthy after it failed;
// what waits is given in the order the runs ended (review 1, M1).
func TestRunNoticeOrder(t *testing.T) {
	h := newHarness(t, t.TempDir(), "", testSettings())
	defer h.stop()
	m := h.mother()
	at := time.Date(2026, 9, 27, 8, 0, 0, 0, time.Local)
	h.o.RunEnded(h.pid, RunNotice{Pipeline: "p", Run: "r1", Trigger: "schedule", State: "success", At: at})
	h.o.RunEnded(h.pid, RunNotice{Pipeline: "p", Run: "r2", Trigger: "schedule", State: "failed", At: at.Add(time.Hour), Error: "boom", Failures: 1, Flag: 3})
	h.wait()
	h.fp.Push(fake.Text("ok"))
	h.turn(m.ID, "how is p?")
	texts := userTexts(h.fp.Calls()[0])
	if slices.ContainsFunc(texts, func(s string) bool { return strings.Contains(s, "run p finished 2026-09-27 08:00") }) {
		t.Errorf("the older success came after the failure: %q", texts)
	}
	if !slices.ContainsFunc(texts, func(s string) bool { return strings.Contains(s, "run p finished 2026-09-27 09:00: failed") }) {
		t.Errorf("no failure: %q", texts)
	}

	// What waits is given in the order the runs ended, failures and
	// successes alike.
	h.o.mu.Lock()
	w := h.o.waitingRuns(h.pid)
	w.now = []RunNotice{{Pipeline: "a", State: "failed", At: at.Add(3 * time.Hour)}}
	w.successes["b"] = &successWaiting{n: RunNotice{Pipeline: "b", State: "success", At: at.Add(2 * time.Hour)}, since: at.Add(2 * time.Hour)}
	w.successes["c"] = &successWaiting{n: RunNotice{Pipeline: "c", State: "success", At: at.Add(4 * time.Hour)}, since: at.Add(4 * time.Hour)}
	h.o.mu.Unlock()
	var order []string
	for _, n := range h.o.takeRuns(h.pid) {
		order = append(order, n.Pipeline)
	}
	if strings.Join(order, ",") != "b,a,c" {
		t.Errorf("order %v", order)
	}
}

// A notice whose write fails isn't lost: it waits for Mother's next
// request, and one that fails there waits for the request after (review
// 1, L5).
func TestRunNoticesKeptWhenAWriteFails(t *testing.T) {
	h := newHarness(t, t.TempDir(), "", testSettings())
	defer h.stop()
	m := h.mother()
	var fails atomic.Int32
	h.o.runWriteFails = func() error {
		if fails.Add(-1) >= 0 {
			return errors.New("disk full")
		}
		return nil
	}
	at := time.Date(2026, 9, 27, 8, 0, 0, 0, time.Local)
	fails.Store(1)
	h.o.RunEnded(h.pid, RunNotice{Pipeline: "p", Run: "r1", Trigger: "schedule", State: "failed", At: at, Error: "boom", Failures: 1, Flag: 3})
	h.wait()
	if n := len(h.runNotices(m)); n != 0 {
		t.Fatalf("written although the write failed: %d", n)
	}
	h.o.RunEnded(h.pid, RunNotice{Pipeline: "q", Run: "r2", Trigger: "schedule", State: "success", At: at.Add(time.Minute)})
	// The first request's write fails too: the failure is written when
	// the turn ends, as one that came during a turn is; the success
	// waits for the next request.
	fails.Store(1)
	h.fp.Push(fake.Text("ok"), fake.Text("ok"))
	h.turn(m.ID, "first")
	ns := h.runNotices(m)
	if len(ns) != 1 || len(ns[0].Parts) != 1 || !strings.Contains(ns[0].Parts[0].Notice.Text, "run p finished") {
		t.Fatalf("after the first request: %+v", ns)
	}
	h.turn(m.ID, "second")
	ns = h.runNotices(m)
	if len(ns) != 2 || !strings.Contains(ns[1].Parts[0].Notice.Text, "run q finished") {
		t.Fatalf("after the second request: %+v", ns)
	}
}

// What waits for Mother is bounded: the newest runWaitingMax failures
// stay. A success that comes after a newer failure of its pipeline (it
// ended before it, but reached her after) is dropped, as one put back is
// (review 2, L2).
func TestRunWaitingBounds(t *testing.T) {
	h := newHarness(t, t.TempDir(), "", testSettings())
	defer h.stop()
	at := time.Date(2026, 9, 27, 8, 0, 0, 0, time.Local)
	var ns []RunNotice
	for i := range runWaitingMax + 10 {
		ns = append(ns, RunNotice{Pipeline: fmt.Sprintf("p%d", i), Run: "r", Trigger: "schedule", State: "failed", At: at.Add(time.Duration(i) * time.Minute), Error: "boom"})
	}
	h.o.putBackRuns(h.pid, "", ns)
	h.o.mu.Lock()
	w := h.o.waitingRuns(h.pid)
	n, first := len(w.now), w.now[0].Pipeline
	h.o.mu.Unlock()
	if n != runWaitingMax || first != "p10" {
		t.Errorf("%d waiting, the oldest %s; want %d from p10", n, first, runWaitingMax)
	}

	// A flag or a clear stays while plain failures are dropped first, and
	// Mother reads one line for those dropped (review 3, L7).
	h.o.putBackRuns(h.pid, "", []RunNotice{
		{Pipeline: "flagged", Run: "rf", Trigger: "schedule", State: "failed", At: at.Add(-time.Hour), Error: "boom", Failures: 3, Before: 2, Flag: 3},
		{Pipeline: "cleared", Run: "rc", Trigger: "schedule", State: "success", At: at.Add(-time.Hour + time.Minute), Before: 5, Flag: 3},
	})
	h.o.mu.Lock()
	n, first = len(w.now), w.now[0].Pipeline
	second := w.now[1].Pipeline
	dropped := w.dropped
	h.o.mu.Unlock()
	if n != runWaitingMax || first != "flagged" || second != "cleared" || dropped != 12 {
		t.Errorf("%d waiting from %s, %s; %d dropped; want %d from the flag and the clear, 12 dropped", n, first, second, dropped, runWaitingMax)
	}

	h.o.RunEnded(h.pid, RunNotice{Pipeline: "p59", Run: "old", Trigger: "schedule", State: "success", At: at})
	h.o.RunEnded(h.pid, RunNotice{Pipeline: "fresh", Run: "new", Trigger: "schedule", State: "success", At: at})
	h.o.mu.Lock()
	_, old := w.successes["p59"]
	_, fresh := w.successes["fresh"]
	h.o.mu.Unlock()
	if old || !fresh {
		t.Errorf("successes: the one older than a waiting failure kept %v, another kept %v", old, fresh)
	}
	got := h.o.takeRuns(h.pid)
	if len(got) == 0 {
		t.Fatal("nothing taken")
	}
	if got[0].Dropped != 12 || !strings.HasPrefix(got[0].Text(), "[12 earlier run notices since") || !strings.Contains(got[0].Text(), " were dropped") {
		t.Errorf("the first notice taken %+v %q", got[0], got[0].Text())
	}
	if one := (RunNotice{Dropped: 1, At: at}).Text(); !strings.HasPrefix(one, "[1 earlier run notice since") || !strings.Contains(one, " was dropped") {
		t.Errorf("one dropped: %q", one)
	}
	// Put back after a write that failed, the line isn't doubled: its
	// count goes back with the notices (review 4, L6).
	h.o.putBackRuns(h.pid, "", got)
	again := h.o.takeRuns(h.pid)
	lines := 0
	for _, n := range again {
		if n.Dropped > 0 {
			lines++
		}
	}
	if lines != 1 || again[0].Dropped != 12 || len(again) != len(got) {
		t.Errorf("put back: %d dropped lines, the first %+v, %d notices (want 1, 12, %d)", lines, again[0], len(again), len(got))
	}
}

// Notices put back before Mother's chat was known (the project didn't
// open) are written when her runner ends, as the others are (review 2,
// L2).
func TestRunNoticesWithoutMotherFlushed(t *testing.T) {
	h := newHarness(t, t.TempDir(), "", testSettings())
	defer h.stop()
	m := h.mother()
	// Another chat's end leaves them, and doesn't take them for its own
	// (review 3, L8).
	other := h.newChat(chat.Chat{Title: "Other"})
	h.o.putBackRuns(h.pid, "", []RunNotice{{Pipeline: "q", Run: "r0", Trigger: "schedule", State: "failed", At: time.Now(), Error: "boom"}})
	h.fp.Push(fake.Text("ok"))
	h.turn(other.ID, "hi")
	h.o.mu.Lock()
	w := h.o.runs[h.pid]
	left, mother := len(w.now), w.mother
	h.o.mu.Unlock()
	if left != 1 || mother != "" || len(h.runNotices(other)) != 0 {
		t.Fatalf("after another chat: %d waiting, mother %q", left, mother)
	}
	h.o.mu.Lock()
	delete(h.o.runs, h.pid)
	h.o.mu.Unlock()

	slow := fake.Text("done")
	slow.Wait = 300 * time.Millisecond
	h.fp.Push(slow)
	h.send(m.ID, "hello")
	for deadline := time.Now().Add(10 * time.Second); len(h.fp.Calls()) == 0; {
		if time.Now().After(deadline) {
			t.Fatal("no request")
		}
		time.Sleep(5 * time.Millisecond)
	}
	// Over the bound: her runner's end writes the dropped line first
	// (review 4, L6).
	back := []RunNotice{{Pipeline: "p", Run: "r1", Trigger: "schedule", State: "failed", At: time.Now(), Error: "boom", Flag: 3, Failures: 1}}
	for i := range runWaitingMax + 1 {
		back = append(back, RunNotice{Pipeline: "q", Run: "rq", Trigger: "schedule", State: "failed", At: time.Now().Add(time.Duration(i+1) * time.Millisecond), Error: "boom"})
	}
	h.o.putBackRuns(h.pid, "", back)
	h.wait()
	ns := h.runNotices(m)
	if len(ns) != 1 || len(ns[0].Parts) != runWaitingMax+1 {
		t.Fatalf("after the turn: %d notices", len(ns))
	}
	if first := ns[0].Parts[0].Notice; !strings.HasPrefix(first.Text, "[2 earlier run notices since") || first.Target != "" {
		t.Errorf("the first part %+v", first)
	}
	if strings.Contains(ns[0].Parts[1].Notice.Text, "run p finished") {
		t.Error("the oldest failure wasn't the one dropped")
	}
}

// A chat that isn't found when its end would flush the notices (deleted
// since, or never there) leaves them for Mother's next request (review 4,
// L7).
func TestRunNoticesFlushChatNotFound(t *testing.T) {
	h := newHarness(t, t.TempDir(), "", testSettings())
	defer h.stop()
	gone := h.newChat(chat.Chat{Title: "Gone"})
	h.open(func(p *project.Project) {
		if err := p.Chats.DeleteChat(context.Background(), gone.ID); err != nil {
			t.Fatal(err)
		}
	})
	for _, c := range []id.Chat{gone.ID, id.Chat(id.New())} {
		h.o.putBackRuns(h.pid, "", []RunNotice{{Pipeline: "q", Run: "r0", Trigger: "schedule", State: "failed", At: time.Now(), Error: "boom"}})
		h.open(func(p *project.Project) { h.o.flushRuns(&chatState{key: key{h.pid, c}}, p) })
		h.o.mu.Lock()
		w := h.o.runs[h.pid]
		left, mother := len(w.now), w.mother
		delete(h.o.runs, h.pid)
		h.o.mu.Unlock()
		if left != 1 || mother != "" {
			t.Errorf("chat %s: %d waiting, mother %q", c, left, mother)
		}
	}
}
