package llmstep

import (
	"bytes"
	"context"
	"iter"
	"log/slog"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/config"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/limit"
	"github.com/amir-saatchi/jenab/internal/pipeline"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/provider"
	"github.com/amir-saatchi/jenab/internal/provider/fake"
	"github.com/amir-saatchi/jenab/internal/store"
	"github.com/amir-saatchi/jenab/internal/view"
)

// The steps through the runner (P4-03), on a project in a scratch folder
// and a fake clock.

// fakeClock is a pipeline.Clock that moves only when the test calls
// Advance.
type fakeClock struct {
	mu      sync.Mutex
	now     time.Time
	timers  []*fakeTimer
	changed chan struct{}
}

type fakeTimer struct {
	c       *fakeClock
	at      time.Time
	f       func()
	stopped bool
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC), changed: make(chan struct{})}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) AfterFunc(d time.Duration, f func()) pipeline.Stopper {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := &fakeTimer{c: c, at: c.now.Add(d), f: f}
	if d <= 0 {
		t.stopped = true
		go f()
		return t
	}
	c.timers = append(c.timers, t)
	c.signal()
	return t
}

func (c *fakeClock) signal() {
	close(c.changed)
	c.changed = make(chan struct{})
}

func (t *fakeTimer) Stop() bool {
	t.c.mu.Lock()
	defer t.c.mu.Unlock()
	if t.stopped {
		return false
	}
	t.stopped = true
	t.c.timers = slices.DeleteFunc(t.c.timers, func(x *fakeTimer) bool { return x == t })
	t.c.signal()
	return true
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	var due []*fakeTimer
	c.timers = slices.DeleteFunc(c.timers, func(t *fakeTimer) bool {
		if !t.at.After(c.now) {
			t.stopped = true
			due = append(due, t)
			return true
		}
		return false
	})
	c.signal()
	c.mu.Unlock()
	for _, t := range due {
		go t.f()
	}
}

// due is the number of timers set to fire within d.
func (c *fakeClock) due(d time.Duration) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, t := range c.timers {
		if !t.at.After(c.now.Add(d)) {
			n++
		}
	}
	return n
}

// WaitTimer waits until a timer is set to fire d from now.
func (c *fakeClock) WaitTimer(t *testing.T, d time.Duration) {
	t.Helper()
	deadline := time.After(20 * time.Second)
	for {
		c.mu.Lock()
		found := slices.ContainsFunc(c.timers, func(x *fakeTimer) bool { return x.at.Equal(c.now.Add(d)) })
		ch := c.changed
		c.mu.Unlock()
		if found {
			return
		}
		select {
		case <-ch:
		case <-deadline:
			t.Fatalf("no timer was set for %s", d)
		}
	}
}

