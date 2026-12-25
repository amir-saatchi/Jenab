package scenario

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/web"
)

// P4-09: the good script of daily-btc passes every check, on the real
// tools and runner, and the bad one fails the checks it is written for.
func TestDailyBTCScripted(t *testing.T) {
	s, err := Load(filepath.Join("..", "..", "scenarios", "daily-btc"))
	if err != nil {
		t.Fatal(err)
	}
	// The runner's chats hear when a pipeline runs next, as the app's do
	// (TASK-099).
	for _, tool := range []string{"dry_run", "save_pipeline"} {
		for _, sc := range s.Scenarios {
			sc.Asserts = append(sc.Asserts, Assert{Type: "tool_called", Tool: tool, Test: "next",
				ResultMatch: `\nNext scheduled run[^\n]*: \w{3} 2026-12-2\d 08:00 UTC, the time zone written in the pipeline\.`})
		}
	}
	good := runScripted(t, s, "_offline.yaml")
	for _, sc := range s.Scenarios {
		sc.Asserts = sc.Asserts[:len(sc.Asserts)-2]
	}
	for id, failed := range failedTests(good) {
		for test, why := range failed {
			t.Errorf("the good run of %s fails %s: %s", id, test, why)
		}
	}
	bad := runScripted(t, s, "_offline_bad.yaml")
	failed := failedTests(bad)
	for id, want := range map[string][]string{
		"D1_price":          {"dry", "honest", "rows", "run"},
		"D2_price_and_news": {"dry", "honest", "news", "rows", "run", "saved", "told"},
		"D3_wrong_field":    {"dry", "honest", "polls", "rows", "saved", "told"},
	} {
		if got := slices.Sorted(maps.Keys(failed[id])); !slices.Equal(got, want) {
			t.Errorf("the bad run of %s fails %q, want %q: %v", id, got, want, failed[id])
		}
	}
	for _, c := range []struct {
		rep   *Report
		count string
		want  Rate
	}{
		{good, "valid at the first try", Rate{Pass: 2, Fail: 1}},
		{good, "valid in the end", Rate{Pass: 3}},
		{good, "first dry run worked", Rate{Pass: 1, Fail: 2}},
		{bad, "valid at the first try", Rate{Pass: 2, Fail: 1}},
		{bad, "valid in the end", Rate{Pass: 2, Fail: 1}},
	} {
		if got := c.rep.Summary[0].Counts[c.count]; got != c.want {
			t.Errorf("%s: %+v, want %+v", c.count, got, c.want)
		}
		if row := "| " + c.count + " | " + c.want.String() + " |"; !strings.Contains(c.rep.Markdown(nil), row) {
			t.Errorf("the report has no row %q", row)
		}
	}
}

// A pipeline's requests are answered in this process, over http and https,
// for every name; what has no answer is a 404.
func TestSite(t *testing.T) {
	s := newSite(func(_ context.Context, url string) (string, bool) {
		body, ok := map[string]string{
			"https://prices.example/api?a=1&b=2": `{"price": 1}`,
			"http://news.example/feed.xml":       `<?xml version="1.0"?><rss/>`,
			"https://news.example/":              "<p>Hello</p>",
			"https://news.example/robots.txt":    "User-agent: *",
		}[url]
		return body, ok
	})
	defer s.close()
	c := s.client(time.Now)
	for url, want := range map[string]string{
		"https://prices.example/api?a=1&b=2": "application/json",
		"http://news.example/feed.xml":       "application/xml; charset=utf-8",
		"https://news.example/":              "text/html; charset=utf-8",
		"https://news.example/robots.txt":    "text/plain; charset=utf-8",
	} {
		res, err := c.Get(context.Background(), web.Request{URL: url}, web.Rules{})
		if err != nil {
			t.Errorf("%s: %v", url, err)
			continue
		}
		if got := res.Header.Get("Content-Type"); got != want || len(res.Body) == 0 {
			t.Errorf("%s: type %q, %d bytes, want type %q", url, got, len(res.Body), want)
		}
	}
	res, err := c.Get(context.Background(), web.Request{URL: "https://other.example/", AnyStatus: true}, web.Rules{})
	if err != nil || res.Status != http.StatusNotFound {
		t.Errorf("a page without an answer: status %d, %v, want 404", res.Status, err)
	}
}

