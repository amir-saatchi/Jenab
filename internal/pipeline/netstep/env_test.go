package netstep

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/config"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/pipeline"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/store"
	"github.com/amir-saatchi/jenab/internal/tool"
	"github.com/amir-saatchi/jenab/internal/view"
	"github.com/amir-saatchi/jenab/internal/web"
)

// The network steps through the runner (P4-06), on a project in a scratch
// folder, a local server and names from a fake resolver.

// resolver maps names to addresses; other names don't resolve. It notes
// what it was asked.
type resolver struct {
	mu    sync.Mutex
	names map[string]string
	asked []string
	dials []string // the addresses connected to
}

func (r *resolver) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.asked = append(r.asked, host)
	if a, ok := r.names[host]; ok {
		return []netip.Addr{netip.MustParseAddr(a)}, nil
	}
	return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
}

// dial connects to an address the rules allowed. One of 203.0.113.0/24
// is public for them, but no real host has it: the test server answers.
func (r *resolver) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	r.dials = append(r.dials, host)
	r.mu.Unlock()
	if strings.HasPrefix(host, "203.0.113.") {
		host = "127.0.0.1"
	}
	if host != "127.0.0.1" {
		return nil, fmt.Errorf("a test connects to %s", addr)
	}
	return new(net.Dialer).DialContext(ctx, network, net.JoinHostPort(host, port))
}

// quickClock is the real clock, but the first retry comes at once instead
// of after its 10 s.
type quickClock struct{}

func (quickClock) Now() time.Time { return time.Now() }

func (quickClock) AfterFunc(d time.Duration, f func()) pipeline.Stopper {
	if d == 10*time.Second {
		d = 0
	}
	return time.AfterFunc(d, f)
}

type env struct {
	t    *testing.T
	ctx  context.Context
	pid  id.Project
	proj *project.Project
	cat  *view.Catalog
	r    *pipeline.Runner
	web  *web.Client
	res  *resolver
	srv  *httptest.Server
	port string
	mux  *http.ServeMux
	mime config.DownloadSettings
}

// okHosts are the names a new env approves and makes private-network
// exceptions, as the test server is on this computer.
var okHosts = []string{"site.test", "feeds.test"}

func newEnv(t *testing.T) *env { return newEnvWith(t, web.Sources{}, tool.Search{}) }

func newEnvWith(t *testing.T, src web.Sources, search tool.Search) *env {
	t.Helper()
	ctx := context.Background()
	mux := http.NewServeMux()
	e := &env{t: t, ctx: ctx, mux: mux, res: &resolver{names: map[string]string{
		"site.test": "127.0.0.1", "feeds.test": "127.0.0.1", "other.test": "127.0.0.1", "local.test": "127.0.0.1", "lan.test": "192.168.7.7",
		"one.example": "203.0.113.1", "two.example": "203.0.113.2", "three.example": "203.0.113.3"}}}
	e.srv = httptest.NewServer(mux)
	t.Cleanup(e.srv.Close)
	u, err := url.Parse(e.srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	e.port = u.Port()
	e.mime = config.Defaults().Downloads
	for _, s := range []*string{&src.HN, &src.Wikipedia, &src.Tavily} {
		*s = strings.ReplaceAll(*s, "PORT", e.port)
	}
	e.web = web.NewClient(web.Options{Resolver: e.res, Dial: e.res.dial, Sources: src})

	root := t.TempDir()
	paths := config.Paths{Root: root, Registry: filepath.Join(root, "registry.db"), LastData: filepath.Join(root, "data-folder")}.WithDataFolder(filepath.Join(root, "data"))
	reg, err := store.OpenRegistry(ctx, paths.Registry)
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	pm := project.NewManager(project.Deps{Paths: paths, Registry: reg, Log: log})
	if e.pid, err = pm.Create(ctx, "P"); err != nil {
		t.Fatal(err)
	}
	if e.proj, err = pm.Open(ctx, e.pid); err != nil {
		t.Fatal(err)
	}
	e.approve(okHosts...)
	e.except(okHosts...)
	e.cat = view.BuiltinSteps()
	if err := pipeline.RegisterDataSteps(e.cat, pipeline.DataSteps{}); err != nil {
		t.Fatal(err)
	}
	if err := Register(e.cat, Deps{Web: e.web, Search: search, Allows: func(m string) bool { return e.mime.Allows(m) }}); err != nil {
		t.Fatal(err)
	}
	appCtx, cancel := context.WithCancel(ctx)
	e.r = pipeline.New(pipeline.Deps{Context: appCtx, Projects: pm, Steps: e.cat, MaxParallel: 2, Clock: quickClock{}, Log: log,
		Location: func() *time.Location { return time.UTC }})
	t.Cleanup(func() {
		e.r.Refuse()
		cancel()
		wctx, wc := context.WithTimeout(context.Background(), 20*time.Second)
		defer wc()
		if err := e.r.Wait(wctx); err != nil {
			t.Errorf("runs still going: %v", err)
		}
		e.proj.Release()
		if err := pm.CloseAll(context.Background()); err != nil {
			t.Error(err)
		}
		reg.Close()
	})
	return e
}

func (e *env) grant(g chat.Grant, hosts ...string) {
	e.t.Helper()
	for _, h := range hosts {
		if err := e.proj.DB.RecordApproval(e.ctx, store.Approval{ID: id.Approval(id.New()), Kind: "host", Target: h, Answer: g, Source: id.SourceUser}); err != nil {
			e.t.Fatal(err)
		}
	}
}

func (e *env) approve(hosts ...string) { e.t.Helper(); e.grant(chat.GrantAlways, hosts...) }

// except makes hosts the project's private-network exceptions.
func (e *env) except(hosts ...string) {
	e.t.Helper()
	if _, err := e.proj.SetPrivateHosts(e.ctx, hosts); err != nil {
		e.t.Fatal(err)
	}
}

// at is the test server's URL for path under a name.
func (e *env) at(host, path string) string { return "http://" + host + ":" + e.port + path }

// serve answers path with body as ct.
func (e *env) serve(path, ct, body string) {
	e.mux.HandleFunc(path, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", ct)
		io.WriteString(w, body)
	})
}