type env struct {
	t     *testing.T
	ctx   context.Context
	pm    *project.Manager
	reg   *store.Registry
	pid   id.Project
	proj  *project.Project
	cat   *view.Catalog
	clock *fakeClock
	r     *pipeline.Runner
	logs  *syncBuffer
	stop  context.CancelFunc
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

func newEnv(t *testing.T, m Models) *env {
	t.Helper()
	ctx := context.Background()
	root := t.TempDir()
	paths := config.Paths{Root: root, Registry: filepath.Join(root, "registry.db"), LastData: filepath.Join(root, "data-folder")}.WithDataFolder(filepath.Join(root, "data"))
	e := &env{t: t, ctx: ctx, clock: newFakeClock(), logs: &syncBuffer{}}
	var err error
	if e.reg, err = store.OpenRegistry(ctx, paths.Registry); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(e.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	e.pm = project.NewManager(project.Deps{Paths: paths, Registry: e.reg, Log: log})
	if e.pid, err = e.pm.Create(ctx, "P"); err != nil {
		t.Fatal(err)
	}
	if e.proj, err = e.pm.Open(ctx, e.pid); err != nil {
		t.Fatal(err)
	}
	e.cat = view.BuiltinSteps()
	if err := Register(e.cat, m); err != nil {
		t.Fatal(err)
	}
	appCtx, cancel := context.WithCancel(ctx)
	e.stop = cancel
	e.r = pipeline.New(pipeline.Deps{Context: appCtx, Projects: e.pm, Steps: e.cat, MaxParallel: 2, Clock: e.clock, Log: log,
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
		if err := e.pm.CloseAll(context.Background()); err != nil {
			t.Error(err)
		}
		e.reg.Close()
	})
	return e
}

// validate checks src as the config tools do.
func (e *env) validate(src string) view.Result {
	e.t.Helper()
	v := view.ForProject(e.proj.DB)
	v.Steps = e.cat
	_, res, err := v.Pipeline(e.ctx, []byte(src))
	if err != nil {
		e.t.Fatal(err)
	}
	return res
}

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

func (e *env) run(pl string) (store.Run, []store.RunStep) {
	e.t.Helper()
	return e.wait(e.start(pl))
}

func (e *env) start(pl string) id.Run {
	e.t.Helper()
	rid, err := e.r.Start(e.ctx, pipeline.Request{Project: e.pid, Pipeline: pl, Trigger: pipeline.TriggerManual})
	if err != nil {
		e.t.Fatal(err)
	}
	return rid
}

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

const news4 = `[{title: "BTC up", url: "https://news.example.com/1"}, {title: "Rain", url: "https://news.example.com/2"},
      {title: "ETH flat", url: "https://news.example.com/3"}, {title: "Cats", url: "https://news.example.com/4"}]`

// Token usage is recorded for each step, a call that gave an invalid
// answer included, and summed into the run (SPEC 6.6); later steps read
// the chosen items.
func TestRunTokensSummed(t *testing.T) {
	reg, _, _ := newModels(t, 2,
		answer(`{"chosen":[{"index":0,"reason":"r"},{"index":0,"reason":"r"}]}`, 100, 10), // the index twice
		answer(`{"chosen":[{"index":2,"reason":"eth"},{"index":0,"reason":"btc"}]}`, 120, 12),
		answer(`{"coin":"ETH"}`, 50, 5))
	e := newEnv(t, reg)
	e.save(`version: 1
id: news
trigger: {manual: true}
steps:
  - id: pick
    use: llm.select
    with:
      items: ` + news4 + `
      instruction: news about coins
      count: 2
      add: {reason: string}
  - id: coin
    use: llm.extract
    with:
      input: "${{ steps.pick.items[0].title }}"
      instruction: which coin
      output: {coin: string}
`)
	row, steps := e.run("news")
	if row.Status != store.RunSuccess {
		t.Fatalf("run %+v\nsteps %+v", row, steps)
	}
	if steps[0].Tokens != (store.Usage{Input: 220, Output: 22}) || steps[1].Tokens != (store.Usage{Input: 50, Output: 5}) {
		t.Errorf("step tokens %+v, %+v", steps[0].Tokens, steps[1].Tokens)
	}
	if row.Tokens != (store.Usage{Input: 270, Output: 27}) {
		t.Errorf("run tokens %+v", row.Tokens)
	}
	if !strings.Contains(steps[0].Preview, `"url":"https://news.example.com/3"`) || steps[1].Preview != `{"data":{"coin":"ETH"}}` {
		t.Errorf("previews %s\n%s", steps[0].Preview, steps[1].Preview)
	}
}

// An answer invalid twice fails the step without its retries, with the
// tokens of both calls in the run.
func TestRunInvalidTwiceIsPermanent(t *testing.T) {
	reg, fp, _ := newModels(t, 2, answer(`{"chosen":[{"index":7}]}`, 10, 1), answer(`{"chosen":[]}`, 10, 1))
	e := newEnv(t, reg)
	e.save(`version: 1
id: news
trigger: {manual: true}
steps:
  - id: pick
    use: llm.select
    retry: {max: 3}
    with: {items: ` + news4 + `, instruction: pick, count: 1}
`)
	row, steps := e.run("news")
	if row.Status != store.RunFailed || steps[0].Attempts != 1 || !strings.Contains(steps[0].Error, "twice") || row.Tokens != (store.Usage{Input: 20, Output: 2}) {
		t.Errorf("run %+v\nsteps %+v", row, steps)
	}
	if n := len(fp.Calls()); n != 2 {
		t.Errorf("%d calls", n)
	}
}

// quota fails the step at once, whatever its retry; a rate limit is
// tried again by the step's retry, after its backoff.
func TestRunProviderErrors(t *testing.T) {
	src := `version: 1
id: news
trigger: {manual: true}
steps:
  - id: pick
    use: llm.select
    retry: {max: 3, backoff: 10s}
    with: {items: ` + news4 + `, instruction: pick, count: 1}
`
	t.Run("quota", func(t *testing.T) {
		reg, fp, _ := newModels(t, 2, fake.Fail(&provider.Error{Kind: provider.Quota, Status: 429, Message: "daily limit reached"}))
		e := newEnv(t, reg)
		e.save(src)
		row, steps := e.run("news")
		if row.Status != store.RunFailed || steps[0].Attempts != 1 || !strings.Contains(steps[0].Error, "quota") || len(fp.Calls()) != 1 {
			t.Errorf("run %+v\nsteps %+v", row, steps)
		}
	})
	t.Run("answer too long", func(t *testing.T) {
		// An answer cut at its time limit (TASK-089) would most likely run
		// as long again: the step fails at once, whatever its retry.
		reg, fp, _ := newModels(t, 2, fake.Fail(provider.TransportError("p", "the answer was cut: it was still streaming after 20m0s", provider.ErrTooLong)))
		e := newEnv(t, reg)
		e.save(src)
		row, steps := e.run("news")
		if row.Status != store.RunFailed || steps[0].Attempts != 1 || !strings.Contains(steps[0].Error, "still streaming") || len(fp.Calls()) != 1 {
			t.Errorf("run %+v\nsteps %+v", row, steps)
		}
	})
	t.Run("rate limited", func(t *testing.T) {
		reg, fp, _ := newModels(t, 2, fake.Fail(&provider.Error{Kind: provider.RateLimited, Status: 429, RetryAfter: time.Millisecond}),
			answer(`{"chosen":[{"index":1}]}`, 40, 4))
		e := newEnv(t, reg)
		e.save(src)
		rid := e.start("news")
		e.clock.WaitTimer(t, 10*time.Second) // the step's backoff
		e.clock.Advance(10 * time.Second)
		row, steps := e.wait(rid)
		if row.Status != store.RunSuccess || steps[0].Attempts != 2 || len(fp.Calls()) != 2 || row.Tokens != (store.Usage{Input: 40, Output: 4}) {
			t.Errorf("run %+v\nsteps %+v", row, steps)
		}
	})
}

// paused is a Models whose calls wait, as for a provider's pause, until
// the test lets them go; then the request is sent, and the model takes
// until its context ends when slow is set.
type paused struct {
	waiting chan struct{} // a call waits
	sent    chan struct{} // a call was sent
	goOn    chan struct{}
	slow    bool
}

func (p *paused) Stream(ctx context.Context, _ limit.Priority, req provider.Request) iter.Seq2[provider.Event, error] {
	return func(yield func(provider.Event, error) bool) {
		if !yield(provider.Event{Kind: provider.EventWait, Wait: time.Hour, Paused: provider.RateLimited}, nil) {
			return
		}
		p.waiting <- struct{}{}
		select {
		case <-p.goOn:
		case <-ctx.Done():
			yield(provider.Event{}, ctx.Err())
			return
		}
		req.OnSend()
		p.sent <- struct{}{}
		if p.slow {
			<-ctx.Done()
			yield(provider.Event{}, ctx.Err())
			return
		}
		for _, ev := range answer(`{"chosen":[{"index":0}]}`, 5, 5).Events {
			if !yield(ev, nil) {
				return
			}
		}
	}
}

// Time waiting for a provider's pause doesn't use up the step's timeout,
// but the model's own time does, and the run's timeout counts both (SPEC
// 6.5).
func TestPauseDoesNotUseStepTimeout(t *testing.T) {
	src := func(runTimeout string) string {
		return `version: 1
id: news
trigger: {manual: true}
timeout: ` + runTimeout + `
steps:
  - id: pick
    use: llm.select
    timeout: 5s
    with: {items: ` + news4 + `, instruction: pick, count: 1}
`
	}
	newPaused := func(slow bool) *paused {
		return &paused{waiting: make(chan struct{}, 1), sent: make(chan struct{}, 1), goOn: make(chan struct{}), slow: slow}
	}
	t.Run("pause", func(t *testing.T) {
		p := newPaused(false)
		e := newEnv(t, p)
		e.save(src("5m"))
		rid := e.start("news")
		<-p.waiting
		// While the call waits, no timer is due within the minute: the
		// step's 5 s are held (the run's 5 m are not).
		if n := e.clock.due(time.Minute); n != 0 {
			t.Fatalf("%d timers are due within a minute while the call waits", n)
		}
		e.clock.Advance(time.Minute)
		close(p.goOn)
		row, steps := e.wait(rid)
		if row.Status != store.RunSuccess || steps[0].Attempts != 1 {
			t.Errorf("run %+v\nsteps %+v", row, steps)
		}
	})
	t.Run("the model's time", func(t *testing.T) {
		p := newPaused(true)
		e := newEnv(t, p)
		e.save(src("5m"))
		rid := e.start("news")
		<-p.waiting
		e.clock.Advance(time.Minute)
		close(p.goOn)
		<-p.sent
		e.clock.WaitTimer(t, 5*time.Second) // the step's timeout runs again, whole
		e.clock.Advance(5 * time.Second)
		row, steps := e.wait(rid)
		if row.Status != store.RunFailed || !strings.Contains(steps[0].Error, "the step took longer than its timeout (5s)") {
			t.Errorf("run %+v\nsteps %+v", row, steps)
		}
	})
	t.Run("the run's timeout", func(t *testing.T) {
		p := newPaused(false)
		e := newEnv(t, p)
		e.save(src("2m"))
		rid := e.start("news")
		<-p.waiting
		e.clock.Advance(2 * time.Minute)
		row, steps := e.wait(rid)
		if row.Status != store.RunFailed || !strings.Contains(row.Error, "timeout") {
			t.Errorf("run %+v\nsteps %+v", row, steps)
		}
	})
}

// A model alias that isn't set up fails validation, at save and at a
// run's start; a step without a model uses fast (SPEC 6.5). add can't
// name the index field.
func TestModelAliasValidation(t *testing.T) {
	var mu sync.Mutex
	aliases := map[string]string{"fast": "p/m1", "default": "p/m1"}
	view.SetModels(Aliases{Get: func() map[string]string {
		mu.Lock()
		defer mu.Unlock()
		return maps.Clone(aliases)
	}})
	t.Cleanup(func() { view.SetModels(nil) })
	reg, _, _ := newModels(t, 2, answer(`{"chosen":[{"index":0}]}`, 5, 5))
	e := newEnv(t, reg)
	pl := func(with string) string {
		return "version: 1\nid: news\ntrigger: {manual: true}\nsteps:\n  - id: pick\n    use: llm.select\n    with: {items: [a, b], instruction: pick, count: 1" + with + "}\n"
	}
	if res := e.validate(pl(", model: smart")); res.OK() || !strings.Contains(res.String(), "there is no model alias smart; model takes an alias from Settings → Models: default, fast") {
		t.Errorf("smart:\n%s", res)
	}
	if res := e.validate(pl(", add: {index: string}")); res.OK() || !strings.Contains(res.String(), "index is the name of each chosen item's place") {
		t.Errorf("add index:\n%s", res)
	}
	e.save(pl(""))
	// The user removes fast: the saved pipeline fails at its start, and
	// is marked broken.
	mu.Lock()
	delete(aliases, "fast")
	mu.Unlock()
	res := e.validate(pl(""))
	if issues := res.Errors(); len(issues) != 1 || issues[0].Path != "/steps/0" ||
		issues[0].Msg != store.SettingsIssue+"no model is connected for the alias fast, the default for pipeline steps; the user connects one there" {
		t.Errorf("no model:\n%s", res)
	}
	broken, err := view.BrokenPipelines(e.ctx, e.proj.DB)
	if err != nil || len(broken["news"]) == 0 {
		t.Errorf("broken %v, %v", broken, err)
	}
	row, _ := e.run("news")
	if row.Status != store.RunFailed || !strings.Contains(row.Error, "doesn't pass validation") || !strings.Contains(row.Error, "alias fast") {
		t.Errorf("run %+v", row)
	}
	// Set again, the broken mark goes without a save.
	mu.Lock()
	aliases["fast"] = "p/m1"
	mu.Unlock()
	if broken, err := view.BrokenPipelines(e.ctx, e.proj.DB); err != nil || len(broken) != 0 {
		t.Errorf("broken %v, %v", broken, err)
	}
}
