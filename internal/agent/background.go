package agent

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/config"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/limit"
	"github.com/amir-saatchi/jenab/internal/pipeline"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/provider"
	"github.com/amir-saatchi/jenab/internal/store"
	"github.com/amir-saatchi/jenab/internal/tool"
)

// Background tasks and finish turns (SPEC 8.3, P4-09). A task goes on
// after the call that started it, such as a pipeline run. When it ends,
// its chat gets one finish notice, which starts a turn of its own.
//
//   - The chat's store holds a row for each task until its notice is
//     written, in the same transaction (store.ChatTask). So a task that
//     ends in the middle of a turn, before its call's answer is stored,
//     or while the app is closed is told at the next look, and never
//     twice.
//   - How a task ended is asked for (Deps.TaskEnd), not sent: TaskEnded
//     only says that it is time to look. The other looks are the end of
//     each turn and of a refresh, when Clear, a rewind or its undo left
//     the chat idle, when it is archived, and when the project opens
//     (TasksAtOpen).
//   - Notices that are due together are one message, so one turn.
//   - A chat whose last turn stopped on an error keeps its notices until
//     *Retry* or the user's next message, as a new turn would take the
//     *Retry* away. After Stop, they wait for the user's next message.
//   - Some notices start no turn: an archived chat's, those of tasks from
//     before a Clear, those after maxAppTurns turns in a row that the app
//     started, and those that come while Undo rewind is offered, which a
//     new turn would take away.
//   - A finish turn that the app's end cut short goes on at the next open,
//     once, with what its caps have left; then it waits for *Retry*.
//
// A turn that starts with a finish notice is one the app started: that is
// told from its messages, so Retry and a restart know it too. It has
// lower caps, waits in the background queue, and keeps Auto's marks. Once
// the user writes in it, it has a user turn's caps.

// finishTasks writes the notices of the chat's tasks that have ended and
// queues their turn. It reports whether a turn is queued; the caller runs
// it. cs.mu is held, and the chat is in no turn.
func (o *Orchestrator) finishTasks(ctx context.Context, cs *chatState, proj *project.Project) (bool, error) {
	if o.d.TaskEnd == nil || proj.ReadOnly() {
		return false, nil
	}
	tasks, err := proj.Chats.ChatTasks(ctx, cs.key.c)
	if err != nil || len(tasks) == 0 {
		return false, err
	}
	if err := o.load(ctx, cs, proj); err != nil {
		return false, err
	}
	ch, err := proj.Chats.Chat(ctx, cs.key.c)
	if err != nil {
		return false, err
	}
	if (cs.failed || cs.stopped) && !ch.Archived {
		return false, nil
	}
	m := chat.Message{Chat: cs.key.c, Turn: cs.turn + 1, Role: chat.RoleUser}
	var ids []string
	starts, outside := false, false
	for _, t := range tasks {
		end, err := o.d.TaskEnd(ctx, proj, t.ID)
		if err != nil {
			// The others are still told; this one waits for the next look.
			o.d.Log.Warn("agent: how a background task ended can't be read", "project", cs.key.p, "chat", cs.key.c, "task", t.ID, "err", err)
			continue
		}
		if end == nil {
			continue
		}
		ids = append(ids, t.ID)
		starts, outside = starts || t.Turn > 0, outside || end.Outside // turn 0: from before a Clear
		m.Parts = append(m.Parts, chat.Part{Kind: chat.PartNotice, Notice: &chat.Notice{Kind: chat.NoticeTaskFinished, Text: taskNotice(end.Text), Target: t.ID, Outside: end.Outside}})
	}
	if len(ids) == 0 {
		return false, nil
	}
	undo, err := undoOffered(ctx, proj, cs.key.c)
	if err != nil {
		return false, err
	}
	if undo && cs.turn == 0 {
		return false, nil // there is no turn to add it to without closing the undo
	}
	row, err := appTurns(ctx, proj, cs.key.c, cs.turn)
	if err != nil {
		return false, err
	}
	starts = starts && !ch.Archived && !undo && row < maxAppTurns
	if !starts {
		m.Turn = max(cs.turn, 1)
		for _, p := range m.Parts {
			p.Notice.Kind = chat.NoticeRunFinished
		}
	} else if row+1 == maxAppTurns {
		m.Parts = append(m.Parts, notePart(lastAppTurn))
	}
	cs.pub.Lock()
	m, seq, err := proj.Chats.TellChatTasks(ctx, ids, m)
	if err == nil {
		cs.bumpSeq(seq)
		for i, p := range m.Parts {
			o.pub.Part(chat.PartDone{Project: proj.ID, Chat: m.Chat, Seq: seq, Message: m.ID, Turn: m.Turn, Index: i, Part: p})
		}
	}
	cs.pub.Unlock()
	if err != nil || !starts {
		return false, err
	}
	cs.turn, cs.queued, cs.byUser, cs.failed, cs.queuedOutside = m.Turn, true, false, false, outside
	return true, nil
}

