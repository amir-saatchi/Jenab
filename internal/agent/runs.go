package agent

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/project"
)

// Scheduled-run notices in Mother's chat (SPEC 8.6, 3.1, P4-11).
// Scheduled runs start no turn; they only add a notice. A failure, and a
// success that clears a flag, are written into Mother's chat at once, as
// an aside in her last turn, so the user sees them there; while she is in
// a turn they wait for her next request, so the notice never comes
// between a tool call and its result. Other successes aren't written one
// by one, as a schedule every minute would fill her history: the newest
// per pipeline waits for her next request, saying how many before it
// worked too.

// RunNotice is a scheduled or catch-up run's end, for Mother.
type RunNotice struct {
	Pipeline string
	Run      id.Run
	Trigger  string // schedule or catch_up
	State    string // failed, partial or success
	At       time.Time
	Error    string
	Outside  bool // Error can quote data from outside the project
	// Chat is the chat that started the run, or "".
	Chat id.Chat
	// Failures is the pipeline's scheduled failures in a row after this
	// run; Before, before it. Flag is the count that flags it.
	Failures, Before, Flag int
	// Repeats is how many times the same failure happened since Since
	// without a notice of its own.
	Repeats int
	Since   time.Time
	// Earlier is how many successes of the pipeline before this one were
	// folded into it since EarlierSince (takeRuns).
	Earlier      int
	EarlierSince time.Time
	// Dropped, when not 0, makes this the line for notices dropped over
	// runWaitingMax, the oldest from At; it has no run of its own.
	Dropped int
}

// runNoticeMax is about the most a run notice holds, in characters.
const runNoticeMax = 1000

// failed reports a run that ended failed or partial.
func (n RunNotice) failed() bool { return n.State == "failed" || n.State == "partial" }

// cleared reports a success that ended a flagged streak.
func (n RunNotice) cleared() bool { return n.State == "success" && n.Flag > 0 && n.Before >= n.Flag }

// Text is the notice the model reads, as 3.1 shows it: "[run daily_btc
// finished 2026-09-27 08:00: failed: step fetch failed: …; run_status
// r_… has the details]". The error is the run's, cleaned like a page
// notice's values, and the whole is cut to runNoticeMax.
func (n RunNotice) Text() string {
	if n.Dropped > 0 {
		were := "were"
		if n.Dropped == 1 {
			were = "was"
		}
		return fmt.Sprintf("[%d earlier run %s since %s %s dropped, as too many waited; run_status shows the runs]",
			n.Dropped, noticesWord(n.Dropped), n.At.Local().Format("2006-01-02 15:04"), were)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "run %s finished %s: %s", clean(n.Pipeline), n.At.Local().Format("2006-01-02 15:04"), clean(n.State))
	if n.Trigger == "catch_up" {
		b.WriteString(" (a catch-up run for missed times)")
	}
	if e := clean(n.Error); e != "" && n.failed() {
		b.WriteString(": " + e)
	}
	if n.Repeats > 0 {
		fmt.Fprintf(&b, "; the same failure %d more %s since %s", n.Repeats, times(n.Repeats), n.Since.Local().Format("15:04"))
	}
	if n.failed() && n.Flag > 0 && n.Failures >= n.Flag {
		fmt.Fprintf(&b, "; its scheduled runs failed %d times in a row, so it is flagged; its schedule keeps running", n.Failures)
	}
	if n.Earlier > 0 {
		fmt.Fprintf(&b, "; %d earlier scheduled %s since %s worked too", n.Earlier, runs(n.Earlier), n.EarlierSince.Local().Format("2006-01-02 15:04"))
	}
	if n.cleared() {
		fmt.Fprintf(&b, "; this ends %d failures in a row, and the flag is cleared", n.Before)
	}
	tail := fmt.Sprintf("; run_status %s has the details", n.Run)
	text := b.String()
	if r := []rune(text); len(r) > runNoticeMax-len(tail)-2 {
		text = cutNotice(r, runNoticeMax-len(tail)-3)
	}
	return "[" + text + tail + "]"
}

// runWaiting are a project's run notices waiting for Mother's next
// request: failures that came while she was in a turn, in order, and the
// newest success per pipeline.
type runWaiting struct {
	mother    id.Chat // the chat the notices in now wait for
	now       []RunNotice
	successes map[string]*successWaiting
	// dropped is how many failures were dropped over runWaitingMax, the
	// oldest at droppedSince; Mother reads one line for them.
	dropped      int
	droppedSince time.Time
}

// successWaiting is the newest success of a pipeline, and how many came
// before it since the oldest of them.
type successWaiting struct {
	n       RunNotice
	earlier int
	since   time.Time
}

