package scenario

import (
	"context"
	"fmt"
	"hash/fnv"
	"maps"
	"slices"
	"strings"

	"github.com/amir-saatchi/jenab/internal/agent"
	"github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/provider"
	"github.com/amir-saatchi/jenab/internal/store"
	"github.com/amir-saatchi/jenab/internal/view"
)

// Event kinds of a record, in the chat's order.
const (
	evUser     = "user"     // a user message's text
	evNotice   = "notice"   // a notice part, such as turn_failed
	evSkill    = "skill"    // the skill_loaded chip: a skill came into the chat
	evText     = "text"     // the agent's text
	evCall     = "call"     // a tool call
	evResult   = "result"   // a tool result
	evApproval = "approval" // an approval card, with its answer
)

// event is one part of the chat, as the checks read it.
type event struct {
	kind   string
	turn   int
	msg    int // for a user event: the scripted message's index, or -1
	text   string
	tool   string // calls and results
	args   string // calls: the arguments as JSON
	via    string // calls: the call as the model made it, when Options.Call mapped it (SPIKE-028)
	callID string
	err    bool // results: an error
	final  bool // text of an assistant message without tool calls
	notice chat.NoticeKind
	note   string // a notice's note, such as a memory chip's line
	auto   bool   // an approval card the Auto level answered
	skill  string
	agent  string // a subagent's name; "" for the chat
	parent string // a subagent's event: the chat's call that ran it
}

// record is what a run did: the chat's parts and the requests' traces.
type record struct {
	events   []event
	before   []event // with after_call, the events that it cut off
	requests []agent.RequestTrace
	reqTurn  []int // each request's turn
	// reqs are the requests as sent, beside requests, whose texts
	// Traces.List leaves out; an empty one where the trace let them go.
	reqs   []provider.Request
	checks []groundCheck
	// sub are the subagents' parts, read from their transcripts (8.6), in
	// the order of the calls that ran them.
	sub []event
	// subRequests and subUsage are the subagents' requests.
	subRequests int
	subUsage    chat.Usage
	// db are the answers of the db_query checks, by query and table regex.
	db map[string][]dbAnswer
	// broken are the saved views that fail validation at the end, with
	// their issues, for views_valid.
	broken map[string][]string
	// userMemory is user memory at the end, for the transcript, and
	// projectMemory the project's, for memory_contains.
	userMemory, projectMemory []store.MemorySection
	// cards are the history cards Go added to each turn's first request
	// (3.6), and window the text of the turns before it in that request,
	// without cards, for from_history.
	cards, window map[int]string
	// memoryTokens and notesTokens are the sizes at the end, as the caps
	// count them: user and project memory, and the chats' session notes
	// (3.3, 3.4).
	memoryTokens, notesTokens int
	// turnSecs are each turn's seconds, from its message to the chat's
	// next idle.
	turnSecs map[int]float64
	// undos are what the undo and redo messages did.
	undos []string
	// steps are what the step messages did (P3-13).
	steps []stepRecord
	// harness is the run's: jenab or plain, or "" for the app's.
	harness string
	sc      *Scenario
	// grounding is the run's number check (SPIKE-032); nil is off.
	grounding *GroundingSpec
}

// groundCheck is a verdict of the number check, with its turn and the
// index of the checked answer's request in the record.
type groundCheck struct {
	turn, request int
	agent.GroundingCheck
}

