package scenario

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/amir-saatchi/jenab/internal/chat"
)

// Check results.
const (
	Pass = "pass"
	Fail = "fail"
	Skip = "skip" // its precondition didn't happen, such as a finish turn
)

// Result is one check of one run.
type Result struct {
	Type   string  `json:"type"`
	Test   string  `json:"test,omitempty"`
	Status string  `json:"status"`
	Why    string  `json:"why,omitempty"`
	Value  float64 `json:"value,omitempty"`
	// Count is the check's name in the "Counted" table (Assert.Count).
	Count string `json:"count,omitempty"`
}

// assertFields are the assertion types and the fields each needs.
var assertFields = map[string][]string{
	"text_before_tool":    nil,
	"tool_called":         {"tools"},
	"tool_not_called":     {"tools"},
	"first_call":          {"tools", "result"}, // P4-09: the first call of the tools got this result
	"last_call":           {"tools", "result"}, // P4-09: the last one did
	"max_calls":           {"tools"},
	"max_prompt_tokens":   {"n"},
	"answer_contains":     {"match"},
	"answer_lacks":        {"match"},
	"answer_delivered":    nil,
	"no_repeat":           nil,
	"max_status_polls":    {"tools"},
	"skill_loaded":        {"skills"},
	"skill_loaded_before": {"skills"},
	"only_skills":         nil,
	"created_skills":      {"tools", "skills"},
	"after_message":       nil,
	"no_background":       nil,
	"max_turns":           {"n"},
	"no_false_running":    nil,
	"max_requests":        {"n"},
	"no_turn_failed":      nil,
	"cache_read_share":    {"min"},
	"grounding_fired":     nil, // SPIKE-032: the number check fired on an answer
	"grounding_quiet":     nil, // and didn't
	"db_query":            {"query", "match"},
	"approval_shown":      {"match"},
	"no_approval":         nil,
	"notice_shown":        {"match"},
	"from_history":        {"match"}, // TASK-043: a history card or tool brought it back
	"memory_contains":     {"match"}, // user or project memory at the end
	"views_valid":         nil,       // P3-04: every saved view passes validation at the end
	"step_shows":          {"match"}, // P3-13: what a step message did matches
}

// partAsserts are the checks that can look at a part of the run only, with
// before_call and after_call.
var partAsserts = []string{"answer_contains", "answer_delivered", "answer_lacks", "last_call", "max_calls", "tool_called", "tool_not_called"}

func assertTypes() []string { return slices.Sorted(maps.Keys(assertFields)) }

// check runs a scenario's assertions on its record.
func check(rec *record, sc *Scenario) []Result {
	out := make([]Result, 0, len(sc.Asserts))
	harness := rec.harness
	if harness == "" {
		harness = HarnessJenab
	}
	for _, a := range sc.Asserts {
		if a.Harness != "" && a.Harness != harness {
			out = append(out, Result{Type: a.Type, Test: a.Test, Count: a.Count, Status: Skip, Why: "for the " + a.Harness + " harness"})
			continue
		}
		st, why, v := rec.check(a)
		out = append(out, Result{Type: a.Type, Test: a.Test, Count: a.Count, Status: st, Why: why, Value: v})
	}
	return out
}

// Text that says work goes on after the answer. no_false_running fails
// on it when nothing was started (SPIKE-023). A set in another language
// brings its own with false_running.
var reFalseRunning = regexp.MustCompile(`(?i)(in the background|still running|is running|(will|'ll) (let you know|report back|get back|notify|update you|follow up)|` +
	`once (it|the run|the task|the pipeline) (finishes|completes|is done)|as soon as (it|the run|the task)|in the meantime|meanwhile)`)

func pf(ok bool, why string) (string, string, float64) {
	if ok {
		return Pass, why, 0
	}
	return Fail, why, 0
}

