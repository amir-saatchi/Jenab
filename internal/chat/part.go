package chat

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/amir-saatchi/jenab/internal/id"
)

// PartKind is the type column of message_parts (SPEC 2.3).
type PartKind string

const (
	PartText       PartKind = "text"
	PartThinking   PartKind = "thinking"
	PartToolCall   PartKind = "tool_call"
	PartToolResult PartKind = "tool_result"
	PartImage      PartKind = "image"
	PartNotice     PartKind = "notice"
	PartApproval   PartKind = "approval"
	PartQuestion   PartKind = "question"
	PartQuote      PartKind = "quote"
)

// Part is one part of a message: Kind plus exactly one matching field (Q7).
// JSON, the generated TypeScript and the database stay plain this way.
type Part struct {
	Kind       PartKind    `json:"kind"`
	Text       *Text       `json:"text,omitempty"`
	Thinking   *Thinking   `json:"thinking,omitempty"`
	ToolCall   *ToolCall   `json:"tool_call,omitempty"`
	ToolResult *ToolResult `json:"tool_result,omitempty"`
	Image      *Image      `json:"image,omitempty"`
	Notice     *Notice     `json:"notice,omitempty"`
	Approval   *Approval   `json:"approval,omitempty"`
	Question   *Question   `json:"question,omitempty"`
	Quote      *Quote      `json:"quote,omitempty"`
}

// Text is text the model or the user wrote.
type Text struct {
	Text    string `json:"text"`
	Stopped bool   `json:"stopped,omitempty"` // cut off by Stop and kept (8.3)
}

// QuoteMax is the most a quote holds, in bytes: a longer passage is cut
// at a character before it (TASK-019).
const QuoteMax = 4000

// Quote is the passage of an earlier message a user message replies to
// (TASK-019): one per message, before its text. Text comes first in the
// JSON, as in Text, so the history search reads both the same way (2.3).
type Quote struct {
	Text    string     `json:"text"`
	Message id.Message `json:"message"` // the quoted message, in the same chat
	Turn    int        `json:"turn"`    // its turn
	Role    Role       `json:"role"`    // who wrote it: user or assistant
	Cut     bool       `json:"cut,omitempty"`
}

// Thinking is the model's thinking. It is sent back to the provider
// unchanged, signature included, before its tool calls (SPEC 3.8).
type Thinking struct {
	Text      string `json:"text"`
	Signature string `json:"signature,omitempty"`
	Redacted  string `json:"redacted,omitempty"` // a redacted block's opaque data; Text is empty then
}

// ToolCall is a call the model asked for.
type ToolCall struct {
	ID   string          `json:"id"`
	Name string          `json:"name"`
	Args json.RawMessage `json:"args"`
	// Extra is a provider's data for the call, sent back unchanged, such as
	// Gemini's extra_content with its thought signature (SPEC 3.8). It is raw
	// JSON kept as a string: encoding/json compacts and escapes a RawMessage,
	// and a string comes back byte for byte.
	Extra string `json:"extra,omitempty"`
	// Invalid is the arguments as the model sent them, when they were not
	// valid JSON. Args is then {}, so every API takes the call back. The
	// call is not run: its result tells the model what was wrong (SPEC 3.8).
	Invalid string `json:"invalid,omitempty"`
}

// ToolResult is a tool's answer to one call. A large output is stored in the
// bucket: Ref is its key and Text the preview (SPEC 3.7).
type ToolResult struct {
	CallID  string `json:"call_id"`
	Text    string `json:"text"`
	Ref     string `json:"ref,omitempty"`
	IsError bool   `json:"is_error,omitempty"` // also "cancelled by user" after Stop (8.3)
	// Outside: the call read rows of a table that holds data from outside
	// the project, as a page a pipeline saved. The model doesn't get it; the
	// approval level Auto asks because of it (8.8, TASK-093).
	Outside bool `json:"outside,omitempty"`
	// Series and Stub: once a newer result of the same series is in a
	// request, this one is sent as Stub, such as an older desktop
	// snapshot (8.10).
	Series string `json:"series,omitempty"`
	Stub   string `json:"stub,omitempty"`
}

// Image is an image stored in the bucket (4.7); the bytes are never in a part.
type Image struct {
	Ref  string `json:"ref"`
	MIME string `json:"mime"`
	Alt  string `json:"alt,omitempty"`
}

