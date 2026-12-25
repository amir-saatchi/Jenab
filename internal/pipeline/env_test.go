package pipeline

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/config"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/limit"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/store"
	"github.com/amir-saatchi/jenab/internal/view"
)

// testSecret is the value the tests' redactor knows (6.7); testSecret2 is
// another, with characters JSON escapes.
const (
	testSecret  = "s3cr3t-Vb9q-value"
	testSecret2 = `p&ss"w\rd<é>`
)

// gate holds a test step until the test lets it go.
type gate struct {
	entered chan string // the pipeline, each time a try enters
	release chan struct{}
	once    sync.Once
}

func (g *gate) open() { g.once.Do(func() { close(g.release) }) }

// steps are the test steps' shared state.
type steps struct {
	mu    sync.Mutex
	gates map[string]*gate
	tries map[string]int    // test.flaky's tries, by key
	late  chan error        // test.stuck's write after it was let go
	first map[string]string // db.insert's first try, by pipeline: "fail", or "gate" to wait at the pipeline's gate
}

func (s *steps) gate(name string) *gate {
	s.mu.Lock()
	defer s.mu.Unlock()
	g := s.gates[name]
	if g == nil {
		g = &gate{entered: make(chan string, 100), release: make(chan struct{})}
		s.gates[name] = g
	}
	return g
}

// reset gives the gate name a new, closed gate.
func (s *steps) reset(name string) {
	s.mu.Lock()
	delete(s.gates, name)
	s.mu.Unlock()
}

func str(v any) string { s, _ := v.(string); return s }

func num(v any) int {
	switch n := v.(type) {
	case int64:
		return int(n)
	case float64:
		return int(n)
	case int:
		return n
	}
	return 0
}

