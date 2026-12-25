// Package agent is the orchestrator (CODE-OUTLINE 7, SPEC 3.1, 3.6, 8.3):
// one runner per chat while it has work, turns made of steps, the context
// of each request and the history window.
//
// A turn is one user message plus everything the agent does until it
// replies. Each step sends one request and runs the tool calls of the
// answer in order. The answer is kept in memory while it streams and
// written once it is complete, so a retried request leaves nothing behind.
package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/pprof"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/config"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/pipeline"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/provider"
	"github.com/amir-saatchi/jenab/internal/skill"
	"github.com/amir-saatchi/jenab/internal/store"
	"github.com/amir-saatchi/jenab/internal/tool"
)

// Publisher sends chat events to the frontend: chat:delta, chat:part and
// chat:status (Q32). It must not block.
type Publisher interface {
	Delta(chat.Delta)
	Part(chat.PartDone)
	Status(chat.Status)
}

// Deps are what the Orchestrator needs.
type Deps struct {
	// Context is the app context (Q20); turns stop when it is cancelled.
	// Nil means context.Background().
	Context  context.Context
	Projects *project.Manager
	Models   *provider.Registry
	Tools    *tool.Registry
	// Settings returns the settings now, so changes apply without a
	// restart (7.6).
	Settings func() config.Settings
	Events   Publisher  // nil drops the events; the scenario runner reads the store
	Skills   *skill.Set // the skills chats can load (8.9); nil has none
	// Card returns the open project's card (3.2), block 4 of the context:
	// the app builds it from the project (store.ProjectDB.Card); the
	// scenario runner can give a fixture's. It is built at a cut and again
	// when the schema version changes (3.1). It is best effort: an error
	// is logged and leaves the block as it was. Nil, or "", leaves the
	// block out.
	Card func(ctx context.Context, p *project.Project) (string, error)
	// Now is the clock for block 1's date (3.1) and the cache's idle time
	// (3.6); nil is time.Now. The scenario runner gives a fixture's day,
	// and a later day for a message of a later day, so its chat cuts as
	// after a night.
	Now func() time.Time
	// Traces records each turn for the turn inspector (8.4); nil, with
	// the developer tools off, records nothing.
	Traces *Traces
	Log    *slog.Logger
	// ChatReset is called after a chat's turns start again (Clear) or the
	// chat is deleted, for tools that keep state per chat and turn, such
	// as the desktop session (8.10); nil calls nothing.
	ChatReset func(p id.Project, c id.Chat)
	// TaskEnd says how a background task a chat started ended (8.3): nil
	// while it goes on. A task that is gone has ended too. Nil gives the
	// chats no background tasks and no finish notices.
	TaskEnd func(ctx context.Context, p *project.Project, task string) (*tool.TaskEnd, error)
	// StopTask stops a task a rewind took the start of out of its chat;
	// nil stops none.
	StopTask func(p id.Project, task string)
	// Timing is when a pipeline runs by its schedule, for the results of
	// save_pipeline and dry_run (pipeline.Scheduler.Timing); nil tells
	// none.
	Timing func(p id.Project, c store.Config) pipeline.Timing
	// Grounding is SPIKE-032's number check. Spike-only: the scenario
	// runner sets it to compare the check's conditions; the app leaves it
	// off.
	Grounding Grounding
	// LiveAnswer is SPIKE-037's Part A: the prompt rule asks a finish turn
	// for the whole updated answer, which replaces the earlier one in the
	// user's view. The request stays append-only. Spike-only: the app
	// leaves it off.
	LiveAnswer bool
	// NoHistoryCards leaves history cards out (3.6), for harnesses that
	// compare them with the window alone. Spike-only: the app leaves it
	// off.
	NoHistoryCards bool
	// Plain makes chats a plain chat harness, for P2-13's benchmark: block
	// 1 alone, without memory, the card, notes or history cards, and the
	// whole history in every request with tool results as they came. Only
	// when the history nears the model's window are the oldest turns
	// dropped. Harness-only: the app leaves it off.
	Plain bool
	// ToolIndex is SPIKE-028's tool index: text added to block 1 after
	// the prompt rule, for a chat of the kind. Spike-only: the spike's
	// harness sets it with a registry of its own; the app leaves it nil,
	// and block 1 stays as it is.
	ToolIndex func(k chat.Kind) string
	// Notes is SPIKE-034's block 5 (3.1): text chosen per chat, such as
	// its session notes, a topic's notes and its parent's, or the topic
	// index. It replaces the chat's own session notes in block 5, and is
	// built at a cut, like blocks 2–4. An error is logged and leaves the
	// block out. Spike-only: the app leaves it nil, and block 5 holds the
	// chat's session notes.
	Notes func(ctx context.Context, p *project.Project, ch chat.Chat) (string, error)
	// Notices is SPIKE-034 round 2's way up from a sub-session: notices
	// for a chat, written into its turn before each request, where the
	// memory-changed notices are (3.6). Each is given once. An error is
	// logged. Spike-only: the app leaves it nil.
	Notices func(ctx context.Context, p *project.Project, ch chat.Chat) ([]chat.Notice, error)
	// ChatTools is SPIKE-044's tool groups: the names of the tools chat
	// ch has, and the refusal for a call to any other tool. A nil hook,
	// or nil names, is every tool of the chat's kind. Block 1's lines
	// follow the narrowed list, and the usual gating (TASK-033) narrows
	// it further. Spike-only: the app leaves it nil.
	ChatTools func(ch chat.Chat) (names []string, refusal func(name string) string)
	// DelegateLine is SPIKE-044 round 2's line in Mother's delegation
	// guidance (8.6), added after its first item. Spike-only: the app
	// leaves it empty, and the guidance stays as it is.
	DelegateLine string
	// Section is SPIKE-045's prompt section: text added to block 1 of
	// chat ch, after the prompt rule, such as condition 5's publish rule.
	// Like block 1, it changes only at cuts. Spike-only: the app leaves
	// it nil.
	Section func(ch chat.Chat) string
}