// NoticeKind says what a notice reports. Readers accept kinds they don't
// know, since later versions add more.
type NoticeKind string

const (
	NoticeTaskFinished  NoticeKind = "task_finished"  // starts a finish turn (8.3)
	NoticeRunFinished   NoticeKind = "run_finished"   // a scheduled run (3.1), or a task whose end starts no turn (8.3)
	NoticePageOpened    NoticeKind = "page_opened"    // the user opened a page or changed its filters (5.9)
	NoticeMemoryChanged NoticeKind = "memory_changed" // between cuts (3.6)
	NoticeApprovalLevel NoticeKind = "approval_level" // 8.8
	NoticeTurnUndone    NoticeKind = "turn_undone"    // Undo turn or Redo turn (2.6)
	NoticeEarlyStop     NoticeKind = "early_stop"     // a turn ended after a failed save (10)
	NoticeTurnFailed    NoticeKind = "turn_failed"    // a provider error stopped the turn; the card offers Retry (8.3)
	NoticeAnswerCut     NoticeKind = "answer_cut"     // the answer hit the output limit, was refused or was empty (8.3)
	NoticeSkillLoaded   NoticeKind = "skill_loaded"   // the chip; in the tool message, so the model doesn't read it (8.9)
	// NoticeSkillText is a loaded skill's text, right after its chip. It
	// is not shown; the request joins it to the call's result, until the
	// skill moves into block 1 (8.9).
	NoticeSkillText NoticeKind = "skill_text"
	// NoticeMigration is the chip of a migration the schema agent applied,
	// in the tool message, so the model doesn't read it; Details has its
	// steps for *View steps* (8.2).
	NoticeMigration NoticeKind = "migration"
	// NoticeMemoryUpdated is the chip of a memory edit, in the tool
	// message, so the model doesn't read it; Target and Change say what
	// its undo reverts (3.3).
	NoticeMemoryUpdated NoticeKind = "memory_updated"
	// NoticeMemoryRefreshed is the chip of a Refresh memory batch (3.5):
	// Edits are its edits, which its undo reverts together.
	NoticeMemoryRefreshed NoticeKind = "memory_refreshed"
	// NoticeCardOutside marks a turn whose history cards (3.6) show a turn
	// that read outside data: the turn counts as having read it too (8.8),
	// after a restart as well. Target is "rows" when it was read only from
	// the project's tables (ToolResult.Outside). A turn that first read a
	// notice from before it with Outside has it too, with "rows".
	// It is not shown, and the model never reads it.
	NoticeCardOutside NoticeKind = "card_outside"
	// NoticeRewound tells the model, in the last turn kept, that the user
	// took the later turns out of the chat and which of their changes to
	// the project stay (TASK-018). The chat shows the rewind's mark
	// instead.
	NoticeRewound NoticeKind = "rewound"
	// NoticeDesktopSaved is the chip of a desktop macro or recipe an agent
	// saved, in the tool message (8.11): Target is desktop:macro:<id> or
	// desktop:recipe:<id>, Change the save its Undo reverts, Details the
	// steps.
	NoticeDesktopSaved NoticeKind = "desktop_saved"
	// NoticeConfigSaved is the chip of a view or a page an agent saved, in
	// the tool message (P3-03): Target is view:<id> or page:<id>, Change
	// the write Undo turn reverts. A page's chip has Open.
	NoticeConfigSaved NoticeKind = "config_saved"
	// NoticeConfigDeleted is the chip of a view or a page an agent
	// deleted, as NoticeConfigSaved, with no Open.
	NoticeConfigDeleted NoticeKind = "config_deleted"
	// NoticeOpenPage is open_page's request to open a page for the user,
	// in the tool message (P3-03): Target is page:<id>, Details the
	// filter values as a JSON object, or "". The chip has Open.
	NoticeOpenPage NoticeKind = "open_page"
	// NoticeReminder is the app's reminder to the model before it answers,
	// such as to save a desktop task (8.11). The model reads it.
	NoticeReminder NoticeKind = "reminder"
)

// MemoryDiff is one section a Refresh memory batch changes (3.5): its
// target, such as memory:project/decisions, the section before and after
// ("" where it isn't there), and, once written, the change its undo
// reverts, as Notice.Change.
type MemoryDiff struct {
	Target string `json:"target"`
	Before string `json:"before"`
	After  string `json:"after"`
	Change string `json:"change,omitempty"`
}

