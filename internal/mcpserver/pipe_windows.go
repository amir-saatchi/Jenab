package mcpserver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The named pipe: \\.\pipe\jenab-mcp-<hash>, the hash of the user's SID
// and the app's data root, so two data roots (a scratch one, the user's)
// never meet.
//
//   - Its owner is set to the user and its DACL allows only the user
//     (protected, so nothing is inherited). The owner is explicit because
//     an elevated app's default owner is Administrators, which the
//     bridge's owner check would refuse.
//   - Its label is medium, no-read-up and no-write-up: a low-integrity
//     process can't open it at all, not even to read (which would hold an
//     instance and a slot), and an elevated app's pipe is still open to
//     the user's medium-integrity bridge.
//   - Remote clients are rejected, and the app creates the first instance
//     with FILE_FLAG_FIRST_PIPE_INSTANCE, so it fails when another
//     process made the name first.
//   - The bridge checks that the pipe it opened is owned by the user, so
//     a pipe another user made first is refused, and opens it with
//     SECURITY_IDENTIFICATION, so the app can't act as the bridge's user.

// userSID is the current user's SID as text.
func userSID() (string, error) {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", err
	}
	return u.User.Sid.String(), nil
}

// pipeName is the app's pipe for a data root.
func pipeName(root string) (string, error) {
	sid, err := userSID()
	if err != nil {
		return "", err
	}
	h := sha256.Sum256([]byte(sid + "|" + strings.ToLower(root)))
	return `\\.\pipe\jenab-mcp-` + hex.EncodeToString(h[:8]), nil
}

// pipeSDDL is the pipe's security: owned by sid, only sid has access,
// nothing inherited, medium integrity with no read up and no write up.
func pipeSDDL(sid string) string {
	return "O:" + sid + "D:P(A;;GA;;;" + sid + ")S:(ML;;NRNW;;;ME)"
}

const pipeBuf = 64 << 10

// Both ends of the pipe use overlapped handles. A cancel (CancelIoEx) of
// a synchronous handle can block while it races a read or write starting
// or ending on another thread: in SPIKE-049's tests it blocked 10 s, until
// the app's call ended. On overlapped handles a cancel only asks, and the
// waiting read or write ends with ERROR_OPERATION_ABORTED.

type pipeListener struct {
	name string
	sa   *windows.SecurityAttributes

	mu      sync.Mutex
	first   bool
	closed  bool
	pending windows.Handle // the instance the next Accept waits on
	waitH   windows.Handle // the instance an Accept waits on in ConnectNamedPipe
}

// Listen makes the app's pipe for the data root. It fails if the name is
// taken, by another copy or another process.
func Listen(root string) (Listener, error) {
	name, err := pipeName(root)
	if err != nil {
		return nil, err
	}
	sid, err := userSID()
	if err != nil {
		return nil, err
	}
	sd, err := windows.SecurityDescriptorFromString(pipeSDDL(sid))
	if err != nil {
		return nil, err
	}
	l := &pipeListener{name: name, first: true,
		sa: &windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}}
	// Make the first instance now, so a taken name fails here.
	h, err := l.create()
	if err != nil {
		return nil, fmt.Errorf("the pipe %s can't be made (another program may hold the name): %w", name, err)
	}
	l.pending = h
	return l, nil
}

func (l *pipeListener) create() (windows.Handle, error) {
	n, _ := windows.UTF16PtrFromString(l.name)
	flags := uint32(windows.PIPE_ACCESS_DUPLEX | windows.FILE_FLAG_OVERLAPPED)
	if l.first {
		flags |= windows.FILE_FLAG_FIRST_PIPE_INSTANCE
		l.first = false
	}
	return windows.CreateNamedPipe(n, flags,
		windows.PIPE_TYPE_BYTE|windows.PIPE_READMODE_BYTE|windows.PIPE_WAIT|windows.PIPE_REJECT_REMOTE_CLIENTS,
		windows.PIPE_UNLIMITED_INSTANCES, pipeBuf, pipeBuf, 0, l.sa)
}

func (l *pipeListener) Addr() string { return l.name }

// ioOp is the event and OVERLAPPED for one overlapped call at a time. A
// conn keeps one for its reads and one for its writes, so a call costs no
// CreateEvent and CloseHandle; ReadFile and WriteFile reset the event as
// they start.
type ioOp struct {
	ev windows.Handle
	ov *windows.Overlapped // on the heap: the kernel writes to it until the call ends
}