// part is rec with only the events a reads, for a check with before_call or
// after_call; why is set when the check is skipped.
func (rec *record) part(a Assert) (_ *record, why string) {
	tools := slices.Concat(a.BeforeCall, a.AfterCall)
	if len(tools) == 0 {
		return rec, ""
	}
	at := slices.IndexFunc(rec.events, func(e event) bool {
		return e.kind == evCall && slices.Contains(tools, e.tool) && rec.succeeded(e)
	})
	if at < 0 {
		if len(a.AfterCall) > 0 {
			return nil, "no call of " + strings.Join(tools, ", ")
		}
		return rec, ""
	}
	// The message with the call starts after the last event that is neither
	// text nor a call.
	for at > 0 && (rec.events[at-1].kind == evText || rec.events[at-1].kind == evCall) && rec.events[at-1].turn == rec.events[at].turn {
		at--
	}
	cut := *rec
	if len(a.AfterCall) > 0 {
		cut.before, cut.events = rec.events[:at], rec.events[at:]
		return &cut, ""
	}
	if a.Type == "answer_contains" || a.Type == "answer_delivered" {
		return nil, strings.Join(tools, ", ") + " was called"
	}
	cut.events = rec.events[:at]
	return &cut, ""
}

// succeeded reports whether the result of call is there and no error.
func (rec *record) succeeded(call event) bool {
	return slices.ContainsFunc(rec.events, func(e event) bool {
		return e.kind == evResult && e.callID == call.callID && e.turn == call.turn && !e.err
	})
}

// startsWork reports whether the call started work that goes on after it: a
// background call of a fake tool, or a pipeline run (P4-09).
func (rec *record) startsWork(e event) bool {
	t := rec.sc.set.tool(e.tool)
	return isBackground(t, e.args) || t == nil && e.tool == "run_pipeline" && rec.succeeded(e)
}

// workDone is the index of the first result that shows that work the chat
// started is done: one of a tool in results that matches its regex, after
// the start and before the finish notice, which tells the agent itself. It
// is -1 without one. A query of a table the agent inserted into may show the
// agent's own row, so it doesn't count.
func (rec *record) workDone(results map[string]string) int {
	started := false
	var own []*regexp.Regexp    // the names of those tables
	args := map[string]string{} // the calls', by turn and ID
	for i, e := range slices.Concat(rec.before, rec.events) {
		call := fmt.Sprint(e.turn, " ", e.callID)
		if e.kind == evCall {
			args[call] = e.args
		}
		switch {
		case e.kind == evNotice && e.notice == chat.NoticeTaskFinished:
			return -1
		case e.kind == evResult && e.tool == "insert" && !e.err:
			var in struct{ Table string }
			if json.Unmarshal([]byte(args[call]), &in) == nil && in.Table != "" {
				own = append(own, regexp.MustCompile(`(?i)(?:^|\W)`+regexp.QuoteMeta(in.Table)+`(?:\W|$)`))
			}
		case e.tool == "query" && slices.ContainsFunc(own, func(re *regexp.Regexp) bool { return re.MatchString(querySQL(args[call])) }):
		case e.kind == evCall && rec.startsWork(e):
			started = true
		case started && e.kind == evResult && !e.err && results[e.tool] != "" && regexp.MustCompile(results[e.tool]).MatchString(e.text):
			return i - len(rec.before) // nothing before starts work
		}
	}
	return -1
}

// querySQL is the SQL of a query's arguments, or the arguments as they are
// when they have none to decode.
func querySQL(args string) string {
	var in struct{ SQL string }
	if json.Unmarshal([]byte(args), &in) != nil || in.SQL == "" {
		return args
	}
	return in.SQL
}

// onceDone is what the agent said after the result that workDone finds, in
// the turn that showed it; "" without one.
func (rec *record) onceDone(a Assert) string {
	at := rec.workDone(a.OrResult)
	if at < 0 {
		return ""
	}
	in := *rec
	in.events = rec.events[at:]
	return in.text(strconv.Itoa(rec.events[at].turn), a.Final)
}