// maxAppTurns is how many turns in a row the app starts in a chat without
// a message from the user, so an agent that starts a run in each doesn't
// go on for ever.
const maxAppTurns = 3

// lastAppTurn ends the finish notice of the last of them. The same for
// every model (1).
const lastAppTurn = "[this is the last turn here that starts by itself until the user writes: what you start in the background now still gets its finish notice, but no turn follows it, so tell the user what is left to do]"

// appTurns counts the turns up to last that the app started one after
// another, at most maxAppTurns, from the stored messages.
func appTurns(ctx context.Context, proj *project.Project, c id.Chat, last int) (int, error) {
	if last == 0 {
		return 0, nil
	}
	ms, _, err := proj.Chats.Messages(ctx, c, max(1, last-maxAppTurns+1), last)
	if err != nil {
		return 0, err
	}
	n := 0
	for end := len(ms); end > 0; {
		first := end - 1
		for first > 0 && ms[first-1].Turn == ms[end-1].Turn {
			first--
		}
		if !startedByApp(ms[first:end]) {
			break
		}
		n, end = n+1, first
	}
	return n, nil
}

// undoOffered reports whether the chat's last rewind can be undone.
func undoOffered(ctx context.Context, proj *project.Project, c id.Chat) (bool, error) {
	rs, err := proj.Chats.Rewinds(ctx, c)
	return len(rs) > 0 && rs[len(rs)-1].Undoable, err
}

// saveStop stores that the user stopped the chat's turn, so its notices
// wait after a restart too. Stop itself can't: it returns at once. cs.mu is
// held.
func (o *Orchestrator) saveStop(ctx context.Context, cs *chatState, proj *project.Project) {
	if !cs.stopNew {
		return
	}
	wctx, cancel := writing(ctx)
	defer cancel()
	if err := proj.Chats.SetStopped(wctx, cs.key.c, true); err != nil {
		o.d.Log.Warn("agent: that the user stopped the chat isn't stored; a restart may give its finish notices", "project", cs.key.p, "chat", cs.key.c, "err", err)
		return
	}
	cs.stopNew = false
}

// taskNotice is a finish notice from its text, cleaned and cut as a run
// notice's.
func taskNotice(text string) string {
	text = clean(text)
	if r := []rune(text); len(r) > runNoticeMax-2 {
		text = cutNotice(r, runNoticeMax-3)
	}
	return "[" + text + "]"
}

// TaskEnded says that a background task ended: its chat gets the finish
// notice now, or at the end of its turn. It doesn't block, and a task no
// chat waits for is nothing.
func (o *Orchestrator) TaskEnded(p id.Project, task string) {
	o.tellTasks(p, func(t store.ChatTask) bool { return t.ID == task })
}

// TasksAtOpen goes on with the finish turns that the project's close cut
// short, and gives the finish notices of tasks that ended while it was
// closed. It doesn't block.
func (o *Orchestrator) TasksAtOpen(p id.Project) {
	o.look(func(ctx context.Context) {
		if err := o.resumeChats(ctx, p); err != nil && ctx.Err() == nil {
			o.d.Log.Warn("agent: a finish turn that was cut short doesn't go on now; it does at the project's next open", "project", p, "err", err)
		}
		o.tellNow(ctx, p, func(store.ChatTask) bool { return true })
	})
}

