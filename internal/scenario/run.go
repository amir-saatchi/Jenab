package scenario

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"iter"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/amir-saatchi/jenab/internal/agent"
	"github.com/amir-saatchi/jenab/internal/app"
	"github.com/amir-saatchi/jenab/internal/appinfo"
	"github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/config"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/limit"
	"github.com/amir-saatchi/jenab/internal/pipeline"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/provider"
	"github.com/amir-saatchi/jenab/internal/provider/fake"
	"github.com/amir-saatchi/jenab/internal/secret"
	"github.com/amir-saatchi/jenab/internal/skill"
	"github.com/amir-saatchi/jenab/internal/store"
	"github.com/amir-saatchi/jenab/internal/tool"
	"github.com/amir-saatchi/jenab/internal/view"
)

// Harnesses: the app's own, and P2-13's plain chat harness (agent
// Deps.Plain), whose chats get only plainTools.
const (
	HarnessJenab = "jenab"
	HarnessPlain = "plain"
)

// Harnesses are the harnesses a run can use.
var Harnesses = []string{HarnessJenab, HarnessPlain}

// plainTools are the plain harness's tools: a page, reading on in it and
// a question to the user. No data tools, memory, notes, history search,
// bucket or skills.
var plainTools = []string{"fetch_page", "read_ref", "search_ref", "ask_user"}

// Options are how a set runs.
type Options struct {
	Models *Models // the providers and the models to run
	// Harnesses run each scenario in each of them, for P2-13's side by
	// side; empty is the app's alone, with no harness in the report.
	Harnesses []string
	Backends  map[provider.Kind]provider.Factory
	Reps      int     // runs of each scenario on each model; 0 means 1
	Scale     float64 // multiplies tool delays and message times; 0 means 1
	Timeout   time.Duration
	Parallel  int      // runs at a time; 0 means 1
	Only      []string // scenario IDs to run; empty runs all
	Temp      string   // where the runs' projects go; "" is the system's
	Keep      bool     // keep the runs' projects
	Log       *slog.Logger
	Progress  func(Run) // called after each run
	// Quotas keeps the models stopped on their quota across RunSet calls;
	// nil keeps them for this set only (TASK-048).
	Quotas *Quotas
	// QuotaStop is called once for a model whose provider said its daily
	// quota or credit is used up (provider.Quota), with the run where it
	// did. No more runs start on that model; its runs under way end as
	// they do (TASK-048).
	QuotaStop func(model string, at Run)
	// Settings changes the app settings of every run, after the set's
	// and the scenario's.
	Settings func(*config.Settings)
	// Script plays scripted answers instead of a model, for runs without
	// keys; Models are then ScriptedModels.
	Script *Script
	// Grounding sets SPIKE-032's number check over the sets' and the
	// scenarios'.
	Grounding *GroundingSpec
	// Deps changes each run's orchestrator deps before it starts, such as
	// SPIKE-028's tool registry and index. Spike-only: nil leaves them as
	// the runner builds them.
	Deps func(*agent.Deps)
	// Call maps a tool call to the call the checks read, such as
	// SPIKE-028's call_tool to the tool it runs; the transcript shows
	// both. Spike-only: nil reads every call as it is.
	Call func(name, args string) (string, string)
	// Setup changes the chat under test before the first message, such as
	// SPIKE-028's earlier turns in a long chat. Spike-only: nil leaves the
	// chat as the runner makes it.
	Setup func(ctx context.Context, sc *Scenario, p *project.Project, c id.Chat) error
	// Examples keeps every request the providers answered, with the
	// answer, as training examples beside each transcript (SPIKE-046).
	Examples bool
}

// DefaultTimeout bounds one run.
const DefaultTimeout = 10 * time.Minute

