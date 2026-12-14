package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/config"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/limit"
	"github.com/amir-saatchi/jenab/internal/store"
)

// The permission for changes from other apps (mcp_ask, TASK-087).

// Don't ask: every write runs after its checks with no card, at any chat
// level, with source mcp:<client>; each is in the list from other apps
// with Undo, and no approval is recorded. A write that fails its checks
// still fails.
func TestMCPAskNever(t *testing.T) {
	e, pid := mcpEnv(t)
	askBefore(t, e, config.MCPAskNever)
	setChatLevel(t, e, pid, "strict")
	for _, c := range []struct{ tool, args, want string }{
		{"insert", btcRow, "Inserted 1 row"},
		{"update_memory", `{"section":"goals","content":"Track BTC and ETH.","expected_revision":1}`, "revision 2"},
		{"save_view", `{"config":` + jsonString("version: 1\nid: btc\ntitle: BTC\ntype: stat\nquery: SELECT max(price) AS top FROM prices WHERE coin = 'BTC'\nvalue: { field: top, format: number }\n") + `}`, "Saved view btc, revision 1"},
		{"create_table", `{"name":"notes","columns":[{"name":"id","type":"INTEGER"},{"name":"text","type":"TEXT","not_null":true}],"primary_key":["id"]}`, "Created the table notes"},
	} {
		r := mcpCall(e, "claude-code", c.tool, c.args)
		if r.IsError || !strings.Contains(r.Text(), c.want) {
			t.Errorf("%s: %s", c.tool, r.Text())
		}
	}
	if r := mcpCall(e, "claude-code", "insert", `{"table":"nope","rows":[{"a":1}]}`); !r.IsError {
		t.Errorf("a write that fails its checks: %s", r.Text())
	}
	if ws, _ := e.svc.MCP.Waiting(context.Background()); len(ws) != 0 {
		t.Errorf("cards: %+v", ws)
	}
	cs, err := e.svc.MCP.Changes(context.Background(), pid)
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != 4 {
		t.Fatalf("changes: %+v", cs)
	}
	for _, c := range cs {
		if c.Client != "claude-code" || string(c.Source) != "mcp:claude-code" {
			t.Errorf("change: %+v", c)
		}
	}
	// The insert, the oldest, can be undone from the list.
	if _, err := e.svc.MCP.Undo(context.Background(), pid, cs[3].ID, false); err != nil {
		t.Fatal(err)
	}
	if got := countRows(t, e, "SELECT count(*) AS n FROM prices"); !strings.Contains(got, "4") {
		t.Errorf("rows after Undo: %s", got)
	}
	if as := approvalsOf(t, e, pid); len(as) != 0 {
		t.Errorf("approvals: %+v", as)
	}
	// create_project too.
	r := mcpCall(e, "claude-code", "create_project", `{"name":"Fresh"}`)
	if r.IsError || !strings.Contains(r.Text(), `Created the project "Fresh"`) {
		t.Fatalf("create_project: %s", r.Text())
	}
	if !strings.Contains(mcpCall(e, "claude-code", "list_projects", `{}`).Text(), "Fresh") {
		t.Error("the new project isn't listed")
	}
	if r := mcpCall(e, "claude-code", "create_table", `{"project":"Fresh","name":"t","columns":[{"name":"a","type":"INTEGER"}],"primary_key":["a"]}`); r.IsError {
		t.Errorf("a write to the new project: %s", r.Text())
	}
}

// Ask every time: create_table and create_project ask with Once (Create)
// or Deny only, as at Ask, allow Always.
func TestMCPAskEveryCreations(t *testing.T) {
	e, _ := mcpEnv(t)
	askBefore(t, e, config.MCPAskEvery)
	for _, c := range []struct{ tool, args string }{
		{"create_table", `{"name":"notes","columns":[{"name":"id","type":"INTEGER"}],"primary_key":["id"]}`},
		{"create_project", `{"name":"Fresh"}`},
	} {
		res := callAsync(e, "claude-code", c.tool, c.args)
		card := nextCard(t, e)
		if g := grants(card.Card); !slices.Equal(g, []chat.Grant{chat.GrantOnce, chat.GrantDeny}) {
			t.Errorf("%s: %+v", c.tool, card.Card.Options)
		}
		if err := e.svc.MCP.Answer(context.Background(), card.ID, 0, chat.GrantOnce, ""); err != nil {
			t.Fatal(err)
		}
		if r := result(t, res); r.IsError {
			t.Errorf("%s: %s", c.tool, r.Text())
		}
	}
}