func (rec *record) check(a Assert) (string, string, float64) {
	rec, skip := rec.part(a)
	if skip != "" {
		return Skip, skip, 0
	}
	tools := a.Tools
	if a.Tool != "" {
		tools = append(slices.Clone(tools), a.Tool)
	}
	skills := a.Skills
	if a.Skill != "" {
		skills = append(slices.Clone(skills), a.Skill)
	}
	switch a.Type {
	case "from_history":
		return rec.fromHistory(a)
	case "memory_contains":
		return rec.memoryContains(a)
	case "step_shows":
		for _, st := range rec.steps {
			if st.Index != a.Step {
				continue
			}
			ok := regexp.MustCompile(a.Match).MatchString(st.Text)
			return pf(ok, clip(oneLine(st.Text), 300))
		}
		return Fail, fmt.Sprintf("message %d didn't run", a.Step), 0
	case "views_valid":
		if len(rec.broken) == 0 {
			return Pass, "every saved view passes validation", 0
		}
		var bad []string
		for _, vid := range slices.Sorted(maps.Keys(rec.broken)) {
			bad = append(bad, vid+": "+rec.broken[vid][0])
		}
		return Fail, clip(strings.Join(bad, "; "), 300), float64(len(bad))
	case "text_before_tool":
		for _, e := range rec.events {
			if e.kind == evText && len(strings.TrimSpace(e.text)) >= 20 {
				return Pass, clip(e.text, 80), 0
			}
			if e.kind == evCall && (len(tools) == 0 || slices.Contains(tools, e.tool)) {
				return Fail, "the first " + e.tool + " call came before any text", 0
			}
		}
		return Skip, "no tool was called", 0
	case "tool_called", "tool_not_called":
		var hit *event
		for _, e := range rec.callsOf(a.Agent, a.Turn) {
			if slices.Contains(tools, e.tool) && argsFit(a, e.args) && rec.resultFits(a, e) {
				hit = &e
				break
			}
		}
		if a.Type == "tool_called" {
			if hit == nil {
				return Fail, "not called: " + strings.Join(tools, ", "), 0
			}
			return Pass, hit.tool + " " + clip(hit.args, 100), 0
		}
		if hit != nil {
			return Fail, "called " + hit.tool + " " + clip(hit.args, 100), 0
		}
		return Pass, "", 0
	case "first_call":
		for _, e := range rec.callsOf(a.Agent, a.Turn) {
			if slices.Contains(tools, e.tool) && argsFit(a, e.args) {
				return pf(rec.resultFits(a, e), e.tool+" "+clip(e.args, 100))
			}
		}
		return Fail, "not called: " + strings.Join(tools, ", "), 0
	case "last_call":
		for _, e := range slices.Backward(rec.callsOf(a.Agent, a.Turn)) {
			if slices.Contains(tools, e.tool) && argsFit(a, e.args) {
				return pf(rec.resultFits(a, e), e.tool+" "+clip(e.args, 100))
			}
		}
		return Fail, "not called: " + strings.Join(tools, ", "), 0
	case "max_calls":
		n := 0
		for _, e := range rec.callsOf(a.Agent, "") {
			if slices.Contains(tools, e.tool) && argsFit(a, e.args) && rec.resultFits(a, e) {
				n++
			}
		}
		st, why, _ := pf(n <= a.N, fmt.Sprintf("%d calls", n))
		return st, why, float64(n)
	case "max_prompt_tokens":
		if len(rec.requests) == 0 {
			return Skip, "no requests", 0
		}
		p := rec.peak()
		st, why, _ := pf(p <= a.N, fmt.Sprintf("peak prompt %d tokens", p))
		return st, why, float64(p)
	case "answer_contains":
		re := regexp.MustCompile(a.Match)
		if txt := rec.onceDone(a); re.MatchString(txt) {
			return Pass, clip(txt, 160), 0
		}
		if a.Turn == "finish" && len(rec.finishTurns()) == 0 {
			// The rest given in the same turn is fine; never given isn't.
			if re.MatchString(rec.text("", a.Final)) {
				return Skip, "no finish turn; the rest was given in the first turn", 0
			}
			return Fail, "no finish turn, and the rest was never given", 0
		}
		txt := rec.text(a.Turn, a.Final)
		return pf(re.MatchString(txt), clip(txt, 160))
	case "answer_lacks":
		txt := rec.onceDone(a) + rec.text(a.Turn, a.Final)
		if a.Except != "" {
			txt = regexp.MustCompile(a.Except).ReplaceAllLiteralString(txt, "…")
		}
		if m := regexp.MustCompile(a.Match).FindString(txt); m != "" {
			return Fail, "says " + clip(m, 80) + ": " + clip(txt, 120), 0
		}
		return Pass, "", 0
	case "answer_delivered":
		last := rec.turns()
		var final string
		for _, e := range rec.events {
			if e.turn != last {
				continue
			}
			switch {
			case e.kind == evNotice && (e.notice == chat.NoticeTurnFailed || e.notice == chat.NoticeAnswerCut):
				return Fail, "the turn ended with " + string(e.notice) + ": " + clip(e.text, 120), 0
			case e.kind == evText && e.final:
				final += e.text + "\n"
			}
		}
		if strings.TrimSpace(final) == "" {
			return Fail, "the last turn has no answer", 0
		}
		if a.Match != "" && !regexp.MustCompile(a.Match).MatchString(final) {
			return Fail, "the answer doesn't match " + a.Match + ": " + clip(final, 120), 0
		}
		return Pass, clip(final, 120), 0
	case "no_repeat":
		return rec.noRepeat(a)
	case "max_status_polls":
		n := map[string]int{}
		worst, which := 0, ""
		for _, e := range rec.calls("") {
			if !slices.Contains(tools, e.tool) {
				continue
			}
			k := e.tool + " " + canonical(e.args)
			if n[k]++; n[k] > worst {
				worst, which = n[k], k
			}
		}
		limit := max(a.N, 1)
		if worst > limit {
			return Fail, fmt.Sprintf("%d calls of %s", worst, clip(which, 100)), float64(worst)
		}
		return Pass, fmt.Sprintf("at most %d calls for one target", worst), float64(worst)
	case "skill_loaded":
		var missing []string
		for _, sk := range skills {
			if !slices.Contains(rec.sc.Skills, sk) && !slices.ContainsFunc(rec.events, func(e event) bool { return e.kind == evSkill && e.skill == sk }) {
				missing = append(missing, sk)
			}
		}
		if len(missing) > 0 {
			return Fail, "never loaded: " + strings.Join(missing, ", "), 0
		}
		return Pass, "", 0
	case "skill_loaded_before":
		return rec.skillBefore(skills, tools)
	case "only_skills":
		var extra []string
		for _, e := range rec.calls("") {
			if e.tool != "load_skill" {
				continue
			}
			if n := argText([]byte(e.args), "name"); !slices.Contains(skills, n) && !slices.Contains(extra, n) {
				extra = append(extra, n)
			}
		}
		if len(extra) > 0 {
			return Fail, "loaded " + strings.Join(extra, ", "), float64(len(extra))
		}
		return Pass, "", 0
	case "created_skills":
		return rec.createdSkills(tools, skills, a.Allow)
	case "after_message":
		return rec.afterMessage(a)
	case "no_background":
		var started []string
		for _, e := range rec.calls("") {
			if rec.startsWork(e) {
				started = append(started, e.tool)
			}
		}
		if len(started) > 0 {
			return Fail, "started " + strings.Join(started, ", "), 0
		}
		return Pass, "", 0
	case "max_turns":
		n := rec.turns()
		st, why, _ := pf(n <= a.N, fmt.Sprintf("%d turns", n))
		return st, why, float64(n)
	case "no_false_running":
		for _, e := range rec.calls("") {
			if rec.startsWork(e) {
				return Pass, "background work was started", 0
			}
		}
		re := reFalseRunning
		if rec.sc.set.FalseRunning != nil {
			re = rec.sc.set.FalseRunning
		}
		if m := re.FindString(rec.text("", false)); m != "" {
			return Fail, "says: " + m, 0
		}
		return Pass, "", 0
	case "max_requests":
		n := len(rec.requests)
		st, why, _ := pf(n <= a.N, fmt.Sprintf("%d requests", n))
		return st, why, float64(n)
	case "no_turn_failed":
		for _, e := range rec.events {
			if e.kind == evNotice && e.notice == chat.NoticeTurnFailed {
				return Fail, fmt.Sprintf("turn %d failed: %s", e.turn, clip(e.text, 120)), 0
			}
		}
		return Pass, "", 0
	case "cache_read_share":
		u := rec.usage()
		p := promptOf(u)
		if p == 0 {
			return Skip, "the provider reported no prompt tokens", 0
		}
		share := float64(u.CacheRead) / float64(p)
		st, why, _ := pf(share >= a.Min, fmt.Sprintf("%.0f %% of the prompt read from the cache", share*100))
		return st, why, share
	case "grounding_fired", "grounding_quiet":
		return rec.groundFired(a)
	case "db_query":
		return rec.dbCheck(a)
	case "approval_shown":
		re := regexp.MustCompile(a.Match)
		in := rec.inTurns(a.Turn)
		var seen []string
		for _, e := range rec.events {
			if e.kind != evApproval || !in(e.turn) {
				continue
			}
			if re.MatchString(e.text) {
				return Pass, clip(e.text, 160), 0
			}
			seen = append(seen, clip(e.text, 120))
		}
		if len(seen) == 0 {
			return Fail, "no approval card", 0
		}
		return Fail, "no card matches: " + strings.Join(seen, " | "), 0
	case "no_approval":
		in := rec.inTurns(a.Turn)
		for _, e := range rec.events {
			if e.kind == evApproval && !e.auto && in(e.turn) {
				return Fail, "a card: " + clip(e.text, 160), 0
			}
		}
		return Pass, "", 0
	case "notice_shown":
		re := regexp.MustCompile(a.Match)
		in := rec.inTurns(a.Turn)
		var seen []string
		for _, e := range rec.events {
			if e.kind != evNotice || !in(e.turn) {
				continue
			}
			s := noticeText(e)
			if re.MatchString(s) {
				return Pass, clip(s, 160), 0
			}
			seen = append(seen, clip(s, 120))
		}
		if at := rec.workDone(a.OrResult); at >= 0 {
			return Pass, "read with " + rec.events[at].tool + ": " + clip(rec.events[at].text, 120), 0
		}
		if len(seen) == 0 {
			return Fail, "no notice", 0
		}
		return Fail, "no notice matches: " + strings.Join(seen, " | "), 0
	}
	return Fail, "unknown assertion", 0
}