// Run runs every scenario of the set on every model and returns the
// report. Each run gets a new project, so runs don't share anything.
func RunSet(ctx context.Context, s *Set, opt Options) (*Report, error) {
	if opt.Models == nil || len(opt.Models.Run) == 0 {
		return nil, errors.New("scenario: no models to run")
	}
	if opt.Reps <= 0 {
		opt.Reps = 1
	}
	if opt.Scale <= 0 {
		opt.Scale = 1
	}
	if opt.Timeout <= 0 {
		opt.Timeout = DefaultTimeout
	}
	if opt.Parallel <= 0 {
		opt.Parallel = 1
	}
	if opt.Log == nil {
		opt.Log = slog.New(slog.DiscardHandler)
	}
	for _, h := range opt.Harnesses {
		if !slices.Contains(Harnesses, h) {
			return nil, fmt.Errorf("scenario: harness %q: the harnesses are %s", h, strings.Join(Harnesses, ", "))
		}
	}
	harnesses := opt.Harnesses
	if len(harnesses) == 0 {
		harnesses = []string{""}
	}
	for _, n := range opt.Only {
		if !slices.ContainsFunc(s.Scenarios, func(sc *Scenario) bool { return sc.ID == n }) {
			return nil, fmt.Errorf("scenario: no scenario %s in the set", n)
		}
	}
	skills, err := s.skillSet()
	if err != nil {
		return nil, fmt.Errorf("scenario: %w", err)
	}
	type job struct {
		model   string
		harness string
		sc      *Scenario
		rep     int
		i       int
	}
	// Models take turns, so parallel runs spread over the providers.
	var jobs []job
	for _, sc := range s.Scenarios {
		if len(opt.Only) > 0 && !slices.Contains(opt.Only, sc.ID) {
			continue
		}
		for rep := 1; rep <= opt.Reps; rep++ {
			for _, m := range opt.Models.Run {
				for _, h := range harnesses {
					jobs = append(jobs, job{m, h, sc, rep, len(jobs)})
				}
			}
		}
	}
	rep := &Report{Set: s.Title, Split: s.Split, Dir: s.Dir, Started: time.Now().UTC(), Scale: opt.Scale, Reps: opt.Reps, Models: opt.Models.Run, Harnesses: opt.Harnesses}
	runs := make([]Run, len(jobs))
	ch := make(chan job)
	var wg sync.WaitGroup
	var mu sync.Mutex
	quotas := opt.Quotas
	if quotas == nil {
		quotas = &Quotas{}
	}
	for range opt.Parallel {
		wg.Go(func() {
			for j := range ch {
				var r Run
				if _, out := quotas.Stopped(j.model); out && j.sc.skip() == "" {
					r = Run{Model: j.model, Harness: j.harness, Scenario: j.sc.ID, Rep: j.rep, Skipped: QuotaSkip(j.model)}
				} else {
					r = (&run{opt: opt, sc: j.sc, skills: skills, model: j.model, harness: j.harness}).do(ctx, j.rep)
				}
				runs[j.i] = r
				mu.Lock()
				if opt.Progress != nil {
					opt.Progress(r)
				}
				if r.Quota && quotas.stop(j.model, s.Title+", "+r.at()) && opt.QuotaStop != nil {
					opt.QuotaStop(j.model, r)
				}
				mu.Unlock()
			}
		})
	}
	for _, j := range jobs {
		if ctx.Err() != nil {
			break
		}
		ch <- j
	}
	close(ch)
	wg.Wait()
	for _, r := range runs {
		if r.Model != "" {
			rep.Runs = append(rep.Runs, r)
		}
	}
	for _, m := range rep.Models {
		where, out := quotas.Stopped(m)
		if !out {
			continue
		}
		if rep.QuotaStops == nil {
			rep.QuotaStops = map[string]string{}
		}
		if q, ok := rep.quotaRun(m); ok {
			rep.QuotaStops[m] = "at " + q.at()
		} else {
			rep.QuotaStops[m] = "earlier, at " + where
		}
	}
	rep.Took = time.Since(rep.Started).Seconds()
	rep.summarize()
	return rep, ctx.Err()
}

// Quotas are the models whose provider said the daily quota or credit is
// used up, with the run where it did. RunSet starts no more runs on them;
// one Quotas over several sets keeps them stopped in the later sets too
// (TASK-048). The zero value is ready; it is safe for concurrent use.
type Quotas struct {
	mu sync.Mutex
	at map[string]string // model: "<set>, <scenario> r<rep>"
}

// Stopped reports whether model stopped on its quota, and where.
func (q *Quotas) Stopped(model string) (string, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	where, ok := q.at[model]
	return where, ok
}

// stop marks model as stopped at where. It reports whether this is the
// first stop for model.
func (q *Quotas) stop(model, where string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if _, ok := q.at[model]; ok {
		return false
	}
	if q.at == nil {
		q.at = map[string]string{}
	}
	q.at[model] = where
	return true
}