// A card shown before the permission changes still needs the user's
// answer: Don't ask answers none. Its options are drawn anew, and an
// answer to the options as they were is refused. The same call again
// joins it rather than writing; another write runs at once.
func TestMCPAskChangeKeepsTheCard(t *testing.T) {
	e, _ := mcpEnv(t)
	askBefore(t, e, config.MCPAskAlways)
	rows := func() string { return countRows(t, e, "SELECT count(*) AS n FROM prices") }
	x := insertRow("2026-11-21")
	a := callAsync(e, "claude-code", "insert", x)
	old := nextCard(t, e)
	if !slices.Contains(grants(old.Card), chat.GrantAlways) {
		t.Fatalf("Ask, allow Always card: %+v", old.Card.Options)
	}
	askBefore(t, e, config.MCPAskNever)
	ws := cards(t, e, 1)
	now := ws[0]
	if now.ID != old.ID || now.Version == old.Version || slices.Contains(grants(now.Card), chat.GrantAlways) ||
		!strings.Contains(now.Card.Why, "waits from before you chose Don't ask, so it still needs your answer") {
		t.Fatalf("the card after Don't ask: %+v", now)
	}
	select {
	case r := <-a:
		t.Fatalf("the call ended with the change: %s", r.Text())
	case <-time.After(100 * time.Millisecond):
	}
	err := e.svc.MCP.Answer(context.Background(), old.ID, old.Version, chat.GrantAlways, "")
	if ue, ok := errors.AsType[*UIError](err); !ok || !strings.Contains(ue.Message, "choose again") {
		t.Fatalf("an answer to the old options: %v", err)
	}
	if err := e.svc.MCP.Answer(context.Background(), old.ID, old.Version, chat.GrantOnce, ""); err == nil {
		t.Fatal("an answer to the old version was taken")
	}
	// The same call again joins the card; nothing is written.
	b := callAsync(e, "claude-code", "insert", x)
	callersOf(t, e.svc.MCP.waits, callKeyOf(t, e, x), 2)
	if got := rows(); !strings.Contains(got, "4") {
		t.Errorf("rows while the card waits: %s", got)
	}
	// Another write runs at once.
	if r := mcpCall(e, "claude-code", "insert", insertRow("2026-11-22")); r.IsError || !strings.Contains(r.Text(), "Inserted 1 row") {
		t.Errorf("another write under Don't ask: %s", r.Text())
	}
	if err := e.svc.MCP.Answer(context.Background(), now.ID, now.Version, chat.GrantOnce, ""); err != nil {
		t.Fatal(err)
	}
	ra, rb := result(t, a), result(t, b)
	if ra.IsError || ra.Text() != rb.Text() || !strings.Contains(ra.Text(), "Inserted 1 row") {
		t.Errorf("the calls: %s / %s", ra.Text(), rb.Text())
	}
	if got := rows(); !strings.Contains(got, "6") {
		t.Errorf("rows: %s", got)
	}
}