// UserMessage is what the user sends. Images are already in the bucket.
// Quote is the passage the message replies to, if any: its Text and
// Message, and Cut when the frontend cut it; Send fills in the rest.
type UserMessage struct {
	Text   string
	Images []chat.Image
	Quote  *chat.Quote
}

var (
	ErrRefused = errors.New("agent: the app is shutting down")
	ErrEmpty   = errors.New("agent: the message is empty")
	// ErrNoRetry: Retry was called, but the chat's last turn did not stop
	// on a provider error and no request is waiting to be retried.
	ErrNoRetry = errors.New("agent: there is nothing to retry")
	ErrInTurn  = errors.New("agent: the chat is in a turn")
	// ErrQuote: the quoted message isn't a user or assistant message of
	// the chat, or the quote has no text.
	ErrQuote = errors.New("agent: the quote is not of a message in this chat")
)

// Orchestrator runs the turns of every open chat.
type Orchestrator struct {
	d   Deps
	ctx context.Context
	pub Publisher // d.Events, safe to call under locks

	mu      sync.Mutex
	chats   map[key]*chatState
	refused bool
	// cardDown has the projects whose card failure is logged, until a
	// card of theirs works again.
	cardDown map[id.Project]bool
	// parts are the projects' counts of text parts for history cards,
	// reused for a while (3.6).
	parts map[id.Project]partsCount
	busy  int           // calls in progress and runners
	idle  chan struct{} // closed when busy drops to 0
	// pages are the page notices waiting for each chat's next request
	// (pages.go).
	pages map[key]PageView
	// runs are the scheduled-run notices waiting for each project's
	// Mother (runs.go).
	runs map[id.Project]*runWaiting
	// runWriteFails, set by tests, makes writes of run notices fail.
	runWriteFails func() error
	// shown is the chat the user has in front (Shown).
	shown shownChat
}

type key struct {
	p id.Project
	c id.Chat
}