// run is one scenario on one model.
type run struct {
	opt    Options
	sc     *Scenario
	skills *skill.Set
	model  string // "provider/id"
	// harness is jenab or plain, or "" for the app's without a name in
	// the report.
	harness string
	db      *sql.DB
	fp      *fake.Provider // the scripted model, with Options.Script
	stepsFP *fake.Provider // the same for the LLM steps of its pipelines

	// The app: opened at the start and again after a restart.
	paths  config.Paths
	traces *agent.Traces // kept across restarts, so the record has every request
	reg    *store.Registry
	pm     *project.Manager
	o      *agent.Orchestrator
	stop   context.CancelFunc
	opened bool             // and not closed again; the fields above and below can be nil when open failed
	runs   *pipeline.Runner // P4-09
	site   *site            // the web its steps reach
	// svc are the app's services over the same projects and orchestrator,
	// for the steps on pages (P3-13).
	svc app.Bound

	pid   id.Project
	cid   id.Chat   // the chat under test now
	chats []id.Chat // the chats under test, in order: more with a new_chat message

	// undos say what each undo or redo message did, for the transcript.
	undos []string
	// steps are what each step message did, for the transcript and
	// step_shows.
	steps []stepRecord

	// requests counts every request the providers got, traced or not,
	// such as Refresh memory's and titles'.
	requests atomic.Int64
	// lists counts the providers' model lists (Models), which page steps
	// count as requests too (P3-13 review).
	lists atomic.Int64
	// quota is set when a provider answered with provider.Quota: its
	// daily quota or credit is used up (TASK-048).
	quota atomic.Bool
	// capture keeps the requests and answers with Options.Examples.
	capture *capture

	// day is the clock's day since a message with a day; nil is the set's.
	day atomic.Pointer[time.Time]

	// fakeCalls are the fake tools' calls so far, as `tool {args}`, for
	// rules with After.
	fakeMu    sync.Mutex
	fakeCalls []string
}

// rule picks the fake rule for a call and records the call, so later
// calls' rules with After see it.
func (r *run) rule(tool, args string) *Rule {
	r.fakeMu.Lock()
	defer r.fakeMu.Unlock()
	rule := r.sc.rule(tool, args, r.fakeCalls)
	r.fakeCalls = append(r.fakeCalls, tool+" "+args)
	return rule
}

// note records a call of a fake that has no rules (sql, describe and
// config kinds), for After.
func (r *run) note(tool, args string) {
	r.fakeMu.Lock()
	defer r.fakeMu.Unlock()
	r.fakeCalls = append(r.fakeCalls, tool+" "+args)
}

// plain reports whether the run is in the plain chat harness.
func (r *run) plain() bool { return r.harness == HarnessPlain }

func (r *run) do(ctx context.Context, rep int) Run {
	out := Run{Model: r.model, Harness: r.harness, Scenario: r.sc.ID, Rep: rep}
	if why := r.sc.skip(); why != "" {
		out.Skipped = why
		return out
	}
	start := time.Now()
	rec, err := r.play(ctx)
	out.Seconds = time.Since(start).Seconds()
	out.Quota = r.quota.Load()
	if err != nil {
		out.Error = r.opt.Models.redact(err.Error())
	}
	if rec != nil {
		out.Turns, out.Requests, out.Prompt, out.PeakPrompt, out.Output = rec.turns(), len(rec.requests), rec.prompt(), rec.peak(), rec.output()
		out.SubRequests = rec.subRequests
		u := rec.usage()
		out.Input, out.CacheRead, out.CacheWrite = u.Input, u.CacheRead, u.CacheWrite
		out.ThinkingDropped, out.DropRequests, out.Breaks = u.ThinkingDropped, rec.dropRequests(), rec.breaks()
		if e := rec.failure(); e != "" && out.Error == "" {
			out.Error = r.opt.Models.redact(e)
		}
		if g := r.grounding(); g != nil && g.Mode != "" {
			rec.grounding = g
			out.GroundMode, out.GroundK, out.GroundVariant = g.Mode, g.agent().Threshold(), g.Variant()
			out.Grounding, out.GroundExtra = rec.groundResults(), rec.groundExtra()
		}
		out.ProviderRequests = int(r.requests.Load())
		out.TurnStats, out.MemoryTokens, out.NotesTokens = rec.turnStats(), rec.memoryTokens, rec.notesTokens
		out.Asserts = check(rec, r.sc)
		out.Transcript = r.opt.Models.redact(rec.transcript())
		out.Examples = r.opt.Models.redact(r.capture.examples(rec))
	}
	return out
}

