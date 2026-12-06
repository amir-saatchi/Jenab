package mcpserver

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/app"
	"github.com/amir-saatchi/jenab/internal/config"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/limit"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/sqlworker"
	"github.com/amir-saatchi/jenab/internal/store"
)

// env is a scratch data root with one seeded project, and the app's
// services on it.
type env struct {
	root  string
	pm    *project.Manager
	tools *Tools
	pid   id.Project
}

func newEnv(t testing.TB) *env {
	t.Helper()
	ctx := context.Background()
	root := t.TempDir()
	reg, err := store.OpenRegistry(ctx, filepath.Join(root, "registry.db"))
	if err != nil {
		t.Fatal(err)
	}
	paths := config.Paths{Root: root, Settings: filepath.Join(root, "config.yaml"), Registry: filepath.Join(root, "registry.db"),
		Logs: filepath.Join(root, "logs")}.WithDataFolder(filepath.Join(root, "data"))
	pm := project.NewManager(project.Deps{Paths: paths, Registry: reg})
	t.Cleanup(func() {
		pm.CloseAll(context.Background())
		reg.Close()
	})
	b := app.NewServices(app.Services{Projects: pm, Registry: reg})
	e := &env{root: root, pm: pm, tools: NewTools(Deps{Projects: pm, Views: b.Views})}
	e.pid = Seed(t, pm, "Coins")
	// A first query starts a query worker, which the guard's 10 s query
	// limit counts; a freshly built test binary can take long to start
	// (SPIKE-049's one flaky run). Start one now, outside any timing.
	if r := e.call(t, "test", "query", `{"sql":"SELECT 1 AS x"}`, false); r.IsError {
		t.Logf("warm-up query: %s", text(r))
	}
	return e
}

