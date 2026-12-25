// Package tool is the tool layer (CODE-OUTLINE 6, SPEC 8.1): one Tool
// interface for every tool, the registry, previews and refs for large
// results (SPEC 3.7), and the Phase 1 tools.
package tool

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"golang.org/x/text/language"
	"golang.org/x/text/message"

	"github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/limit"
	"github.com/amir-saatchi/jenab/internal/pipeline"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/store"
	"github.com/amir-saatchi/jenab/internal/web"
)

// Tool is a built-in tool, and later an MCP tool or a subagent (Q11).
type Tool interface {
	Spec() Spec
	Run(ctx context.Context, call Call) (Result, error)
}

// Spec describes a tool to the model and to the orchestrator.
type Spec struct {
	Name        string
	Description string
	Schema      json.RawMessage // JSON Schema of the arguments
	Effects     Effects
	Timeout     time.Duration // 0 means DefaultTimeout
	Mother      bool          // only the Mother chat gets it (8.6)
	// Background: the tool can start work that goes on after the call
	// returns (8.3). The prompt rule for requests with several parts
	// comes with such a tool.
	Background bool
	// Areas are the parts of a project the tool works on. Block 1 names a
	// part only when a tool for it is registered (TASK-014).
	Areas Areas
	// Answers: the call can end the turn (TASK-033). The agent adds an
	// answer argument to the schema the model sees and takes it out
	// before Run; when every call of the message succeeds, the answer is
	// the turn's, without another request.
	Answers bool
	// When: the tool is in a chat's requests only while the project or
	// the chat has what it works on (TASK-033); 0 is always. The agent
	// decides at a cut and keeps the list until the next one (3.1); a
	// WhenTables tool also joins at the migration that makes the first
	// table (TASK-047).
	When When
	// On, if set, says whether the tool is turned on now, such as desktop
	// control by its setting (8.10). A tool that is off isn't offered or
	// run, and a skill that comes only with tools that are off is left
	// out of the skill list.
	On func() bool
	// UserTurns: the tool is only for turns the user started in a chat;
	// never in subagents, pipelines, scheduled runs or turns the app
	// started (8.10).
	UserTurns bool
	// Variant names the form of the tool offered now, for a tool whose
	// schema and description follow a setting, such as web_search with
	// or without the user's search provider (6.5); "" for a tool with one
	// form. Like a switch, a change applies at the next turn, with a cut:
	// the window keeps the form its cut offered (Frozen).
	Variant string
	// AtLimit: a call in the answer to the turn's last request still
	// runs. Only for a tool that keeps what the turn did, such as a
	// desktop save (8.11): it needs no further request, and the work
	// would be lost otherwise.
	AtLimit bool
	// Check is what a call's arguments are checked against, when that
	// isn't Schema; empty is Schema. It takes everything Schema does and
	// more, for a tool that reports what is wrong by path itself, such as
	// apply_migration. Only Run uses it: the model sees Schema.
	Check json.RawMessage
}

// IsOn reports whether the tool is turned on now (Spec.On).
func (s Spec) IsOn() bool { return s.On == nil || s.On() }

// Frozen is t with the Spec it has now, for a tool list kept until the
// next cut (3.1): a tool with a Variant keeps the form the cut offered.
// Run and Preflight are t's own, so a call is checked against the
// setting as it is when it runs. Other tools are returned as they are.
func Frozen(t Tool) Tool {
	s := t.Spec()
	if s.Variant == "" {
		return t
	}
	if pf, ok := t.(Preflighter); ok {
		return frozenPreflight{frozen{t, s}, pf}
	}
	return frozen{t, s}
}

type frozen struct {
	Tool
	spec Spec
}

func (f frozen) Spec() Spec { return f.spec }

type frozenPreflight struct {
	frozen
	pf Preflighter
}

func (f frozenPreflight) Preflight(ctx context.Context, call Call) (Needs, error) {
	return f.pf.Preflight(ctx, call)
}

// When is what a tool needs before it is offered.
type When uint

const (
	WhenTables    When = 1 << iota // the project has a table
	WhenChats                      // the project has another chat, besides the Mother chat
	WhenHistory                    // the chat has turns before its window, or the project another chat
	WhenBucket                     // the bucket has an object outside cache/
	WhenWorkspace                  // the project links a folder (8.5)
	WhenConfigs                    // the project has a saved view, page or pipeline
)