// play runs the scenario and records it.
func (r *run) play(ctx context.Context) (*record, error) {
	ctx, cancel := context.WithTimeout(ctx, r.opt.Timeout)
	defer cancel()
	// late reports a run out of time as such, wherever it hit: setting up,
	// waiting for the chat, for a message's time, or in a restart.
	late := func(err error) error {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return fmt.Errorf("the run took longer than %s", r.opt.Timeout)
		}
		return err
	}
	root, err := os.MkdirTemp(r.opt.Temp, "jenab-scenario-")
	if err != nil {
		return nil, err
	}
	if !r.opt.Keep {
		defer os.RemoveAll(root)
	}
	if r.sc.set.Fixture != "" {
		if r.db, err = openFixture(ctx, r.sc.set.Fixture); err != nil {
			return nil, late(err)
		}
		defer r.db.Close()
	}
	r.paths = config.Paths{Root: root, Registry: filepath.Join(root, "registry.db")}.WithDataFolder(filepath.Join(root, "data"))
	r.traces = agent.NewTraces()
	if r.opt.Script != nil {
		r.fp = fake.New(r.opt.Script.replies(r.sc.ID)...) // one per run, so a restart goes on with it
		r.stepsFP = fake.New(fakeReplies(r.opt.Script.Steps[r.sc.ID])...)
	}
	defer func() { r.close(context.WithoutCancel(ctx)) }()
	if err := r.open(ctx); err != nil {
		return nil, late(err)
	}
	if r.pid, err = r.pm.Create(ctx, r.sc.set.Title); err != nil {
		return nil, late(err)
	}
	if err := r.setup(ctx); err != nil {
		return nil, late(err)
	}
	if err := r.spikeSetup(ctx); err != nil {
		return nil, late(err)
	}
	if err := r.history(ctx); err != nil {
		return nil, late(err)
	}
	sent, err := r.send(ctx)
	if err = late(err); ctx.Err() != nil && r.o != nil {
		r.o.Stop(r.pid, r.cid)
	}
	rec, rerr := r.record(context.WithoutCancel(ctx), r.traces, sent)
	return rec, errors.Join(err, rerr)
}

// open starts the app: the registry, the projects and the orchestrator.
func (r *run) open(ctx context.Context) error {
	reg, err := store.OpenRegistry(ctx, r.paths.Registry)
	if err != nil {
		return err
	}
	r.reg, r.opened = reg, true
	var o *agent.Orchestrator // set below, before anything opens a project
	r.pm = project.NewManager(project.Deps{Paths: r.paths, Registry: reg, Log: r.opt.Log,
		Opened: func(p id.Project) { o.TasksAtOpen(p) }})
	set := r.settings()
	backends := r.opt.Backends
	if r.fp != nil {
		backends = map[provider.Kind]provider.Factory{scriptedKind: r.fp.Factory()}
	}
	backends = counted(backends, &r.requests, &r.lists, &r.quota)
	if r.opt.Examples {
		if r.capture == nil { // a restart keeps what the run had
			r.capture = &capture{}
		}
		backends = capturing(backends, r.capture)
	}
	modelDeps := provider.Deps{
		Settings: set.LLM, Secrets: secret.New(r.opt.Models.keyring()), Gate: limit.NewGate(set.LLM.MaxParallelCalls),
		Backends: backends, Catalog: provider.MustCatalog(), Log: r.opt.Log,
	}
	models := provider.NewRegistry(modelDeps)
	stepModels := models
	if r.stepsFP != nil {
		modelDeps.Backends = counted(map[provider.Kind]provider.Factory{scriptedKind: r.stepsFP.Factory()}, &r.requests, &r.lists, &r.quota)
		stepModels = provider.NewRegistry(modelDeps)
	}
	appCtx, stop := context.WithCancel(context.WithoutCancel(ctx))
	r.stop = stop
	r.runs, err = r.newRuns(appCtx, stepModels, set, func(p id.Project, rid id.Run) { o.TaskEnded(p, tool.RunTask(rid)) })
	if err != nil {
		return err
	}
	runs := r.runs
	card := func(context.Context, *project.Project) (string, error) { return r.sc.set.Card, nil }
	if r.sc.set.ProjectCard {
		card = func(ctx context.Context, p *project.Project) (string, error) { return view.Card(ctx, p.DB, r.now()) }
	}
	d := agent.Deps{
		Context: appCtx, Projects: r.pm, Models: models, Tools: r.tools(), Settings: func() config.Settings { return set },
		Skills: r.skills, Traces: r.traces, Log: r.opt.Log,
		Card:      card,
		Now:       r.now,
		Grounding: r.grounding().agent(),
		// A chat's pipeline runs, as in the app (8.3, P4-09).
		TaskEnd: func(ctx context.Context, p *project.Project, task string) (*tool.TaskEnd, error) {
			return tool.RunEnd(ctx, runs, p.ID, task)
		},
		StopTask: func(p id.Project, task string) {
			if rid, ok := tool.TaskRun(task); ok {
				runs.Stop(p, rid)
			}
		},
		Timing: r.timing(),
	}
	if r.plain() {
		d.Plain, d.NoHistoryCards, d.Card, d.Skills = true, true, nil, nil
	}
	if r.opt.Deps != nil {
		r.opt.Deps(&d)
	}
	o = agent.New(d)
	r.o = o
	r.svc = app.NewServices(app.Services{Orchestrator: r.o, Projects: r.pm, Registry: reg, Models: models, Log: r.opt.Log})
	return nil
}