// record reads the chat and its traces once the run is over.
func (r *run) record(ctx context.Context, traces *agent.Traces, sent []sent) (*record, error) {
	proj, err := r.pm.Open(ctx, r.pid)
	if err != nil {
		return nil, err
	}
	defer proj.Release()
	// The chats under test in order; a chat's turns count on from the last
	// one's (new_chat).
	var ms []chat.Message
	base := map[id.Chat]int{}
	for _, c := range r.chats {
		cms, _, err := proj.Chats.Messages(ctx, c, 1, 0)
		if err != nil {
			return nil, err
		}
		base[c] = turnsIn(ms)
		for _, m := range cms {
			m.Turn += base[c]
			ms = append(ms, m)
		}
	}
	index := map[id.Message]int{}
	for _, s := range sent {
		index[s.id] = s.index
	}
	rec := &record{sc: r.sc, harness: r.harness, turnSecs: map[int]float64{}, undos: r.undos, steps: r.steps}
	for _, m := range ms {
		calls := slices.ContainsFunc(m.Parts, func(p chat.Part) bool { return p.ToolCall != nil })
		msg, scripted := index[m.ID]
		if !scripted {
			msg = -1
		}
		for _, p := range m.Parts {
			e := event{turn: m.Turn, msg: -1}
			switch {
			case p.Text != nil && m.Role == chat.RoleUser:
				e.kind, e.text, e.msg = evUser, p.Text.Text, msg
			case p.Text != nil && m.Role == chat.RoleAssistant:
				e.kind, e.text, e.final = evText, p.Text.Text, !calls
			case p.ToolCall != nil:
				e.kind, e.tool, e.args, e.callID = evCall, p.ToolCall.Name, string(p.ToolCall.Args), p.ToolCall.ID
				if f := r.opt.Call; f != nil {
					if n, a := f(e.tool, e.args); n != e.tool {
						e.via, e.tool, e.args = e.tool, n, a
					}
				}
			case p.ToolResult != nil:
				e.kind, e.text, e.callID, e.err = evResult, p.ToolResult.Text, p.ToolResult.CallID, p.ToolResult.IsError
				e.tool = rec.callTool(e.callID)
				if strings.HasPrefix(p.ToolResult.Ref, subagentDir) {
					if err := rec.readSub(ctx, proj, m.Turn, e.callID, p.ToolResult.Ref); err != nil {
						return nil, err
					}
				}
			case p.Approval != nil:
				e.kind, e.text, e.auto = evApproval, approvalText(p.Approval), p.Approval.By == id.SourceAuto
			case p.Notice != nil && p.Notice.Kind == chat.NoticeSkillText:
				continue // the skill's text, which the chip stands for
			case p.Notice != nil && p.Notice.Kind == chat.NoticeSkillLoaded:
				e.kind, e.text, e.skill = evSkill, p.Notice.Text, p.Notice.Skill
			case p.Notice != nil:
				e.kind, e.text, e.notice, e.note = evNotice, p.Notice.Text, p.Notice.Kind, p.Notice.Note
			default:
				continue
			}
			rec.events = append(rec.events, e)
		}
	}
	if rec.db, err = r.dbQueries(ctx, proj); err != nil {
		return nil, err
	}
	if slices.ContainsFunc(r.sc.Asserts, func(a Assert) bool { return a.Type == "views_valid" }) {
		if rec.broken, err = view.BrokenViews(ctx, proj.DB); err != nil {
			return nil, fmt.Errorf("views_valid: %w", err)
		}
	}
	if rec.userMemory, err = r.reg.UserMemory(ctx); err != nil {
		return nil, err
	}
	pm, err := proj.DB.Memory(ctx)
	if err != nil {
		return nil, err
	}
	rec.projectMemory = pm
	rec.memoryTokens = store.MemoryTokens(rec.userMemory) + store.MemoryTokens(pm)
	for _, c := range r.chats {
		n, err := proj.Chats.Notes(ctx, c)
		if err != nil {
			return nil, err
		}
		rec.notesTokens += (len(n.Content) + len(n.Summary) + 3) / 4
	}
	turnOf := map[int]int{}
	for _, e := range rec.events {
		if e.kind == evUser && e.msg >= 0 {
			turnOf[e.msg] = e.turn
		}
	}
	for _, s := range sent {
		if t, ok := turnOf[s.index]; ok && s.done > s.at {
			rec.turnSecs[t] += (s.done - s.at).Seconds()
		}
	}
	list := traces.List()
	rec.cards, rec.window = map[int]string{}, map[int]string{}
	for _, t := range slices.Backward(list) {
		if b, ok := base[t.Chat]; ok {
			full, ok := traces.Turn(agent.TraceKey{Project: t.Project, Chat: t.Chat, Turn: t.Turn})
			if ok && len(full.Requests) > 0 {
				rec.cards[b+t.Turn], rec.window[b+t.Turn] = splitCards(full.Requests[0].Req.Messages, t.Turn)
			}
			for i := range t.Requests {
				var q provider.Request
				if ok && i < len(full.Requests) {
					q = full.Requests[i].Req
				}
				rec.reqs = append(rec.reqs, q)
			}
			for _, c := range t.Checks {
				rec.checks = append(rec.checks, groundCheck{turn: b + t.Turn, request: len(rec.requests) + c.Request, GroundingCheck: c})
			}
			rec.requests = append(rec.requests, t.Requests...)
			for range t.Requests {
				rec.reqTurn = append(rec.reqTurn, b+t.Turn)
			}
		}
	}
	return rec, nil
}