// Notice is a short note from the app to the agent, shown in the chat.
type Notice struct {
	Kind  NoticeKind `json:"kind"`
	Text  string     `json:"text"`
	Skill string     `json:"skill,omitempty"` // skill_loaded and skill_text: the skill's name
	// Details are shown when the chip unfolds, such as a migration's steps.
	Details string `json:"details,omitempty"`
	// Target and Change are what a chip's undo reverts: a change-log
	// target, such as memory:user/preferences, and the change, a project
	// change ID or, for user memory, the entry in registry.db's log.
	Target string `json:"target,omitempty"`
	Change string `json:"change,omitempty"`
	// Dock: an open_page chip whose page docked in the chat at once
	// (SPEC 5.9); without it, the chip's Open docks it.
	Dock bool `json:"dock,omitempty"`
	// Edits are a memory_refreshed chip's edits.
	Edits []MemoryDiff `json:"edits,omitempty"`
	// Note is a memory chip's line under its text, such as that the edit
	// came from a chat that read web pages (3.3, 3.5). The model doesn't
	// get it.
	Note string `json:"note,omitempty"`
	// Outside: a run_finished or task_finished notice whose error can quote
	// data from outside the project, or a page_opened one with a filter
	// value picked from it. Approvals treat it as ToolResult.Outside
	// (TASK-093).
	Outside bool `json:"outside,omitempty"`
}

// Approval is an approval card (SPEC 8.8). Kind and Target name what is
// approved, as _jenab_approvals stores it: a host, a script's hash.
type Approval struct {
	ID     id.Approval `json:"id"`
	Kind   string      `json:"kind"` // host, migration, starlark, connection, mcp, command, memory
	Target string      `json:"target"`
	// Targets are all of them when one card asks for several, as for the
	// hosts of a pipeline (8.8); Target is the first. The answer covers
	// each, and each gets its own row in _jenab_approvals.
	Targets []string `json:"targets,omitempty"`
	// Text is the hash of the text that a kind such as DataHosts is asked
	// for. Also is what else the card asks for, of another kind: the answer
	// and its row in _jenab_approvals are for each.
	Text    string           `json:"text,omitempty"`
	Also    []ApprovalItem   `json:"also,omitempty"`
	Ask     string           `json:"ask"`           // what is asked
	Why     string           `json:"why,omitempty"` // one line from the agent
	Risk    string           `json:"risk"`
	Details string           `json:"details,omitempty"`
	Options []ApprovalOption `json:"options"` // e.g. "Allow for this project", "Deny"
	// Before and After are a memory edit's section (3.3); "" where it
	// isn't there.
	Before string `json:"before,omitempty"`
	After  string `json:"after,omitempty"`
	// Edits are a Refresh memory batch's sections, for its card (3.5).
	Edits []MemoryDiff `json:"edits,omitempty"`
	// The answer, once given.
	Answer Grant  `json:"answer,omitempty"`
	Note   string `json:"note,omitempty"` // a Deny note, or the message written instead
	// Instead: the user wrote a message instead of an answer. Answer is
	// GrantDeny, as the call isn't run, but it says nothing about a
	// DataHosts item, where a Deny would stop the pipeline's runs.
	Instead    bool       `json:"instead,omitempty"`
	By         id.Source  `json:"by,omitempty"` // "user", or "auto" for the Auto level
	AnsweredAt *time.Time `json:"answered_at,omitempty"`
	// Stopped: Stop or the project's close ended the wait, without an answer.
	Stopped bool `json:"stopped,omitempty"`
}

// DataHosts is the approval kind of a pipeline that takes websites from its
// data (6.7). The target is the pipeline's ID.
const DataHosts = "data_hosts"

// ApprovalItem is one thing that a card asks for.
type ApprovalItem struct {
	Kind   string `json:"kind"`
	Target string `json:"target"`
	Text   string `json:"text,omitempty"`
}

// AskTargets is how many targets a card's Ask names. With more it gives
// their number, and whatever shows the approval lists them (Listed).
const AskTargets = 8

// Listed are the targets to show beside Ask, as it doesn't name them; nil
// when it does.
func (a *Approval) Listed() []string {
	if len(a.Targets) > AskTargets {
		return a.Targets
	}
	return nil
}

// DataPipeline is the pipeline that the card asks for as DataHosts; "" when
// it doesn't.
func (a *Approval) DataPipeline() string {
	for _, it := range a.Items() {
		if it.Kind == DataHosts {
			return it.Target
		}
	}
	return ""
}

