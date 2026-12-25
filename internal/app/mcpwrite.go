package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/config"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/mcpserver"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/skill"
	"github.com/amir-saatchi/jenab/internal/store"
	"github.com/amir-saatchi/jenab/internal/tool"
)

// Writes from other apps over MCP (SPEC 8.12). Each runs through the
// agent's own tool, with the agent's limits, as the user's permission for
// changes says (mcp_ask, TASK-087): at once (never), or after the user
// approves it in the app (always, every). The approval card waits in the
// app (MCPService.Waiting), never over MCP, and no MCP tool can answer,
// list or change approvals. The chat's approval level plays no part.
// The call waits without a transaction. After ApprovalWait it returns an
// error that says the write waits for approval, and the card stays open:
// the same call again joins it, or gets the answer the user gave
// meanwhile. A write runs only inside a call, so the other app always
// learns whether it happened.

// Approval kinds of writes from other apps, as _jenab_approvals keeps
// them. An Always covers one group: rows, project memory, or views and
// pages. The creations ask every time.
const (
	KindMCPRows          = "mcp_rows"
	KindMCPMemory        = "mcp_memory"
	KindMCPViews         = "mcp_views"
	KindMCPCreateTable   = "mcp_create_table"
	KindMCPCreateProject = "mcp_create_project"
)

// kindOnceKept ends the kind of a Once given while an Always for its
// group was in force, at Ask, allow Always: the record of the click,
// which leaves the Always as the newest decision.
const kindOnceKept = ":once_kept"

// kindOneWrite ends the kind of an answer given while the permission
// wasn't Ask, allow Always: it answers its own write alone, so it leaves
// every Always as it was, to count again at Ask, allow Always.
const kindOneWrite = ":one_write"

// MCPApproval is a write from another app that waits for the user's
// answer in the app (SPEC 8.12).
type MCPApproval struct {
	ID string `json:"id"`
	// Project is the project written to; "" for create_project.
	Project     id.Project `json:"project,omitempty"`
	ProjectName string     `json:"project_name"`
	Client      string     `json:"client"` // the name the client gives itself, as a source ID, such as claude-code
	Tool        string     `json:"tool"`
	// Card is what the approval card shows, with its options.
	Card chat.Approval `json:"card"`
	At   time.Time     `json:"at"`
	// Detached: no call waits for the card now. The answer counts when
	// the other app calls again with the same write.
	Detached bool `json:"detached,omitempty"`
	// Version counts the changes to the card's options, from 1. An
	// answer carries the version the user saw, so one given to options
	// that changed meanwhile is refused (MCPService.Answer).
	Version int `json:"version"`
}

// mcpAnswer is the user's answer to a waiting write.
type mcpAnswer struct {
	grant chat.Grant
	note  string
	// mode is the permission (mcp_ask) the card was answered at.
	mode string
	// byUser: the user gave it on a card; else the permission or an
	// Always in force did.
	byUser bool
}

// mcpAsk is a call that asks the user: its card, and what the card's
// options depend on.
type mcpAsk struct {
	key string
	a   MCPApproval
	// same is what two calls of the key must share to be the same write:
	// the parts of the card that the project gives, not the spelling of
	// the arguments.
	same string
	// mode is the permission for changes (mcp_ask), had whether an Always
	// for the card's group is in force, and latest the ID of the newest
	// decision on the group; zero for a creation.
	mode     string
	had      bool
	latestID id.Approval
	// onAnswer records the answer, before any call sees it; may be nil.
	onAnswer func(mcpAnswer)
	// joinOnly: the call only joins an open card of the same call, or
	// takes its answer; with none, ask returns errNoCard and shows none.
	// For Don't ask, where only a card shown before still asks.
	joinOnly bool
	// run does the answered write.
	run func(context.Context, mcpAnswer) mcpserver.ToolResult
}

// mcpWait is a card and the calls that wait for it. The fields after
// onAnswer are under mcpWaits.mu.
type mcpWait struct {
	a        MCPApproval // as made; card draws its options
	key      string
	same     string
	onAnswer func(mcpAnswer)

	mode      string                // the permission for changes now (mcp_ask)
	had       bool                  // an Always for the card's group is in force now
	callers   int                   // calls that wait for it now
	answering bool                  // the answer is being recorded: it doesn't run out meanwhile
	ans       mcpAnswer             // set once answered is closed
	ansMode   string                // the permission the answer was given at
	shown     []chat.ApprovalOption // the options as last drawn
	ver       int                   // counts the changes to shown
	answered  chan struct{}         // closed when the user answers
	claimed   bool                  // a call took the answer and runs it
	res       mcpserver.ToolResult
	fin       chan struct{} // closed when res is set
	ended     chan struct{} // closed when a new card for the same call replaced it
	gone      bool          // dropped: no call picks it up again
	expiry    *time.Timer   // ends it while no call waits
}

// card is x's card as the user sees it now. For rows, memory, and views
// and pages, the options follow the permission for changes and the
// group's Always at the time it is drawn, not when it was made: Always is
// offered only at Ask, allow Always (mcp_ask always). Elsewhere a card
// shows Once or Deny, which answer its own write alone; it is drawn so
// only while it waits from before the permission changed, or at Ask
// every time.
func (x *mcpWait) card() chat.Approval {
	c := x.a.Card
	what, grouped := alwaysWhat[c.Kind]
	if !grouped {
		return c
	}
	always := x.mode == config.MCPAskAlways
	once := chat.ApprovalOption{Label: "Once", Grant: chat.GrantOnce}
	deny := chat.ApprovalOption{Label: "Deny", Grant: chat.GrantDeny}
	if x.had {
		if always {
			// The Always came after the card: Once keeps it (recordAnswer),
			// and Deny, the newest decision, ends it.
			deny.Label = "Deny (ends the earlier Always)"
			c.Why += fmt.Sprintf(" Your Always for %s is in force: Once keeps it, Deny ends it.", what)
		} else if x.mode == config.MCPAskEvery {
			c.Why += fmt.Sprintf(" Your Always for %s isn't used while Jenab asks every time; this answer leaves it, and it counts again at Ask, allow Always.", what)
		} else {
			c.Why += fmt.Sprintf(" Your Always for %s stays as it is.", what)
		}
	}
	if x.mode == config.MCPAskNever {
		c.Why += " This card waits from before you chose Don't ask, so it still needs your answer, for this write alone."
	}
	c.Options = []chat.ApprovalOption{once}
	if always {
		c.Options = append(c.Options, chat.ApprovalOption{Label: alwaysLabel(c.Kind, x.a.Client), Grant: chat.GrantAlways})
	}
	c.Options = append(c.Options, deny)
	return c
}

// redraw draws x's options again, and counts a change.
func (x *mcpWait) redraw() {
	if opts := x.card().Options; x.ver == 0 || !slices.Equal(opts, x.shown) {
		x.shown = opts
		x.ver++
	}
}

// stale reports whether a call r can't join x: the project changed since
// x's card showed, so its answer would be to another write, or x's answer
// came before the permission changed, or it is an Always that is no longer the
// newest decision on its group. An Always is recorded under the card's
// ID, so that compares rows, not times. A Once answers this write alone,
// so a decision on another card leaves it.
func (x *mcpWait) stale(r mcpAsk) bool {
	if x.same != r.same {
		return true
	}
	select {
	case <-x.answered:
		return x.ansMode != r.mode || (x.ans.grant == chat.GrantAlways && r.latestID != x.a.Card.ID)
	default:
		return false
	}
}

// mcpWaits are the writes that wait for the user.
type mcpWaits struct {
	mu sync.Mutex
	// waits are the cards on show, the oldest first.
	waits []*mcpWait
	// byKey are the cards, answers and results that a call may still
	// pick up, by the call's key.
	byKey map[string]*mcpWait
	// emit sends the list after each change (EventMCPWaiting).
	emit func(name string, data any)
}

func (w *mcpWaits) list() []MCPApproval {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.listLocked()
}

