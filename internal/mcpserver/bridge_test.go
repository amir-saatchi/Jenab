package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// The bridge, end to end: initialize and tools/list work without the app,
// a call says the app isn't running, then works once it is; when the app
// quits the bridge exits, or, staying, keeps going; closing stdin ends it.
func TestBridge(t *testing.T) {
	root := chanRoot(t)
	app := newFakeApp()
	d := NewDialer(root)
	c := startBridge(t, d, false)
	c.initialize()
	tools := c.send("tools/list", map[string]any{})["result"].(map[string]any)["tools"].([]any)
	if len(tools) != len(ToolList()) {
		t.Fatalf("%d tools without the app, want %d", len(tools), len(ToolList()))
	}
	for _, x := range tools {
		tl := x.(map[string]any)
		ann, _ := tl["annotations"].(map[string]any)
		name := tl["name"].(string)
		switch {
		case !IsWrite(name):
			if ann["readOnlyHint"] != true || ann["openWorldHint"] != false || ann["destructiveHint"] != false {
				t.Errorf("%s: annotations %v", name, ann)
			}
		default:
			// A write isn't read-only; one that can replace what is there
			// is destructive.
			replaces := name == "update_memory" || name == "save_view" || name == "save_page"
			if ann["readOnlyHint"] == true || ann["openWorldHint"] != false || ann["destructiveHint"] != replaces || ann["idempotentHint"] == true {
				t.Errorf("%s: annotations %v", name, ann)
			}
		}
	}
	if txt, isErr := c.callText("list_projects", map[string]any{}); !isErr || txt != NotRunningText {
		t.Fatalf("without the app: %v %q", isErr, txt)
	}
	_, stop := serveApp(t, root, app.call)
	const n = 100
	ts := make([]time.Duration, n)
	for i := range ts {
		start := time.Now()
		txt, isErr, meta := c.callResult("query", map[string]any{"sql": "SELECT coin, price FROM prices"})
		ts[i] = time.Since(start)
		if isErr || !strings.Contains(txt, "BTC") || !strings.HasPrefix(txt, UntrustedNote) || meta[UntrustedMeta] != true {
			t.Fatalf("query: %v %v %s", isErr, meta, txt)
		}
	}
	slices.Sort(ts)
	t.Logf("bridge query: median %v, p95 %v over %d calls", ts[n/2], ts[n*95/100], n)
	if txt, _ := c.callText("list_projects", nil); !strings.Contains(txt, "for claude-code") {
		t.Errorf("the app got the client's name wrong: %s", txt)
	}
	if m := c.send("tools/call", map[string]any{"name": "nope"}); m["error"] == nil {
		t.Fatalf("unknown tool: %v", m)
	}
	stop()
	c.waitDone(ExitAppGone)
	notRunning(t, d)

	// Staying: the app quits and comes back.
	c = startBridge(t, d, true)
	c.initialize()
	_, stop = serveApp(t, root, app.call)
	if _, isErr := c.callText("list_projects", map[string]any{}); isErr {
		t.Fatal("first call")
	}
	c.waitWatch(true)
	stop()
	c.waitWatch(false)
	if txt, _ := c.callText("list_projects", map[string]any{}); txt != NotRunningText {
		t.Fatalf("app gone: %q", txt)
	}
	serveApp(t, root, app.call)
	if txt, isErr := c.callText("list_projects", map[string]any{}); isErr {
		t.Fatalf("app back: %q", txt)
	}
	c.in.Close()
	c.waitDone(ExitStdin)
}

// With no app, the call says the setting is off when it is, and that the
// app isn't running when it is on.
func TestBridgeSettingOff(t *testing.T) {
	root := chanRoot(t)
	var off atomic.Bool
	off.Store(true)
	c := startBridgeWith(t, NewDialer(root), bridgeOpts{settingOff: off.Load})
	c.initialize()
	if txt, isErr := c.callText("query", map[string]any{"sql": "SELECT 1"}); !isErr || txt != SettingOffText {
		t.Fatalf("setting off: %v %q", isErr, txt)
	}
	off.Store(false)
	if txt, isErr := c.callText("query", map[string]any{"sql": "SELECT 1"}); !isErr || txt != NotRunningText {
		t.Fatalf("setting on, app closed: %v %q", isErr, txt)
	}
}

