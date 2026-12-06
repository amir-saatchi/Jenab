package mcpserver

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

// The spike's switches, all off by default; cmd/desktop read them in a
// build with the mcpspike tag. Superseded by internal/mcpserver
// (TASK-085): that hook is gone, so no build of the app reads them now,
// and the spike build no longer works as its README says.
//
//	JENAB_MCP_SPIKE=pipe,tcp,http   what the app serves
//	JENAB_MCP_SPIKE_WRITES=1        the app takes insert from clients
//	JENAB_MCP_SPIKE_HTTP_PORT=n     option B's port (else random)
//	JENAB_MCP_CHANNEL=pipe|tcp      what `jenab mcp` dials (pipe)
//	JENAB_MCP_STAY=1                `jenab mcp` stays when the app quits
const (
	EnvServe    = "JENAB_MCP_SPIKE"
	EnvWrites   = "JENAB_MCP_SPIKE_WRITES"
	EnvHTTPPort = "JENAB_MCP_SPIKE_HTTP_PORT"
	EnvChannel  = "JENAB_MCP_CHANNEL"
	EnvStay     = "JENAB_MCP_STAY"
)

// StartApp starts what JENAB_MCP_SPIKE asks for in the app, with the
// app's services. stop ends it, before the projects close.
func StartApp(ctx context.Context, d Deps, root string) (stop func()) {
	log := d.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
		d.Log = log
	}
	want := map[string]bool{}
	for _, w := range strings.Split(os.Getenv(EnvServe), ",") {
		if w = strings.TrimSpace(w); w != "" {
			want[w] = true
		}
	}
	if len(want) == 0 {
		return func() {}
	}
	writes := os.Getenv(EnvWrites) == "1"
	t := NewTools(d)
	var stops []func()
	serve := func(kind string, l Listener, token string) {
		s := &Server{Tools: t, Writes: writes, Token: token, Log: log}
		go s.Serve(ctx, l)
		log.Info("mcp spike: serving", "channel", kind, "addr", l.Addr(), "writes", writes)
		stops = append(stops, func() { s.Close(); l.Close() })
	}
	if want["pipe"] {
		if l, err := ListenPipe(root); err != nil {
			log.Error("mcp spike: no pipe", "err", err)
		} else {
			serve("pipe", l, "")
		}
	}
	if want["tcp"] {
		if l, tok, err := ListenTCP(root); err != nil {
			log.Error("mcp spike: no tcp", "err", err)
		} else {
			serve("tcp", l, tok)
		}
	}
	if want["http"] {
		port, _ := strconv.Atoi(os.Getenv(EnvHTTPPort))
		hs, ln, err := ListenHTTP(root, port, t, writes, log)
		if err != nil {
			log.Error("mcp spike: no http", "err", err)
		} else {
			srv := &http.Server{Handler: hs, ReadHeaderTimeout: 10 * time.Second}
			go func() {
				if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
					log.Error("mcp spike: http", "err", err)
				}
			}()
			log.Info("mcp spike: serving", "channel", "http", "addr", hs.Addr(), "writes", writes)
			stops = append(stops, func() {
				sctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				srv.Shutdown(sctx)
				RemoveHTTPFile(root)
			})
		}
	}
	return func() {
		for _, s := range stops {
			s()
		}
	}
}

// BridgeMain is `jenab mcp`: it serves stdio until the client closes it
// or the app goes, and returns the exit code. It opens no window, takes
// no lock and opens no database; it logs to stderr only.
func BridgeMain(root string) int {
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	var d Dialer = &PipeDialer{Root: root}
	if os.Getenv(EnvChannel) == "tcp" {
		d = &TCPDialer{Root: root}
	}
	log.Info("mcp bridge: start", "channel", d.Name(), "pid", os.Getpid())
	why := RunBridge(context.Background(), BridgeOptions{In: os.Stdin, Out: os.Stdout, Log: log, Dialer: d,
		StayWhenAppGoes: os.Getenv(EnvStay) == "1"})
	log.Info("mcp bridge: end", "why", why)
	return 0
}