// New returns an Orchestrator. It starts nothing.
func New(d Deps) *Orchestrator {
	if d.Context == nil {
		d.Context = context.Background()
	}
	if d.Log == nil {
		d.Log = slog.New(slog.DiscardHandler)
	}
	if d.Settings == nil {
		d.Settings = config.Defaults
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Events == nil {
		d.Events = noPublisher{}
	}
	return &Orchestrator{d: d, ctx: d.Context, pub: safePublisher{d.Events, d.Log}, chats: map[key]*chatState{}, cardDown: map[id.Project]bool{}}
}

// chatState is what the Orchestrator keeps per chat between turns. The
// history window lives here, so it outlasts the runner (3.6).
//
// A chat has at most one runner. It runs the queued turn, then the next
// one if a message queued another meanwhile, and ends when none is left.
type chatState struct {
	key key

	mu       sync.Mutex
	loaded   bool          // turn, seq and failed are read from the store
	turn     int           // the running or queued turn, or the last one
	seq      atomic.Uint64 // the chat's sequence number, as far as we know
	lastUser id.Message    // the newest message from Send
	runner   bool          // a runner is alive
	queued   bool          // turn waits for the runner
	// byUser: the queued turn is one the user started in the chat, with a
	// message or *Retry*; only those may dock a page (open_page, 5.9).
	// Turns the app starts (8.3) leave it false.
	byUser   bool
	running  bool
	stopping bool // Stop was called for the running turn
	// stopped: the user stopped the last turn and hasn't written since, so
	// finish notices wait (background.go). stopNew: it isn't stored yet.
	stopped bool
	stopNew bool
	// queuedOutside: the queued turn is one the app started, and has outside
	// data already.
	queuedOutside bool
	gen           int // counts runners, so a finished one leaves a newer one alone
	cancel        context.CancelCauseFunc
	retryNow      func() // set while a failed request waits to be tried again
	retry         *chat.Retry
	resp          *response // the answer streaming now
	waiting       *pending  // the card or form the turn waits for (8.8)
	// untrusted: the chat read outside data since the user's message
	// that started the turn, so Auto asks where the rules say so (8.8).
	// A message that joins the turn leaves it set.
	untrusted bool
	// savedRows: since that message the chat read rows of a table that
	// holds outside data (store.WatchReads, TASK-093). Auto asks as with
	// untrusted, and the user's next turn clears both; open_page may still
	// dock its page.
	savedRows bool
	// outside is the newest turn with outside data in its results, from a
	// page, a file or MCP, or from saved rows. While that turn is in the
	// window, until the cut that drops it, an agent's memory edit has a
	// chip that notes it (3.3), and the tables its calls write are marked.
	outside  int
	failed   bool   // the last turn stopped on an error; Retry continues it
	doing    string // what a tool call shows in the status, such as a long migration (7.5)
	titling  bool   // a title request is running
	clears   int    // counts Clear and Delete, so a late title is dropped
	started  time.Time
	active   time.Time     // the start of the current request or tool call
	moved    atomic.Int64  // the last stream event, in Unix nanoseconds
	limit    time.Duration // how long the current request or tool call may go without moving
	title    string        // the chat's title, for the runtime panel
	requests int

	// pub keeps a store write and its events together, so events go out
	// in seq order. Taken after mu, never before.
	pub sync.Mutex

	win window // used by the runner only

	refresh refreshState // Refresh memory (refresh.go); under mu
}

func (o *Orchestrator) state(p id.Project, c id.Chat) *chatState {
	o.mu.Lock()
	defer o.mu.Unlock()
	k := key{p, c}
	cs := o.chats[k]
	if cs == nil {
		cs = &chatState{key: k}
		o.chats[k] = cs
	}
	return cs
}

func (o *Orchestrator) find(p id.Project, c id.Chat) *chatState {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.chats[key{p, c}]
}

// enter counts a call in, unless the app is shutting down. leave counts
// it out.
func (o *Orchestrator) enter() error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.refused {
		return ErrRefused
	}
	o.add()
	return nil
}

// add counts a call or runner in. o.mu is held.
func (o *Orchestrator) add() {
	if o.busy == 0 {
		o.idle = make(chan struct{})
	}
	o.busy++
}

func (o *Orchestrator) leave() {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.busy--; o.busy == 0 {
		close(o.idle)
	}
}

// Send adds a user message to the chat. It joins the running turn at its
// next step, or queues a new turn (8.3). After Stop, a message starts a
// new turn. A card the turn waits for closes as Deny with the message as
// its note; a question form gets the message as its answer (8.8). A turn
// the app queued that hasn't begun becomes the user's. It returns once the
// message is stored.
func (o *Orchestrator) Send(ctx context.Context, p id.Project, c id.Chat, m UserMessage) (id.Message, error) {
	var parts []chat.Part
	if strings.TrimSpace(m.Text) != "" {
		parts = append(parts, chat.Part{Kind: chat.PartText, Text: &chat.Text{Text: m.Text}})
	}
	for _, img := range m.Images {
		parts = append(parts, chat.Part{Kind: chat.PartImage, Image: &img})
	}
	if len(parts) == 0 {
		return "", ErrEmpty
	}
	if err := o.enter(); err != nil {
		return "", err
	}
	defer o.leave()
	proj, err := o.d.Projects.Open(ctx, p)
	if err != nil {
		return "", err
	}
	defer func() {
		if proj != nil {
			proj.Release()
		}
	}()
	if m.Quote != nil {
		q, err := quoteOf(ctx, proj, c, *m.Quote)
		if err != nil {
			return "", err
		}
		parts = append([]chat.Part{{Kind: chat.PartQuote, Quote: &q}}, parts...)
	}
	cs := o.state(p, c)
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if err := o.load(ctx, cs, proj); err != nil {
		return "", err
	}
	join := cs.queued || cs.running && !cs.stopping
	turn := cs.turn
	if !join {
		turn++
	}
	msg, err := o.write(ctx, cs, proj, chat.Message{Chat: c, Turn: turn, Role: chat.RoleUser, Parts: parts})
	if err != nil {
		return "", err
	}
	cs.lastUser, cs.stopped, cs.stopNew = msg.ID, false, false
	// Only a new turn of the user's clears the marks (8.8). One the app
	// queued is that too, unless it has outside data of its own.
	if !join || cs.queued && !cs.byUser && !cs.queuedOutside {
		cs.untrusted, cs.savedRows = false, false
	}
	if cs.queued {
		cs.byUser = true
	}
	if w := cs.waiting; w != nil {
		a := Answer{Message: w.w.Message, Index: w.w.Index, Note: strings.TrimSpace(m.Text)}
		if w.part.Approval != nil {
			a.Grant, a.instead = chat.GrantDeny, true
		}
		o.deliver(cs, a)
	}
	if !join {
		cs.turn, cs.queued, cs.failed = turn, true, false
		cs.byUser = true
		if !cs.runner && !cs.refresh.on { // a refresh starts the runner at its end
			o.startRunner(cs, proj)
			proj = nil
		}
		o.publishStatus(cs)
	}
	return msg.ID, nil
}