// Areas are parts of a project (1): its tables, pipelines and views.
type Areas uint

const (
	Tables Areas = 1 << iota
	Pipelines
	Views
)

// AreaNames are the areas' names, in their order.
var AreaNames = []string{"tables", "pipelines", "views"}

// DefaultTimeout bounds a tool call whose Spec sets none.
const DefaultTimeout = time.Minute

// Effects are what a tool does, so the orchestrator decides approvals and
// undo in one place (8.8).
type Effects uint

const (
	ReadsDB   Effects = 1 << iota // reads the project's data or chats
	WritesDB                      // changes the project's data
	Network                       // calls the internet
	Bucket                        // changes the bucket
	Workspace                     // reads the linked folder
	Memory                        // changes memory or session notes
	Schema                        // changes the schema
	AsksUser                      // waits for the user, so it has no timeout
	// Untrusted: the result is outside data (web pages, files, MCP
	// results); after one, the turn is marked (8.5, 8.7).
	Untrusted
	// NoUndo: the change is outside the app (MCP), so Undo turn skips it.
	NoUndo
)

var effectNames = []string{"reads_db", "writes_db", "network", "bucket", "workspace", "memory", "schema", "asks_user", "untrusted", "no_undo"}

func (e Effects) String() string {
	var out []string
	for i, n := range effectNames {
		if e&(1<<i) != 0 {
			out = append(out, n)
		}
	}
	return strings.Join(out, "|")
}

// Preflighter is optional. A tool whose needs depend on its arguments
// reports them before Run, such as fetch_page for its host.
type Preflighter interface {
	Preflight(ctx context.Context, call Call) (Needs, error)
}

// Needs are a call's effects and the approvals it asks for. The
// orchestrator drops approvals already given and applies the approval
// level (8.8).
type Needs struct {
	Effects   Effects
	Approvals []chat.Approval
	// Private is the host of the call's host approval when that host
	// reaches only private addresses (6.7): where its host card would ask
	// and the host isn't an exception, the private card the call asks
	// while it runs stands for both, so the user is asked once (8.8).
	Private string
}

// Call is one tool call and where it runs.
type Call struct {
	ID   string
	Args json.RawMessage
	Env  *Env
}