func (w *mcpWaits) listLocked() []MCPApproval {
	out := make([]MCPApproval, len(w.waits))
	for i, x := range w.waits {
		x.redraw()
		out[i] = x.a
		out[i].Card = x.card()
		out[i].Detached = x.callers == 0
		out[i].Version = x.ver
	}
	return out
}

func (w *mcpWaits) changed() {
	l := w.listLocked()
	if w.emit != nil {
		w.emit(EventMCPWaiting, l)
	}
}

// mcpGroup is the group of writes an Always covers in a project.
type mcpGroup struct {
	project      id.Project
	kind, target string
}

// setMode is the new permission for changes (mcp_ask), for the cards
// drawn from now and for the answers given before it. It answers no card:
// each still needs the user's answer, on the options drawn now.
func (w *mcpWaits) setMode(mode string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := 0
	for _, x := range w.byKey {
		if x.mode != mode {
			x.mode = mode
			n++
		}
	}
	if n > 0 {
		w.changed()
	}
}

// setHad is whether an Always for group g is in force now, for the cards
// drawn from now.
func (w *mcpWaits) setHad(g mcpGroup, had bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := 0
	for _, x := range w.byKey {
		if x.a.Project == g.project && x.a.Card.Kind == g.kind && x.a.Card.Target == g.target && x.had != had {
			x.had = had
			n++
		}
	}
	if n > 0 {
		w.changed()
	}
}

// Caps on the cards that wait, so a client can't bury the user in them.
const (
	maxWaitsPerClient = 8
	maxWaits          = 16
)

// holdWait is how long a card stays open while no call waits for it, and
// how long an answer or a result that no call got waits for the same
// call again; tests shorten it. These stay outside the caps, which count
// the cards on show: each goes after holdWait.
var holdWait = 30 * time.Minute

// errStillWaiting is a call that stopped waiting while its card stays.
var errStillWaiting = errors.New("app: the card still waits")

// errAskedAgain is a call whose card a new card for the same call
// replaced, as the project changed meanwhile.
var errAskedAgain = errors.New("app: asked again on a new card")

// errNoCard is a joinOnly call with no card of the same call to join.
var errNoCard = errors.New("app: no card to join")

// ask shows r's card, or joins the card of the same call (r.key) that is
// open already, and waits until wait runs out or ctx ends. The first call
// that sees the answer runs it with r.run, without ctx's cancel, so a
// write that started ends; every call that waits gets its result. A
// result that no call got back waits holdWait for the same call again,
// so the other app always learns it.
func (w *mcpWaits) ask(ctx context.Context, r mcpAsk, wait time.Duration) (mcpserver.ToolResult, error) {
	w.mu.Lock()
	if w.byKey == nil {
		w.byKey = map[string]*mcpWait{}
	}
	x := w.byKey[r.key]
	if x != nil && !x.claimed && x.stale(r) {
		// This call asks again; the calls that wait for the old card
		// end with errAskedAgain.
		w.dropLocked(x)
		close(x.ended)
		x = nil
	}
	if x == nil && r.joinOnly {
		w.mu.Unlock()
		return mcpserver.ToolResult{}, errNoCard
	}
	if x == nil {
		if err := w.fullLocked(r.a.Client); err != nil {
			w.mu.Unlock()
			return mcpserver.ToolResult{}, err
		}
		x = &mcpWait{a: r.a, key: r.key, same: r.same, onAnswer: r.onAnswer, mode: r.mode, had: r.had,
			answered: make(chan struct{}), fin: make(chan struct{}), ended: make(chan struct{})}
		w.byKey[r.key] = x
		w.waits = append(w.waits, x)
	}
	// A card that is open already keeps its own mode and had: setMode and
	// setHad keep them current, while r's were read when this call began
	// and may be older. A new card's may be older too, if the permission
	// changed between that read and this lock; Answer reads it live and
	// refuses an answer to options drawn from it.
	x.callers++
	if x.expiry != nil {
		x.expiry.Stop()
	}
	w.changed()
	w.mu.Unlock()

	t := time.NewTimer(wait)
	defer t.Stop()
	answered := x.answered
	for {
		select {
		case <-x.fin:
			return w.deliver(ctx, x), nil
		case <-x.ended:
			w.mu.Lock()
			x.callers--
			w.mu.Unlock()
			return mcpserver.ToolResult{}, errAskedAgain
		case <-answered:
			answered = nil
			if w.claim(x) {
				w.finish(x, func() mcpserver.ToolResult { return r.run(context.WithoutCancel(ctx), x.ans) })
				return w.deliver(ctx, x), nil
			}
			// Another call runs it, and its result comes on fin; or a new
			// card replaced it, and ended says so.
		case <-t.C:
			w.leave(x)
			return mcpserver.ToolResult{}, errStillWaiting
		case <-ctx.Done():
			w.leave(x)
			return mcpserver.ToolResult{}, ctx.Err()
		}
	}
}

// done returns the result of the call key that ran while no call could
// take it back, such as when the other app stopped waiting. The call
// that gets it takes it: it isn't returned twice.
func (w *mcpWaits) done(key string) (mcpserver.ToolResult, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	x := w.byKey[key]
	if x == nil {
		return mcpserver.ToolResult{}, false
	}
	select {
	case <-x.fin:
		w.dropLocked(x)
		return x.res, true
	default:
		return mcpserver.ToolResult{}, false
	}
}

// takeOver runs the call key without asking, with the answer ans: an
// Always for its group is in force now, or the permission doesn't ask
// (never); false means the call must ask instead. With run, the write as
// an answered card runs it (ask), so the run gets an answer: ans, or a
// Deny held for this call. With takeOpen false, an open card of the same
// call that no one answered isn't taken over: the call joins it in ask,
// as a card shown before the permission changed still needs an answer.
//   - No card or answer of the same call: it runs.
//   - A call runs that card's answer already: this call joins the run and
//     gets its result, so the write runs once.
//   - The card is being answered: false. The call joins the card in ask
//     and gets the answer, so a Deny given at that moment wins.
//   - Otherwise it takes the card or the held answer over: the card goes,
//     the calls that wait for it get this run's result, and no answer is
//     left to run later without a card. A held Deny is this call's
//     answer: the run returns the denial and writes nothing, even when
//     the Deny's record failed and the Always is still the newest. It
//     isn't checked for being stale as an Always is (stale): a Deny that
//     an Always came after still refuses this one call, which fails safe,
//     and the call after it runs under the Always.
//   - A call that joins a run waits approvalWait at most, as in ask.
func (w *mcpWaits) takeOver(ctx context.Context, key string, ans mcpAnswer, takeOpen bool,
	run func(context.Context, mcpAnswer) mcpserver.ToolResult) (mcpserver.ToolResult, bool, error) {
	w.mu.Lock()
	x := w.byKey[key]
	open := false
	if x != nil {
		select {
		case <-x.answered:
		default:
			open = true
		}
	}
	switch {
	case x == nil:
		w.mu.Unlock()
		return run(ctx, ans), true, nil
	case x.answering, open && !x.claimed && !takeOpen:
		w.mu.Unlock()
		return mcpserver.ToolResult{}, false, nil
	case x.claimed:
		x.callers++
		if x.expiry != nil {
			x.expiry.Stop()
		}
		w.mu.Unlock()
		t := time.NewTimer(approvalWait)
		defer t.Stop()
		select {
		case <-x.fin:
			return w.deliver(ctx, x), true, nil
		case <-t.C:
			w.leave(x)
			return mcpserver.ToolResult{}, true, errStillWaiting
		case <-ctx.Done():
			w.leave(x)
			return mcpserver.ToolResult{}, true, ctx.Err()
		}
	}
	if !open {
		// The answer held for this call is its answer: a Deny refuses it.
		ans = x.ans
	}
	x.claimed = true
	x.callers++
	if x.expiry != nil {
		x.expiry.Stop()
	}
	if i := slices.Index(w.waits, x); i >= 0 {
		w.waits = slices.Delete(w.waits, i, i+1)
		w.changed()
	}
	w.mu.Unlock()
	w.finish(x, func() mcpserver.ToolResult { return run(context.WithoutCancel(ctx), ans) })
	return w.deliver(ctx, x), true, nil
}