// testCatalog is the built-in catalog with test steps added and
// registered (P4-03: the real steps come with P4-04 to P4-08):
//   - test.echo gives its value, or with fail fails with it (and with
//     vary, with a duration, a time and a request ID that change on
//     every run);
//   - test.flaky fails its first `fails` tries, then gives its tries;
//   - test.fail always fails with its message;
//   - test.wait waits at its gate (or for its context);
//   - test.hold waits at its gate with the step's timeout held;
//   - test.write writes a row through the writer (a write step);
//   - test.secret gives the secret, or fails with it;
//   - test.big gives 10 KB of text;
//   - test.stuck ignores its context: it waits at its gate, then writes a
//     row and sends the write's error to steps.late;
//   - test.finish, with wait, finishes its work only once its context
//     ended (a step that ends just as the run is stopped);
//   - test.preview gives its n, with a preview of its own;
//   - test.list gives the numbers 1 to n as items;
//   - test.twowrites writes row a, waits at the pipeline's gate, then
//     writes row b (a write step);
//   - test.panic panics with the secret in its value;
//   - db.insert writes with.row into with.table (a write step); its
//     first try fails, or waits at the pipeline's gate, as steps.first
//     says.
func testCatalog(s *steps) *view.Catalog {
	cat := view.BuiltinSteps()
	for _, t := range testStepTypes() {
		if err := cat.Add(t); err != nil {
			panic(err)
		}
	}
	// A migration checks the pipelines it reaches against view.Steps, so
	// the test steps' types are there too, without runtimes.
	globalOnce.Do(func() {
		for _, t := range testStepTypes() {
			if err := view.Steps.Add(t); err != nil {
				panic(err)
			}
		}
	})
	reg := func(name string, st Step) {
		if err := Register(cat, name, st); err != nil {
			panic(err)
		}
	}
	reg("test.echo", Step{Run: func(ctx context.Context, in *Input) (Output, error) {
		if in.With["fail"] == true {
			if in.With["vary"] == true {
				s.mu.Lock()
				s.tries["vary"]++
				n := s.tries["vary"]
				s.mu.Unlock()
				return Output{}, Permanent(fmt.Errorf("bad value %v: deadline exceeded after %d.%03ds at 2026-09-27T08:%02d:00Z (request req-%x)",
					in.With["value"], 30+n%3, n*7%1000, n%60, n*2654435761))
			}
			return Output{}, Permanent(fmt.Errorf("bad value %v", in.With["value"]))
		}
		return Output{Values: map[string]any{"value": in.With["value"]}}, nil
	}})
	reg("test.flaky", Step{Run: func(ctx context.Context, in *Input) (Output, error) {
		s.mu.Lock()
		key := str(in.With["key"])
		s.tries[key]++
		n := s.tries[key]
		s.mu.Unlock()
		if n <= num(in.With["fails"]) {
			return Output{}, fmt.Errorf("try %d failed", n)
		}
		return Output{Values: map[string]any{"tries": int64(n)}}, nil
	}})
	reg("test.fail", Step{Run: func(ctx context.Context, in *Input) (Output, error) {
		return Output{}, Permanent(fmt.Errorf("%s", str(in.With["message"])))
	}})
	wait := func(hold bool) Step {
		return Step{Run: func(ctx context.Context, in *Input) (Output, error) {
			g := s.gate(str(in.With["gate"]))
			if hold {
				defer in.Hold()()
			}
			g.entered <- in.Pipeline
			select {
			case <-g.release:
				return Output{Values: map[string]any{"done": true}}, nil
			case <-ctx.Done():
				return Output{}, ctx.Err()
			}
		}}
	}
	reg("test.wait", wait(false))
	reg("test.hold", wait(true))
	reg("test.write", Step{Writes: true, Run: func(ctx context.Context, in *Input) (Output, error) {
		res, err := in.DB.Insert(ctx, in.Priority, in.Source, str(in.With["table"]),
			[]store.Row{{"k": in.With["key"], "v": in.With["value"]}}, store.ConflictFail)
		if err != nil {
			return Output{}, err
		}
		return Output{Values: map[string]any{"inserted": int64(res.Inserted)}}, nil
	}})
	reg("db.insert", Step{Writes: true, Run: func(ctx context.Context, in *Input) (Output, error) {
		s.mu.Lock()
		first := s.first[in.Pipeline]
		s.mu.Unlock()
		switch {
		case in.Attempt > 1:
		case first == "fail":
			return Output{}, errors.New("the first try failed")
		case first == "gate":
			g := s.gate(in.Pipeline)
			g.entered <- in.Pipeline
			select {
			case <-g.release:
			case <-ctx.Done():
				return Output{}, ctx.Err()
			}
		}
		row, _ := in.With["row"].(map[string]any)
		res, err := in.DB.Insert(ctx, in.Priority, in.Source, str(in.With["table"]), []store.Row{row}, store.ConflictFail)
		if err != nil {
			return Output{}, err
		}
		return Output{Values: map[string]any{"inserted": int64(res.Inserted)}}, nil
	}})
	reg("test.secret", Step{Run: func(ctx context.Context, in *Input) (Output, error) {
		if in.With["fail"] == true {
			return Output{}, Permanent(fmt.Errorf("the server said: bad key %s", testSecret))
		}
		return Output{Values: map[string]any{"text": "the key is " + testSecret}}, nil
	}})
	reg("test.big", Step{Run: func(ctx context.Context, in *Input) (Output, error) {
		return Output{Values: map[string]any{"text": strings.Repeat("é", 5000)}}, nil
	}})
	reg("test.stuck", Step{Writes: true, Run: func(ctx context.Context, in *Input) (Output, error) {
		g := s.gate(str(in.With["gate"]))
		g.entered <- in.Pipeline
		<-g.release // ctx ignored
		// Its context has ended by now, and a write with it would be
		// refused before the writer took it. Without the cancel, as a write
		// the writer had taken already, it still carries the try's guard.
		_, err := in.DB.Insert(context.WithoutCancel(ctx), in.Priority, in.Source, "t", []store.Row{{"k": "late"}}, store.ConflictFail)
		s.late <- err
		return Output{Values: map[string]any{"done": true}}, nil
	}})
	reg("test.finish", Step{Run: func(ctx context.Context, in *Input) (Output, error) {
		if in.With["wait"] == true {
			s.gate(str(in.With["gate"])).entered <- in.Pipeline
			<-ctx.Done()
		}
		return Output{Values: map[string]any{"done": true}}, nil
	}})
	reg("test.list", Step{Run: func(ctx context.Context, in *Input) (Output, error) {
		items := make([]any, num(in.With["n"]))
		for i := range items {
			items[i] = int64(i + 1)
		}
		return Output{Values: map[string]any{"items": items}}, nil
	}})
	reg("test.twowrites", Step{Writes: true, Run: func(ctx context.Context, in *Input) (Output, error) {
		if _, err := in.DB.Insert(ctx, in.Priority, in.Source, "t", []store.Row{{"k": "a"}}, store.ConflictFail); err != nil {
			return Output{}, err
		}
		g := s.gate(in.Pipeline)
		g.entered <- in.Pipeline
		select {
		case <-g.release:
		case <-ctx.Done():
			return Output{}, ctx.Err()
		}
		if _, err := in.DB.Insert(ctx, in.Priority, in.Source, "t", []store.Row{{"k": "b"}}, store.ConflictFail); err != nil {
			return Output{}, err
		}
		return Output{Values: map[string]any{"done": true}}, nil
	}})
	reg("test.panic", Step{Run: func(ctx context.Context, in *Input) (Output, error) {
		panic("boom " + testSecret)
	}})
	reg("test.preview", Step{Run: func(ctx context.Context, in *Input) (Output, error) {
		return Output{Values: map[string]any{"n": in.With["n"]}, Preview: fmt.Sprintf("n=%v", in.With["n"])}, nil
	}})
	return cat
}