// Retry tries a failed request again. While a turn waits to retry, it
// tries at once (*Retry now*); after a turn stopped on a provider error,
// it continues that turn (*Retry* on the error card, 8.3), after a restart
// too. A continued turn gets turn_max_requests again.
func (o *Orchestrator) Retry(ctx context.Context, p id.Project, c id.Chat) error {
	if err := o.enter(); err != nil {
		return err
	}
	defer o.leave()
	if cs := o.find(p, c); cs != nil {
		cs.mu.Lock()
		busy, err := cs.retryInTurn()
		cs.mu.Unlock()
		if busy {
			return err
		}
	}
	proj, err := o.d.Projects.Open(ctx, p)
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
	if busy, err := cs.retryInTurn(); busy {
		return err
	}
	if cs.refresh.on {
		return ErrRefreshing
	}
	if err := o.load(ctx, cs, proj); err != nil {
		return err
	}
	if !cs.failed {
		return ErrNoRetry
	}
	if cs.stopped { // from before: the user goes on now
		if err := proj.Chats.SetStopped(ctx, c, false); err != nil {
			return err
		}
		cs.stopped, cs.stopNew = false, false
	}
	cs.failed, cs.queued = false, true
	cs.byUser = true
	if !cs.runner {
		o.startRunner(cs, proj)
		proj = nil
	}
	o.publishStatus(cs)
	return nil
}

// retryInTurn is *Retry now* for a chat in a turn. It reports whether the
// chat is in one. cs.mu is held.
func (cs *chatState) retryInTurn() (bool, error) {
	if !cs.running && !cs.queued {
		return false, nil
	}
	if cs.retryNow == nil {
		return true, ErrNoRetry
	}
	cs.retryNow()
	return true, nil
}

// Clear removes the chat's messages, session notes and review results
// (8.6); its turns start again from 1. It fails with ErrInTurn while the
// chat is in a turn.
func (o *Orchestrator) Clear(ctx context.Context, p id.Project, c id.Chat) error {
	err := o.empty(ctx, p, c, func(proj *project.Project, cs *chatState) error {
		seq, err := proj.Chats.Clear(ctx, c)
		if err != nil {
			return err
		}
		o.dropTranscripts(ctx, proj.DB, c)
		cs.bumpSeq(seq)
		o.d.Traces.drop(p, c) // turn numbers start again
		return nil
	})
	if err == nil && o.d.ChatReset != nil {
		o.d.ChatReset(p, c)
	}
	return err
}

// Delete removes the chat with its messages, notes and review results.
// The Mother chat can't be deleted. It fails with ErrInTurn while the chat
// is in a turn.
func (o *Orchestrator) Delete(ctx context.Context, p id.Project, c id.Chat) error {
	err := o.empty(ctx, p, c, func(proj *project.Project, _ *chatState) error {
		if err := proj.Chats.DeleteChat(ctx, c); err != nil {
			return err
		}
		o.dropTranscripts(ctx, proj.DB, c)
		return nil
	})
	if err != nil {
		return err
	}
	o.mu.Lock()
	delete(o.chats, key{p, c})
	delete(o.pages, key{p, c})
	o.mu.Unlock()
	if o.d.ChatReset != nil {
		o.d.ChatReset(p, c)
	}
	return nil
}

