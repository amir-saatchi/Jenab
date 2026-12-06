package mcpserver

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"time"
)

// NotRunningText is the tool error when no app answers.
const NotRunningText = "Jenab isn't running. Start Jenab, then call the tool again; this MCP server stays connected and works once Jenab is open."

// BridgeOptions are what `jenab mcp` runs with.
type BridgeOptions struct {
	In     io.Reader // the client's messages (stdin)
	Out    io.Writer // only MCP messages (stdout)
	Log    *slog.Logger
	Dialer Dialer
	// StayWhenAppGoes keeps the bridge running when the app it reached
	// quits, so the next call reaches the app once it is back. Without it
	// the bridge exits then, as SPIKE-049 asks; the client shows the
	// server as closed.
	StayWhenAppGoes bool
	// CallTimeout bounds one call; 0 is 90 s (the agent's longest tool,
	// a query that waits for a worker, is 45 s).
	CallTimeout time.Duration
	// WatchRetry is how often the bridge tries the watch connection while
	// the app is closed; 0 is 1 s.
	WatchRetry time.Duration
	// EndGrace is how long calls still running may take to answer once
	// stdin closes; 0 is 5 s.
	EndGrace time.Duration
	// OnWatch, if set, is told when the watch connection opens (true) and
	// ends (false); for tests.
	OnWatch func(open bool)
}

// Exit reasons.
const (
	ExitStdin   = "stdin closed"
	ExitAppGone = "Jenab quit"
)

// RunBridge serves the client until stdin closes or, unless
// StayWhenAppGoes, the app it reached goes away. It returns why it ended.
//
// From the start it keeps trying to open a watch connection to the app
// (every WatchRetry while the app is closed): so a bridge started before
// the app still sees the app quit later. When stdin closes, calls still
// running get EndGrace to answer before the bridge ends.
func RunBridge(ctx context.Context, o BridgeOptions) string {
	if o.Log == nil {
		o.Log = slog.New(slog.DiscardHandler)
	}
	if o.CallTimeout <= 0 {
		o.CallTimeout = 90 * time.Second
	}
	if o.WatchRetry <= 0 {
		o.WatchRetry = time.Second
	}
	if o.EndGrace <= 0 {
		o.EndGrace = 5 * time.Second
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	b := &bridge{o: o, ctx: ctx, cancel: cancel, kick: make(chan struct{}, 1)}
	b.sess.List = b.list
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		b.watchLoop()
	}()
	defer func() { <-watchDone }()

	lines := make(chan []byte)
	go func() {
		defer close(lines)
		r := bufio.NewReaderSize(o.In, 64<<10)
		for {
			line, err := readLine(r, maxLine)
			if err != nil {
				if !errors.Is(err, io.EOF) {
					o.Log.Warn("mcp bridge: reading stdin", "err", err)
				}
				return
			}
			if len(line) == 0 {
				continue
			}
			select {
			case lines <- line:
			case <-ctx.Done():
				return
			}
		}
	}()
	var wg sync.WaitGroup
	defer wg.Wait()
	for {
		select {
		case line, ok := <-lines:
			if !ok {
				// Let calls still running answer, for a while: a client
				// that writes its requests and closes stdin still gets them.
				idle := make(chan struct{})
				go func() {
					wg.Wait()
					close(idle)
				}()
				t := time.NewTimer(o.EndGrace)
				select {
				case <-idle:
				case <-t.C:
					o.Log.Info("mcp bridge: calls still running when stdin closed were stopped")
				case <-ctx.Done():
				}
				t.Stop()
				cancel(errors.New(ExitStdin))
				return ExitStdin
			}
			// Calls run side by side; the client matches answers by ID. Each
			// line is taken here, in order, so a cancel finds its call.
			answer := b.sess.Begin(ctx, line, b.call)
			wg.Add(1)
			go func() {
				defer wg.Done()
				if out := answer(); out != nil {
					b.write(out)
				}
			}()
		case <-ctx.Done():
			return context.Cause(ctx).Error()
		}
	}
}

type bridge struct {
	o      BridgeOptions
	ctx    context.Context
	cancel context.CancelCauseFunc
	sess   Session
	kick   chan struct{} // a call reached the app: try the watch now

	wmu sync.Mutex // one message at a time on stdout
}

func (b *bridge) write(msg []byte) {
	b.wmu.Lock()
	defer b.wmu.Unlock()
	if _, err := b.o.Out.Write(append(msg, '\n')); err != nil {
		b.o.Log.Warn("mcp bridge: writing stdout", "err", err)
	}
}

