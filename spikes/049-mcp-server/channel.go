package mcpserver

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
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
// the next call without the bridge noticing, and costs one pipe open or
// TCP connect a call (SPIKE-049's numbers). On TCP each call also leaves
// a TIME_WAIT socket, so thousands of calls a minute can run out of ports.
//
// While a call runs, the app reads the connection for its end: when the
// bridge closes it (the client stopped the call, or timed out), the
// call's context is cancelled, so its query stops. That read is
// interrupted before the answer is written.

// Envelope is the bridge's request.
type Envelope struct {
	V      int             `json:"v"`
	Op     string          `json:"op"` // call, list or watch
	Token  string          `json:"token,omitempty"`
	Client string          `json:"client,omitempty"`
	Tool   string          `json:"tool,omitempty"`
	Args   json.RawMessage `json:"args,omitempty"`
}

// Reply is the app's answer.
type Reply struct {
	Result   *ToolResult `json:"result,omitempty"`
	Tools    []Tool      `json:"tools,omitempty"`
	Error    string      `json:"error,omitempty"`
	Watching bool        `json:"watching,omitempty"` // a watch was taken
}

// Limits of the channel.
const (
	// maxRequest bounds the request line, which the app reads before any
	// check (the TCP token is in it), so 64 waiting connections hold at
	// most 16 MB. A tool's arguments are far smaller: an SQL query, or the
	// 50 rows insert takes at most. The bridge refuses a bigger call itself,
	// with a clear error (Roundtrip).
	maxRequest = 256 << 10
	// maxLine bounds an answer the bridge reads, and a client's message:
	// a tool result is far smaller (the agent's results are bounded).
	maxLine = 8 << 20
	// firstLineWait is how long a new connection has to send its request,
	// before any check: one that sends nothing is closed
	// (Server.FirstLineWait).
	firstLineWait = 5 * time.Second
	// writeWait bounds writing an answer to a bridge that doesn't read.
	writeWait = 30 * time.Second
	// endWait is how long the app waits for the bridge to close its end
	// after the answer, so the bridge has read it, before it lets go.
	endWait = 5 * time.Second
	// maxPending is the most connections whose request isn't read yet;
	// more are closed at once.
	maxPending = 64
	// maxCalls is the most calls (and lists) running at once; more get
	// busyText.
	maxCalls = 64
	// maxWatches is the most watch connections at once; more are refused.
	maxWatches = 64
)

// busyText is the answer to a call past maxCalls.
const busyText = "Jenab is busy: too many MCP calls at once. Try again in a moment."

// Conn is one connection of the channel.
type Conn interface {
	io.ReadWriteCloser
	// Interrupt makes a blocked Read or Write, and any later one, return
	// an error, until Clear.
	Interrupt()
	Clear()
}

// tokenOf is the token a connection's requests carry: TCP connections
// carry the one read from the app's file when they were dialed, so a
// restart between two dials can't mix them up. Pipes carry none.
func tokenOf(c Conn) string {
	if t, ok := c.(interface{ Token() string }); ok {
		return t.Token()
	}
	return ""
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

// Listener gives the app the bridge's connections.
type Listener interface {
	Accept() (Conn, error)
	Close() error
	Addr() string
}

// Server serves the channel in the app.
type Server struct {
	Tools  *Tools
	Writes bool   // the spike's write tool runs
	Token  string // checked on each request; "" checks none (the pipe, whose ACL is the check)
	Log    *slog.Logger
	// FirstLineWait overrides firstLineWait; for tests.
	FirstLineWait time.Duration

	pending atomic.Int32 // connections whose request isn't read yet
	calls   atomic.Int32 // calls and lists running

	mu      sync.Mutex
	watches map[Conn]struct{}
	closed  bool
}

// Counts is how many connections wait for their request, how many calls
// run and how many watches are open; for tests.
func (s *Server) Counts() (pending, calls, watches int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return int(s.pending.Load()), int(s.calls.Load()), len(s.watches)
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
			s.Log.Warn("mcp: accept", "err", err)
			time.Sleep(50 * time.Millisecond)
			continue
		}
		if s.pending.Add(1) > maxPending {
			s.pending.Add(-1)
			s.Log.Warn("mcp: too many connections wait for their request; one was closed")
			c.Close()
			continue
		}
		go s.serve(ctx, c)
	}
}

// Close ends the watch connections, so each bridge sees the app go.
func (s *Server) Close() {
	s.mu.Lock()
	s.closed = true
	ws := s.watches
	s.watches = nil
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
	line, err := readLine(r, maxRequest)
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
	if s.Token != "" && subtle.ConstantTimeCompare([]byte(e.Token), []byte(s.Token)) != 1 {
		s.Log.Warn("mcp: a request without the token was refused")
		s.reply(c, r, Reply{Error: "refused: the request has no valid token"})
		return
	}
	switch e.Op {
	case "watch":
		s.watch(c, r)
	case "list", "call":
		if s.calls.Add(1) > maxCalls {
			s.calls.Add(-1)
			s.Log.Warn("mcp: too many calls at once; one was refused")
			s.reply(c, r, Reply{Error: busyText})
			return
		}
		defer s.calls.Add(-1)
		if e.Op == "list" {
			s.reply(c, r, Reply{Tools: ToolList(s.Writes)})
			return
		}
		s.call(ctx, c, r, e)
	default:
		s.reply(c, r, Reply{Error: "unknown op " + e.Op})
	}
}