// empty runs Clear or Delete between turns.
func (o *Orchestrator) empty(ctx context.Context, p id.Project, c id.Chat, fn func(*project.Project, *chatState) error) error {
	if err := o.enter(); err != nil {
		return err
	}
	defer o.leave()
	proj, err := o.d.Projects.Open(ctx, p)
	if err != nil {
		return err
	}
	defer proj.Release()
	cs := o.state(p, c)
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if cs.running || cs.queued || cs.refresh.on {
		return ErrInTurn
	}
	cs.pub.Lock()
	err = fn(proj, cs)
	cs.pub.Unlock()
	if err != nil {
		return err
	}
	cs.clears++
	cs.stopped, cs.stopNew = false, false
	cs.loaded, cs.turn, cs.lastUser, cs.failed, cs.untrusted, cs.savedRows, cs.outside, cs.retry, cs.win = true, 0, "", false, false, false, 0, nil, window{}
	o.publishStatus(cs)
	// Notices that waited for a failed turn's Retry or after Stop come now.
	o.tellChatTasks(p, c)
	return nil
}

// Stop cancels the chat's running turn and a queued one (8.3). It returns
// at once; the turn closes its open tool calls and keeps the text so far.
// Finish notices wait for the user's next message then (saveStop).
func (o *Orchestrator) Stop(p id.Project, c id.Chat) {
	cs := o.find(p, c)
	if cs == nil {
		return
	}
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if cs.queued || cs.running && !cs.stopping {
		cs.stopped, cs.stopNew = true, true
	}
	if cs.queued {
		cs.queued = false
		o.publishStatus(cs)
	}
	if cs.running && !cs.stopping {
		cs.stopping = true
		cs.cancel(errStopped)
	}
	cs.stopRefresh()
}

// Wrote tells the Orchestrator that the chat changed elsewhere (a title
// or a role, P1-13), so its events carry the new sequence number.
func (o *Orchestrator) Wrote(p id.Project, c id.Chat, seq uint64) {
	if cs := o.find(p, c); cs != nil {
		cs.bumpSeq(seq)
	}
}

// Live is a chat's turn as it is now, for a chat opened mid-turn: the
// stored messages come from the store, Live adds the answer still
// streaming (Status.Streaming).
type Live struct {
	Running   bool          `json:"running"`
	Turn      int           `json:"turn"`
	Seq       uint64        `json:"seq"`
	Retry     *chat.Retry   `json:"retry,omitempty"`
	Waiting   *chat.Waiting `json:"waiting,omitempty"`
	Streaming id.Message    `json:"streaming,omitempty"`
	Doing     string        `json:"doing,omitempty"` // as Status.Doing
	Parts     []chat.Part   `json:"parts,omitempty"` // its finished parts
	Kind      chat.PartKind `json:"kind,omitempty"`  // the part being streamed
	Text      string        `json:"text,omitempty"`  // its text so far
}

// Live returns the chat's turn as it is now.
func (o *Orchestrator) Live(p id.Project, c id.Chat) Live {
	cs := o.find(p, c)
	if cs == nil {
		return Live{}
	}
	cs.mu.Lock()
	defer cs.mu.Unlock()
	l := Live{Running: cs.running || cs.queued || cs.refresh.on, Turn: cs.turn, Seq: cs.seq.Load(), Retry: cs.retry, Doing: cs.doing}
	if w := cs.waiting; w != nil {
		l.Waiting = &w.w
	}
	if r := cs.resp; r != nil {
		r.mu.Lock()
		l.Streaming, l.Parts, l.Kind, l.Text = r.id, slices.Clone(r.parts), r.kind, r.text.String()
		r.mu.Unlock()
	}
	return l
}

// ChatStatus is a chat's status for list_chats and Mother's chat list:
// "in a turn", "waiting for the user" or "" when idle. Chat IDs are unique
// across projects.
func (o *Orchestrator) ChatStatus(c id.Chat) string {
	o.mu.Lock()
	var cs *chatState
	for k, s := range o.chats {
		if k.c == c {
			cs = s
		}
	}
	o.mu.Unlock()
	if cs == nil {
		return ""
	}
	cs.mu.Lock()
	defer cs.mu.Unlock()
	switch cs.state() {
	case chat.StateWaiting:
		return "waiting for the user"
	case chat.StateWorking:
		return "in a turn"
	}
	return ""
}

// state is the chat's state. cs.mu is held.
func (cs *chatState) state() chat.State {
	switch {
	case cs.waiting != nil:
		return chat.StateWaiting
	case cs.running || cs.queued || cs.refresh.on:
		return chat.StateWorking
	}
	return chat.StateIdle
}

// State is the chat's state for the chat list, as chat:status sends it.
func (o *Orchestrator) State(p id.Project, c id.Chat) chat.State {
	cs := o.find(p, c)
	if cs == nil {
		return chat.StateIdle
	}
	cs.mu.Lock()
	defer cs.mu.Unlock()
	return cs.state()
}

// Wait is a chat that waits for the user's answer.
type Wait struct {
	Project id.Project   `json:"project"`
	Chat    id.Chat      `json:"chat"`
	Waiting chat.Waiting `json:"waiting"`
}