// finish runs x's write, which this call claimed, and gives its result to
// every call that waits for it. A panic in the write ends x too: the
// calls that wait get a failure, the call key is free for the next call,
// and the panic goes on up to Call's recover, which logs it.
func (w *mcpWaits) finish(x *mcpWait, run func() mcpserver.ToolResult) {
	defer func() {
		if p := recover(); p != nil {
			w.mu.Lock()
			x.res = mcpserver.TextResult(x.a.Tool+" failed inside Jenab; the app's log has the details. "+
				"Check with the read tools what it changed before calling again.", true)
			close(x.fin)
			w.dropLocked(x)
			w.mu.Unlock()
			panic(p)
		}
	}()
	res := run()
	w.mu.Lock()
	x.res = res
	close(x.fin)
	w.mu.Unlock()
}

// fullLocked refuses a new card past the caps.
func (w *mcpWaits) fullLocked(client string) error {
	n := 0
	for _, x := range w.waits {
		if x.a.Client == client {
			n++
		}
	}
	switch {
	case n >= maxWaitsPerClient:
		return fixf("Not written: %d writes from %s already wait for approval in Jenab, the most there can be. "+
			"Wait until the user has answered those, then call again.", n, clientLabel(client))
	case len(w.waits) >= maxWaits:
		return fixf("Not written: %d writes from other apps already wait for approval in Jenab, the most there can be. "+
			"Wait until the user has answered those, then call again.", len(w.waits))
	}
	return nil
}

func (w *mcpWaits) claim(x *mcpWait) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if x.claimed || x.gone {
		return false
	}
	x.claimed = true
	return true
}

// deliver returns x's result to a call. A call whose ctx ended may not
// get it back, so then the result stays for the same call again.
func (w *mcpWaits) deliver(ctx context.Context, x *mcpWait) mcpserver.ToolResult {
	w.mu.Lock()
	defer w.mu.Unlock()
	x.callers--
	if ctx.Err() == nil {
		w.dropLocked(x)
	} else if x.callers == 0 {
		w.holdLocked(x)
	}
	return x.res
}

// leave is a call that stops waiting; the card stays.
func (w *mcpWaits) leave(x *mcpWait) {
	w.mu.Lock()
	defer w.mu.Unlock()
	x.callers--
	if x.callers == 0 {
		w.holdLocked(x)
	}
	w.changed()
}

// holdLocked ends x after holdWait, unless a call joins it first.
func (w *mcpWaits) holdLocked(x *mcpWait) {
	if x.gone {
		return
	}
	if x.expiry != nil {
		x.expiry.Stop()
	}
	x.expiry = time.AfterFunc(holdWait, func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		if x.callers == 0 && !x.answering {
			w.dropLocked(x)
		}
	})
}

// dropLocked forgets x: its card goes, and no call picks it up again.
func (w *mcpWaits) dropLocked(x *mcpWait) {
	x.gone = true
	if x.expiry != nil {
		x.expiry.Stop()
	}
	if w.byKey[x.key] == x {
		delete(w.byKey, x.key)
	}
	if i := slices.Index(w.waits, x); i >= 0 {
		w.waits = slices.Delete(w.waits, i, i+1)
		w.changed()
	}
}

// cardLive is what a card's options depend on as it is when the user
// answers: the permission for changes, and whether an Always for the
// card's group is in force.
type cardLive struct {
	mode string
	had  bool
}

// target is the card wid's project and group, for reading them live;
// false if it doesn't wait or has no group.
func (w *mcpWaits) target(wid string) (mcpGroup, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, x := range w.waits {
		if x.a.ID == wid {
			_, grouped := alwaysWhat[x.a.Card.Kind]
			return mcpGroup{x.a.Project, x.a.Card.Kind, x.a.Card.Target}, grouped
		}
	}
	return mcpGroup{}, false
}

// errOptionsChanged is an answer to a card whose options changed since
// the user saw them.
var errOptionsChanged = &UIError{Kind: KindInvalid,
	Message: "The permission for changes from other apps, or an Always, changed since this card showed; choose again."}

// answer gives the waiting write wid the user's answer. seen is the
// card's version the user answered (MCPApproval.Version); 0 checks only
// live. live, if not nil, is the card's project as read just now. When
// the card's options as drawn now aren't the ones the user saw, the
// answer is refused, so the user chooses again on the card as it is now.
// The grant must be one of the card's options. The answer is recorded
// before any call sees it, and the card can't run out meanwhile.
func (w *mcpWaits) answer(wid string, seen int, g chat.Grant, note string, live *cardLive) error {
	w.mu.Lock()
	i := slices.IndexFunc(w.waits, func(x *mcpWait) bool { return x.a.ID == wid })
	if i < 0 {
		w.mu.Unlock()
		return &UIError{Kind: KindNotFound, Message: "This write doesn't wait any more: it was answered, or its card ran out of time.", Cause: store.ErrNotFound}
	}
	x := w.waits[i]
	before := x.ver
	if live != nil {
		x.mode = live.mode
		if _, grouped := alwaysWhat[x.a.Card.Kind]; grouped {
			x.had = live.had
		}
	}
	x.redraw()
	if x.ver != before {
		w.changed()
	}
	if (seen != 0 && seen != x.ver) || (seen == 0 && x.ver != before) {
		w.mu.Unlock()
		return errOptionsChanged
	}
	if !slices.ContainsFunc(x.card().Options, func(o chat.ApprovalOption) bool { return o.Grant == g }) {
		w.mu.Unlock()
		return &UIError{Kind: KindInvalid, Message: "That answer isn't one of the card's options.", Details: string(g)}
	}
	w.waits = slices.Delete(w.waits, i, i+1)
	// answering must end with answered closed, on every way out: a call
	// that takeOver sent to ask waits for it, and no expiry ends x
	// meanwhile. Every refusal comes before this line; the defer below
	// ends it, even if recording the answer panics.
	x.answering = true
	if x.expiry != nil {
		x.expiry.Stop()
	}
	mode := x.mode
	w.changed()
	w.mu.Unlock()
	ans := mcpAnswer{grant: g, note: note, mode: mode, byUser: true}
	defer func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		x.answering = false
		x.ans, x.ansMode = ans, ans.mode
		close(x.answered)
		if x.callers == 0 {
			w.holdLocked(x)
		}
	}()
	if x.onAnswer != nil {
		x.onAnswer(ans)
	}
	return nil
}

// approvalWait is how long a call waits for the user; tests shorten it.
var approvalWait = mcpserver.ApprovalWait

// waitText is a write's error when its call stopped waiting (SPEC 8.12).
func waitText(what string) string {
	return fmt.Sprintf("Not written yet: %s waits for approval in Jenab, and no one has answered within %s. "+
		"The card stays open there for %s. Ask the user to answer it, then call the tool again with the same arguments: "+
		"that call gets their answer, and the write runs at most once. Other arguments make a new card.",
		what, minutes(approvalWait), minutes(holdWait))
}

func minutes(d time.Duration) string {
	if d >= time.Minute && d%time.Minute == 0 {
		if d == time.Minute {
			return "1 minute"
		}
		return fmt.Sprintf("%d minutes", d/time.Minute)
	}
	return d.String()
}

// changesOffText is a write whose call waited while the user took back
// the permission for changes, or kept the project from other apps.
const changesOffText = "Not written: while this write waited, the user stopped letting other apps change this project in Jenab. Reading may still work."

// clientLabel is a client's name for the card: "claude-code" is "Claude
// Code".
func clientLabel(client string) string {
	words := strings.Split(client, "-")
	for i, w := range words {
		if w != "" {
			words[i] = strings.ToUpper(w[:1]) + w[1:]
		}
	}
	return strings.Join(words, " ")
}

