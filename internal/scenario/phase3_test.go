package scenario

import (
	"context"
	"errors"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/agent"
	"github.com/amir-saatchi/jenab/internal/provider"
	"github.com/amir-saatchi/jenab/internal/provider/fake"
	"github.com/amir-saatchi/jenab/internal/viewrun"
	"github.com/amir-saatchi/jenab/internal/viewwrite"
)

// countingTransport counts the HTTP requests made through it, and makes
// none.
type countingTransport struct{ n atomic.Int64 }

func (c *countingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	c.n.Add(1)
	return nil, http.ErrNotSupported
}

// TestPhase3Acceptance runs P3-13's scenario on its scripted model: the
// Bitcoin page built in one turn through the real config tools (one save
// the validator refuses, then fixed), opened from the Pages tab with a
// filter, a keyword added with its form and one deleted with its row
// action, a restart after which the page opens from the chat's layout
// with its filter and no provider request, Undo turn and Redo turn on the
// turn that built it, and a migration through the schema agent that
// renames a column three views read. The set's checks read the steps and
// the database; this test also reads what the model was sent.
//
// What it shows of the network, and no more (P3-13 review): no request
// through http.DefaultTransport and no name lookup through
// net.DefaultResolver, which both stay at none. The run has no other way
// out that the test could close: its provider is the in-process fake, and
// the runner builds no web client (fetch_page is left out). A client with
// its own transport dialing an IP address wouldn't be seen; the built-app
// run's watch on the app's TCP connections is the evidence for the app.
func TestPhase3Acceptance(t *testing.T) {
	ct := &countingTransport{}
	old := http.DefaultTransport
	http.DefaultTransport = ct
	t.Cleanup(func() { http.DefaultTransport = old })
	var lookups atomic.Int64
	oldResolver := net.DefaultResolver
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(context.Context, string, string) (net.Conn, error) {
		lookups.Add(1)
		return nil, errors.New("no network in this test")
	}}
	t.Cleanup(func() { net.DefaultResolver = oldResolver })
	// The hook sees a lookup on this system; then the count starts.
	if _, err := net.DefaultResolver.LookupHost(context.Background(), "probe.example.test"); err == nil || lookups.Load() == 0 {
		t.Fatalf("the resolver hook missed a lookup: %v", err)
	}
	lookups.Store(0)

	dir := filepath.Join("..", "..", "scenarios", "phase3-acceptance")
	s, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	sc, err := ReadScript(filepath.Join(dir, "_offline.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	const id = "P3_bitcoin_page"
	fp := fake.New(sc.replies(id)...)
	rep, err := RunSet(context.Background(), s, Options{
		Models: ScriptedModels(sc), Backends: map[provider.Kind]provider.Factory{scriptedKind: fp.Factory()},
		Scale: 0.01, Timeout: 2 * time.Minute, Temp: t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	r := rep.Runs[0]
	if r.Error != "" {
		t.Fatalf("error: %s", r.Error)
	}
	for _, a := range r.Asserts {
		if a.Status != Pass && a.Test != "info" {
			t.Errorf("%s (%s): %s, %s", a.Type, a.Test, a.Status, a.Why)
		}
	}
	if r.Turns != 2 {
		t.Errorf("%d turns, want 2", r.Turns)
	}
	// Every scripted reply was used: 6 of turn 1, 1 of turn 2's main
	// agent before the schema agent's 2, and its answer. No request came
	// from the steps on the page.
	if n := len(fp.Calls()); n != 10 {
		t.Errorf("%d requests to the model, want 10", n)
	}
	if n := ct.n.Load(); n != 0 {
		t.Errorf("%d HTTP requests through the default transport, want none", n)
	}
	if n := lookups.Load(); n != 0 {
		t.Errorf("%d name lookups through the default resolver, want none", n)
	}
	for _, want := range []string{
		"Undo turn 1: done, 6 views, 1 page",
		"Redo turn 1: done, 6 views, 1 page",
		"### Message 5: page",
		// The refused save, fixed in the same turn.
		"Not saved",
	} {
		if !strings.Contains(r.Transcript, want) {
			t.Errorf("the transcript lacks %q:\n%s", want, r.Transcript)
		}
	}

	// Turn 2's request tells the agent what the user did: the page opened
	// from the Pages tab, and the turn undone and redone.
	calls := fp.Calls()
	var turn2 string
	for _, c := range calls {
		if strings.Contains(textOfAll(c.Messages), "rename the column price") {
			turn2 = requestText(c)
			break
		}
	}
	if turn2 == "" {
		t.Fatal("no request asks for the rename")
	}
	for _, want := range []string{"user opened page bitcoin: from_date = ", "was undone", "was redone"} {
		if !strings.Contains(turn2, want) {
			t.Errorf("turn 2's request lacks %q:\n%s", want, turn2)
		}
	}
}

// Steps on a page that isn't there are recorded, not run errors: no page
// to open, no form or row to write.
func TestStepsWithoutAPage(t *testing.T) {
	dir := writeSet(t, map[string]string{
		"_set.yaml": "title: P\n",
		"a.yaml": "id: a\ncontext: main\nmessages:\n  - text: hi\n  - page: {}\n  - form: {table: t, values: {x: '1'}}\n" +
			"  - row_action: {row: {x: '1'}}\n  - page: {filters: {from_date: today-3d}}\n    restart: true\n" +
			"asserts:\n" +
			"  - {type: step_shows, test: a, step: 2, match: '^Pages tab: none\\nNo page to open\\.\\nprovider requests: 0\\n$'}\n" +
			"  - {type: step_shows, test: a, step: 3, match: '^No page is open\\.\\n$'}\n" +
			"  - {type: step_shows, test: a, step: 4, match: '^No page is open\\.\\n$'}\n" +
			"  - {type: step_shows, test: a, step: 5, match: '^After a restart\\.\\nPages tab: none\\n'}\n",
	})
	s, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	sc := &Script{Name: "s", Scenarios: map[string][]ScriptReply{"a": {{Text: "hello"}}}}
	rep, err := RunSet(context.Background(), s, Options{Models: ScriptedModels(sc), Script: sc, Scale: 0.01, Timeout: time.Minute, Temp: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	r := rep.Runs[0]
	if r.Error != "" || r.Turns != 1 {
		t.Fatalf("error %q, %d turns", r.Error, r.Turns)
	}
	for _, a := range r.Asserts {
		if a.Status != Pass {
			t.Errorf("%s (%s): %s, %s", a.Type, a.Test, a.Status, a.Why)
		}
	}
}

func TestStepLoadErrors(t *testing.T) {
	head := "id: a\ncontext: main\nmessages:\n  - text: hi\n"
	for name, body := range map[string]string{
		"first message a page":    "id: a\ncontext: main\nmessages: [{page: {}}]\n",
		"page with text":          head + "  - {text: ho, page: {}}\n",
		"page at a time":          head + "  - {page: {}, at: 1s}\n",
		"page in a new chat":      head + "  - {page: {}, new_chat: true}\n",
		"page and form":           head + "  - {page: {}, form: {table: t, values: {x: '1'}}}\n",
		"undo and redo":           head + "  - {undo: 1, redo: 1}\n",
		"redo of a later turn":    head + "  - {redo: 2}\n",
		"redo with restart":       head + "  - {redo: 1, restart: true}\n",
		"restart before a form":   head + "  - {form: {table: t, values: {x: '1'}}, restart: true}\n",
		"form without table":      head + "  - {form: {values: {x: '1'}}}\n",
		"form without values":     head + "  - {form: {table: t}}\n",
		"row without row":         head + "  - {row_action: {action: Delete}}\n",
		"row bad action":          head + "  - {row_action: {action: '(', row: {x: '1'}}}\n",
		"page bad id":             head + "  - {page: {id: '('}}\n",
		"page bad relative date":  head + "  - {page: {filters: {from_date: today-x}}}\n",
		"step_shows on a text":    head + "  - {page: {}}\nasserts: [{type: step_shows, test: x, step: 1, match: .}]\n",
		"step_shows past the end": head + "  - {page: {}}\nasserts: [{type: step_shows, test: x, step: 3, match: .}]\n",
		"step_shows without step": head + "  - {page: {}}\nasserts: [{type: step_shows, test: x, match: .}]\n",
		"step on another check":   head + "asserts: [{type: answer_delivered, test: x, step: 1}]\n",
	} {
		t.Run(name, func(t *testing.T) {
			dir := writeSet(t, map[string]string{"_set.yaml": "title: P\n", "a.yaml": body})
			if _, err := Load(dir); err == nil {
				t.Error("loaded")
			}
		})
	}
}

func TestFilterValueAndRelativeDay(t *testing.T) {
	now := time.Date(2026, 12, 2, 15, 0, 0, 0, time.Local)
	for in, want := range map[string]any{"today": "2026-12-02", "today-7d": "2026-11-25", "today-1m": "2026-11-02", "today-1y": "2025-12-02", "BTC": "BTC"} {
		got, err := filterValue(in, now)
		if err != nil || got != want {
			t.Errorf("filterValue(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	if _, err := filterValue("today+3d", now); err == nil {
		t.Error("today+3d read")
	}
	for in, want := range map[any]string{"2026-12-02": "today", "2026-11-25": "today-7d", "2026-12-05": "today+3d", "BTC": "", 7.0: ""} {
		if got := relativeDay(in, now); got != want {
			t.Errorf("relativeDay(%v) = %q, want %q", in, got, want)
		}
	}
}

// A step names a filter by its param or by its label as the user sees
// it; a param wins over another filter's label.
func TestPageFilter(t *testing.T) {
	fs := []viewrun.Filter{{Param: "from", Label: "From"}, {Param: "coin", Label: "from_date"}, {Param: "from_date", Label: "Start"}}
	for name, want := range map[string]string{"from": "from", "FROM": "from", " From ": "from", "from_date": "from_date", "Start": "from_date", "coin": "coin"} {
		if got, ok := pageFilter(fs, name); !ok || got != want {
			t.Errorf("pageFilter(%q) = %q, %v; want %q", name, got, ok, want)
		}
	}
	if _, ok := pageFilter(fs, "to"); ok {
		t.Error("found a filter named to")
	}
}

// Steps name what they use (P3-13 review): a page step's id opens that
// page from the Pages tab though another is docked, and one the tab
// doesn't list fails; a form field the form lacks and a row field the
// table doesn't show fail, naming what the form and the table have.
func TestStepsNameWhatTheyUse(t *testing.T) {
	view := func(id string) string {
		return "version: 1\nid: " + id + "\ntitle: Words\ntype: table\nquery: SELECT id, word FROM kw\n" +
			"default_sort: { field: word, direction: asc }\nrows_from: { table: kw, key: id }\n" +
			"row_actions:\n  - { label: \"Delete\", delete: true }\ncolumns:\n  - { field: word, label: \"Word\", format: text }\n"
	}
	form := "version: 1\nid: add_word\ntitle: Add\ntype: form\nfields:\n  - { field: word, label: \"Word\", control: text, required: true }\n" +
		"submit: { action: insert, table: kw }\n"
	page := func(id string) string {
		return "version: 1\nid: " + id + "\ntitle: " + id + "\nrows:\n  - [ { view: words }, { view: add_word } ]\n"
	}
	call := func(name, cfg string) ScriptCall { return ScriptCall{Name: name, Args: map[string]any{"config": cfg}} }
	dir := writeSet(t, map[string]string{
		"_set.yaml": "title: P\ndata: data.sql\n",
		"data.sql":  "CREATE TABLE kw (id INTEGER PRIMARY KEY, word TEXT NOT NULL);\nINSERT INTO kw (word) VALUES ('mining'), ('ETF');\n",
		"a.yaml": "id: a\ncontext: main\nmessages:\n  - text: make two pages\n" +
			"  - page: {}\n" + // 2: the newest, alpha, from the Pages tab; it is docked now
			"  - page: {id: '^beta$'}\n" + // 3: beta, though alpha is docked
			"  - page: {id: '^nope$'}\n" + // 4: no such page
			"  - form: {table: kw, values: {wrd: halving}}\n" + // 5
			"  - row_action: {row: {keyword: mining}}\n" + // 6
			"  - row_action: {row: {word: mining}}\n" + // 7: the field the table shows
			`asserts:
  - {type: step_shows, test: a, step: 2, match: '(?m)^Opened the page alpha from the Pages tab\.$'}
  - {type: step_shows, test: a, step: 3, match: '(?m)^Opened the page beta from the Pages tab\.$'}
  - {type: step_shows, test: a, step: 4, match: '(?m)^Failed: the Pages tab lists no page whose id matches \^nope\$\.$'}
  - {type: step_shows, test: a, step: 5, match: '^Failed: the form add_word has no field wrd; its fields are word\.\n$'}
  - {type: step_shows, test: a, step: 6, match: '^Failed: no table with a row action matching \(\?i\)delete shows the row keyword = mining: words has no column keyword \(its columns are word\)\.\n$'}
  - {type: step_shows, test: a, step: 7, match: '(?m)^Done: .*\(1 rows in kw, '}
  - {type: db_query, test: a, query: "SELECT group_concat(word) FROM kw", match: '^ETF$'}
`,
	})
	s, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	sc := &Script{Name: "s", Scenarios: map[string][]ScriptReply{"a": {
		{Calls: []ScriptCall{{Name: "load_skill", Args: map[string]any{"name": "config-guide"}}}},
		{Calls: []ScriptCall{call("save_view", view("words")), call("save_view", form)}},
		{Calls: []ScriptCall{call("save_page", page("beta"))}},
		{Calls: []ScriptCall{call("save_page", page("alpha"))}},
		{Text: "Two pages."},
	}}}
	rep, err := RunSet(context.Background(), s, Options{Models: ScriptedModels(sc), Script: sc, Scale: 0.01, Timeout: time.Minute, Temp: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	r := rep.Runs[0]
	if r.Error != "" {
		t.Fatalf("error %q\n%s", r.Error, r.Transcript)
	}
	for _, a := range r.Asserts {
		if a.Status != Pass {
			t.Errorf("%s (%s): %s, %s", a.Type, a.Test, a.Status, a.Why)
		}
	}
	if t.Failed() {
		t.Log(r.Transcript)
	}
}

// A row matches by the columns the table shows only; a form's and a
// table's missing names are listed, sorted.
func TestRowMatchesAndMissingNames(t *testing.T) {
	cols := []viewrun.Column{{Field: "id"}, {Field: "keyword"}}
	cells := []any{int64(2), "mining"}
	if !rowMatches(cols, cells, map[string]string{"keyword": "mining", "id": "2"}) {
		t.Error("the row didn't match its own cells")
	}
	for _, want := range []map[string]string{{"keyword": "ETF"}, {"word": "mining"}, {"keyword": "mining", "name": "mining"}} {
		if rowMatches(cols, cells, want) {
			t.Errorf("matched %v", want)
		}
	}
	if got := missingColumns(cols, map[string]string{"z": "1", "keyword": "x", "a": "2"}); !slices.Equal(got, []string{"a", "z"}) {
		t.Errorf("missingColumns = %q", got)
	}
	fields := []viewwrite.Field{{Field: "keyword"}, {Field: "note"}}
	if got := missingFields(fields, map[string]string{"keyword": "x", "wrd": "y"}); !slices.Equal(got, []string{"wrd"}) {
		t.Errorf("missingFields = %q", got)
	}
	if got := missingFields(fields, map[string]string{"note": "x"}); got != nil {
		t.Errorf("missingFields of known fields = %q", got)
	}
}

// A step starts once the app has no work left: background work still
// going when the step comes, here a memory refresh started just before
// it whose answer streams slowly and is asked again, ends first, so its
// requests can't land in the step's count. Model lists count as provider
// requests (P3-13 review).
func TestStepsWaitForTheApp(t *testing.T) {
	dir := writeSet(t, map[string]string{
		"_set.yaml": "title: P\n",
		"a.yaml": "id: a\ncontext: main\nmessages:\n  - text: hi\n  - page: {}\n" +
			"asserts:\n  - {type: step_shows, test: a, step: 2, match: '" + `provider requests: 0\n$` + "'}\n",
	})
	s, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	// The turn's answer, then the refresh's two tries: neither is JSON,
	// so it asks again, and gives up.
	sc := &Script{Name: "s", Scenarios: map[string][]ScriptReply{"a": {{Text: "hello"}, {Text: "not json"}, {Text: "still not"}}}}
	replies := sc.replies("a")
	replies[1].Wait = 150 * time.Millisecond // the refresh streams slowly
	fp := fake.New(replies...)
	busy := 0
	stepHook = func(r *run, waited bool) {
		if !waited {
			if err := r.o.Refresh(context.Background(), r.pid, r.cid, agent.RefreshOptions{}); err != nil {
				t.Errorf("refresh: %v", err)
			}
			return
		}
		if r.o.Busy() {
			busy++
		}
	}
	t.Cleanup(func() { stepHook = nil })
	rep, err := RunSet(context.Background(), s, Options{
		Models: ScriptedModels(sc), Backends: map[provider.Kind]provider.Factory{scriptedKind: fp.Factory()},
		Scale: 0.01, Timeout: time.Minute, Temp: t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	r := rep.Runs[0]
	if r.Error != "" {
		t.Fatalf("error %q", r.Error)
	}
	if n := len(fp.Calls()); n < 2 {
		t.Fatalf("%d requests, want the turn's and the refresh's\n%s", n, r.Transcript)
	}
	if busy != 0 {
		t.Error("the step started while the refresh still ran")
	}
	for _, a := range r.Asserts {
		if a.Status != Pass {
			t.Errorf("%s: %s, %s", a.Type, a.Status, a.Why)
		}
	}

	// Model lists count.
	var n, lists atomic.Int64
	var quota atomic.Bool
	p, _ := counted(map[provider.Kind]provider.Factory{"k": fake.New().Factory()}, &n, &lists, &quota)["k"](provider.Connection{})
	p.Models(context.Background())
	if n.Load() != 0 || lists.Load() != 1 {
		t.Errorf("a model list counted as %d requests and %d lists", n.Load(), lists.Load())
	}
	run := &run{}
	run.requests.Store(2)
	run.lists.Store(1)
	if run.calls() != 3 {
		t.Errorf("calls() = %d, want 3", run.calls())
	}
}
