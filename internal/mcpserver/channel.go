package mcpserver

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

// The channel between the bridge and the app: one JSON line from the
// bridge, one JSON line back, on a connection of its own for each call.
// A "watch" connection gets one line back, {"watching":true}, and then
// stays open with nothing on it: when the app quits it ends, and the
// bridge knows the app went away. A watch that ends before that line was
// refused (the app is busy, or quitting), which the bridge retries and
// never reads as the app gone.
//
// A connection per call keeps the I/O simple, lets a restarted app answer
// the next call without the bridge noticing, and costs one pipe open a
// call (SPIKE-049: about 1 ms).
//
// While a call runs, the app reads the connection for its end: when the
// bridge closes it (the client stopped the call, or timed out), the
// call's context is cancelled, so its query stops. That read is
// interrupted before the answer is written.

// Envelope is the bridge's request.
type Envelope struct {
	V      int             `json:"v"`
	Op     string          `json:"op"` // call or watch
	Client string          `json:"client,omitempty"`
	Tool   string          `json:"tool,omitempty"`
	Args   json.RawMessage `json:"args,omitempty"`
}

// Reply is the app's answer.
type Reply struct {
	Result   *ToolResult `json:"result,omitempty"`
	Error    string      `json:"error,omitempty"`
	Watching bool        `json:"watching,omitempty"` // a watch was taken
}

// Limits of the channel (SPEC 8.12).
const (
	// MaxRequest bounds the request line, which the app reads before
	// anything else, so 64 waiting connections hold at most 16 MB. A
	// read tool's arguments are far smaller. The bridge refuses a bigger
	// call itself, with a clear error (Roundtrip).
	MaxRequest = 256 << 10
	// maxLine bounds an answer the bridge reads: a tool result is far
	// smaller (the agent's results are bounded).
	maxLine = 8 << 20
	// firstLineWait is how long a new connection has to send its request:
	// one that sends nothing is closed (Server.FirstLineWait).
	firstLineWait = 5 * time.Second
	// writeWait bounds writing an answer to a bridge that doesn't read.
	writeWait = 30 * time.Second
	// endWait is how long the app waits for the bridge to close its end
	// after the answer, so the bridge has read it, before it lets go.
	endWait = 5 * time.Second
	// MaxPending is the most connections whose request isn't read yet;
	// more are closed at once.
	MaxPending = 64
	// MaxCalls is the most calls running at once; more get busyText.
	MaxCalls = 64
	// MaxWatches is the most watch connections at once; more are refused.
	MaxWatches = 64
)

// busyText is the answer to a call past MaxCalls.
const busyText = "Jenab is busy: too many MCP calls at once. Try again in a moment."

// Conn is one connection of the channel.
type Conn interface {
	io.ReadWriteCloser
	// Interrupt makes a blocked Read or Write, and any later one, return
	// an error, until Clear.
	Interrupt()
	Clear()
}

