package mcpserver

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"runtime"
	"sync/atomic"
	"testing"
	"time"
)

// wait is how long a test waits for something that takes milliseconds:
// long enough for a loaded machine.
const wait = 20 * time.Second

func discard() *slog.Logger {
	if os.Getenv("JENAB_TEST_VERBOSE") != "" {
		return slog.New(slog.NewTextHandler(os.Stderr, nil))
	}
	return slog.New(slog.DiscardHandler)
}

// slowSQL is the fake app's query that runs until its call is stopped.
const slowSQL = "slow"

// fakeApp stands in for app.MCPService: list_projects and query answer at
// once, except slowSQL, which waits for its context; started and ended
// tell when a query starts and ends.
type fakeApp struct {
	started, ended chan time.Time
	calls          atomic.Int32
}

func newFakeApp() *fakeApp {
	return &fakeApp{started: make(chan time.Time, 16), ended: make(chan time.Time, 16)}
}

func (f *fakeApp) call(ctx context.Context, client, tool string, args json.RawMessage) ToolResult {
	f.calls.Add(1)
	switch tool {
	case "list_projects":
		return TextResult("name | id\nCoins | p1 (for "+client+")", false)
	case "query":
		var a struct {
			SQL string `json:"sql"`
		}
		_ = json.Unmarshal(args, &a)
		if a.SQL == slowSQL {
			f.started <- time.Now()
			<-ctx.Done()
			f.ended <- time.Now()
			return TextResult("query was stopped", true)
		}
		return Mark("query", TextResult("coin | price\nBTC | 90000\n(1 row)", false))
	}
	return TextResult("there is no tool "+tool, true)
}

// chanRoot is a folder for a channel. On macOS and Linux it is short, as a
// socket's path must fit sun_path (104 bytes on macOS), which a test's
// TempDir under macOS's TMPDIR may not.
func chanRoot(t testing.TB) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		return t.TempDir()
	}
	dir, err := os.MkdirTemp("/tmp", "jm")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

// serveApp serves call on root's channel, as the app does. stop ends it as
// the app's quit does.
func serveApp(t testing.TB, root string, call Caller) (d Dialer, stop func()) {
	t.Helper()
	return serveAppWith(t, root, call, nil)
}

// serveAppWith is serveApp with the Server set up by set.
func serveAppWith(t testing.TB, root string, call Caller, set func(*Server)) (d Dialer, stop func()) {
	t.Helper()
	l, err := Listen(root)
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Call: call, Log: discard()}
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
	return NewDialer(root), stop
}

// mcpClient speaks to RunBridge over pipes, as Claude Code does over the
// process's stdio. Every line the bridge writes must be JSON.
type mcpClient struct {
	t     testing.TB
	in    *io.PipeWriter
	out   *bufio.Reader
	next  int
	done  chan string
	watch chan bool // the bridge's watch opened (true) or ended
}

type bridgeOpts struct {
	stay       bool
	settingOff func() bool
	inCall     func()
}

func startBridge(t testing.TB, d Dialer, stay bool) *mcpClient {
	return startBridgeWith(t, d, bridgeOpts{stay: stay})
}

func startBridgeWith(t testing.TB, d Dialer, bo bridgeOpts) *mcpClient {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	c := &mcpClient{t: t, in: inW, out: bufio.NewReaderSize(outR, 1<<20), done: make(chan string, 1), watch: make(chan bool, 64)}
	go func() {
		why := RunBridge(context.Background(), BridgeOptions{In: inR, Out: outW, Dialer: d, StayWhenAppGoes: bo.stay, Log: discard(),
			SettingOff: bo.settingOff, inCall: bo.inCall, WatchRetry: 50 * time.Millisecond, CallTimeout: wait, OnWatch: func(open bool) { c.watch <- open }})
		outW.Close()
		inR.Close()
		c.done <- why
	}()
	t.Cleanup(func() { inW.Close(); outR.Close() })
	return c
}

func (c *mcpClient) send(method string, params any) map[string]any {
	c.t.Helper()
	c.next++
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": c.next, "method": method, "params": params})
	if _, err := c.in.Write(append(b, '\n')); err != nil {
		c.t.Fatal(err)
	}
	return c.read()
}

func (c *mcpClient) notify(method string) {
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": method})
	c.in.Write(append(b, '\n'))
}

// callText calls a tool and returns its text, whether it is an error, and
// its _meta.
func (c *mcpClient) callText(tool string, args any) (string, bool) {
	c.t.Helper()
	txt, isErr, _ := c.callResult(tool, args)
	return txt, isErr
}

func (c *mcpClient) callResult(tool string, args any) (string, bool, map[string]any) {
	c.t.Helper()
	m := c.send("tools/call", map[string]any{"name": tool, "arguments": args})
	res, _ := m["result"].(map[string]any)
	if res == nil {
		c.t.Fatalf("no result: %v", m)
	}
	content := res["content"].([]any)[0].(map[string]any)
	isErr, _ := res["isError"].(bool)
	meta, _ := res["_meta"].(map[string]any)
	return content["text"].(string), isErr, meta
}

func (c *mcpClient) initialize() {
	c.t.Helper()
	m := c.send("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "Claude Code", "version": "test"}})
	res, _ := m["result"].(map[string]any)
	if res == nil || res["protocolVersion"] != "2025-06-18" {
		c.t.Fatalf("initialize: %v", m)
	}
	c.notify("notifications/initialized")
}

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

// read reads one message from the bridge's stdout; it fails on a line
// that isn't JSON, so every test checks that stdout carries MCP alone.
func (c *mcpClient) read() map[string]any {
	c.t.Helper()
	type got struct {
		line []byte
		err  error
	}
	ch := make(chan got, 1)
	go func() {
		line, err := c.out.ReadBytes('\n')
		ch <- got{line, err}
	}()
	var g got
	select {
	case g = <-ch:
	case <-time.After(wait):
		c.t.Fatal("the bridge didn't answer")
	}
	if g.err != nil {
		c.t.Fatal(g.err)
	}
	var m map[string]any
	if err := json.Unmarshal(g.line, &m); err != nil {
		c.t.Fatalf("not JSON on stdout: %q", g.line)
	}
	return m
}

// notRunning checks that no app answers on d: after an app's stop, no pipe
// instance is left behind.
func notRunning(t testing.TB, d Dialer) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	if _, err := Roundtrip(ctx, d, Envelope{Op: "call", Tool: "list_projects"}); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("after the app quit: %v, want ErrNotRunning", err)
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

// endedSoon checks that the app's call ended within 5 s of from: well
// before a query's 10 s limit, so the cancel stopped it.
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