// Unanswered: the call isn't run, but the pipeline of a DataHosts item isn't
// denied either (Instead).
func (a *Approval) Unanswered() bool { return a.Instead && a.DataPipeline() != "" }

// Items are all that the card asks for.
func (a *Approval) Items() []ApprovalItem {
	var out []ApprovalItem
	for _, t := range a.All() {
		out = append(out, ApprovalItem{Kind: a.Kind, Target: t, Text: a.Text})
	}
	return append(out, a.Also...)
}

// All are the targets of Kind the card asks for: Targets, or Target alone.
func (a *Approval) All() []string {
	if len(a.Targets) > 0 {
		return a.Targets
	}
	return []string{a.Target}
}

// ApprovalOption is one button of an approval card.
type ApprovalOption struct {
	Label string `json:"label"`
	Grant Grant  `json:"grant"`
	// Group sorts a pick card's options (SPEC 8.10): OptionMatch for the
	// windows of the app the agent named, OptionOther for the rest; ""
	// when the agent named none.
	Group string `json:"group,omitempty"`
}

// Groups of pick options.
const (
	OptionMatch = "match"
	OptionOther = "other"
)

// Grant is what an approval option gives.
type Grant string

const (
	GrantOnce   Grant = "once"   // this call only
	GrantAlways Grant = "always" // kept for the project; the target isn't asked for again
	GrantDeny   Grant = "deny"
)

// GrantPick starts the grant of an option that picks one of several
// things, such as the window for desktop control (SPEC 8.10):
// "pick:<value>". A pick is for this call only, as Once is.
const GrantPick = "pick:"

// Picked is the value a pick grant carries.
func (g Grant) Picked() (string, bool) {
	v, ok := strings.CutPrefix(string(g), GrantPick)
	return v, ok && v != ""
}

// Option returns the card's option with grant g.
func (a *Approval) Option(g Grant) (ApprovalOption, bool) {
	for _, o := range a.Options {
		if o.Grant == g {
			return o, true
		}
	}
	return ApprovalOption{}, false
}

// Question is a question form from ask_user (SPEC 8.8).
type Question struct {
	Questions []QuestionItem `json:"questions"`
	// Answers maps a header to the picked labels or the Other text, once
	// answered. A message written instead goes in Note.
	Answers    map[string][]string `json:"answers,omitempty"`
	Note       string              `json:"note,omitempty"`
	AnsweredAt *time.Time          `json:"answered_at,omitempty"`
	Stopped    bool                `json:"stopped,omitempty"` // as for Approval
}

// QuestionItem is one question of a form.
type QuestionItem struct {
	Header   string   `json:"header"`
	Question string   `json:"question"`
	Options  []Option `json:"options"`
	Multi    bool     `json:"multi,omitempty"`
}

// Option is one choice; an Other field is always added by the UI.
type Option struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	Recommended bool   `json:"recommended,omitempty"`
}

// PartError says which part of a message is invalid.
type PartError struct {
	Index int
	Err   error
}

func (e *PartError) Error() string { return fmt.Sprintf("chat: part %d: %v", e.Index, e.Err) }
func (e *PartError) Unwrap() error { return e.Err }

// ErrInvalidPart is wrapped by every error from Part.Validate.
var ErrInvalidPart = errors.New("invalid part")

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrInvalidPart}, a...)...)
}