// mcpRisk is every outside write's risk line: it counts as after
// untrusted content (8.12).
const mcpRisk = "This comes from another app on this computer, not from a chat in Jenab. Its agent may have read web pages or files, " +
	"so check that this is what you want. You can undo it in the project's settings, under Changes from other apps."

// askMode is the permission for changes from other apps (mcp_ask):
// never, always or every.
func (s *MCPService) askMode() string {
	if s.settings == nil {
		return config.MCPAskEvery
	}
	return s.settings.Get().MCPAsk
}

// changesOn reports whether other apps may change project p now.
func (s *MCPService) changesOn(p id.Project) bool {
	return s.writesOn() && s.projectOn(p)
}

// configGuide is the guide to views and pages: the config-guide skill,
// with its parts about the agent's own tools that other apps don't have
// (open_page, delete_config, Undo turn) put for what they can do.
func (s *MCPService) configGuide(m map[string]json.RawMessage) mcpserver.ToolResult {
	if len(m) > 0 {
		return mcpserver.TextResult("config_guide takes no arguments", true)
	}
	text, err := mcpConfigGuide()
	if err != nil {
		return failed("config_guide", err)
	}
	return mcpserver.TextResult(text, false)
}

// guideParts are what config_guide puts in place of the skill's text
// for the agent. Each must be in the skill, so a change to it fails
// TestMCPConfigGuide rather than leaving a tool other apps don't have.
var guideParts = []struct{ agent, mcp string }{
	{"After saving, call `open_page(id, filters)` to show the page in this chat.",
		"After saving, `read_page(id)` returns what the page shows; the user opens it in Jenab."},
	{"- Delete with `delete_config(id)` only when the user asked to remove that view or page, and the project card shows nothing else using it. " +
		"A view still on a page, or opened by a button or a row action, is refused, with what uses it named.",
		"- Other apps can't delete views or pages. When one should go, say so to the user: they can have the agent in a Jenab chat delete it."},
	{"- To remove a page, delete the page, then each of its views that no other page shows (the card's Pages lines say which). Leave the views other pages use.\n",
		""},
	{"- Undo turn takes back the saves and deletes of its turn.",
		"- The user can undo each save from another app in Jenab, under the project's changes from other apps."},
}

// mcpConfigGuide builds config_guide's text from the skill.
func mcpConfigGuide() (string, error) {
	set, err := skill.Builtin()
	if err != nil {
		return "", err
	}
	sk, ok := set.Get(chat.KindMother, "config-guide")
	if !ok {
		return "", errors.New("app: the config-guide skill isn't there")
	}
	text := strings.ReplaceAll(sk.Body, "\r\n", "\n")
	for _, p := range guideParts {
		if !strings.Contains(text, p.agent) {
			return "", fmt.Errorf("app: the config-guide skill no longer has %q", p.agent)
		}
		text = strings.Replace(text, p.agent, p.mcp, 1)
	}
	return text, nil
}

// prepared is a write checked and ready to ask for.
type prepared struct {
	card chat.Approval
	// noop: the write would change nothing, so it runs without asking.
	noop bool
	// quiet, if set, runs the write without asking if it still changes
	// nothing, planned again in its own transaction; else it writes
	// nothing and returns store.ErrWouldWrite, and the write asks.
	quiet func(ctx context.Context) (string, id.Change, error)
	// same is what two calls with the same key must share to be the same
	// write (mcpAsk.same); "" is the whole card.
	same string
	// run does the write and returns its result and change.
	run func(ctx context.Context) (string, id.Change, error)
}

// writeKind is a write tool's approval kind: for the others, the group
// an Always covers.
func writeKind(name string) string {
	switch name {
	case "insert":
		return KindMCPRows
	case "update_memory":
		return KindMCPMemory
	case "save_view", "save_page":
		return KindMCPViews
	}
	return KindMCPCreateTable
}

// alwaysWhat names the writes an Always covers, by kind.
var alwaysWhat = map[string]string{
	KindMCPRows:   "new rows",
	KindMCPMemory: "project memory edits",
	KindMCPViews:  "saved views and pages",
}

// alwaysLabel is the card's Always option. The client's name is the one
// it gives itself, which any app on this computer could give, so the
// option says so.
func alwaysLabel(kind, client string) string {
	return fmt.Sprintf("Always for %s from apps that call themselves %s, in this project", alwaysWhat[kind], clientLabel(client))
}

// askedBy is a card's Why line.
func askedBy(client string) string {
	return fmt.Sprintf("An app that calls itself %s asks, over MCP.", clientLabel(client))
}

// callKey is a call's key for its card: the same client, tool and
// arguments in the same project, as the other app sends them again. The
// arguments are compared as JSON values, so a retry that spells them
// another way (key order, spaces, 1.0 for 1) is the same call.
func callKey(p id.Project, client, name string, m map[string]json.RawMessage) string {
	return string(p) + "\x00" + client + "\x00" + name + "\x00" + canonJSON(m)
}

// canonJSON is m as JSON with sorted keys at every level and each number
// in one spelling.
func canonJSON(m map[string]json.RawMessage) string {
	v := make(map[string]any, len(m))
	for k, raw := range m {
		d := json.NewDecoder(bytes.NewReader(raw))
		d.UseNumber()
		var x any
		if err := d.Decode(&x); err != nil {
			x = string(raw) // the tool refuses it later
		}
		v[k] = canonNumbers(x)
	}
	out, _ := json.Marshal(v) // maps marshal with sorted keys
	return string(out)
}

func canonNumbers(x any) any {
	switch x := x.(type) {
	case map[string]any:
		for k, e := range x {
			x[k] = canonNumbers(e)
		}
	case []any:
		for i, e := range x {
			x[i] = canonNumbers(e)
		}
	case json.Number:
		return json.Number(canonNumber(string(x)))
	}
	return x
}

// canonNumber spells a JSON number one way: an integer in its exact
// digits, however it is spelled (1e20, 1.0e20, 100000000000000000000),
// else the shortest float that reads back the same. -0 is 0. A number
// past float64's range keeps its spelling, and one too small for it, such
// as 1e-400, reads as 0 and keys as "0". Floats that are one float64
// after rounding share a key. A float beyond
// float64's precision, such as 0.1000000000000000000001, reads as the
// nearest float64, so it shares a key with that float: the write would
// store that value anyway. Strings are compared as sent, so text in NFC
// and in NFD gets two cards, as the rows would differ; arguments that
// aren't valid JSON keep their raw text, and the tool refuses them.
func canonNumber(s string) string {
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return s // past float64's range: as sent
	}
	if f == math.Trunc(f) {
		// An integer, in exact digits however it is spelled: 1e20 and
		// 100000000000000000000 are one value. The float check first
		// keeps a huge exponent from making a huge number.
		if r, ok := new(big.Rat).SetString(s); ok && r.IsInt() {
			return r.Num().String()
		}
	}
	return strconv.FormatFloat(f, 'g', -1, 64)
}