// Archived says that the chat was archived: its page notice is dropped,
// and finish notices it held back are written, as no turn follows them.
func (o *Orchestrator) Archived(p id.Project, c id.Chat) {
	o.PageClosed(p, c)
	o.tellChatTasks(p, c)
}

// tellTasks looks at the chats of the project's tasks that which picks.
func (o *Orchestrator) tellTasks(p id.Project, which func(store.ChatTask) bool) {
	o.look(func(ctx context.Context) { o.tellNow(ctx, p, which) })
}

// tellChatTasks looks at the chat's own tasks.
func (o *Orchestrator) tellChatTasks(p id.Project, c id.Chat) {
	o.tellTasks(p, func(t store.ChatTask) bool { return t.Chat == c })
}

// look runs a look in the background, bounded.
func (o *Orchestrator) look(fn func(context.Context)) {
	if o.d.TaskEnd == nil || o.enter() != nil {
		return
	}
	go func() {
		defer o.leave()
		ctx, cancel := context.WithTimeout(o.ctx, runNoticeWait)
		defer cancel()
		fn(ctx)
	}()
}

func (o *Orchestrator) tellNow(ctx context.Context, p id.Project, which func(store.ChatTask) bool) {
	if err := o.tellChats(ctx, p, which); err != nil && ctx.Err() == nil {
		o.d.Log.Warn("agent: a finish notice isn't written now; it comes at the chat's next turn or the project's next open", "project", p, "err", err)
	}
}

func (o *Orchestrator) tellChats(ctx context.Context, p id.Project, which func(store.ChatTask) bool) error {
	proj, err := o.d.Projects.OpenQuietly(ctx, p)
	if err != nil {
		return err
	}
	defer proj.Release()
	tasks, err := proj.Chats.ChatTasks(ctx, "")
	if err != nil {
		return err
	}
	var chats []id.Chat
	for _, t := range tasks {
		if which(t) && !slices.Contains(chats, t.Chat) {
			chats = append(chats, t.Chat)
		}
	}
	var errs []error
	for _, c := range chats {
		errs = append(errs, o.tellChat(ctx, p, c))
	}
	return errors.Join(errs...)
}

// tellChat writes the chat's finish notices and starts their turn, unless
// a runner is at work: it looks itself when its turns are done.
func (o *Orchestrator) tellChat(ctx context.Context, p id.Project, c id.Chat) error {
	return o.startIn(ctx, p, c, o.finishTasks)
}

// startIn queues a turn with queue and runs it, unless the chat is in one.
// queue is called with cs.mu held.
func (o *Orchestrator) startIn(ctx context.Context, p id.Project, c id.Chat, queue func(context.Context, *chatState, *project.Project) (bool, error)) error {
	proj, err := o.d.Projects.OpenQuietly(ctx, p) // the runner's lease
	if err != nil {
		return err
	}
	defer func() {
		if proj != nil {
			proj.Release()
		}
	}()
	cs := o.state(p, c)
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if cs.runner || cs.queued {
		return nil
	}
	queued, err := queue(ctx, cs, proj)
	if !queued {
		return err
	}
	if !cs.refresh.on { // a refresh starts the runner at its end
		o.startRunner(cs, proj)
		proj = nil
	}
	o.publishStatus(cs)
	return nil
}