// Env is where a call runs.
type Env struct {
	Project *project.Project
	Chat    id.Chat
	Message id.Message // the assistant message with the call
	Turn    int        // the chat's turn
	// Run names a subagent run inside the turn, "" for the chat's own
	// loop: per-turn state, such as save_view's repair count, is kept
	// per run.
	Run      string
	Source   id.Source // "message:<id>", for created_by
	Priority limit.Priority
	// PreviewTokens is the largest result that enters the context whole
	// (tool_preview_tokens, SPEC 3.6).
	PreviewTokens int
	// PrivateHosts are the hosts that may reach private addresses: the
	// project's exceptions (6.7). Nil allows none.
	PrivateHosts web.HostCheck
	// FoldHost is the host whose host card was left to its private card
	// (Needs.Private): the call may reach it only at private addresses,
	// and the private card's answer is its host answer too. The agent
	// sets it; "" for none.
	FoldHost string
	// ChatStatus gives a chat's status for list_chats, such as "in a
	// turn"; nil or "" leaves it out. The agent sets it.
	ChatStatus func(id.Chat) string
	// Ask shows a question form in the chat and waits for the answer
	// (ask_user, 8.8). The agent sets it; nil where no one can answer,
	// such as in a subagent.
	Ask func(ctx context.Context, q chat.Question) (chat.Question, error)
	// Skill loads a skill into the chat, or reads one of its extra files
	// when file is set (load_skill, 8.9). The agent sets it.
	Skill func(ctx context.Context, name, file string) (Result, error)
	// Approve asks for an approval that a call finds it needs while it
	// runs, such as a migration the schema agent has tried (8.8). The
	// approval level applies as for a preflight's: the card comes back
	// answered, by the user or the level, with Answer GrantOnce when the
	// level doesn't ask. The agent sets it.
	Approve func(ctx context.Context, a chat.Approval) (chat.Approval, error)
	// Trusted reports whether the turn has read no data from outside since
	// the user's last message (8.8). The agent sets it; nil counts as no.
	Trusted func() bool
	// Progress shows what the call is doing in the chat's status and the
	// project's activity, such as a long migration (7.5); "" clears it.
	// The agent sets it; nil shows nothing.
	Progress func(text string)
	// Subagent runs a subagent on the chat's model (8.6). The agent sets
	// it; nil inside a subagent, which can't start another.
	Subagent func(ctx context.Context, s Subagent) (SubagentResult, error)
	// AtTurnEnd has f run when the turn ends, however it ends, such as a
	// desktop session's end (8.10). The agent sets it; nil where there is
	// no turn.
	AtTurnEnd func(f func())
	// BeforeAnswer has check run each time the model answers without a
	// tool call, until the turn ends. A check that returns a text gets it
	// to the model as a notice of kind, with one more request, such as
	// the reminder to save a desktop task (8.11, chat.NoticeReminder) or
	// the early-stop notice after a failed save (10, chat.NoticeEarlyStop).
	// The agent sets it; nil where there is no turn.
	BeforeAnswer func(kind chat.NoticeKind, check func() string)
	// DockPage asks whether open_page may dock its page next to the chat
	// now (SPEC 5.9): only for the chat shown, in its own turn, before the
	// turn read outside data, once a turn. The agent sets it for the
	// chat's own turns; nil, as in subagents and the turns the app starts,
	// leaves the page to its chip.
	DockPage func() bool
	// Tasks are the chat's background tasks (8.3). The agent sets it for a
	// chat's own turns; nil where no finish notice can come, such as in a
	// subagent.
	Tasks Tasks
	// Timing is when a pipeline runs by its schedule once it is saved as c,
	// from the scheduler (pipeline.Scheduler.Timing). Nil where there is
	// none: the results then say nothing of it.
	Timing func(c store.Config) pipeline.Timing
	// Model is the turn's model, "provider/id", for what a call records
	// of who made it.
	Model string
}

// Tasks are a chat's background tasks, as a call of its turn uses them
// (SPEC 8.3).
type Tasks interface {
	// Start starts t and has the chat get its finish notice when it ends,
	// also after a restart. At the chat's limit of background tasks it is
	// an *Error, and nothing starts. An error of t.Start is returned as it
	// is.
	Start(ctx context.Context, t Task) error
	// Asked says what the turn knows of a task before it is looked at:
	// waits, when an earlier call of the turn found it still running, so it
	// isn't looked at again; notice, when its finish notice is still to
	// come to this chat.
	Asked(ctx context.Context, taskID string) (waits, notice bool, err error)
	// Told notes what a call told the model about a task: that it runs, or
	// how it ended. Its finish notice is dropped once the model has
	// answered after reading the end.
	Told(taskID string, ended bool)
}

// Task is work that goes on after its call returned.
type Task struct {
	ID    string // its kind and ID, such as "run:<id>"
	Title string // for the user, such as "daily_btc"
	Start func() error
}

// TaskEnd is how a background task ended, for its finish notice.
type TaskEnd struct {
	Text    string // e.g. "run r_1 of daily_btc finished: success after 2s"
	Outside bool   // Text can quote data from outside the project
}

// Subagent is a run of its own inside a tool call (8.6): its messages
// stay in memory, its writes use the parent's source, and its transcript
// goes to the bucket when it ends.
type Subagent struct {
	Name   string   // what it is, such as "schema agent", for its transcript
	System string   // its instructions
	Skills []string // skills loaded from the start, after System (8.9)
	Task   string   // its first message
	Tools  []Tool   // its tools; a subagent tool is never among them
	// Done, if set, is asked after each request's tool calls; true ends
	// the run without another request, such as once a migration applied.
	Done func() bool
}

// SubagentResult is how a subagent ended.
type SubagentResult struct {
	Text     string // its last answer's text; "" when Done ended it
	Ref      string // its transcript in the bucket
	Requests int
	// Capped: it reached its request limit before it answered.
	Capped bool
	// Cut: its last answer was cut off by the output limit, so it ended
	// without the tool calls it was writing (3.8).
	Cut bool
}