// watch holds a watch connection until the bridge or the app goes.
func (s *Server) watch(c Conn, r *bufio.Reader) {
	s.mu.Lock()
	if s.closed || len(s.watches) >= maxWatches {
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
	cctx, cancel := context.WithCancel(ctx)
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		var b [1]byte
		if _, err := r.Read(b[:]); err != nil && !errors.Is(err, errInterrupted) && !errors.Is(err, os.ErrDeadlineExceeded) {
			cancel()
		}
	}()
	res := s.Tools.Call(cctx, ClientName(e.Client), e.Tool, e.Args, s.Writes)
	interruptUntil(c, ended)
	c.Clear()
	gone := cctx.Err() != nil
	cancel()
	if gone {
		s.Log.Info("mcp: a call was stopped by its client", "tool", e.Tool)
		c.Close()
		return
	}
	s.reply(c, r, Reply{Result: &res})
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
	Name() string
}

// errCallTooLarge is a call past maxRequest, refused before it is sent.
var errCallTooLarge = errors.New("the call is too large")

// ErrNotRunning is a dial that found no app.
var ErrNotRunning = errors.New("Jenab isn't running")

// Roundtrip sends e and reads the reply on a new connection. When ctx
// ends first, the connection is closed, which stops the call in the app.
func Roundtrip(ctx context.Context, d Dialer, e Envelope) (Reply, error) {
	if ctx.Err() != nil {
		return Reply{}, ctx.Err()
	}
	c, err := d.Dial(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return Reply{}, ctx.Err()
		}
		return Reply{}, err
	}
	defer c.Close()
	e.V, e.Token = 1, tokenOf(c)
	b, _ := json.Marshal(e)
	if len(b) >= maxRequest {
		return Reply{}, fmt.Errorf("%w: %d KiB, and Jenab takes at most %d KiB in one call. Send less at once", errCallTooLarge, (len(b)+1023)>>10, maxRequest>>10)
	}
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
		return Reply{}, fmt.Errorf("Jenab closed the connection before it answered: %w", err)
	}
	var r Reply
	if err := json.Unmarshal(line, &r); err != nil {
		return Reply{}, fmt.Errorf("Jenab's answer isn't JSON: %w", err)
	}
	return r, nil
}

// --- loopback TCP ---

// TCPFile is where the app writes its port and token, in the app's data
// root (paths.Root), as the bench gets JENAB_BENCH_TOKEN.
const TCPFile = "mcp-spike.json"

// tcpInfo is the file's content.
type tcpInfo struct {
	Port  int    `json:"port"`
	Token string `json:"token"`
	PID   int    `json:"pid"`
}

// tcpConn is a TCP connection whose Interrupt sets a deadline in the past.
// On the bridge's side it carries the token read with its port.
type tcpConn struct {
	net.Conn
	tok string
}

func (c tcpConn) Interrupt()    { c.SetDeadline(time.Unix(1, 0)) }
func (c tcpConn) Clear()        { c.SetDeadline(time.Time{}) }
func (c tcpConn) Token() string { return c.tok }

type tcpListener struct {
	ln   net.Listener
	file string
}

// ListenTCP listens on a random loopback port and writes the port and a
// new token to root\mcp-spike.json. The token is returned for the Server.
func ListenTCP(root string) (Listener, string, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, "", err
	}
	tok := NewToken()
	info := tcpInfo{Port: ln.Addr().(*net.TCPAddr).Port, Token: tok, PID: os.Getpid()}
	b, _ := json.Marshal(info)
	file := filepath.Join(root, TCPFile)
	if err := writeFileAtomic(file, b); err != nil {
		ln.Close()
		return nil, "", err
	}
	return &tcpListener{ln: ln, file: file}, tok, nil
}

func (l *tcpListener) Accept() (Conn, error) {
	c, err := l.ln.Accept()
	if err != nil {
		return nil, err
	}
	return tcpConn{Conn: c}, nil
}

func (l *tcpListener) Addr() string { return l.ln.Addr().String() }
func (l *tcpListener) Close() error {
	os.Remove(l.file)
	return l.ln.Close()
}

// NewToken is 32 random bytes as hex.
func NewToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// writeFileAtomic writes path through path.tmp, and removes the .tmp when
// that fails.
func writeFileAtomic(path string, b []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// TCPDialer reads the app's file on each dial, so a restarted app, with
// a new port and token, is found again. Each connection carries the token
// read with its port.
type TCPDialer struct {
	Root string
}

func (d *TCPDialer) Name() string { return "tcp" }

func (d *TCPDialer) Dial(ctx context.Context) (Conn, error) {
	b, err := os.ReadFile(filepath.Join(d.Root, TCPFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotRunning
	}
	if err != nil {
		return nil, err
	}
	var info tcpInfo
	if err := json.Unmarshal(b, &info); err != nil || info.Port == 0 {
		return nil, ErrNotRunning
	}
	var nd net.Dialer
	c, err := nd.DialContext(ctx, "tcp", fmt.Sprintf("127.0.0.1:%d", info.Port))
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if isRefused(err) {
			// A file left by an app that crashed: nothing listens.
			return nil, ErrNotRunning
		}
		return nil, fmt.Errorf("connecting to Jenab: %w", err)
	}
	return tcpConn{Conn: c, tok: info.Token}, nil
}