// resumeChats goes on with the project's finish turns that have no answer:
// the app ended before or during them.
func (o *Orchestrator) resumeChats(ctx context.Context, p id.Project) error {
	proj, err := o.d.Projects.OpenQuietly(ctx, p)
	if err != nil {
		return err
	}
	defer proj.Release()
	if proj.ReadOnly() {
		return nil
	}
	chats, err := proj.Chats.FinishTurnChats(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, c := range chats {
		errs = append(errs, o.startIn(ctx, p, c, o.resume))
	}
	return errors.Join(errs...)
}

// resume queues the chat's last turn again if the app started it and it
// has no answer. One that failed waits for *Retry*, and one the user
// stopped for the user. A turn goes on by itself once, which is stored
// before it starts: one that ends the app each time would be paid for at
// each open. After that, or with nothing left of its caps, it is a failed
// turn, whose notice says so and offers *Retry*. A turn that waited for an
// approval goes on too: its call has a result that says it was cut short,
// so the model asks again if it still needs it. cs.mu is held.
func (o *Orchestrator) resume(ctx context.Context, cs *chatState, proj *project.Project) (bool, error) {
	if err := o.load(ctx, cs, proj); err != nil || cs.failed || cs.stopped || cs.turn == 0 {
		return false, err
	}
	ms, _, err := proj.Chats.Messages(ctx, cs.key.c, cs.turn, cs.turn)
	if err != nil || !startedByApp(ms) || hasEnded(ms) {
		return false, err
	}
	s, err := spentIn(ctx, proj, cs.key.c, ms)
	if err != nil {
		return false, err
	}
	first, left := false, s.left(o.d.Settings().LLM)
	if left {
		if first, err = proj.Chats.SetResumed(ctx, cs.key.c, ms[0].ID); err != nil {
			return false, err
		}
	}
	if !first {
		text := appClosedAgain
		if !left {
			text = appClosedAtCap
		}
		_, err := o.write(ctx, cs, proj, chat.Message{Chat: cs.key.c, Turn: cs.turn, Role: chat.RoleUser,
			Parts: []chat.Part{{Kind: chat.PartNotice, Notice: &chat.Notice{Kind: chat.NoticeTurnFailed, Text: text}}}})
		cs.failed = err == nil
		return false, err
	}
	web, rows := outsideTurns(o.d.Tools, ms)
	cs.queued, cs.byUser, cs.queuedOutside = true, false, web > 0 || rows > 0
	return true, nil
}

// The notices of a finish turn that doesn't go on by itself at an open.
const (
	appClosedAgain = "[the turn stopped: the app closed during it again. Use Retry to go on.]"
	appClosedAtCap = "[the turn stopped: the app closed during it, and it had used its limit for turns the app starts. Use Retry to go on.]"
)

// spent is what a turn has used of its caps.
type spent struct {
	requests, subRequests, output int
}

// left reports whether a turn the app started has room for its last
// request, at least.
func (s spent) left(l config.LLMSettings) bool {
	t := turn{output: s.output, set: config.Settings{LLM: l}}
	left, keep := t.room()
	return s.requests == 0 || s.requests+s.subRequests < l.SystemTurnMaxRequests && left >= keep
}

// spentIn is what the turn with the messages ms has used, and its
// subagents: their transcripts are newer than its first message. The answer
// and the subagent's run that the app's end cut short may not be stored;
// then they aren't counted.
func spentIn(ctx context.Context, proj *project.Project, c id.Chat, ms []chat.Message) (spent, error) {
	var s spent
	for _, m := range ms {
		if m.Role == chat.RoleAssistant {
			s.requests++
			s.output += m.Usage.Output
		}
	}
	if s.requests == 0 {
		return s, nil
	}
	for after := transcriptDir(c) + string(ms[0].ID); ; {
		l, err := proj.DB.ListObjects(ctx, transcriptDir(c), after, 0)
		if err != nil {
			return s, err
		}
		for _, ob := range l.Objects {
			tr, err := readTranscript(ctx, proj.DB, ob.Key)
			if err != nil {
				return s, err
			}
			s.subRequests += tr.Requests
			s.output += tr.Usage.Output
		}
		if after = l.Next; after == "" {
			return s, nil
		}
	}
}

// hasEnded reports whether ms, a turn's messages, end as a turn does that
// ran to its end: with an answer, or with a notice of why there is none.
// The last request's answer can have calls, which aren't run: with text it
// is an answer too.
func hasEnded(ms []chat.Message) bool {
	for i := len(ms) - 1; i >= 0; i-- {
		m := ms[i]
		if notHowEnded(m) {
			continue
		}
		last := m.Parts[len(m.Parts)-1]
		switch {
		case m.Role == chat.RoleTool:
			return last.ToolResult != nil && last.ToolResult.Text == notRunAtLimit && i > 0 &&
				slices.ContainsFunc(ms[i-1].Parts, func(p chat.Part) bool { return p.Text != nil && strings.TrimSpace(p.Text.Text) != "" })
		case m.Role == chat.RoleAssistant:
			return !slices.ContainsFunc(m.Parts, func(p chat.Part) bool { return p.ToolCall != nil || p.Text != nil && p.Text.Stopped })
		case last.Notice != nil:
			return last.Notice.Kind == chat.NoticeAnswerCut || last.Notice.Kind == chat.NoticeTurnFailed
		}
		return false
	}
	return false
}

// startsTurn reports whether m, a turn's first message, is a finish
// notice: the app started the turn. A notice without a turn has another
// kind.
func startsTurn(m chat.Message) bool {
	return slices.ContainsFunc(m.Parts, func(p chat.Part) bool { return p.Notice != nil && p.Notice.Kind == chat.NoticeTaskFinished })
}

// startedByApp reports whether ms, one turn's messages, are a turn the
// app started and the user didn't write in.
func startedByApp(ms []chat.Message) bool {
	return len(ms) > 0 && startsTurn(ms[0]) && !slices.ContainsFunc(ms, byHand)
}

// byHand reports whether the user wrote m.
func byHand(m chat.Message) bool {
	return m.Role == chat.RoleUser && slices.ContainsFunc(m.Parts, func(p chat.Part) bool { return p.Text != nil || p.Image != nil })
}

// takenOver reports whether the user wrote in ms, the messages of a turn a
// finish notice started, before the model did, and no notice brought
// outside data: then it is the user's turn from its start, also for Auto's
// marks (8.8, Send).
func takenOver(ms []chat.Message) bool {
	mine := false
	for _, m := range ms {
		if m.Role == chat.RoleAssistant {
			break
		}
		if slices.ContainsFunc(m.Parts, outsideNotice) {
			return false
		}
		mine = mine || byHand(m)
	}
	return mine
}

// readStart tells whether the app started turn t, from its messages, and
// what such a turn that goes on has used of its caps.
func (r *runner) readStart(ctx context.Context, t *turn) error {
	ms, _, err := r.p.Chats.Messages(ctx, t.ch.ID, t.n, t.n)
	if err != nil {
		return err
	}
	if !startedByApp(ms) {
		return nil
	}
	t.app, t.first, t.byUser = true, ms[0].ID, false
	if r.byUser { // Retry gives it its caps again
		return nil
	}
	s, err := spentIn(ctx, r.p, t.ch.ID, ms)
	t.requests, t.subRequests, t.output = s.requests, s.subRequests, s.output
	return err
}

// byApp reports whether t is a turn the app started that the user hasn't
// written in.
func (r *runner) byApp(t *turn) bool {
	if !t.app {
		return false
	}
	r.cs.mu.Lock()
	defer r.cs.mu.Unlock()
	return r.cs.lastUser <= t.first
}

// lastDue reports whether the turn's next request is its last (8.3). For a
// turn the app started, it is once two answers of the kept size don't fit.
func (r *runner) lastDue(t *turn) bool {
	if !r.byApp(t) {
		return t.requests+1 >= t.set.LLM.TurnMaxRequests
	}
	left, keep := t.room()
	return t.requests+t.subRequests+1 >= t.set.LLM.SystemTurnMaxRequests || left < 2*keep
}

// room is the output tokens left to a turn the app started, and how many of
// them are kept for its last answer.
func (t *turn) room() (left, keep int) {
	most := t.set.LLM.SystemTurnMaxTokens
	return most - t.output, most / 5
}

// minAnswerTokens is the least output a request of such a turn may use:
// with less, a model that thinks first can use it all up before it writes
// a word. It doesn't decide which request is the last. So a cap under five
// times it can be passed, as each of the turn's last two answers (three
// with a subagent) may use this much where a fifth of the cap was kept:
// 2*(minAnswerTokens-cap/5) at most, or 3*. One that a check asks for
// after the last (turn.again) comes on top.
const minAnswerTokens = 4000

// limitOutput limits the turn's request to the output tokens left to a
// turn the app started, so one long answer can't pass its cap by more
// than minAnswerTokens allows.
func (r *runner) limitOutput(t *turn, req *provider.Request, last bool) {
	if !r.byApp(t) {
		return
	}
	left, keep := t.room()
	if last {
		r.setMaxTokens(t, req, max(left, keep)) // keep: the request a check asks for after the last (turn.again)
	} else {
		r.setMaxTokens(t, req, left-keep)
	}
}

// limitSub is limitOutput and lastDue for a subagent's next request, which
// counts in the turn: the last leaves a request and the kept tokens to the
// turn itself.
func (r *runner) limitSub(t *turn, req *provider.Request) (last bool) {
	if !r.byApp(t) {
		return false
	}
	left, keep := t.room()
	last = t.requests+t.subRequests+2 >= t.set.LLM.SystemTurnMaxRequests || left < 3*keep
	if last {
		r.setMaxTokens(t, req, max(left-keep, keep))
	} else {
		r.setMaxTokens(t, req, left-2*keep)
	}
	return last
}

// subRoom reports whether the turn has room for a subagent's request and
// its own last one.
func (r *runner) subRoom(t *turn) bool {
	left, keep := t.room()
	return !r.byApp(t) || t.requests+t.subRequests+2 <= t.set.LLM.SystemTurnMaxRequests && left >= 2*keep
}

// unknownMax is the most output asked for from a model whose own limit
// isn't known, as Refresh memory does with every model: a server may
// refuse a higher one.
const unknownMax = refreshMergeTokens

// setMaxTokens limits req to n output tokens, at least minAnswerTokens,
// unless the model or its window has no room for so many anyway: a server
// may refuse a limit over its own.
func (r *runner) setMaxTokens(t *turn, req *provider.Request, n int) {
	most := r.o.d.Models.OutputLimit(t.provider, strings.TrimPrefix(t.model, t.provider+"/"))
	if most == 0 {
		most = unknownMax + 1
	}
	n = max(n, minAnswerTokens)
	if n < most && (t.window == 0 || provider.EstimateTokens(*req)+n <= t.window) {
		req.MaxTokens = n
	}
}

// capText is the cap that made the turn's request its last, for the
// notice of a turn without an answer.
func (r *runner) capText(t *turn) string {
	set := t.set.LLM
	switch {
	case !r.byApp(t):
		return fmt.Sprintf("%d requests", set.TurnMaxRequests)
	case t.requests+t.subRequests < set.SystemTurnMaxRequests:
		return appTokensText(set.SystemTurnMaxTokens)
	}
	return fmt.Sprintf("%d requests for turns the app starts", set.SystemTurnMaxRequests)
}

func appTokensText(n int) string { return fmt.Sprintf("%d output tokens for turns the app starts", n) }

// timing is Env.Timing for r's project; nil without a scheduler.
func (r *runner) timing() func(store.Config) pipeline.Timing {
	if r.o.d.Timing == nil {
		return nil
	}
	return func(c store.Config) pipeline.Timing { return r.o.d.Timing(r.p.ID, c) }
}

// priority is t's place in the LLM and write queues (7.6).
func (r *runner) priority(t *turn) limit.Priority {
	if r.byApp(t) {
		return limit.Background
	}
	return limit.Interactive
}

// turnTasks is tool.Env.Tasks for the calls of one turn.
type turnTasks struct {
	r *runner
	t *turn

	mu      sync.Mutex
	running map[string]bool // tasks the turn was told still run
	ended   []string        // and those whose end it was told
}

// tasks is the turn's Env.Tasks; nil when the app gives no ends.
func (r *runner) tasks(t *turn) tool.Tasks {
	if r.o.d.TaskEnd == nil {
		return nil
	}
	if t.tasks == nil {
		t.tasks = &turnTasks{r: r, t: t, running: map[string]bool{}}
	}
	return t.tasks
}

func (b *turnTasks) Start(ctx context.Context, k tool.Task) error {
	chats, c := b.r.p.Chats, b.t.ch.ID
	tasks, err := chats.ChatTasks(ctx, c)
	if err != nil {
		return err
	}
	live := 0
	for _, t := range tasks {
		if end, err := b.r.o.d.TaskEnd(ctx, b.r.p, t.ID); err != nil {
			return err
		} else if end == nil {
			live++
		}
	}
	if n := b.t.set.LLM.MaxBackgroundTasksPerChat; live >= n {
		return tool.Errorf("Not started: %d background tasks of this chat still run, and that is the most it can have. Each one's finish notice follows; start this after one.", live)
	}
	// Before the start, so a task that ends at once is found.
	if err := chats.AddChatTask(ctx, store.ChatTask{ID: k.ID, Chat: c, Title: k.Title, Turn: b.t.n}); err != nil {
		return err
	}
	if err := k.Start(); err != nil {
		wctx, cancel := writing(ctx)
		defer cancel()
		if derr := chats.DropChatTasks(wctx, c, k.ID); derr != nil {
			b.r.o.d.Log.Error("agent: a task that didn't start stays noted", "chat", c, "task", k.ID, "err", derr)
		}
		return err
	}
	return nil
}

func (b *turnTasks) Asked(ctx context.Context, task string) (waits, notice bool, err error) {
	tasks, err := b.r.p.Chats.ChatTasks(ctx, b.t.ch.ID)
	if err != nil {
		return false, false, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.running[task], slices.ContainsFunc(tasks, func(t store.ChatTask) bool { return t.ID == task }), nil
}

func (b *turnTasks) Told(task string, ended bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !ended {
		b.running[task] = true
	} else if !slices.Contains(b.ended, task) {
		b.ended = append(b.ended, task)
	}
}

// told is how many ends the turn was told, for keep.
func (b *turnTasks) told() int {
	if b == nil {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.ended)
}

// keep forgets the ends told after the first n: the answer that ends the
// turn was written before the model saw them, so their notices come.
func (b *turnTasks) keep(n int) {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.ended = b.ended[:n]
}

// answered drops the notices of the tasks whose end the turn was told,
// once the turn has ended with an answer: the user has read it there. A
// stopped or failed turn, or one without an answer, keeps them.
func (r *runner) answered(ctx context.Context, t *turn) {
	if t.tasks == nil || !t.answered {
		return
	}
	t.tasks.mu.Lock()
	ended := t.tasks.ended
	t.tasks.mu.Unlock()
	if len(ended) == 0 {
		return
	}
	wctx, cancel := writing(ctx)
	defer cancel()
	if err := r.p.Chats.DropChatTasks(wctx, t.ch.ID, ended...); err != nil {
		r.o.d.Log.Warn("agent: a finish notice follows though the turn answered", "chat", t.ch.ID, "err", err)
	}
}

// startedTasks are the chat's tasks started after turn without a notice
// yet: those that still run, which a rewind to turn stops, and those that
// ended.
func (o *Orchestrator) startedTasks(ctx context.Context, proj *project.Project, c id.Chat, turn int) (live, ended []store.ChatTask, err error) {
	if o.d.TaskEnd == nil {
		return nil, nil, nil
	}
	tasks, err := proj.Chats.ChatTasks(ctx, c)
	if err != nil {
		return nil, nil, err
	}
	for _, t := range tasks {
		if t.Turn <= turn {
			continue
		}
		end, err := o.d.TaskEnd(ctx, proj, t.ID)
		if err != nil {
			return nil, nil, err
		}
		if end == nil {
			live = append(live, t)
		} else {
			ended = append(ended, t)
		}
	}
	return live, ended, nil
}

// finishWait bounds the look at the end of a turn for tasks that ended.
const finishWait = 10 * time.Second