// write runs a write tool on an open project: the checks, the permission
// for changes (mcp_ask), and the approval in the app when it asks, then
// the agent's tool. Call has checked that other apps may change the
// project.
func (s *MCPService) write(ctx context.Context, env *tool.Env, client, name string, m map[string]json.RawMessage) mcpserver.ToolResult {
	p := env.Project
	// What another app writes comes from outside the project: its tables
	// are marked, as rows from a web page are (TASK-093).
	ctx = store.WithOutside(ctx)
	key := callKey(p.ID, client, name, m)
	if res, ok := s.waits.done(key); ok {
		return res
	}
	pr, err := s.prepare(ctx, env, name, m)
	if err != nil {
		return writeFailed(name, err)
	}
	result := func(text string, change id.Change, err error) mcpserver.ToolResult {
		if err != nil {
			return writeFailed(name, err)
		}
		if change != "" {
			text += fmt.Sprintf("\nChange %s. The user can undo it in Jenab, under the project's changes from other apps.", change)
		}
		return mcpserver.TextResult(text, false)
	}
	// A write of rows that are all there runs without a card. If a row
	// changed since the plan, the write would now write: it is planned
	// again, and asks with a card for what it would write now, or runs
	// quietly again if a second plan finds nothing to write; twice at most.
	for try := 0; pr.quiet != nil && try < 2; try++ {
		testHook("quiet")
		text, change, err := pr.quiet(ctx)
		if !errors.Is(err, store.ErrWouldWrite) {
			return result(text, change, err)
		}
		testHook("plan")
		if pr, err = s.prepare(ctx, env, name, m); err != nil {
			return writeFailed(name, err)
		}
	}
	if pr.quiet != nil {
		// The rows changed under both quiet runs, and the last plan again
		// finds nothing to write: the card can't say what the write will
		// do, so it asks for whatever the write finds when it runs.
		pr.card.Ask = fmt.Sprintf("Write the rows of this %s call in %s? Rows it names changed while it ran, so it adds or updates whatever is missing when it runs, as the call says.",
			name, env.Project.Name)
	}
	run := func(ctx context.Context) mcpserver.ToolResult { return result(pr.run(store.WithOutside(ctx))) }
	if pr.noop {
		// A memory edit or a config save that changes nothing. Both carry
		// the revision they read, which the write checks in its own
		// transaction, and every change raises it: if the section or
		// config changed since the plan, the write is refused, and writes
		// nothing.
		testHook("noop")
		return run(ctx)
	}
	// The permission is read once, here: a write that started under Don't
	// ask, or under an Always at Ask, allow Always, finishes as such even
	// if the user chooses Ask every time while it runs. Only a call that
	// waits on a card sees the change (setMode, and Answer's live read).
	mode := s.askMode()
	kind, target := writeKind(name), "mcp:"+client
	had := false // an Always for this group is in force
	var latestID id.Approval
	// Don't ask uses no Always, so it doesn't read the approvals: a store
	// that fails to read them doesn't stop its write.
	if kind != KindMCPCreateTable && mode != config.MCPAskNever {
		last, ok, err := p.DB.LatestApproval(ctx, kind, target)
		if err != nil {
			return failed(name, err)
		}
		had, latestID = ok && last.Answer == chat.GrantAlways, last.ID
	}
	answered := func(ctx context.Context, ans mcpAnswer) mcpserver.ToolResult {
		if ans.grant == chat.GrantDeny {
			return mcpserver.TextResult(denyText(ans.note), true)
		}
		// The permission may have gone while the card waited.
		if !s.changesOn(p.ID) {
			return mcpserver.TextResult(changesOffText, true)
		}
		return run(ctx)
	}
	// Don't ask runs the write now, and so does an Always for its group at
	// Ask, allow Always. Ask every time asks for each one, and leaves the
	// Always unused. A card of the same call shown before the permission
	// changed still needs an answer (takeOver's takeOpen).
	var res mcpserver.ToolResult
	ok := false
	switch {
	case mode == config.MCPAskNever:
		res, ok, err = s.waits.takeOver(ctx, key, mcpAnswer{grant: chat.GrantOnce, mode: mode}, false, answered)
	case mode == config.MCPAskAlways && had && kind != KindMCPCreateTable:
		res, ok, err = s.waits.takeOver(ctx, key, mcpAnswer{grant: chat.GrantAlways, mode: mode}, true, answered)
	}
	switch {
	case errors.Is(err, errStillWaiting):
		return mcpserver.TextResult(waitText("this write"), true)
	case err != nil:
		return writeFailed(name, err)
	case ok:
		return res
	}
	// Otherwise it asks; or the card of this call is open or being
	// answered, and its answer counts.
	card := pr.card
	card.ID = id.Approval(id.New())
	card.Kind, card.Target = kind, target
	card.Why = askedBy(client)
	card.Risk = mcpRisk
	if kind == KindMCPCreateTable {
		card.Options = []chat.ApprovalOption{{Label: "Once", Grant: chat.GrantOnce}, {Label: "Deny", Grant: chat.GrantDeny}}
	} // the others' options follow the permission and the Always when the card is drawn (mcpWait.card)
	same := pr.same
	if same == "" {
		same = strings.Join([]string{card.Ask, card.Details, card.Before, card.After}, "\x00")
	}
	a := MCPApproval{ID: string(card.ID), Project: p.ID, ProjectName: p.Name, Client: client, Tool: name, Card: card, At: time.Now()}
	res, err = s.waits.ask(ctx, mcpAsk{
		key: key, a: a, same: same, mode: mode, had: had, latestID: latestID, joinOnly: mode == config.MCPAskNever,
		onAnswer: func(ans mcpAnswer) {
			s.recordAnswer(p.ID, store.Approval{ID: card.ID, Kind: kind, Target: target, Answer: ans.grant, Note: ans.note, Source: id.SourceUser}, ans.mode)
		},
		run: answered,
	}, approvalWait)
	switch {
	case errors.Is(err, errStillWaiting):
		return mcpserver.TextResult(waitText("this write"), true)
	case errors.Is(err, errAskedAgain):
		return mcpserver.TextResult(askedAgainText, true)
	case errors.Is(err, errNoCard):
		// Don't ask, and the card it would have joined went meanwhile.
		return answered(ctx, mcpAnswer{grant: chat.GrantOnce, mode: mode})
	case err != nil:
		return writeFailed(name, err)
	}
	return res
}

// beforeUnasked, in tests, runs at a stage of a write that runs without a
// card: "quiet" before an insert of rows that are all there, "plan" before
// it is planned again, "noop" before a write that changes nothing; so a
// test can change the project between a plan and its write.
var beforeUnasked func(stage string)

func testHook(stage string) {
	if beforeUnasked != nil {
		beforeUnasked(stage)
	}
}

// askedAgainText is a write's error when a newer call of it replaced its
// card, as the project changed while the card waited.
const askedAgainText = "Not written: the project changed while this write waited for approval in Jenab, so a newer call of it shows a new card there. " +
	"Call the tool again with the same arguments to wait for that card."

// recordAnswer keeps the user's answer to a card in _jenab_approvals,
// given at the permission mode. The call that asked may be gone, so it
// opens the project itself.
func (s *MCPService) recordAnswer(pid id.Project, rec store.Approval, mode string) {
	ctx := context.Background()
	p, err := s.projects.OpenQuietly(ctx, pid)
	if err != nil {
		s.log.Warn("mcp: the approval couldn't be recorded", "project", pid, "err", err)
		return
	}
	defer p.Release()
	g := mcpGroup{pid, rec.Kind, rec.Target}
	_, grouped := alwaysWhat[rec.Kind]
	switch {
	case grouped && mode != config.MCPAskAlways:
		// Outside Ask, allow Always an answer is for its own write: it
		// neither uses nor ends an Always, which counts again at Ask,
		// allow Always. The click is kept under a kind of its own that
		// Approved and LatestApproval don't read.
		rec.Kind += kindOneWrite
		rec.Note = strings.TrimSpace("Answered for this write alone; an Always stays as it was. " + rec.Note)
		if err := p.DB.RecordApproval(ctx, rec); err != nil {
			s.log.Warn("mcp: the approval couldn't be recorded", "project", pid, "err", err)
		}
		return
	case grouped && rec.Answer == chat.GrantOnce:
		// A Once while an Always for the group is in force, given after
		// the card showed, changes nothing: the write runs, and the Always
		// stays. The click is still kept, under a kind of its own.
		if had, err := p.DB.Approved(ctx, rec.Kind, rec.Target); err == nil && had {
			rec.Kind += kindOnceKept
			rec.Note = strings.TrimSpace("Once while an Always was in force; the Always stays. " + rec.Note)
			if err := p.DB.RecordApproval(ctx, rec); err != nil {
				s.log.Warn("mcp: the approval couldn't be recorded", "project", pid, "err", err)
			}
			return
		}
	}
	if err := p.DB.RecordApproval(ctx, rec); err != nil {
		s.log.Warn("mcp: the approval couldn't be recorded", "project", pid, "err", err)
		return
	}
	if grouped {
		s.waits.setHad(g, rec.Answer == chat.GrantAlways)
	}
}