// grounding is the number check of the run (SPIKE-032): the runner's,
// the scenario's or the set's.
func (r *run) grounding() *GroundingSpec {
	if r.opt.Grounding != nil {
		return r.opt.Grounding
	}
	return r.sc.Grounding
}

// now is the clock: the set's day, or the last message's day, at the
// time of day now, so block 1's date matches the fixture's card.
func (r *run) now() time.Time {
	n := time.Now()
	day := r.sc.set.Today
	if d := r.day.Load(); d != nil {
		day = *d
	}
	if day.IsZero() {
		return n
	}
	return time.Date(day.Year(), day.Month(), day.Day(), n.Hour(), n.Minute(), n.Second(), n.Nanosecond(), time.Local)
}

// close shuts the app down as it does on quit: no new turns, running ones
// stopped, then the projects and the registry closed. A closed app is
// closed again without effect, and of one that didn't open, what did.
func (r *run) close(ctx context.Context) error {
	if !r.opened {
		return nil
	}
	defer func() { r.opened, r.o, r.runs, r.stop, r.site = false, nil, nil, nil, nil }()
	if r.o != nil {
		r.o.Refuse()
	}
	if r.runs != nil {
		r.runs.Refuse()
	}
	if r.stop != nil {
		r.stop()
	}
	if r.site != nil {
		defer r.site.close()
	}
	wctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if r.o != nil {
		if err := r.o.Wait(wctx); err != nil {
			r.opt.Log.Warn("scenario: turns still running at the end", "scenario", r.sc.ID, "err", err)
		}
	}
	if r.runs != nil {
		if err := r.runs.Wait(wctx); err != nil {
			r.opt.Log.Warn("scenario: pipeline runs still going at the end", "scenario", r.sc.ID, "err", err)
		}
	}
	return errors.Join(r.pm.CloseAll(ctx), r.reg.Close())
}

// restart closes the app and opens it again from disk.
func (r *run) restart(ctx context.Context) error {
	if err := r.close(ctx); err != nil {
		return fmt.Errorf("restart: %w", err)
	}
	if err := r.open(ctx); err != nil {
		return fmt.Errorf("restart: %w", err)
	}
	return nil
}

// setup fills the project's database and adds the set's other chats and
// the chat under test.
func (r *run) setup(ctx context.Context) error {
	p, err := r.pm.Open(ctx, r.pid)
	if err != nil {
		return err
	}
	defer p.Release()
	if r.sc.set.Data != "" {
		_, err := store.Do(ctx, p.DB.DB, limit.Interactive, func(tx *sql.Tx) (sql.Result, error) {
			return tx.ExecContext(ctx, r.sc.set.Data)
		})
		if err != nil {
			return fmt.Errorf("data: %w", err)
		}
	}
	for _, c := range r.sc.set.Chats {
		ch, err := p.Chats.CreateChat(ctx, id.SourceUser, chat.Chat{Title: c.Title, Role: c.Role})
		if err != nil {
			return fmt.Errorf("chat %q: %w", c.Title, err)
		}
		if c.Notes != "" {
			if _, err := p.Chats.SaveNotes(ctx, chat.SessionNote{Chat: ch.ID, Content: c.Notes}); err != nil {
				return fmt.Errorf("chat %q: notes: %w", c.Title, err)
			}
		}
	}
	if r.sc.Context == "mother" {
		cs, err := p.Chats.Chats(ctx)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(cs, func(c chat.Chat) bool { return c.Kind == chat.KindMother })
		if i < 0 {
			return errors.New("the project has no " + appinfo.Mother + " chat")
		}
		r.cid = cs[i].ID
		r.chats = []id.Chat{r.cid}
		if len(r.sc.Skills) > 0 {
			_, err = p.Chats.SetSkills(ctx, r.cid, r.sc.Skills)
		}
		return err
	}
	title := r.sc.Title
	if title == "" {
		title = r.sc.ID
	}
	if len([]rune(title)) > 60 {
		title = string([]rune(title)[:60])
	}
	return r.newChat(ctx, p, title)
}