// interruptUntil interrupts c until done is closed: an interrupt can
// come just before the blocking call starts, and miss it.
func interruptUntil(c Conn, done <-chan struct{}) {
	for {
		c.Interrupt()
		select {
		case <-done:
			return
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// watchdog interrupts c if stop isn't called within d. stop returns once
// no interrupt is left to come, so a Clear after it holds.
func watchdog(c Conn, d time.Duration) (stop func()) {
	stopped := make(chan struct{})
	finished := make(chan struct{})
	t := time.AfterFunc(d, func() {
		defer close(finished)
		interruptUntil(c, stopped)
	})
	return sync.OnceFunc(func() {
		close(stopped)
		if !t.Stop() { // it fired: wait for its last interrupt
			<-finished
		}
	})
}

// Listener gives the app the bridges' connections.
type Listener interface {
	Accept() (Conn, error)
	Close() error
	Addr() string
}

// Server serves the channel in the app.
type Server struct {
	Call Caller
	Log  *slog.Logger
	// FirstLineWait overrides firstLineWait; for tests.
	FirstLineWait time.Duration
	// afterRun, if set, runs as a call's tool has returned; for tests.
	afterRun func()

	pending atomic.Int32 // connections whose request isn't read yet
	calls   atomic.Int32 // calls running

	mu      sync.Mutex
	watches map[Conn]struct{}
	closed  bool
	quit    context.Context // done once Close is called
	quitFn  context.CancelFunc
}

// errClientGone and errClosing are why a call's context ends: its bridge
// went away, or the server closed.
var (
	errClientGone = errors.New("the bridge went away")
	errClosing    = errors.New("the server closed")
)

// ClosingText is the answer to a call stopped by Close: the app quits,
// or its setting was turned off.
const ClosingText = " was stopped: Jenab is closing, or stopped letting other apps read its projects."

// quitCtx is done once Close is called.
func (s *Server) quitCtx() context.Context {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.quit == nil {
		s.quit, s.quitFn = context.WithCancel(context.Background())
		if s.closed {
			s.quitFn()
		}
	}
	return s.quit
}

// Counts is how many connections wait for their request, how many calls
// run and how many watches are open; for tests.
func (s *Server) Counts() (pending, calls, watches int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return int(s.pending.Load()), int(s.calls.Load()), len(s.watches)
}

func (s *Server) log() *slog.Logger {
	if s.Log == nil {
		return slog.New(slog.DiscardHandler)
	}
	return s.Log
}

// Serve accepts connections until l is closed.
func (s *Server) Serve(ctx context.Context, l Listener) error {
	for {
		c, err := l.Accept()
		if err != nil {
			s.mu.Lock()
			closed := s.closed
			s.mu.Unlock()
			if closed || errors.Is(err, net.ErrClosed) {
				return nil
			}
			s.log().Warn("mcp: accept", "err", err)
			time.Sleep(50 * time.Millisecond)
			continue
		}
		if s.pending.Add(1) > MaxPending {
			s.pending.Add(-1)
			s.log().Warn("mcp: too many connections wait for their request; one was closed")
			c.Close()
			continue
		}
		go s.serve(ctx, c)
	}
}

// Close ends the watch connections, so each bridge sees the app go, and
// refuses new watches. Calls still running are stopped, and each answers
// with ClosingText. It doesn't wait for them.
func (s *Server) Close() {
	s.mu.Lock()
	s.closed = true
	ws := s.watches
	s.watches = nil
	if s.quitFn != nil {
		s.quitFn()
	}
	s.mu.Unlock()
	for c := range ws {
		c.Close()
	}
}

func (s *Server) serve(ctx context.Context, c Conn) {
	r := bufio.NewReaderSize(c, 4<<10)
	first := firstLineWait
	if s.FirstLineWait > 0 {
		first = s.FirstLineWait
	}
	stop := watchdog(c, first)
	line, err := readLine(r, MaxRequest)
	stop()
	s.pending.Add(-1)
	if err != nil {
		c.Close()
		return
	}
	c.Clear()
	var e Envelope
	if err := json.Unmarshal(line, &e); err != nil || e.V != 1 {
		s.reply(c, r, Reply{Error: "not a Jenab MCP bridge request"})
		return
	}
	switch e.Op {
	case "watch":
		s.watch(c, r)
	case "call":
		if s.calls.Add(1) > MaxCalls {
			s.calls.Add(-1)
			s.log().Warn("mcp: too many calls at once; one was refused")
			s.reply(c, r, Reply{Error: busyText})
			return
		}
		defer s.calls.Add(-1)
		s.call(ctx, c, r, e)
	default:
		s.reply(c, r, Reply{Error: "unknown op " + e.Op})
	}
}

// watch holds a watch connection until the bridge or the app goes.
func (s *Server) watch(c Conn, r *bufio.Reader) {
	s.mu.Lock()
	if s.closed || len(s.watches) >= MaxWatches {
		s.mu.Unlock()
		s.reply(c, r, Reply{Error: "refused: too many watches, or Jenab is quitting"})
		return
	}
	if s.watches == nil {
		s.watches = map[Conn]struct{}{}
	}
	s.watches[c] = struct{}{}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.watches, c)
		s.mu.Unlock()
		c.Close()
	}()
	b, _ := json.Marshal(Reply{Watching: true})
	stop := watchdog(c, writeWait)
	_, err := c.Write(append(b, '\n'))
	stop()
	if err != nil {
		return
	}
	c.Clear()
	// Nothing more comes; the read ends when the bridge goes, or when
	// Close closes c.
	_, _ = io.Copy(io.Discard, r)
}

// call runs one tool call. It stops when the bridge closes the connection.
func (s *Server) call(ctx context.Context, c Conn, r *bufio.Reader, e Envelope) {
	cctx, cancel := context.WithCancelCause(ctx)
	stopQuit := context.AfterFunc(s.quitCtx(), func() { cancel(errClosing) })
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		var b [1]byte
		if _, err := r.Read(b[:]); err != nil && !errors.Is(err, errInterrupted) && !errors.Is(err, os.ErrDeadlineExceeded) {
			cancel(errClientGone)
		}
	}()
	res := s.run(cctx, e)
	// Why the call ended is taken as the tool returned: a Close that
	// lands after it (before stopQuit) doesn't replace a real result.
	stopped := errors.Is(context.Cause(cctx), errClosing)
	if s.afterRun != nil {
		s.afterRun()
	}
	stopQuit()
	interruptUntil(c, ended)
	c.Clear()
	why := context.Cause(cctx)
	cancel(nil)
	// A call Close stopped answers with ClosingText; one whose tool still
	// returned a result that isn't an error keeps it.
	if stopped && res.IsError {
		res = TextResult(e.Tool+ClosingText, true)
	}
	if errors.Is(why, errClientGone) {
		s.log().Info("mcp: a call was stopped by its client", "tool", e.Tool)
		c.Close()
		return
	}
	s.reply(c, r, Reply{Result: &res})
}