// A bridge started while the app is closed, and never called, still sees
// the app open and quit, and exits.
func TestBridgeBeforeApp(t *testing.T) {
	root := chanRoot(t)
	c := startBridge(t, NewDialer(root), false)
	c.initialize()
	_, stop := serveApp(t, root, newFakeApp().call)
	c.waitWatch(true)
	stop()
	c.waitDone(ExitAppGone)
}

// A client that writes its requests and closes stdin still gets the
// answers: the SDK would cancel them at the end of stdin, so the bridge
// holds it back until they are answered.
func TestBridgeStdinEOF(t *testing.T) {
	root := chanRoot(t)
	app := newFakeApp()
	serveApp(t, root, app.call)
	c := startBridge(t, NewDialer(root), false)
	c.raw(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"printf","version":"1"}}}` + "\n" +
		`{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n" +
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"query","arguments":{"sql":"SELECT coin FROM prices"}}}`)
	c.in.Close()
	start := time.Now()
	got := map[float64]map[string]any{}
	for len(got) < 2 {
		m := c.read()
		got[m["id"].(float64)] = m
	}
	if !strings.Contains(fmt.Sprint(got[7]["result"]), "BTC") {
		t.Fatalf("the call's answer: %v", got[7])
	}
	c.waitDone(ExitStdin)
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("the bridge took %v to end after its last answer", d)
	}
}

// When stdin closes while a call runs that never ends, the bridge waits
// EndGrace, then stops it, and the call stops in the app.
func TestBridgeStdinEOFGrace(t *testing.T) {
	root := chanRoot(t)
	app := newFakeApp()
	d, _ := serveApp(t, root, app.call)
	c := startBridge(t, d, false)
	c.initialize()
	c.raw(`{"jsonrpc":"2.0","id":"slow","method":"tools/call","params":{"name":"query","arguments":{"sql":"slow"}}}`)
	select {
	case <-app.started:
	case <-time.After(wait):
		t.Fatal("the call didn't reach the app")
	}
	closed := time.Now()
	c.in.Close()
	c.waitDone(ExitStdin)
	took := time.Since(closed)
	if took < 4*time.Second || took > 15*time.Second {
		t.Fatalf("the bridge ended %v after stdin closed, want about 5 s", took)
	}
	endedSoon(t, app.ended, closed.Add(5*time.Second))
}

// When the bridge closes its connection (the client's call stopped or timed
// out), the call stops in the app.
func TestCancelOnDisconnect(t *testing.T) {
	app := newFakeApp()
	d, _ := serveApp(t, chanRoot(t), app.call)
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	_, err := Roundtrip(ctx, d, Envelope{Op: "call", Client: "test", Tool: "query", Args: json.RawMessage(`{"sql":"slow"}`)})
	stopped := time.Now()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("roundtrip: %v", err)
	}
	endedSoon(t, app.ended, stopped)
}

// notifications/cancelled stops the call in the app, and the bridge sends
// no answer to it: once the call runs in the app, and when the cancel
// comes in the same write as the call.
func TestCancelNotification(t *testing.T) {
	app := newFakeApp()
	d, _ := serveApp(t, chanRoot(t), app.call)
	c := startBridge(t, d, false)
	c.initialize()

	c.raw(`{"jsonrpc":"2.0","id":"slow-1","method":"tools/call","params":{"name":"query","arguments":{"sql":"slow"}}}`)
	select {
	case <-app.started:
	case <-time.After(wait):
		t.Fatal("the call didn't reach the app")
	}
	c.raw(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":"slow-1","reason":"user"}}`)
	endedSoon(t, app.ended, time.Now())
	c.raw(`{"jsonrpc":"2.0","id":99,"method":"ping"}`)
	if m := c.read(); m["id"] != float64(99) {
		t.Fatalf("after the cancel, the next answer is %v, want the ping's", m)
	}

	// The cancel right behind the call, in one write.
	c.raw(`{"jsonrpc":"2.0","id":"slow-2","method":"tools/call","params":{"name":"query","arguments":{"sql":"slow"}}}` + "\n" +
		`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":"slow-2"}}`)
	c.raw(`{"jsonrpc":"2.0","id":100,"method":"ping"}`)
	if m := c.read(); m["id"] != float64(100) {
		t.Fatalf("after an early cancel, the next answer is %v, want the ping's", m)
	}
	// If the call got to the app at all, it stopped there.
	select {
	case at := <-app.started:
		endedSoon(t, app.ended, at)
	case <-time.After(time.Second):
	}
	c.raw(`{"jsonrpc":"2.0","id":101,"method":"ping"}`)
	if m := c.read(); m["id"] != float64(101) {
		t.Fatalf("the cancelled call was answered: %v", m)
	}
	// A numeric ID is cancelled too.
	c.raw(`{"jsonrpc":"2.0","id":55,"method":"tools/call","params":{"name":"query","arguments":{"sql":"slow"}}}`)
	select {
	case <-app.started:
	case <-time.After(wait):
		t.Fatal("the call didn't reach the app")
	}
	c.raw(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":55}}`)
	endedSoon(t, app.ended, time.Now())
	c.raw(`{"jsonrpc":"2.0","id":102,"method":"ping"}`)
	if m := c.read(); m["id"] != float64(102) {
		t.Fatalf("the cancelled call 55 was answered: %v", m)
	}
}