func newOp() (*ioOp, error) {
	ev, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return nil, err
	}
	return &ioOp{ev: ev, ov: &windows.Overlapped{HEvent: ev}}, nil
}

func (o *ioOp) close() { windows.CloseHandle(o.ev) }

// statusPending (STATUS_PENDING) is in Overlapped.Internal while the
// kernel still runs the call.
const statusPending = 0x103

// stuckOps holds the ops whose call may still run in the kernel after a
// failed wait, so the event stays open and the GC never frees an
// OVERLAPPED the kernel may still write to. It only grows on a failure
// that shouldn't happen.
var stuckOps struct {
	sync.Mutex
	ops []*ioOp
}

// run issues one overlapped call on h with o and waits for it; n is the
// bytes moved. pending, if set, runs once the call is pending and before
// the wait. stuck reports that the wait failed while the call may still
// run: o is then kept in stuckOps, and the caller must drop it.
func (o *ioOp) run(h windows.Handle, start func(ov *windows.Overlapped) error, pending func(ov *windows.Overlapped)) (n uint32, stuck bool, err error) {
	*o.ov = windows.Overlapped{HEvent: o.ev}
	err = start(o.ov)
	if err != nil && !errors.Is(err, windows.ERROR_IO_PENDING) {
		return 0, false, err
	}
	if err != nil && pending != nil {
		pending(o.ov)
	}
	err = windows.GetOverlappedResult(h, o.ov, &n, true)
	if err != nil && o.ov.Internal == statusPending {
		slog.Warn("mcp: waiting on a pipe call failed while it still runs; its event and OVERLAPPED are kept", "err", err)
		stuckOps.Lock()
		stuckOps.ops = append(stuckOps.ops, o)
		stuckOps.Unlock()
		return n, true, err
	}
	return n, false, err
}

// Accept waits for a bridge. Whatever ConnectNamedPipe gives, the next
// instance is made before Accept returns, unless the listener is closed:
// with none waiting, a bridge would find no pipe and think the app isn't
// running. A client that connected and left before Accept saw it
// (ERROR_NO_DATA) is dropped, and Accept waits on.
func (l *pipeListener) Accept() (Conn, error) {
	for {
		l.mu.Lock()
		if l.closed {
			l.mu.Unlock()
			return nil, net.ErrClosed
		}
		h := l.pending
		l.pending = 0
		if h == 0 {
			var err error
			if h, err = l.create(); err != nil {
				l.mu.Unlock()
				return nil, err
			}
		}
		l.waitH = h
		l.mu.Unlock()
		o, err := newOp()
		if err != nil {
			l.mu.Lock()
			l.waitH = 0
			if l.closed {
				windows.CloseHandle(h)
			} else {
				l.pending = h // the next Accept waits on it
			}
			l.mu.Unlock()
			return nil, err
		}
		// A Close between the Unlock above and ConnectNamedPipe cancels
		// nothing, so once the connect is pending Accept looks at closed
		// again, under the lock: either it sees Close, or Close comes
		// after and its cancel finds the connect.
		_, stuck, err := o.run(h, func(ov *windows.Overlapped) error { return windows.ConnectNamedPipe(h, ov) },
			func(ov *windows.Overlapped) {
				l.mu.Lock()
				if l.closed {
					_ = windows.CancelIoEx(h, ov)
				}
				l.mu.Unlock()
			})
		if !stuck {
			o.close()
		}
		l.mu.Lock()
		l.waitH = 0
		closed := l.closed
		if !closed {
			// If this fails, the next Accept tries again.
			if next, err := l.create(); err == nil {
				l.pending = next
			}
		}
		l.mu.Unlock()
		connected := err == nil || errors.Is(err, windows.ERROR_PIPE_CONNECTED)
		if closed || !connected {
			windows.DisconnectNamedPipe(h)
			windows.CloseHandle(h)
		}
		switch {
		case closed:
			return nil, net.ErrClosed
		case errors.Is(err, windows.ERROR_NO_DATA):
			continue // a client came and went: wait for the next
		case !connected:
			return nil, err
		}
		return &pipeConn{h: h, server: true}, nil
	}
}

// Close removes the waiting instance: it closes it when no Accept waits
// on it, and else cancels the waiting ConnectNamedPipe, so Accept closes
// it. Accept checks closed first, so the cancel never shows as an error.
func (l *pipeListener) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return nil
	}
	l.closed = true
	if l.pending != 0 {
		windows.CloseHandle(l.pending)
		l.pending = 0
	}
	if l.waitH != 0 {
		_ = windows.CancelIoEx(l.waitH, nil)
	}
	return nil
}

