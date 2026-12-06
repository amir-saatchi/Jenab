package mcpserver

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// pipePair is the server and client end of a new pipe.
func pipePair(t *testing.T) (srv, cli *pipeConn) {
	t.Helper()
	root := t.TempDir()
	l, err := Listen(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	got := make(chan Conn, 1)
	go func() {
		if c, err := l.Accept(); err == nil {
			got <- c
		}
	}()
	name, _ := pipeName(root)
	cli, err = openPipe(context.Background(), name)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case c := <-got:
		srv = c.(*pipeConn)
	case <-time.After(5 * time.Second):
		t.Fatal("Accept didn't return")
	}
	t.Cleanup(func() { cli.Close(); srv.Close() })
	return srv, cli
}

// handleOpen reports whether h is still an open handle of this process.
func handleOpen(h windows.Handle) bool {
	me := windows.CurrentProcess()
	var dup windows.Handle
	if windows.DuplicateHandle(me, h, me, &dup, 0, false, windows.DUPLICATE_SAME_ACCESS) != nil {
		return false
	}
	windows.CloseHandle(dup)
	return true
}

// An Interrupt after Close does nothing: it takes busy like a read, sees
// the conn closed, and never touches the closed handle.
func TestPipeInterruptAfterClose(t *testing.T) {
	srv, cli := pipePair(t)
	if err := cli.Close(); err != nil {
		t.Fatal(err)
	}
	cli.Interrupt()
	if n := cli.busy.Load(); n != 0 {
		t.Fatalf("busy is %d after Interrupt on a closed conn", n)
	}
	if _, err := cli.Read(make([]byte, 1)); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("Read after Close: %v", err)
	}
	if _, err := cli.Write([]byte("x")); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("Write after Close: %v", err)
	}
	if _, err := srv.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("the other end read %v, want EOF", err)
	}
}

// Close gives up on a call that won't stop, after closeGiveUp, and leaves
// the handle open; the handle is closed when that call ends.
func TestPipeCloseGiveUp(t *testing.T) {
	old := closeGiveUp
	closeGiveUp = 100 * time.Millisecond
	defer func() { closeGiveUp = old }()
	srv, cli := pipePair(t)

	// A stuck call: it holds busy, and no cancel ends it.
	if err := cli.enter(); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if err := cli.Close(); !errors.Is(err, errAbandoned) {
		t.Fatalf("Close: %v, want errAbandoned", err)
	}
	if d := time.Since(start); d < closeGiveUp || d > 3*time.Second {
		t.Fatalf("Close gave up after %v", d)
	}
	if !handleOpen(cli.h) {
		t.Fatal("the handle was closed while a call still ran")
	}
	cli.exit() // the stuck call ends
	if handleOpen(cli.h) {
		t.Fatal("the handle is still open after the last call ended")
	}
	if _, err := srv.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("the other end read %v, want EOF", err)
	}
}

// A Close right after Accept starts always ends that Accept, wherever in
// Accept it lands.
func TestPipeAcceptClose(t *testing.T) {
	for i := range 200 {
		l, err := Listen(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { _, err := l.Accept(); done <- err }()
		if i%2 == 1 {
			time.Sleep(time.Duration(i%7) * 100 * time.Microsecond)
		}
		l.Close()
		select {
		case err := <-done:
			if !errors.Is(err, net.ErrClosed) {
				t.Fatalf("run %d: Accept gave %v, want ErrClosed", i, err)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("run %d: Accept still waits after Close", i)
		}
	}
}

// A client that connects and leaves before the app's Accept sees it
// (ERROR_NO_DATA) leaves the pipe ready: the next bridge finds the app.
func TestPipeAcceptNoData(t *testing.T) {
	root := t.TempDir()
	l, err := Listen(root)
	if err != nil {
		t.Fatal(err)
	}
	name, _ := pipeName(root)
	gone, err := openPipe(context.Background(), name)
	if err != nil {
		t.Fatal(err)
	}
	gone.Close()
	s := &Server{Call: newFakeApp().call, Log: discard()}
	done := make(chan struct{})
	go func() { s.Serve(context.Background(), l); close(done) }()
	defer func() { s.Close(); l.Close(); <-done }()
	r, err := Roundtrip(context.Background(), NewDialer(root), Envelope{Op: "call", Tool: "list_projects"})
	if err != nil || r.Result == nil {
		t.Fatalf("after a client came and went: %v %+v", err, r)
	}
}

// A listener closed without Serve leaves no pipe instance: a bridge finds
// no app, and the name is free again.
func TestPipeCloseWithoutServe(t *testing.T) {
	root := t.TempDir()
	l, err := Listen(root)
	if err != nil {
		t.Fatal(err)
	}
	l.Close()
	notRunning(t, NewDialer(root))
	l, err = Listen(root)
	if err != nil {
		t.Fatal(err)
	}
	l.Close()
}

// The pipe's name hashes the user's SID and the data root: another root
// has another pipe; case doesn't count.
func TestPipeName(t *testing.T) {
	const prefix = `\\.\pipe\jenab-mcp-`
	a, _ := pipeName(`C:\x\Jenab`)
	b, _ := pipeName(`c:\X\jenab`)
	c, _ := pipeName(`C:\y\Jenab`)
	if a != b || a == c || !strings.HasPrefix(a, prefix) || len(a) != len(prefix)+16 {
		t.Fatalf("names %s %s %s", a, b, c)
	}
}