var globalOnce sync.Once

func testStepTypes() []view.StepType {
	obj := `{"type": "object"}`
	return []view.StepType{
		{Name: "test.echo", Schema: []byte(obj), Outputs: []string{"value"}},
		{Name: "test.flaky", Schema: []byte(obj), Outputs: []string{"tries"}},
		{Name: "test.fail", Schema: []byte(obj), Outputs: []string{}},
		{Name: "test.wait", Schema: []byte(obj), Outputs: []string{"done"}},
		{Name: "test.hold", Schema: []byte(obj), Outputs: []string{"done"}},
		{Name: "test.write", Schema: []byte(obj), Outputs: []string{"inserted"}},
		{Name: "test.secret", Schema: []byte(obj), Outputs: []string{"text"}},
		{Name: "test.big", Schema: []byte(obj), Outputs: []string{"text"}},
		{Name: "test.stuck", Schema: []byte(obj), Outputs: []string{"done"}},
		{Name: "test.finish", Schema: []byte(obj), Outputs: []string{"done"}},
		{Name: "test.preview", Schema: []byte(obj), Outputs: []string{"n"}},
		{Name: "test.list", Schema: []byte(obj), Outputs: []string{"items"}},
		{Name: "test.twowrites", Schema: []byte(obj), Outputs: []string{"done"}},
		{Name: "test.panic", Schema: []byte(obj), Outputs: []string{}},
	}
}

// env is a project with table t(k, v) and a runner on a fake clock.
type env struct {
	t       *testing.T
	ctx     context.Context
	root    string
	reg     *store.Registry
	pm      *project.Manager
	pid     id.Project
	proj    *project.Project // the test's own lease
	steps   *steps
	cat     *view.Catalog
	clock   *fakeClock
	r       *Runner
	cancel  context.CancelFunc // the app's context
	logs    *syncBuffer
	events  *recorder
	alerts  *alertRecorder
	ended   chan id.Run // the ends Deps.Ended told
	stopped bool
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

type recorder struct {
	mu sync.Mutex
	st []Status
}

func (r *recorder) RunStatus(s Status) {
	r.mu.Lock()
	r.st = append(r.st, s)
	r.mu.Unlock()
}

// alertRecorder keeps the alerts the runner gives: those told in a, the
// quiet ones (counts only) in quiet.
type alertRecorder struct {
	mu    sync.Mutex
	a     []Alert
	quiet []Alert
}

func (r *alertRecorder) RunAlert(a Alert) {
	r.mu.Lock()
	if a.Quiet {
		r.quiet = append(r.quiet, a)
	} else {
		r.a = append(r.a, a)
	}
	r.mu.Unlock()
}

// all is the alerts told.
func (r *alertRecorder) all() []Alert {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.a)
}

// quiets is the quiet alerts.
func (r *alertRecorder) quiets() []Alert {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.quiet)
}

func testPaths(root string) config.Paths {
	return config.Paths{Root: root, Registry: filepath.Join(root, "registry.db"), LastData: filepath.Join(root, "data-folder")}.WithDataFolder(filepath.Join(root, "data"))
}

type opts struct {
	maxParallel int
	root        string     // "" for a new folder
	pid         id.Project // with root: the project there
	// validator, if set, is called first by the runner's validator.
	validator func()
}