// pipeConn is one end of a pipe, on an overlapped handle. One Read and one
// Write may run at once; Interrupt cancels both.
//
// A cancel can come just before the other goroutine issues its read, and
// miss it; so busy counts the calls in progress (Interrupt's own cancel
// too), and Close cancels until none is left before it closes the handle.
type pipeConn struct {
	h           windows.Handle
	server      bool
	interrupted atomic.Bool
	closed      atomic.Bool
	busy        atomic.Int32
	once        sync.Once
	// rd and wr are the ops of the one Read and the one Write; made on
	// first use, closed by finish.
	rd, wr *ioOp
	// abandoned is set when Close gave up: the last call to end closes the
	// handle then.
	abandoned atomic.Bool
	finished  sync.Once
	closeErr  error
}

// closeGiveUp is how long Close cancels a read or write that won't end
// before it gives up and leaves the handle to the call's end. A var for
// the tests.
var closeGiveUp = 5 * time.Second

// enter starts a Read, Write or Interrupt: it fails once the conn is
// closed. Close sets closed before it looks at busy, and enter adds to
// busy before it looks at closed, so one of them sees the other.
func (c *pipeConn) enter() error {
	c.busy.Add(1)
	if c.closed.Load() {
		c.exit()
		return net.ErrClosed
	}
	return nil
}

// exit ends what enter started. The last call to end after Close gave up
// closes the handle.
func (c *pipeConn) exit() {
	if c.busy.Add(-1) == 0 && c.abandoned.Load() {
		c.finish()
	}
}

// finish disconnects and closes the handle and the ops' events, once, when
// no call is left.
func (c *pipeConn) finish() error {
	c.finished.Do(func() {
		if c.server {
			windows.DisconnectNamedPipe(c.h)
		}
		c.closeErr = windows.CloseHandle(c.h)
		for _, o := range []*ioOp{c.rd, c.wr} {
			if o != nil {
				o.close()
			}
		}
	})
	return c.closeErr
}

func (c *pipeConn) Interrupt() {
	c.interrupted.Store(true)
	if c.enter() != nil {
		return
	}
	defer c.exit()
	_ = windows.CancelIoEx(c.h, nil)
}

func (c *pipeConn) Clear() { c.interrupted.Store(false) }

// do runs one read or write with the op in *op, made on first use. A stuck
// op is dropped, and the next call makes a new one.
func (c *pipeConn) do(op **ioOp, start func(ov *windows.Overlapped) error) (uint32, error) {
	if *op == nil {
		o, err := newOp()
		if err != nil {
			return 0, err
		}
		*op = o
	}
	n, stuck, err := (*op).run(c.h, start, nil)
	if stuck {
		*op = nil
	}
	return n, err
}

func (c *pipeConn) Read(b []byte) (int, error) {
	if err := c.enter(); err != nil {
		return 0, err
	}
	defer c.exit()
	if c.interrupted.Load() {
		return 0, errInterrupted
	}
	if len(b) == 0 {
		return 0, nil
	}
	n, err := c.do(&c.rd, func(ov *windows.Overlapped) error { return windows.ReadFile(c.h, b, nil, ov) })
	switch {
	case errors.Is(err, windows.ERROR_OPERATION_ABORTED):
		return int(n), errInterrupted
	case errors.Is(err, windows.ERROR_BROKEN_PIPE), errors.Is(err, windows.ERROR_PIPE_NOT_CONNECTED), err == nil && n == 0:
		return int(n), io.EOF
	case errors.Is(err, windows.ERROR_INVALID_HANDLE):
		return int(n), net.ErrClosed
	}
	return int(n), err
}

func (c *pipeConn) Write(b []byte) (int, error) {
	if err := c.enter(); err != nil {
		return 0, err
	}
	defer c.exit()
	if c.interrupted.Load() {
		return 0, errInterrupted
	}
	n, err := c.do(&c.wr, func(ov *windows.Overlapped) error { return windows.WriteFile(c.h, b, nil, ov) })
	if errors.Is(err, windows.ERROR_OPERATION_ABORTED) {
		return int(n), errInterrupted
	}
	return int(n), err
}

// errAbandoned is Close's error when a read or write wouldn't stop.
var errAbandoned = errors.New("a pipe read or write couldn't be stopped in time; the handle is closed when it ends")