// reached tells the watch loop that the app answered, so it needn't wait
// out its retry.
func (b *bridge) reached() {
	select {
	case b.kick <- struct{}{}:
	default:
	}
}

// list is tools/list: the app's list when it runs, so it says whether
// writes are on; the read tools when it doesn't.
func (b *bridge) list(ctx context.Context) []Tool {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	r, err := Roundtrip(ctx, b.o.Dialer, Envelope{Op: "list"})
	if err != nil || r.Error != "" || len(r.Tools) == 0 {
		return ToolList(false)
	}
	b.reached()
	return r.Tools
}

func (b *bridge) call(ctx context.Context, client, tool string, args json.RawMessage) ToolResult {
	ctx, cancel := context.WithTimeout(ctx, b.o.CallTimeout)
	defer cancel()
	start := time.Now()
	r, err := Roundtrip(ctx, b.o.Dialer, Envelope{Op: "call", Client: client, Tool: tool, Args: args})
	b.o.Log.Info("mcp bridge: call", "tool", tool, "took", time.Since(start).Round(time.Microsecond), "err", err)
	switch {
	case errors.Is(err, ErrNotRunning):
		return TextResult(NotRunningText, true)
	case errors.Is(err, context.DeadlineExceeded):
		return TextResult(tool+" took longer than "+b.o.CallTimeout.String()+"; Jenab may be busy. Try again.", true)
	case errors.Is(err, context.Canceled):
		return TextResult(tool+" was stopped", true)
	case errors.Is(err, errCallTooLarge):
		return TextResult(err.Error(), true)
	case err != nil:
		return TextResult("Jenab didn't answer: "+err.Error(), true)
	case r.Error != "":
		return TextResult(r.Error, true)
	case r.Result == nil:
		return TextResult("Jenab gave an empty answer", true)
	}
	b.reached()
	return *r.Result
}

// watchAckWait bounds the wait for the app's {"watching":true}.
const watchAckWait = 10 * time.Second

// watchLoop keeps a watch connection to the app: it dials until the app
// takes a watch, then waits for the connection to end, which is the app
// going away. Then the bridge exits, or, staying, dials again. A watch the
// app refused (busy, or quitting) ends before its {"watching":true}: that
// is retried, never read as the app gone.
func (b *bridge) watchLoop() {
	for b.ctx.Err() == nil {
		c, r, err := b.openWatch()
		if err != nil {
			if !errors.Is(err, ErrNotRunning) && b.ctx.Err() == nil {
				b.o.Log.Debug("mcp bridge: watch", "err", err)
			}
			t := time.NewTimer(b.o.WatchRetry)
			select {
			case <-t.C:
			case <-b.kick:
				t.Stop()
			case <-b.ctx.Done():
				t.Stop()
				return
			}
			continue
		}
		if b.o.OnWatch != nil {
			b.o.OnWatch(true)
		}
		stop := context.AfterFunc(b.ctx, func() { c.Close() })
		_, _ = io.Copy(io.Discard, r) // ends when the app closes it, or quits
		stop()
		c.Close()
		if b.o.OnWatch != nil {
			b.o.OnWatch(false)
		}
		if b.ctx.Err() != nil {
			return
		}
		b.o.Log.Info("mcp bridge: Jenab went away")
		if !b.o.StayWhenAppGoes {
			b.cancel(errors.New(ExitAppGone))
			return
		}
	}
}

// openWatch dials the app and asks for a watch; it returns once the app
// has taken it.
func (b *bridge) openWatch() (Conn, *bufio.Reader, error) {
	c, err := b.o.Dialer.Dial(b.ctx)
	if err != nil {
		return nil, nil, err
	}
	e, _ := json.Marshal(Envelope{V: 1, Op: "watch", Token: tokenOf(c)})
	stopCtx := context.AfterFunc(b.ctx, func() { c.Close() })
	defer stopCtx()
	if _, err := c.Write(append(e, '\n')); err != nil {
		c.Close()
		return nil, nil, err
	}
	r := bufio.NewReaderSize(c, 4<<10)
	stop := watchdog(c, watchAckWait)
	line, err := readLine(r, 64<<10)
	stop()
	if err != nil {
		c.Close()
		return nil, nil, fmt.Errorf("the watch was refused: %w", err)
	}
	c.Clear()
	var rep Reply
	if err := json.Unmarshal(line, &rep); err != nil || !rep.Watching {
		c.Close()
		return nil, nil, fmt.Errorf("the watch was refused: %s", rep.Error)
	}
	return c, r, nil
}