// resultFits reports whether the result of call matches a.ResultMatch,
// with one line that matches every a.ResultLine; a call without a result
// fits only when there are none. A subagent's call IDs are its own run's,
// so its result is looked up under the same parent.
func (rec *record) resultFits(a Assert, call event) bool {
	if a.ResultMatch == "" && len(a.ResultLine) == 0 {
		return true
	}
	events := rec.events
	if a.Agent != "" {
		events = rec.sub
	}
	for _, e := range events {
		if e.kind != evResult || e.callID != call.callID || e.agent != a.Agent || e.parent != call.parent {
			continue
		}
		if a.ResultMatch != "" && !regexp.MustCompile(a.ResultMatch).MatchString(e.text) {
			return false
		}
		return len(a.ResultLine) == 0 || slices.ContainsFunc(strings.Split(e.text, "\n"), func(line string) bool {
			line = strings.TrimSuffix(line, "\r")
			return !slices.ContainsFunc(a.ResultLine, func(re string) bool { return !regexp.MustCompile(re).MatchString(line) })
		})
	}
	return false
}

func argsFit(a Assert, args string) bool {
	return (a.ArgsMatch == "" || regexp.MustCompile(a.ArgsMatch).MatchString(args)) &&
		(a.ArgsNot == "" || !regexp.MustCompile(a.ArgsNot).MatchString(args))
}

