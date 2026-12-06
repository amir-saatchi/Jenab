//go:build !windows

package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// On macOS and Linux the channel is a Unix socket in the app's data root,
// mode 0600 in a folder of mode 0700 (SPEC 8.12). The bridge checks that
// the socket is owned by its user before it connects.
//
// Untested on a real macOS or Linux machine (TASK-085): it builds for
// both, and the channel's logic is the one the Windows pipe runs.

// SocketName is the socket's file name in the data root.
const SocketName = "mcp.sock"

// sockConn is a Unix socket connection whose Interrupt sets a deadline in
// the past.
type sockConn struct{ net.Conn }

func (c sockConn) Interrupt() { _ = c.SetDeadline(time.Unix(1, 0)) }
func (c sockConn) Clear()     { _ = c.SetDeadline(time.Time{}) }

type sockListener struct {
	ln   *net.UnixListener
	path string
}

// Listen makes the app's socket in the data root. A socket file left by a
// copy that crashed (the dial is refused) is removed first; one another
// copy answers on fails, and so does one whose state the dial can't tell.
func Listen(root string) (Listener, error) {
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, err
	}
	// MkdirAll leaves a root that exists as it is: the root is the app's
	// own, so it is made 0700 here, and Listen fails if it can't be.
	if err := os.Chmod(root, 0o700); err != nil {
		return nil, fmt.Errorf("the data root can't be made private: %w", err)
	}
	path := filepath.Join(root, SocketName)
	if fi, err := os.Lstat(path); err == nil {
		if fi.Mode()&os.ModeSocket == 0 {
			return nil, fmt.Errorf("%s is in the way: it isn't a socket", path)
		}
		c, err := net.DialTimeout("unix", path, time.Second)
		switch {
		case err == nil:
			c.Close()
			return nil, fmt.Errorf("the socket %s is taken: another copy of the app answers on it", path)
		case errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ENOENT):
			if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return nil, err
			}
		default:
			return nil, fmt.Errorf("the socket %s may be another copy's: %w", path, err)
		}
	}
	// The socket is made with the umask; 0600 is set right after, and the
	// data root's 0700 keeps others out in between.
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	ln.SetUnlinkOnClose(true)
	if err := os.Chmod(path, 0o600); err != nil {
		ln.Close()
		return nil, err
	}
	return &sockListener{ln: ln, path: path}, nil
}

func (l *sockListener) Accept() (Conn, error) {
	c, err := l.ln.Accept()
	if err != nil {
		return nil, err
	}
	return sockConn{Conn: c}, nil
}

func (l *sockListener) Addr() string { return l.path }
func (l *sockListener) Close() error { return l.ln.Close() }

type sockDialer struct{ root string }

// NewDialer connects to the app's socket in the data root.
func NewDialer(root string) Dialer { return &sockDialer{root: root} }

func (d *sockDialer) Dial(ctx context.Context) (Conn, error) {
	path := filepath.Join(d.root, SocketName)
	fi, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotRunning
	}
	if err != nil {
		return nil, err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || int(st.Uid) != os.Getuid() || fi.Mode()&os.ModeSocket == 0 {
		return nil, fmt.Errorf("refused: %s isn't the app's socket (not a socket of this user)", path)
	}
	var nd net.Dialer
	c, err := nd.DialContext(ctx, "unix", path)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ENOENT) {
			return nil, ErrNotRunning // a socket left by a copy that crashed
		}
		return nil, fmt.Errorf("connecting to Jenab: %w", err)
	}
	return sockConn{Conn: c}, nil
}