// spikeSetup runs Options.Setup on the chat under test (SPIKE-028,
// spike-only).
func (r *run) spikeSetup(ctx context.Context) error {
	if r.opt.Setup == nil {
		return nil
	}
	p, err := r.pm.Open(ctx, r.pid)
	if err != nil {
		return err
	}
	defer p.Release()
	return r.opt.Setup(ctx, r.sc, p, r.cid)
}

// history writes the scenario's earlier turns to the chat under test.
func (r *run) history(ctx context.Context) error {
	if len(r.sc.History) == 0 {
		return nil
	}
	p, err := r.pm.Open(ctx, r.pid)
	if err != nil {
		return err
	}
	defer p.Release()
	text := func(s string) []chat.Part { return []chat.Part{{Kind: chat.PartText, Text: &chat.Text{Text: s}}} }
	for i, h := range r.sc.History {
		for _, m := range []chat.Message{
			{Chat: r.cid, Turn: i + 1, Role: chat.RoleUser, Parts: text(h.User)},
			{Chat: r.cid, Turn: i + 1, Role: chat.RoleAssistant, Parts: text(h.Assistant), Model: r.model},
		} {
			if _, _, err := p.Chats.AppendMessage(ctx, m); err != nil {
				return fmt.Errorf("history[%d]: %w", i, err)
			}
		}
	}
	return nil
}

// counted wraps each backend so the run counts its requests (n) and its
// model lists (lists), and marks quota when one comes back with the
// provider layer's Quota kind.
func counted(backends map[provider.Kind]provider.Factory, n, lists *atomic.Int64, quota *atomic.Bool) map[provider.Kind]provider.Factory {
	out := make(map[provider.Kind]provider.Factory, len(backends))
	for k, f := range backends {
		out[k] = func(c provider.Connection) (provider.Provider, error) {
			p, err := f(c)
			if err != nil {
				return nil, err
			}
			return counting{p, n, lists, quota}, nil
		}
	}
	return out
}

type counting struct {
	provider.Provider
	n     *atomic.Int64
	lists *atomic.Int64
	quota *atomic.Bool
}

func (c counting) Models(ctx context.Context) ([]provider.ModelInfo, error) {
	c.lists.Add(1)
	return c.Provider.Models(ctx)
}

// calls are the provider calls of the run so far: requests and model
// lists.
func (r *run) calls() int64 { return r.requests.Load() + r.lists.Load() }

func (c counting) Stream(ctx context.Context, req provider.Request) iter.Seq2[provider.Event, error] {
	c.n.Add(1)
	return func(yield func(provider.Event, error) bool) {
		for ev, err := range c.Provider.Stream(ctx, req) {
			var pe *provider.Error
			if errors.As(err, &pe) && pe.Kind == provider.Quota {
				c.quota.Store(true)
			}
			if !yield(ev, err) {
				return
			}
		}
	}
}

// QuotaSkip is why a run on model was skipped: an earlier run's provider
// said the quota or credit is used up.
func QuotaSkip(model string) string { return "quota: " + model }

// newChat makes a chat under test with the scenario's role and skills, and
// sends the next messages there.
func (r *run) newChat(ctx context.Context, p *project.Project, title string) error {
	ch, err := p.Chats.CreateChat(ctx, id.SourceUser, chat.Chat{Title: title, Role: r.sc.Role, Skills: r.sc.Skills})
	if err != nil {
		return err
	}
	r.cid = ch.ID
	r.chats = append(r.chats, ch.ID)
	return nil
}

// settings are the app's defaults with the set's and the scenario's
// settings, and the model under test as default and fast, so a title
// request, if any, goes to it too.
func (r *run) settings() config.Settings {
	s := r.sc.settings
	s.LLM.Providers = r.opt.Models.settings()
	s.LLM.Models = map[string]string{"default": r.model, "fast": r.model}
	if r.opt.Settings != nil {
		r.opt.Settings(&s)
	}
	return s
}