// denyText is a denied write's result, with the user's note.
func denyText(note string) string {
	t := "Not written: the user denied it in Jenab."
	if n := strings.TrimSpace(note); n != "" {
		t += " Their note: " + n
	}
	return t
}

// writeFailed is a write's error: a mistake the model can fix with its
// text, else a failure.
func writeFailed(name string, err error) mcpserver.ToolResult {
	var te *tool.Error
	var fix *mcpFix
	switch {
	case errors.As(err, &te):
		return mcpserver.TextResult(te.Msg, true)
	case errors.As(err, &fix):
		return mcpserver.TextResult(fix.msg, true)
	}
	return failed(name, err)
}

// prepare checks a write as its tool would, and builds its card and how
// it runs. A write that would fail fails here, before the user is asked.
func (s *MCPService) prepare(ctx context.Context, env *tool.Env, name string, m map[string]json.RawMessage) (prepared, error) {
	switch name {
	case "insert":
		return s.prepInsert(ctx, env, m)
	case "update_memory":
		return s.prepMemory(ctx, env, m)
	case "save_view":
		return s.prepConfig(ctx, env, store.KindView, m)
	case "save_page":
		return s.prepConfig(ctx, env, store.KindPage, m)
	case "create_table":
		return s.prepTable(ctx, env, m)
	}
	return prepared{}, fixf("there is no tool %s", name)
}

// runAgentTool runs one of the agent's tools with args.
func runAgentTool(ctx context.Context, env *tool.Env, name string, args json.RawMessage) (string, id.Change, error) {
	t, ok := mcpserver.Builtins()[name]
	if !ok {
		return "", "", fmt.Errorf("app: the agent has no tool %s", name)
	}
	r, err := tool.Run(ctx, t, tool.Call{ID: id.New(), Args: args, Env: env})
	if err != nil {
		return "", "", err
	}
	change := r.Change
	for _, n := range r.Notices {
		if change == "" && n.Change != "" {
			change = id.Change(n.Change)
		}
	}
	return r.Text, change, nil
}

func (s *MCPService) prepInsert(ctx context.Context, env *tool.Env, m map[string]json.RawMessage) (prepared, error) {
	if err := noArgs("insert", m, "table", "rows", "on_conflict"); err != nil {
		return prepared{}, err
	}
	args, _ := json.Marshal(m)
	t, note, err := tool.CheckInsert(ctx, env, args)
	if err != nil {
		return prepared{}, err
	}
	run := func(ctx context.Context) (string, id.Change, error) { return runAgentTool(ctx, env, "insert", args) }
	// What the write would change (TASK-088). A plan that fails, such as
	// on a taken key with on_conflict error, leaves the card as it was:
	// the write itself then says why. A write of rows that are all there
	// already runs without asking, if they still are when it runs.
	_, plan, perr := tool.PlanInsert(ctx, env, args)
	var quiet func(ctx context.Context) (string, id.Change, error)
	if perr == nil && plan.Inserted == 0 && plan.Updated == 0 {
		quiet = func(ctx context.Context) (string, id.Change, error) {
			text, err := tool.InsertUnchanged(ctx, env, args)
			return text, "", err
		}
	}
	var rows []json.RawMessage
	_ = json.Unmarshal(m["rows"], &rows) // CheckInsert read them
	var b strings.Builder
	for i, r := range rows {
		line := string(r)
		if len([]rune(line)) > 400 {
			line = string([]rune(line)[:400]) + "…"
		}
		fmt.Fprintf(&b, "%d. %s\n", i+1, line)
	}
	if note != "" {
		fmt.Fprintf(&b, "%s\n", note)
	}
	n := len(rows)
	ask := fmt.Sprintf("Add %s to %s in %s?", rowWord(n), t.Name, env.Project.Name)
	if perr == nil && (len(plan.There) > 0 || plan.Updated > 0) {
		// Only what the write changes; the rest is there already, or
		// repeats a row of the call.
		ask = fmt.Sprintf("Add %s to %s in %s", rowWord(plan.Inserted), t.Name, env.Project.Name)
		if plan.Updated > 0 {
			ask += fmt.Sprintf(" and update %s there", rowWord(plan.Updated))
		}
		ask += "?"
		if stored := len(plan.Stored()); stored > 0 {
			ask += fmt.Sprintf(" %d of the %d are there already.", stored, n)
		}
		switch rep := len(plan.There) - len(plan.Stored()); {
		case rep == 1:
			ask += " 1 repeats an earlier row of the call."
		case rep > 1:
			ask += fmt.Sprintf(" %d repeat an earlier row of the call.", rep)
		}
	}
	return prepared{
		card: chat.Approval{
			Ask:     ask,
			Details: strings.TrimRight(b.String(), "\n"),
		},
		// The rows show as the call spells them; the key compares their
		// values.
		same:  fmt.Sprintf("Add %d to %s in %s", n, t.Name, env.Project.Name),
		run:   run,
		quiet: quiet,
	}, nil
}

func rowWord(n int) string {
	if n == 1 {
		return "1 row"
	}
	return fmt.Sprintf("%d rows", n)
}

func (s *MCPService) prepMemory(ctx context.Context, env *tool.Env, m map[string]json.RawMessage) (prepared, error) {
	if err := noArgs("update_memory", m, "section", "content", "expected_revision"); err != nil {
		return prepared{}, err
	}
	if _, ok := m["scope"]; ok {
		return prepared{}, fixf("update_memory edits project memory only here; it takes no scope")
	}
	m["scope"] = json.RawMessage(`"project"`)
	args, _ := json.Marshal(m)
	ut, ok := mcpserver.Builtins()["update_memory"].(tool.Preflighter)
	if !ok {
		return prepared{}, errors.New("app: update_memory has no preflight")
	}
	needs, err := ut.Preflight(ctx, tool.Call{ID: id.New(), Args: args, Env: env})
	if err != nil {
		return prepared{}, err
	}
	run := func(ctx context.Context) (string, id.Change, error) {
		return runAgentTool(ctx, env, "update_memory", args)
	}
	if len(needs.Approvals) == 0 {
		return prepared{noop: true, run: run}, nil
	}
	card := needs.Approvals[0]
	card.Ask = strings.Replace(card.Ask, "project memory", "the project memory of "+env.Project.Name, 1)
	return prepared{card: chat.Approval{Ask: card.Ask, Before: card.Before, After: card.After}, run: run}, nil
}

func (s *MCPService) prepConfig(ctx context.Context, env *tool.Env, kind store.ConfigKind, m map[string]json.RawMessage) (prepared, error) {
	name := "save_" + string(kind)
	if err := noArgs(name, m, "config", "revision"); err != nil {
		return prepared{}, err
	}
	var src string
	if err := json.Unmarshal(m["config"], &src); err != nil || strings.TrimSpace(src) == "" {
		return prepared{}, fixf("%s needs config, the whole %s as YAML", name, kind)
	}
	rev := 0
	if raw, ok := m["revision"]; ok {
		if err := json.Unmarshal(raw, &rev); err != nil || rev < 1 {
			return prepared{}, fixf("revision is the number read_config showed, 1 or more; leave it out for a new %s", kind)
		}
	}
	cid, _, title, err := tool.CheckConfig(ctx, env, kind, src)
	if err != nil {
		return prepared{}, err
	}
	args, _ := json.Marshal(m)
	run := func(ctx context.Context) (string, id.Change, error) { return runAgentTool(ctx, env, name, args) }
	cur, err := env.Project.DB.Config(ctx, kind, cid)
	var replaces bool
	switch {
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		return prepared{}, err
	case cur.Live():
		if rev == 0 {
			return prepared{}, fixf("the %s %s exists already, at revision %d: read it with read_config and pass that revision to replace it, or use another id", kind, cid, cur.Revision)
		}
		if rev != cur.Revision {
			return prepared{}, fixf("Not saved: the %s %s changed after you read revision %d; it is at revision %d now. Read it again with read_config and make your change on that.", kind, cid, rev, cur.Revision)
		}
		if cur.YAML == src {
			return prepared{noop: true, run: run}, nil
		}
		replaces = true
	}
	ask := fmt.Sprintf("Save the new %s %s", kind, cid)
	if replaces {
		ask = fmt.Sprintf("Replace the %s %s (revision %d)", kind, cid, cur.Revision)
	}
	if title != "" {
		ask += fmt.Sprintf(", %q,", title)
	}
	ask += " in " + env.Project.Name + "?"
	return prepared{card: chat.Approval{Ask: ask, Details: src}, run: run}, nil
}

