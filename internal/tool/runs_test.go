package tool

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/config"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/limit"
	"github.com/amir-saatchi/jenab/internal/pipeline"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/skill"
	"github.com/amir-saatchi/jenab/internal/store"
	"github.com/amir-saatchi/jenab/internal/view"
)

// runTurn is a configTurn in a project the manager opened, with a runner
// for its pipelines. http.get is a fake that gives {"close": 93000}, or
// waits for hold first.
type runTurn struct {
	*configTurn
	runs     *pipeline.Runner
	pm       *project.Manager
	hold     chan struct{} // nil doesn't wait
	entered  chan struct{} // with hold: http.get waits now
	notified []string
}

func newRunTurn(t *testing.T) *runTurn {
	t.Helper()
	ctx := context.Background()
	root := t.TempDir()
	paths := config.Paths{Root: root, Registry: filepath.Join(root, "registry.db"), LastData: filepath.Join(root, "data-folder")}.WithDataFolder(filepath.Join(root, "data"))
	reg, err := store.OpenRegistry(ctx, paths.Registry)
	if err != nil {
		t.Fatal(err)
	}
	pm := project.NewManager(project.Deps{Paths: paths, Registry: reg})
	pid, err := pm.Create(ctx, "Test")
	if err != nil {
		t.Fatal(err)
	}
	p, err := pm.Open(ctx, pid)
	if err != nil {
		t.Fatal(err)
	}
	c, err := p.Chats.CreateChat(ctx, id.SourceUser, chat.Chat{Title: "Prices"})
	if err != nil {
		t.Fatal(err)
	}
	rt := &runTurn{entered: make(chan struct{}, 1), configTurn: &configTurn{env: &Env{Project: p, Chat: c.ID, Priority: limit.Interactive, PreviewTokens: 2000}, tools: map[string]Tool{}}}
	execAll(t, rt.env, configFixture...)

	cat := view.BuiltinSteps()
	if err := pipeline.RegisterDataSteps(cat, pipeline.DataSteps{Notify: func(_ *project.Project, n store.Notification) {
		rt.notified = append(rt.notified, n.Title)
	}}); err != nil {
		t.Fatal(err)
	}
	if err := pipeline.Register(cat, "http.get", pipeline.Step{Run: func(ctx context.Context, in *pipeline.Input) (pipeline.Output, error) {
		if rt.hold != nil {
			select {
			case rt.entered <- struct{}{}:
			default:
			}
			select {
			case <-rt.hold:
			case <-ctx.Done():
				return pipeline.Output{}, ctx.Err()
			}
		}
		return pipeline.Output{Values: map[string]any{"status": int64(200), "json": map[string]any{"close": int64(93000), "price": int64(93000)}}}, nil
	}}); err != nil {
		t.Fatal(err)
	}
	if err := pipeline.Register(cat, "feed.read", pipeline.Step{Run: func(context.Context, *pipeline.Input) (pipeline.Output, error) {
		return pipeline.Output{Values: map[string]any{"items": []any{map[string]any{"title": "Gold up", "url": "https://news.example.com/1", "summary": "", "published": "2026-12-01T08:00:00Z", "feed": "Markets"}}}}, nil
	}}); err != nil {
		t.Fatal(err)
	}
	appCtx, cancel := context.WithCancel(ctx)
	rt.pm = pm
	rt.runs = pipeline.New(pipeline.Deps{Context: appCtx, Projects: pm, Steps: cat, MaxParallel: 2, Location: func() *time.Location { return time.UTC }})
	t.Cleanup(func() {
		rt.runs.Refuse()
		cancel()
		if err := rt.runs.Wait(ctx); err != nil {
			t.Error(err)
		}
		p.Release()
		pm.CloseAll(ctx)
		reg.Close()
	})
	rt.begin(1)
	for _, tl := range append(ConfigTools(), RunTools(rt.runs)...) {
		rt.tools[tl.Spec().Name] = tl
	}
	return rt
}

// marks runs a call as a turn does, and reports whether it read outside
// data.
func (rt *runTurn) marks(t *testing.T, ctx context.Context, name string, args any) (Result, bool) {
	t.Helper()
	b, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	ctx, reads := store.WatchReads(ctx)
	r, err := Run(ctx, rt.tools[name], Call{ID: "c1", Args: b, Env: rt.env})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return r, reads.Outside()
}