// Seed makes a project with a prices table, memory, two views and a page.
func Seed(t testing.TB, pm *project.Manager, name string) id.Project {
	t.Helper()
	ctx := context.Background()
	pid, err := pm.Create(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	if err := SeedProject(ctx, pm, pid); err != nil {
		t.Fatal(err)
	}
	return pid
}

func (e *env) call(t testing.TB, client, tool, args string, writes bool) ToolResult {
	t.Helper()
	return e.tools.Call(context.Background(), client, tool, json.RawMessage(args), writes)
}

func text(r ToolResult) string { return r.Content[0].Text }

// The read tools answer from the app's services, with the agent's limits.
func TestReadTools(t *testing.T) {
	e := newEnv(t)
	cases := []struct {
		tool, args string
		want       []string
		isErr      bool
	}{
		{"list_projects", `{}`, []string{"Coins", string(e.pid)}, false},
		{"project_card", `{}`, []string{"prices"}, false},
		{"project_card", `{"project":"coins"}`, []string{"prices"}, false},
		{"query", `{"sql":"SELECT coin, price FROM prices WHERE coin = :c ORDER BY day","params":{"c":"BTC"}}`, []string{"BTC | 90000", "(2 rows)"}, false},
		{"query", `{"sql":"DELETE FROM prices"}`, []string{"refused"}, true},
		{"query", `{"sql":"SELECT * FROM _jenab_changes"}`, []string{"_jenab_changes"}, true},
		{"describe_table", `{"name":"prices"}`, []string{"day", "coin", "price"}, false},
		{"describe_table", `{"name":"nope"}`, []string{"nope"}, true},
		{"read_memory", `{}`, []string{"## goals", "Track BTC"}, false},
		{"list_views", `{}`, []string{"prices | table | Prices", "trend | chart"}, false},
		{"list_pages", `{}`, []string{"coins | Coins"}, false},
		{"read_config", `{"id":"prices"}`, []string{"query: SELECT day, coin, price"}, false},
		{"read_page", `{"id":"coins","filters":{"coin":"ETH"}}`, []string{`"page":"coins"`, `"View":"prices"`, `"ETH"`}, false},
		{"read_page", `{"id":"nope"}`, []string{"no page nope"}, true},
		{"search_history", `{"query":"bitcoin"}`, []string{""}, false},
		{"query", `{"project":"Nope","sql":"SELECT 1"}`, []string{`no project "Nope"`, "Coins"}, true},
		{"insert", `{"table":"prices","rows":[{"day":"2026-11-20","coin":"BTC","price":1}]}`, []string{"is off"}, true},
	}
	for _, c := range cases {
		r := e.call(t, "test", c.tool, c.args, false)
		got := text(r)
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
}

// A large query result is stored as a ref, as the agent's are, and
// read_ref reads on; its result is marked untrusted, as the agent marks it.
func TestLargeResultRef(t *testing.T) {
	e := newEnv(t)
	r := e.call(t, "test", "query", `{"sql":"WITH RECURSIVE c(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM c LIMIT 3000) SELECT i, printf('row %05d', i) AS label FROM c"}`, false)
	if r.IsError || !strings.Contains(text(r), "ref: cache/tool/mcp-test/") {
		t.Fatalf("no ref: %s", text(r)[:min(300, len(text(r)))])
	}
	ref := text(r)[strings.Index(text(r), "ref: ")+5:]
	ref = ref[:strings.IndexAny(ref, "]\n")]
	rr := e.call(t, "test", "read_ref", fmt.Sprintf(`{"ref":%q,"offset":20000}`, ref), false)
	if rr.IsError || !strings.HasPrefix(text(rr), untrustedNote) || rr.Meta["jenab/untrusted"] != true {
		t.Fatalf("read_ref: %v %s", rr.Meta, text(rr)[:min(300, len(text(rr)))])
	}
	t.Logf("query preview: %d bytes; read_ref: %d bytes", len(text(r)), len(text(rr)))
}

// Every result of a project's data carries _meta jenab/untrusted; the ones
// that hold rows, messages, memory or file text also start with the note.
func TestMarks(t *testing.T) {
	e := newEnv(t)
	for _, c := range []struct{ tool, args string }{
		{"project_card", `{}`}, {"read_memory", `{}`}, {"list_views", `{}`}, {"list_pages", `{}`},
		{"read_page", `{"id":"coins"}`}, {"query", `{"sql":"SELECT coin FROM prices"}`},
		{"describe_table", `{"name":"prices"}`}, {"read_config", `{"id":"prices"}`}, {"search_history", `{"query":"bitcoin"}`},
	} {
		r := e.call(t, "test", c.tool, c.args, false)
		if r.IsError || r.Meta["jenab/untrusted"] != true {
			t.Errorf("%s: isError %v, meta %v", c.tool, r.IsError, r.Meta)
		}
		if got, want := strings.HasPrefix(text(r), untrustedNote), noted[c.tool]; got != want {
			t.Errorf("%s: note %v, want %v", c.tool, got, want)
		}
	}
	if r := e.call(t, "test", "list_projects", `{}`, false); r.Meta != nil || strings.HasPrefix(text(r), untrustedNote) {
		t.Errorf("list_projects is marked: %v", r.Meta)
	}
	if r := e.call(t, "test", "read_page", `{"id":"nope"}`, false); r.Meta != nil {
		t.Errorf("an error is marked: %v", r.Meta)
	}
}

// A listener closed without Serve leaves no pipe instance: a bridge finds
// no app.
func TestPipeCloseWithoutServe(t *testing.T) {
	root := t.TempDir()
	l, err := ListenPipe(root)
	if err != nil {
		t.Fatal(err)
	}
	l.Close()
	notRunning(t, &PipeDialer{Root: root})
	// And the name is free again.
	l, err = ListenPipe(root)
	if err != nil {
		t.Fatal(err)
	}
	l.Close()
}

// A write goes through the store with the change log: its source is
// mcp:<client>, and the app's undo by change ID reverts it (SPEC 2.5,
// 2.6). Nothing here asks the user: that is the build's approval card.
func TestInsertWrite(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	r := e.call(t, ClientName("Claude Code"), "insert", `{"table":"prices","rows":[{"day":"2026-11-20","coin":"BTC","price":92000}]}`, true)
	if r.IsError {
		t.Fatal(text(r))
	}
	p, err := e.pm.Open(ctx, e.pid)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Release()
	type entry struct{ id, source, target, op string }
	ent, err := store.Do(ctx, p.DB.DB, limit.Interactive, func(tx *sql.Tx) (entry, error) {
		var x entry
		err := tx.QueryRow(`SELECT id, source, target, op FROM _jenab_changes ORDER BY rowid DESC LIMIT 1`).Scan(&x.id, &x.source, &x.target, &x.op)
		return x, err
	})
	if err != nil {
		t.Fatal(err)
	}
	if ent.source != "mcp:claude-code" || ent.target != "table:prices" || ent.op != "insert" {
		t.Fatalf("change log entry %+v", ent)
	}
	res, err := p.DB.UndoChange(ctx, id.Change(ent.id), store.UndoOptions{})
	if err != nil {
		t.Fatal(err)
	}
	n := e.call(t, "test", "query", `{"sql":"SELECT count(*) AS n FROM prices WHERE day = '2026-11-20'"}`, false)
	if !strings.Contains(text(n), "\n0\n") {
		t.Fatalf("after undo: %s (undo %+v)", text(n), res)
	}
	t.Logf("insert: %s; change %s source %s; undo reverted %v", text(r), ent.id, ent.source, res.Reverted)
}

// serveApp serves e's tools on a channel: "pipe" or "tcp". stop ends it as
// the app's quit does.
func serveApp(t testing.TB, e *env, kind string) (d Dialer, stop func()) {
	t.Helper()
	return serveAppWith(t, e, kind, nil)
}

// serveAppWith is serveApp with the Server set up by set.
func serveAppWith(t testing.TB, e *env, kind string, set func(*Server)) (d Dialer, stop func()) {
	t.Helper()
	var l Listener
	var tok string
	var err error
	switch kind {
	case "pipe":
		l, err = ListenPipe(e.root)
		d = &PipeDialer{Root: e.root}
	case "tcp":
		l, tok, err = ListenTCP(e.root)
		d = &TCPDialer{Root: e.root}
	}
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Tools: e.tools, Token: tok, Log: discard()}
	if set != nil {
		set(s)
	}
	done := make(chan struct{})
	go func() { s.Serve(context.Background(), l); close(done) }()
	stopped := false
	stop = func() {
		if stopped {
			return
		}
		stopped = true
		s.Close()
		l.Close()
		<-done
	}
	t.Cleanup(stop)
	return d, stop
}

// Both channels carry calls; the numbers are one call's time, without
// the stdio side; a restarted app answers the next call.
func TestChannels(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []string{"pipe", "tcp"} {
		t.Run(kind, func(t *testing.T) {
			e := newEnv(t)
			d, stop := serveApp(t, e, kind)
			for _, c := range []struct{ tool, args string }{{"list_projects", `{}`}, {"query", `{"sql":"SELECT coin, price FROM prices"}`}} {
				const n = 200
				ts := make([]time.Duration, n)
				for i := range ts {
					start := time.Now()
					r, err := Roundtrip(ctx, d, Envelope{Op: "call", Client: "bench", Tool: c.tool, Args: json.RawMessage(c.args)})
					ts[i] = time.Since(start)
					if err != nil || r.Result == nil || r.Result.IsError {
						t.Fatalf("%s call %d: %v %+v %s", c.tool, i, err, r, resultText(r))
					}
				}
				slices.Sort(ts)
				t.Logf("%s %s: median %v, p95 %v, max %v over %d calls", kind, c.tool, ts[n/2], ts[n*95/100], ts[n-1], n)
			}
			stop()
			if _, err := Roundtrip(ctx, d, Envelope{Op: "call", Tool: "list_projects"}); !errors.Is(err, ErrNotRunning) {
				t.Fatalf("after the app quit: %v, want ErrNotRunning", err)
			}
			d2, _ := serveApp(t, e, kind)
			_ = d2
			if r, err := Roundtrip(ctx, d, Envelope{Op: "call", Tool: "list_projects"}); err != nil || r.Result.IsError {
				t.Fatalf("after the app restarted, the old dialer: %v %+v", err, r)
			}
		})
	}
}

// The TCP channel refuses a request without the right token.
func TestTCPToken(t *testing.T) {
	e := newEnv(t)
	d, _ := serveApp(t, e, "tcp")
	bad := &badToken{d: d.(*TCPDialer)}
	r, err := Roundtrip(context.Background(), bad, Envelope{Op: "call", Tool: "list_projects"})
	if err != nil || r.Result != nil || !strings.Contains(r.Error, "refused") {
		t.Fatalf("no token: %v %+v", err, r)
	}
}

// badToken dials the app but sends a wrong token.
type badToken struct{ d *TCPDialer }

func (b *badToken) Dial(ctx context.Context) (Conn, error) {
	c, err := b.d.Dial(ctx)
	if err != nil {
		return nil, err
	}
	return badConn{c.(tcpConn)}, nil
}
func (b *badToken) Name() string { return "bad" }

type badConn struct{ tcpConn }

func (badConn) Token() string { return "not-the-token" }

// mcpClient speaks to RunBridge over pipes, as Claude Code does over the
// process's stdio.
type mcpClient struct {
	t     testing.TB
	in    *io.PipeWriter
	out   *bufio.Reader
	next  int
	done  chan string
	watch chan bool // the bridge's watch opened (true) or ended
}

func startBridge(t testing.TB, d Dialer, stay bool) *mcpClient {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	c := &mcpClient{t: t, in: inW, out: bufio.NewReader(outR), done: make(chan string, 1), watch: make(chan bool, 64)}
	go func() {
		why := RunBridge(context.Background(), BridgeOptions{In: inR, Out: outW, Dialer: d, StayWhenAppGoes: stay, Log: discard(),
			WatchRetry: 50 * time.Millisecond, CallTimeout: wait, OnWatch: func(open bool) { c.watch <- open }})
		outW.Close()
		c.done <- why
	}()
	return c
}

func (c *mcpClient) send(method string, params any) map[string]any {
	c.t.Helper()
	c.next++
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": c.next, "method": method, "params": params})
	if _, err := c.in.Write(append(b, '\n')); err != nil {
		c.t.Fatal(err)
	}
	line, err := c.out.ReadBytes('\n')
	if err != nil {
		c.t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(line, &m); err != nil {
		c.t.Fatalf("not JSON on stdout: %q", line)
	}
	return m
}

func (c *mcpClient) notify(method string) {
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": method})
	c.in.Write(append(b, '\n'))
}

func (c *mcpClient) callText(tool string, args any) (string, bool) {
	c.t.Helper()
	m := c.send("tools/call", map[string]any{"name": tool, "arguments": args})
	res, _ := m["result"].(map[string]any)
	if res == nil {
		c.t.Fatalf("no result: %v", m)
	}
	content := res["content"].([]any)[0].(map[string]any)
	isErr, _ := res["isError"].(bool)
	return content["text"].(string), isErr
}

func (c *mcpClient) initialize() {
	c.t.Helper()
	m := c.send("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "Claude Code", "version": "test"}})
	if m["result"].(map[string]any)["protocolVersion"] != "2025-06-18" {
		c.t.Fatalf("initialize: %v", m)
	}
	c.notify("notifications/initialized")
}

// wait is how long a test waits for something that takes milliseconds:
// long enough for a loaded machine.
const wait = 20 * time.Second

// waitWatch waits for the bridge's watch to open (true) or end.
func (c *mcpClient) waitWatch(open bool) {
	c.t.Helper()
	deadline := time.After(wait)
	for {
		select {
		case got := <-c.watch:
			if got == open {
				return
			}
		case <-deadline:
			c.t.Fatalf("the bridge's watch didn't %s", map[bool]string{true: "open", false: "end"}[open])
		}
	}
}

// waitDone waits for the bridge to end, for why.
func (c *mcpClient) waitDone(why string) {
	c.t.Helper()
	select {
	case got := <-c.done:
		if got != why {
			c.t.Fatalf("the bridge ended: %s, want %s", got, why)
		}
	case <-time.After(wait):
		c.t.Fatalf("the bridge didn't end (%s)", why)
	}
}

// raw writes one line to the bridge's stdin.
func (c *mcpClient) raw(s string) {
	c.t.Helper()
	if _, err := c.in.Write([]byte(s + "\n")); err != nil {
		c.t.Fatal(err)
	}
}

// read reads one message from the bridge's stdout.
func (c *mcpClient) read() map[string]any {
	c.t.Helper()
	line, err := c.out.ReadBytes('\n')
	if err != nil {
		c.t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(line, &m); err != nil {
		c.t.Fatalf("not JSON on stdout: %q", line)
	}
	return m
}

// notRunning checks that no app answers on d: after an app's stop, no pipe
// instance or port is left behind.
func notRunning(t testing.TB, d Dialer) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	if _, err := Roundtrip(ctx, d, Envelope{Op: "call", Tool: "list_projects"}); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("after the app quit: %v, want ErrNotRunning", err)
	}
}

func dialerFor(kind, root string) Dialer {
	if kind == "tcp" {
		return &TCPDialer{Root: root}
	}
	return &PipeDialer{Root: root}
}

// The bridge, end to end: initialize and tools/list work without the app,
// a call says the app isn't running, then works once it is; when the app
// quits the bridge exits, or with StayWhenAppGoes keeps going; closing
// stdin ends it.
func TestBridge(t *testing.T) {
	for _, kind := range []string{"pipe", "tcp"} {
		t.Run(kind, func(t *testing.T) {
			e := newEnv(t)
			d := dialerFor(kind, e.root)
			c := startBridge(t, d, false)
			c.initialize()
			tools := c.send("tools/list", map[string]any{})["result"].(map[string]any)["tools"].([]any)
			if len(tools) != len(ToolList(false)) {
				t.Fatalf("%d tools without the app", len(tools))
			}
			if txt, isErr := c.callText("list_projects", map[string]any{}); !isErr || txt != NotRunningText {
				t.Fatalf("without the app: %v %q", isErr, txt)
			}
			_, stop := serveApp(t, e, kind)
			const n = 100
			ts := make([]time.Duration, n)
			for i := range ts {
				start := time.Now()
				txt, isErr := c.callText("query", map[string]any{"sql": "SELECT coin, price FROM prices"})
				ts[i] = time.Since(start)
				if isErr || !strings.Contains(txt, "BTC") {
					t.Fatalf("query: %v %s", isErr, txt)
				}
			}
			slices.Sort(ts)
			t.Logf("bridge %s query: median %v, p95 %v over %d calls", kind, ts[n/2], ts[n*95/100], n)
			if m := c.send("tools/call", map[string]any{"name": "nope"}); m["error"] == nil {
				t.Fatalf("unknown tool: %v", m)
			}
			stop()
			c.waitDone(ExitAppGone)
			notRunning(t, d)

			// Staying: the app quits and comes back.
			c = startBridge(t, d, true)
			c.initialize()
			_, stop = serveApp(t, e, kind)
			if _, isErr := c.callText("list_projects", map[string]any{}); isErr {
				t.Fatal("first call")
			}
			c.waitWatch(true)
			stop()
			c.waitWatch(false)
			if txt, _ := c.callText("list_projects", map[string]any{}); txt != NotRunningText {
				t.Fatalf("app gone: %q", txt)
			}
			serveApp(t, e, kind)
			if txt, isErr := c.callText("list_projects", map[string]any{}); isErr {
				t.Fatalf("app back: %q", txt)
			}
			c.in.Close()
			c.waitDone(ExitStdin)
		})
	}
}

// A bridge started while the app is closed, and never called, still sees
// the app open and quit, and exits.
func TestBridgeBeforeApp(t *testing.T) {
	for _, kind := range []string{"pipe", "tcp"} {
		t.Run(kind, func(t *testing.T) {
			e := newEnv(t)
			c := startBridge(t, dialerFor(kind, e.root), false)
			c.initialize()
			_, stop := serveApp(t, e, kind)
			c.waitWatch(true)
			stop()
			c.waitDone(ExitAppGone)
		})
	}
}

// A client that writes its request and closes stdin still gets the answer
// (printf '<request>' | jenab mcp).
func TestBridgeStdinEOF(t *testing.T) {
	e := newEnv(t)
	serveApp(t, e, "pipe")
	c := startBridge(t, dialerFor("pipe", e.root), false)
	c.raw(`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"query","arguments":{"sql":"SELECT coin FROM prices"}}}`)
	c.in.Close()
	m := c.read()
	if m["id"] != float64(7) || !strings.Contains(fmt.Sprint(m["result"]), "BTC") {
		t.Fatalf("answer: %v", m)
	}
	c.waitDone(ExitStdin)
}

// slowSQL runs until something stops it: the guard's 10 s limit, or a
// cancel.
const slowSQL = `{"sql":"WITH RECURSIVE c(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM c) SELECT count(*) AS n FROM c"}`

// cancelEnv serves e's projects with tools that tell started and ended
// when a query starts and ends in the app.
func cancelEnv(t *testing.T, kind string) (e *env, d Dialer, started, ended chan time.Time) {
	e = newEnv(t)
	started, ended = make(chan time.Time, 4), make(chan time.Time, 4)
	e.tools = NewTools(Deps{Projects: e.pm,
		OnStart: func(client, tool string) {
			if tool == "query" {
				started <- time.Now()
			}
		},
		OnCall: func(client, tool string, took time.Duration, isError bool) {
			if tool == "query" {
				ended <- time.Now()
			}
		}})
	d, _ = serveApp(t, e, kind)
	return e, d, started, ended
}

// endedSoon checks that the app's call ended within 5 s of from: well
// before the guard's 10 s limit, so the cancel stopped it.
func endedSoon(t *testing.T, ended chan time.Time, from time.Time) {
	t.Helper()
	select {
	case at := <-ended:
		took := at.Sub(from)
		if took > 5*time.Second {
			t.Fatalf("the call ran %v after its client stopped it", took)
		}
		t.Logf("the app's call ended %v after the client stopped it", took.Round(time.Millisecond))
	case <-time.After(wait):
		t.Fatal("the app's call didn't end")
	}
}

// waitFor waits until cond holds.
func waitFor(t testing.TB, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(wait)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// When the bridge closes its connection (the client's call stopped or timed
// out), the call stops in the app.
func TestCancelOnDisconnect(t *testing.T) {
	for _, kind := range []string{"pipe", "tcp"} {
		t.Run(kind, func(t *testing.T) {
			_, d, _, ended := cancelEnv(t, kind)
			ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
			defer cancel()
			_, err := Roundtrip(ctx, d, Envelope{Op: "call", Client: "test", Tool: "query", Args: json.RawMessage(slowSQL)})
			stopped := time.Now()
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("roundtrip: %v", err)
			}
			endedSoon(t, ended, stopped)
		})
	}
}

// notifications/cancelled stops the call in the app, and the bridge sends
// no answer to it: once the call runs in the app, and when the cancel
// comes on the very next line, before the call's goroutine has run.
func TestCancelNotification(t *testing.T) {
	_, d, started, ended := cancelEnv(t, "pipe")
	c := startBridge(t, d, false)
	c.initialize()

	c.raw(`{"jsonrpc":"2.0","id":"slow-1","method":"tools/call","params":{"name":"query","arguments":` + slowSQL + `}}`)
	select {
	case <-started:
	case <-time.After(wait):
		t.Fatal("the call didn't reach the app")
	}
	c.raw(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":"slow-1","reason":"user"}}`)
	endedSoon(t, ended, time.Now())
	c.raw(`{"jsonrpc":"2.0","id":99,"method":"ping"}`)
	if m := c.read(); m["id"] != float64(99) {
		t.Fatalf("after the cancel, the next answer is %v, want the ping's", m)
	}

	// The cancel right behind the call, in one write.
	c.raw(`{"jsonrpc":"2.0","id":"slow-2","method":"tools/call","params":{"name":"query","arguments":` + slowSQL + `}}` + "\n" +
		`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":"slow-2"}}`)
	c.raw(`{"jsonrpc":"2.0","id":100,"method":"ping"}`)
	if m := c.read(); m["id"] != float64(100) {
		t.Fatalf("after an early cancel, the next answer is %v, want the ping's", m)
	}
	// If the call got to the app at all, it stopped there.
	select {
	case at := <-started:
		endedSoon(t, ended, at)
	case <-time.After(time.Second):
	}
	c.raw(`{"jsonrpc":"2.0","id":101,"method":"ping"}`)
	if m := c.read(); m["id"] != float64(101) {
		t.Fatalf("the cancelled call was answered: %v", m)
	}
}

// The session's rules: a null ID is refused; a cancel names a call by its
// ID, string or number; an unknown ID is ignored; a cancelled call gets no
// answer; a call is registered in Begin, so a cancel handled before its
// answer runs still stops it; initialize and calls can run side by side
// (the fields are guarded; -race needs cgo, which this machine lacks, so
// it wasn't run).
func TestSession(t *testing.T) {
	s := &Session{}
	if out := string(s.Handle(context.Background(), []byte(`{"jsonrpc":"2.0","id":null,"method":"ping"}`), nil)); !strings.Contains(out, `"code":-32600`) {
		t.Fatalf("null id: %s", out)
	}
	s.Handle(context.Background(), []byte(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":404}}`), nil)
	for _, id := range []string{`5`, `"five"`} {
		started := make(chan struct{})
		got := make(chan []byte)
		go func() {
			got <- s.Handle(context.Background(), []byte(`{"jsonrpc":"2.0","id":`+id+`,"method":"tools/call","params":{"name":"query"}}`),
				func(ctx context.Context, client, tool string, args json.RawMessage) ToolResult {
					close(started)
					<-ctx.Done()
					return TextResult("stopped", true)
				})
		}()
		<-started
		s.Handle(context.Background(), []byte(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":`+id+`}}`), nil)
		select {
		case out := <-got:
			if out != nil {
				t.Fatalf("id %s: a cancelled call was answered: %s", id, out)
			}
		case <-time.After(wait):
			t.Fatalf("id %s: the cancel didn't stop the call", id)
		}
	}
	answer := s.Begin(context.Background(), []byte(`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"query"}}`),
		func(ctx context.Context, client, tool string, args json.RawMessage) ToolResult {
			if ctx.Err() == nil {
				t.Error("the call ran with a live context after its cancel")
			}
			return TextResult("stopped", true)
		})
	s.Begin(context.Background(), []byte(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":6}}`), nil)()
	if out := answer(); out != nil {
		t.Fatalf("a call cancelled before it ran was answered: %s", out)
	}
	init := []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","clientInfo":{"name":"Claude Code"}}}`)
	call := []byte(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"list_projects"}}`)
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if i%2 == 0 {
				s.Handle(context.Background(), init, nil)
				return
			}
			s.Handle(context.Background(), call, func(ctx context.Context, client, tool string, args json.RawMessage) ToolResult {
				return TextResult(client, false)
			})
		}()
	}
	wg.Wait()
	if c, v := s.Info(); c != "claude-code" || v != "2025-06-18" {
		t.Fatalf("Info: %q %q", c, v)
	}
}

// closedIn reads c until the app closes it, and says how long that took.
func closedIn(t *testing.T, c Conn) time.Duration {
	t.Helper()
	start := time.Now()
	res := make(chan error, 1)
	go func() {
		var b [1]byte
		_, err := c.Read(b[:])
		res <- err
	}()
	select {
	case err := <-res:
		if err == nil {
			t.Fatal("the app wrote to a connection that sent nothing")
		}
	case <-time.After(wait):
		t.Fatal("the app didn't close a connection that sent nothing")
	}
	return time.Since(start)
}

// silent opens n connections that send nothing.
func silent(t *testing.T, d Dialer, n int) []Conn {
	t.Helper()
	var held []Conn
	for range n {
		c, err := d.Dial(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		held = append(held, c)
	}
	return held
}

func closeAll(cs []Conn) {
	for _, c := range cs {
		c.Close()
	}
}

// A connection that sends nothing is closed after FirstLineWait, and past
// maxPending such connections the next one is closed at once.
func TestChannelLimits(t *testing.T) {
	const firstLine = 3 * time.Second
	for _, kind := range []string{"pipe", "tcp"} {
		t.Run(kind, func(t *testing.T) {
			e := newEnv(t)
			var srv *Server
			d, _ := serveAppWith(t, e, kind, func(s *Server) { s.FirstLineWait = firstLine; srv = s })
			c, err := d.Dial(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			took := closedIn(t, c)
			c.Close()
			if took < firstLine/2 {
				t.Fatalf("a silent connection was closed after %v, before its wait", took)
			}
			t.Logf("%s: a silent connection was closed after %v", kind, took.Round(time.Millisecond))

			// The cap: maxPending silent connections held open, then one
			// more, which is closed well before the first-line wait.
			held := silent(t, d, maxPending)
			defer closeAll(held)
			waitFor(t, "the app to take every silent connection", func() bool { p, _, _ := srv.Counts(); return p == maxPending })
			over, err := d.Dial(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			defer over.Close()
			if took := closedIn(t, over); took > firstLine/2 {
				t.Fatalf("the connection past the cap was closed after %v", took)
			}
		})
	}
}

// countingDialer counts dials, so a test can wait for a bridge's retries.
type countingDialer struct {
	Dialer
	n atomic.Int32
}

func (d *countingDialer) Dial(ctx context.Context) (Conn, error) {
	d.n.Add(1)
	return d.Dialer.Dial(ctx)
}

// rawWatch takes a watch as a bridge does, and returns once the app has.
func rawWatch(t *testing.T, d Dialer) Conn {
	t.Helper()
	c, err := d.Dial(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	e, _ := json.Marshal(Envelope{V: 1, Op: "watch", Token: tokenOf(c)})
	if _, err := c.Write(append(e, '\n')); err != nil {
		t.Fatal(err)
	}
	line, err := readLine(bufio.NewReader(c), 4096)
	if err != nil || !strings.Contains(string(line), `"watching":true`) {
		t.Fatalf("watch: %v %s", err, line)
	}
	return c
}

// A full cap never reads as the app gone: a bridge's open watch isn't
// touched while every slot for new connections is taken; a bridge whose
// watch is refused, because those slots or the watches are full, keeps
// trying, and watches once there is room.
func TestWatchUnderCap(t *testing.T) {
	for _, kind := range []string{"pipe", "tcp"} {
		t.Run(kind, func(t *testing.T) {
			e := newEnv(t)
			var srv *Server
			d, _ := serveAppWith(t, e, kind, func(s *Server) { s.FirstLineWait = wait; srv = s })
			c1 := startBridge(t, d, false)
			c1.waitWatch(true)

			// Every slot for a new connection taken.
			held := silent(t, d, maxPending)
			waitFor(t, "the slots to fill", func() bool { p, _, _ := srv.Counts(); return p == maxPending })
			d2 := &countingDialer{Dialer: d}
			c2 := startBridge(t, d2, false)
			waitFor(t, "the second bridge to retry", func() bool { return d2.n.Load() >= 3 })
			if txt, isErr := c2.callText("list_projects", map[string]any{}); !isErr {
				t.Fatalf("a call with the slots full: %q", txt)
			}
			closeAll(held)
			c2.waitWatch(true)

			// Every watch taken.
			var watches []Conn
			for range maxWatches - 2 {
				watches = append(watches, rawWatch(t, d))
			}
			waitFor(t, "the watches to fill", func() bool { _, _, w := srv.Counts(); return w == maxWatches })
			d3 := &countingDialer{Dialer: d}
			c3 := startBridge(t, d3, false)
			waitFor(t, "the third bridge to retry", func() bool { return d3.n.Load() >= 3 })
			watches[0].Close()
			c3.waitWatch(true)
			closeAll(watches[1:])

			for i, c := range []*mcpClient{c1, c2, c3} {
				select {
				case why := <-c.done:
					t.Fatalf("bridge %d ended while the app ran: %s", i+1, why)
				default:
				}
			}
		})
	}
}

// A client that connects and leaves before the app's Accept sees it
// (ERROR_NO_DATA) leaves the pipe ready: the next bridge finds the app.
func TestPipeAcceptNoData(t *testing.T) {
	root := t.TempDir()
	l, err := ListenPipe(root)
	if err != nil {
		t.Fatal(err)
	}
	name, _ := PipeName(root)
	gone, err := openPipe(context.Background(), name)
	if err != nil {
		t.Fatal(err)
	}
	gone.Close()
	s := &Server{Log: discard()}
	done := make(chan struct{})
	go func() { s.Serve(context.Background(), l); close(done) }()
	defer func() { s.Close(); l.Close(); <-done }()
	r, err := Roundtrip(context.Background(), &PipeDialer{Root: root}, Envelope{Op: "list"})
	if err != nil || len(r.Tools) == 0 {
		t.Fatalf("after a client came and went: %v %+v", err, r)
	}
}

// HTTP sessions are capped: past maxSessions the one used longest ago ends,
// and its client gets 404. One unused for sessionIdle ends too, and a
// failed initialize keeps none.
func TestHTTPSessionCap(t *testing.T) {
	hs := NewHTTPServer(nil, "t", "127.0.0.1:1", false)
	var first string
	for i := range maxSessions + 1 {
		sid := hs.add(&Session{})
		if i == 0 {
			first = sid
		}
	}
	if n := hs.Sessions(); n != maxSessions {
		t.Fatalf("%d sessions, want %d", n, maxSessions)
	}
	if hs.session(first) != nil {
		t.Fatal("the oldest session is still kept")
	}

	hs = NewHTTPServer(nil, "t", "127.0.0.1:1", false)
	idle, live := hs.add(&Session{}), hs.add(&Session{})
	hs.mu.Lock()
	hs.sessions[idle].used = time.Now().Add(-sessionIdle - time.Minute)
	hs.mu.Unlock()
	if hs.session(idle) != nil || hs.session(live) == nil {
		t.Fatal("an idle session is kept, or a live one ended")
	}

	hs = NewHTTPServer(nil, "t", "127.0.0.1:1", false)
	req := httptest.NewRequest("POST", "http://127.0.0.1:1/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":"bad"}`))
	req.Host = "127.0.0.1:1"
	req.Header.Set("Authorization", "Bearer t")
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	hs.ServeHTTP(w, req)
	if !strings.Contains(w.Body.String(), `"error"`) || w.Header().Get("Mcp-Session-Id") != "" || hs.Sessions() != 0 {
		t.Fatalf("a bad initialize: %d %q session %q, %d kept", w.Code, w.Body.String(), w.Header().Get("Mcp-Session-Id"), hs.Sessions())
	}
}

// Option B's checks: token, Host, Origin, content type, method, session.
func TestHTTP(t *testing.T) {
	e := newEnv(t)
	tok := NewToken()
	var hs *HTTPServer
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hs.ServeHTTP(w, r) }))
	defer srv.Close()
	hs = NewHTTPServer(e.tools, tok, strings.TrimPrefix(srv.URL, "http://"), false)
	init := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"Claude Code","version":"x"}}}`
	do := func(method, body string, hdr map[string]string) (*http.Response, string) {
		req, _ := http.NewRequest(method, srv.URL+"/mcp", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Authorization", "Bearer "+tok)
		for k, v := range hdr {
			if k == "Host" {
				req.Host = v
				continue
			}
			if v == "" {
				req.Header.Del(k)
			} else {
				req.Header.Set(k, v)
			}
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return resp, string(b)
	}
	for _, c := range []struct {
		name   string
		method string
		hdr    map[string]string
		want   int
	}{
		{"no token", "POST", map[string]string{"Authorization": ""}, 401},
		{"wrong token", "POST", map[string]string{"Authorization": "Bearer x"}, 401},
		{"rebinding Host", "POST", map[string]string{"Host": "evil.example:80"}, 403},
		{"browser Origin", "POST", map[string]string{"Origin": "https://evil.example"}, 403},
		{"form post", "POST", map[string]string{"Content-Type": "text/plain"}, 415},
		{"GET stream", "GET", nil, 405},
	} {
		if resp, body := do(c.method, init, c.hdr); resp.StatusCode != c.want {
			t.Errorf("%s: %d %s, want %d", c.name, resp.StatusCode, body, c.want)
		}
	}
	resp, body := do("POST", init, nil)
	sid := resp.Header.Get("Mcp-Session-Id")
	if resp.StatusCode != 200 || sid == "" || !strings.Contains(body, `"protocolVersion":"2025-06-18"`) {
		t.Fatalf("initialize: %d %q %s", resp.StatusCode, sid, body)
	}
	if resp, _ := do("POST", `{"jsonrpc":"2.0","method":"notifications/initialized"}`, map[string]string{"Mcp-Session-Id": sid}); resp.StatusCode != 202 {
		t.Fatalf("initialized: %d", resp.StatusCode)
	}
	call := `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"query","arguments":{"sql":"SELECT coin FROM prices"}}}`
	if resp, body := do("POST", call, map[string]string{"Mcp-Session-Id": sid}); resp.StatusCode != 200 || !strings.Contains(body, "BTC") {
		t.Fatalf("call: %d %s", resp.StatusCode, body)
	}
	if resp, _ := do("POST", call, map[string]string{"Mcp-Session-Id": "gone"}); resp.StatusCode != 404 {
		t.Fatalf("unknown session: %d", resp.StatusCode)
	}
	const n = 200
	ts := make([]time.Duration, n)
	for i := range ts {
		start := time.Now()
		if resp, _ := do("POST", call, map[string]string{"Mcp-Session-Id": sid}); resp.StatusCode != 200 {
			t.Fatal(resp.StatusCode)
		}
		ts[i] = time.Since(start)
	}
	slices.Sort(ts)
	t.Logf("http query (keep-alive): median %v, p95 %v over %d calls", ts[n/2], ts[n*95/100], n)
}

func TestClientName(t *testing.T) {
	for in, want := range map[string]string{"Claude Code": "claude-code", "claude-ai": "claude-ai", "  ": "client", "Ünïcode Tool!!": "n-code-tool"} {
		if got := ClientName(in); got != want {
			t.Errorf("ClientName(%q) = %q, want %q", in, got, want)
		}
	}
}

func discard() *slog.Logger {
	if os.Getenv("MCPSPIKE_VERBOSE") != "" {
		return slog.New(slog.NewTextHandler(os.Stderr, nil))
	}
	return slog.New(slog.DiscardHandler)
}

// TestMain lets the query workers start: a worker is the test binary
// started again (SPEC 2.2).
func TestMain(m *testing.M) {
	sqlworker.IfWorker()
	os.Exit(m.Run())
}

func resultText(r Reply) string {
	if r.Result == nil {
		return ""
	}
	return text(*r.Result)
}