// tableArgs are create_table's arguments.
type tableArgs struct {
	Name    string `json:"name"`
	Columns []struct {
		Name    string `json:"name"`
		Type    string `json:"type"`
		NotNull bool   `json:"not_null"`
	} `json:"columns"`
	PrimaryKey []string   `json:"primary_key"`
	Unique     [][]string `json:"unique"`
	MatchOn    []string   `json:"match_on"`
}

// prepTable checks a new table as a schema change of the schema agent
// (SPEC 8.2, 2.2): the same create_table step, tried by the migration
// path; only the step comes from the arguments instead of a model.
func (s *MCPService) prepTable(ctx context.Context, env *tool.Env, m map[string]json.RawMessage) (prepared, error) {
	if err := noArgs("create_table", m, "name", "columns", "primary_key", "unique", "match_on"); err != nil {
		return prepared{}, err
	}
	raw, _ := json.Marshal(m)
	var a tableArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return prepared{}, fixf("wrong arguments: %v", err)
	}
	if strings.TrimSpace(a.Name) == "" || len(a.Columns) == 0 {
		return prepared{}, fixf("create_table needs name and at least one column")
	}
	if len(a.PrimaryKey) == 0 {
		return prepared{}, fixf("create_table needs primary_key: every table has one, as the change log knows rows by their key")
	}
	type col struct {
		Name    string `json:"name"`
		Type    string `json:"type"`
		NotNull bool   `json:"not_null,omitempty"`
	}
	cols := make([]col, len(a.Columns))
	for i, c := range a.Columns {
		cols[i] = col{Name: c.Name, Type: strings.ToUpper(c.Type), NotNull: c.NotNull}
	}
	st := map[string]any{"op": "create_table", "table": a.Name, "columns": cols, "primary_key": a.PrimaryKey}
	if len(a.Unique) > 0 {
		st["unique"] = a.Unique
	}
	if len(a.MatchOn) > 0 {
		st["match_on"] = a.MatchOn
	}
	step, _ := json.Marshal(st)
	mig := store.Migration{Steps: []json.RawMessage{step}}
	try, err := env.Project.DB.Migrate(ctx, env.Source, mig, store.MigrateOptions{Try: true})
	if err != nil {
		return prepared{}, tableProblem(err)
	}
	var sqls []string
	for _, r := range try.Steps {
		sqls = append(sqls, r.SQL...)
	}
	var b strings.Builder
	for _, c := range cols {
		fmt.Fprintf(&b, "- %s %s", c.Name, c.Type)
		if c.NotNull {
			b.WriteString(", required")
		}
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "Key: %s\n", strings.Join(a.PrimaryKey, ", "))
	for _, u := range a.Unique {
		fmt.Fprintf(&b, "Unique: %s\n", strings.Join(u, ", "))
	}
	if len(a.MatchOn) > 0 {
		fmt.Fprintf(&b, "Match columns: %s\n", strings.Join(a.MatchOn, ", "))
	}
	if len(sqls) > 0 {
		b.WriteString("\n" + strings.Join(sqls, ";\n") + ";")
	}
	return prepared{
		card: chat.Approval{Ask: fmt.Sprintf("Create the table %s in %s?", a.Name, env.Project.Name), Details: b.String()},
		run: func(ctx context.Context) (string, id.Change, error) {
			// The card approved this try: a migration that ran meanwhile
			// makes the step drop or rekey nothing more.
			rep, err := env.Project.DB.Migrate(ctx, env.Source, mig, store.MigrateOptions{Planned: &try})
			if err != nil {
				return "", "", tableProblem(err)
			}
			t, err := env.Project.DB.DescribeTable(context.WithoutCancel(ctx), a.Name)
			if err != nil {
				return fmt.Sprintf("Created the table %s (schema version %d).", a.Name, rep.SchemaVersion), rep.Change, nil
			}
			return fmt.Sprintf("Created the table %s (schema version %d):\n%s", t.Name, rep.SchemaVersion, tool.Describe(t)), rep.Change, nil
		},
	}, nil
}

// tableProblem is a failed create_table: its problems, which the model
// can fix, or a failure.
func tableProblem(err error) error {
	var me *store.MigrationError
	if errors.As(err, &me) {
		var b strings.Builder
		b.WriteString("Not created; fix these and call again:")
		for _, p := range me.Problems {
			b.WriteString("\n- " + strings.Replace(p.String(), "steps[0].", "", 1))
		}
		return &mcpFix{msg: b.String()}
	}
	if errors.Is(err, store.ErrReadOnly) {
		return &mcpFix{msg: "the project is open read-only after damage, so nothing can be changed"}
	}
	return err
}

// createProject makes a new project, after the user approves it when
// the permission for changes asks (SPEC 8.12). A card for it offers Once
// (Create) or Deny only. Other apps may use the new project as any other.
func (s *MCPService) createProject(ctx context.Context, client string, m map[string]json.RawMessage) mcpserver.ToolResult {
	if err := noArgs("create_project", m, "name"); err != nil {
		return writeFailed("create_project", err)
	}
	m = maps0(m)
	var name string
	if err := json.Unmarshal(m["name"], &name); err != nil || strings.TrimSpace(name) == "" {
		return mcpserver.TextResult("create_project needs name, the new project's name", true)
	}
	name = strings.TrimSpace(name)
	if len([]rune(name)) > 100 {
		return mcpserver.TextResult("a project's name has at most 100 characters", true)
	}
	key := "\x00create_project\x00" + client + "\x00" + strings.ToLower(name)
	if res, ok := s.waits.done(key); ok {
		return res
	}
	if res, taken := s.nameTaken(ctx, name); taken {
		return res
	}
	card := chat.Approval{
		ID: id.Approval(id.New()), Kind: KindMCPCreateProject, Target: "mcp:" + client,
		Ask:  fmt.Sprintf("Create the project %q?", name),
		Why:  askedBy(client),
		Risk: "It makes an empty project. " + clientLabel(client) + " may then use it as any other project, as your setting for changes from other apps allows.",
		Options: []chat.ApprovalOption{
			{Label: "Create", Grant: chat.GrantOnce},
			{Label: "Deny", Grant: chat.GrantDeny},
		},
	}
	run := func(ctx context.Context, ans mcpAnswer) mcpserver.ToolResult {
		if ans.grant == chat.GrantDeny {
			return mcpserver.TextResult(strings.Replace(denyText(ans.note), "Not written", "Not created", 1), true)
		}
		return s.makeProject(ctx, client, name, card, ans)
	}
	mode := s.askMode() // read once, as in write
	if mode == config.MCPAskNever {
		// Don't ask; a card of the same creation shown before still asks.
		res, ok, err := s.waits.takeOver(ctx, key, mcpAnswer{grant: chat.GrantOnce, mode: mode}, false, run)
		switch {
		case errors.Is(err, errStillWaiting):
			return mcpserver.TextResult(strings.Replace(waitText("creating the project"), "Not written yet", "Not created yet", 1), true)
		case err != nil:
			return writeFailed("create_project", err)
		case ok:
			return res
		}
	}
	// A denied creation has no project to keep its answer in; the app's
	// log keeps it.
	logDeny := func(ans mcpAnswer) {
		if ans.grant == chat.GrantDeny {
			s.log.Info("mcp: the user denied creating a project", "client", client)
		}
	}
	a := MCPApproval{ID: string(card.ID), ProjectName: name, Client: client, Tool: "create_project", Card: card, At: time.Now()}
	// The key has the name in lower case, so every call of it is the
	// same creation.
	res, err := s.waits.ask(ctx, mcpAsk{key: key, a: a, same: key, mode: mode, onAnswer: logDeny,
		joinOnly: mode == config.MCPAskNever, run: run}, approvalWait)
	switch {
	case errors.Is(err, errStillWaiting):
		return mcpserver.TextResult(strings.Replace(waitText("creating the project"), "Not written yet", "Not created yet", 1), true)
	case errors.Is(err, errNoCard):
		return run(ctx, mcpAnswer{grant: chat.GrantOnce, mode: mode})
	case err != nil:
		return writeFailed("create_project", err)
	}
	return res
}