// waitCalls waits until no call runs, so the answers of the calls Close
// stopped have been written, or until d has passed.
func (s *Server) waitCalls(d time.Duration) {
	deadline := time.Now().Add(d)
	for s.calls.Load() > 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
}

// run runs e's tool; a panic is an error result.
func (s *Server) run(ctx context.Context, e Envelope) (res ToolResult) {
	defer func() {
		if p := recover(); p != nil {
			s.log().Error("mcp: tool panicked", "tool", e.Tool, "panic", p)
			res = TextResult(e.Tool+" failed inside Jenab; the app's log has the details.", true)
		}
	}()
	if s.Call == nil {
		return TextResult("Jenab can't run tools for other apps yet", true)
	}
	return s.Call(ctx, ClientName(e.Client), e.Tool, e.Args)
}

// reply writes r and waits, a little, for the bridge to close its end,
// so the bridge has read it; then it lets go. Neither waits forever.
func (s *Server) reply(c Conn, rd *bufio.Reader, r Reply) {
	defer c.Close()
	b, _ := json.Marshal(r)
	stop := watchdog(c, writeWait)
	_, err := c.Write(append(b, '\n'))
	stop()
	if err != nil {
		return
	}
	c.Clear()
	stop = watchdog(c, endWait)
	_, _ = io.Copy(io.Discard, rd)
	stop()
}

// errInterrupted is a Read or Write that Interrupt stopped.
var errInterrupted = errors.New("interrupted")

// errTooLong is a line past its limit.
var errTooLong = errors.New("line too long")

// readLine reads one line of at most max bytes.
func readLine(r *bufio.Reader, max int) ([]byte, error) {
	var out []byte
	for {
		part, isPrefix, err := r.ReadLine()
		if err != nil {
			return nil, err
		}
		out = append(out, part...)
		if len(out) > max {
			return nil, errTooLong
		}
		if !isPrefix {
			return out, nil
		}
	}
}

// Dialer opens a connection to the app; ErrNotRunning when no app listens.
type Dialer interface {
	Dial(ctx context.Context) (Conn, error)
}

// ErrCallTooLarge is a call past MaxRequest, refused before it is sent.
var ErrCallTooLarge = errors.New("the call is too large")

// ErrNotRunning is a dial that found no app listening: Jenab isn't
// running, or its setting is off.
var ErrNotRunning = errors.New("no Jenab listens")

// ErrClosedByApp is a dial whose connection the app closed at once, before
// the dialer could check it: the app is at a cap, or quitting.
var ErrClosedByApp = errors.New("the app closed the connection at once; Jenab may be busy or quitting")

// Roundtrip sends e and reads the reply on a new connection. When ctx
// ends first, the connection is closed, which stops the call in the app.
func Roundtrip(ctx context.Context, d Dialer, e Envelope) (Reply, error) {
	if ctx.Err() != nil {
		return Reply{}, ctx.Err()
	}
	e.V = 1
	b, _ := json.Marshal(e)
	if len(b) >= MaxRequest {
		return Reply{}, fmt.Errorf("%w: %d KiB, and Jenab takes at most %d KiB in one call. Send less at once", ErrCallTooLarge, (len(b)+1023)>>10, MaxRequest>>10)
	}
	c, err := d.Dial(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return Reply{}, ctx.Err()
		}
		return Reply{}, err
	}
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	if _, err := c.Write(append(b, '\n')); err != nil {
		if ctx.Err() != nil {
			return Reply{}, ctx.Err()
		}
		return Reply{}, fmt.Errorf("sending to Jenab: %w", err)
	}
	line, err := readLine(bufio.NewReaderSize(c, 64<<10), maxLine)
	if err != nil {
		if ctx.Err() != nil {
			return Reply{}, ctx.Err()
		}
		return Reply{}, fmt.Errorf("the connection closed before Jenab answered: %w", err)
	}
	var r Reply
	if err := json.Unmarshal(line, &r); err != nil {
		return Reply{}, fmt.Errorf("the answer from Jenab isn't JSON: %w", err)
	}
	return r, nil
}