// Waits lists the chats of every project that wait for the user (*Waiting*
// in the rail, 5.12), oldest first by chat ID.
func (o *Orchestrator) Waits() []Wait {
	o.mu.Lock()
	all := make([]*chatState, 0, len(o.chats))
	for _, cs := range o.chats {
		all = append(all, cs)
	}
	o.mu.Unlock()
	ws := []Wait{}
	for _, cs := range all {
		cs.mu.Lock()
		if cs.waiting != nil {
			ws = append(ws, Wait{Project: cs.key.p, Chat: cs.key.c, Waiting: cs.waiting.w})
		}
		cs.mu.Unlock()
	}
	slices.SortFunc(ws, func(a, b Wait) int { return strings.Compare(string(a.Chat), string(b.Chat)) })
	return ws
}

// Refuse makes Send, Retry, Clear and Delete fail from now on: shutdown
// step 1 (Q30). Running turns go on until the app context is cancelled.
func (o *Orchestrator) Refuse() {
	o.mu.Lock()
	o.refused = true
	o.mu.Unlock()
}

// Busy reports whether any work is going: a turn, queued or running or
// waiting for the user, with its subagents and its title, a memory
// refresh, or a call such as Send or Undo. The update restart waits until
// it is false (SPEC 2.8, TASK-067).
func (o *Orchestrator) Busy() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.busy > 0
}