func (rt *runTurn) prices(t *testing.T) int {
	t.Helper()
	n, err := store.Do(context.Background(), rt.env.Project.DB.DB, limit.Interactive, func(tx *sql.Tx) (n int, err error) {
		return n, tx.QueryRow(`SELECT count(*) FROM btc_prices`).Scan(&n)
	})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func dry(p string, inputs map[string]any) map[string]any {
	m := map[string]any{"pipeline": p}
	if inputs != nil {
		m["inputs"] = inputs
	}
	return m
}

const localYAML = `version: 1
id: note_it
trigger: { manual: true }
inputs:
  day: { type: date, default: today }
  price: { type: number, default: 1 }
steps:
  - { id: save, use: db.insert, with: { table: btc_prices, row: { date: "${{ inputs.day }}", price: "${{ inputs.price }}" } } }
  - { id: tell, use: app.notify, with: { title: "Saved", message: "${{ inputs.price }} saved" } }
`

// dry_run runs a pipeline that isn't saved on a copy and tells each step's
// outcome; the project has none of it (6.8).
func TestDryRunTool(t *testing.T) {
	rt := newRunTurn(t)
	r := rt.ok(t, "dry_run", dry(localYAML, map[string]any{"day": "2026-12-01", "price": 5}))
	contains(t, r.Text, "Dry run of note_it: success", "nothing was saved, stored or sent", "1. save: success", "2. tell: success", "not sent, as this is a dry run", "5 saved")
	if strings.Contains(r.Text, "5.0") {
		t.Errorf("a whole number became a fraction:\n%s", r.Text)
	}
	if !r.Whole || len(r.Notices) != 0 {
		t.Errorf("whole %v, notices %+v", r.Whole, r.Notices)
	}
	if n := rt.prices(t); n != 2 {
		t.Errorf("btc_prices has %d rows, want its 2", n)
	}
	if len(rt.notified) != 0 {
		t.Errorf("notified %v", rt.notified)
	}
	if left, err := os.ReadDir(filepath.Join(rt.env.Project.Dir, "tmp")); err != nil || len(left) != 0 {
		t.Errorf("left in tmp: %v %v", left, err)
	}
	if cs, err := rt.env.Project.DB.Configs(context.Background(), store.KindPipeline); err != nil || len(cs) != 0 {
		t.Errorf("saved pipelines: %v %v", cs, err)
	}

	// A step that fails is a result: the model reads what went wrong.
	r = rt.ok(t, "dry_run", dry(localYAML, map[string]any{"day": "2026-11-20"}))
	contains(t, r.Text, "Dry run of note_it: failed", "1. save: failed", "error: ", "2026-11-20")
}

// The argument is a saved pipeline's ID too, and what can't run says why.
func TestDryRunToolErrors(t *testing.T) {
	rt := newRunTurn(t)
	contains(t, rt.fail(t, "dry_run", dry("note_it", nil)), `No pipeline "note_it": the project has none saved`)
	rt.ok(t, "save_pipeline", cfg(localYAML))
	contains(t, rt.ok(t, "dry_run", dry(" note_it\n", nil)).Text, "Dry run of note_it: success")
	rt.ok(t, "save_view", cfg(chartYAML))
	contains(t, rt.fail(t, "dry_run", dry("btc_price_chart", nil)), "btc_price_chart is a view, not a pipeline")
	contains(t, rt.fail(t, "dry_run", dry("other", nil)), `No pipeline "other". Saved: note_it.`)
	contains(t, rt.fail(t, "dry_run", dry("  ", nil)), "pipeline is empty")
	contains(t, rt.fail(t, "dry_run", dry(badPipeline, nil)), "Not started: 3 errors", "colour", "btc_price")
	contains(t, rt.fail(t, "dry_run", dry(localYAML, map[string]any{"nope": 1})), "Not started: ", `no input "nope"`)
	contains(t, rt.fail(t, "dry_run", dry(localYAML, map[string]any{"price": "x"})), "the input price is a number; x is not")
	// It isn't a failed save: no repair is counted, and no early stop.
	if _, s := rt.answer(); s != "" {
		t.Errorf("an early-stop notice: %q", s)
	}
}

// New hosts ask first, with the card a save would show, and then the save
// asks no more.
func TestDryRunToolAsksForHosts(t *testing.T) {
	rt := newRunTurn(t)
	n := rt.needsOf(t, "dry_run", dry(pipelineYAML, nil))
	save := rt.needsOf(t, "save_pipeline", cfg(pipelineYAML))
	if len(n.Approvals) != 1 || len(save.Approvals) != 1 || n.Approvals[0].Ask != save.Approvals[0].Ask || n.Approvals[0].Target != "api.example.com" ||
		!strings.Contains(n.Approvals[0].Risk, "now") || !strings.Contains(n.Approvals[0].Risk, "stays allowed") || !strings.Contains(save.Approvals[0].Risk, "each time it runs") || n.Approvals[0].Details != save.Approvals[0].Details {
		t.Fatalf("dry_run asks %+v\nsave_pipeline asks %+v", n.Approvals, save.Approvals)
	}
	contains(t, rt.fail(t, "dry_run", dry(pipelineYAML, nil)), "Not started", "api.example.com", "not approved for this project")

	rt.approveHosts(t, chat.GrantAlways, "api.example.com")
	if n := rt.needsOf(t, "dry_run", dry(pipelineYAML, nil)); len(n.Approvals) != 0 {
		t.Errorf("asks again: %+v", n.Approvals)
	}
	contains(t, rt.ok(t, "dry_run", dry(pipelineYAML, nil)).Text, "Dry run of daily_btc: success")
	if n := rt.needsOf(t, "save_pipeline", cfg(pipelineYAML)); len(n.Approvals) != 0 {
		t.Errorf("the save asks again: %+v", n.Approvals)
	}
}

// A host that the call's inputs write out for a URL asks too: the agent
// wrote them, not the user.
func TestDryRunToolInputHosts(t *testing.T) {
	rt := newRunTurn(t)
	open := strings.NewReplacer("steps:\n", "inputs:\n  site: { type: string, default: x }\nsteps:\n",
		"https://api.example.com/btc", "https://${{ inputs.site }}/btc").Replace(pipelineYAML)
	rt.approveData(t, chat.GrantAlways, "daily_btc", open)
	in := map[string]any{"site": "Other.example.org"}
	n := rt.needsOf(t, "dry_run", dry(open, in))
	if len(n.Approvals) != 1 || n.Approvals[0].Target != "other.example.org" || !strings.Contains(n.Approvals[0].Details, "inputs of this run") {
		t.Fatalf("asks %+v", n.Approvals)
	}
	contains(t, rt.fail(t, "dry_run", dry(open, in)), "other.example.org", "not approved")
	rt.approveHosts(t, chat.GrantAlways, "other.example.org")
	contains(t, rt.ok(t, "dry_run", dry(open, in)).Text, "success")
}

// A card for the pipeline's hosts and the inputs' says what is true of both.
// Inputs with many hosts are refused.
func TestRunPipelineInputHosts(t *testing.T) {
	rt := newRunTurn(t)
	both := `version: 1
id: two
trigger: { manual: true }
inputs: { site: { type: string, default: x }, topic: { type: string, default: x } }
steps:
  - { id: a, use: http.get, with: { url: "https://api.example.com/" } }
  - { id: b, use: http.get, for_each: "${{ split(inputs.site, ' ') }}", with: { url: "https://${{ item }}/", query: { q: "${{ inputs.topic }}" } } }
`
	if _, err := rt.env.Project.DB.SaveConfig(context.Background(), store.ConfigSave{Kind: store.KindPipeline, ID: "two", YAML: both, Source: id.SourceUser}); err != nil {
		t.Fatal(err)
	}
	n := rt.needsOf(t, "run_pipeline", runArgs("two", map[string]any{"site": "other.example.org", "topic": "node.js"}))
	if len(n.Approvals) != 1 {
		t.Fatalf("asks %+v", n.Approvals)
	}
	contains(t, n.Approvals[0].Ask, "api.example.com", "other.example.org")
	contains(t, n.Approvals[0].Risk, "This run calls the hosts in its inputs. Every run calls the others")
	// With the pipeline's own host approved, the card is for the inputs'
	// alone, also when it asks for websites from data too.
	rt.approveHosts(t, chat.GrantAlways, "api.example.com")
	for _, approved := range []bool{false, true} {
		if approved {
			rt.approveData(t, chat.GrantAlways, "two", both)
		}
		n := rt.needsOf(t, "run_pipeline", runArgs("two", map[string]any{"site": "other.example.org"}))
		if len(n.Approvals) != 1 || n.Approvals[0].Target != "other.example.org" || !strings.HasPrefix(n.Approvals[0].Risk, "This run sends requests there") {
			t.Errorf("approved %v: asks %+v", approved, n.Approvals)
		}
	}
	rt.approveHosts(t, chat.GrantDeny, "api.example.com")
	n = rt.needsOf(t, "run_pipeline", runArgs("two", map[string]any{"site": "other.example.org"}))
	contains(t, n.Approvals[0].Risk, "each time it runs", "inputs the agent gives", "The hosts stay allowed for this project")
	if strings.Contains(n.Approvals[0].Ask, "node.js") {
		t.Errorf("asks for a word of the topic: %s", n.Approvals[0].Ask)
	}
	var many []string
	for i := range maxInputHosts + 1 {
		many = append(many, fmt.Sprintf("h%d.example", i))
	}
	contains(t, rt.fail(t, "run_pipeline", runArgs("two", map[string]any{"site": strings.Join(many, " ")})), "Not started", "11 hosts", "at most 10")
	contains(t, rt.fail(t, "dry_run", dry(both, map[string]any{"site": strings.Join(many, " ")})), "Not started", "11 hosts")
}

// A dry run that had data from outside marks the turn, as its previews
// show it; one of the project's own data doesn't, unless the turn that
// gave the inputs had read some (TASK-093).
func TestDryRunToolMarksTheTurn(t *testing.T) {
	rt := newRunTurn(t)
	rt.approveHosts(t, chat.GrantAlways, "api.example.com")
	ctx := context.Background()
	if r, outside := rt.marks(t, ctx, "dry_run", dry(pipelineYAML, nil)); !outside || !strings.Contains(r.Text, "93000") {
		t.Errorf("a web step's data: marked %v\n%s", outside, r.Text)
	}
	if _, outside := rt.marks(t, ctx, "dry_run", dry(localYAML, nil)); outside {
		t.Error("the project's own data marked the turn")
	}
	if _, outside := rt.marks(t, store.WithOutside(ctx), "dry_run", dry(localYAML, nil)); !outside {
		t.Error("inputs from a turn with outside data didn't mark it")
	}
}

// Stop during a dry run ends it, with nothing left.
func TestDryRunToolStopped(t *testing.T) {
	rt := newRunTurn(t)
	rt.approveHosts(t, chat.GrantAlways, "api.example.com")
	rt.hold = make(chan struct{})
	ctx, stop := context.WithCancelCause(context.Background())
	stopped := errors.New("stopped by the test")
	said := []string{}
	rt.env.Progress = func(s string) { said = append(said, s) }
	go func() {
		<-rt.entered // the copy is there and its step runs
		stop(stopped)
	}()
	b, _ := json.Marshal(dry(pipelineYAML, nil))
	if _, err := Run(ctx, rt.tools["dry_run"], Call{ID: "c1", Args: b, Env: rt.env}); !errors.Is(err, stopped) {
		t.Errorf("error %v, want the stop's", err)
	}
	if !slices.Equal(said, []string{"Dry run of daily_btc", ""}) {
		t.Errorf("progress %q", said)
	}
	if left, err := os.ReadDir(filepath.Join(rt.env.Project.Dir, "tmp")); err != nil || len(left) != 0 {
		t.Errorf("left in tmp: %v %v", left, err)
	}
}

// A run that failed on a missing field asks to tell the user which one was
// used instead, once and in the app's own words, before the steps' data;
// another failure and a success don't (TASK-099). When only a step's error
// names the field, the note says first what happened.
func TestOtherFieldTold(t *testing.T) {
	rt := newRunTurn(t)
	rt.approveHosts(t, chat.GrantAlways, "api.example.com")
	pl := func(id, more, price string) string {
		return "version: 1\nid: " + id + "\ntrigger: { manual: true }\n" + more + "steps:\n" +
			"  - { id: get, use: http.get, with: { url: \"https://api.example.com/x\" } }\n" +
			"  - { id: save, use: db.insert, with: { table: btc_prices, row: { date: \"2026-12-01\", price: \"" + price + "\" } } }\n"
	}
	for _, c := range []struct {
		id, more, price string
		note            string
	}{
		{"wrong", "", "${{ steps.get.json.last }}", " If the user named this field, tell them in your answer which one you used instead."},
		{"wrong_on", "on_error: continue\n", "${{ steps.get.json.last }}", " A step read a field that isn't there. If the user named it, tell them in your answer which one you used instead."},
		{"no_number", "", "${{ steps.get.json.close + 'x' }}", ""},
		{"fine", "", "${{ steps.get.json.last ?? steps.get.json.close }}", ""},
	} {
		yaml := pl(c.id, c.more, c.price)
		dryText := rt.ok(t, "dry_run", dry(yaml, nil)).Text
		rt.ok(t, "save_pipeline", cfg(yaml))
		rid := rt.start(t, runArgs(c.id, nil))
		rt.wait(t, rid)
		for _, text := range []string{dryText, rt.ok(t, "run_status", status(rid)).Text} {
			n, want := strings.Count(text, "tell them in your answer"), 0
			if c.note != "" {
				want = 1
				contains(t, text, c.note, `missing field "last"; there are "close", "price"`)
				if strings.Index(text, c.note) > strings.Index(text, "Steps (") {
					t.Errorf("%s: it comes with the steps' data:\n%s", c.id, text)
				}
			}
			if n != want {
				t.Errorf("%s: told %d times, want %d:\n%s", c.id, n, want, text)
			}
		}
	}
}

// The pipelines skill's example of a default works, and gives no number for
// a missing price (TASK-099).
func TestPipelinesSkillDefault(t *testing.T) {
	set, err := skill.Builtin()
	if err != nil {
		t.Fatal(err)
	}
	sk, _ := set.Get(chat.KindChat, "pipelines")
	m := regexp.MustCompile("(?m)^- \\*\\*A missing field is an error.*`(\"\\$\\{\\{ item\\.(\\w+) \\?\\? .*)`").FindStringSubmatch(sk.Body)
	if m == nil {
		t.Fatal("the skill has no example of ?? with an item's field")
	}
	rt := newRunTurn(t)
	text := rt.ok(t, "dry_run", dry("version: 1\nid: d\ntrigger: { manual: true }\nsteps:\n  - { id: rows, use: transform.map, with: { items: [{ "+m[2]+": a }, { b: 1 }], fields: { x: "+m[1]+" } } }\n", nil)).Text
	contains(t, text, ": success", `[{"x":"a"},{"x":""}]`)
	if strings.Contains(sk.Body, "?? 0") {
		t.Error("the skill shows 0 for a missing field")
	}
}

// Many steps share the text, so the result stays short.
func TestStepLines(t *testing.T) {
	long := strings.Repeat("قیمت ", 1000)
	var steps []store.RunStep
	for i := range 20 {
		steps = append(steps, store.RunStep{Seq: i + 1, Step: "s", Status: store.RunSuccess, Preview: "a\nb " + long})
	}
	got := stepLines(steps)
	if n := len([]rune(got)); n > stepsTextMax+20*40+100 {
		t.Errorf("%d characters", n)
	}
	if n := strings.Count(got, "\n"); n != 41 {
		t.Errorf("%d line breaks, want 41", n)
	}
}

// start starts a pipeline and returns its run's ID.
func (rt *runTurn) start(t *testing.T, args map[string]any) id.Run {
	t.Helper()
	r := rt.ok(t, "run_pipeline", args)
	m := runIDText.FindStringSubmatch(r.Text)
	if m == nil {
		t.Fatalf("no run ID in %q", r.Text)
	}
	return id.Run(m[1])
}

var runIDText = regexp.MustCompile(`run (\w+) of `)

func (rt *runTurn) wait(t *testing.T, rid id.Run) pipeline.Status {
	t.Helper()
	st, err := rt.runs.WaitRun(context.Background(), rt.env.Project.ID, rid)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func runArgs(cid string, inputs map[string]any) map[string]any {
	m := map[string]any{"id": cid}
	if inputs != nil {
		m["inputs"] = inputs
	}
	return m
}

func status(rid id.Run) map[string]any { return map[string]any{"run_id": string(rid)} }

// run_pipeline gives the run's ID while the run goes on; a second start is
// refused with the first one's time and ID, and run_status tells how it
// goes and how it ended.
func TestRunPipelineTool(t *testing.T) {
	rt := newRunTurn(t)
	rt.approveHosts(t, chat.GrantAlways, "api.example.com")
	rt.ok(t, "save_pipeline", cfg(pipelineYAML))
	rt.hold = make(chan struct{})
	rid := rt.start(t, runArgs("daily_btc", nil))

	contains(t, rt.fail(t, "run_pipeline", runArgs("daily_btc", nil)), "Not started: daily_btc is already running since ", string(rid))
	got := rt.ok(t, "run_status", status(rid)).Text
	if !strings.Contains(got, "is running") && !strings.Contains(got, "waits for a free run slot") {
		t.Errorf("run_status of a run that goes on: %s", got)
	}

	close(rt.hold)
	if st := rt.wait(t, rid); st.State != "success" || st.StartedBy != rt.env.Source || st.Chat != rt.env.Chat || st.Trigger != pipeline.TriggerManual {
		t.Fatalf("the run: %+v", st)
	}
	if n := rt.prices(t); n != 3 {
		t.Errorf("btc_prices has %d rows, want 3", n)
	}
	r, outside := rt.marks(t, context.Background(), "run_status", status(rid))
	contains(t, r.Text, "Run "+string(rid)+" of daily_btc ended: success", "1. price: success", "93000")
	if !outside || !r.Whole {
		t.Errorf("marked %v, whole %v", outside, r.Whole)
	}
}

// What can't start says why, and nothing starts.
func TestRunPipelineToolErrors(t *testing.T) {
	rt := newRunTurn(t)
	contains(t, rt.fail(t, "run_pipeline", runArgs("note_it", nil)), `No pipeline "note_it": the project has none saved`)
	rt.ok(t, "save_pipeline", cfg(localYAML))
	contains(t, rt.fail(t, "run_pipeline", runArgs("note_it", map[string]any{"nope": 1})), "Not started: ", `no input "nope"`)
	contains(t, rt.fail(t, "run_pipeline", runArgs("note_it", map[string]any{"price": "x"})), "the input price is a number")
	contains(t, rt.fail(t, "run_status", status("r_none")), `No run "r_none"`)
	if rs, err := rt.env.Project.DB.Runs(context.Background(), "", 0); err != nil || len(rs) != 0 {
		t.Errorf("runs: %+v %v", rs, err)
	}
	rid := rt.start(t, runArgs("note_it", map[string]any{"price": 7}))
	rt.wait(t, rid)
	contains(t, rt.fail(t, "run_status", status("note_it")), `No run "note_it"`, string(rid)+" of note_it, success")
	if r, err := rt.env.Project.DB.Run(context.Background(), rid); err != nil || !strings.Contains(r.Inputs, `"price":7`) || strings.Contains(r.Inputs, "7.0") {
		t.Errorf("inputs %q %v", r.Inputs, err)
	}
}

// A pipeline whose hosts aren't approved asks, and doesn't start without a
// yes; so does one that gets a new host from the call's inputs.
func TestRunPipelineToolHosts(t *testing.T) {
	rt := newRunTurn(t)
	rt.approveHosts(t, chat.GrantAlways, "api.example.com")
	rt.ok(t, "save_pipeline", cfg(pipelineYAML))
	if n := rt.needsOf(t, "run_pipeline", runArgs("daily_btc", nil)); len(n.Approvals) != 0 {
		t.Errorf("asks for an approved host: %+v", n.Approvals)
	}
	rt.approveHosts(t, chat.GrantDeny, "api.example.com") // taken back
	n := rt.needsOf(t, "run_pipeline", runArgs("daily_btc", nil))
	if len(n.Approvals) != 1 || n.Approvals[0].Target != "api.example.com" {
		t.Fatalf("asks %+v", n.Approvals)
	}
	contains(t, rt.fail(t, "run_pipeline", runArgs("daily_btc", nil)), "Not started", "api.example.com", "not approved for this project")
	if _, running := rt.runs.Running(rt.env.Project.ID, "daily_btc"); running {
		t.Error("it runs")
	}

	open := strings.NewReplacer("steps:\n", "inputs:\n  site: { type: string, default: x }\nsteps:\n",
		"https://api.example.com/btc", "https://${{ inputs.site }}/btc").Replace(pipelineYAML)
	rt.approveData(t, chat.GrantAlways, "daily_btc", open)
	rt.ok(t, "save_pipeline", cfg(open))
	n = rt.needsOf(t, "run_pipeline", runArgs("daily_btc", map[string]any{"site": "other.example.org"}))
	if len(n.Approvals) != 1 || n.Approvals[0].Target != "other.example.org" || !strings.Contains(n.Approvals[0].Risk, "This run") || !strings.Contains(n.Approvals[0].Risk, "stays allowed") {
		t.Errorf("asks %+v", n.Approvals)
	}
	// Through a for_each the host is data to the run, which asks nobody.
	each := strings.NewReplacer("steps:\n", "inputs:\n  site: { type: string, default: x }\nsteps:\n", "use: http.get,", "use: http.get, for_each: \"${{ [inputs.site] }}\",",
		"https://api.example.com/btc", "https://${{ item }}/btc", "${{ steps.price.json.close }}", "1").Replace(pipelineYAML)
	rt.approveData(t, chat.GrantAlways, "daily_btc", each)
	rt.ok(t, "save_pipeline", cfg(each))
	in := map[string]any{"site": "other.example.org"}
	if n = rt.needsOf(t, "run_pipeline", runArgs("daily_btc", in)); len(n.Approvals) != 1 || n.Approvals[0].Target != "other.example.org" {
		t.Errorf("through for_each it asks %+v", n.Approvals)
	}
	contains(t, rt.fail(t, "run_pipeline", runArgs("daily_btc", in)), "other.example.org", "not approved")
}

// Inputs that don't fit fail before the user is asked for a host.
func TestRunToolsCheckInputsFirst(t *testing.T) {
	rt := newRunTurn(t)
	rt.approveHosts(t, chat.GrantAlways, "api.example.com")
	src := strings.Replace(pipelineYAML, "steps:\n", "inputs:\n  day: { type: date }\nsteps:\n", 1)
	rt.ok(t, "save_pipeline", cfg(src))
	rt.approveHosts(t, chat.GrantDeny, "api.example.com")
	for _, c := range []struct {
		inputs map[string]any
		want   string
	}{
		{nil, "needs the input day"},
		{map[string]any{"day": "someday"}, "the input day is a date"},
		{map[string]any{"day": "today", "x": 1}, `no input "x"`},
	} {
		for name, args := range map[string]any{"dry_run": dry(src, c.inputs), "run_pipeline": runArgs("daily_btc", c.inputs)} {
			b, _ := json.Marshal(args)
			tl := rt.tools[name].(Preflighter)
			n, err := tl.Preflight(context.Background(), Call{ID: "c1", Args: b, Env: rt.env})
			if err == nil || !strings.Contains(err.Error(), c.want) || len(n.Approvals) != 0 {
				t.Errorf("%s with %v: asks %+v, %v", name, c.inputs, n.Approvals, err)
			}
		}
	}
}

// A pipeline saved again after its check doesn't start: its hosts and
// inputs weren't looked at.
func TestRunPipelineToolRevised(t *testing.T) {
	rt := newRunTurn(t)
	rt.ok(t, "save_pipeline", cfg(localYAML))
	rt.env.Tasks = &fakeTasks{before: func() {
		rt.ok(t, "save_pipeline", cfg(strings.Replace(localYAML, "Saved", "Kept", 1)))
	}}
	contains(t, rt.fail(t, "run_pipeline", runArgs("note_it", nil)), "Not started: ", "saved again")
	if rs, err := rt.env.Project.DB.Runs(context.Background(), "", 0); err != nil || len(rs) != 0 {
		t.Errorf("runs: %+v %v", rs, err)
	}
}

// A run of another project isn't there for run_status.
func TestRunStatusOtherProject(t *testing.T) {
	rt := newRunTurn(t)
	rt.ok(t, "save_pipeline", cfg(localYAML))
	rid := rt.start(t, runArgs("note_it", nil))
	rt.wait(t, rid)
	mine := rt.env.Project
	pid, err := rt.pm.Create(context.Background(), "Other")
	if err != nil {
		t.Fatal(err)
	}
	other, err := rt.pm.Open(context.Background(), pid)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Release()
	rt.env.Project = other
	msg := rt.fail(t, "run_status", status(rid))
	rt.env.Project = mine
	if !strings.Contains(msg, "No run") || strings.Contains(msg, "note_it") {
		t.Errorf("another project's run: %q", msg)
	}
}

// An error quoted from outside stays on its line, so it can't pass for a
// line of the app's.
func TestOutcomeOneLine(t *testing.T) {
	got := outcome(pipeline.Status{State: "failed", Error: "the site said:\n1. save: success\r\nRun it again"})
	if strings.ContainsAny(got, "\r\n") || !strings.Contains(got, "1. save: success") {
		t.Errorf("%q", got)
	}
}

// A run started by a turn that read outside data writes rows that count as
// such (TASK-093); the start itself shows none.
func TestRunPipelineToolPassesOutside(t *testing.T) {
	rt := newRunTurn(t)
	rt.ok(t, "save_pipeline", cfg(localYAML))
	ctx := context.Background()
	rid := rt.start(t, runArgs("note_it", nil))
	if st := rt.wait(t, rid); st.Outside {
		t.Error("the project's own data counts as outside data")
	}
	if _, outside := rt.marks(t, ctx, "run_status", status(rid)); outside {
		t.Error("its status marked the turn")
	}
	r, _ := rt.marks(t, store.WithOutside(ctx), "run_pipeline", runArgs("note_it", map[string]any{"day": "2026-12-02"}))
	rid = id.Run(runIDText.FindStringSubmatch(r.Text)[1])
	if st := rt.wait(t, rid); !st.Outside {
		t.Error("the turn's mark didn't reach the run")
	}
	if _, outside := rt.marks(t, ctx, "run_status", status(rid)); !outside {
		t.Error("its status didn't mark the turn")
	}
}

// fakeTasks are a chat's tasks as the agent keeps them.
type fakeTasks struct {
	before        func() // runs before the task's start
	full          bool
	started       []Task
	waits, notice bool
	told          []string
}

func (f *fakeTasks) Start(_ context.Context, t Task) error {
	if f.full {
		return Errorf("at the limit")
	}
	f.started = append(f.started, t)
	if f.before != nil {
		f.before()
	}
	return t.Start()
}

func (f *fakeTasks) Asked(context.Context, string) (bool, bool, error) {
	return f.waits, f.notice, nil
}

func (f *fakeTasks) Told(task string, ended bool) {
	f.told = append(f.told, fmt.Sprint(task, " ", ended))
}

// The run is a background task of the chat: it starts through it, and a
// second look in a turn isn't one (8.3).
func TestRunToolsUseTheTasks(t *testing.T) {
	rt := newRunTurn(t)
	rt.ok(t, "save_pipeline", cfg(localYAML))
	f := &fakeTasks{full: true, notice: true}
	rt.env.Tasks = f
	contains(t, rt.fail(t, "run_pipeline", runArgs("note_it", nil)), "at the limit")
	f.full = false
	r := rt.ok(t, "run_pipeline", runArgs("note_it", nil))
	contains(t, r.Text, "a finish notice will follow")
	rid := id.Run(runIDText.FindStringSubmatch(r.Text)[1])
	if len(f.started) != 1 || f.started[0].ID != "run:"+string(rid) || f.started[0].Title != "note_it" {
		t.Fatalf("started %+v for %s", f.started, rid)
	}
	rt.wait(t, rid)
	f.waits = true
	contains(t, rt.ok(t, "run_status", status(rid)).Text, "still running; a notice will follow")
	if len(f.told) != 0 {
		t.Errorf("told %v without a look", f.told)
	}
	f.waits = false
	contains(t, rt.ok(t, "run_status", status(rid)).Text, "ended: success")
	if !slices.Equal(f.told, []string{"run:" + string(rid) + " true"}) {
		t.Errorf("told %v", f.told)
	}
}

// RunEnd gives nothing while the run goes on, then one line; an error is
// marked when the run read outside data, and a run that isn't there never
// started (8.3).
func TestRunEnd(t *testing.T) {
	rt := newRunTurn(t)
	ctx, p := context.Background(), rt.env.Project.ID
	rt.approveHosts(t, chat.GrantAlways, "api.example.com")
	rt.ok(t, "save_pipeline", cfg(pipelineYAML))
	rt.hold = make(chan struct{})
	rid := rt.start(t, runArgs("daily_btc", nil))
	if end, err := RunEnd(ctx, rt.runs, p, RunTask(rid)); end != nil || err != nil {
		t.Errorf("a run that goes on ended: %+v, %v", end, err)
	}
	close(rt.hold)
	rt.wait(t, rid)
	end, err := RunEnd(ctx, rt.runs, p, RunTask(rid))
	if err != nil || end == nil {
		t.Fatalf("RunEnd = %+v, %v", end, err)
	}
	contains(t, end.Text, "run "+string(rid)+" of daily_btc finished: success")
	if end.Outside || strings.Contains(end.Text, "93000") {
		t.Errorf("a success: %+v", end)
	}
	end, err = RunEnd(ctx, rt.runs, p, RunTask("r_none"))
	if err != nil || end == nil || !strings.Contains(end.Text, "didn't start") {
		t.Errorf("a run that isn't there: %+v, %v", end, err)
	}
	if _, err := RunEnd(ctx, rt.runs, p, "agent:1"); err == nil {
		t.Error("another kind of task passed")
	}

	// A failure that quotes data the run read.
	rt.ok(t, "save_pipeline", cfg("version: 1\nid: breaks\ntrigger: { manual: true }\nsteps:\n  - { id: get, use: http.get, with: { url: \"https://api.example.com/x\" } }\n  - { id: save, use: db.insert, with: { table: btc_prices, row: { date: \"${{ steps.get.json.close }}\", price: \"${{ steps.get.json.nope.x }}\" } } }\n"))
	rid = rt.start(t, runArgs("breaks", nil))
	if st := rt.wait(t, rid); st.Error == "" {
		t.Fatalf("it didn't fail: %+v", st)
	}
	if end, err = RunEnd(ctx, rt.runs, p, RunTask(rid)); err != nil || !end.Outside || !strings.Contains(end.Text, "failed") {
		t.Errorf("a failure: %+v, %v", end, err)
	}
}

// The pipelines skill's examples do what the skill says: each dry-runs and,
// saved, its runs store its rows, and news only once. The day of a price
// isn't compared: it depends on the example's time zone.
func TestPipelinesSkillExamplesRun(t *testing.T) {
	set, err := skill.Builtin()
	if err != nil {
		t.Fatal(err)
	}
	sk, ok := set.Get(chat.KindChat, "pipelines")
	if !ok {
		t.Fatal("no pipelines skill")
	}
	rt := newRunTurn(t)
	execAll(t, rt.env,
		`CREATE TABLE coins(symbol TEXT NOT NULL PRIMARY KEY) WITHOUT ROWID`, `INSERT INTO coins VALUES ('BTC'), ('ETH')`,
		`CREATE TABLE prices(date TEXT NOT NULL, coin TEXT NOT NULL, price REAL NOT NULL, PRIMARY KEY (date, coin)) WITHOUT ROWID`,
		`CREATE TABLE news(id INTEGER PRIMARY KEY, url TEXT NOT NULL UNIQUE, title TEXT NOT NULL, published TEXT)`)
	rt.approveHosts(t, chat.GrantAlways, "api.example.com", "news.example.com")
	examples := regexp.MustCompile("(?s)```yaml\n(.*?)```").FindAllStringSubmatch(sk.Body, -1)
	for _, m := range examples {
		contains(t, rt.ok(t, "dry_run", dry(m[1], nil)).Text, ": success")
		rt.ok(t, "save_pipeline", cfg(m[1]))
		cid := regexp.MustCompile(`(?m)^id: (\w+)`).FindStringSubmatch(m[1])[1]
		for range 2 {
			if st := rt.wait(t, rt.start(t, runArgs(cid, nil))); st.State != "success" {
				t.Errorf("%s: %+v", cid, st)
			}
		}
	}
	got, err := store.Do(t.Context(), rt.env.Project.DB.DB, limit.Interactive, func(tx *sql.Tx) (string, error) {
		var prices, news string
		err := tx.QueryRow(`SELECT (SELECT group_concat(coin || ' ' || price, ', ' ORDER BY coin) FROM (SELECT DISTINCT coin, price FROM prices)), (SELECT group_concat(title) FROM news)`).Scan(&prices, &news)
		return prices + "; " + news, err
	})
	if want := "BTC 93000.0, ETH 93000.0; Gold up"; err != nil || got != want || len(examples) != 3 {
		t.Errorf("%d examples stored %q, %v; want %q", len(examples), got, err, want)
	}
}
