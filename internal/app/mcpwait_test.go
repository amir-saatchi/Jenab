package app

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/config"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/mcpserver"
)

func insertRow(day string) string {
	return `{"table":"prices","rows":[{"day":"` + day + `","coin":"BTC","price":1}]}`
}

// cards waits until n cards wait in the app, and returns them.
func cards(t *testing.T, e *env, n int) []MCPApproval {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		ws, err := e.svc.MCP.Waiting(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if len(ws) == n {
			return ws
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d cards, want %d: %+v", len(ws), n, ws)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// setAskQuietly sets Ask before changes without telling the waits, as a
// change that hasn't reached them yet: only the live read in Answer sees
// it.
func setAskQuietly(t *testing.T, e *env, ask string) {
	t.Helper()
	if _, _, _, err := e.settings.write(func(c *config.Settings) error { c.MCPAsk = ask; return nil }, nil); err != nil {
		t.Fatal(err)
	}
}

func grants(c chat.Approval) []chat.Grant {
	var out []chat.Grant
	for _, o := range c.Options {
		out = append(out, o.Grant)
	}
	return out
}

// A Once on another waiting card of the group, given after an Always,
// keeps the Always: the write runs and no decision is recorded. The card
// says what Deny would do, and follows the permission when it is drawn.
func TestMCPWriteLaterOnceKeepsAlways(t *testing.T) {
	e, pid := mcpEnv(t)
	askBefore(t, e, config.MCPAskAlways)
	a := callAsync(e, "claude-code", "insert", insertRow("2026-11-21"))
	nextCard(t, e)
	b := callAsync(e, "claude-code", "insert", insertRow("2026-11-22"))
	ws := cards(t, e, 2)
	if err := e.svc.MCP.Answer(context.Background(), ws[0].ID, 0, chat.GrantAlways, ""); err != nil {
		t.Fatal(err)
	}
	if r := result(t, a); r.IsError {
		t.Fatal(r.Text())
	}
	cb := cards(t, e, 1)[0]
	if cb.ID != ws[1].ID || cb.Card.Options[2].Label != "Deny (ends the earlier Always)" || !strings.Contains(cb.Card.Why, "Once keeps it, Deny ends it") {
		t.Errorf("the other card after the Always: %+v", cb.Card)
	}
	if err := e.svc.MCP.Answer(context.Background(), cb.ID, 0, chat.GrantOnce, ""); err != nil {
		t.Fatal(err)
	}
	if r := result(t, b); r.IsError {
		t.Fatal(r.Text())
	}
	// The click is kept for the record, under a kind that leaves the
	// Always as the newest decision.
	if as := approvalsOf(t, e, pid); len(as) != 2 || as[0].Kind != KindMCPRows+kindOnceKept || as[0].Answer != chat.GrantOnce ||
		string(as[0].ID) != cb.ID || as[1].Answer != chat.GrantAlways {
		t.Errorf("approvals: %+v", as)
	}
	if r := mcpCall(e, "claude-code", "insert", insertRow("2026-11-23")); r.IsError || !strings.Contains(r.Text(), "Inserted 1 row") {
		t.Errorf("the Always is gone: %s", r.Text())
	}
	// The permission changes to Ask every time after the card showed, by
	// a way the waits don't hear of: the answer reads it live, refuses the
	// card the user saw, and the list then draws it with no Always.
	c := callAsync(e, "other-app", "insert", insertRow("2026-11-24"))
	cc := nextCard(t, e)
	if !slices.Contains(grants(cc.Card), chat.GrantAlways) {
		t.Fatalf("Ask, allow Always card: %+v", cc.Card.Options)
	}
	setAskQuietly(t, e, config.MCPAskEvery)
	err := e.svc.MCP.Answer(context.Background(), cc.ID, 0, chat.GrantOnce, "")
	if ue, ok := errors.AsType[*UIError](err); !ok || ue.Kind != KindInvalid || !strings.Contains(ue.Message, "choose again") {
		t.Fatalf("an answer to the card as it was: %v", err)
	}
	cc = nextCard(t, e)
	if slices.Contains(grants(cc.Card), chat.GrantAlways) {
		t.Errorf("Ask every time card offers Always: %+v", cc.Card.Options)
	}
	if err := e.svc.MCP.Answer(context.Background(), cc.ID, 0, chat.GrantAlways, ""); err == nil {
		t.Error("an Always was taken at Ask every time")
	}
	if err := e.svc.MCP.Answer(context.Background(), cc.ID, 0, chat.GrantOnce, ""); err != nil {
		t.Fatal(err)
	}
	if r := result(t, c); r.IsError {
		t.Fatal(r.Text())
	}
	// At Ask every time a write from claude-code asks, though its Always
	// is in force; the Once leaves the Always, which counts again at Ask,
	// allow Always.
	askBefore(t, e, config.MCPAskEvery)
	d := callAsync(e, "claude-code", "insert", insertRow("2026-11-25"))
	cd := nextCard(t, e)
	if g := grants(cd.Card); !slices.Equal(g, []chat.Grant{chat.GrantOnce, chat.GrantDeny}) || cd.Card.Options[0].Label != "Once" {
		t.Errorf("Ask every time card: %+v", cd.Card.Options)
	}
	if err := e.svc.MCP.Answer(context.Background(), cd.ID, 0, chat.GrantOnce, ""); err != nil {
		t.Fatal(err)
	}
	result(t, d)
	if !approved(t, e, pid, KindMCPRows, "mcp:claude-code") {
		t.Error("the Once at Ask every time ended the Always")
	}
	askBefore(t, e, config.MCPAskAlways)
	if r := mcpCall(e, "claude-code", "insert", insertRow("2026-11-26")); r.IsError || !strings.Contains(r.Text(), "Inserted 1 row") {
		t.Errorf("the Always at Ask, allow Always again: %s", r.Text())
	}
}

func approved(t *testing.T, e *env, pid id.Project, kind, target string) bool {
	t.Helper()
	p, err := e.pm.OpenQuietly(context.Background(), pid)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Release()
	ok, err := p.DB.Approved(context.Background(), kind, target)
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

// An answer that a call picks up later counts only as it was given: a
// write that ran under an Always leaves nothing behind, and an answer
// given before the permission changed, or an Always that a newer decision
// replaced, asks again.
func TestMCPWriteStaleAnswerAsksAgain(t *testing.T) {
	e, _ := mcpEnv(t)
	askBefore(t, e, config.MCPAskAlways)
	defer func(d time.Duration) { approvalWait = d }(approvalWait)
	approvalWait = 200 * time.Millisecond
	rows := func() string { return countRows(t, e, "SELECT count(*) AS n FROM prices") }
	client := "claude-code"
	detached := func(args string) MCPApproval {
		t.Helper()
		if r := mcpCall(e, client, "insert", args); !strings.Contains(r.Text(), "Not written yet") {
			t.Fatalf("result: %s", r.Text())
		}
		return nextCard(t, e)
	}
	// asksAgain: the call shows a new card, which is denied.
	asksAgain := func(args, old string) {
		t.Helper()
		res := callAsync(e, client, "insert", args)
		c := nextCard(t, e)
		if c.ID == old {
			t.Fatalf("the old card: %+v", c)
		}
		if err := e.svc.MCP.Answer(context.Background(), c.ID, 0, chat.GrantDeny, ""); err != nil {
			t.Fatal(err)
		}
		if r := result(t, res); !strings.Contains(r.Text(), "denied") {
			t.Fatalf("result: %s", r.Text())
		}
	}

	// Always on a detached card; the call again runs under the Always.
	x := insertRow("2026-11-21")
	cx := detached(x)
	if err := e.svc.MCP.Answer(context.Background(), cx.ID, 0, chat.GrantAlways, ""); err != nil {
		t.Fatal(err)
	}
	if r := mcpCall(e, "claude-code", "insert", x); r.IsError {
		t.Fatal(r.Text())
	}
	e.svc.MCP.waits.mu.Lock()
	left := len(e.svc.MCP.waits.byKey)
	e.svc.MCP.waits.mu.Unlock()
	if left != 0 {
		t.Errorf("%d entries stay after the write ran under the Always", left)
	}
	// At Ask every time the same call asks again: nothing runs without a
	// card.
	askBefore(t, e, config.MCPAskEvery)
	before := rows()
	asksAgain(x, cx.ID)
	if got := rows(); got != before {
		t.Errorf("rows %s, then %s", before, got)
	}

	// Once at Ask every time; the permission changes before the call
	// again. The Always of claude-code stays in force, as no answer at
	// Ask every time ended it, so another client asks.
	client = "other-app"
	y := insertRow("2026-11-22")
	cy := detached(y)
	if err := e.svc.MCP.Answer(context.Background(), cy.ID, 0, chat.GrantOnce, ""); err != nil {
		t.Fatal(err)
	}
	askBefore(t, e, config.MCPAskAlways)
	asksAgain(y, cy.ID)

	// Always on a detached card, then a Deny on another card of the group,
	// open since before, ends that Always before the call again.
	z := insertRow("2026-11-23")
	cz := detached(z)
	w := callAsync(e, client, "insert", insertRow("2026-11-24"))
	cw := cards(t, e, 2)[1]
	if err := e.svc.MCP.Answer(context.Background(), cz.ID, 0, chat.GrantAlways, ""); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.MCP.Answer(context.Background(), cw.ID, 0, chat.GrantDeny, ""); err != nil {
		t.Fatal(err)
	}
	result(t, w)
	asksAgain(z, cz.ID)
	if got := rows(); got != before {
		t.Errorf("rows %s, then %s", before, got)
	}
}

// A newer call of the same key whose card differs replaces the old card;
// the calls that waited for the old one end with errAskedAgain, at once,
// and nothing of the old card stays.
func TestMCPWaitsAskedAgain(t *testing.T) {
	w := &mcpWaits{}
	ctx := context.Background()
	ran := 0
	run := func(context.Context, mcpAnswer) mcpserver.ToolResult {
		ran++
		return mcpserver.TextResult("written", false)
	}
	opts := []chat.ApprovalOption{{Label: "Once", Grant: chat.GrantOnce}}
	a1 := MCPApproval{ID: "w1", Client: "c", Card: chat.Approval{Ask: "x?", Options: opts}}
	a2 := MCPApproval{ID: "w2", Client: "c", Card: chat.Approval{Ask: "x, changed?", Options: opts}}
	type out struct {
		res mcpserver.ToolResult
		err error
	}
	first, second := make(chan out, 2), make(chan out, 1)
	for range 2 { // two calls wait for the first card
		go func() {
			r, err := w.ask(ctx, mcpAsk{key: "k", a: a1, same: "1", run: run}, time.Minute)
			first <- out{r, err}
		}()
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		w.mu.Lock()
		n := 0
		if x := w.byKey["k"]; x != nil {
			n = x.callers
		}
		w.mu.Unlock()
		if n == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the calls didn't wait")
		}
		time.Sleep(time.Millisecond)
	}
	w.mu.Lock()
	old := w.byKey["k"]
	w.mu.Unlock()
	go func() {
		r, err := w.ask(ctx, mcpAsk{key: "k", a: a2, same: "2", run: run}, time.Minute)
		second <- out{r, err}
	}()
	for range 2 {
		select {
		case o := <-first:
			if !errors.Is(o.err, errAskedAgain) {
				t.Errorf("an old call: %+v", o)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("an old call still waits")
		}
	}
	if ws := w.list(); len(ws) != 1 || ws[0].ID != "w2" {
		t.Fatalf("cards: %+v", ws)
	}
	w.mu.Lock()
	if old.callers != 0 || !old.gone || old.expiry != nil {
		t.Errorf("the old card: callers %d, gone %v, timer %v", old.callers, old.gone, old.expiry != nil)
	}
	w.mu.Unlock()
	if err := w.answer("w1", 0, chat.GrantOnce, "", nil); err == nil {
		t.Error("the old card took an answer")
	}
	if err := w.answer("w2", 0, chat.GrantOnce, "", nil); err != nil {
		t.Fatal(err)
	}
	if o := <-second; o.err != nil || o.res.Text() != "written" || ran != 1 {
		t.Errorf("the new call: %+v, %d runs", o, ran)
	}
}

// The text a call gets when a newer call replaced its card.
func TestMCPWriteAskedAgainText(t *testing.T) {
	if !strings.Contains(askedAgainText, "Not written") || !strings.Contains(askedAgainText, "same arguments") {
		t.Error(askedAgainText)
	}
}

// A card can't run out while its answer is being recorded: the answer
// counts for the same call again.
func TestMCPWaitsAnswerBeatsExpiry(t *testing.T) {
	defer func(h time.Duration) { holdWait = h }(holdWait)
	holdWait = 30 * time.Millisecond
	w := &mcpWaits{}
	ctx := context.Background()
	run := func(_ context.Context, ans mcpAnswer) mcpserver.ToolResult {
		return mcpserver.TextResult("ran "+string(ans.grant), false)
	}
	a := MCPApproval{ID: "w1", Client: "c", Card: chat.Approval{Ask: "x?", Options: []chat.ApprovalOption{{Label: "Once", Grant: chat.GrantOnce}}}}
	slow := func(mcpAnswer) { time.Sleep(150 * time.Millisecond) } // past holdWait
	if _, err := w.ask(ctx, mcpAsk{key: "k", a: a, same: "1", onAnswer: slow, run: run}, time.Millisecond); !errors.Is(err, errStillWaiting) {
		t.Fatal(err)
	}
	holdWait = time.Minute // for the hold after the answer
	if err := w.answer("w1", 0, chat.GrantOnce, "", nil); err != nil {
		t.Fatal(err)
	}
	r, err := w.ask(ctx, mcpAsk{key: "k", a: a, same: "1", run: run}, 50*time.Millisecond)
	if err != nil || r.Text() != "ran once" {
		t.Errorf("the call again: %+v %v", r, err)
	}
}

// The call's key compares the arguments as JSON values.
func TestMCPCallKeyCanonical(t *testing.T) {
	key := func(s string) string {
		var m map[string]json.RawMessage
		if err := json.Unmarshal([]byte(s), &m); err != nil {
			t.Fatal(err)
		}
		return callKey("p", "c", "insert", m)
	}
	base := key(`{"table":"prices","rows":[{"day":"d","price":1000,"n":{"a":1,"b":[2.50]}}]}`)
	for _, same := range []string{
		`{"rows":[{"n":{"b":[2.5],"a":1.0},"price":1e3,"day":"d"}],"table":"prices"}`,
		`{ "table" : "prices", "rows" : [ { "day" : "d", "price" : 1000.000, "n" : { "a" : 1, "b" : [ 25e-1 ] } } ] }`,
	} {
		if k := key(same); k != base {
			t.Errorf("%s:\n%q\n%q", same, k, base)
		}
	}
	for _, other := range []string{
		`{"table":"prices","rows":[{"day":"d","price":1001,"n":{"a":1,"b":[2.5]}}]}`,
		`{"table":"prices","rows":[{"day":"d","price":"1000","n":{"a":1,"b":[2.5]}}]}`,
		`{"table":"prices","rows":[{"price":1000,"day":"d","n":{"a":1,"b":[2.5]}}],"x":null}`,
	} {
		if key(other) == base {
			t.Errorf("same key: %s", other)
		}
	}
	if key(`{"n":-0}`) != key(`{"n":0}`) || key(`{"n":-0.0}`) != key(`{"n":0}`) || key(`{"n":-1}`) == key(`{"n":1}`) {
		t.Error("-0 and 0 differ, or -1 is 1")
	}
	if key(`{"n":1e20}`) != key(`{"n":100000000000000000000}`) || key(`{"n":1.0E+20}`) != key(`{"n":1e20}`) ||
		key(`{"n":1e20}`) == key(`{"n":100000000000000000001}`) {
		t.Error("an integer spelled two ways has two keys, or two integers one")
	}
	if canonNumber("1e400") != "1e400" || canonNumber("1e20") != "100000000000000000000" {
		t.Errorf("%s %s", canonNumber("1e400"), canonNumber("1e20"))
	}
	if canonNumber("12345678901234567890123") != "12345678901234567890123" {
		t.Error("a big integer changed")
	}
}

// A retry that spells its arguments another way joins its card.
func TestMCPWriteRetrySpelledAnotherWay(t *testing.T) {
	e, _ := mcpEnv(t)
	askBefore(t, e, config.MCPAskAlways)
	defer func(d time.Duration) { approvalWait = d }(approvalWait)
	approvalWait = 200 * time.Millisecond
	if r := mcpCall(e, "claude-code", "insert", `{"table":"prices","rows":[{"day":"2026-11-21","coin":"BTC","price":1}]}`); !strings.Contains(r.Text(), "Not written yet") {
		t.Fatal(r.Text())
	}
	c := nextCard(t, e)
	if err := e.svc.MCP.Answer(context.Background(), c.ID, 0, chat.GrantOnce, ""); err != nil {
		t.Fatal(err)
	}
	r := mcpCall(e, "claude-code", "insert", `{"rows":[{"price":1.0,"coin":"BTC","day":"2026-11-21"}],"table":"prices"}`)
	if r.IsError || !strings.Contains(r.Text(), "Inserted 1 row") {
		t.Fatalf("the retry: %s", r.Text())
	}
	if ws, _ := e.svc.MCP.Waiting(context.Background()); len(ws) != 0 {
		t.Errorf("cards: %+v", ws)
	}
}

// A held Always counts while its own row is the newest decision on its
// group, compared by row, not by time.
func TestMCPWaitStaleByRow(t *testing.T) {
	x := &mcpWait{a: MCPApproval{Card: chat.Approval{ID: "a1"}}, same: "s", answered: make(chan struct{}),
		ans: mcpAnswer{grant: chat.GrantAlways}, ansMode: config.MCPAskAlways}
	close(x.answered)
	for _, c := range []struct {
		latest id.Approval
		mode   string
		stale  bool
	}{
		{"a1", config.MCPAskAlways, false},
		{"b2", config.MCPAskAlways, true}, // a newer decision, even in the same millisecond
		{"", config.MCPAskAlways, true},   // not recorded
		{"a1", config.MCPAskEvery, true},
		{"a1", config.MCPAskNever, true},
	} {
		if got := x.stale(mcpAsk{same: "s", mode: c.mode, latestID: c.latest}); got != c.stale {
			t.Errorf("%+v: stale %v", c, got)
		}
	}
	x.ans.grant = chat.GrantOnce
	if x.stale(mcpAsk{same: "s", mode: config.MCPAskAlways, latestID: "b2"}) {
		t.Error("a Once went stale with a decision on another card")
	}
}

// Two calls of the same write: one waits on its card when an Always for
// its group comes; the other then runs under the Always and takes the
// card over. The write runs once, both calls get its result, and the
// card goes.
func TestMCPWriteAlwaysTakesOverACard(t *testing.T) {
	e, _ := mcpEnv(t)
	askBefore(t, e, config.MCPAskAlways)
	x := insertRow("2026-11-21")
	a := callAsync(e, "claude-code", "insert", x)
	ca := nextCard(t, e)
	b := callAsync(e, "claude-code", "insert", insertRow("2026-11-22"))
	cb := cards(t, e, 2)[1]
	if err := e.svc.MCP.Answer(context.Background(), cb.ID, 0, chat.GrantAlways, ""); err != nil {
		t.Fatal(err)
	}
	result(t, b)
	r := mcpCall(e, "claude-code", "insert", x)
	if r.IsError || !strings.Contains(r.Text(), "Inserted 1 row") {
		t.Fatalf("the call under the Always: %s", r.Text())
	}
	if ra := result(t, a); ra.Text() != r.Text() {
		t.Errorf("the waiting call: %s", ra.Text())
	}
	if ws, _ := e.svc.MCP.Waiting(context.Background()); len(ws) != 0 {
		t.Errorf("cards: %+v", ws)
	}
	if err := e.svc.MCP.Answer(context.Background(), ca.ID, 0, chat.GrantOnce, ""); err == nil {
		t.Error("the card taken over took an answer")
	}
	if got := countRows(t, e, "SELECT count(*) AS n FROM prices"); !strings.Contains(got, "6") {
		t.Errorf("rows: %s", got)
	}
	e.svc.MCP.waits.mu.Lock()
	left := len(e.svc.MCP.waits.byKey)
	e.svc.MCP.waits.mu.Unlock()
	if left != 0 {
		t.Errorf("%d entries stay", left)
	}
}

// takeOverRun is a write for the takeOver tests: a Deny returns the
// denial; anything else writes, counted, once release is closed.
type takeOverRun struct {
	mu      sync.Mutex
	writes  int
	started chan struct{}
	release chan struct{}
}

func newTakeOverRun() *takeOverRun {
	return &takeOverRun{started: make(chan struct{}, 8), release: make(chan struct{})}
}

func (r *takeOverRun) run(_ context.Context, ans mcpAnswer) mcpserver.ToolResult {
	if ans.grant == chat.GrantDeny {
		return mcpserver.TextResult("denied", true)
	}
	r.started <- struct{}{}
	<-r.release
	r.mu.Lock()
	defer r.mu.Unlock()
	r.writes++
	return mcpserver.TextResult("written "+string(ans.grant), false)
}

func (r *takeOverRun) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.writes
}

var onceCard = MCPApproval{ID: "w1", Client: "c", Card: chat.Approval{Ask: "x?",
	Options: []chat.ApprovalOption{{Label: "Once", Grant: chat.GrantOnce}, {Label: "Always", Grant: chat.GrantAlways}, {Label: "Deny", Grant: chat.GrantDeny}}}}

// callersOf waits until the call key has n calls waiting.
func callersOf(t *testing.T, w *mcpWaits, key string, n int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		w.mu.Lock()
		got := -1
		if x := w.byKey[key]; x != nil {
			got = x.callers
		}
		w.mu.Unlock()
		if got == n {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d calls, want %d", got, n)
		}
		time.Sleep(time.Millisecond)
	}
}

// An Always answered on a card whose call runs it now: an identical call
// under that Always joins the run, so the write runs once and both calls
// get its result.
func TestMCPWaitsTakeOverJoinsARun(t *testing.T) {
	w := &mcpWaits{}
	ctx := context.Background()
	r := newTakeOverRun()
	first := make(chan mcpserver.ToolResult, 1)
	go func() {
		res, _ := w.ask(ctx, mcpAsk{key: "k", a: onceCard, same: "1", run: r.run}, time.Minute)
		first <- res
	}()
	callersOf(t, w, "k", 1)
	if err := w.answer("w1", 0, chat.GrantAlways, "", nil); err != nil {
		t.Fatal(err)
	}
	<-r.started // the first call runs it, slowly
	second := make(chan mcpserver.ToolResult, 1)
	go func() {
		res, ok, err := w.takeOver(ctx, "k", alwaysAnswer, true, r.run)
		if !ok || err != nil {
			t.Errorf("takeOver: %v %v", ok, err)
		}
		second <- res
	}()
	callersOf(t, w, "k", 2)
	close(r.release)
	a, b := <-first, <-second
	if a.Text() != "written always" || b.Text() != a.Text() || r.count() != 1 {
		t.Errorf("results %q %q, %d writes", a.Text(), b.Text(), r.count())
	}
	select {
	case <-r.started:
		t.Error("the write started twice")
	default:
	}
}

// A card being answered isn't taken over: the call asks, joins it, and
// gets the answer, so a Deny given at that moment wins.
func TestMCPWaitsTakeOverWaitsForAnAnswer(t *testing.T) {
	w := &mcpWaits{}
	ctx := context.Background()
	r := newTakeOverRun()
	close(r.release)
	recording, recorded := make(chan struct{}), make(chan struct{})
	slow := func(mcpAnswer) { close(recording); <-recorded }
	if _, err := w.ask(ctx, mcpAsk{key: "k", a: onceCard, same: "1", onAnswer: slow, run: r.run}, time.Millisecond); !errors.Is(err, errStillWaiting) {
		t.Fatal(err)
	}
	answered := make(chan error, 1)
	go func() { answered <- w.answer("w1", 0, chat.GrantDeny, "", nil) }()
	<-recording
	if _, ok, err := w.takeOver(ctx, "k", alwaysAnswer, true, r.run); ok || err != nil {
		t.Fatalf("took over a card being answered: %v %v", ok, err)
	}
	res := make(chan mcpserver.ToolResult, 1)
	go func() {
		got, _ := w.ask(ctx, mcpAsk{key: "k", a: onceCard, same: "1", run: r.run}, time.Minute)
		res <- got
	}()
	callersOf(t, w, "k", 1)
	close(recorded)
	if err := <-answered; err != nil {
		t.Fatal(err)
	}
	if got := <-res; got.Text() != "denied" || r.count() != 0 {
		t.Errorf("result %q, %d writes", got.Text(), r.count())
	}
}

// A Deny held for the call is its answer under an Always too, as when its
// record failed and the Always stayed the newest decision: nothing is
// written.
func TestMCPWaitsTakeOverKeepsAHeldDeny(t *testing.T) {
	w := &mcpWaits{}
	ctx := context.Background()
	r := newTakeOverRun()
	close(r.release)
	failed := func(mcpAnswer) {} // the record failed: nothing is stored
	if _, err := w.ask(ctx, mcpAsk{key: "k", a: onceCard, same: "1", onAnswer: failed, run: r.run}, time.Millisecond); !errors.Is(err, errStillWaiting) {
		t.Fatal(err)
	}
	if err := w.answer("w1", 0, chat.GrantDeny, "no", nil); err != nil {
		t.Fatal(err)
	}
	res, ok, err := w.takeOver(ctx, "k", alwaysAnswer, true, r.run)
	if !ok || err != nil || res.Text() != "denied" || r.count() != 0 {
		t.Errorf("%q %v %v, %d writes", res.Text(), ok, err, r.count())
	}
	if _, ok := w.done("k"); ok || len(w.byKey) != 0 {
		t.Error("the denial stays")
	}
}

// Each change to a card's options counts a version; an answer to a
// version the user saw before the change is refused, even when the waits
// heard of the change before the click.
func TestMCPWaitsAnswerChecksTheVersion(t *testing.T) {
	w := &mcpWaits{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := MCPApproval{ID: "w1", Project: "p1", Client: "c", Card: chat.Approval{Ask: "x?", Kind: KindMCPRows, Target: "mcp:c"}}
	go w.ask(ctx, mcpAsk{key: "k", a: a, same: "1", mode: config.MCPAskAlways, run: newTakeOverRun().run}, time.Minute)
	callersOf(t, w, "k", 1)
	v1 := w.list()[0].Version
	w.setMode(config.MCPAskEvery) // the UI hasn't drawn it yet
	v2 := w.list()[0].Version
	if v1 < 1 || v2 != v1+1 {
		t.Fatalf("versions %d, %d", v1, v2)
	}
	if w.list()[0].Version != v2 {
		t.Error("a list with no change counted a version")
	}
	if err := w.answer("w1", v1, chat.GrantDeny, "", nil); err != errOptionsChanged {
		t.Errorf("an answer to version %d: %v", v1, err)
	}
	if err := w.answer("w1", v2, chat.GrantDeny, "", nil); err != nil {
		t.Errorf("an answer to version %d: %v", v2, err)
	}
}

// A write that panics ends its card too: the call that ran it panics on
// up to Call's recover, a call that joined it gets a failure instead of
// waiting, and the next identical call starts afresh.
func TestMCPWaitsPanicInAWrite(t *testing.T) {
	w := &mcpWaits{}
	ctx := context.Background()
	started, release := make(chan struct{}), make(chan struct{})
	boom := func(context.Context, mcpAnswer) mcpserver.ToolResult {
		close(started)
		<-release
		panic("boom")
	}
	a := onceCard
	a.Tool = "insert"
	panicked := make(chan any, 1)
	go func() {
		defer func() { panicked <- recover() }()
		w.ask(ctx, mcpAsk{key: "k", a: a, same: "1", run: boom}, time.Minute)
	}()
	callersOf(t, w, "k", 1)
	if err := w.answer("w1", 0, chat.GrantOnce, "", nil); err != nil {
		t.Fatal(err)
	}
	<-started
	joined := make(chan mcpserver.ToolResult, 1)
	go func() {
		res, ok, err := w.takeOver(ctx, "k", alwaysAnswer, true, newTakeOverRun().run)
		if !ok || err != nil {
			t.Errorf("takeOver: %v %v", ok, err)
		}
		joined <- res
	}()
	callersOf(t, w, "k", 2)
	close(release)
	if p := <-panicked; p != "boom" {
		t.Errorf("the running call: %v", p)
	}
	select {
	case res := <-joined:
		if !res.IsError || !strings.Contains(res.Text(), "insert failed inside Jenab") {
			t.Errorf("the joined call: %q", res.Text())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the joined call hangs")
	}
	w.mu.Lock()
	left := len(w.byKey)
	w.mu.Unlock()
	if left != 0 {
		t.Fatalf("%d entries stay", left)
	}
	// The next identical call asks afresh, and its answer runs.
	r := newTakeOverRun()
	close(r.release)
	next := make(chan mcpserver.ToolResult, 1)
	go func() {
		res, _ := w.ask(ctx, mcpAsk{key: "k", a: a, same: "1", run: r.run}, time.Minute)
		next <- res
	}()
	callersOf(t, w, "k", 1)
	if err := w.answer("w1", 0, chat.GrantOnce, "", nil); err != nil {
		t.Fatal(err)
	}
	if res := <-next; res.Text() != "written once" {
		t.Errorf("the next call: %q", res.Text())
	}
}

// A call that joins a run under an Always waits approvalWait at most, as
// a call that waits for a card does.
func TestMCPWaitsTakeOverJoinWaitsAtMost(t *testing.T) {
	defer func(d time.Duration) { approvalWait = d }(approvalWait)
	approvalWait = 50 * time.Millisecond
	w := &mcpWaits{}
	ctx := context.Background()
	r := newTakeOverRun()
	first := make(chan mcpserver.ToolResult, 1)
	go func() {
		res, _ := w.ask(ctx, mcpAsk{key: "k", a: onceCard, same: "1", run: r.run}, time.Minute)
		first <- res
	}()
	callersOf(t, w, "k", 1)
	if err := w.answer("w1", 0, chat.GrantAlways, "", nil); err != nil {
		t.Fatal(err)
	}
	<-r.started
	if _, ok, err := w.takeOver(ctx, "k", alwaysAnswer, true, r.run); !ok || !errors.Is(err, errStillWaiting) {
		t.Errorf("the joined call: %v %v", ok, err)
	}
	callersOf(t, w, "k", 1)
	close(r.release)
	if res := <-first; res.Text() != "written always" || r.count() != 1 {
		t.Errorf("the first call: %q, %d writes", res.Text(), r.count())
	}
}

// An answer whose record panics still ends answering with answered
// closed, so the calls that wait for it go on.
func TestMCPWaitsAnswerEndsOnAPanic(t *testing.T) {
	w := &mcpWaits{}
	ctx := context.Background()
	r := newTakeOverRun()
	close(r.release)
	broken := func(mcpAnswer) { panic("record") }
	if _, err := w.ask(ctx, mcpAsk{key: "k", a: onceCard, same: "1", onAnswer: broken, run: r.run}, time.Millisecond); !errors.Is(err, errStillWaiting) {
		t.Fatal(err)
	}
	func() {
		defer func() {
			if p := recover(); p != "record" {
				t.Errorf("panic %v", p)
			}
		}()
		w.answer("w1", 0, chat.GrantOnce, "", nil)
	}()
	w.mu.Lock()
	x := w.byKey["k"]
	w.mu.Unlock()
	select {
	case <-x.answered:
	default:
		t.Fatal("answered stays open")
	}
	if x.answering {
		t.Error("still answering")
	}
	res, err := w.ask(ctx, mcpAsk{key: "k", a: onceCard, same: "1", run: r.run}, time.Minute)
	if err != nil || res.Text() != "written once" {
		t.Errorf("the call again: %q %v", res.Text(), err)
	}
}

// alwaysAnswer is a take-over's answer under an Always in force.
var alwaysAnswer = mcpAnswer{grant: chat.GrantAlways, mode: config.MCPAskAlways}