// Result is what a tool returns. A tool that stores its own output, such
// as fetch_page, sets Ref and puts the preview in Text. Whole keeps a
// long Text whole instead of storing it with a preview, for text the
// model must read at once, such as a skill (8.9). A tool that previews a
// long Text its own way, such as query, sets Preview: Output stores Text
// as it stores any long one, and Preview(ref) enters the context.
// Notices are chips shown after the result, which the model doesn't
// read, such as an applied migration (8.2). A result with a Series is
// sent as its Stub once a newer result of the same series is in the
// request, such as an older desktop snapshot (8.10).
type Result struct {
	Text    string
	Ref     string
	Images  []chat.Image
	Whole   bool
	Preview func(ref string) string
	Notices []chat.Notice
	Series  string
	Stub    string
	// Change is the change-log entry the call wrote, if it wrote one:
	// insert's, as its notice-less result has no chip to carry it.
	Change id.Change
}

// Error is a mistake the model can fix, such as bad arguments, a missing
// object or a blocked URL (Q24). It goes back to the model as an error
// result; any other error is a system failure.
type Error struct {
	Msg string
	Err error
}

func (e *Error) Error() string { return e.Msg }
func (e *Error) Unwrap() error { return e.Err }

// ErrArgs is wrapped by the error for arguments that are not valid JSON or
// don't match the tool's schema. The agent counts such calls (SPEC 8.3).
var ErrArgs = errors.New("wrong arguments")

// Errorf returns an *Error.
func Errorf(format string, a ...any) *Error {
	err := fmt.Errorf(format, a...)
	return &Error{Msg: err.Error(), Err: errors.Unwrap(err)}
}

// Run runs t with its timeout. A timeout of the tool's own becomes an
// *Error the model sees; a cancelled ctx stays as it is. A tool that asks
// the user has no timeout: the form stays until the user answers or
// stops (8.8). Another's timeout stops while it waits for the user (Pause).
func Run(ctx context.Context, t Tool, call Call) (Result, error) {
	if t.Spec().Effects&AsksUser != 0 {
		return t.Run(ctx, call)
	}
	d := t.Spec().Timeout
	if d <= 0 {
		d = DefaultTimeout
	}
	tctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	c := &clock{left: d, since: time.Now()}
	c.outer, _ = ctx.Value(clockKey{}).(*clock)
	c.timer = time.AfterFunc(d, func() { cancel(errTimedOut) })
	defer c.timer.Stop()
	r, err := t.Run(context.WithValue(tctx, clockKey{}, c), call)
	if err != nil && ctx.Err() == nil && errors.Is(context.Cause(tctx), errTimedOut) {
		msg := fmt.Sprintf("%s timed out after %s", t.Spec().Name, d)
		if we := new(web.PageWaitError); errors.As(err, &we) {
			msg += ": " + we.Waited()
		}
		return Result{}, &Error{Msg: msg}
	}
	return r, err
}

var errTimedOut = fmt.Errorf("tool: timed out: %w", context.DeadlineExceeded)

// clock is a call's timeout, which stops while the call waits for the
// user.
type clock struct {
	outer *clock // the call this one runs in, such as a subagent's parent

	mu     sync.Mutex
	timer  *time.Timer
	left   time.Duration // before it fires, as of since
	since  time.Time
	pauses int
	fired  bool
}

type clockKey struct{}

// Pause stops the timeout of the tool call ctx belongs to, and of the
// calls it runs in, while it waits for the user, such as for an approval
// card a fetch asks for while it connects (8.8). The returned func starts
// them again. Outside a call it does nothing.
func Pause(ctx context.Context) (resume func()) {
	var cs []*clock
	for c, _ := ctx.Value(clockKey{}).(*clock); c != nil; c = c.outer {
		c.mu.Lock()
		if c.pauses == 0 && !c.fired {
			if c.timer.Stop() {
				c.left -= time.Since(c.since)
			} else {
				c.fired = true
			}
		}
		c.pauses++
		c.mu.Unlock()
		cs = append(cs, c)
	}
	return sync.OnceFunc(func() {
		for _, c := range cs {
			c.mu.Lock()
			if c.pauses--; c.pauses == 0 && !c.fired {
				c.since = time.Now()
				c.timer.Reset(c.left)
			}
			c.mu.Unlock()
		}
	})
}

