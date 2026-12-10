package app

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/config"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/limit"
	"github.com/amir-saatchi/jenab/internal/mcpserver"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/store"
)

// writesOn turns on writes from other apps for the projects.
func writesOn(t *testing.T, e *env, ps ...id.Project) {
	t.Helper()
	if _, _, err := e.settings.update(func(c *config.Settings) error {
		for _, p := range ps {
			c.MCPWrites = append(c.MCPWrites, string(p))
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// callAsync runs a call in the background; its result comes on the
// channel.
func callAsync(e *env, client, tool, args string) <-chan mcpserver.ToolResult {
	out := make(chan mcpserver.ToolResult, 1)
	go func() { out <- mcpCall(e, client, tool, args) }()
	return out
}

// nextCard waits for a card to wait in the app.
func nextCard(t *testing.T, e *env) MCPApproval {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		ws, err := e.svc.MCP.Waiting(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if len(ws) > 0 {
			return ws[0]
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("no card came")
	return MCPApproval{}
}

func result(t *testing.T, ch <-chan mcpserver.ToolResult) mcpserver.ToolResult {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(20 * time.Second):
		t.Fatal("the call didn't end")
	}
	return mcpserver.ToolResult{}
}

func countRows(t *testing.T, e *env, sql string) string {
	t.Helper()
	r := mcpCall(e, "test", "query", `{"sql":`+jsonString(sql)+`}`)
	if r.IsError {
		t.Fatalf("%s: %s", sql, r.Text())
	}
	return r.Text()
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func approvalsOf(t *testing.T, e *env, pid id.Project) []store.Approval {
	t.Helper()
	p, err := e.pm.OpenQuietly(context.Background(), pid)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Release()
	as, err := p.DB.Approvals(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return as
}

const btcRow = `{"table":"prices","rows":[{"day":"2026-11-20","coin":"BTC","price":92000}]}`

// With the switch off, a write is refused with a clear text and nothing
// asks; create_project has its own switch (SPEC 8.12).
func TestMCPWriteSwitchOff(t *testing.T) {
	e, _ := mcpEnv(t)
	for _, c := range []struct{ tool, args, want string }{
		{"insert", btcRow, "Let other apps change these projects › Coins"},
		{"update_memory", `{"section":"goals","content":"x","expected_revision":1}`, "its switch is off"},
		{"save_view", `{"config":"id: x"}`, "its switch is off"},
		{"create_table", `{"name":"t","columns":[{"name":"a","type":"TEXT"}],"primary_key":["a"]}`, "its switch is off"},
		{"create_project", `{"name":"New"}`, "Let other apps create projects (MCP)"},
	} {
		r := mcpCall(e, "claude-code", c.tool, c.args)
		if !r.IsError || !strings.Contains(r.Text(), c.want) {
			t.Errorf("%s: %v %s", c.tool, r.IsError, r.Text())
		}
	}
	if ws, _ := e.svc.MCP.Waiting(context.Background()); len(ws) != 0 {
		t.Errorf("cards wait: %+v", ws)
	}
	if got := countRows(t, e, "SELECT count(*) AS n FROM prices"); !strings.Contains(got, "4") {
		t.Errorf("rows: %s", got)
	}
}

// A write waits for approval and goes through after Once, with source
// mcp:<client>, as one change; the answer is recorded with source user.
func TestMCPWriteOnce(t *testing.T) {
	e, pid := mcpEnv(t)
	writesOn(t, e, pid)
	res := callAsync(e, "claude-code", "insert", btcRow)
	card := nextCard(t, e)
	if card.Project != pid || card.ProjectName != "Coins" || card.Client != "claude-code" || card.Tool != "insert" {
		t.Errorf("card: %+v", card)
	}
	var labels []string
	for _, o := range card.Card.Options {
		labels = append(labels, o.Label)
	}
	if strings.Join(labels, "|") != "Once|Always for new rows from apps that call themselves Claude Code, in this project|Deny" {
		t.Errorf("options: %v", labels)
	}
	if !strings.Contains(card.Card.Ask, "Add 1 row to prices in Coins") || !strings.Contains(card.Card.Details, `"price":92000`) ||
		!strings.Contains(card.Card.Risk, "another app") {
		t.Errorf("card text: %+v", card.Card)
	}
	select {
	case r := <-res:
		t.Fatalf("the call ended before the answer: %s", r.Text())
	case <-time.After(50 * time.Millisecond):
	}
	// Nothing is written while the card waits.
	if got := countRows(t, e, "SELECT count(*) AS n FROM prices"); !strings.Contains(got, "4") {
		t.Errorf("rows while waiting: %s", got)
	}
	if err := e.svc.MCP.Answer(context.Background(), card.ID, 0, chat.GrantOnce, ""); err != nil {
		t.Fatal(err)
	}
	r := result(t, res)
	if r.IsError || !strings.Contains(r.Text(), "Inserted 1 row into prices") || !strings.Contains(r.Text(), "Change ") {
		t.Fatalf("result: %s", r.Text())
	}
	if got := countRows(t, e, "SELECT count(*) AS n FROM prices"); !strings.Contains(got, "5") {
		t.Errorf("rows after: %s", got)
	}
	cs, err := e.svc.MCP.Changes(context.Background(), pid)
	if err != nil || len(cs) != 1 {
		t.Fatalf("changes: %v %+v", err, cs)
	}
	if c := cs[0]; c.Source != "mcp:claude-code" || c.Client != "claude-code" || c.Target != "table:prices" || c.Op != "insert" || c.Inserted != 1 || c.Undone {
		t.Errorf("change: %+v", c)
	}
	if !strings.Contains(r.Text(), string(cs[0].ID)) {
		t.Errorf("the result doesn't name the change %s: %s", cs[0].ID, r.Text())
	}
	as := approvalsOf(t, e, pid)
	if len(as) != 1 || as[0].Kind != KindMCPRows || as[0].Target != "mcp:claude-code" || as[0].Answer != chat.GrantOnce || as[0].Source != id.SourceUser {
		t.Errorf("approvals: %+v", as)
	}
	// Once covers one call: the next asks again.
	res = callAsync(e, "claude-code", "insert", `{"table":"prices","rows":[{"day":"2026-11-21","coin":"BTC","price":1}]}`)
	card = nextCard(t, e)
	if err := e.svc.MCP.Answer(context.Background(), card.ID, 0, chat.GrantDeny, ""); err != nil {
		t.Fatal(err)
	}
	result(t, res)
	// The answer can't be given twice.
	if err := e.svc.MCP.Answer(context.Background(), card.ID, 0, chat.GrantOnce, ""); err == nil {
		t.Error("a second answer was taken")
	}
}

// Deny refuses the write and gives the user's note back.
func TestMCPWriteDeny(t *testing.T) {
	e, pid := mcpEnv(t)
	writesOn(t, e, pid)
	res := callAsync(e, "claude-code", "insert", btcRow)
	card := nextCard(t, e)
	if err := e.svc.MCP.Answer(context.Background(), card.ID, 0, "maybe", ""); err == nil {
		t.Error("an answer that isn't an option was taken")
	}
	if err := e.svc.MCP.Answer(context.Background(), card.ID, 0, chat.GrantDeny, "  not this price "); err != nil {
		t.Fatal(err)
	}
	r := result(t, res)
	if !r.IsError || !strings.Contains(r.Text(), "the user denied it in Jenab") || !strings.Contains(r.Text(), "Their note: not this price") {
		t.Errorf("result: %v %s", r.IsError, r.Text())
	}
	if got := countRows(t, e, "SELECT count(*) AS n FROM prices"); !strings.Contains(got, "4") {
		t.Errorf("rows: %s", got)
	}
	if cs, _ := e.svc.MCP.Changes(context.Background(), pid); len(cs) != 0 {
		t.Errorf("changes: %+v", cs)
	}
	as := approvalsOf(t, e, pid)
	if len(as) != 1 || as[0].Answer != chat.GrantDeny || as[0].Note != "not this price" || as[0].Source != id.SourceUser {
		t.Errorf("approvals: %+v", as)
	}
}

// Always covers the next writes from that client in that project only:
// another client, or the same client in another project, still asks. A
// later Deny revokes it.
func TestMCPWriteAlways(t *testing.T) {
	e, pid := mcpEnv(t)
	other := seedCoins(t, e.pm, "Coins two")
	writesOn(t, e, pid, other)
	res := callAsync(e, "claude-code", "insert", `{"project":"Coins","table":"prices","rows":[{"day":"2026-11-20","coin":"BTC","price":1}]}`)
	card := nextCard(t, e)
	if err := e.svc.MCP.Answer(context.Background(), card.ID, 0, chat.GrantAlways, ""); err != nil {
		t.Fatal(err)
	}
	if r := result(t, res); r.IsError {
		t.Fatal(r.Text())
	}
	// The same client in the same project: no card.
	r := mcpCall(e, "claude-code", "insert", `{"project":"Coins","table":"prices","rows":[{"day":"2026-11-21","coin":"BTC","price":2}]}`)
	if r.IsError || !strings.Contains(r.Text(), "Inserted 1 row") {
		t.Fatalf("the second write: %s", r.Text())
	}
	// Always covers its group only: a memory edit asks (rows; memory;
	// views and pages).
	res = callAsync(e, "claude-code", "update_memory", `{"project":"Coins","section":"goals","content":"x","expected_revision":1}`)
	card = nextCard(t, e)
	if !strings.Contains(card.Card.Options[1].Label, "Always for project memory edits from apps that call themselves Claude Code") ||
		!strings.Contains(card.Card.Why, "An app that calls itself Claude Code asks") {
		t.Errorf("memory card: %+v", card.Card)
	}
	if err := e.svc.MCP.Answer(context.Background(), card.ID, 0, chat.GrantDeny, ""); err != nil {
		t.Fatal(err)
	}
	result(t, res)
	// Another client in that project asks.
	for _, c := range []struct{ client, project string }{{"other-app", "Coins"}, {"claude-code", "Coins two"}} {
		res := callAsync(e, c.client, "insert", `{"project":"`+c.project+`","table":"prices","rows":[{"day":"2026-11-22","coin":"BTC","price":3}]}`)
		card := nextCard(t, e)
		if card.Client != c.client || card.ProjectName != c.project {
			t.Errorf("card: %+v", card)
		}
		if err := e.svc.MCP.Answer(context.Background(), card.ID, 0, chat.GrantDeny, ""); err != nil {
			t.Fatal(err)
		}
		if r := result(t, res); !r.IsError {
			t.Errorf("%+v: written after Deny", c)
		}
	}
	// At Strict, Always isn't offered and each write asks, even after an
	// Always (SPEC 8.12).
	p, err := e.pm.OpenQuietly(context.Background(), pid)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.SetLevel(context.Background(), project.Strict); err != nil {
		t.Fatal(err)
	}
	res = callAsync(e, "claude-code", "insert", `{"project":"Coins","table":"prices","rows":[{"day":"2026-11-23","coin":"BTC","price":4}]}`)
	card = nextCard(t, e)
	if slices.ContainsFunc(card.Card.Options, func(o chat.ApprovalOption) bool { return o.Grant == chat.GrantAlways }) {
		t.Errorf("Strict offers Always: %+v", card.Card.Options)
	}
	// Any answer at Strict replaces the Always, and the card says so.
	if card.Card.Options[0].Label != "Once (replaces the earlier Always)" || !strings.Contains(card.Card.Why, "replaces your earlier Always for new rows") {
		t.Errorf("Strict card: %+v", card.Card)
	}
	if err := e.svc.MCP.Answer(context.Background(), card.ID, 0, chat.GrantDeny, ""); err != nil {
		t.Fatal(err)
	}
	result(t, res)
	// Auto never approves an outside write by itself: back at Auto, the
	// Deny revoked the Always, so it asks.
	if err := p.SetLevel(context.Background(), project.Auto); err != nil {
		t.Fatal(err)
	}
	p.Release()
	res = callAsync(e, "claude-code", "insert", `{"project":"Coins","table":"prices","rows":[{"day":"2026-11-24","coin":"BTC","price":5}]}`)
	card = nextCard(t, e)
	if err := e.svc.MCP.Answer(context.Background(), card.ID, 0, chat.GrantOnce, ""); err != nil {
		t.Fatal(err)
	}
	if r := result(t, res); r.IsError {
		t.Error(r.Text())
	}
}

// Past the wait limit, the call returns an error that says the write
// waits for approval in Jenab, and the card stays open. The same call
// again gets the answer the user gave meanwhile, and the write runs once;
// other arguments make a new card.
func TestMCPWriteWaitLimit(t *testing.T) {
	e, pid := mcpEnv(t)
	writesOn(t, e, pid)
	defer func(d time.Duration) { approvalWait = d }(approvalWait)
	approvalWait = 300 * time.Millisecond
	start := time.Now()
	r := mcpCall(e, "claude-code", "insert", btcRow)
	if !r.IsError || !strings.Contains(r.Text(), "waits for approval in Jenab") || !strings.Contains(r.Text(), "call the tool again with the same arguments") ||
		!strings.Contains(r.Text(), "stays open there for 30 minutes") {
		t.Errorf("result: %v %s", r.IsError, r.Text())
	}
	if took := time.Since(start); took < 300*time.Millisecond || took > 10*time.Second {
		t.Errorf("it waited %v", took)
	}
	ws, _ := e.svc.MCP.Waiting(context.Background())
	if len(ws) != 1 || !ws[0].Detached {
		t.Fatalf("the card: %+v", ws)
	}
	// The same call again joins the card: no second one.
	r = mcpCall(e, "claude-code", "insert", btcRow)
	if !r.IsError || !strings.Contains(r.Text(), "Not written yet") {
		t.Errorf("the second call: %s", r.Text())
	}
	if ws2, _ := e.svc.MCP.Waiting(context.Background()); len(ws2) != 1 || ws2[0].ID != ws[0].ID {
		t.Fatalf("cards after the second call: %+v", ws2)
	}
	// Answered while no call waits: nothing is written yet.
	if err := e.svc.MCP.Answer(context.Background(), ws[0].ID, 0, chat.GrantOnce, ""); err != nil {
		t.Fatal(err)
	}
	if got := countRows(t, e, "SELECT count(*) AS n FROM prices"); !strings.Contains(got, "4") {
		t.Errorf("rows before the call again: %s", got)
	}
	if as := approvalsOf(t, e, pid); len(as) != 1 || as[0].Answer != chat.GrantOnce || string(as[0].ID) != ws[0].ID {
		t.Errorf("the answer wasn't recorded at once: %+v", as)
	}
	// The same call again picks the answer up and writes.
	r = mcpCall(e, "claude-code", "insert", btcRow)
	if r.IsError || !strings.Contains(r.Text(), "Inserted 1 row") {
		t.Fatalf("the call after the answer: %s", r.Text())
	}
	if got := countRows(t, e, "SELECT count(*) AS n FROM prices"); !strings.Contains(got, "5") {
		t.Errorf("rows: %s", got)
	}
	// Once is used up: the same call yet again asks again.
	res := callAsync(e, "claude-code", "insert", btcRow)
	card := nextCard(t, e)
	if card.ID == ws[0].ID || card.Detached {
		t.Errorf("the next card: %+v", card)
	}
	if err := e.svc.MCP.Answer(context.Background(), card.ID, 0, chat.GrantDeny, ""); err != nil {
		t.Fatal(err)
	}
	result(t, res)
	if cs, _ := e.svc.MCP.Changes(context.Background(), pid); len(cs) != 1 {
		t.Errorf("changes: %+v", cs)
	}
}

// A card no call waits for goes after holdWait, and its answer can't be
// given then.
func TestMCPWriteCardExpires(t *testing.T) {
	e, pid := mcpEnv(t)
	writesOn(t, e, pid)
	defer func(d, h time.Duration) { approvalWait, holdWait = d, h }(approvalWait, holdWait)
	approvalWait, holdWait = 100*time.Millisecond, 300*time.Millisecond
	if r := mcpCall(e, "claude-code", "insert", btcRow); !strings.Contains(r.Text(), "Not written yet") {
		t.Fatalf("result: %s", r.Text())
	}
	card := nextCard(t, e)
	deadline := time.Now().Add(10 * time.Second)
	for {
		ws, _ := e.svc.MCP.Waiting(context.Background())
		if len(ws) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the card stayed")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := e.svc.MCP.Answer(context.Background(), card.ID, 0, chat.GrantOnce, ""); err == nil {
		t.Error("a gone card took an answer")
	}
}

// A client that stops its call leaves its card: the user may still
// answer, and the same call again gets the answer. A Deny holds for that
// call too.
func TestMCPWriteCancelled(t *testing.T) {
	e, pid := mcpEnv(t)
	writesOn(t, e, pid)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan mcpserver.ToolResult, 1)
	go func() { done <- e.svc.MCP.Call(ctx, "claude-code", "insert", json.RawMessage(btcRow)) }()
	card := nextCard(t, e)
	cancel()
	result(t, done)
	ws, _ := e.svc.MCP.Waiting(context.Background())
	if len(ws) != 1 || !ws[0].Detached {
		t.Fatalf("the card: %+v", ws)
	}
	if err := e.svc.MCP.Answer(context.Background(), card.ID, 0, chat.GrantDeny, "no"); err != nil {
		t.Fatal(err)
	}
	r := mcpCall(e, "claude-code", "insert", btcRow)
	if !r.IsError || !strings.Contains(r.Text(), "the user denied it in Jenab. Their note: no") {
		t.Errorf("the call again: %s", r.Text())
	}
	if got := countRows(t, e, "SELECT count(*) AS n FROM prices"); !strings.Contains(got, "4") {
		t.Errorf("rows: %s", got)
	}
}

// Two calls of the same write at once share one card, and the write runs
// once: both get its result.
func TestMCPWriteSameCallTwice(t *testing.T) {
	e, pid := mcpEnv(t)
	writesOn(t, e, pid)
	a := callAsync(e, "claude-code", "insert", btcRow)
	card := nextCard(t, e)
	b := callAsync(e, "claude-code", "insert", btcRow)
	deadline := time.Now().Add(10 * time.Second)
	for {
		e.svc.MCP.waits.mu.Lock()
		n := e.svc.MCP.waits.waits[0].callers
		e.svc.MCP.waits.mu.Unlock()
		if n == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the second call didn't join the card")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if ws, _ := e.svc.MCP.Waiting(context.Background()); len(ws) != 1 {
		t.Fatalf("cards: %+v", ws)
	}
	if err := e.svc.MCP.Answer(context.Background(), card.ID, 0, chat.GrantOnce, ""); err != nil {
		t.Fatal(err)
	}
	ra, rb := result(t, a), result(t, b)
	if ra.IsError || rb.IsError || ra.Text() != rb.Text() {
		t.Errorf("results: %s | %s", ra.Text(), rb.Text())
	}
	if got := countRows(t, e, "SELECT count(*) AS n FROM prices"); !strings.Contains(got, "5") {
		t.Errorf("rows: %s", got)
	}
	if cs, _ := e.svc.MCP.Changes(context.Background(), pid); len(cs) != 1 {
		t.Errorf("changes: %+v", cs)
	}
}

// A write that ran after its call stopped keeps its result for the same
// call again, which gets it without running it twice; then it is gone.
func TestMCPWaitsKeepAResultNoCallGot(t *testing.T) {
	w := &mcpWaits{}
	ctx, cancel := context.WithCancel(context.Background())
	started, finish := make(chan struct{}), make(chan struct{})
	runs := 0
	run := func(context.Context, mcpAnswer) mcpserver.ToolResult {
		runs++
		close(started)
		<-finish
		return mcpserver.TextResult("written", false)
	}
	a := MCPApproval{ID: "w1", Client: "c", Card: chat.Approval{Ask: "x?", Options: []chat.ApprovalOption{{Label: "Once", Grant: chat.GrantOnce}}}}
	out := make(chan error, 1)
	go func() { _, err := w.ask(ctx, mcpAsk{key: "k", a: a, run: run}, time.Minute); out <- err }()
	for len(w.list()) == 0 {
		time.Sleep(time.Millisecond)
	}
	if err := w.answer("w1", 0, chat.GrantOnce, "", nil); err != nil {
		t.Fatal(err)
	}
	<-started
	cancel() // the other app stops waiting while the write runs
	close(finish)
	if err := <-out; err != nil {
		t.Fatal(err)
	}
	res, ok := w.done("k")
	if !ok || res.Text() != "written" || runs != 1 {
		t.Fatalf("the kept result: %v %+v, %d runs", ok, res, runs)
	}
	if _, ok := w.done("k"); ok {
		t.Error("the result was given twice")
	}
}

// A client can't have more than maxWaitsPerClient cards waiting, nor all
// apps more than maxWaits; joining a card counts nothing.
func TestMCPWaitsCaps(t *testing.T) {
	w := &mcpWaits{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	never := func(context.Context, mcpAnswer) mcpserver.ToolResult { return mcpserver.ToolResult{} }
	ask := func(client string, i int) error {
		a := MCPApproval{ID: client + string(rune('a'+i)), Client: client, Card: chat.Approval{Ask: "x?"}}
		errc := make(chan error, 1)
		go func() { _, err := w.ask(ctx, mcpAsk{key: a.ID, a: a, run: never}, time.Minute); errc <- err }()
		select {
		case err := <-errc:
			return err
		case <-time.After(100 * time.Millisecond):
			return nil // it waits
		}
	}
	for i := range maxWaitsPerClient {
		if err := ask("one", i); err != nil {
			t.Fatal(err)
		}
	}
	if err := ask("one", maxWaitsPerClient); err == nil || !strings.Contains(err.Error(), "8 writes from One already wait") {
		t.Errorf("past the cap: %v", err)
	}
	if err := ask("one", 0); err != nil { // joins the first card
		t.Errorf("joining: %v", err)
	}
	for i := range maxWaitsPerClient {
		if err := ask("two", i); err != nil {
			t.Fatal(err)
		}
	}
	if err := ask("three", 0); err == nil || !strings.Contains(err.Error(), "16 writes from other apps") {
		t.Errorf("past the total: %v", err)
	}
	if n := len(w.list()); n != maxWaits {
		t.Errorf("%d cards", n)
	}
}

// A write that would fail fails before the user is asked.
func TestMCPWriteChecksFirst(t *testing.T) {
	e, pid := mcpEnv(t)
	writesOn(t, e, pid)
	for _, c := range []struct{ tool, args, want string }{
		{"insert", `{"table":"prices","rows":[{"day":"2026-11-20","price":1}]}`, "coin"},
		{"insert", `{"table":"nope","rows":[{"a":1}]}`, "nope"},
		{"save_view", `{"config":"version: 1\nid: broken\ntype: table\n"}`, "Not saved"},
		{"save_view", "{\"config\":" + jsonString(mcpSeedConfigs[0].YAML) + "}", "exists already, at revision 1"},
		{"update_memory", `{"section":"goals","content":"x","expected_revision":7}`, "changed since you read it"},
		{"update_memory", `{"section":"goals","content":"x","expected_revision":1,"scope":"user"}`, "not scope"},
		{"create_table", `{"name":"prices","columns":[{"name":"a","type":"TEXT"}],"primary_key":["a"]}`, "Not created"},
		{"create_table", `{"name":"_jenab_x","columns":[{"name":"a","type":"TEXT"}],"primary_key":["a"]}`, "Not created"},
		{"create_table", `{"name":"t","columns":[{"name":"a","type":"TEXT"}],"primary_key":[]}`, "primary_key"},
	} {
		r := mcpCall(e, "claude-code", c.tool, c.args)
		if !r.IsError || !strings.Contains(r.Text(), c.want) {
			t.Errorf("%s %s: %v %s", c.tool, c.args, r.IsError, r.Text())
		}
	}
	if ws, _ := e.svc.MCP.Waiting(context.Background()); len(ws) != 0 {
		t.Errorf("cards wait: %+v", ws)
	}
	// A change that changes nothing doesn't ask either.
	r := mcpCall(e, "claude-code", "update_memory", `{"section":"goals","content":"Track BTC and ETH prices every day.","expected_revision":1}`)
	if r.IsError || !strings.Contains(r.Text(), "No change") {
		t.Errorf("no-op memory edit: %s", r.Text())
	}
}

// Undo from the list of changes from other apps reverts the change, and
// Redo puts it back; only an mcp: change is undone this way.
func TestMCPUndoFromList(t *testing.T) {
	e, pid := mcpEnv(t)
	writesOn(t, e, pid)
	res := callAsync(e, "claude-code", "insert", btcRow)
	card := nextCard(t, e)
	if err := e.svc.MCP.Answer(context.Background(), card.ID, 0, chat.GrantOnce, ""); err != nil {
		t.Fatal(err)
	}
	if r := result(t, res); r.IsError {
		t.Fatal(r.Text())
	}
	cs, err := e.svc.MCP.Changes(context.Background(), pid)
	if err != nil || len(cs) != 1 {
		t.Fatalf("%v %+v", err, cs)
	}
	before := len(e.sink.names())
	if _, err := e.svc.MCP.Undo(context.Background(), pid, cs[0].ID, false); err != nil {
		t.Fatal(err)
	}
	if got := countRows(t, e, "SELECT count(*) AS n FROM prices"); !strings.Contains(got, "4") {
		t.Errorf("rows after undo: %s", got)
	}
	// The undo sends project:tables, so open pages run again.
	if !slices.Contains(e.sink.names()[before:], EventTables) {
		t.Errorf("events after undo: %v", e.sink.names()[before:])
	}
	cs, _ = e.svc.MCP.Changes(context.Background(), pid)
	if len(cs) != 1 || !cs[0].Undone {
		t.Fatalf("after undo: %+v", cs)
	}
	if _, err := e.svc.MCP.Undo(context.Background(), pid, cs[0].ID, false); err == nil {
		t.Error("a second undo was taken")
	}
	if _, err := e.svc.MCP.Undo(context.Background(), pid, cs[0].ID, true); err != nil {
		t.Fatal(err)
	}
	if got := countRows(t, e, "SELECT count(*) AS n FROM prices"); !strings.Contains(got, "5") {
		t.Errorf("rows after redo: %s", got)
	}
	cs, _ = e.svc.MCP.Changes(context.Background(), pid)
	if len(cs) != 1 || cs[0].Undone || cs[0].Undos != 2 {
		t.Fatalf("after redo: %+v", cs)
	}
	// A later change to the row is a conflict.
	p, err := e.pm.OpenQuietly(context.Background(), pid)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Release()
	if _, err := p.DB.Update(context.Background(), limit.Interactive, id.SourceUser, store.UpdateReq{Table: "prices",
		Set: store.Row{"price": 1.5}, Keys: []store.Row{{"day": "2026-11-20", "coin": "BTC"}}}); err != nil {
		t.Fatal(err)
	}
	_, err = e.svc.MCP.Undo(context.Background(), pid, cs[0].ID, false)
	var ue *UIError
	if !errors.As(err, &ue) || !errors.Is(err, store.ErrUndoConflict) || !strings.Contains(ue.Message, "changed again since") {
		t.Errorf("undo after a later change: %v", err)
	}
	// A change of the user's isn't in the list, and can't be undone here.
	all, _ := p.DB.ChangesFrom(context.Background(), "user", 0)
	if len(all) == 0 {
		t.Fatal("no user change")
	}
	if _, err := e.svc.MCP.Undo(context.Background(), pid, all[0].ID, false); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("undo of a user change: %v", err)
	}
}

// The other writes: memory, views and pages, and a table; each is asked,
// goes through the agent's tool and lands in the list.
func TestMCPWriteKinds(t *testing.T) {
	e, pid := mcpEnv(t)
	writesOn(t, e, pid)
	approve := func(tool, args string) mcpserver.ToolResult {
		t.Helper()
		res := callAsync(e, "claude-code", tool, args)
		card := nextCard(t, e)
		if card.Tool != tool {
			t.Errorf("card for %s: %+v", tool, card)
		}
		if err := e.svc.MCP.Answer(context.Background(), card.ID, 0, chat.GrantOnce, ""); err != nil {
			t.Fatal(err)
		}
		r := result(t, res)
		if r.IsError {
			t.Fatalf("%s: %s", tool, r.Text())
		}
		return r
	}
	// Memory: the card shows the section before and after.
	res := callAsync(e, "claude-code", "update_memory", `{"section":"goals","content":"Track BTC, ETH and SOL.","expected_revision":1}`)
	card := nextCard(t, e)
	if card.Card.Before != "Track BTC and ETH prices every day." || card.Card.After != "Track BTC, ETH and SOL." || !strings.Contains(card.Card.Ask, "Coins") {
		t.Errorf("memory card: %+v", card.Card)
	}
	if err := e.svc.MCP.Answer(context.Background(), card.ID, 0, chat.GrantOnce, ""); err != nil {
		t.Fatal(err)
	}
	if r := result(t, res); r.IsError || !strings.Contains(r.Text(), "revision 2") {
		t.Fatalf("memory: %s", r.Text())
	}
	view := "version: 1\nid: btc\ntitle: BTC\ntype: stat\nquery: SELECT max(price) AS top FROM prices WHERE coin = 'BTC'\nvalue: { field: top, format: number }\n"
	r := approve("save_view", `{"config":`+jsonString(view)+`}`)
	if !strings.Contains(r.Text(), "Saved view btc, revision 1") {
		t.Errorf("save_view: %s", r.Text())
	}
	page := "version: 1\nid: dash\ntitle: Dashboard\nrows:\n  - [ { view: btc } ]\n"
	approve("save_page", `{"config":`+jsonString(page)+`}`)
	// Replacing a page names its revision on the card.
	res = callAsync(e, "claude-code", "save_page", `{"config":`+jsonString(strings.Replace(page, "Dashboard", "Board", 1))+`,"revision":1}`)
	card = nextCard(t, e)
	if !strings.Contains(card.Card.Ask, "Replace the page dash (revision 1)") || !strings.Contains(card.Card.Details, "Board") {
		t.Errorf("replace card: %+v", card.Card)
	}
	if err := e.svc.MCP.Answer(context.Background(), card.ID, 0, chat.GrantOnce, ""); err != nil {
		t.Fatal(err)
	}
	result(t, res)
	// A table, with types, NOT NULL, a key and a unique column; the card
	// shows the SQL the migration path chose.
	res = callAsync(e, "claude-code", "create_table", `{"name":"news","columns":[{"name":"id","type":"INTEGER"},{"name":"title","type":"TEXT","not_null":true},{"name":"link","type":"TEXT","not_null":true}],"primary_key":["id"],"unique":[["link"]]}`)
	card = nextCard(t, e)
	if card.Card.Kind != KindMCPCreateTable || slices.ContainsFunc(card.Card.Options, func(o chat.ApprovalOption) bool { return o.Grant == chat.GrantAlways }) ||
		!strings.Contains(card.Card.Details, "CREATE TABLE") {
		t.Errorf("table card: %+v", card.Card)
	}
	if err := e.svc.MCP.Answer(context.Background(), card.ID, 0, chat.GrantOnce, ""); err != nil {
		t.Fatal(err)
	}
	if r := result(t, res); r.IsError || !strings.Contains(r.Text(), "Created the table news") {
		t.Fatalf("create_table: %s", r.Text())
	}
	r = approve("insert", `{"table":"news","rows":[{"title":"A","link":"https://example.test/a"}]}`)
	// The unique column holds.
	res = callAsync(e, "claude-code", "insert", `{"table":"news","rows":[{"title":"B","link":"https://example.test/a"}]}`)
	card = nextCard(t, e)
	if err := e.svc.MCP.Answer(context.Background(), card.ID, 0, chat.GrantOnce, ""); err != nil {
		t.Fatal(err)
	}
	if r := result(t, res); !r.IsError || !strings.Contains(r.Text(), "nothing was written") {
		t.Errorf("a taken link: %v %s", r.IsError, r.Text())
	}
	// A table always asks, even after Always.
	res = callAsync(e, "claude-code", "insert", `{"table":"news","rows":[{"title":"C","link":"https://example.test/c"}]}`)
	card = nextCard(t, e)
	if err := e.svc.MCP.Answer(context.Background(), card.ID, 0, chat.GrantAlways, ""); err != nil {
		t.Fatal(err)
	}
	result(t, res)
	res = callAsync(e, "claude-code", "create_table", `{"name":"other","columns":[{"name":"a","type":"TEXT"}],"primary_key":["a"]}`)
	card = nextCard(t, e)
	if err := e.svc.MCP.Answer(context.Background(), card.ID, 0, chat.GrantDeny, ""); err != nil {
		t.Fatal(err)
	}
	result(t, res)
	cs, err := e.svc.MCP.Changes(context.Background(), pid)
	if err != nil {
		t.Fatal(err)
	}
	var targets []string
	for _, c := range cs {
		targets = append(targets, c.Target)
	}
	want := []string{"table:news", "table:news", "table:news", "page:dash", "page:dash", "view:btc", "memory:project/goals"}
	if strings.Join(targets, " ") != strings.Join(want, " ") {
		t.Errorf("changes: %v, want %v", targets, want)
	}
	// A new table is a migration, which undo never reverts (SPEC 2.6).
	if cs[2].Op != "migrate" {
		t.Fatalf("change 2: %+v", cs[2])
	}
	_, err = e.svc.MCP.Undo(context.Background(), pid, cs[2].ID, false)
	var ue *UIError
	if !errors.As(err, &ue) || !strings.Contains(ue.Message, "new table") {
		t.Errorf("undo of a new table: %v", err)
	}
	// Undoing the page's replace from the list brings its old title back.
	if _, err := e.svc.MCP.Undo(context.Background(), pid, cs[3].ID, false); err != nil {
		t.Fatal(err)
	}
	if r := mcpCall(e, "test", "list_pages", `{}`); !strings.Contains(r.Text(), "dash | Dashboard | 3") {
		t.Errorf("after undoing the replace: %s", r.Text())
	}
}

// create_project asks, then makes the project with writes on, and records
// the answer in it; Deny makes nothing.
func TestMCPCreateProject(t *testing.T) {
	e, _ := mcpEnv(t)
	if _, _, err := e.settings.update(func(c *config.Settings) error { c.MCPCreateProjects = true; return nil }); err != nil {
		t.Fatal(err)
	}
	res := callAsync(e, "claude-code", "create_project", `{"name":"PhD opportunities"}`)
	card := nextCard(t, e)
	if card.Project != "" || card.ProjectName != "PhD opportunities" || card.Card.Kind != KindMCPCreateProject || len(card.Card.Options) != 2 {
		t.Errorf("card: %+v", card)
	}
	if err := e.svc.MCP.Answer(context.Background(), card.ID, 0, chat.GrantDeny, ""); err != nil {
		t.Fatal(err)
	}
	if r := result(t, res); !r.IsError || !strings.Contains(r.Text(), "Not created") {
		t.Errorf("denied: %s", r.Text())
	}
	ps, _ := e.pm.List(context.Background())
	if len(ps) != 1 {
		t.Fatalf("projects after Deny: %d", len(ps))
	}
	res = callAsync(e, "claude-code", "create_project", `{"name":"PhD opportunities"}`)
	card = nextCard(t, e)
	if err := e.svc.MCP.Answer(context.Background(), card.ID, 0, chat.GrantOnce, ""); err != nil {
		t.Fatal(err)
	}
	r := result(t, res)
	if r.IsError || !strings.Contains(r.Text(), `Created the project "PhD opportunities"`) || r.Meta != nil {
		t.Fatalf("created: %+v", r)
	}
	ps, _ = e.pm.List(context.Background())
	var pid id.Project
	for _, p := range ps {
		if p.Name == "PhD opportunities" {
			pid = p.ID
		}
	}
	if pid == "" || !e.settings.Get().MCPWritesOn(string(pid)) {
		t.Fatalf("the project %q, writes on %v", pid, e.settings.Get().MCPWrites)
	}
	as := approvalsOf(t, e, pid)
	if len(as) != 1 || as[0].Kind != KindMCPCreateProject || as[0].Source != id.SourceUser {
		t.Errorf("approvals: %+v", as)
	}
	// The same name again is refused without a card.
	if r := mcpCall(e, "claude-code", "create_project", `{"name":"phd OPPORTUNITIES"}`); !r.IsError || !strings.Contains(r.Text(), "already") {
		t.Errorf("same name: %s", r.Text())
	}
	// A project of that name made while the card waited: nothing is
	// created after the answer.
	res = callAsync(e, "claude-code", "create_project", `{"name":"Later"}`)
	card = nextCard(t, e)
	if _, err := e.pm.Create(context.Background(), "Later"); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.MCP.Answer(context.Background(), card.ID, 0, chat.GrantOnce, ""); err != nil {
		t.Fatal(err)
	}
	if r := result(t, res); !r.IsError || !strings.Contains(r.Text(), "Not created: there is a project named \"Later\" already") {
		t.Errorf("made meanwhile: %s", r.Text())
	}
	if ps, _ := e.pm.List(context.Background()); len(ps) != 3 {
		t.Errorf("%d projects", len(ps))
	}
}

// Writes of every kind send project:tables for the tables they changed,
// so open pages that read them refresh; writes to configs and memory
// don't.
func TestMCPTablesEvent(t *testing.T) {
	e, pid := mcpEnv(t)
	writesOn(t, e, pid)
	tables := func(from int) [][]string {
		e.sink.mu.Lock()
		defer e.sink.mu.Unlock()
		var out [][]string
		for _, ev := range e.sink.events[from:] {
			if c, ok := ev.data.(project.TablesChanged); ok && ev.name == EventTables {
				if c.Project != pid {
					t.Errorf("event for %s", c.Project)
				}
				out = append(out, c.Tables)
			}
		}
		return out
	}
	from := len(e.sink.names())
	res := callAsync(e, "claude-code", "insert", btcRow)
	card := nextCard(t, e)
	if err := e.svc.MCP.Answer(context.Background(), card.ID, 0, chat.GrantAlways, ""); err != nil {
		t.Fatal(err)
	}
	result(t, res)
	// Always covers rows only: the memory edit asks.
	res = callAsync(e, "claude-code", "update_memory", `{"section":"goals","content":"Only BTC.","expected_revision":1}`)
	card = nextCard(t, e)
	if err := e.svc.MCP.Answer(context.Background(), card.ID, 0, chat.GrantOnce, ""); err != nil {
		t.Fatal(err)
	}
	if r := result(t, res); r.IsError {
		t.Fatal(r.Text())
	}
	got := tables(from)
	if len(got) != 1 || len(got[0]) != 1 || got[0][0] != "prices" {
		t.Errorf("tables events: %v", got)
	}
}

// config_guide names only tools other apps have: every call it shows is
// a tool offered over MCP, and the agent's other tools are named only as
// config fields (open_page: <id>).
func TestMCPConfigGuide(t *testing.T) {
	text, err := mcpConfigGuide()
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range regexp.MustCompile(`\b([a-z]+_[a-z_]+|validate|query)\(`).FindAllStringSubmatch(text, -1) {
		if !mcpserver.Known(m[1]) {
			t.Errorf("the guide calls %s, which isn't offered over MCP", m[1])
		}
	}
	names := []string{"delete_config", "open_page", "fetch_page", "undo_turn"}
	for n := range mcpserver.Builtins() {
		names = append(names, n)
	}
	for _, n := range names {
		if mcpserver.Known(n) {
			continue
		}
		for _, i := range regexp.MustCompile(`\b`+n+`\b`).FindAllStringIndex(text, -1) {
			if rest := text[i[1]:]; !strings.HasPrefix(rest, ":") {
				t.Errorf("the guide names %s, which isn't offered over MCP: %q", n, text[max(0, i[0]-60):min(len(text), i[1]+20)])
			}
		}
	}
	for _, want := range []string{"read_page(id)", "Other apps can't delete views or pages", "changes from other apps"} {
		if !strings.Contains(text, want) {
			t.Errorf("the guide lacks %q", want)
		}
	}
	e, _ := mcpEnv(t)
	if r := mcpCall(e, "test", "config_guide", `{}`); r.IsError || !strings.Contains(r.Text(), "read_page(id)") || strings.Contains(r.Text(), "delete_config(") {
		t.Errorf("config_guide: %v %.200s", r.IsError, r.Text())
	}
}
