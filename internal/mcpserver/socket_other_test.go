//go:build !windows

package mcpserver

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Listen makes a data root that exists private, and its socket 0600.
func TestListenTightensRoot(t *testing.T) {
	root := chanRoot(t)
	if err := os.Chmod(root, 0o755); err != nil {
		t.Fatal(err)
	}
	l, err := Listen(root)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	fi, err := os.Stat(root)
	if err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("the root: %v %v", fi.Mode(), err)
	}
	fi, err = os.Lstat(filepath.Join(root, SocketName))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("the socket: %v %v", fi.Mode(), err)
	}
}

// A socket left by a copy that crashed is taken over; one another copy
// answers on is not.
func TestListenStaleSocket(t *testing.T) {
	root := chanRoot(t)
	path := filepath.Join(root, SocketName)
	old, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Listen(root); err == nil || !strings.Contains(err.Error(), "another copy") {
		t.Fatalf("a socket in use: %v", err)
	}
	old.SetUnlinkOnClose(false)
	old.Close() // the file stays, and refuses connections
	l, err := Listen(root)
	if err != nil {
		t.Fatalf("a stale socket: %v", err)
	}
	l.Close()
}