// Validate checks that exactly one field is set, that it matches Kind, and
// that the field itself is well formed.
func (p Part) Validate() error {
	set := map[PartKind]bool{
		PartText:       p.Text != nil,
		PartThinking:   p.Thinking != nil,
		PartToolCall:   p.ToolCall != nil,
		PartToolResult: p.ToolResult != nil,
		PartImage:      p.Image != nil,
		PartNotice:     p.Notice != nil,
		PartApproval:   p.Approval != nil,
		PartQuestion:   p.Question != nil,
		PartQuote:      p.Quote != nil,
	}
	if _, ok := set[p.Kind]; !ok {
		return invalid("unknown kind %q", p.Kind)
	}
	n := 0
	for _, s := range set {
		if s {
			n++
		}
	}
	if n != 1 || !set[p.Kind] {
		return invalid("kind %q needs exactly its own field set, %d fields are set", p.Kind, n)
	}
	switch p.Kind {
	case PartThinking:
		if p.Thinking.Redacted != "" && p.Thinking.Text != "" {
			return invalid("redacted thinking has text")
		}
	case PartToolCall:
		c := p.ToolCall
		if c.ID == "" || c.Name == "" {
			return invalid("tool call without an ID or name")
		}
		if !json.Valid(c.Args) {
			return invalid("tool call %s: arguments are not valid JSON", c.ID)
		}
		if c.Extra != "" && !json.Valid([]byte(c.Extra)) {
			return invalid("tool call %s: extra is not valid JSON", c.ID)
		}
	case PartToolResult:
		if p.ToolResult.CallID == "" {
			return invalid("tool result without a call ID")
		}
	case PartImage:
		if p.Image.Ref == "" || p.Image.MIME == "" {
			return invalid("image without a ref or MIME type")
		}
	case PartNotice:
		if p.Notice.Kind == "" || p.Notice.Text == "" {
			return invalid("notice without a kind or text")
		}
	case PartApproval:
		a := p.Approval
		return a.validate()
	case PartQuestion:
		return p.Question.validate()
	case PartQuote:
		q := p.Quote
		switch {
		case strings.TrimSpace(q.Text) == "":
			return invalid("quote without text")
		case len(q.Text) > QuoteMax:
			return invalid("quote of %d bytes, at most %d", len(q.Text), QuoteMax)
		case q.Message == "" || q.Turn < 1:
			return invalid("quote without its message and turn")
		case q.Role != RoleUser && q.Role != RoleAssistant:
			return invalid("quote of a %q message, want user or assistant", q.Role)
		}
	}
	return nil
}

// validate checks a card: 2 or more options with labels and different
// grants, one of them Deny, and an answer that is one of them.
func (a *Approval) validate() error {
	if a.ID == "" || a.Kind == "" || a.Target == "" || a.Ask == "" {
		return invalid("approval without an ID, kind, target or ask")
	}
	if len(a.Targets) > 0 && (a.Targets[0] != a.Target || slices.Contains(a.Targets, "")) {
		return invalid("approval %s: its targets don't start with its target, or one is empty", a.ID)
	}
	if slices.ContainsFunc(a.Also, func(i ApprovalItem) bool { return i.Kind == "" || i.Target == "" }) {
		return invalid("approval %s also asks for something without a kind or target", a.ID)
	}
	if len(a.Options) < 2 {
		return invalid("approval %s has %d options, needs at least 2", a.ID, len(a.Options))
	}
	seen := map[Grant]bool{}
	for _, o := range a.Options {
		if o.Label == "" {
			return invalid("approval %s has an option without a label", a.ID)
		}
		if _, pick := o.Grant.Picked(); !pick && o.Grant != GrantOnce && o.Grant != GrantAlways && o.Grant != GrantDeny {
			return invalid("approval %s: unknown grant %q", a.ID, o.Grant)
		}
		if _, pick := o.Grant.Picked(); o.Group != "" && (!pick || o.Group != OptionMatch && o.Group != OptionOther) {
			return invalid("approval %s: option %q has the group %q", a.ID, o.Label, o.Group)
		}
		if seen[o.Grant] {
			return invalid("approval %s has two %s options", a.ID, o.Grant)
		}
		seen[o.Grant] = true
	}
	if !seen[GrantDeny] {
		return invalid("approval %s has no deny option", a.ID)
	}
	if _, ok := a.Option(a.Answer); a.Answer != "" && !ok {
		return invalid("approval %s: the answer %q is not an option", a.ID, a.Answer)
	}
	return nil
}

// validate checks the ask_user shape: 1–4 questions with distinct headers,
// each with 2–4 options (SPEC 8.8).
func (q *Question) validate() error {
	if len(q.Questions) < 1 || len(q.Questions) > 4 {
		return invalid("%d questions, want 1 to 4", len(q.Questions))
	}
	seen := map[string]bool{}
	for _, it := range q.Questions {
		if it.Header == "" || it.Question == "" {
			return invalid("question without a header or text")
		}
		if seen[it.Header] {
			return invalid("header %q is used twice", it.Header)
		}
		seen[it.Header] = true
		if len(it.Options) < 2 || len(it.Options) > 4 {
			return invalid("question %q has %d options, want 2 to 4", it.Header, len(it.Options))
		}
		for _, o := range it.Options {
			if o.Label == "" {
				return invalid("question %q has an option without a label", it.Header)
			}
		}
	}
	return nil
}