// splitCards reads a turn's first request: the history cards on its
// user message, and the text of the turns before it, cards left out.
func splitCards(ms []chat.Message, turn int) (cards, window string) {
	before, now := agent.SplitTurn(ms, turn)
	var c, w []string
	for _, m := range now {
		if m.Role != chat.RoleUser {
			continue
		}
		for _, p := range m.Parts {
			if p.Text != nil && agent.IsHistoryCards(p.Text.Text) {
				c = append(c, p.Text.Text)
			}
		}
		break
	}
	for _, m := range before {
		for _, p := range m.Parts {
			switch {
			case p.Text != nil && !agent.IsHistoryCards(p.Text.Text):
				w = append(w, p.Text.Text)
			case p.ToolResult != nil:
				w = append(w, p.ToolResult.Text)
			}
		}
	}
	return strings.Join(c, "\n\n"), strings.Join(w, "\n")
}

// turnsIn is the last turn of ms.
func turnsIn(ms []chat.Message) int {
	n := 0
	for _, m := range ms {
		n = max(n, m.Turn)
	}
	return n
}

func (rec *record) callTool(callID string) string {
	for _, e := range slices.Backward(rec.events) {
		if e.kind == evCall && e.callID == callID {
			return e.tool
		}
	}
	return ""
}

func (rec *record) turns() int {
	n := 0
	for _, e := range rec.events {
		n = max(n, e.turn)
	}
	return n
}

// promptOf is a request's prompt size: the input, cached or not.
func promptOf(u chat.Usage) int { return u.Input + u.CacheRead + u.CacheWrite }

// usage is the requests' usage added up.
func (rec *record) usage() chat.Usage {
	var u chat.Usage
	for _, q := range rec.requests {
		u.Input += q.Usage.Input
		u.CacheRead += q.Usage.CacheRead
		u.CacheWrite += q.Usage.CacheWrite
		u.Output += q.Usage.Output
		u.ThinkingDropped += q.Usage.ThinkingDropped
	}
	return u
}

// breaks counts the places where earlier thinking was lost: a request
// that drops thinking and whose start (Prefix) or first dropped block
// isn't the one of the request before it. A stale block left out again
// in the next request, at the same place behind the same start, is the
// same break (TASK-047). A request whose texts the trace let go keeps
// the start of the one before it.
func (rec *record) breaks() int {
	n, prev, start := 0, "", ""
	for _, q := range rec.requests {
		if !q.Dropped {
			start = Prefix(q.Req)
		}
		key := ""
		if q.Usage.ThinkingDropped > 0 {
			if key = start + " " + q.Usage.ThinkingDropPath; key != prev {
				n++
			}
		}
		prev = key
	}
	return n
}

// Prefix is a hash of a request's system blocks and tool names: the
// start a provider caches. Two requests with the same Prefix differ only
// in their messages.
func Prefix(req provider.Request) string {
	h := fnv.New64a()
	for _, b := range req.System {
		h.Write([]byte(b.Text))
		h.Write([]byte{0})
	}
	h.Write([]byte{1})
	for _, t := range req.Tools {
		h.Write([]byte(t.Name))
		h.Write([]byte{0})
	}
	return fmt.Sprintf("%016x", h.Sum64())
}

// dropRequests counts the requests with a dropped thinking block.
func (rec *record) dropRequests() int {
	n := 0
	for _, q := range rec.requests {
		if q.Usage.ThinkingDropped > 0 {
			n++
		}
	}
	return n
}

func (rec *record) prompt() int {
	n := 0
	for _, q := range rec.requests {
		n += promptOf(q.Usage)
	}
	return n
}

func (rec *record) peak() int {
	n := 0
	for _, q := range rec.requests {
		n = max(n, promptOf(q.Usage))
	}
	return n
}

func (rec *record) output() int {
	n := 0
	for _, q := range rec.requests {
		n += q.Usage.Output
	}
	return n
}

// turnStats are each turn's requests, tokens and seconds.
func (rec *record) turnStats() []TurnStat {
	var out []TurnStat
	at := map[int]int{}
	for i, q := range rec.requests {
		n := rec.reqTurn[i]
		j, ok := at[n]
		if !ok {
			j = len(out)
			at[n] = j
			s := TurnStat{Turn: n, First: promptOf(q.Usage), Seconds: rec.turnSecs[n]}
			for _, b := range q.Blocks {
				s.Estimate += b.Tokens
				s.Blocks = append(s.Blocks, BlockStat{b.Name, b.Tokens})
			}
			out = append(out, s)
		}
		s := &out[j]
		s.Requests++
		s.Prompt += promptOf(q.Usage)
		s.CacheRead += q.Usage.CacheRead
		s.Output += q.Usage.Output
	}
	slices.SortFunc(out, func(a, b TurnStat) int { return a.Turn - b.Turn })
	return out
}

// failure is the last request's error when the run ended on one.
func (rec *record) failure() string {
	if len(rec.requests) == 0 {
		return ""
	}
	return rec.requests[len(rec.requests)-1].Err
}

