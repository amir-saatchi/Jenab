package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/amir-saatchi/jenab/internal/config"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/limit"
	"github.com/amir-saatchi/jenab/internal/mcpserver"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/store"
	"github.com/amir-saatchi/jenab/internal/viewrun"
)

// mcpSeedConfigs are the test project's views and page.
var mcpSeedConfigs = []store.ConfigSave{
	{Kind: store.KindView, ID: "prices", Type: "table", Title: "Prices", YAML: `version: 1
id: prices
title: Prices
type: table
query: SELECT day, coin, price FROM prices WHERE (:coin IS NULL OR coin = :coin)
filters:
  - { param: coin, control: select, options: [BTC, ETH] }
default_sort: { field: day, direction: asc }
columns:
  - { field: day, format: date }
  - { field: coin }
  - { field: price, format: currency, format_options: { currency: USD } }
`},
	{Kind: store.KindView, ID: "trend", Type: "chart", Title: "Trend", YAML: `version: 1
id: trend
title: Trend
type: chart
chart_type: line
query: SELECT day, price FROM prices WHERE coin = coalesce(:coin, 'BTC') ORDER BY day
x: { field: day, format: date }
y:
  - { field: price }
`},
	{Kind: store.KindPage, ID: "coins", Title: "Coins", YAML: `version: 1
id: coins
title: Coins
filters:
  - { param: coin, control: select, options: [BTC, ETH] }
rows:
  - [ { view: prices }, { view: trend } ]
`},
}