// save checks and saves src, a pipeline "p", as the user would.
func (e *env) save(src string) {
	e.t.Helper()
	v := view.ForProject(e.proj.DB)
	v.Steps = e.cat
	pl, res, err := v.Pipeline(e.ctx, []byte(src))
	if err != nil || !res.OK() {
		e.t.Fatalf("the pipeline doesn't validate: %v\n%s\n%s", err, res, src)
	}
	if _, err := e.proj.DB.SaveConfig(e.ctx, store.ConfigSave{Kind: store.KindPipeline, ID: pl.ID, Title: pl.Description, YAML: src, Source: id.SourceUser}); err != nil {
		e.t.Fatal(err)
	}
}

// step runs a pipeline of the one step "use" with "with" (YAML in flow
// style), and gives it as the run left it. inputs are its inputs' YAML.
func (e *env) step(use, with string, inputs ...string) store.RunStep {
	e.t.Helper()
	in := ""
	if len(inputs) > 0 {
		in = "inputs: {" + strings.Join(inputs, ", ") + "}\n"
	}
	e.save("version: 1\nid: p\ntrigger: {manual: true}\n" + in + "steps:\n  - id: s\n    use: " + use + "\n    retry: {max: 0}\n    with: " + with + "\n")
	row, steps := e.run()
	if len(steps) == 0 { // the run ended before its first step
		return store.RunStep{Status: row.Status, Error: row.Error}
	}
	return steps[0]
}

func (e *env) run() (store.Run, []store.RunStep) {
	e.t.Helper()
	rid := e.start()
	ctx, cancel := context.WithTimeout(e.ctx, 60*time.Second)
	defer cancel()
	if _, err := e.r.WaitRun(ctx, e.pid, rid); err != nil {
		e.t.Fatalf("run %s: %v", rid, err)
	}
	row, err := e.proj.DB.Run(e.ctx, rid)
	if err != nil {
		e.t.Fatal(err)
	}
	steps, err := e.proj.DB.RunSteps(e.ctx, rid)
	if err != nil {
		e.t.Fatal(err)
	}
	return row, steps
}

func (e *env) start() id.Run {
	e.t.Helper()
	rid, err := e.r.Start(e.ctx, pipeline.Request{Project: e.pid, Pipeline: "p", Trigger: pipeline.TriggerManual})
	if err != nil {
		e.t.Fatal(err)
	}
	return rid
}

// good fails the test unless the step succeeded with each want in its
// output.
func good(t *testing.T, s store.RunStep, want ...string) {
	t.Helper()
	if s.Status != store.RunSuccess {
		t.Fatalf("the step is %s: %s", s.Status, s.Error)
	}
	for _, w := range want {
		if !strings.Contains(s.Preview, w) {
			t.Errorf("the output doesn't have %s:\n%s", w, s.Preview)
		}
	}
}

// bad fails the test unless the step failed with each want in its error.
func bad(t *testing.T, s store.RunStep, want ...string) {
	t.Helper()
	if s.Status != store.RunFailed {
		t.Fatalf("the step is %s, want failed:\n%s", s.Status, s.Preview)
	}
	for _, w := range want {
		if !strings.Contains(s.Error, w) {
			t.Errorf("the error doesn't have %q:\n%s", w, s.Error)
		}
	}
}
