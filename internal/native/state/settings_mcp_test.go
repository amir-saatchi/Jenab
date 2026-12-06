package state

import (
	"context"
	"sync/atomic"
	"testing"
)

// mcpSettings is fakeSettings with the app's MCP status.
type mcpSettings struct {
	fakeSettings
	status atomic.Value // string
	reads  atomic.Int32
}

func (f *mcpSettings) MCPStatus(context.Context) (string, error) {
	f.reads.Add(1)
	s, _ := f.status.Load().(string)
	return s, nil
}

// PollMCP shows why other apps can't reach Jenab, and reads again only
// after MCPEvery.
func TestPollMCP(t *testing.T) {
	l := newLoop()
	f := &mcpSettings{}
	f.status.Store("the pipe's name is taken")
	s := NewSettings(f, l.post, nil)
	s.PollMCP()
	until(t, l, func() bool { return s.MCPError == "the pipe's name is taken" })
	s.PollMCP() // not due yet
	l.drain()
	if n := f.reads.Load(); n != 1 {
		t.Fatalf("%d reads, want 1", n)
	}
	f.status.Store("")
	s.mcpPoll.next = s.mcpPoll.next.Add(-MCPEvery) // due now
	s.PollMCP()
	until(t, l, func() bool { return s.MCPError == "" })

	// An API without the status reads nothing.
	plain := NewSettings(&fakeSettings{}, l.post, nil)
	plain.PollMCP()
	if plain.mcpPoll.busy || plain.MCPError != "" {
		t.Fatal("polled an API without MCPStatus")
	}
}
