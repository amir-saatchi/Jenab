package mcpserver

import (
	"context"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// A panic in the handler leaves no call counted: with a request open that
// no one answers, the end of stdin then takes the quiet path (about
// answerQuiet), not the whole grace. Without the deferred count-out, the
// wait below runs the full 5 s.
func TestHandlerPanicCountsOut(t *testing.T) {
	tr := &tracker{}
	b := &bridge{o: BridgeOptions{Log: discard(), Dialer: NewDialer(chanRoot(t)), CallTimeout: wait,
		inCall: func() { panic("boom") }}, ctx: context.Background(), tr: tr}
	out, err := b.handler("query")(context.Background(), &mcp.CallToolRequest{})
	if err != nil || out == nil || !out.IsError {
		t.Fatalf("the panicking call: %+v %v", out, err)
	}
	tr.mu.Lock()
	running := tr.running
	tr.mu.Unlock()
	if running != 0 {
		t.Fatalf("%d calls still counted after the panic", running)
	}
	tr.add("never") // a request the SDK won't answer
	start := time.Now()
	if !tr.waitIdle(5*time.Second, nil) || time.Since(start) > 2*time.Second {
		t.Fatalf("the end of stdin waited %v", time.Since(start))
	}
}
