package app

import (
	"context"
	"database/sql"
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

// askBefore lets other apps change projects (Read and change), asking
// before changes as ask says: never, always or every (TASK-087).
func askBefore(t *testing.T, e *env, ask string) {
	t.Helper()
	if _, _, err := e.settings.update(func(c *config.Settings) error {
		c.MCP, c.MCPAsk = config.MCPModeChange, ask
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

// Off and Read only refuse every write with a clear text, and nothing
// asks or is written (SPEC 8.12, TASK-087). Off refuses reads too.
func TestMCPWriteSwitchOff(t *testing.T) {
	e, _ := mcpEnv(t)
	writes := []struct{ tool, args string }{
		{"insert", btcRow},
		{"update_memory", `{"section":"goals","content":"x","expected_revision":1}`},
		{"save_view", `{"config":"id: x"}`},
		{"save_page", `{"config":"id: x"}`},
		{"create_table", `{"name":"t","columns":[{"name":"a","type":"TEXT"}],"primary_key":["a"]}`},
		{"create_project", `{"name":"New"}`},
	}
	for _, mode := range []string{config.MCPModeRead, config.MCPModeOff} {
		if _, _, err := e.settings.update(func(c *config.Settings) error {
			c.MCP, c.MCPAsk = mode, config.MCPAskNever
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		want := readOnlyText
		if mode == config.MCPModeOff {
			want = mcpserver.SettingOffText
			if r := mcpCall(e, "claude-code", "list_projects", `{}`); !r.IsError || r.Text() != want {
				t.Errorf("off, list_projects: %s", r.Text())
			}
		}
		for _, c := range writes {
			r := mcpCall(e, "claude-code", c.tool, c.args)
			if !r.IsError || r.Text() != want {
				t.Errorf("%s, %s: %v %s", mode, c.tool, r.IsError, r.Text())
			}
		}
	}
	if !strings.Contains(readOnlyText, "Settings › General › Other apps (MCP) is Read only") ||
		!strings.Contains(mcpserver.SettingOffText, "Settings › General › Other apps (MCP)") {
		t.Error("the texts don't say where the setting is")
	}
	if ws, _ := e.svc.MCP.Waiting(context.Background()); len(ws) != 0 {
		t.Errorf("cards wait: %+v", ws)
	}
	askBefore(t, e, config.MCPAskNever) // to read again
	if got := countRows(t, e, "SELECT count(*) AS n FROM prices"); !strings.Contains(got, "4") {
		t.Errorf("rows: %s", got)
	}
}

// A write waits for approval and goes through after Once, with source
// mcp:<client>, as one change; the answer is recorded with source user.
func TestMCPWriteOnce(t *testing.T) {
	e, pid := mcpEnv(t)
	askBefore(t, e, config.MCPAskAlways)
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
	askBefore(t, e, config.MCPAskAlways)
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
	seedCoins(t, e.pm, "Coins two")
	askBefore(t, e, config.MCPAskAlways)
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
	// The chat's approval level plays no part (TASK-087): at Strict, set
	// from the chat's chip, the Always still covers the write.
	setChatLevel(t, e, pid, "strict")
	if r := mcpCall(e, "claude-code", "insert", `{"project":"Coins","table":"prices","rows":[{"day":"2026-11-23","coin":"BTC","price":4}]}`); r.IsError ||
		!strings.Contains(r.Text(), "Inserted 1 row") {
		t.Fatalf("at Strict under the Always: %s", r.Text())
	}
	if ws, _ := e.svc.MCP.Waiting(context.Background()); len(ws) != 0 {
		t.Errorf("cards at Strict: %+v", ws)
	}
	// Ask every time: Always isn't offered and each write asks, even
	// after an Always, which isn't used. A Deny there doesn't end it.
	askBefore(t, e, config.MCPAskEvery)
	res = callAsync(e, "claude-code", "insert", `{"project":"Coins","table":"prices","rows":[{"day":"2026-11-24","coin":"BTC","price":5}]}`)
	card = nextCard(t, e)
	if g := grants(card.Card); !slices.Equal(g, []chat.Grant{chat.GrantOnce, chat.GrantDeny}) || card.Card.Options[1].Label != "Deny" ||
		!strings.Contains(card.Card.Why, "Your Always for new rows isn't used while Jenab asks every time") {
		t.Errorf("Ask every time card: %+v", card.Card)
	}
	if err := e.svc.MCP.Answer(context.Background(), card.ID, 0, chat.GrantAlways, ""); err == nil {
		t.Error("an Always was taken at Ask every time")
	}
	if err := e.svc.MCP.Answer(context.Background(), card.ID, 0, chat.GrantDeny, ""); err != nil {
		t.Fatal(err)
	}
	if r := result(t, res); !r.IsError {
		t.Errorf("written after Deny: %s", r.Text())
	}
	if !approved(t, e, pid, KindMCPRows, "mcp:claude-code") {
		t.Error("the Deny at Ask every time ended the Always")
	}
	if as := approvalsOf(t, e, pid); as[0].Kind != KindMCPRows+kindOneWrite || as[0].Answer != chat.GrantDeny {
		t.Errorf("the Deny's record: %+v", as[0])
	}
	// Back at Ask, allow Always, the Always counts again: no card. The
	// chat's Auto changes nothing either.
	askBefore(t, e, config.MCPAskAlways)
	setChatLevel(t, e, pid, "auto")
	if r := mcpCall(e, "claude-code", "insert", `{"project":"Coins","table":"prices","rows":[{"day":"2026-11-25","coin":"BTC","price":6}]}`); r.IsError ||
		!strings.Contains(r.Text(), "Inserted 1 row") {
		t.Fatalf("the Always back at Ask, allow Always: %s", r.Text())
	}
	// Another client in Coins has no Always: Auto doesn't approve it.
	res = callAsync(e, "other-app", "insert", `{"project":"Coins","table":"prices","rows":[{"day":"2026-11-26","coin":"BTC","price":7}]}`)
	card = nextCard(t, e)
	if err := e.svc.MCP.Answer(context.Background(), card.ID, 0, chat.GrantOnce, ""); err != nil {
		t.Fatal(err)
	}
	if r := result(t, res); r.IsError {
		t.Error(r.Text())
	}
}

// setChatLevel sets the project's approval level as the chat's chip does.
func setChatLevel(t *testing.T, e *env, pid id.Project, level string) {
	t.Helper()
	ctx := context.Background()
	op, err := e.svc.Project.Open(ctx, pid)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Chat.SetLevel(ctx, pid, op.Mother, level); err != nil {
		t.Fatal(err)
	}
}

// Past the wait limit, the call returns an error that says the write
// waits for approval in Jenab, and the card stays open. The same call
// again gets the answer the user gave meanwhile, and the write runs once;
// other arguments make a new card.
func TestMCPWriteWaitLimit(t *testing.T) {
	e, pid := mcpEnv(t)
	askBefore(t, e, config.MCPAskAlways)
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
	e, _ := mcpEnv(t)
	askBefore(t, e, config.MCPAskAlways)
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
	e, _ := mcpEnv(t)
	askBefore(t, e, config.MCPAskAlways)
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
	askBefore(t, e, config.MCPAskAlways)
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
	e, _ := mcpEnv(t)
	askBefore(t, e, config.MCPAskAlways)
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
	askBefore(t, e, config.MCPAskAlways)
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
	askBefore(t, e, config.MCPAskAlways)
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
	// Rows from another app count as from outside the project (TASK-093).
	p, err := e.pm.OpenQuietly(context.Background(), pid)
	if err != nil {
		t.Fatal(err)
	}
	if ts, pending, err := p.DB.OutsideTables(context.Background()); err != nil || pending || !slices.Equal(ts, []string{"news"}) {
		t.Errorf("tables with rows from outside: %v, %v, %v", ts, pending, err)
	}
	p.Release()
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

// create_project asks at Ask, allow Always with Create or Deny only, then
// makes the project, which other apps may use, and records the answer in
// it; Deny makes nothing.
func TestMCPCreateProject(t *testing.T) {
	e, _ := mcpEnv(t)
	askBefore(t, e, config.MCPAskAlways)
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
	if pid == "" || !e.settings.Get().MCPProjectOn(string(pid)) || !strings.Contains(mcpCall(e, "claude-code", "list_projects", `{}`).Text(), string(pid)) {
		t.Fatalf("the project %q, kept from other apps %v", pid, e.settings.Get().MCPOff)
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
	askBefore(t, e, config.MCPAskAlways)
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

// An insert of rows that are all there runs without a card; if a row is
// deleted between its plan and its write, it writes nothing without
// asking, then goes the way of any write at the permission level: under
// Don't ask it writes, under the others it asks (L1 of TASK-088's
// review).
func TestMCPQuietInsertAsksIfRowsChanged(t *testing.T) {
	for _, ask := range []string{config.MCPAskNever, config.MCPAskAlways, config.MCPAskEvery} {
		t.Run(ask, func(t *testing.T) { quietInsert(t, ask) })
	}
}

func quietInsert(t *testing.T, ask string) {
	e, pid := mcpEnv(t)
	askBefore(t, e, ask)
	there := `{"table":"prices","on_conflict":"skip","rows":[{"day":"2026-11-20","coin":"BTC","price":92000}]}`
	count := func() string {
		return countRows(t, e, "SELECT count(*) AS n FROM prices WHERE day = '2026-11-20'")
	}
	// write calls insert, answering its card Once, if one comes, after
	// checking that nothing is written while it waits.
	write := func() (mcpserver.ToolResult, string) {
		t.Helper()
		res := callAsync(e, "claude-code", "insert", there)
		if ask == config.MCPAskNever {
			return result(t, res), ""
		}
		card := nextCard(t, e)
		if got := count(); !strings.Contains(got, "\n0\n") {
			t.Errorf("written before the answer: %s", got)
		}
		if err := e.svc.MCP.Answer(context.Background(), card.ID, 0, chat.GrantOnce, ""); err != nil {
			t.Fatal(err)
		}
		return result(t, res), card.Card.Ask
	}
	if r, _ := write(); r.IsError || !strings.Contains(r.Text(), "Inserted 1 row into prices") {
		t.Fatalf("first: %s", r.Text())
	}
	// Every row is there: no card, nothing written, at any level.
	r := mcpCall(e, "claude-code", "insert", there)
	if r.IsError || !strings.Contains(r.Text(), "Inserted 0 rows into prices; 1 row was there already") || strings.Contains(r.Text(), "Change ") {
		t.Fatalf("all there: %s", r.Text())
	}
	// The row is deleted after the plan: the write goes the usual way.
	beforeUnasked = func(stage string) {
		if stage == "quiet" {
			beforeUnasked = nil
			execProject(t, e, pid, `DELETE FROM prices WHERE day = '2026-11-20' AND coin = 'BTC'`)
		}
	}
	t.Cleanup(func() { beforeUnasked = nil })
	r, asked := write()
	if r.IsError || !strings.Contains(r.Text(), "Inserted 1 row into prices") || !strings.Contains(r.Text(), "Change ") {
		t.Fatalf("after the delete: %s", r.Text())
	}
	if ask != config.MCPAskNever && !strings.Contains(asked, "Add 1 row to prices in Coins") {
		t.Errorf("card: %q", asked)
	}
	if got := count(); !strings.Contains(got, "\n1\n") {
		t.Errorf("rows after: %s", got)
	}
}

// execProject runs SQL on the project, as another write would.
func execProject(t *testing.T, e *env, pid id.Project, q string) {
	t.Helper()
	p, err := e.pm.OpenQuietly(context.Background(), pid)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Release()
	if _, err := store.Do(context.Background(), p.DB.DB, limit.Interactive, func(tx *sql.Tx) (sql.Result, error) {
		return tx.Exec(q)
	}); err != nil {
		t.Fatal(err)
	}
}

// waitsNoCard returns a call's result, failing if a card comes first.
func waitsNoCard(t *testing.T, e *env, res <-chan mcpserver.ToolResult) mcpserver.ToolResult {
	t.Helper()
	deadline := time.After(20 * time.Second)
	for {
		select {
		case r := <-res:
			return r
		case <-deadline:
			t.Fatal("the call didn't end")
		case <-time.After(5 * time.Millisecond):
			if ws, _ := e.svc.MCP.Waiting(context.Background()); len(ws) > 0 {
				t.Fatalf("a card came: %q", ws[0].Card.Ask)
			}
		}
	}
}

// An insert whose row is deleted after its plan, and put back before it
// is planned again, runs quietly again rather than asking for a write of
// nothing (L5 of the second review).
func TestMCPQuietInsertPlannedAgain(t *testing.T) {
	e, pid := mcpEnv(t)
	askBefore(t, e, config.MCPAskAlways)
	put := `INSERT INTO prices (day, coin, price) VALUES ('2026-11-21', 'BTC', 93000)`
	execProject(t, e, pid, put)
	var stages []string
	beforeUnasked = func(stage string) {
		stages = append(stages, stage)
		switch len(stages) {
		case 1:
			execProject(t, e, pid, `DELETE FROM prices WHERE day = '2026-11-21'`)
		case 2:
			execProject(t, e, pid, put)
		}
	}
	t.Cleanup(func() { beforeUnasked = nil })
	r := waitsNoCard(t, e, callAsync(e, "claude-code", "insert", `{"table":"prices","on_conflict":"skip","rows":[{"day":"2026-11-21","coin":"BTC","price":93000}]}`))
	if r.IsError || !strings.Contains(r.Text(), "Inserted 0 rows into prices; 1 row was there already") || strings.Contains(r.Text(), "Change ") {
		t.Errorf("result: %s", r.Text())
	}
	if !slices.Equal(stages, []string{"quiet", "plan", "quiet"}) {
		t.Errorf("stages: %q", stages)
	}
}

// A memory edit or a view save that changes nothing runs without a card;
// if the section or the view changes between its plan and its write, the
// write is refused on the revision and writes nothing (L7 of the second
// review).
func TestMCPNoopWriteRaced(t *testing.T) {
	e, pid := mcpEnv(t)
	askBefore(t, e, config.MCPAskAlways)
	ctx := context.Background()
	other := func(fn func(p *project.Project)) {
		p, err := e.pm.OpenQuietly(ctx, pid)
		if err != nil {
			t.Fatal(err)
		}
		defer p.Release()
		fn(p)
	}
	race := func(fn func(p *project.Project)) {
		beforeUnasked = func(stage string) {
			if stage == "noop" {
				beforeUnasked = nil
				other(fn)
			}
		}
	}
	t.Cleanup(func() { beforeUnasked = nil })

	race(func(p *project.Project) {
		if _, err := p.DB.UpdateMemory(ctx, store.MemoryEdit{Section: "goals", Content: "Track gold.", Expected: 1, Source: id.SourceUser}); err != nil {
			t.Fatal(err)
		}
	})
	r := waitsNoCard(t, e, callAsync(e, "claude-code", "update_memory", `{"section":"goals","content":"Track BTC and ETH prices every day.","expected_revision":1}`))
	if !r.IsError || !strings.Contains(r.Text(), "changed since you read it") || !strings.Contains(r.Text(), "Track gold.") {
		t.Errorf("memory: %s", r.Text())
	}
	other(func(p *project.Project) {
		ms, err := p.DB.Memory(ctx)
		if err != nil || len(ms) != 1 || ms[0].Content != "Track gold." || ms[0].Revision != 2 {
			t.Errorf("memory after: %+v %v", ms, err)
		}
	})

	race(func(p *project.Project) {
		if _, err := p.DB.DeleteConfig(ctx, store.ConfigDelete{Kind: store.KindView, ID: "prices", Expected: 1, Source: id.SourceUser}); err != nil {
			t.Fatal(err)
		}
	})
	r = waitsNoCard(t, e, callAsync(e, "claude-code", "save_view", `{"config":`+jsonString(mcpSeedConfigs[0].YAML)+`,"revision":1}`))
	if !r.IsError || !strings.Contains(r.Text(), "Not saved") {
		t.Errorf("view: %s", r.Text())
	}
	other(func(p *project.Project) {
		if _, err := p.DB.Config(ctx, store.KindView, "prices"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("the deleted view is back: %v", err)
		}
	})
}

// The card counts as there only rows already stored; rows that repeat
// an earlier row of the call are counted apart (point 3 of the third
// review).
func TestMCPInsertCardCountsStored(t *testing.T) {
	e, pid := mcpEnv(t)
	askBefore(t, e, config.MCPAskAlways)
	execProject(t, e, pid, `INSERT INTO prices (day, coin, price) VALUES ('2026-11-22', 'BTC', 94000)`)
	res := callAsync(e, "claude-code", "insert", `{"table":"prices","on_conflict":"skip","rows":[
		{"day":"2026-11-23","coin":"BTC","price":95000},
		{"day":"2026-11-23","coin":"BTC","price":95001},
		{"day":"2026-11-22","coin":"BTC","price":94000}]}`)
	card := nextCard(t, e)
	if want := "Add 1 row to prices in Coins? 1 of the 3 are there already. 1 repeats an earlier row of the call."; card.Card.Ask != want {
		t.Errorf("card: %q", card.Card.Ask)
	}
	if err := e.svc.MCP.Answer(context.Background(), card.ID, 0, chat.GrantOnce, ""); err != nil {
		t.Fatal(err)
	}
	if r := result(t, res); r.IsError || !strings.Contains(r.Text(), "Inserted 1 row into prices; 1 row was there already (rows[2])") ||
		!strings.Contains(r.Text(), "not added, as they repeat a row of this call: rows[1] names the same item as rows[0]") {
		t.Errorf("result: %s", r.Text())
	}
}

// Another app can't make a row look fetched either: the card says that the
// origin columns are left out, and so does the result (TASK-099).
func TestMCPInsertLeavesOriginOut(t *testing.T) {
	e, pid := mcpEnv(t)
	askBefore(t, e, config.MCPAskAlways)
	execProject(t, e, pid, `CREATE TABLE quotes (day TEXT PRIMARY KEY, price REAL, _run_id TEXT, _fetched_at TEXT)`)
	const note = "_run_id and _fetched_at were left out: only a pipeline run fills them."
	call := `{"table":"quotes","on_conflict":"update","rows":[{"day":"2026-11-22","price":94000,"_run_id":"manual","_fetched_at":"2026-11-22T08:00:00Z"}]}`
	res := callAsync(e, "claude-code", "insert", call)
	card := nextCard(t, e)
	if !strings.HasSuffix(card.Card.Details, "\n"+note) {
		t.Errorf("card: %q", card.Card.Details)
	}
	if err := e.svc.MCP.Answer(context.Background(), card.ID, 0, chat.GrantOnce, ""); err != nil {
		t.Fatal(err)
	}
	if r := result(t, res); r.IsError || !strings.Contains(r.Text(), "Inserted 1 row into quotes.\n"+note) {
		t.Errorf("result: %s", r.Text())
	}
	// Again: nothing to write, so nothing is asked.
	if r := result(t, callAsync(e, "claude-code", "insert", call)); r.IsError || !strings.Contains(r.Text(), "Inserted 0 rows into quotes") || !strings.Contains(r.Text(), note) {
		t.Errorf("again: %s", r.Text())
	}
	askBefore(t, e, config.MCPAskNever) // to read
	if got := countRows(t, e, "SELECT count(_run_id) + count(_fetched_at) AS n FROM quotes"); !strings.Contains(got, "0") {
		t.Errorf("stored: %s", got)
	}
}

// If the rows change under both quiet runs and the last plan again finds
// nothing to write, the card says so rather than "Add 0 rows", and the
// write, once answered, does what it then finds (point 4 of the third
// review).
func TestMCPQuietInsertTwiceRaced(t *testing.T) {
	e, pid := mcpEnv(t)
	askBefore(t, e, config.MCPAskAlways)
	put := `INSERT INTO prices (day, coin, price) VALUES ('2026-11-24', 'BTC', 96000)`
	del := `DELETE FROM prices WHERE day = '2026-11-24'`
	execProject(t, e, pid, put)
	var stages []string
	beforeUnasked = func(stage string) {
		stages = append(stages, stage)
		if stage == "quiet" {
			execProject(t, e, pid, del)
		} else {
			execProject(t, e, pid, put)
		}
	}
	t.Cleanup(func() { beforeUnasked = nil })
	res := callAsync(e, "claude-code", "insert", `{"table":"prices","on_conflict":"skip","rows":[{"day":"2026-11-24","coin":"BTC","price":96000}]}`)
	card := nextCard(t, e)
	beforeUnasked = nil
	if !strings.HasPrefix(card.Card.Ask, "Write the rows of this insert call in Coins? Rows it names changed while it ran") || strings.Contains(card.Card.Ask, "Add 0") {
		t.Errorf("card: %q", card.Card.Ask)
	}
	if !slices.Equal(stages, []string{"quiet", "plan", "quiet", "plan"}) {
		t.Errorf("stages: %q", stages)
	}
	execProject(t, e, pid, del) // gone again when the user answers: the write adds it
	if err := e.svc.MCP.Answer(context.Background(), card.ID, 0, chat.GrantOnce, ""); err != nil {
		t.Fatal(err)
	}
	if r := result(t, res); r.IsError || !strings.Contains(r.Text(), "Inserted 1 row into prices") {
		t.Errorf("result: %s", r.Text())
	}
}