func newEnv(t *testing.T, o opts) *env {
	t.Helper()
	ctx := context.Background()
	e := &env{t: t, ctx: ctx, root: o.root, steps: &steps{gates: map[string]*gate{}, tries: map[string]int{}, late: make(chan error, 10), first: map[string]string{}},
		clock: newFakeClock(), logs: &syncBuffer{}, events: &recorder{}, alerts: &alertRecorder{}, ended: make(chan id.Run, 20)}
	if e.root == "" {
		e.root = t.TempDir()
	}
	var err error
	if e.reg, err = store.OpenRegistry(ctx, testPaths(e.root).Registry); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(e.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	e.pm = project.NewManager(project.Deps{Paths: testPaths(e.root), Registry: e.reg, Log: log})
	e.pid = o.pid
	if e.pid == "" {
		if e.pid, err = e.pm.Create(ctx, "P"); err != nil {
			t.Fatal(err)
		}
	}
	if e.proj, err = e.pm.Open(ctx, e.pid); err != nil {
		t.Fatal(err)
	}
	if o.pid == "" {
		e.exec(`CREATE TABLE t (k TEXT PRIMARY KEY, v TEXT) WITHOUT ROWID`)
	}
	e.cat = testCatalog(e.steps)
	appCtx, cancel := context.WithCancel(ctx)
	e.cancel = cancel
	if o.maxParallel == 0 {
		o.maxParallel = 4
	}
	var validator func(*store.ProjectDB) *view.Validator
	if o.validator != nil {
		validator = func(db *store.ProjectDB) *view.Validator {
			o.validator()
			v := view.ForProject(db)
			v.Steps = e.cat
			return v
		}
	}
	e.r = New(Deps{Context: appCtx, Projects: e.pm, Steps: e.cat, MaxParallel: o.maxParallel, Clock: e.clock, Log: log,
		Events: e.events, Alerts: e.alerts, Ended: func(_ id.Project, rid id.Run) { e.ended <- rid }, Location: func() *time.Location { return time.UTC }, Validator: validator,
		Redactor: func(*project.Project) func(string) string {
			return strings.NewReplacer(testSecret, "[secret:conn]", testSecret2, "[secret:pw]").Replace
		}})
	t.Cleanup(e.stop)
	return e
}

func (e *env) stop() {
	if e.stopped {
		return
	}
	e.stopped = true
	e.r.Refuse()
	e.steps.mu.Lock()
	for _, g := range e.steps.gates {
		g.open()
	}
	e.steps.mu.Unlock()
	e.cancel()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := e.r.Wait(ctx); err != nil {
		e.t.Errorf("runs still going at the end: %v", err)
	}
	e.proj.Release()
	if err := e.pm.CloseAll(context.Background()); err != nil {
		e.t.Error(err)
	}
	e.reg.Close()
}

func (e *env) exec(q string, args ...any) {
	e.t.Helper()
	_, err := store.Do(e.ctx, e.proj.DB.DB, limit.Interactive, func(tx *sql.Tx) (struct{}, error) {
		_, err := tx.Exec(q, args...)
		return struct{}{}, err
	})
	if err != nil {
		e.t.Fatal(err)
	}
}

func queryOne[T any](e *env, q string, args ...any) T {
	e.t.Helper()
	rows, err := store.Query(e.ctx, e.proj.DB.DB, q, args, func(r *sql.Rows) (T, error) {
		var v T
		return v, r.Scan(&v)
	})
	if err != nil || len(rows) != 1 {
		e.t.Fatalf("%s: %v (%d rows)", q, err, len(rows))
	}
	return rows[0]
}

// save validates the pipeline with the test catalog and saves it.
func (e *env) save(src string) {
	e.t.Helper()
	v := view.ForProject(e.proj.DB)
	v.Steps = e.cat
	pl, res, err := v.Pipeline(e.ctx, []byte(src))
	if err != nil || !res.OK() {
		e.t.Fatalf("the pipeline doesn't validate: %v\n%s", err, res)
	}
	if _, err := e.proj.DB.SaveConfig(e.ctx, store.ConfigSave{Kind: store.KindPipeline, ID: pl.ID, Title: pl.Description, YAML: src, Source: id.SourceUser}); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) start(pipeline string, t Trigger, in map[string]any) id.Run {
	e.t.Helper()
	rid, err := e.r.Start(e.ctx, Request{Project: e.pid, Pipeline: pipeline, Trigger: t, Inputs: in})
	if err != nil {
		e.t.Fatalf("start %s: %v", pipeline, err)
	}
	return rid
}

// wait waits for a run to end and returns its row and steps.
func (e *env) wait(rid id.Run) (store.Run, []store.RunStep) {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(e.ctx, 20*time.Second)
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

// entered waits until a try enters the gate name.
func (e *env) entered(name string) string {
	e.t.Helper()
	select {
	case s := <-e.steps.gate(name).entered:
		return s
	case <-time.After(20 * time.Second):
		e.t.Fatalf("no step entered the gate %s", name)
		return ""
	}
}

// running waits until the run's row says running: the run has its slot.
func (e *env) running(rid id.Run) {
	e.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		st, err := e.r.Status(e.ctx, e.pid, rid)
		if err == nil && st.State == string(store.RunRunning) && st.StepN > 0 {
			return
		}
		time.Sleep(time.Millisecond) // only to wait for another goroutine, never for the clock
	}
	e.t.Fatalf("run %s never ran", rid)
}

func stepStatuses(ss []store.RunStep) string {
	var b strings.Builder
	for _, s := range ss {
		fmt.Fprintf(&b, "%s:%s ", s.Step, s.Status)
	}
	return strings.TrimSpace(b.String())
}

// waitFor waits until cond holds: for another goroutine, never for the
// clock, which only the test moves.
func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("waited 20 s for a goroutine")
		}
		time.Sleep(time.Millisecond)
	}
}