// sent is a scripted message the run sent.
type sent struct {
	index int
	id    id.Message
	at    time.Duration // since the start
	// done is when the chat was next idle, since the start: the end of
	// its turn for a message sent while the chat was idle.
	done time.Duration
}

// send plays the messages: one without a time waits until the chat is
// idle; one with a time is sent then, also during a turn. A restart comes
// once the chat is idle. At the end it waits until the chat is idle.
func (r *run) send(ctx context.Context) ([]sent, error) {
	start := time.Now()
	var out []sent
	idle := func() error {
		err := r.idle(ctx)
		if len(out) > 0 && out[len(out)-1].done == 0 {
			out[len(out)-1].done = time.Since(start)
		}
		return err
	}
	for i, m := range r.sc.Messages {
		if m.At == nil {
			if err := idle(); err != nil {
				return out, err
			}
		} else if err := r.sleep(ctx, time.Duration(*m.At)-time.Duration(float64(time.Since(start))/r.opt.Scale)); err != nil {
			return out, err
		}
		if m.Restart {
			if err := r.restart(ctx); err != nil {
				return out, err
			}
		}
		if m.NewChat {
			if err := r.nextChat(ctx); err != nil {
				return out, fmt.Errorf("message %d: %w", i+1, err)
			}
		}
		if !m.day.IsZero() {
			r.day.Store(&m.day)
		}
		if m.Undo != 0 || m.Redo != 0 {
			turn, redo, what := m.Undo, m.Redo != 0, "undo"
			if redo {
				turn, what = m.Redo, "redo"
			}
			if err := r.undo(ctx, i+1, turn, redo); err != nil {
				return out, fmt.Errorf("message %d: %s turn %d: %w", i+1, what, turn, err)
			}
			continue
		}
		if m.pageStep() {
			if err := r.pageAct(ctx, i+1, m); err != nil {
				return out, fmt.Errorf("message %d: %w", i+1, err)
			}
			continue
		}
		if m.Refresh {
			if err := r.o.Refresh(ctx, r.pid, r.cid, agent.RefreshOptions{}); err != nil {
				return out, fmt.Errorf("message %d: refresh: %w", i+1, err)
			}
			continue
		}
		mid, err := r.o.Send(ctx, r.pid, r.cid, agent.UserMessage{Text: m.Text})
		if err != nil {
			return out, fmt.Errorf("message %d: %w", i+1, err)
		}
		out = append(out, sent{index: i, id: mid, at: time.Since(start)})
	}
	return out, idle()
}

// stepHook, when set, is called as a step comes, before the wait
// (waited false) and after it (true); for the test.
var stepHook func(r *run, waited bool)

// pageAct runs a form, row_action or page step, message i of the
// scenario, and records it. It first waits until the app has no work
// left, a chat title or a memory refresh after the last turn included,
// so a late request of that work isn't counted as the step's. (The send
// loop's idle covers the chat under test; this covers the whole app.)
func (r *run) pageAct(ctx context.Context, i int, m Message) error {
	if stepHook != nil {
		stepHook(r, false)
	}
	if err := r.o.Wait(ctx); err != nil {
		return err
	}
	if stepHook != nil {
		stepHook(r, true)
	}
	var text, kind string
	var err error
	switch {
	case m.Page != nil:
		kind = "page"
		text, err = r.pageStep(ctx, m.Page)
	case m.Form != nil:
		kind = "form"
		text, err = r.formStep(ctx, m.Form)
	case m.RowAction != nil:
		kind = "row_action"
		text, err = r.rowStep(ctx, m.RowAction)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", kind, err)
	}
	if m.Restart {
		text = "After a restart.\n" + text
	}
	r.steps = append(r.steps, stepRecord{Index: i, Kind: kind, Text: text})
	return nil
}