// Func makes a tool from a function (Q27). The arguments are checked
// against s.Schema and decoded into A; wrong ones are an *Error. It panics
// if the schema doesn't compile, which is a bug.
func Func[A any](s Spec, fn func(ctx context.Context, env *Env, args A) (Result, error)) Tool {
	return &funcTool[A]{spec: s, schema: compile(s), fn: fn}
}

type funcTool[A any] struct {
	spec   Spec
	schema *jsonschema.Schema
	fn     func(ctx context.Context, env *Env, args A) (Result, error)
}

func (t *funcTool[A]) Spec() Spec { return t.spec }

func (t *funcTool[A]) Run(ctx context.Context, call Call) (Result, error) {
	a, err := decodeArgs[A](t.schema, call.Args)
	if err != nil {
		return Result{}, err
	}
	return t.fn(ctx, call.Env, a)
}

func compile(s Spec) *jsonschema.Schema {
	raw := s.Schema
	if len(s.Check) > 0 {
		raw = s.Check
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		panic(fmt.Sprintf("tool %s: schema: %v", s.Name, err))
	}
	c := jsonschema.NewCompiler()
	url := "tool:" + s.Name
	if err := c.AddResource(url, doc); err != nil {
		panic(fmt.Sprintf("tool %s: schema: %v", s.Name, err))
	}
	return c.MustCompile(url)
}

// decodeArgs checks raw against the schema and decodes it. No arguments
// are an empty object.
func decodeArgs[A any](sch *jsonschema.Schema, raw json.RawMessage) (A, error) {
	var a A
	if len(bytes.TrimSpace(raw)) == 0 {
		raw = json.RawMessage("{}")
	}
	v, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return a, &Error{Msg: fmt.Sprintf("the arguments are not valid JSON: %v", err), Err: ErrArgs}
	}
	if err := sch.Validate(v); err != nil {
		return a, &Error{Msg: "wrong arguments:" + schemaErrors(err), Err: errors.Join(ErrArgs, err)}
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return a, &Error{Msg: fmt.Sprintf("wrong arguments: %v", err), Err: errors.Join(ErrArgs, err)}
	}
	return a, nil
}

// schemaErrors lists a validation error's causes, one per line, without
// the schema's URL.
func schemaErrors(err error) string {
	var ve *jsonschema.ValidationError
	if !errors.As(err, &ve) {
		return " " + err.Error()
	}
	var lines []string
	var walk func(*jsonschema.ValidationError)
	walk = func(e *jsonschema.ValidationError) {
		if len(e.Causes) == 0 {
			at := "/" + strings.Join(e.InstanceLocation, "/")
			lines = append(lines, fmt.Sprintf("\n- at %s: %s", at, e.ErrorKind.LocalizedString(printer)))
		}
		for _, c := range e.Causes {
			walk(c)
		}
	}
	walk(ve)
	return strings.Join(lines, "")
}

var printer = message.NewPrinter(language.English)

var namePattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

// Registry holds the tools by name.
type Registry struct {
	tools map[string]Tool
}

// NewRegistry returns an empty Registry.
func NewRegistry() *Registry { return &Registry{tools: map[string]Tool{}} }

// Add registers tools. It panics on a bad or repeated name, which is a bug.
func (r *Registry) Add(ts ...Tool) {
	for _, t := range ts {
		n := t.Spec().Name
		if !namePattern.MatchString(n) {
			panic("tool: bad name " + n)
		}
		if _, ok := r.tools[n]; ok {
			panic("tool: " + n + " is added twice")
		}
		r.tools[n] = t
	}
}

// Get returns the tool with that name.
func (r *Registry) Get(name string) (Tool, bool) {
	t, ok := r.tools[name]
	return t, ok
}

// For returns the tools a chat of kind k gets, by name. Only Mother gets
// the Mother tools.
func (r *Registry) For(k chat.Kind) []Tool {
	var out []Tool
	for _, n := range slices.Sorted(maps.Keys(r.tools)) {
		if t := r.tools[n]; !t.Spec().Mother || k == chat.KindMother {
			out = append(out, t)
		}
	}
	return out
}