// RunEnded tells Mother of a scheduled run's end. It doesn't block: a
// notice written at once is written in the background.
func (o *Orchestrator) RunEnded(p id.Project, n RunNotice) {
	if n.failed() || n.cleared() {
		// A success of the pipeline that waits is older news: Mother
		// mustn't read it after this one.
		o.mu.Lock()
		if w := o.runs[p]; w != nil {
			if s := w.successes[n.Pipeline]; s != nil && !s.n.At.After(n.At) {
				delete(w.successes, n.Pipeline)
			}
		}
		o.mu.Unlock()
		if err := o.enter(); err != nil {
			return
		}
		go func() {
			defer o.leave()
			ctx, cancel := context.WithTimeout(o.ctx, runNoticeWait)
			defer cancel()
			if mother, err := o.runNoticeNow(ctx, p, n); err != nil {
				// Kept for her next request, or the end of her turn.
				o.putBackRuns(p, mother, []RunNotice{n})
				o.d.Log.Warn("agent: the run notice for Mother isn't written now; it waits for her next request",
					"project", p, "pipeline", n.Pipeline, "run", n.Run, "err", err)
			}
		}()
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.waitingRuns(p).addSuccess(n)
}

// runWaitingMax bounds the failures and clears that wait for Mother: a
// project whose notices can't be written (it opens read-only) and whose
// Mother isn't used keeps the newest ones only.
const runWaitingMax = 50

// addSuccess keeps n as the pipeline's newest success, counting the one
// it replaces; a success older than one kept, or than a failure or a
// clear that waits for the pipeline, is counted or dropped instead, as
// older news. o.mu is held.
func (w *runWaiting) addSuccess(n RunNotice) {
	since := n.EarlierSince
	if since.IsZero() {
		since = n.At
	}
	if s := w.successes[n.Pipeline]; s != nil {
		if s.n.At.After(n.At) {
			s.earlier += 1 + n.Earlier
			if since.Before(s.since) {
				s.since = since
			}
			return
		}
		n.Earlier += 1 + s.earlier
		if s.since.Before(since) {
			since = s.since
		}
	}
	if slices.ContainsFunc(w.now, func(f RunNotice) bool { return f.Pipeline == n.Pipeline && f.At.After(n.At) }) {
		delete(w.successes, n.Pipeline)
		return
	}
	earlier := n.Earlier
	n.Earlier, n.EarlierSince = 0, time.Time{}
	w.successes[n.Pipeline] = &successWaiting{n: n, earlier: earlier, since: since}
}

// addNow keeps failures and clears for Mother's next request, in the
// order they ended, at most runWaitingMax: over that, the oldest plain
// failure goes first, so a noisy pipeline doesn't push out another's
// flag or clear; a flag or clear goes only when nothing else is left.
// It returns how many it dropped. o.mu is held.
func (w *runWaiting) addNow(ns ...RunNotice) int {
	dropped := 0
	for _, n := range ns {
		if n.Dropped > 0 {
			w.dropped += n.Dropped
			if w.droppedSince.IsZero() || n.At.Before(w.droppedSince) {
				w.droppedSince = n.At
			}
			continue
		}
		w.now = append(w.now, n)
	}
	slices.SortStableFunc(w.now, func(a, b RunNotice) int { return a.At.Compare(b.At) })
	for len(w.now) > runWaitingMax {
		i := slices.IndexFunc(w.now, func(n RunNotice) bool { return !n.cleared() && !(n.Flag > 0 && n.Failures >= n.Flag) })
		if i < 0 {
			i = 0
		}
		if w.droppedSince.IsZero() || w.now[i].At.Before(w.droppedSince) {
			w.droppedSince = w.now[i].At
		}
		w.now = slices.Delete(w.now, i, i+1)
		w.dropped++
		dropped++
	}
	return dropped
}

// takeNow returns the failures and clears that wait, with the line for
// those dropped first, and forgets them. o.mu is held.
func (w *runWaiting) takeNow() []RunNotice {
	ns := w.now
	if w.dropped > 0 {
		ns = append([]RunNotice{{Dropped: w.dropped, At: w.droppedSince}}, ns...)
	}
	w.now, w.dropped, w.droppedSince = nil, 0, time.Time{}
	return ns
}

// logDropped logs notices dropped over runWaitingMax.
func (o *Orchestrator) logDropped(p id.Project, n int) {
	if n > 0 {
		o.d.Log.Warn("agent: run notices for Mother dropped, as too many waited", "project", p, "dropped", n, "max", runWaitingMax)
	}
}

// runNoticeWait bounds the write of a notice at once.
const runNoticeWait = 30 * time.Second

// waitingRuns is p's waiting run notices. o.mu is held.
func (o *Orchestrator) waitingRuns(p id.Project) *runWaiting {
	if o.runs == nil {
		o.runs = map[id.Project]*runWaiting{}
	}
	w := o.runs[p]
	if w == nil {
		w = &runWaiting{successes: map[string]*successWaiting{}}
		o.runs[p] = w
	}
	return w
}

// runNoticeNow writes n into Mother's chat as an aside in her last turn,
// or keeps it for her next request while she is in a turn. The project is
// opened quietly: a scheduled run isn't the user opening it.
func (o *Orchestrator) runNoticeNow(ctx context.Context, p id.Project, n RunNotice) (id.Chat, error) {
	proj, err := o.d.Projects.OpenQuietly(ctx, p)
	if err != nil {
		return "", err
	}
	defer proj.Release()
	if proj.ReadOnly() {
		return "", fmt.Errorf("the project is open read-only")
	}
	m, err := proj.Chats.EnsureMother(ctx)
	if err != nil {
		return "", err
	}
	if n.Chat == m.ID {
		return m.ID, nil // a run she started herself: its finish notice tells her (8.3)
	}
	cs := o.state(p, m.ID)
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if cs.runner {
		o.mu.Lock()
		w := o.waitingRuns(p)
		w.mother = m.ID
		dropped := w.addNow(n)
		o.mu.Unlock()
		o.logDropped(p, dropped)
		return m.ID, nil
	}
	if err := o.load(ctx, cs, proj); err != nil {
		return m.ID, err
	}
	msg := runMessage(m.ID, max(cs.turn, 1), []RunNotice{n})
	return m.ID, o.writeRuns(ctx, cs, proj, msg)
}

// writeRuns writes a message of run notices; runWriteFails, a test's,
// makes it fail first.
func (o *Orchestrator) writeRuns(ctx context.Context, cs *chatState, proj *project.Project, m chat.Message) error {
	if f := o.runWriteFails; f != nil {
		if err := f(); err != nil {
			return err
		}
	}
	_, err := o.write(ctx, cs, proj, m)
	return err
}

// readNotices marks turn t as readRows does when its request, built from
// ms, is the first to carry a notice with outside data (8.8). A run notice
// written between turns is in the turn before, which didn't read it, and so
// can a page notice be whose request failed. So t gets a mark of its own,
// as from history cards: it outlives a restart, and a card that shows t
// counts too. What was read is told from the messages alone, so a failed
// request, Retry, a rewind and Clear need nothing else.
func (r *runner) readNotices(ctx context.Context, t *turn, ms []chat.Message) {
	n := unreadNotice(ms)
	if n == 0 {
		return
	}
	r.readRows(t.n)
	if n == t.n || slices.ContainsFunc(ms, func(m chat.Message) bool { return m.Turn == t.n && slices.ContainsFunc(m.Parts, cardMark) }) {
		return
	}
	mark := chat.Notice{Kind: chat.NoticeCardOutside, Target: cardRows, Text: fmt.Sprintf("[turn %d read a notice with outside data from before it]", t.n)}
	if err := r.writeNotice(ctx, t, mark); err != nil {
		r.o.d.Log.Warn("agent: the mark of a notice with outside data", "project", r.cs.key.p, "chat", r.cs.key.c, "turn", t.n, "err", err)
	}
}

// unreadNotice is the turn of the first notice in ms with outside data that
// the model hasn't answered after, 0 for none. An answer is stored only
// once the model gave one.
func unreadNotice(ms []chat.Message) int {
	n := 0
	for _, m := range ms {
		switch {
		case m.Role == chat.RoleAssistant:
			n = 0
		case n == 0 && slices.ContainsFunc(m.Parts, outsideNotice):
			n = m.Turn
		}
	}
	return n
}

// outsideNotice reports whether p is a notice with outside data: a failed
// run's error or a page's filter values (Notice.Outside).
func outsideNotice(p chat.Part) bool { return p.Notice != nil && p.Notice.Outside }

// putBackRuns keeps notices that couldn't be written for Mother's next
// request: failures and clears before those waiting, a success unless a
// newer notice of its pipeline waits (then it is counted in that
// success, or dropped behind a failure).
func (o *Orchestrator) putBackRuns(p id.Project, mother id.Chat, ns []RunNotice) {
	o.mu.Lock()
	w := o.waitingRuns(p)
	if w.mother == "" {
		w.mother = mother
	}
	var now []RunNotice
	for _, n := range ns {
		if n.failed() || n.cleared() || n.Dropped > 0 {
			now = append(now, n)
		}
	}
	dropped := w.addNow(now...)
	for _, n := range ns {
		if !n.failed() && !n.cleared() && n.Dropped == 0 {
			w.addSuccess(n)
		}
	}
	o.mu.Unlock()
	o.logDropped(p, dropped)
}

// runMessage is notices as one user message of notices in turn.
func runMessage(c id.Chat, turn int, ns []RunNotice) chat.Message {
	parts := make([]chat.Part, len(ns))
	for i, n := range ns {
		target := ""
		if n.Run != "" {
			target = "run:" + string(n.Run)
		}
		parts[i] = chat.Part{Kind: chat.PartNotice, Notice: &chat.Notice{Kind: chat.NoticeRunFinished, Text: n.Text(), Target: target, Outside: n.Outside && n.failed()}}
	}
	return chat.Message{Chat: c, Turn: turn, Role: chat.RoleUser, Parts: parts}
}

// takeRuns returns p's waiting run notices, oldest first, and forgets
// them: the failures and the newest success of each pipeline, saying how
// many before it worked too, in the order they ended. Notices that
// can't be written go back (putBackRuns).
func (o *Orchestrator) takeRuns(p id.Project) []RunNotice {
	o.mu.Lock()
	w := o.runs[p]
	delete(o.runs, p)
	o.mu.Unlock()
	if w == nil {
		return nil
	}
	out := w.takeNow()
	var ss []*successWaiting
	for _, s := range w.successes {
		ss = append(ss, s)
	}
	for _, s := range ss {
		n := s.n
		n.Earlier, n.EarlierSince = s.earlier, s.since
		out = append(out, n)
	}
	// The line for those dropped first, then in the order they ended.
	slices.SortStableFunc(out, func(a, b RunNotice) int {
		if (a.Dropped > 0) != (b.Dropped > 0) {
			if a.Dropped > 0 {
				return -1
			}
			return 1
		}
		return a.At.Compare(b.At)
	})
	return out
}

func noticesWord(n int) string {
	if n == 1 {
		return "notice"
	}
	return "notices"
}

func times(n int) string {
	if n == 1 {
		return "time"
	}
	return "times"
}

func runs(n int) string {
	if n == 1 {
		return "run"
	}
	return "runs"
}

// runNotices writes Mother's waiting run notices into turn t, as one user
// message, as the page notice is. Other chats get none. It is best
// effort.
func (r *runner) runNotices(ctx context.Context, t *turn) {
	if t.ch.Kind != chat.KindMother {
		return
	}
	ns := r.o.takeRuns(r.cs.key.p)
	if len(ns) == 0 {
		return
	}
	msg := runMessage(t.ch.ID, t.n, ns)
	if err := r.o.writeRuns(ctx, r.cs, r.p, msg); err != nil {
		r.o.putBackRuns(r.cs.key.p, t.ch.ID, ns)
		r.o.d.Log.Error("agent: writing the run notices; they wait for the next request", "project", r.cs.key.p, "chat", r.cs.key.c, "err", err)
	}
}

// flushRuns writes the failures that waited for Mother's next request
// when her runner ends without one, so they show at once after all. The
// waiting successes stay for her next request. cs.mu is held.
func (o *Orchestrator) flushRuns(cs *chatState, proj *project.Project) {
	o.mu.Lock()
	w := o.runs[cs.key.p]
	if w == nil || len(w.now) == 0 || w.mother != "" && w.mother != cs.key.c {
		o.mu.Unlock()
		return
	}
	if w.mother == "" {
		// Put back before Mother's chat was known (the project didn't
		// open): this chat's end flushes them if it is hers. A lookup
		// only: a flush never makes her chat.
		o.mu.Unlock()
		ctx, cancel := context.WithTimeout(context.WithoutCancel(o.ctx), runNoticeWait)
		c, err := proj.Chats.Chat(ctx, cs.key.c)
		cancel()
		if err != nil {
			// A chat deleted since, or a slow store: they wait for
			// Mother's next request.
			o.d.Log.Debug("agent: run notices not flushed; the chat isn't found", "project", cs.key.p, "chat", cs.key.c, "err", err)
			return
		}
		if c.Kind != chat.KindMother {
			return
		}
		o.mu.Lock()
		if w = o.runs[cs.key.p]; w == nil || len(w.now) == 0 || w.mother != "" && w.mother != cs.key.c {
			o.mu.Unlock()
			return
		}
		w.mother = cs.key.c
	}
	ns := w.takeNow()
	o.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(o.ctx), runNoticeWait)
	defer cancel()
	msg := runMessage(cs.key.c, max(cs.turn, 1), ns)
	if err := o.writeRuns(ctx, cs, proj, msg); err != nil {
		o.putBackRuns(cs.key.p, cs.key.c, ns)
		o.d.Log.Warn("agent: the run notices for Mother aren't written; they wait for her next request", "project", cs.key.p, "err", err)
	}
}