// undo runs Undo turn, or Redo turn, on the record's turn: the chat under
// test that holds it, at that chat's own turn. It is message i. Conflicts,
// and a turn with nothing to undo, are recorded; the turn's rows then
// stay, for the checks to see.
func (r *run) undo(ctx context.Context, i, turn int, redo bool) error {
	p, err := r.pm.Open(ctx, r.pid)
	if err != nil {
		return err
	}
	base := 0
	var c id.Chat
	for _, ch := range r.chats {
		ms, _, err := p.Chats.Messages(ctx, ch, 1, 0)
		if err != nil {
			p.Release()
			return err
		}
		if n := turnsIn(ms); turn <= base+n {
			c = ch
			break
		} else {
			base += n
		}
	}
	p.Release()
	if c == "" {
		return fmt.Errorf("the chats have %d turns", base)
	}
	res, err := r.o.UndoTurn(ctx, r.pid, c, agent.UndoRequest{Turn: turn - base, Redo: redo})
	what, kind := "Undo", "undo"
	if redo {
		what, kind = "Redo", "redo"
	}
	var line string
	switch {
	case errors.Is(err, store.ErrNothingToUndo):
		line = fmt.Sprintf("%s turn %d: nothing to %s", what, turn, kind)
	case err != nil:
		return err
	case len(res.Conflicts) > 0:
		line = fmt.Sprintf("%s turn %d: not done, %d conflicts", what, turn, len(res.Conflicts))
	case !res.Done:
		line = fmt.Sprintf("%s turn %d: not done", what, turn)
	default:
		line = fmt.Sprintf("%s turn %d: done, %s", what, turn, res.Summary)
	}
	r.undos = append(r.undos, line)
	r.steps = append(r.steps, stepRecord{Index: i, Kind: kind, Text: line + "\n"})
	return nil
}

// nextChat makes the next chat under test, for a new_chat message.
func (r *run) nextChat(ctx context.Context) error {
	p, err := r.pm.Open(ctx, r.pid)
	if err != nil {
		return err
	}
	defer p.Release()
	title := r.sc.Title
	if title == "" {
		title = r.sc.ID
	}
	return r.newChat(ctx, p, fmt.Sprintf("%.50s (%d)", title, len(r.chats)+1))
}

// pollEvery is how often the runner looks at the chat.
const pollEvery = 25 * time.Millisecond

// idle waits until the chat's turn has ended, and the finish turns of the
// pipeline runs it started (8.3). A card or form the turn
// waits for is answered as a user without an opinion would: an approval
// once, a question with its recommended or first option.
func (r *run) idle(ctx context.Context) error {
	t := time.NewTicker(pollEvery)
	defer t.Stop()
	for {
		l := r.o.Live(r.pid, r.cid)
		if !l.Running {
			more, err := r.waitsForRun(ctx)
			if err != nil {
				return err
			}
			// A finish turn may have started, and taken the last task, since
			// l was read.
			if now := r.o.Live(r.pid, r.cid); !more && !now.Running && now.Turn == l.Turn {
				return nil
			}
		}
		if w := l.Waiting; w != nil {
			if err := r.answer(ctx, *w); err != nil {
				return err
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
	}
}

func (r *run) answer(ctx context.Context, w chat.Waiting) error {
	a := agent.Answer{Message: w.Message, Index: w.Index}
	p, err := r.waitingPart(ctx, w)
	if err != nil {
		return err
	}
	if c := p.Approval; c != nil {
		a.Grant = chat.GrantOnce
		if _, ok := c.Option(a.Grant); !ok {
			a.Grant = chat.GrantAlways // a host's card has no Once (8.8)
		}
	} else {
		q := p.Question
		a.Answers = map[string][]string{}
		for _, it := range q.Questions {
			pick := it.Options[0].Label
			for _, o := range it.Options {
				if o.Recommended {
					pick = o.Label
					break
				}
			}
			a.Answers[it.Header] = []string{pick}
		}
	}
	err = r.o.Answer(r.pid, r.cid, a)
	if errors.Is(err, agent.ErrNotWaiting) {
		return nil // answered or stopped meanwhile
	}
	return err
}

// waitingPart is the card or form the turn waits for.
func (r *run) waitingPart(ctx context.Context, w chat.Waiting) (chat.Part, error) {
	p, err := r.pm.Open(ctx, r.pid)
	if err != nil {
		return chat.Part{}, err
	}
	defer p.Release()
	ms, _, err := p.Chats.Messages(ctx, r.cid, 1, 0)
	if err != nil {
		return chat.Part{}, err
	}
	for _, m := range ms {
		if m.ID == w.Message && w.Index < len(m.Parts) {
			if p := m.Parts[w.Index]; p.Approval != nil || p.Question != nil && len(p.Question.Questions) > 0 {
				return p, nil
			}
		}
	}
	return chat.Part{}, fmt.Errorf("the card or form the turn waits for is not in %s", w.Message)
}