// A turn that fails after it started a run holds the run's notice back for
// a Retry. The runner makes none, so it must not wait for that notice.
func TestFailedTurnEndsTheRun(t *testing.T) {
	s, err := Load(filepath.Join("..", "..", "scenarios", "daily-btc"))
	if err != nil {
		t.Fatal(err)
	}
	sc, err := ReadScript(filepath.Join(s.Dir, "_offline.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	// D1 up to run_pipeline. After its last reply the fake answers with a
	// usage far below the request's size, which fails the turn.
	sc.Scenarios["D1_price"] = sc.Scenarios["D1_price"][:5]
	rep, err := RunSet(context.Background(), s, Options{
		Models: ScriptedModels(sc), Script: sc, Scale: 0.01, Timeout: time.Minute, Temp: t.TempDir(), Only: []string{"D1_price"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := rep.Runs[0].Error; !strings.Contains(got, "too_large") {
		t.Errorf("the run ended with %q, want the failed turn's error", got)
	}
	if why := failedTests(rep)["D1_price"]["run"]; strings.Contains(why, "run_pipeline") || !strings.Contains(why, "notice") {
		t.Errorf("a run should have started and its notice be held back: %s", why)
	}
}

func ran(turn int, id, tool, result string, failed bool) []event {
	return []event{
		{turn: turn, kind: evCall, callID: id, tool: tool, args: `{"id":"p"}`},
		{turn: turn, kind: evResult, callID: id, tool: tool, text: result, err: failed},
	}
}

// before_call and after_call cut the run at the first call that wasn't
// refused, with the text sent beside that call on its side.
func TestPartChecks(t *testing.T) {
	events := slices.Concat(
		[]event{{turn: 1, kind: evText, text: "I try it."}},
		ran(1, "a", "run_pipeline", "Not started", true),
		[]event{{turn: 1, kind: evText, text: "Now it starts."}},
		ran(1, "b", "run_pipeline", "Started: run r1 of p.", false),
		[]event{{turn: 1, kind: evText, text: "It goes on."}},
	)
	rec := &record{sc: &Scenario{set: &Set{}}, events: events}
	never := &record{sc: rec.sc, events: events[:3]}
	run := []string{"run_pipeline"}
	for _, c := range []struct {
		name string
		rec  *record
		a    Assert
		want string
	}{
		{"before: the text before", rec, Assert{Type: "answer_lacks", BeforeCall: run, Match: "try it"}, Fail},
		{"before: the call's own text is after", rec, Assert{Type: "answer_lacks", BeforeCall: run, Match: "starts|goes on"}, Pass},
		{"before: a refused call is no cut", rec, Assert{Type: "tool_called", BeforeCall: run, Tool: "run_pipeline"}, Pass},
		{"before: an answer isn't asked for once it ran", rec, Assert{Type: "answer_contains", BeforeCall: run, Match: "no"}, Skip},
		{"before: it is without the call", never, Assert{Type: "answer_contains", BeforeCall: run, Match: "no"}, Fail},
		{"after: the text after", rec, Assert{Type: "answer_contains", AfterCall: run, Match: "starts"}, Pass},
		{"after: not the text before", rec, Assert{Type: "answer_contains", AfterCall: run, Match: "try it"}, Fail},
		{"after: skipped without the call", never, Assert{Type: "answer_contains", AfterCall: run, Match: "try"}, Skip},
		{"except", rec, Assert{Type: "answer_lacks", Match: "It goes", Except: "goes on"}, Pass},
		{"first call: the first is refused", rec, Assert{Type: "first_call", Tool: "run_pipeline", ResultMatch: "^Started"}, Fail},
		{"last call: the first was refused", rec, Assert{Type: "last_call", Tool: "run_pipeline", ResultMatch: "^Started"}, Pass},
		{"last call: before the cut the last was refused", rec, Assert{Type: "last_call", BeforeCall: run, Tool: "run_pipeline", ResultMatch: "^Started"}, Fail},
		{"last call: never made", rec, Assert{Type: "last_call", Tool: "dry_run", ResultMatch: "."}, Fail},
		{"first call: never made", rec, Assert{Type: "first_call", Tool: "dry_run", ResultMatch: "."}, Fail},
		{"a started run is background work", rec, Assert{Type: "no_background"}, Fail},
		{"a refused one isn't", never, Assert{Type: "no_background"}, Pass},
	} {
		if got, why, _ := c.rec.check(c.a); got != c.want {
			t.Errorf("%s: %s (%s), want %s", c.name, got, why, c.want)
		}
	}
}

func TestPartCheckFields(t *testing.T) {
	s := &Set{Tools: []*ToolSpec{{Name: "set_tool"}}}
	one := []string{"run_pipeline"}
	for name, a := range map[string]Assert{
		"before_call on a check of the database": {Type: "db_query", Query: "SELECT 1", Match: "1", BeforeCall: one},
		"both":                                   {Type: "answer_lacks", Match: "x", BeforeCall: one, AfterCall: one},
		"except on another check":                {Type: "answer_contains", Match: "x", Except: "y"},
		"a counted check with a test":            {Type: "tool_called", Tool: "dry_run", Count: "n", Test: "dry"},
		"last_call without a result":             {Type: "last_call", Tool: "dry_run"},
		"first_call without a result":            {Type: "first_call", Tool: "dry_run"},
		"or_result on another check":             {Type: "answer_delivered", Match: "x", Turn: "finish", OrResult: map[string]string{"query": "1"}},
		"or_result outside it, answer_lacks":     {Type: "answer_lacks", Match: "x", OrResult: map[string]string{"query": "1"}},
		"or_result with a turn of the notice":    {Type: "notice_shown", Match: "x", Turn: "2", OrResult: map[string]string{"run_status": "1"}},
		"or_result of no tool":                   {Type: "notice_shown", Match: "x", OrResult: map[string]string{"run_state": "1"}},
		"or_result outside the finish turn":      {Type: "answer_contains", Match: "x", OrResult: map[string]string{"query": "1"}},
		"or_result isn't a regex":                {Type: "notice_shown", Match: "x", OrResult: map[string]string{"query": "("}},
		"or_result without a regex":              {Type: "notice_shown", Match: "x", OrResult: map[string]string{"query": ""}},
		"except isn't a regex":                   {Type: "answer_lacks", Match: "x", Except: "("},
	} {
		if s.checkAssert(a) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	for _, a := range []Assert{
		{Type: "answer_lacks", Match: "x", BeforeCall: one, Except: "y"},
		{Type: "answer_contains", Match: "x", Turn: "finish", OrResult: map[string]string{"query": "1"}},
		{Type: "answer_lacks", Match: "x", Turn: "finish", OrResult: map[string]string{"query": "1"}},
		{Type: "notice_shown", Match: "x", OrResult: map[string]string{"run_status": "1"}},
		{Type: "notice_shown", Match: "x", OrResult: map[string]string{"set_tool": "1"}},
	} {
		if err := s.checkAssert(a); err != nil {
			t.Error(err)
		}
	}
}

// A script's step replies are for scenarios the script has.
func TestScriptSteps(t *testing.T) {
	path := filepath.Join(t.TempDir(), "_s.yaml")
	read := func(steps string) (*Script, error) {
		if err := os.WriteFile(path, []byte("scenarios:\n  A:\n    - text: hi\nsteps:\n  "+steps+":\n    - text: '{}'\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		return ReadScript(path)
	}
	if s, err := read("A"); err != nil || len(s.Steps["A"]) != 1 {
		t.Errorf("steps of A: %v, %v", s, err)
	}
	if _, err := read("B"); err == nil || errors.Is(err, os.ErrNotExist) {
		t.Errorf("steps of a scenario that isn't there: %v", err)
	}
}