// seedCoins makes a project with a prices table (made with SQL, not a
// migration), memory, two views and a page.
func seedCoins(t testing.TB, pm *project.Manager, name string) id.Project {
	t.Helper()
	ctx := context.Background()
	pid, err := pm.Create(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	// Quietly, so the tests see whether the MCP calls mark it opened.
	p, err := pm.OpenQuietly(ctx, pid)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Release()
	_, err = store.Do(ctx, p.DB.DB, limit.Interactive, func(tx *sql.Tx) (struct{}, error) {
		for _, s := range []string{
			`CREATE TABLE prices(day TEXT NOT NULL, coin TEXT NOT NULL, price REAL, PRIMARY KEY (day, coin)) WITHOUT ROWID`,
			`INSERT INTO prices VALUES ('2026-11-18', 'BTC', 90000), ('2026-11-19', 'BTC', 91000), ('2026-11-18', 'ETH', 3000), ('2026-11-19', 'ETH', 3100)`,
		} {
			if _, err := tx.Exec(s); err != nil {
				return struct{}{}, err
			}
		}
		return struct{}{}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range mcpSeedConfigs {
		c.Source = id.SourceUser
		if _, err := p.DB.SaveConfig(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := p.DB.UpdateMemory(ctx, store.MemoryEdit{Section: "goals", Content: "Track BTC and ETH prices every day.", Source: id.SourceUser}); err != nil {
		t.Fatal(err)
	}
	return pid
}

// mcpEnv is the app's services with one seeded project, Coins.
func mcpEnv(t *testing.T) (*env, id.Project) {
	t.Helper()
	e := newEnv(t, t.TempDir())
	pid := seedCoins(t, e.pm, "Coins")
	// Other apps may read (Settings › General › Other apps (MCP)).
	if _, _, err := e.settings.update(func(c *config.Settings) error { c.MCP = config.MCPModeRead; return nil }); err != nil {
		t.Fatal(err)
	}
	// A first query starts a query worker, which the guard's 10 s query
	// limit counts; a freshly built test binary can take long to start.
	// Start one now, outside any timing.
	if r := mcpCall(e, "test", "query", `{"sql":"SELECT 1 AS x"}`); r.IsError {
		t.Logf("warm-up query: %s", r.Text())
	}
	return e, pid
}

func mcpCall(e *env, client, tool, args string) mcpserver.ToolResult {
	return e.svc.MCP.Call(context.Background(), client, tool, json.RawMessage(args))
}

// The read tools answer from the app's services, with the agent's limits.
func TestMCPReadTools(t *testing.T) {
	e, pid := mcpEnv(t)
	cases := []struct {
		tool, args string
		want       []string
		isErr      bool
	}{
		{"list_projects", `{}`, []string{"Coins", string(pid)}, false},
		{"list_projects", `{"x":1}`, []string{"Coins"}, false},
		{"project_card", `{}`, []string{"prices"}, false},
		{"project_card", `{"project":"coins"}`, []string{"prices"}, false},
		{"project_card", `{"project":"` + string(pid) + `"}`, []string{"prices"}, false},
		{"query", `{"sql":"SELECT coin, price FROM prices WHERE coin = :c ORDER BY day","params":{"c":"BTC"}}`, []string{"BTC", "90000", "2 rows"}, false},
		{"query", `{"sql":"DELETE FROM prices"}`, []string{"refused"}, true},
		{"query", `{"sql":"SELECT * FROM _jenab_changes"}`, []string{"_jenab_changes"}, true},
		{"describe_table", `{"name":"prices"}`, []string{"day", "coin", "price"}, false},
		{"describe_table", `{"name":"nope"}`, []string{"nope"}, true},
		{"read_memory", `{}`, []string{"## goals", "Track BTC"}, false},
		{"read_memory", `{"section":"goals"}`, []string{"read_memory takes project, not section"}, true},
		{"list_views", `{}`, []string{"prices | table | Prices", "trend | chart"}, false},
		{"list_pages", `{}`, []string{"coins | Coins"}, false},
		{"read_config", `{"id":"prices"}`, []string{"query: SELECT day, coin, price"}, false},
		{"read_page", `{"id":"coins","filters":{"coin":"ETH"}}`, []string{`"page":"coins"`, `"view":"prices"`, `"ETH"`}, false},
		{"read_page", `{"id":"nope"}`, []string{"there is no page nope"}, true},
		{"read_page", `{}`, []string{"read_page needs id"}, true},
		{"search_history", `{"query":"bitcoin"}`, nil, false},
		{"search_history", `{"query":"bitcoin","scope":"chat"}`, []string{"takes no scope"}, true},
		{"query", `{"project":"Nope","sql":"SELECT 1"}`, []string{`there is no project "Nope"`, "Coins"}, true},
		{"query", `{"project":7,"sql":"SELECT 1"}`, []string{"project must be a string"}, true},
		{"query", `[1]`, []string{"must be a JSON object"}, true},
		// Read only refuses writes (SPEC 8.12).
		{"insert", `{"table":"prices","rows":[{"day":"2026-11-20","coin":"BTC","price":1}]}`, []string{"Read only", "Read and change"}, true},
		{"bucket_delete", `{"key":"a"}`, []string{"there is no tool bucket_delete"}, true},
		{"run_command", `{}`, []string{"there is no tool run_command"}, true},
	}
	for _, c := range cases {
		r := mcpCall(e, "test", c.tool, c.args)
		got := r.Text()
		if r.IsError != c.isErr {
			t.Errorf("%s %s: isError %v, want %v: %s", c.tool, c.args, r.IsError, c.isErr, got)
			continue
		}
		for _, w := range c.want {
			if !strings.Contains(got, w) {
				t.Errorf("%s %s: no %q in:\n%s", c.tool, c.args, w, got)
			}
		}
	}
	// The query made no change: the guard holds.
	if r := mcpCall(e, "test", "query", `{"sql":"SELECT count(*) AS n FROM prices"}`); !strings.Contains(r.Text(), "4") {
		t.Errorf("after the refused DELETE: %s", r.Text())
	}
}

// With two projects, a call must say which.
func TestMCPWhichProject(t *testing.T) {
	e, _ := mcpEnv(t)
	seedCoins(t, e.pm, "Coins Two")
	r := mcpCall(e, "test", "project_card", `{}`)
	if !r.IsError || !contains(r.Text(), "say which project", "Coins", "Coins Two") {
		t.Fatalf("no project with two: %s", r.Text())
	}
	if r := mcpCall(e, "test", "list_views", `{"project":"COINS TWO"}`); r.IsError {
		t.Fatalf("by name in another case: %s", r.Text())
	}
}

// read_page gives lower-case JSON, without the fields only the page
// screen uses.
func TestMCPReadPageJSON(t *testing.T) {
	e, _ := mcpEnv(t)
	r := mcpCall(e, "test", "read_page", `{"id":"coins"}`)
	if r.IsError {
		t.Fatal(r.Text())
	}
	txt := strings.TrimPrefix(r.Text(), mcpserver.UntrustedNote)
	var page struct {
		Page    string           `json:"page"`
		Filters []map[string]any `json:"filters"`
		Blocks  []map[string]any `json:"blocks"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(txt)), &page); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, txt)
	}
	if page.Page != "coins" || len(page.Blocks) != 2 || len(page.Filters) != 1 {
		t.Fatalf("page %+v", page)
	}
	if page.Blocks[0]["view"] != "prices" || page.Blocks[1]["view"] != "trend" {
		t.Errorf("blocks out of place: %v / %v", page.Blocks[0]["view"], page.Blocks[1]["view"])
	}
	var keys func(x any)
	keys = func(x any) {
		switch v := x.(type) {
		case map[string]any:
			for k, vv := range v {
				if k != strings.ToLower(k) || pageSkip[k] {
					t.Errorf("key %q in read_page's JSON", k)
				}
				keys(vv)
			}
		case []any:
			for _, vv := range v {
				keys(vv)
			}
		}
	}
	var all any
	json.Unmarshal([]byte(strings.TrimSpace(txt)), &all)
	keys(all)
	if strings.Contains(txt, "{}") {
		t.Errorf("an empty object in read_page's JSON")
	}
	t.Logf("read_page: %d bytes\n%s", len(txt), txt)
}

// read_page keeps the values a filter or a stat holds, even null, ""
// and false, and reports a block it can't write instead of dropping it.
func TestLowerJSONValues(t *testing.T) {
	for _, c := range []struct {
		in   any
		want string
	}{
		{viewrun.Filter{Param: "paid", Control: "checkbox", Value: false}, `{"control":"checkbox","param":"paid","value":false}`},
		{viewrun.Filter{Param: "note", Control: "text", Value: ""}, `{"control":"text","param":"note","value":""}`},
		{viewrun.Filter{Param: "day", Control: "date", Value: nil}, `{"control":"date","param":"day","value":null}`},
		{viewrun.Stat{Value: 0, Format: "number"}, `{"format":"number","value":0}`},
		{viewrun.Stat{Value: 3, Change: -1.5}, `{"change":-1.5,"value":3}`},
	} {
		x, err := lowerJSON(c.in)
		if err != nil {
			t.Fatal(err)
		}
		got, _ := json.Marshal(x)
		if string(got) != c.want {
			t.Errorf("%+v: %s, want %s", c.in, got, c.want)
		}
	}
	if _, err := lowerJSON(viewrun.Stat{Value: math.Inf(1)}); err == nil {
		t.Error("an infinity was dropped, not reported")
	}
}

func TestSnake(t *testing.T) {
	for in, want := range map[string]string{"PageSize": "page_size", "XAxis": "x_axis", "View": "view", "ID": "id",
		"RowCount": "row_count", "HTTPStatus": "http_status", "already_snake": "already_snake"} {
		if got := snake(in); got != want {
			t.Errorf("snake(%q) = %q, want %q", in, got, want)
		}
	}
}

// A large query result is stored as a ref, as the agent's are, and
// read_ref reads on; its result is marked untrusted, as the agent marks it.
func TestMCPLargeResultRef(t *testing.T) {
	e, _ := mcpEnv(t)
	r := mcpCall(e, "mcp-test", "query", `{"sql":"WITH RECURSIVE c(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM c LIMIT 3000) SELECT i, printf('row %05d', i) AS label FROM c"}`)
	txt := r.Text()
	if r.IsError || !strings.Contains(txt, "ref: cache/tool/mcp-mcp-test/") {
		t.Fatalf("no ref: %s", txt[:min(400, len(txt))])
	}
	ref := txt[strings.Index(txt, "ref: ")+5:]
	ref = ref[:strings.IndexAny(ref, "]\n")]
	rr := mcpCall(e, "mcp-test", "read_ref", fmt.Sprintf(`{"ref":%q,"offset":20000}`, ref))
	if rr.IsError || !strings.HasPrefix(rr.Text(), mcpserver.UntrustedNote) || rr.Meta[mcpserver.UntrustedMeta] != true {
		t.Fatalf("read_ref: %v %s", rr.Meta, rr.Text()[:min(400, len(rr.Text()))])
	}
	if sr := mcpCall(e, "mcp-test", "search_ref", fmt.Sprintf(`{"ref":%q,"query":"row 02999"}`, ref)); sr.IsError || !strings.Contains(sr.Text(), "row 02999") {
		t.Fatalf("search_ref: %s", sr.Text()[:min(400, len(sr.Text()))])
	}
	t.Logf("query preview: %d bytes; read_ref: %d bytes", len(txt), len(rr.Text()))
}

// Every result of a project's data carries _meta jenab/untrusted; the ones
// that hold rows, messages, memory or outside text also start with the
// note. list_projects and errors carry no mark.
func TestMCPMarks(t *testing.T) {
	e, _ := mcpEnv(t)
	for _, c := range []struct{ tool, args string }{
		{"project_card", `{}`}, {"read_memory", `{}`}, {"list_views", `{}`}, {"list_pages", `{}`},
		{"read_page", `{"id":"coins"}`}, {"query", `{"sql":"SELECT coin FROM prices"}`},
		{"describe_table", `{"name":"prices"}`}, {"read_config", `{"id":"prices"}`}, {"search_history", `{"query":"bitcoin"}`},
	} {
		r := mcpCall(e, "test", c.tool, c.args)
		if r.IsError || r.Meta[mcpserver.UntrustedMeta] != true {
			t.Errorf("%s: isError %v, meta %v", c.tool, r.IsError, r.Meta)
		}
		if got, want := strings.HasPrefix(r.Text(), mcpserver.UntrustedNote), mcpserver.Noted(c.tool); got != want {
			t.Errorf("%s: note %v, want %v", c.tool, got, want)
		}
	}
	if r := mcpCall(e, "test", "list_projects", `{}`); r.Meta != nil || strings.HasPrefix(r.Text(), mcpserver.UntrustedNote) {
		t.Errorf("list_projects is marked: %v", r.Meta)
	}
	if r := mcpCall(e, "test", "read_page", `{"id":"nope"}`); r.Meta != nil {
		t.Errorf("an error is marked: %v", r.Meta)
	}
}

// The calls change nothing in the project: no change, no config or
// memory revision; and they don't mark it opened: the recent list keeps
// its order, and the UI hears no activity.
func TestMCPReadsOnly(t *testing.T) {
	e, pid := mcpEnv(t)
	ctx := context.Background()
	p, err := e.pm.OpenQuietly(ctx, pid)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Release()
	count := func() string {
		s, err := store.Do(ctx, p.DB.DB, limit.Interactive, func(tx *sql.Tx) (string, error) {
			var out []string
			for _, q := range []string{`SELECT count(*) FROM _jenab_changes`,
				`SELECT count(*) FROM _jenab_views`, `SELECT count(*) FROM _jenab_pages`, `SELECT count(*) FROM _jenab_memory`} {
				var n int
				if err := tx.QueryRow(q).Scan(&n); err != nil {
					return "", fmt.Errorf("%s: %w", q, err)
				}
				out = append(out, fmt.Sprint(n))
			}
			return strings.Join(out, " "), nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	before := count()
	opened := func() time.Time {
		entry, err := e.reg.Project(ctx, pid)
		if err != nil {
			t.Fatal(err)
		}
		return entry.LastOpened
	}
	activity := func() int {
		n := 0
		for _, name := range e.sink.names() {
			if name == EventActivity {
				n++
			}
		}
		return n
	}
	// A known open time, long past, so a touch shows without waiting for
	// the clock to move.
	if err := e.reg.TouchProject(ctx, pid, time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	lastBefore, actBefore := opened(), activity()
	for _, c := range []struct{ tool, args string }{
		{"project_card", `{}`}, {"read_memory", `{}`}, {"list_views", `{}`}, {"list_pages", `{}`},
		{"read_page", `{"id":"coins"}`}, {"query", `{"sql":"SELECT coin FROM prices"}`},
		{"describe_table", `{"name":"prices"}`}, {"read_config", `{"id":"prices"}`}, {"search_history", `{"query":"bitcoin"}`},
	} {
		mcpCall(e, "test", c.tool, c.args)
	}
	if after := count(); after != before {
		t.Fatalf("changes, views, pages, memory: %s before, %s after", before, after)
	}
	if last := opened(); !last.Equal(lastBefore) {
		t.Errorf("the open time moved: %v to %v", lastBefore, last)
	}
	if n := activity(); n != actBefore {
		t.Errorf("%d activity events, want %d", n, actBefore)
	}
	// The user's own Open marks it.
	up, err := e.pm.Open(ctx, pid)
	if err != nil {
		t.Fatal(err)
	}
	up.Release()
	if !opened().After(lastBefore) || activity() != actBefore+1 {
		t.Errorf("the user's Open didn't mark it: %v, %d events", opened(), activity())
	}
}

// The Settings screen hears why other apps can't reach Jenab.
func TestMCPStatus(t *testing.T) {
	e, _ := mcpEnv(t)
	ctx := context.Background()
	if st, err := e.svc.Settings.MCPStatus(ctx); err != nil || st != "" {
		t.Fatalf("with no host: %q %v", st, err)
	}
	var fail error = errors.New("the pipe's name is taken")
	e.svc.Settings.SetMCPStatus(func() error { return fail })
	if st, _ := e.svc.Settings.MCPStatus(ctx); st != "the pipe's name is taken" {
		t.Fatalf("status %q", st)
	}
	fail = nil
	if st, _ := e.svc.Settings.MCPStatus(ctx); st != "" {
		t.Fatalf("status %q once it listens", st)
	}
}

// slowSQL runs until it is stopped, or the guard's query limit ends it.
const slowSQL = `WITH RECURSIVE c(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM c) SELECT count(*) AS n FROM c`

// mcpLive is the app's channel served by Host, as cmd/desktop serves it,
// and a bridge with the SDK's own client on its stdio, as Claude Code.
type mcpLive struct {
	host           *mcpserver.Host
	cs             *mcp.ClientSession
	in             *io.PipeWriter // the bridge's stdin
	out            *io.PipeReader // the bridge's stdout
	started, ended chan time.Time
	done           chan string // the bridge's end
	log            *slog.Logger
	root           string // the channel's folder
}

// chanRoot is the channel's folder: on macOS and Linux a short one, as a
// socket's path must fit sun_path (104 bytes on macOS).
func chanRoot(t *testing.T, e *env) string {
	if runtime.GOOS == "windows" {
		return e.root
	}
	dir, err := os.MkdirTemp("/tmp", "jm")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

func startMCPLive(t *testing.T, e *env) *mcpLive {
	t.Helper()
	l := &mcpLive{started: make(chan time.Time, 8), ended: make(chan time.Time, 8)}
	e.svc.MCP.onStart = func(_, tool string) {
		if tool == "query" {
			l.started <- time.Now()
		}
	}
	e.svc.MCP.onEnd = func(_, tool string) {
		if tool == "query" {
			l.ended <- time.Now()
		}
	}
	log := slog.New(slog.DiscardHandler)
	if os.Getenv("JENAB_TEST_VERBOSE") != "" {
		log = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug}))
	}
	l.root = chanRoot(t, e)
	l.host = mcpserver.NewHost(l.root, e.svc.MCP.Call, log)
	l.host.Set(true)
	if err := l.host.Err(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(l.host.Close)
	l.log = log
	l.connect(t, e, nil)
	return l
}

// connect starts a new bridge, with settingOff, and connects a new client.
func (l *mcpLive) connect(t *testing.T, e *env, settingOff func() bool) {
	t.Helper()
	log := l.log
	l.done = make(chan string, 1)
	done := l.done
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	go func() {
		why := mcpserver.RunBridge(context.Background(), mcpserver.BridgeOptions{In: inR, Out: outW, Log: log,
			Dialer: mcpserver.NewDialer(l.root), SettingOff: settingOff, EndGrace: 200 * time.Millisecond, CallTimeout: time.Minute})
		outW.Close()
		inR.Close()
		done <- why
	}()
	c := mcp.NewClient(&mcp.Implementation{Name: "Claude Code", Version: "test"}, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cs, err := c.Connect(ctx, &mcp.IOTransport{Reader: outR, Writer: inW}, nil)
	if err != nil {
		t.Fatal(err)
	}
	l.cs, l.in, l.out = cs, inW, outR
	t.Cleanup(func() { cs.Close() })
}

// waitDone waits for the bridge to end, for why.
func (l *mcpLive) waitDone(t *testing.T, why string) {
	t.Helper()
	select {
	case got := <-l.done:
		if got != why {
			t.Fatalf("the bridge ended: %s, want %s", got, why)
		}
	case <-time.After(20 * time.Second):
		t.Fatalf("the bridge didn't end (%s)", why)
	}
}

func (l *mcpLive) call(ctx context.Context, tool string, args any) (*mcp.CallToolResult, error) {
	return l.cs.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
}

func resultText(r *mcp.CallToolResult) string {
	if r == nil || len(r.Content) == 0 {
		return ""
	}
	if tc, ok := r.Content[0].(*mcp.TextContent); ok {
		return tc.Text
	}
	return ""
}

// waitStart waits for a query to start in the app.
func (l *mcpLive) waitStart(t *testing.T) time.Time {
	t.Helper()
	select {
	case at := <-l.started:
		return at
	case <-time.After(20 * time.Second):
		t.Fatal("the query didn't start")
	}
	return time.Time{}
}

// endedSoon checks that the app's query ended within 5 s of from, well
// before the guard's 10 s limit, so the cancel stopped it.
func (l *mcpLive) endedSoon(t *testing.T, from time.Time) {
	t.Helper()
	select {
	case at := <-l.ended:
		took := at.Sub(from)
		if took > 5*time.Second {
			t.Fatalf("the query ran %v after its client stopped it", took)
		}
		t.Logf("the app's query ended %v after the client stopped it", took.Round(time.Millisecond))
	case <-time.After(20 * time.Second):
		t.Fatal("the app's query didn't end")
	}
}

// Claude Code's calls go through the SDK client, the bridge, the pipe and
// Host to the app's services, and come back with their marks.
func TestMCPLive(t *testing.T) {
	e, _ := mcpEnv(t)
	l := startMCPLive(t, e)
	ctx := context.Background()
	tools, err := l.cs.ListTools(ctx, nil)
	if err != nil || len(tools.Tools) != len(mcpserver.ToolList()) {
		t.Fatalf("tools/list: %v %v", err, tools)
	}
	for _, tl := range tools.Tools {
		if a := tl.Annotations; a == nil || a.ReadOnlyHint == mcpserver.IsWrite(tl.Name) || a.OpenWorldHint == nil || *a.OpenWorldHint {
			t.Errorf("%s: annotations %+v", tl.Name, a)
		}
	}
	r, err := l.call(ctx, "query", map[string]any{"sql": "SELECT coin FROM prices WHERE coin = 'ETH' LIMIT 1"})
	if err != nil || r.IsError || !strings.Contains(resultText(r), "ETH") || r.Meta[mcpserver.UntrustedMeta] != true {
		t.Fatalf("query: %v %+v %s", err, r, resultText(r))
	}
	r, err = l.call(ctx, "list_projects", map[string]any{})
	if err != nil || r.IsError || !strings.Contains(resultText(r), "Coins") || r.Meta[mcpserver.UntrustedMeta] != nil {
		t.Fatalf("list_projects: %v %+v", err, r)
	}
	// The setting off: the pipe is gone, and the running bridge ends, as
	// it does when the app quits.
	setMCP := func(mode string) {
		t.Helper()
		if _, _, err := e.settings.update(func(c *config.Settings) error { c.MCP = mode; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	setMCP(config.MCPModeOff)
	l.host.Set(false)
	l.waitDone(t, mcpserver.ExitAppGone)
	// A bridge started while it is off says how to turn it on.
	l.connect(t, e, func() bool { return !e.settings.Get().MCPOn() })
	r, err = l.call(ctx, "list_projects", map[string]any{})
	if err != nil || !r.IsError || resultText(r) != mcpserver.SettingOffText {
		t.Fatalf("with the setting off: %v %s", err, resultText(r))
	}
	// Turned on, that same bridge finds the app. The old pipe instance
	// may still be closing; the host tries again until it listens.
	setMCP(config.MCPModeRead)
	l.host.Set(true)
	select {
	case <-l.host.Ready():
	case <-time.After(20 * time.Second):
		t.Fatalf("the host didn't listen again: %v", l.host.Err())
	}
	if err := l.host.Err(); err != nil {
		t.Fatalf("listening, with an error: %v", err)
	}
	r, err = l.call(ctx, "list_projects", map[string]any{})
	if err != nil || r.IsError {
		t.Fatalf("with the setting on again: %v %s", err, resultText(r))
	}
}

// A real slow query stops in the app when Claude Code cancels the call
// (notifications/cancelled).
func TestMCPLiveCancel(t *testing.T) {
	e, _ := mcpEnv(t)
	l := startMCPLive(t, e)
	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() {
		_, err := l.call(ctx, "query", map[string]any{"sql": slowSQL})
		errc <- err
	}()
	// The cancel may land before the query reaches its worker or while it
	// runs; either way it must stop well before the guard's 10 s limit.
	l.waitStart(t)
	from := time.Now()
	cancel()
	l.endedSoon(t, from)
	if err := <-errc; !errors.Is(err, context.Canceled) {
		t.Logf("the cancelled call returned %v", err)
	}
	// The session goes on.
	r, err := l.call(context.Background(), "list_projects", map[string]any{})
	if err != nil || r.IsError {
		t.Fatalf("after the cancel: %v %s", err, resultText(r))
	}
}

// A real slow query stops in the app when Claude Code goes away.
func TestMCPLiveDisconnect(t *testing.T) {
	e, _ := mcpEnv(t)
	l := startMCPLive(t, e)
	go l.call(context.Background(), "query", map[string]any{"sql": slowSQL})
	l.waitStart(t)
	// The client's process ends: both pipes close. (The SDK client's own
	// Close waits for its calls, so it can't stand in.)
	from := time.Now()
	l.in.Close()
	l.out.Close()
	l.endedSoon(t, from)
	select {
	case why := <-l.done:
		if why != mcpserver.ExitStdin {
			t.Fatalf("the bridge ended: %s", why)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the bridge didn't end")
	}

}

func contains(s string, subs ...string) bool {
	for _, sub := range subs {
		if !strings.Contains(s, sub) {
			return false
		}
	}
	return true
}

// Without settings, a result gets the default preview size, not 0, which
// would store every result as a ref.
func TestMCPPreviewDefault(t *testing.T) {
	s := &MCPService{}
	if got, want := s.previewTokens(), config.Defaults().Context.ToolPreviewTokens; got != want || got <= 0 {
		t.Fatalf("previewTokens = %d, want %d", got, want)
	}
}