// Wait waits until every call and runner has ended, or ctx is done.
func (o *Orchestrator) Wait(ctx context.Context) error {
	o.mu.Lock()
	if o.busy == 0 {
		o.mu.Unlock()
		return nil
	}
	idle := o.idle
	o.mu.Unlock()
	select {
	case <-idle:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// load reads the chat's last turn and sequence number once, whether the
// last turn stopped on an error (its last message, not counting approval
// level and undo notices, ends with a turn_failed notice), and whether it read
// outside data since the user's last message, so Retry after a restart
// keeps Auto's mark (8.8). It also finds the newest turn with outside
// data among those the next window can hold: the first turn after a
// restart cuts, keeping history_min_turns turns (3.3, 3.6). Turns the app
// started count with the user's turn before them. And it reads whether the
// user stopped the chat (Stop). cs.mu is held.
func (o *Orchestrator) load(ctx context.Context, cs *chatState, p *project.Project) error {
	if cs.loaded {
		return nil
	}
	turn, err := p.Chats.LastTurn(ctx, cs.key.c)
	if err != nil {
		return err
	}
	seq, err := p.Chats.Seq(ctx, cs.key.c)
	if err != nil {
		return err
	}
	o.saveStop(ctx, cs, p)
	stopped, err := p.Chats.Stopped(ctx, cs.key.c)
	if err != nil {
		return err
	}
	failed, web, rows, since := false, 0, 0, turn
	if turn > 0 {
		var ms []chat.Message
		// Back to the user's last turn: those the app started after it
		// don't clear Auto's marks (8.3).
		for n := max(1, o.d.Settings().Context.HistoryMinTurns); ; n *= 2 {
			first := max(1, turn-n)
			if ms, _, err = p.Chats.Messages(ctx, cs.key.c, first, turn); err != nil {
				return err
			}
			if since = lastUserTurn(ms); since > first || first == 1 {
				break
			}
		}
		for i := len(ms) - 1; i >= 0; i-- {
			if notHowEnded(ms[i]) {
				continue
			}
			ps := ms[i].Parts
			last := ps[len(ps)-1]
			failed = last.Notice != nil && last.Notice.Kind == chat.NoticeTurnFailed
			break
		}
		web, rows = outsideTurns(o.d.Tools, ms)
	}
	cs.turn, cs.failed, cs.stopped, cs.loaded = turn, failed, stopped, true
	cs.untrusted, cs.savedRows, cs.outside = web > 0 && web >= since, rows > 0 && rows >= since, max(web, rows)
	cs.bumpSeq(seq)
	return nil
}

// notHowEnded reports whether m doesn't say how its turn ended: a
// refresh's card, or aside notices only.
func notHowEnded(m chat.Message) bool {
	return refreshCard(m) || !slices.ContainsFunc(m.Parts, func(p chat.Part) bool { return p.Notice == nil || !aside(p.Notice.Kind) })
}

// lastUserTurn is the newest turn of ms that the user started or took over
// before it began (Send), or the first one when the app started them all.
func lastUserTurn(ms []chat.Message) int {
	n := 0
	for i := len(ms); i > 0; {
		j := i - 1
		for j > 0 && ms[j-1].Turn == ms[i-1].Turn {
			j--
		}
		n = ms[j].Turn
		if !startsTurn(ms[j]) || takenOver(ms[j:i]) {
			break
		}
		i = j
	}
	return n
}

// outsideTurns are the newest turns in ms with outside data: web is the
// one with a result of a tool with the Untrusted effect, rows the one with
// a result that read saved rows from outside (ToolResult.Outside) or a
// notice with outside data (Notice.Outside); the turn that first read a
// notice from before it has a mark (readNotices). History cards that show
// such a turn count as it does (3.6). 0 is none. Only a new turn clears
// Auto's marks, so a message that joined the turn doesn't (8.8). A tool no
// longer known counts as untrusted.
func outsideTurns(tools *tool.Registry, ms []chat.Message) (web, rows int) {
	names := map[string]string{} // tool call ID to tool name
	for _, m := range ms {
		switch m.Role {
		case chat.RoleUser:
			for _, p := range m.Parts {
				switch {
				case outsideNotice(p):
					rows = max(rows, m.Turn)
				case !cardMark(p):
				case p.Notice.Target == cardRows:
					rows = max(rows, m.Turn)
				default:
					web = max(web, m.Turn)
				}
			}
		case chat.RoleAssistant:
			for _, p := range m.Parts {
				if p.ToolCall != nil {
					names[p.ToolCall.ID] = p.ToolCall.Name
				}
			}
		case chat.RoleTool:
			for _, p := range m.Parts {
				if p.ToolResult == nil {
					continue
				}
				if tl, ok := tools.Get(names[p.ToolResult.CallID]); !ok || tl.Spec().Effects&tool.Untrusted != 0 {
					web = max(web, m.Turn)
				}
				if p.ToolResult.Outside {
					rows = max(rows, m.Turn)
				}
			}
		}
	}
	return web, rows
}

// aside reports whether a notice of kind doesn't say how its turn ended: it
// is added to a turn after it ended, or, for history cards' mark, is
// hidden.
func aside(kind chat.NoticeKind) bool {
	return kind == chat.NoticeApprovalLevel || kind == chat.NoticeTurnUndone || kind == chat.NoticeMemoryRefreshed ||
		kind == chat.NoticeCardOutside || kind == chat.NoticeRewound || kind == chat.NoticeRunFinished
}

// bumpSeq raises the known sequence number to s.
func (cs *chatState) bumpSeq(s uint64) {
	for {
		old := cs.seq.Load()
		if s <= old || cs.seq.CompareAndSwap(old, s) {
			return
		}
	}
}

// write appends a message and publishes its parts.
func (o *Orchestrator) write(ctx context.Context, cs *chatState, p *project.Project, m chat.Message) (chat.Message, error) {
	cs.pub.Lock()
	defer cs.pub.Unlock()
	m, seq, err := p.Chats.AppendMessage(ctx, m)
	if err != nil {
		return m, err
	}
	cs.bumpSeq(seq)
	for i, part := range m.Parts {
		o.pub.Part(chat.PartDone{Project: p.ID, Chat: m.Chat, Seq: seq, Message: m.ID, Turn: m.Turn, Index: i, Part: part})
	}
	return m, nil
}

// startRunner starts cs's runner. cs.mu is held; the runner owns proj's
// lease.
func (o *Orchestrator) startRunner(cs *chatState, proj *project.Project) {
	cs.runner = true
	cs.gen++
	o.mu.Lock()
	o.add()
	o.mu.Unlock()
	go o.run(cs, proj, cs.gen) // the chat's runner, owned by the Orchestrator (Q15, Q16)
}

// run is a runner: queued turns one after another, each followed by the
// title if the chat has none. The project's close and the app's end
// cancel it.
func (o *Orchestrator) run(cs *chatState, proj *project.Project, gen int) {
	defer o.leave()
	defer proj.Release()
	ctx, cancel := context.WithCancelCause(o.ctx)
	defer cancel(nil)
	done := make(chan struct{})
	defer proj.OnClose(func() {
		cancel(errClosed)
		// Give the turn time to close its tool calls before the
		// databases close (8.3).
		select {
		case <-done:
		case <-time.After(closeWait):
		}
	})()
	defer close(done)
	var titles sync.WaitGroup
	defer titles.Wait()
	defer proj.Report(cs)()
	defer func() {
		if r := recover(); r != nil {
			o.d.Log.Error("agent: panic in a turn", "project", proj.ID, "chat", cs.key.c, "panic", r)
		}
		cs.mu.Lock()
		if cs.gen == gen && cs.runner {
			cs.runner, cs.running, cs.queued, cs.cancel, cs.retryNow, cs.retry, cs.resp, cs.waiting, cs.failed = false, false, false, nil, nil, nil, nil, nil, true
			cs.doing = ""
			o.publishStatus(cs)
		}
		cs.mu.Unlock()
	}()
	r := &runner{o: o, cs: cs, p: proj}
	pprof.Do(ctx, pprof.Labels("project", string(proj.ID), "chat", string(cs.key.c)), func(ctx context.Context) {
		for {
			tctx, tcancel := context.WithCancelCause(ctx)
			cs.mu.Lock()
			o.saveStop(ctx, cs, proj)
			// Tasks that ended meanwhile get a turn, after one the user
			// queued.
			if !cs.queued && !cs.refresh.on && ctx.Err() == nil {
				fctx, fcancel := context.WithTimeout(ctx, finishWait)
				queued, err := o.finishTasks(fctx, cs, proj)
				fcancel()
				if err != nil && ctx.Err() == nil {
					o.d.Log.Warn("agent: a finish notice isn't written now; it comes at the chat's next turn or the project's next open", "project", proj.ID, "chat", cs.key.c, "err", err)
				}
				if queued {
					o.publishStatus(cs)
				}
			}
			// A refresh that started after the last turn keeps a queued
			// one, and starts a runner at its end.
			if !cs.queued || cs.refresh.on || ctx.Err() != nil {
				cs.runner = false
				if ctx.Err() == nil {
					o.flushRuns(cs, proj)
				}
				if cs.queued && ctx.Err() != nil { // the project or the app closed
					cs.queued = false
					o.publishStatus(cs)
				}
				cs.mu.Unlock()
				tcancel(nil)
				return
			}
			n := cs.turn
			r.byUser, cs.byUser = cs.byUser, false
			cs.queued, cs.running, cs.stopping, cs.cancel = false, true, false, tcancel
			cs.started, cs.active, cs.requests, cs.retry = time.Now(), time.Now(), 0, nil
			cs.mu.Unlock() // the status is already "working"

			t, ok := r.turn(tctx, n)
			tcancel(nil)
			if ok && t.ch.Title == "" { // Mother always has one
				r.startTitle(ctx, &titles, t)
			}
			turnEnded(cs)
		}
	})
}

// turnEnded runs between a turn's end and the runner's next look at the
// queue; tests start a refresh there.
var turnEnded = func(*chatState) {}

// publishStatus sends the chat's status. cs.mu is held.
func (o *Orchestrator) publishStatus(cs *chatState) {
	st := chat.Status{Project: cs.key.p, Chat: cs.key.c, State: cs.state(), Retry: cs.retry, Doing: cs.doing}
	if cs.resp != nil {
		st.Streaming = cs.resp.id
	}
	if w := cs.waiting; w != nil {
		st.Waiting = &w.w
	}
	cs.pub.Lock()
	defer cs.pub.Unlock()
	st.Seq = cs.seq.Load()
	o.pub.Status(st)
}

// Status is the chat's running turn for the project's activity (Q19a).
func (cs *chatState) Status() []project.Status {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if !cs.running {
		return nil
	}
	last := cs.active
	if m := time.Unix(0, cs.moved.Load()); m.After(last) {
		last = m
	}
	st := project.Status{ID: string(cs.key.c), Kind: "turn", Title: cs.title, State: "running", Started: cs.started, LastActivity: last,
		Limit: cs.limit, Progress: fmt.Sprintf("turn %d, request %d", cs.turn, cs.requests)}
	if cs.doing != "" {
		st.Progress += ", " + cs.doing
	}
	if cs.waiting != nil {
		st.State, st.Limit = "waiting", 0
		st.Progress += ", waiting for the user"
	}
	if cs.retry != nil {
		st.State, st.Limit = "waiting", 0
		st.Err = fmt.Sprintf("%s is %s; the next try is at %s", cs.retry.Provider, kindText(provider.ErrorKind(cs.retry.Kind)), cs.retry.At.Local().Format(time.TimeOnly))
	}
	return []project.Status{st}
}

// safePublisher logs a panicking Publisher instead of crashing the turn
// that holds the chat's lock.
type safePublisher struct {
	p   Publisher
	log *slog.Logger
}

func (s safePublisher) Delta(d chat.Delta)    { defer s.recover("delta"); s.p.Delta(d) }
func (s safePublisher) Part(p chat.PartDone)  { defer s.recover("part"); s.p.Part(p) }
func (s safePublisher) Status(st chat.Status) { defer s.recover("status"); s.p.Status(st) }

func (s safePublisher) recover(event string) {
	if r := recover(); r != nil {
		s.log.Error("agent: the event publisher panicked", "event", event, "panic", r)
	}
}

// noPublisher drops the events, for Deps without Events.
type noPublisher struct{}

func (noPublisher) Delta(chat.Delta)   {}
func (noPublisher) Part(chat.PartDone) {}
func (noPublisher) Status(chat.Status) {}

var (
	errStopped = errors.New("stopped by the user")
	errClosed  = errors.New("the project closed")
)