// Close never blocks for long: it cancels the I/O on the handle until none
// is left, and the server side disconnects without FlushFileBuffers (which
// waits for the bridge to read). The server waits for the bridge's end,
// bounded, before it closes (Server.reply), so the answer isn't lost. If a
// read or write still runs after closeGiveUp, Close logs it and returns;
// the handle is closed when that call ends (exit).
func (c *pipeConn) Close() error {
	var err error
	c.once.Do(func() {
		c.closed.Store(true)
		deadline := time.Now().Add(closeGiveUp)
		for c.busy.Load() > 0 {
			if time.Now().After(deadline) {
				c.abandoned.Store(true)
				// exit looks at abandoned after busy, Close at busy after
				// abandoned: a call that ended just now is seen by one.
				if c.busy.Load() == 0 {
					break
				}
				slog.Warn("mcp: a pipe read or write couldn't be stopped; its handle is closed when it ends", "busy", c.busy.Load())
				err = errAbandoned
				return
			}
			_ = windows.CancelIoEx(c.h, nil)
			time.Sleep(time.Millisecond)
		}
		err = c.finish()
	})
	return err
}

var (
	modkernel32       = windows.NewLazySystemDLL("kernel32.dll")
	procWaitNamedPipe = modkernel32.NewProc("WaitNamedPipeW")
)

// openPipe opens the pipe, waiting while every instance is busy until ctx
// ends or, at most, 2 s.
func openPipe(ctx context.Context, name string) (*pipeConn, error) {
	n, _ := windows.UTF16PtrFromString(name)
	deadline := time.Now().Add(2 * time.Second)
	for {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		h, err := windows.CreateFile(n, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING,
			windows.FILE_FLAG_OVERLAPPED|windows.SECURITY_SQOS_PRESENT|windows.SECURITY_IDENTIFICATION, 0)
		if err == nil {
			return &pipeConn{h: h}, nil
		}
		if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
			return nil, ErrNotRunning
		}
		if !errors.Is(err, windows.ERROR_PIPE_BUSY) || time.Now().After(deadline) {
			return nil, err
		}
		// Short waits, so a cancelled ctx is seen soon.
		procWaitNamedPipe.Call(uintptr(unsafe.Pointer(n)), uintptr(50))
	}
}

// pipeOwner is the SID that owns the pipe h, as text.
func pipeOwner(h windows.Handle) (string, error) {
	sd, err := windows.GetSecurityInfo(h, windows.SE_KERNEL_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return "", err
	}
	o, _, err := sd.Owner()
	if err != nil {
		return "", err
	}
	return o.String(), nil
}

// pipeDialer opens the app's pipe and checks its owner.
type pipeDialer struct {
	root string
}

// NewDialer opens the app's pipe for the data root.
func NewDialer(root string) Dialer { return &pipeDialer{root: root} }

func (d *pipeDialer) Dial(ctx context.Context) (Conn, error) {
	name, err := pipeName(d.root)
	if err != nil {
		return nil, err
	}
	c, err := openPipe(ctx, name)
	if err != nil {
		return nil, err
	}
	if err := checkOwner(c, name); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

// ownerTries bounds the reads of a pipe's owner that fail for a reason
// other than the app having closed it.
const ownerTries = 3

// checkOwner checks that the user owns the pipe c. Reading the owner
// fails with ERROR_PIPE_NOT_CONNECTED when the app closed the connection
// before the read, as it does at once past its caps: that is
// ErrClosedByApp, not a stranger's pipe. Any other failed read is tried
// again briefly, then refused. Only an owner that was read and is the
// user's passes.
func checkOwner(c *pipeConn, name string) error {
	me, err := userSID()
	if err != nil || me == "" {
		return fmt.Errorf("refused: the pipe %s can't be checked: the user's SID can't be read: %v", name, err)
	}
	var owner string
	for i := 1; ; i++ {
		owner, err = pipeOwner(c.h)
		if err == nil {
			break
		}
		if errors.Is(err, windows.ERROR_PIPE_NOT_CONNECTED) || errors.Is(err, windows.ERROR_BROKEN_PIPE) || errors.Is(err, windows.ERROR_NO_DATA) {
			return ErrClosedByApp
		}
		if i == ownerTries {
			return fmt.Errorf("refused: the owner of the pipe %s can't be read: %w", name, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if owner == "" || owner != me {
		return fmt.Errorf("refused: the pipe %s isn't the app's (its owner is %q, not the user)", name, owner)
	}
	return nil
}