// nameTaken returns create_project's error when a project has the name
// already. A project other apps may use is named, with its ID; one kept
// from them (mcp_off) isn't: the text then says nothing of it (SPEC 8.12).
func (s *MCPService) nameTaken(ctx context.Context, name string) (mcpserver.ToolResult, bool) {
	ps, err := s.projects.List(ctx)
	if err != nil {
		return failed("create_project", err), true
	}
	hidden := false
	for _, p := range ps {
		if !strings.EqualFold(strings.TrimSpace(p.Name), name) {
			continue
		}
		if !s.projectOn(p.ID) {
			hidden = true
			continue
		}
		return mcpserver.TextResult(fmt.Sprintf("Not created: there is a project named %q already (ID %s); use it, or ask the user for another name", p.Name, p.ID), true), true
	}
	if hidden {
		return mcpserver.TextResult(nameUnusableText, true), true
	}
	return mcpserver.ToolResult{}, false
}

// nameUnusableText refuses create_project for a name only projects kept
// from other apps have, without naming them.
const nameUnusableText = "Not created: that name can't be used; ask the user for another name."

// makeProject creates the project, approved or allowed by the
// permission, and records the answer in it when a card asked.
func (s *MCPService) makeProject(ctx context.Context, client, name string, card chat.Approval, ans mcpAnswer) mcpserver.ToolResult {
	// The permission may have gone while the card waited.
	if !s.writesOn() {
		return mcpserver.TextResult(strings.Replace(changesOffText, "change this project", "make changes", 1), true)
	}
	// A project of that name may have come while the card waited.
	if res, taken := s.nameTaken(ctx, name); taken {
		return res
	}
	pid, err := s.projects.Create(ctx, name)
	if err != nil {
		return failed("create_project", err)
	}
	if ans.byUser {
		s.recordAnswer(pid, store.Approval{ID: card.ID, Kind: KindMCPCreateProject, Target: card.Target, Answer: ans.grant, Note: ans.note, Source: id.SourceUser}, ans.mode)
	}
	if s.emit != nil {
		s.emit(EventProjects, pid)
	}
	return mcpserver.TextResult(fmt.Sprintf("Created the project %q, ID %s. It is empty: create_table makes its tables.", name, pid), false)
}

func maps0(m map[string]json.RawMessage) map[string]json.RawMessage {
	if m == nil {
		return map[string]json.RawMessage{}
	}
	return m
}

// ---- for the UI: never offered over MCP ----

// Waiting are the writes from other apps that wait for the user's answer,
// the oldest first. EventMCPWaiting sends the list when it changes.
func (s *MCPService) Waiting(ctx context.Context) (_ []MCPApproval, err error) {
	defer s.guard("mcp.waiting", &err)
	return s.waits.list(), nil
}

// Answer answers a waiting write from the approval card: Once, Always for
// that group of writes from apps that give the client's name in this
// project, or Deny with an optional note, which goes back to the other
// app. It is the only way to answer: no MCP tool can. The answer is
// recorded at once; the write runs in the call that waits for it, or in
// the same call made again.
//
// version is the card's Version as the user saw it: an answer to options
// that changed since is refused with "choose again". 0, for tests, checks
// only the project as it is now.
func (s *MCPService) Answer(ctx context.Context, wid string, version int, g chat.Grant, note string) (err error) {
	defer s.guard("mcp.answer", &err)
	// The permission and the Always as they are now, not as the card was
	// last drawn: a change may not have reached the waits yet.
	live := &cardLive{mode: s.askMode()}
	if g, ok := s.waits.target(wid); ok {
		p, err := s.projects.OpenQuietly(ctx, g.project)
		if err != nil {
			return err
		}
		live.had, err = p.DB.Approved(ctx, g.kind, g.target)
		p.Release()
		if err != nil {
			return err
		}
	}
	return s.waits.answer(wid, version, g, strings.TrimSpace(note), live)
}

// MCPChange is a change another app made over MCP, for the project's
// list of changes from other apps (SPEC 8.12).
type MCPChange struct {
	store.ChangeEntry
	Client string `json:"client"`
	Undone bool   `json:"undone"`
}

// Changes lists the project's changes from other apps, the newest first.
func (s *MCPService) Changes(ctx context.Context, p id.Project) (_ []MCPChange, err error) {
	defer s.guard("mcp.changes", &err)
	var out []MCPChange
	err = open(ctx, s.projects, p, func(proj *project.Project) error {
		es, err := proj.DB.ChangesFrom(ctx, "mcp", 0)
		if err != nil {
			return err
		}
		out = make([]MCPChange, len(es))
		for i, e := range es {
			_, client, _ := strings.Cut(string(e.Source), ":")
			out[i] = MCPChange{ChangeEntry: e, Client: client, Undone: e.Undone()}
		}
		return nil
	})
	return out, err
}

// Undo undoes a change from another app, or with redo puts it back, by
// its change ID, with the usual conflict rules (SPEC 2.6). Only a change
// whose source is mcp: can be undone this way.
func (s *MCPService) Undo(ctx context.Context, p id.Project, change id.Change, redo bool) (res store.UndoResult, err error) {
	defer s.guard("mcp.undo", &err)
	err = open(ctx, s.projects, p, func(proj *project.Project) error {
		es, err := proj.DB.ChangesFrom(ctx, "mcp", 0)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(es, func(e store.ChangeEntry) bool { return e.ID == change })
		if i < 0 {
			return &UIError{Kind: KindNotFound, Message: "There is no such change from another app.", Details: string(change), Cause: store.ErrNotFound}
		}
		if es[i].Op == "migrate" {
			// Undo never reverts a migration (SPEC 2.6).
			return &UIError{Kind: KindInvalid, Message: "Jenab doesn't undo a new table. To remove it, ask the agent in a chat to drop it.", Details: string(change)}
		}
		res, err = proj.DB.UndoChange(ctx, change, store.UndoOptions{Redo: redo})
		switch {
		case errors.Is(err, store.ErrUndoConflict):
			msg := "This was changed again since, so it can't be undone: " + conflictText(res.Conflicts, res.MoreConflicts)
			if redo {
				msg = "This was changed again since, so it can't be put back: " + conflictText(res.Conflicts, res.MoreConflicts)
			}
			return &UIError{Kind: KindBusy, Message: msg, Details: err.Error(), Cause: store.ErrUndoConflict}
		case errors.Is(err, store.ErrNothingToUndo):
			return &UIError{Kind: KindBusy, Message: "This is undone already, or past the undo window.", Details: err.Error(), Cause: store.ErrNothingToUndo}
		}
		return err
	})
	return res, err
}

// conflictText names an undo's conflicts in a few words. more counts
// those the store didn't list (UndoResult.MoreConflicts).
func conflictText(cs []store.UndoConflict, more int) string {
	if len(cs) == 0 {
		return "a later change touched it."
	}
	var parts []string
	for i, c := range cs {
		if i == 3 {
			break
		}
		d := c.Detail
		if d == "" {
			d = string(c.Reason)
		}
		parts = append(parts, c.Item.Table+": "+d)
	}
	if n := len(cs) - len(parts) + more; n > 0 {
		parts = append(parts, fmt.Sprintf("and %d more", n))
	}
	return strings.Join(parts, "; ") + "."
}