// transcript is the chat as Markdown, for reading a run.
func (rec *record) transcript() string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n%s\n", rec.sc.ID, rec.sc.Title)
	if rec.sc.Why != "" {
		fmt.Fprintf(&b, "\nGood behaviour: %s\n", rec.sc.Why)
	}
	turn := 0
	carded := map[int]bool{}
	for _, e := range rec.events {
		if e.turn != turn {
			turn = e.turn
			fmt.Fprintf(&b, "\n## Turn %d\n", turn)
		}
		switch e.kind {
		case evUser:
			fmt.Fprintf(&b, "\n**User:** %s\n", e.text)
			if c := rec.cards[e.turn]; c != "" && !carded[e.turn] {
				carded[e.turn] = true
				fmt.Fprintf(&b, "\n> history cards:\n> %s\n", strings.ReplaceAll(clip(c, 1200), "\n", "\n> "))
			}
		case evText:
			if t := strings.TrimSpace(e.text); t != "" {
				fmt.Fprintf(&b, "\n**Agent:** %s\n", t)
			}
		case evCall:
			name := e.tool
			if e.via != "" {
				name = e.via + "→" + e.tool
			}
			fmt.Fprintf(&b, "\n> call %s %s\n", name, clip(e.args, 600))
			rec.subTranscript(&b, e.callID)
		case evApproval:
			fmt.Fprintf(&b, "\n> card %s\n", strings.ReplaceAll(clip(e.text, 1200), "\n", "\n> "))
		case evResult:
			mark := ""
			if e.err {
				mark = " (error)"
			}
			fmt.Fprintf(&b, "\n> result %s%s:\n> %s\n", e.tool, mark, strings.ReplaceAll(clip(e.text, 600), "\n", "\n> "))
		case evSkill, evNotice:
			if e.note != "" {
				fmt.Fprintf(&b, "\n*%s* (%s)\n", e.text, e.note)
			} else {
				fmt.Fprintf(&b, "\n*%s*\n", e.text)
			}
		}
	}
	rec.groundTranscript(&b)
	if len(rec.undos) > 0 {
		b.WriteString("\n## Undo\n\n")
		for _, u := range rec.undos {
			fmt.Fprintf(&b, "- %s\n", u)
		}
	}
	if len(rec.steps) > 0 {
		b.WriteString("\n## Steps\n")
		for _, st := range rec.steps {
			fmt.Fprintf(&b, "\n### Message %d: %s\n\n```\n%s```\n", st.Index, st.Kind, st.Text)
		}
	}
	if len(rec.db) > 0 {
		b.WriteString("\n## Database at the end\n")
		for _, a := range rec.sc.Asserts {
			if a.Type != "db_query" {
				continue
			}
			fmt.Fprintf(&b, "\n> %s\n", strings.ReplaceAll(strings.TrimSpace(a.Query), "\n", "\n> "))
			for _, d := range rec.db[dbKey(a)] {
				fmt.Fprintf(&b, "\n%s\n", d)
			}
		}
	}
	if len(rec.broken) > 0 {
		b.WriteString("\n## Broken views at the end\n\n")
		for _, vid := range slices.Sorted(maps.Keys(rec.broken)) {
			fmt.Fprintf(&b, "- %s: %s\n", vid, strings.Join(rec.broken[vid], "; "))
		}
	}
	head := false
	for _, m := range rec.userMemory {
		if m.Content == "" {
			continue
		}
		if !head {
			b.WriteString("\n## User memory at the end\n")
			head = true
		}
		fmt.Fprintf(&b, "\n%s: %s\n", m.Section, m.Content)
	}
	if rec.subRequests > 0 {
		u := rec.subUsage
		fmt.Fprintf(&b, "\nSubagent requests: %d (input %d, cache read %d, output %d)\n", rec.subRequests, u.Input, u.CacheRead, u.Output)
	}
	if len(rec.requests) > 0 {
		fmt.Fprintf(&b, "\n## Requests\n\n| # | input | cache read | cache write | output | stop | took | error |\n|---|---|---|---|---|---|---|---|\n")
		for i, q := range rec.requests {
			u := q.Usage
			fmt.Fprintf(&b, "| %d | %d | %d | %d | %d | %s | %.1f s | %s |\n", i+1, u.Input, u.CacheRead, u.CacheWrite, u.Output, q.Stop, q.Took.Seconds(), clip(q.Err, 120))
		}
	}
	return b.String()
}

// clip shortens s to n bytes at a rune boundary.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8Start(s[n]) {
		n--
	}
	return s[:n] + "…"
}

func utf8Start(b byte) bool { return b&0xC0 != 0x80 }