// callKeyOf is an insert's call key from claude-code in Coins.
func callKeyOf(t *testing.T, e *env, args string) string {
	t.Helper()
	var pid id.Project
	ps, err := e.pm.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range ps {
		if p.Name == "Coins" {
			pid = p.ID
		}
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal([]byte(args), &m); err != nil {
		t.Fatal(err)
	}
	return callKey(pid, "claude-code", "insert", m)
}

// A project kept from other apps is missing from list_projects, and every
// call on it is refused with a text that says so, by name or ID; another
// project works.
func TestMCPProjectOff(t *testing.T) {
	e, pid := mcpEnv(t)
	other := seedCoins(t, e.pm, "Coins two")
	askBefore(t, e, config.MCPAskNever)
	if _, _, err := e.settings.update(func(c *config.Settings) error { c.MCPOff = []string{string(pid)}; return nil }); err != nil {
		t.Fatal(err)
	}
	list := mcpCall(e, "claude-code", "list_projects", `{}`).Text()
	if strings.Contains(list, string(pid)) || !strings.Contains(list, string(other)) {
		t.Errorf("list_projects: %s", list)
	}
	for _, c := range []struct{ tool, args string }{
		{"project_card", `{"project":"Coins"}`},
		{"query", `{"project":"` + string(pid) + `","sql":"SELECT 1"}`},
		{"read_memory", `{"project":"coins"}`},
		{"insert", `{"project":"Coins","table":"prices","rows":[{"day":"2026-11-20","coin":"BTC","price":1}]}`},
	} {
		if r := mcpCall(e, "claude-code", c.tool, c.args); !r.IsError || r.Text() != projectOffText {
			t.Errorf("%s: %s", c.tool, r.Text())
		}
	}
	if !strings.Contains(projectOffText, "Other apps can use this project") {
		t.Error("the text doesn't name the switch")
	}
	// With no name, the one project other apps may use.
	if r := mcpCall(e, "claude-code", "project_card", `{}`); r.IsError {
		t.Errorf("project_card with no name: %s", r.Text())
	}
	if r := mcpCall(e, "claude-code", "query", `{"project":"Coins two","sql":"SELECT 1 AS x"}`); r.IsError {
		t.Errorf("the other project: %s", r.Text())
	}
	// A write that waited while the project went off is refused.
	askBefore(t, e, config.MCPAskEvery)
	res := callAsync(e, "claude-code", "insert", `{"project":"Coins two","table":"prices","rows":[{"day":"2026-11-20","coin":"BTC","price":1}]}`)
	card := nextCard(t, e)
	if _, _, err := e.settings.update(func(c *config.Settings) error { c.MCPOff = append(c.MCPOff, string(other)); return nil }); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.MCP.Answer(context.Background(), card.ID, 0, chat.GrantOnce, ""); err != nil {
		t.Fatal(err)
	}
	if r := result(t, res); !r.IsError || r.Text() != changesOffText {
		t.Errorf("the write after the project went off: %s", r.Text())
	}
	if r := mcpCall(e, "claude-code", "list_projects", `{}`); r.IsError || !strings.Contains(r.Text(), "no projects other apps may use") {
		t.Errorf("list_projects with both off: %s", r.Text())
	}
}

// A project kept from other apps gives nothing away through names:
// create_project refuses its name without naming it or giving its ID, and
// resolve counts only the projects other apps may use.
func TestMCPHiddenProjectNames(t *testing.T) {
	e, pid := mcpEnv(t)
	shown := seedCoins(t, e.pm, "Shown")
	twinA, twinB := seedCoins(t, e.pm, "Twin"), seedCoins(t, e.pm, "Twin")
	pairA, pairB, pairHidden := seedCoins(t, e.pm, "Pair"), seedCoins(t, e.pm, "Pair"), seedCoins(t, e.pm, "Pair")
	askBefore(t, e, config.MCPAskNever)
	off := []string{string(pid), string(twinA), string(twinB), string(pairHidden)}
	if _, _, err := e.settings.update(func(c *config.Settings) error { c.MCPOff = off; return nil }); err != nil {
		t.Fatal(err)
	}

	// create_project: a hidden name is refused, neutrally.
	r := mcpCall(e, "claude-code", "create_project", `{"name":" coins "}`)
	if !r.IsError || r.Text() != nameUnusableText {
		t.Errorf("create_project with a hidden name: %s", r.Text())
	}
	for _, leak := range []string{string(pid), "Coins"} {
		if strings.Contains(r.Text(), leak) {
			t.Errorf("the refusal gives away %q: %s", leak, r.Text())
		}
	}
	// A name other apps may see is named, with its ID, as before.
	if r := mcpCall(e, "claude-code", "create_project", `{"name":"shown"}`); !r.IsError || !strings.Contains(r.Text(), string(shown)) {
		t.Errorf("create_project with a shown name: %s", r.Text())
	}
	// A name both a shown and a hidden project have names the shown one.
	if r := mcpCall(e, "claude-code", "create_project", `{"name":"Pair"}`); !r.IsError || strings.Contains(r.Text(), string(pairHidden)) ||
		!(strings.Contains(r.Text(), string(pairA)) || strings.Contains(r.Text(), string(pairB))) {
		t.Errorf("create_project with a shared name: %s", r.Text())
	}

	// resolve: two hidden projects of one name are refused as kept from
	// other apps, with no count.
	if r := mcpCall(e, "claude-code", "query", `{"project":"twin","sql":"SELECT 1"}`); !r.IsError || r.Text() != projectOffText {
		t.Errorf("a name only hidden projects have: %s", r.Text())
	}
	// Two shown and one hidden: the count is of the shown ones.
	r = mcpCall(e, "claude-code", "query", `{"project":"Pair","sql":"SELECT 1"}`)
	if !r.IsError || !strings.Contains(r.Text(), `2 projects are named "Pair"`) {
		t.Errorf("a name two shown projects and a hidden one have: %s", r.Text())
	}
}

// A call that joins an open card doesn't draw it with the permission it
// read when it began: the card keeps the one setMode gave it.
func TestMCPJoinKeepsTheCardsMode(t *testing.T) {
	e, _ := mcpEnv(t)
	askBefore(t, e, config.MCPAskAlways)
	x := insertRow("2026-11-23")
	a := callAsync(e, "claude-code", "insert", x)
	if c := nextCard(t, e); !slices.Contains(grants(c.Card), chat.GrantAlways) {
		t.Fatalf("Ask, allow Always card: %+v", c.Card.Options)
	}
	// The waits hear of Ask every time before the settings a new call
	// reads do.
	e.svc.MCP.waits.setMode(config.MCPAskEvery)
	if c := cards(t, e, 1)[0]; slices.Contains(grants(c.Card), chat.GrantAlways) {
		t.Fatalf("the card after setMode: %+v", c.Card.Options)
	}
	b := callAsync(e, "claude-code", "insert", x) // reads Ask, allow Always
	callersOf(t, e.svc.MCP.waits, callKeyOf(t, e, x), 2)
	c := cards(t, e, 1)[0]
	if slices.Contains(grants(c.Card), chat.GrantAlways) {
		t.Errorf("the joining call drew Always again: %+v", c.Card.Options)
	}
	// Answer reads the permission live; the settings catch up.
	setAskQuietly(t, e, config.MCPAskEvery)
	if err := e.svc.MCP.Answer(context.Background(), c.ID, c.Version, chat.GrantDeny, ""); err != nil {
		t.Fatal(err)
	}
	if ra, rb := result(t, a), result(t, b); !ra.IsError || !rb.IsError {
		t.Errorf("the calls: %s / %s", ra.Text(), rb.Text())
	}
}

// Don't ask reads no Always, so approvals that can't be read don't stop
// its write; Ask, allow Always needs them and fails.
func TestMCPAskNeverSkipsTheApprovals(t *testing.T) {
	e, pid := mcpEnv(t)
	rename := func(from, to string) {
		t.Helper()
		p, err := e.pm.OpenQuietly(context.Background(), pid)
		if err != nil {
			t.Fatal(err)
		}
		defer p.Release()
		if _, err := store.Do(context.Background(), p.DB.DB, limit.Interactive, func(tx *sql.Tx) (struct{}, error) {
			_, err := tx.Exec(`ALTER TABLE ` + from + ` RENAME TO ` + to)
			return struct{}{}, err
		}); err != nil {
			t.Fatal(err)
		}
	}
	rename("_jenab_approvals", "_jenab_approvals_gone")
	askBefore(t, e, config.MCPAskNever)
	if r := mcpCall(e, "claude-code", "insert", insertRow("2026-11-24")); r.IsError || !strings.Contains(r.Text(), "Inserted 1 row") {
		t.Errorf("Don't ask with unreadable approvals: %s", r.Text())
	}
	askBefore(t, e, config.MCPAskAlways)
	if r := mcpCall(e, "claude-code", "insert", insertRow("2026-11-25")); !r.IsError {
		t.Errorf("Ask, allow Always with unreadable approvals: %s", r.Text())
	}
	rename("_jenab_approvals_gone", "_jenab_approvals")
}
