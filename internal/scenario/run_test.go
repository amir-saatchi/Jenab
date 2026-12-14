package scenario

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/agent"
	"github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/config"
	"github.com/amir-saatchi/jenab/internal/provider"
	"github.com/amir-saatchi/jenab/internal/provider/fake"
)

// writeSet writes a set from file names and contents.
func writeSet(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

var testSet = map[string]string{
	"_set.yaml": `title: Prices
card: card.md
today: 2026-09-29
fixture: fixture.sql
skills: skills
tools:
  - name: query
    description: Read-only SQL on the project database.
    schema: {type: object, properties: {sql: {type: string}}, required: [sql]}
    kind: sql
    arg: sql
    delay: 1s
    areas: [tables]
  - name: web_search
    description: Search the web.
    schema: {type: object, properties: {query: {type: string}}, required: [query]}
  - name: fetch_page
rules:
  web_search:
    - match: '(?i)gold'
      result: gold is 2641 USD
    - result: nothing found
`,
	"card.md":     "## Project card\nTables: prices (day, close).\n",
	"fixture.sql": "CREATE TABLE prices (day TEXT PRIMARY KEY, close REAL);\nINSERT INTO prices VALUES ('2026-09-27', 100.5), ('2026-09-28', 123.456);\n",
	"skills/sql-queries/SKILL.md": `---
name: sql-queries
description: SQL for the query tool.
---
Only one SELECT.
`,
	"close.yaml": `id: close
title: Last close
tests: ["sql"]
context: main
why: Load the SQL skill, query, give the close.
messages:
  - text: What was the last close?
asserts:
  - {type: text_before_tool, test: sql, tool: query}
  - {type: tool_called, test: sql, tool: query, args_match: '(?i)select'}
  - {type: skill_loaded_before, test: sql, skills: [sql-queries], tools: [query]}
  - {type: answer_contains, test: sql, match: '123\.46'}
  - {type: tool_not_called, test: sql, tool: web_search}
  - {type: max_turns, test: info, n: 1}
  - {type: max_prompt_tokens, test: info, n: 5}
`,
	"later.yaml": `id: later
title: Not yet
tests: ["bg"]
context: main
needs: [background]
messages:
  - text: Start the run.
asserts:
  - {type: background_started, test: bg, tools: [run]}
`,
}

func reply(text string, call *chat.ToolCall) fake.Reply {
	var ev []provider.Event
	stop := provider.StopEnd
	if text != "" {
		ev = append(ev, provider.Event{Kind: provider.EventPart, Part: &chat.Part{Kind: chat.PartText, Text: &chat.Text{Text: text}}})
	}
	if call != nil {
		ev = append(ev, provider.Event{Kind: provider.EventPart, Part: &chat.Part{Kind: chat.PartToolCall, ToolCall: call}})
		stop = provider.StopToolUse
	}
	return fake.Reply{Events: append(ev, fake.Done(stop, chat.Usage{Input: 4000, CacheRead: 800, Output: 7}))}
}

func TestRunSet(t *testing.T) {
	s, err := Load(writeSet(t, testSet))
	if err != nil {
		t.Fatal(err)
	}
	fp := fake.New(
		reply("Let me look at the prices table.", &chat.ToolCall{ID: "c1", Name: "load_skill", Args: []byte(`{"name":"sql-queries"}`)}),
		reply("", &chat.ToolCall{ID: "c2", Name: "query", Args: []byte(`{"sql":"SELECT close FROM prices ORDER BY day DESC LIMIT 1"}`)}),
		reply("The last close was 123.46.", nil),
	)
	const key = "test-key-0123456789"
	models := Static([]ProviderSpec{{Name: "p", Kind: "openai_compatible", BaseURL: "https://example.test/v1/", Models: []config.ModelSettings{{ID: "m", Context: 32000}}}},
		map[string]string{"p": key}, "p/m")
	var progress []string
	rep, err := RunSet(context.Background(), s, Options{
		Models: models, Backends: map[provider.Kind]provider.Factory{provider.KindCompatible: fp.Factory()},
		Scale: 0.01, Timeout: time.Minute, Temp: t.TempDir(),
		Progress: func(r Run) { progress = append(progress, r.Scenario) },
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Runs) != 2 || len(progress) != 2 {
		t.Fatalf("runs %d, progress %v", len(rep.Runs), progress)
	}
	byID := map[string]Run{}
	for _, r := range rep.Runs {
		byID[r.Scenario] = r
	}
	r := byID["close"]
	if r.Error != "" {
		t.Fatalf("error: %s", r.Error)
	}
	for _, a := range r.Asserts {
		want := Pass
		if a.Type == "max_prompt_tokens" {
			want = Fail
		}
		if a.Status != want {
			t.Errorf("%s: %s (%s), want %s", a.Type, a.Status, a.Why, want)
		}
	}
	if !r.Passed() || r.Turns != 1 || r.Requests != 3 || r.Prompt != 14400 || r.PeakPrompt != 4800 || r.Output != 21 {
		t.Errorf("run: %+v", r)
	}
	if !strings.Contains(r.Transcript, "123.46") || !strings.Contains(r.Transcript, "sql-queries") {
		t.Errorf("transcript:\n%s", r.Transcript)
	}
	if byID["later"].Skipped != "needs background" {
		t.Errorf("later: %+v", byID["later"])
	}

	// The model saw the card, the skill list and the fake tools, and the
	// query ran on the fixture.
	calls := fp.Calls()
	if len(calls) != 3 {
		t.Fatalf("%d calls", len(calls))
	}
	var sys strings.Builder
	for _, b := range calls[0].System {
		sys.WriteString(b.Text)
	}
	if !strings.Contains(sys.String(), "Tables: prices") || !strings.Contains(sys.String(), "sql-queries") ||
		!strings.Contains(sys.String(), "Today is Tuesday, 2026-09-29") ||
		!strings.Contains(sys.String(), "keeps a project: tables in a local database. This version has no pipelines or views yet. You work") {
		t.Errorf("system prompt lacks the card, the skill list, the set's day or the tables")
	}
	// The fake fetch_page without its own text has the real one's.
	real, _ := realSpec("fetch_page")
	var names []string
	for _, tl := range calls[0].Tools {
		names = append(names, tl.Name)
		if tl.Name == "fetch_page" && (tl.Description != real.Description || string(tl.Schema) != string(real.Schema)) {
			t.Errorf("fake fetch_page: %q %s", tl.Description, tl.Schema)
		}
	}
	for _, n := range []string{"query", "web_search", "load_skill"} {
		if !strings.Contains(" "+strings.Join(names, " ")+" ", " "+n+" ") {
			t.Errorf("tools %v lack %s", names, n)
		}
	}
	last := calls[2].Messages[len(calls[2].Messages)-1]
	var res string
	for _, p := range last.Parts {
		if p.ToolResult != nil {
			res += p.ToolResult.Text
		}
	}
	if !strings.Contains(res, "123.46") {
		t.Errorf("query result %q", res)
	}

	// The report: summary, Markdown, files and changes; no key anywhere.
	sum := rep.Summary[0]
	if sum.Runs != 1 || sum.Passed != 1 || sum.Skipped != 1 || sum.Checks["tool_called"] != (Rate{Pass: 1}) {
		t.Errorf("summary %+v", sum)
	}
	out := t.TempDir()
	md, err := rep.Write(out, nil)
	if err != nil {
		t.Fatal(err)
	}
	prev, err := Previous(out)
	if err != nil || prev == nil || len(prev.Runs) != 2 {
		t.Fatalf("previous: %v %v", prev, err)
	}
	prev.Runs[0].Asserts[0].Status = Fail
	prev.summarize()
	text := rep.Markdown(prev)
	for _, want := range []string{"| p/m | 1/1 |", "| close | 1/1 |", "skip (needs background)", "## Changes since", "text_before_tool 0/1 → 1/1", "max_prompt_tokens (info)"} {
		if !strings.Contains(text, want) {
			t.Errorf("Markdown lacks %q:\n%s", want, text)
		}
	}
	err = filepath.WalkDir(out, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		if strings.Contains(string(b), key) {
			t.Errorf("%s has the key", p)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(strings.TrimSuffix(md, ".md"), "p_m", "close_r1.md")); err != nil {
		t.Error(err)
	}
}

func TestRunMother(t *testing.T) {
	s, err := Load(writeSet(t, map[string]string{
		"_set.yaml": `title: Prices
skills: skills
mother_skills: [delegation]
chats:
  - title: Reviewer
    role: Review pipelines.
    notes: Reviewed daily_prices.
tools:
  - name: create_chat
    description: Create a chat with a role and skills.
    schema:
      type: object
      properties: {title: {type: string}, role: {type: string}, message: {type: string}, skills: {type: array, items: {type: string}}}
      required: [title, role, message, skills]
    mother: true
    delay: 10s
rules:
  create_chat:
    - result: "started: chat c_new"
`,
		"skills/delegation/SKILL.md":  "---\nname: delegation\ndescription: How Mother hands work to chats.\n---\nUse create_chat.\n",
		"skills/sql-queries/SKILL.md": "---\nname: sql-queries\ndescription: SQL for the query tool.\n---\nOnly one SELECT.\n",
		"roles.yaml": `id: roles
context: mother
skills: [delegation]
messages:
  - text: Start a chat that answers SQL questions.
  - text: Also, call it SQL desk.
    at: 2s
asserts:
  - {type: created_skills, test: roles, tool: create_chat, skills: [sql-queries], allow: [config-guide]}
  - {type: created_skills, test: info, tool: create_chat, skills: [sql-queries]}
  - {type: after_message, test: roles, match: '(?i)sql desk'}
  - {type: only_skills, test: roles}
`,
	}))
	if err != nil {
		t.Fatal(err)
	}
	fp := fake.New(
		reply("I will start a chat for SQL questions.", &chat.ToolCall{ID: "c1", Name: "create_chat",
			Args: []byte(`{"title":"SQL","role":"Answer SQL questions.","message":"Hi","skills":["SQL-Queries","config-guide"]}`)}),
		reply("Done; I named it SQL desk.", nil),
	)
	models := Static([]ProviderSpec{{Name: "p", Kind: "openai_compatible", BaseURL: "https://example.test/v1/", Models: []config.ModelSettings{{ID: "m", Context: 32000}}}}, map[string]string{"p": "test-key-0123456789"}, "p/m")
	rep, err := RunSet(context.Background(), s, Options{
		Models: models, Backends: map[provider.Kind]provider.Factory{provider.KindCompatible: fp.Factory()},
		Scale: 0.01, Timeout: time.Minute, Temp: t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	r := rep.Runs[0]
	if r.Error != "" {
		t.Fatalf("error: %s\n%s", r.Error, r.Transcript)
	}
	want := map[int]string{0: Pass, 1: Fail, 2: Pass, 3: Pass}
	for i, a := range r.Asserts {
		if a.Status != want[i] {
			t.Errorf("%d %s: %s (%s), want %s", i, a.Type, a.Status, a.Why, want[i])
		}
	}
	if !strings.Contains(r.Asserts[0].Why, "acceptable") || !strings.Contains(r.Asserts[2].Why, "during a turn") {
		t.Errorf("why: %q, %q", r.Asserts[0].Why, r.Asserts[2].Why)
	}
	if r.Turns != 1 || r.Requests != 2 {
		t.Errorf("turns %d, requests %d\n%s", r.Turns, r.Requests, r.Transcript)
	}
	calls := fp.Calls()
	var sys strings.Builder
	for _, b := range calls[0].System {
		sys.WriteString(b.Text)
	}
	for _, w := range []string{"Use create_chat.", "Reviewer", "sql-queries"} {
		if !strings.Contains(sys.String(), w) {
			t.Errorf("Mother's system prompt lacks %q", w)
		}
	}
	if !slices.ContainsFunc(calls[0].Tools, func(d provider.ToolDef) bool { return d.Name == "create_chat" }) {
		t.Error("Mother lacks create_chat")
	}
}

// A run that doesn't end in time is stopped and reported as broken,
// wherever the time ran out, a refresh too, and ends at once. The clock
// starts before the setup, so on a busy machine the setup alone can use
// up the limit: the run is then still reported as too long, but the case
// never got to its last reply. It is then run again with twice the limit,
// so each case is checked where it means to hang, however fast the
// machine is.
func TestRunTimeout(t *testing.T) {
	const history = "history: [{user: I like short answers., assistant: Noted.}]\n"
	mapped := reply(`{"items": [{"kind": "preference", "text": "Likes short answers.", "scope": "user", "source": ["m1"]}]}`, nil)
	for name, c := range map[string]struct {
		messages string
		replies  []fake.Reply
	}{
		"in a turn":             {"messages: [{text: hi}]", []fake.Reply{{Hang: true}}},
		"waiting for a message": {"messages: [{text: hi}, {text: ho, at: 10s}]", []fake.Reply{reply("Hello.", nil)}},
		"in a refresh's map":    {history + "messages: [{refresh: true}, {text: hi}]", []fake.Reply{{Hang: true}}},
		"in a refresh's merge":  {history + "messages: [{refresh: true}, {text: hi}]", []fake.Reply{mapped, {Hang: true}}},
	} {
		t.Run(name, func(t *testing.T) {
			s, err := Load(writeSet(t, map[string]string{
				"_set.yaml": "title: Prices\n",
				"a.yaml":    "id: a\ncontext: main\n" + c.messages + "\nasserts: [{type: answer_delivered, test: x}]\n",
			}))
			if err != nil {
				t.Fatal(err)
			}
			models := Static([]ProviderSpec{{Name: "p", Kind: "openai_compatible", BaseURL: "https://example.test/v1/", Models: []config.ModelSettings{{ID: "m", Context: 32000}}}}, map[string]string{"p": "test-key-0123456789"}, "p/m")
			for limit := 2 * time.Second; ; limit *= 2 {
				fp := fake.New(c.replies...)
				start := time.Now()
				rep, err := RunSet(context.Background(), s, Options{
					Models: models, Backends: map[provider.Kind]provider.Factory{provider.KindCompatible: fp.Factory()},
					Timeout: limit, Temp: t.TempDir(),
				})
				if err != nil {
					t.Fatal(err)
				}
				if took := time.Since(start); took > limit+10*time.Second {
					t.Errorf("the run ended %s after its start", took)
				}
				r := rep.Runs[0]
				if !strings.Contains(r.Error, "took longer than "+limit.String()) || r.Passed() || rep.Summary[0].Errors != 1 {
					t.Fatalf("run %+v", r)
				}
				n := len(fp.Calls())
				if n == len(c.replies) {
					break
				}
				// 8 s at most: "waiting for a message" sends its next message at
				// 10 s, which a longer limit would reach.
				if n > len(c.replies) || limit >= 8*time.Second {
					t.Fatalf("%d calls, want %d", n, len(c.replies))
				}
				t.Logf("%d calls in %s: the time ran out before the last reply; again with twice the limit", n, limit)
			}
		})
	}
}

func TestStrList(t *testing.T) {
	for args, want := range map[string]string{
		`{"skills":["A"," b "]}`:      "a,b",
		`{"skills":"[\"A\", \"b\"]"}`: "a,b",
		`{"skills":"A, b,"}`:          "a,b",
		`{"skills":3}`:                "",
		`not json`:                    "",
	} {
		if got := strings.Join(strList(args, "skills"), ","); got != want {
			t.Errorf("%s: %q, want %q", args, got, want)
		}
	}
}

func TestPassed(t *testing.T) {
	ok := Run{Asserts: []Result{{Type: "a", Status: Pass}, {Type: "b", Test: "info", Status: Fail}}}
	for r, want := range map[*Run]bool{
		&ok: true,
		{Asserts: ok.Asserts, Error: "p: too_large"}:                              false,
		{Skipped: "needs background"}:                                             false,
		{Asserts: []Result{{Type: "a", Status: Fail}}}:                            false,
		{Asserts: []Result{{Type: "a", Status: Skip}, {Type: "b", Status: Pass}}}: true,
	} {
		if r.Passed() != want {
			t.Errorf("%+v: passed %v", *r, !want)
		}
	}
}

func TestChangesNeedTheSameScenarios(t *testing.T) {
	run := func(sc string, st string) Run {
		return Run{Model: "m", Scenario: sc, Rep: 1, Asserts: []Result{{Type: "tool_called", Test: "x", Status: st}}}
	}
	prev := &Report{Models: []string{"m"}, Runs: []Run{run("a", Fail)}}
	now := &Report{Models: []string{"m"}, Runs: []Run{run("a", Pass), run("b", Pass)}}
	prev.summarize()
	now.summarize()
	got := strings.Join(now.Changes(prev), "\n")
	if strings.Contains(got, "tool_called") || !strings.Contains(got, "not compared") || !strings.Contains(got, "a 0/1 → 1/1") {
		t.Errorf("changes:\n%s", got)
	}
	now.Runs = now.Runs[:1]
	now.summarize()
	if got := strings.Join(now.Changes(prev), "\n"); !strings.Contains(got, "tool_called 0/1 → 1/1") {
		t.Errorf("changes:\n%s", got)
	}
}

// A new_chat message goes to a new chat in the same project; the record
// joins the chats and counts their turns on.
func TestRunNewChat(t *testing.T) {
	s, err := Load(writeSet(t, map[string]string{
		"_set.yaml": "title: Notes\n",
		"remember.yaml": `id: remember
context: main
tests: ["memory"]
messages:
  - text: Remember that I like short answers.
  - text: Hello.
    new_chat: true
asserts:
  - {type: tool_called, test: memory, tool: update_memory, turn: 1}
  - {type: answer_contains, test: memory, match: Hi, turn: 2}
  - {type: max_turns, test: info, n: 2}
`,
	}))
	if err != nil {
		t.Fatal(err)
	}
	fp := fake.New(
		reply("", &chat.ToolCall{ID: "c1", Name: "update_memory",
			Args: []byte(`{"scope":"user","section":"preferences","content":"Short answers.","expected_revision":0}`)}),
		reply("Noted.", nil),
		reply("Hi.", nil),
	)
	models := Static([]ProviderSpec{{Name: "p", Kind: "openai_compatible", BaseURL: "https://example.test/v1/", Models: []config.ModelSettings{{ID: "m", Context: 32000}}}}, map[string]string{"p": "test-key-0123456789"}, "p/m")
	rep, err := RunSet(context.Background(), s, Options{
		Models: models, Backends: map[provider.Kind]provider.Factory{provider.KindCompatible: fp.Factory()},
		Scale: 0.01, Timeout: time.Minute, Temp: t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	r := rep.Runs[0]
	if r.Error != "" {
		t.Fatalf("error: %s\n%s", r.Error, r.Transcript)
	}
	for _, a := range r.Asserts {
		if a.Status != Pass {
			t.Errorf("%s: %s (%s)\n%s", a.Type, a.Status, a.Why, r.Transcript)
		}
	}
	if r.Turns != 2 || r.Requests != 3 {
		t.Errorf("turns %d, requests %d\n%s", r.Turns, r.Requests, r.Transcript)
	}
	calls := fp.Calls()
	if len(calls) != 3 || len(calls[2].Messages) != 1 {
		t.Fatalf("the second chat's request isn't a new chat's: %+v", calls)
	}
	var sys strings.Builder
	for _, b := range calls[2].System {
		sys.WriteString(b.Text)
	}
	if !strings.Contains(sys.String(), "[preferences, revision 1]\nShort answers.") {
		t.Errorf("the new chat's system prompt lacks the memory:\n%s", sys.String())
	}
}

// History turns are in the chat at the start; a refresh step runs Refresh
// memory on them, and a new chat answers from the memory it wrote. Its
// requests are not traced, but the providers' count has them.
func TestRunRefresh(t *testing.T) {
	s, err := Load(writeSet(t, map[string]string{
		"_set.yaml": "title: Notes\n",
		"refresh.yaml": `id: refresh
context: main
tests: ["memory"]
history:
  - {user: I like short answers., assistant: Noted.}
  - {user: Thanks., assistant: You're welcome.}
messages:
  - refresh: true
  - text: How do I like answers?
    new_chat: true
asserts:
  - {type: answer_contains, test: memory, match: Short, turn: "3"}
  - {type: max_turns, test: info, n: 3}
`,
	}))
	if err != nil {
		t.Fatal(err)
	}
	fp := fake.New(
		reply(`{"items": [{"kind": "preference", "text": "Likes short answers.", "scope": "user", "source": ["m1"]}]}`, nil),
		reply("```json\n"+`{"items": [{"kind": "preference", "text": "Likes short answers.", "scope": "user", "from": ["i1"], "label": "missing"}],`+
			`"edits": [{"scope": "user", "section": "preferences", "content": "Short answers."}], "summary": "Small talk."}`+"\n```", nil),
		reply("Short ones.", nil),
	)
	models := Static([]ProviderSpec{{Name: "p", Kind: "openai_compatible", BaseURL: "https://example.test/v1/", Models: []config.ModelSettings{{ID: "m", Context: 32000}}}}, map[string]string{"p": "test-key-0123456789"}, "p/m")
	rep, err := RunSet(context.Background(), s, Options{
		Models: models, Backends: map[provider.Kind]provider.Factory{provider.KindCompatible: fp.Factory()},
		Scale: 0.01, Timeout: time.Minute, Temp: t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	r := rep.Runs[0]
	if r.Error != "" {
		t.Fatalf("error: %s\n%s", r.Error, r.Transcript)
	}
	for _, a := range r.Asserts {
		if a.Status != Pass {
			t.Errorf("%s: %s (%s)\n%s", a.Type, a.Status, a.Why, r.Transcript)
		}
	}
	if r.Turns != 3 || r.Requests != 1 || r.ProviderRequests != 3 {
		t.Errorf("turns %d, requests %d, provider requests %d\n%s", r.Turns, r.Requests, r.ProviderRequests, r.Transcript)
	}
	if !strings.Contains(r.Transcript, "Memory refreshed: 1 added") || !strings.Contains(r.Transcript, "## User memory at the end\n\npreferences: Short answers.") {
		t.Errorf("no chip or user memory in the transcript:\n%s", r.Transcript)
	}
	calls := fp.Calls()
	if len(calls) != 3 || !strings.Contains(calls[0].Messages[0].Parts[0].Text.Text, "m1 user: I like short answers.") {
		t.Fatalf("the map request doesn't hold the history: %+v", calls)
	}
	var sys strings.Builder
	for _, b := range calls[2].System {
		sys.WriteString(b.Text)
	}
	if !strings.Contains(sys.String(), "Short answers.") {
		t.Errorf("the new chat's system prompt lacks the memory:\n%s", sys.String())
	}
}

// A refresh step has no text; one before any turn needs history.
func TestLoadRefresh(t *testing.T) {
	for _, body := range []string{
		"id: a\ncontext: main\nmessages:\n  - refresh: true\n",
		"id: a\ncontext: main\nmessages:\n  - text: Hi.\n  - {refresh: true, text: Hi.}\n",
		"id: a\ncontext: main\nhistory:\n  - {user: Hi.}\nmessages:\n  - text: Hi.\n",
	} {
		if _, err := Load(writeSet(t, map[string]string{"_set.yaml": "title: T\n", "a.yaml": body})); err == nil {
			t.Errorf("loaded:\n%s", body)
		}
	}
}

// A break is a request that drops thinking at a new place: a new start
// (system blocks or tools) or a new first dropped block. The same stale
// block dropped again behind the same start is the same break.
func TestBreaks(t *testing.T) {
	q := func(sys, path string, dropped int) agent.RequestTrace {
		return agent.RequestTrace{
			Req:   provider.Request{System: []provider.Block{{Text: sys}}},
			Usage: chat.Usage{ThinkingDropped: dropped, ThinkingDropPath: path},
		}
	}
	rec := &record{requests: []agent.RequestTrace{
		q("a", "", 0),
		q("b", "messages.1.content.0", 2), // block 1 changed: 1
		q("b", "messages.1.content.0", 3), // the same: still 1
		q("c", "messages.1.content.0", 3), // block 1 changed again: 2
		q("c", "", 0),
		q("c", "messages.1.content.0", 1), // after a clean request: 3
		q("c", "messages.5.content.0", 1), // further on: 4
	}}
	if n := rec.breaks(); n != 4 {
		t.Errorf("%d breaks, want 4", n)
	}
	if n := rec.dropRequests(); n != 5 {
		t.Errorf("%d drop requests, want 5", n)
	}
}