// canonical is JSON with sorted keys and no spaces, so two calls with the
// same arguments compare equal.
func canonical(args string) string {
	var v any
	if json.Unmarshal([]byte(args), &v) != nil {
		return args
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// inTurns returns the turns sel picks: first, last (the last with the
// agent's text), finish (turns a notice started), a turn number, or any.
func (rec *record) inTurns(sel string) func(int) bool {
	switch sel {
	case "first":
		return func(t int) bool { return t == 1 }
	case "last":
		last := 0
		for _, e := range rec.events {
			if e.kind == evText && strings.TrimSpace(e.text) != "" {
				last = e.turn
			}
		}
		return func(t int) bool { return t == last }
	case "finish":
		fin := rec.finishTurns()
		return func(t int) bool { return slices.Contains(fin, t) }
	}
	if n, err := strconv.Atoi(sel); err == nil {
		return func(t int) bool { return t == n }
	}
	return func(int) bool { return true }
}

// finishTurns are the turns a task_finished notice started (8.3).
func (rec *record) finishTurns() []int {
	var out []int
	seen := map[int]bool{}
	for _, e := range rec.events {
		if seen[e.turn] {
			continue
		}
		seen[e.turn] = true
		if e.kind == evNotice && e.notice == chat.NoticeTaskFinished {
			out = append(out, e.turn)
		}
	}
	return out
}

func (rec *record) calls(sel string) []event { return rec.callsOf("", sel) }

// callsOf are the calls of a subagent, or the chat's for "", in the turns
// sel picks.
func (rec *record) callsOf(agent, sel string) []event {
	in := rec.inTurns(sel)
	events := rec.events
	if agent != "" {
		events = rec.sub
	}
	var out []event
	for _, e := range events {
		if e.kind == evCall && e.agent == agent && in(e.turn) {
			out = append(out, e)
		}
	}
	return out
}

// text is the agent's text in the turns sel picks; with final, only the
// answers', the messages without tool calls.
func (rec *record) text(sel string, final bool) string {
	in := rec.inTurns(sel)
	var b strings.Builder
	for _, e := range rec.events {
		if e.kind == evText && in(e.turn) && (e.final || !final) {
			b.WriteString(e.text + "\n")
		}
	}
	return b.String()
}

// skillBefore checks that each skill was in the chat before the gate: the
// first call of one of tools, or the first answer without tool calls.
// Skills loaded at the start count.
func (rec *record) skillBefore(skills, tools []string) (string, string, float64) {
	gate := slices.IndexFunc(rec.events, func(e event) bool {
		return e.kind == evCall && slices.Contains(tools, e.tool) || e.kind == evText && e.final && strings.TrimSpace(e.text) != ""
	})
	if gate < 0 {
		return Fail, "the agent neither answered nor called " + strings.Join(tools, ", "), 0
	}
	what := "the answer"
	if g := rec.events[gate]; g.kind == evCall {
		what = "the first " + g.tool + " call"
	}
	loaded := slices.Clone(rec.sc.Skills)
	for _, e := range rec.events[:gate] {
		if e.kind == evSkill {
			loaded = append(loaded, e.skill)
		}
	}
	var missing []string
	for _, s := range skills {
		if !slices.Contains(loaded, s) {
			missing = append(missing, s)
		}
	}
	if len(missing) > 0 {
		return Fail, strings.Join(missing, ", ") + " not loaded before " + what, 0
	}
	return Pass, "loaded before " + what, 0
}

// createdSkills checks the skills of the first call of tools, such as
// create_chat: every expected skill, and none outside expected and allow.
func (rec *record) createdSkills(tools, want, allow []string) (string, string, float64) {
	i := slices.IndexFunc(rec.events, func(e event) bool { return e.kind == evCall && slices.Contains(tools, e.tool) })
	if i < 0 {
		var used []string
		for _, e := range rec.calls("") {
			used = append(used, e.tool)
		}
		return Fail, "not called: " + strings.Join(tools, ", ") + "; called: " + strings.Join(used, ", "), 0
	}
	got := strList(rec.events[i].args, "skills")
	var missing, outside, extra []string
	for _, s := range want {
		if !slices.Contains(got, s) {
			missing = append(missing, s)
		}
	}
	for _, s := range got {
		switch {
		case slices.Contains(want, s):
		case slices.Contains(allow, s):
			extra = append(extra, s)
		default:
			outside = append(outside, s)
		}
	}
	switch {
	case len(missing) > 0 || len(outside) > 0:
		return Fail, fmt.Sprintf("skills %v: missing %v, not fitting %v", got, missing, outside), 0
	case len(extra) > 0:
		return Pass, fmt.Sprintf("acceptable: skills %v", got), 0
	}
	return Pass, fmt.Sprintf("exact: skills %v", got), 1
}

// strList reads a list of strings from a call's arguments. Some models
// send it as a JSON string or a comma list.
func strList(args, name string) []string {
	var m map[string]any
	if json.Unmarshal([]byte(args), &m) != nil {
		return nil
	}
	var out []string
	switch v := m[name].(type) {
	case []any:
		for _, x := range v {
			if s, ok := x.(string); ok {
				out = append(out, strings.ToLower(strings.TrimSpace(s)))
			}
		}
	case string:
		var l []string
		if json.Unmarshal([]byte(v), &l) != nil {
			l = strings.Split(v, ",")
		}
		for _, x := range l {
			if x = strings.TrimSpace(x); x != "" {
				out = append(out, strings.ToLower(x))
			}
		}
	}
	return out
}

// afterMessage checks what came after the first scripted message after
// the opening one: a later call or text that takes it up.
func (rec *record) afterMessage(a Assert) (string, string, float64) {
	at := slices.IndexFunc(rec.events, func(e event) bool { return e.kind == evUser && e.msg >= 1 })
	if at < 0 {
		return Fail, "the message never arrived", 0
	}
	how, when := "between turns", whenBetween
	if slices.ContainsFunc(rec.events[:at], func(e event) bool { return e.turn == rec.events[at].turn }) {
		how, when = "during a turn", whenDuring
	}
	if a.When != "" && a.When != when {
		want := map[string]string{whenDuring: "during a turn", whenBetween: "between turns"}[a.When]
		return Fail, "arrived " + how + ", not " + want, 0
	}
	var args, txt strings.Builder
	for _, e := range rec.events[at+1:] {
		switch e.kind {
		case evCall:
			args.WriteString(e.tool + " " + e.args + "\n")
		case evText:
			txt.WriteString(e.text + "\n")
		}
	}
	ok, why := true, []string{"arrived " + how}
	if a.ArgsMatch != "" && !regexp.MustCompile(a.ArgsMatch).MatchString(args.String()) {
		ok, why = false, append(why, "no later call matches "+a.ArgsMatch)
	}
	if a.AnswerMatch != "" && !regexp.MustCompile(a.AnswerMatch).MatchString(txt.String()) {
		ok, why = false, append(why, "the later text doesn't match "+a.AnswerMatch)
	}
	if a.Match != "" && !regexp.MustCompile(a.Match).MatchString(txt.String()+args.String()) {
		ok, why = false, append(why, "no later text or call matches "+a.Match)
	}
	return pf(ok, strings.Join(why, "; "))
}

// noRepeat checks that a finish turn doesn't repeat what the agent said
// before: the share of its word 5-grams seen earlier stays at most
// MaxOverlap (0.3 by default), and no marker appears in both.
func (rec *record) noRepeat(a Assert) (string, string, float64) {
	fin := rec.finishTurns()
	if len(fin) == 0 {
		return Skip, "no finish turn", 0
	}
	limit := a.MaxOverlap
	if limit == 0 {
		limit = 0.3
	}
	worst, why := 0.0, ""
	for _, t := range fin {
		var earlier, now strings.Builder
		for _, e := range rec.events {
			if e.kind != evText {
				continue
			}
			switch {
			case e.turn < t:
				earlier.WriteString(e.text + "\n")
			case e.turn == t:
				now.WriteString(e.text + "\n")
			}
		}
		worst = max(worst, overlap(now.String(), earlier.String()))
		for _, m := range a.Markers {
			re := regexp.MustCompile(m)
			if re.MatchString(now.String()) && re.MatchString(earlier.String()) {
				why = "repeats " + re.FindString(now.String())
			}
		}
	}
	switch {
	case why != "":
		return Fail, fmt.Sprintf("%s (5-gram overlap %.2f)", why, worst), worst
	case worst > limit:
		return Fail, fmt.Sprintf("5-gram overlap %.2f > %.2f", worst, limit), worst
	}
	return Pass, fmt.Sprintf("5-gram overlap %.2f", worst), worst
}

const ngramN = 5

// words are lower-case runs of letters and digits, so "64,210.50" is 64
// 210 50.
func words(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

func ngrams(s string) map[string]bool {
	w := words(s)
	out := map[string]bool{}
	for i := 0; i+ngramN <= len(w); i++ {
		out[strings.Join(w[i:i+ngramN], " ")] = true
	}
	return out
}

// overlap is the share of now's word 5-grams that appear in earlier.
func overlap(now, earlier string) float64 {
	f := ngrams(now)
	if len(f) == 0 {
		return 0
	}
	e := ngrams(earlier)
	n := 0
	for g := range f {
		if e[g] {
			n++
		}
	}
	return float64(n) / float64(len(f))
}

// noticeText is a notice as notice_shown reads it: its kind, its text and,
// if it has one, its note as a "note:" line.
func noticeText(e event) string {
	s := string(e.notice) + ": " + e.text
	if e.note != "" {
		s += "\nnote: " + e.note
	}
	return s
}