// Calls run side by side: a slow call doesn't hold up the next.
func TestBridgeCallsSideBySide(t *testing.T) {
	app := newFakeApp()
	d, _ := serveApp(t, chanRoot(t), app.call)
	c := startBridge(t, d, false)
	c.initialize()
	c.raw(`{"jsonrpc":"2.0","id":"slow","method":"tools/call","params":{"name":"query","arguments":{"sql":"slow"}}}`)
	<-app.started
	if txt, isErr := c.callText("query", map[string]any{"sql": "SELECT 1"}); isErr || !strings.Contains(txt, "BTC") {
		t.Fatalf("a call beside a slow one: %v %s", isErr, txt)
	}
	c.raw(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":"slow"}}`)
	endedSoon(t, app.ended, time.Now())
}

// A call over MaxRequest is refused by the bridge with a clear result,
// before it is sent.
func TestBridgeCallTooLarge(t *testing.T) {
	app := newFakeApp()
	d, _ := serveApp(t, chanRoot(t), app.call)
	c := startBridge(t, d, false)
	c.initialize()
	txt, isErr := c.callText("query", map[string]any{"sql": strings.Repeat("x", MaxRequest)})
	if !isErr || !strings.HasPrefix(txt, "the call is too large") || !strings.Contains(txt, "at most 256 KiB") {
		t.Fatalf("an oversize call: %v %q", isErr, txt)
	}
	if n := app.calls.Load(); n != 0 {
		t.Fatalf("the app got %d calls", n)
	}
}

// The tracker holds the end of stdin until every request is answered or
// cancelled, and no longer than its wait.
func TestTracker(t *testing.T) {
	var tr tracker
	if !tr.waitIdle(time.Hour, nil) {
		t.Fatal("an empty tracker isn't idle")
	}
	for _, line := range []string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/call"}`,
		`[{"jsonrpc":"2.0","id":"a","method":"ping"},{"jsonrpc":"2.0","method":"notifications/initialized"}]`,
		`{"jsonrpc":"2.0","id":null,"method":"ping"}`,
	} {
		for _, m := range messages([]byte(line)) {
			if m.Method != "" && idKey(m.ID) != "" {
				tr.add(idKey(m.ID))
			}
		}
	}
	if tr.waitIdle(10*time.Millisecond, nil) {
		t.Fatal("idle with two requests open")
	}
	(&tap{w: discardWriter{}, tr: &tr}).Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{}}` + "\n"))
	if tr.waitIdle(10*time.Millisecond, nil) {
		t.Fatal("idle with one request open")
	}
	done := make(chan bool)
	go func() { done <- tr.waitIdle(wait, nil) }()
	tr.done(idKey(json.RawMessage(` "a" `)))
	if !<-done {
		t.Fatal("not idle after every answer")
	}
}

type discardWriter struct{}

func (discardWriter) Write(p []byte) (int, error) { return len(p), nil }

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
// MaxPending such connections the next one is closed at once.
func TestChannelLimits(t *testing.T) {
	const firstLine = 3 * time.Second
	var srv *Server
	d, _ := serveAppWith(t, chanRoot(t), newFakeApp().call, func(s *Server) { s.FirstLineWait = firstLine; srv = s })
	c, err := d.Dial(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	took := closedIn(t, c)
	c.Close()
	if took < firstLine/2 {
		t.Fatalf("a silent connection was closed after %v, before its wait", took)
	}
	t.Logf("a silent connection was closed after %v", took.Round(time.Millisecond))

	held := silent(t, d, MaxPending)
	defer closeAll(held)
	waitFor(t, "the app to take every silent connection", func() bool { p, _, _ := srv.Counts(); return p == MaxPending })
	// Closed at once: the dial sees it as it checks the owner
	// (ErrClosedByApp), or the read right after sees it.
	over, err := d.Dial(context.Background())
	if errors.Is(err, ErrClosedByApp) {
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	defer over.Close()
	if took := closedIn(t, over); took > firstLine/2 {
		t.Fatalf("the connection past the cap was closed after %v", took)
	}
}

// Past MaxCalls running calls, the next call gets the busy text.
func TestCallCap(t *testing.T) {
	app := newFakeApp()
	app.started = make(chan time.Time, MaxCalls+1)
	app.ended = make(chan time.Time, MaxCalls+1)
	var srv *Server
	d, _ := serveAppWith(t, chanRoot(t), app.call, func(s *Server) { srv = s })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	for range MaxCalls {
		go Roundtrip(ctx, d, Envelope{Op: "call", Tool: "query", Args: json.RawMessage(`{"sql":"slow"}`)})
	}
	waitFor(t, "every call to run", func() bool { _, n, _ := srv.Counts(); return n == MaxCalls })
	r, err := Roundtrip(context.Background(), d, Envelope{Op: "call", Tool: "list_projects"})
	if err != nil || r.Error != busyText {
		t.Fatalf("a call past the cap: %v %+v", err, r)
	}
	cancel()
	waitFor(t, "the calls to end", func() bool { _, n, _ := srv.Counts(); return n == 0 })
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
	e, _ := json.Marshal(Envelope{V: 1, Op: "watch"})
	if _, err := c.Write(append(e, '\n')); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 64)
	n, err := c.Read(buf)
	if err != nil || !strings.Contains(string(buf[:n]), `"watching":true`) {
		t.Fatalf("watch: %v %s", err, buf[:n])
	}
	return c
}

// A full cap never reads as the app gone: a bridge's open watch isn't
// touched while every slot for new connections is taken; a bridge whose
// watch is refused, because those slots or the watches are full, keeps
// trying, and watches once there is room.
func TestWatchUnderCap(t *testing.T) {
	var srv *Server
	d, _ := serveAppWith(t, chanRoot(t), newFakeApp().call, func(s *Server) { s.FirstLineWait = wait; srv = s })
	c1 := startBridge(t, d, false)
	c1.waitWatch(true)

	held := silent(t, d, MaxPending)
	waitFor(t, "the slots to fill", func() bool { p, _, _ := srv.Counts(); return p == MaxPending })
	d2 := &countingDialer{Dialer: d}
	c2 := startBridge(t, d2, false)
	c2.initialize()
	waitFor(t, "the second bridge to retry", func() bool { return d2.n.Load() >= 3 })
	if txt, isErr := c2.callText("list_projects", map[string]any{}); !isErr {
		t.Fatalf("a call with the slots full: %q", txt)
	}
	closeAll(held)
	c2.waitWatch(true)

	var watches []Conn
	for range MaxWatches - 2 {
		watches = append(watches, rawWatch(t, d))
	}
	waitFor(t, "the watches to fill", func() bool { _, _, w := srv.Counts(); return w == MaxWatches })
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
}

// A raw line over MaxRequest is dropped by the app unread, and the app
// still answers the next call.
func TestRequestLimit(t *testing.T) {
	var srv *Server
	d, _ := serveAppWith(t, chanRoot(t), newFakeApp().call, func(s *Server) { srv = s })
	big, _ := json.Marshal(map[string]string{"sql": strings.Repeat("x", MaxRequest)})
	if _, err := Roundtrip(context.Background(), d, Envelope{Op: "call", Tool: "query", Args: big}); !errors.Is(err, ErrCallTooLarge) {
		t.Fatalf("an oversize call: %v", err)
	}
	c, err := d.Dial(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	go c.Write([]byte(strings.Repeat("x", MaxRequest+1) + "\n"))
	closedIn(t, c)
	waitFor(t, "the waiting count back to 0", func() bool { p, _, _ := srv.Counts(); return p == 0 })
	if r, err := Roundtrip(context.Background(), d, Envelope{Op: "call", Tool: "list_projects"}); err != nil || r.Result == nil {
		t.Fatalf("the app after an oversize line: %v %+v", err, r)
	}
}

// A request that isn't the bridge's gets an error, not a call.
func TestBadEnvelope(t *testing.T) {
	app := newFakeApp()
	d, _ := serveApp(t, chanRoot(t), app.call)
	c, err := d.Dial(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.Write([]byte(`{"op":"call","tool":"list_projects"}` + "\n"))
	buf := make([]byte, 256)
	n, _ := c.Read(buf)
	if !strings.Contains(string(buf[:n]), "not a Jenab MCP bridge request") || app.calls.Load() != 0 {
		t.Fatalf("a request without v: %s", buf[:n])
	}
}

// The host listens only while the setting is on; turning it off ends the
// bridges' watches, so they exit.
func TestHost(t *testing.T) {
	root := chanRoot(t)
	h := NewHost(root, newFakeApp().call, discard())
	d := NewDialer(root)
	notRunning(t, d)
	h.Set(true)
	if !h.On() || h.Err() != nil {
		t.Fatalf("on: %v %v", h.On(), h.Err())
	}
	h.Set(true) // again: nothing changes
	c := startBridge(t, d, false)
	c.initialize()
	if txt, isErr := c.callText("list_projects", nil); isErr {
		t.Fatalf("with the host on: %s", txt)
	}
	c.waitWatch(true)
	h.Set(false)
	c.waitDone(ExitAppGone)
	notRunning(t, d)
	h.Set(true)
	if r, err := Roundtrip(context.Background(), d, Envelope{Op: "call", Tool: "list_projects"}); err != nil || r.Result == nil {
		t.Fatalf("on again: %v %+v", err, r)
	}
	h.Close()
	notRunning(t, d)
	h.Set(true) // after Close: stays off
	if h.On() {
		t.Fatal("on after Close")
	}
}

// A host whose channel can't be made says why, and tries again until it
// is made; turning the setting off ends the tries.
func TestHostListenFails(t *testing.T) {
	root := chanRoot(t)
	h := NewHost(root, newFakeApp().call, discard())
	h.retryMin, h.retryMax = 10*time.Millisecond, 40*time.Millisecond
	var tries atomic.Int32
	h.listen = func(root string) (Listener, error) {
		if tries.Add(1) <= 3 {
			return nil, errors.New("taken")
		}
		return Listen(root)
	}
	h.Set(true)
	if h.On() || h.Err() == nil {
		t.Fatalf("on %v, err %v", h.On(), h.Err())
	}
	waitFor(t, "the host to listen", h.On)
	if h.Err() != nil || tries.Load() != 4 {
		t.Fatalf("err %v after %d tries", h.Err(), tries.Load())
	}
	if r, err := Roundtrip(context.Background(), NewDialer(root), Envelope{V: 1, Op: "call", Tool: "list_projects"}); err != nil || r.Result == nil {
		t.Fatalf("after the retries: %v %+v", err, r)
	}
	h.Close()

	// Off while it tries: no more tries, and no error.
	h = NewHost(root, newFakeApp().call, discard())
	h.retryMin, h.retryMax = 10*time.Millisecond, 10*time.Millisecond
	tries.Store(0)
	h.listen = func(string) (Listener, error) { tries.Add(1); return nil, errors.New("taken") }
	h.Set(true)
	waitFor(t, "a retry", func() bool { return tries.Load() >= 2 })
	h.Set(false)
	n := tries.Load()
	time.Sleep(100 * time.Millisecond)
	if h.Err() != nil || tries.Load() > n+1 {
		t.Fatalf("after off: err %v, tries %d then %d", h.Err(), n, tries.Load())
	}
	h.Close()
}

// The setting turned off while a call runs, and on again at once: the
// call's connection may still hold the pipe, so the listener may fail,
// but the host tries again and listens.
func TestHostOffOnDuringCall(t *testing.T) {
	root := chanRoot(t)
	app := newFakeApp()
	h := NewHost(root, app.call, discard())
	h.retryMin, h.retryMax = 20*time.Millisecond, 100*time.Millisecond
	defer h.Close()
	h.Set(true)
	d := NewDialer(root)
	ans := make(chan *Reply, 1)
	go func() {
		r, _ := Roundtrip(context.Background(), d, Envelope{V: 1, Op: "call", Tool: "query", Args: json.RawMessage(`{"sql":"slow"}`)})
		ans <- &r
	}()
	<-app.started
	h.Set(false)
	h.Set(true)
	waitFor(t, "the host to listen again", h.On)
	if r := <-ans; r == nil || r.Result == nil || r.Result.Text() != "query"+ClosingText {
		t.Fatalf("the stopped call's answer: %+v", r)
	}
	if r, err := Roundtrip(context.Background(), d, Envelope{V: 1, Op: "call", Tool: "list_projects"}); err != nil || r.Result == nil {
		t.Fatalf("on again: %v %+v", err, r)
	}
}

// Close waits for the calls it stopped to send their answer.
func TestHostCloseWaitsForAnswers(t *testing.T) {
	root := chanRoot(t)
	app := newFakeApp()
	h := NewHost(root, app.call, discard())
	h.Set(true)
	ans := make(chan *Reply, 1)
	go func() {
		r, _ := Roundtrip(context.Background(), NewDialer(root), Envelope{V: 1, Op: "call", Tool: "query", Args: json.RawMessage(`{"sql":"slow"}`)})
		ans <- &r
	}()
	<-app.started
	h.Close()
	select {
	case r := <-ans:
		if r == nil || r.Result == nil || r.Result.Text() != "query"+ClosingText {
			t.Fatalf("the answer: %+v", r)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no answer after Close")
	}
}

// A panic in a tool is an error result, and the app keeps serving.
func TestServerPanic(t *testing.T) {
	d, _ := serveApp(t, chanRoot(t), func(context.Context, string, string, json.RawMessage) ToolResult { panic("boom") })
	r, err := Roundtrip(context.Background(), d, Envelope{Op: "call", Tool: "query"})
	if err != nil || r.Result == nil || !r.Result.IsError || !strings.Contains(r.Result.Text(), "failed inside Jenab") {
		t.Fatalf("a panic: %v %+v", err, r)
	}
}

// When the app quits while a call runs, the call stops in the app and its
// answer still reaches the client before the bridge exits.
func TestBridgeAppQuitDuringCall(t *testing.T) {
	app := newFakeApp()
	d, stop := serveApp(t, chanRoot(t), app.call)
	c := startBridge(t, d, false)
	c.initialize()
	if _, isErr := c.callText("list_projects", nil); isErr {
		t.Fatal("first call failed")
	}
	c.waitWatch(true)
	c.raw(`{"jsonrpc":"2.0","id":"slow","method":"tools/call","params":{"name":"query","arguments":{"sql":"slow"}}}`)
	select {
	case <-app.started:
	case <-time.After(wait):
		t.Fatal("the call didn't reach the app")
	}
	go stop()
	m := c.read()
	res, _ := m["result"].(map[string]any)
	if m["id"] != "slow" || res == nil || res["isError"] != true ||
		res["content"].([]any)[0].(map[string]any)["text"] != "query"+ClosingText {
		t.Fatalf("the call's answer: %v", m)
	}
	endedSoon(t, app.ended, time.Now())
	c.waitDone(ExitAppGone)
}

// A Close that lands after the tool returned keeps its result, even an
// error result: only a call Close stopped answers with ClosingText.
func TestCloseAfterResult(t *testing.T) {
	var srv *Server
	call := func(context.Context, string, string, json.RawMessage) ToolResult {
		return TextResult("no such table", true)
	}
	d, _ := serveAppWith(t, chanRoot(t), call, func(s *Server) {
		srv = s
		s.afterRun = func() {
			go srv.Close()
			<-srv.quitCtx().Done()
			time.Sleep(20 * time.Millisecond) // the AfterFunc's cancel lands
		}
	})
	r, err := Roundtrip(context.Background(), d, Envelope{V: 1, Op: "call", Tool: "query"})
	if err != nil || r.Result == nil || r.Result.Text() != "no such table" {
		t.Fatalf("the answer: %v %+v", err, r)
	}
}

// The tap keeps a cancelled request only where the SDK still sends its
// answer, and that answer takes it off; on 2026-07-28 and later the SDK
// drops the answer itself, so nothing is kept.
func TestTrackerCancelled(t *testing.T) {
	for _, c := range []struct {
		proto string
		keep  bool
	}{{"2025-06-18", true}, {"2026-07-28", false}} {
		var tr tracker
		tp := &tap{w: discardWriter{}, tr: &tr}
		tr.add("0")
		tp.Write([]byte(`{"jsonrpc":"2.0","id":0,"result":{"protocolVersion":"` + c.proto + `","capabilities":{}}}` + "\n"))
		tr.add("2")
		tr.cancel("2")
		tr.mu.Lock()
		kept := tr.cancelled["2"]
		tr.mu.Unlock()
		if kept != c.keep {
			t.Fatalf("%s: kept %v, want %v", c.proto, kept, c.keep)
		}
		if c.keep {
			tp.Write([]byte(`{"jsonrpc":"2.0","id":2,"result":{}}` + "\n"))
		}
		tr.mu.Lock()
		left := len(tr.cancelled)
		tr.mu.Unlock()
		if left != 0 {
			t.Fatalf("%s: %d cancelled entries left", c.proto, left)
		}
	}
}

// A request the SDK never answers holds the end of stdin only until no
// tool call runs and answerQuiet has passed, not for the whole grace.
func TestTrackerNeverAnswered(t *testing.T) {
	var tr tracker
	tr.add("7")
	start := time.Now()
	if !tr.waitIdle(5*time.Second, nil) || time.Since(start) > 2*time.Second {
		t.Fatalf("waited %v for a request no one answers", time.Since(start))
	}
	tr.enter()
	go func() {
		time.Sleep(3 * answerQuiet)
		tr.leave()
	}()
	start = time.Now()
	if !tr.waitIdle(5*time.Second, nil) || time.Since(start) < 3*answerQuiet {
		t.Fatalf("didn't wait for the running call: %v", time.Since(start))
	}
	if tr.waitIdle(0, nil) != true {
		t.Fatal("not done after the call")
	}
}

// A numeric ID is the integer the SDK answers with.
func TestIDKey(t *testing.T) {
	for in, want := range map[string]string{`1`: "1", `1.0`: "1", ` 3 `: "3", `-2`: "-2", `"1"`: `"1"`, `"a b"`: `"a b"`, `null`: "", ``: ""} {
		if got := idKey(json.RawMessage(in)); got != want {
			t.Errorf("idKey(%s) = %q, want %q", in, got, want)
		}
	}
}

// A retry timer that fired while Set turned the setting off and on again
// does nothing: the retry Set started stays, and no second chain starts.
func TestHostStaleRetry(t *testing.T) {
	h := NewHost(chanRoot(t), newFakeApp().call, discard())
	h.retryMin, h.retryMax = time.Hour, time.Hour // the timers never fire here
	var tries atomic.Int32
	h.listen = func(string) (Listener, error) { tries.Add(1); return nil, errors.New("taken") }
	defer h.Close()
	h.Set(true)
	h.mu.Lock()
	stale := h.gen
	h.mu.Unlock()
	h.Set(false)
	h.Set(true)
	h.mu.Lock()
	retry := h.retry
	h.mu.Unlock()
	h.tryAgain(stale) // as if the first timer had fired, late
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.retry != retry || retry == nil || tries.Load() != 2 {
		t.Fatalf("after a late timer: retry kept %v, %d tries, want 2", h.retry == retry && retry != nil, tries.Load())
	}
}

// Close waits for stopped calls without holding the lock, so Err and On
// answer while it waits.
func TestHostCloseUnlocked(t *testing.T) {
	root := chanRoot(t)
	started, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	call := func(context.Context, string, string, json.RawMessage) ToolResult {
		close(started)
		<-release // ignores its context: Close waits the whole closeWait
		return TextResult("late", false)
	}
	h := NewHost(root, call, discard())
	h.closeWait = time.Second
	h.Set(true)
	go Roundtrip(context.Background(), NewDialer(root), Envelope{V: 1, Op: "call", Tool: "query"})
	<-started
	closed := make(chan struct{})
	go func() { h.Close(); close(closed) }()
	waitFor(t, "Close to stop the channel", func() bool { return !h.On() })
	start := time.Now()
	_ = h.Err()
	h.Set(true) // ignored after Close, and doesn't wait for it
	if d := time.Since(start); d > 200*time.Millisecond {
		t.Fatalf("Err and Set waited %v for Close", d)
	}
	select {
	case <-closed:
		t.Fatal("Close didn't wait for the call")
	default:
	}
	<-closed
}

// Ready is closed while the channel listens, and a stop makes a new one.
func TestHostReady(t *testing.T) {
	h := NewHost(chanRoot(t), newFakeApp().call, discard())
	defer h.Close()
	r := h.Ready()
	select {
	case <-r:
		t.Fatal("ready before Set")
	default:
	}
	h.Set(true)
	select {
	case <-r:
	case <-time.After(wait):
		t.Fatal("not ready after Set(true)")
	}
	h.Set(false)
	select {
	case <-h.Ready():
		t.Fatal("ready after Set(false)")
	default:
	}
}

// A panic in the bridge's handler is an error result, and the call is
// counted out: stdin's end then takes the quiet path, not EndGrace.
func TestBridgeHandlerPanic(t *testing.T) {
	root := chanRoot(t)
	serveApp(t, root, newFakeApp().call)
	c := startBridgeWith(t, NewDialer(root), bridgeOpts{inCall: func() { panic("boom") }})
	c.initialize()
	txt, isErr := c.callText("list_projects", nil)
	if !isErr || !strings.Contains(txt, "failed inside Jenab's MCP server") {
		t.Fatalf("the panicking call: %v %q", isErr, txt)
	}
	closed := time.Now()
	c.in.Close()
	c.waitDone(ExitStdin)
	if took := time.Since(closed); took > 2*time.Second {
		t.Fatalf("the bridge ended %v after stdin closed: the call stayed counted", took)
	}
}

// Ready taken after Close is closed: no one waits on it for good.
func TestHostReadyAfterClose(t *testing.T) {
	h := NewHost(chanRoot(t), newFakeApp().call, discard())
	h.Set(true)
	h.Close()
	h.Close()
	select {
	case <-h.Ready():
	case <-time.After(wait):
		t.Fatal("Ready after Close never closed")
	}
	if h.On() {
		t.Fatal("on after Close")
	}
}
