package mcpserver

import (
	"context"
	"errors"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// The owner of a pipe the app closed before the dialer read it can't be
// read (ERROR_PIPE_NOT_CONNECTED): that is ErrClosedByApp, not a pipe of
// someone else, and it never passes. An open pipe of the user passes.
func TestOwnerAfterAppClosed(t *testing.T) {
	root := chanRoot(t)
	l, err := Listen(root)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	name, _ := pipeName(root)

	kept := make(chan Conn, 1)
	go func() {
		c, err := l.Accept()
		if err == nil {
			kept <- c
		}
	}()
	c, err := openPipe(context.Background(), name)
	if err != nil {
		t.Fatal(err)
	}
	if err := checkOwner(c, name); err != nil {
		t.Fatalf("the user's own pipe: %v", err)
	}
	// The app's end is taken before the client closes: a client that came
	// and went before Accept saw it is dropped, and Accept waits on.
	select {
	case s := <-kept:
		s.Close()
	case <-time.After(wait):
		t.Fatal("Accept didn't take the connection")
	}
	c.Close()

	closed := make(chan struct{})
	go func() {
		c, err := l.Accept()
		if err == nil {
			c.Close()
		}
		close(closed)
	}()
	c, err = openPipe(context.Background(), name)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	select {
	case <-closed:
	case <-time.After(wait):
		t.Fatal("Accept didn't take and close the connection")
	}
	if _, err := pipeOwner(c.h); !errors.Is(err, windows.ERROR_PIPE_NOT_CONNECTED) {
		t.Logf("reading the owner of a closed pipe: %v", err)
	}
	if err := checkOwner(c, name); !errors.Is(err, ErrClosedByApp) {
		t.Fatalf("a pipe the app closed: %v, want ErrClosedByApp", err)
	}
}
