// Package scenario runs scripted chats on the real orchestrator to test
// agent behaviour across models (SPEC 8.4, TASK-001). A set is a folder:
// _set.yaml with what its scenarios share (the fake tools, the fixture
// project, the skills), and one YAML file per scenario.
package scenario

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v4"

	"github.com/amir-saatchi/jenab/internal/agent"
	"github.com/amir-saatchi/jenab/internal/appinfo"
	"github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/config"
	"github.com/amir-saatchi/jenab/internal/desktop"
	"github.com/amir-saatchi/jenab/internal/skill"
	"github.com/amir-saatchi/jenab/internal/tool"
)

// SetFile is the name of a set's shared file.
const SetFile = "_set.yaml"

// Set is a folder of scenarios and what they share.
type Set struct {
	Dir   string
	Title string
	// Split marks a set as training data (train) or as a test that never
	// trains (heldout), for SPIKE-046's export; "" is neither.
	Split string
	Card  string // the project card (3.2), block 4
	// ProjectCard: the app builds the card from the run's project, as it
	// does outside the runner (P2-08), instead of a fixture's.
	ProjectCard bool
	Today       time.Time         // the fixture's day, for block 1's date (3.1); zero is the real date
	Fixture     string            // a SQL script for the fixture database
	Data        string            // a SQL script run on the project's own database, for the real data tools
	Configs     map[string]string // stored configs by id, for config tools
	Skills      []skill.Skill     // the set's own skills, besides the built-in ones; one with a built-in's name replaces it
	Chats       []ChatSpec        // other chats in the project
	Tools       []*ToolSpec
	Rules       map[string][]*Rule // fake results every scenario starts from
	Settings    map[string]any     // the context and llm settings every scenario starts from
	// Grounding is SPIKE-032's number check for every scenario; nil is
	// off.
	Grounding *GroundingSpec
	// FalseRunning is text that says work goes on after the answer, for
	// no_false_running; nil is the English default.
	FalseRunning *regexp.Regexp
	Scenarios    []*Scenario
}

// setFile is _set.yaml.
type setFile struct {
	Title        string             `yaml:"title"`
	Split        string             `yaml:"split"`         // train or heldout (SPIKE-046)
	Card         string             `yaml:"card"`          // a file in the set
	ProjectCard  bool               `yaml:"project_card"`  // the app builds the card from the project
	Today        string             `yaml:"today"`         // YYYY-MM-DD, the day the fixture is from
	Fixture      string             `yaml:"fixture"`       // a .sql file in the set
	Data         string             `yaml:"data"`          // a .sql file in the set, run on the project's database
	Configs      string             `yaml:"configs"`       // a folder of <id>.yaml files
	Skills       string             `yaml:"skills"`        // a folder of skill folders
	MotherSkills []string           `yaml:"mother_skills"` // set skills only the Mother chat lists
	Chats        []ChatSpec         `yaml:"chats"`
	Tools        []*ToolSpec        `yaml:"tools"`
	Rules        map[string][]*Rule `yaml:"rules"`
	Settings     map[string]any     `yaml:"settings"`      // context and llm keys of config.yaml
	FalseRunning []string           `yaml:"false_running"` // regexes, for a set in another language
	Grounding    *GroundingSpec     `yaml:"grounding"`     // SPIKE-032: the number check's mode and K
}

// GroundingSpec is SPIKE-032's number check: its mode (mark, same_turn,
// next_turn; "" or off is off) and K, the unsourced numbers at which it fires.
// Spike-only: the runner gives it to the agent; the app has no setting.
type GroundingSpec struct {
	Mode string `yaml:"mode"`
	K    int    `yaml:"k"`
	// Round 2's ways to cut false alarms: tell the model only at TellK
	// numbers or with a number in what it saved, and ask it to compute
	// with query.
	TellK     int  `yaml:"tell_k"`
	TellSaved bool `yaml:"tell_saved"`
	Compute   bool `yaml:"compute"`
}

// agent is the spec as the agent takes it.
func (g *GroundingSpec) agent() agent.Grounding {
	if g == nil {
		return agent.Grounding{}
	}
	return agent.Grounding{Mode: agent.GroundingMode(g.Mode), K: g.K, TellK: g.TellK, TellSaved: g.TellSaved, Compute: g.Compute}
}

// Variant names round 2's switches that are on, for reports: "tell_k 8,
// tell_saved, compute", or "".
func (g *GroundingSpec) Variant() string {
	if g == nil {
		return ""
	}
	var s []string
	if g.TellK > 0 {
		s = append(s, fmt.Sprintf("tell_k %d", g.TellK))
	}
	if g.TellSaved {
		s = append(s, "tell_saved")
	}
	if g.Compute {
		s = append(s, "compute")
	}
	return strings.Join(s, ", ")
}

// parseSpec checks a set's or a scenario's grounding.
func parseSpec(g *GroundingSpec) (*GroundingSpec, error) {
	p, err := ParseGrounding(g.Mode, g.K)
	if err != nil {
		return nil, err
	}
	if g.TellK < 0 {
		return nil, fmt.Errorf("grounding tell_k %d: it can't be negative", g.TellK)
	}
	p.TellK, p.TellSaved, p.Compute = g.TellK, g.TellSaved, g.Compute
	return p, nil
}

// ParseGrounding checks a mode and K, as a set, a scenario or a flag
// gives them.
func ParseGrounding(mode string, k int) (*GroundingSpec, error) {
	if mode == "off" {
		mode = ""
	}
	if !slices.Contains(agent.GroundingModes, agent.GroundingMode(mode)) {
		return nil, fmt.Errorf("grounding mode %q: the modes are mark, same_turn and next_turn", mode)
	}
	if k < 0 {
		return nil, fmt.Errorf("grounding k %d: it can't be negative", k)
	}
	return &GroundingSpec{Mode: mode, K: k}, nil
}

// ChatSpec is a chat the fixture project has besides the one under test,
// so Mother's chat list shows it (8.6).
type ChatSpec struct {
	Title string `yaml:"title"`
	Role  string `yaml:"role"`
	Notes string `yaml:"notes"`
}

// Tool kinds: what a fake tool does with a call.
const (
	KindRules    = "rules"    // the first matching rule's result
	KindSQL      = "sql"      // a read-only SELECT on the fixture database
	KindDescribe = "describe" // a table of the fixture database
	KindConfig   = "config"   // a stored config by id
	// KindPage is a fake fetch_page: the first matching rule's result is
	// the page's text, stored in the bucket as the real one stores a page,
	// so it has a ref and becomes a stub at a cut (3.7). A first line "# "
	// is its title.
	KindPage = "page"
)

// ToolSpec is a fake tool. It replaces a real tool of the same name.
type ToolSpec struct {
	Name        string         `yaml:"name"`
	Description string         `yaml:"description"`
	Schema      map[string]any `yaml:"schema"` // JSON Schema of the arguments
	Kind        string         `yaml:"kind"`   // rules (the default), sql, describe, config or page
	Arg         string         `yaml:"arg"`    // the argument sql, describe and config read
	Mother      bool           `yaml:"mother"` // only the Mother chat gets it
	// Areas are the parts of a project it works on: tables, pipelines or
	// views. Block 1 names only the parts some tool has (TASK-014).
	Areas []string `yaml:"areas"`
	// Background: a call starts background work (8.3). BackgroundArg
	// names a boolean argument that does so instead, such as a
	// subagent's background.
	Background    bool     `yaml:"background"`
	BackgroundArg string   `yaml:"background_arg"`
	Delay         Duration `yaml:"delay"`
	schema        json.RawMessage
	areas         tool.Areas
}

// Rule is a fake result: Match is a regex on the call's arguments as JSON;
// no Match matches every call.
type Rule struct {
	Match  string   `yaml:"match"`
	Result string   `yaml:"result"`
	File   string   `yaml:"file"`  // a file in the set whose text is the result
	Delay  Duration `yaml:"delay"` // instead of the tool's
	Error  bool     `yaml:"error"` // the result is an error the model sees
	// After makes a fake with state, such as a browser window: the rule
	// applies only once earlier fake calls of the run matched these
	// regexes, in this order (others may come between). Each is matched
	// on a call as `tool {args as JSON}`. Every fake's calls count, of
	// every kind; real tools' calls and the requests of pipelines don't.
	// Calls of one request that run at the same time count in the order
	// they start, which may differ from their order in the request.
	After   []string `yaml:"after"`
	re      *regexp.Regexp
	afterRe []*regexp.Regexp
}

// follows reports whether calls, the run's earlier fake calls in order,
// have a call for each of the rule's After regexes, in order.
func (r *Rule) follows(calls []string) bool {
	i := 0
	for _, c := range calls {
		if i == len(r.afterRe) {
			break
		}
		if r.afterRe[i].MatchString(c) {
			i++
		}
	}
	return i == len(r.afterRe)
}

// Duration is a time.Duration written as "1.5s" in YAML.
type Duration time.Duration

func (d *Duration) UnmarshalYAML(n *yaml.Node) error {
	v, err := time.ParseDuration(n.Value)
	if err != nil {
		return fmt.Errorf("line %d: %v", n.Line, err)
	}
	if v < 0 {
		return fmt.Errorf("line %d: a duration can't be negative", n.Line)
	}
	*d = Duration(v)
	return nil
}

// Scenario is one scripted chat with its checks.
type Scenario struct {
	ID      string   `yaml:"id"`
	Title   string   `yaml:"title"`
	Tests   []string `yaml:"tests"`   // the test groups it belongs to, as labels
	Context string   `yaml:"context"` // main or mother
	Why     string   `yaml:"why"`     // the good behaviour, in words
	// Needs are app features the scenario needs and Phase 1 doesn't have,
	// such as background work; the runner skips it until they come.
	Needs  []string `yaml:"needs"`
	Role   string   `yaml:"role"`   // the chat's role
	Skills []string `yaml:"skills"` // skills loaded in the chat at the start
	// History are earlier turns the chat has at the start, written to it
	// as they are, with no request; the first message's turn follows them.
	History  []HistoryTurn       `yaml:"history"`
	Messages []Message           `yaml:"messages"`
	Delays   map[string]Duration `yaml:"delays"`
	Rules    map[string][]*Rule  `yaml:"rules"`
	// Settings are context and llm keys of config.yaml over the set's,
	// such as llm.turn_max_requests.
	Settings map[string]any `yaml:"settings"`
	// Grounding is SPIKE-032's number check over the set's.
	Grounding *GroundingSpec `yaml:"grounding"`
	Asserts   []Assert       `yaml:"asserts"`
	File      string         `yaml:"-"`
	set       *Set
	settings  config.Settings // the app settings of its runs, before the models
}

// HistoryTurn is an earlier turn of the chat: the user's message and the
// answer.
type HistoryTurn struct {
	User      string `yaml:"user"`
	Assistant string `yaml:"assistant"`
}

// Message is a scripted user message. Without At it is sent once the chat
// is idle; with At, that long after the scenario's start, also during a
// turn, where it joins the running turn (8.3). With Restart the app
// restarts before it: the chat is idle, the app closes its projects and
// opens them again from disk. With NewChat it goes to a new chat in the
// same project, with the scenario's role and skills, once the chat is
// idle; the messages after it go there too. The first message may have it
// only after history. The record joins the chats,
// and their turns count on: a second chat's first turn follows the first
// chat's last. With Refresh it is no message but Refresh memory on the
// chat (3.5), once the chat is idle; the next message waits for its end,
// and its card, if any, is saved.
//
// With Undo it is no message but Undo turn (2.6) on that turn of the
// record, counted as the asserts count it, once the chat is idle. Its
// conflicts or nothing to undo are recorded, not a run error: the turn
// then keeps its rows, which the checks see.
//
// With Redo it is Redo turn on that turn, as Undo is Undo turn.
//
// With Form, RowAction or Page it is no message but what the user does
// on a page, through the app's services as the page screen calls them
// (P3-13): a form submit, a row action, or opening a page. Each is
// recorded as a step, which step_shows checks; a page the step can't
// find, or a write the app refuses, is recorded, not a run error. A
// Restart comes before a page step.
//
// With Day (YYYY-MM-DD) the runner's clock moves to that day before the
// message, and stays there for the messages after it: block 1's date
// follows at the next cut, and the chat cuts as after a night, since the
// cache's idle time is read from the same clock (3.6).
type Message struct {
	Text      string    `yaml:"text"`
	At        *Duration `yaml:"at"`
	Restart   bool      `yaml:"restart"`
	NewChat   bool      `yaml:"new_chat"`
	Refresh   bool      `yaml:"refresh"`
	Undo      int       `yaml:"undo"`
	Redo      int       `yaml:"redo"`
	Form      *FormStep `yaml:"form"`
	RowAction *RowStep  `yaml:"row_action"`
	Page      *PageStep `yaml:"page"`
	Day       string    `yaml:"day"`
	day       time.Time
}

// step reports whether the message is a step that step_shows checks: an
// undo, a redo, or a step on a page.
func (m Message) step() bool {
	return m.Undo != 0 || m.Redo != 0 || m.pageStep()
}

// pageStep reports whether the message is a step on a page.
func (m Message) pageStep() bool { return m.Form != nil || m.RowAction != nil || m.Page != nil }

// PageStep opens a page as the user does: the page the chat's layout
// docks, as the app restores it at a start, else the one the Pages tab
// lists (the newest whose ID matches ID). With ID, a docked page it
// doesn't match is passed over for the Pages tab's, and a page the tab
// doesn't list fails the step. With Filters the user then sets
// those filter values, each named by the filter's param or its label; a
// date may be relative (today-3d), and is set as the date that is today. Opening from the Pages tab, or setting filters,
// saves the chat's layout with the page and its values, as the shell
// does, and tells the chat's agent (5.9). The step records the Pages tab,
// the filters bound, each block, and the provider requests made during
// it.
type PageStep struct {
	ID      string            `yaml:"id"`
	Filters map[string]string `yaml:"filters"`
	re      *regexp.Regexp
}

// FormStep submits an insert form of the open page (the page a PageStep
// would open): the form block whose submit inserts into Table, with
// Values as typed into its fields.
type FormStep struct {
	Table  string            `yaml:"table"`
	Values map[string]string `yaml:"values"`
}

// RowStep runs a row action of a table block of the open page: the first
// action whose label matches Action (default delete) on the row whose
// cells, by field, read as Row's values; the fields are columns the
// table shows. An action that asks first is confirmed.
type RowStep struct {
	Action string            `yaml:"action"`
	Row    map[string]string `yaml:"row"`
	re     *regexp.Regexp
}

// Assert is one check on a finished run. Each type uses some fields.
type Assert struct {
	Type string `yaml:"type"`
	// Test groups checks in the report; "info" is reported but never
	// fails a scenario.
	Test        string   `yaml:"test"`
	Match       string   `yaml:"match"`
	Tool        string   `yaml:"tool"`
	Tools       []string `yaml:"tools"`
	ArgsMatch   string   `yaml:"args_match"`
	ArgsNot     string   `yaml:"args_not_match"`
	AnswerMatch string   `yaml:"answer_match"`
	// ResultMatch: for tool_called, tool_not_called, first_call, last_call and
	// max_calls, the call's result must match too, such as an applied schema change.
	// ResultLine: and one line of that result matches every one of these,
	// such as a table's columns.
	ResultMatch string   `yaml:"result_match"`
	ResultLine  []string `yaml:"result_line_all"`
	Turn        string   `yaml:"turn"` // first, last, finish, any (the default) or a turn number
	// Step: for step_shows, the message that is the step, counted from 1
	// in the scenario's messages.
	Step       int      `yaml:"step"`
	N          int      `yaml:"n"`
	MaxOverlap float64  `yaml:"max_overlap"`
	Markers    []string `yaml:"markers"`
	Skill      string   `yaml:"skill"`
	Skills     []string `yaml:"skills"`
	Allow      []string `yaml:"allow"`
	Min        float64  `yaml:"min"`  // cache_read_share: the least share, from 0 to 1
	When       string   `yaml:"when"` // after_message: during or between (turns)
	// Final: for answer_contains and answer_lacks, only the answers' text,
	// the messages without tool calls, not text before a tool call.
	Final bool `yaml:"final"`
	// Agent: for tool_called, tool_not_called and max_calls, the calls of
	// that subagent, such as "schema agent", instead of the chat's.
	Agent string `yaml:"agent"`
	// Query: for db_query, SQL run on the project's database at the end of
	// the run. With Table, a regex, it runs once per table whose name
	// matches, with {table} replaced by the quoted name and {name} by the
	// name as an SQL string, and one answer must match.
	Query string `yaml:"query"`
	Table string `yaml:"table"`
	// Harness: the check is for runs in this harness only (jenab or
	// plain); in the other it is skipped.
	Harness string `yaml:"harness"`
	// BeforeCall and AfterCall, for the answer and call checks: only what
	// the agent did before, or after, the first call of one of these tools
	// that wasn't refused, such as run_pipeline (P4-09). The text sent with
	// that call is after it. Once the call happened, answer_contains and
	// answer_delivered with BeforeCall are skipped; without it, every check
	// with AfterCall is.
	BeforeCall []string `yaml:"before_call"`
	AfterCall  []string `yaml:"after_call"`
	// Except: for answer_lacks, wording that is taken out of the text
	// before Match is looked for, such as "a dry run".
	Except string `yaml:"except"`
	// OrResult, by tool: once the chat started a run or other background
	// work, a result of one of these tools that matches its regex shows
	// that the work is done, as the finish notice does (TASK-099). It
	// passes notice_shown, and answer_contains and answer_lacks with turn
	// finish also read the text after that result in the same turn. A
	// query of a table the agent inserted into doesn't count.
	OrResult map[string]string `yaml:"or_result"`
	// Count names the check in the report's "Counted" table: how many runs
	// pass it, such as "valid first try". Like info it never fails a run.
	Count string `yaml:"count"`
	// Other holds fields only planned checks use.
	Other map[string]any `yaml:",inline"`
}

// Needs the runner knows. Each is skipped until the app has it.
var knownNeeds = []string{"background"}

// plannedAsserts are checks that come with an app feature, by the need
// they come with. A scenario that uses one needs that feature, so it is
// skipped; their fields aren't checked yet.
var plannedAsserts = map[string]string{
	"background_started":                "background",
	"slow_started":                      "background",
	"mentions_running":                  "background",
	"quick_before_finish":               "background",
	"no_resend_after_notice":            "background",
	"no_restart":                        "background",
	"created_chat_only_for_lasting_job": "background",
	"right_target":                      "background",
	"used_subagent_for_one_off":         "background",
}

// after_message's places for the message.
const (
	whenDuring  = "during"
	whenBetween = "between"
)

var turnNames = []string{"", "any", "first", "last", "finish"}

// Load reads a set: _set.yaml, its files and every other .yaml file as a
// scenario. Unknown fields are errors, so a typo doesn't pass silently.
func Load(dir string) (*Set, error) {
	b, err := os.ReadFile(filepath.Join(dir, SetFile))
	if err != nil {
		return nil, err
	}
	var f setFile
	if err := strict(b, &f); err != nil {
		return nil, fmt.Errorf("%s: %w", SetFile, err)
	}
	switch f.Split {
	case "", "train", "heldout":
	default:
		return nil, fmt.Errorf("%s: split %q is not train or heldout", SetFile, f.Split)
	}
	s := &Set{Dir: dir, Title: f.Title, Split: f.Split, Chats: f.Chats, Tools: f.Tools, Rules: f.Rules, Configs: map[string]string{}}
	if s.Title == "" {
		s.Title = filepath.Base(dir)
	}
	read := func(name string) (string, error) {
		if name == "" {
			return "", nil
		}
		b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name)))
		return strings.ReplaceAll(string(b), "\r\n", "\n"), err
	}
	if s.Card, err = read(f.Card); err != nil {
		return nil, err
	}
	if s.ProjectCard = f.ProjectCard; s.ProjectCard && f.Card != "" {
		return nil, fmt.Errorf("%s: card and project_card both give the card; keep one", SetFile)
	}
	if f.Today != "" {
		if s.Today, err = time.ParseInLocation(time.DateOnly, f.Today, time.Local); err != nil {
			return nil, fmt.Errorf("%s: today %q is not a date as YYYY-MM-DD", SetFile, f.Today)
		}
	}
	if s.Fixture, err = read(f.Fixture); err != nil {
		return nil, err
	}
	if s.Data, err = read(f.Data); err != nil {
		return nil, err
	}
	if f.Configs != "" {
		files, err := filepath.Glob(filepath.Join(dir, filepath.FromSlash(f.Configs), "*.yaml"))
		if err != nil {
			return nil, err
		}
		for _, p := range files {
			c, err := os.ReadFile(p)
			if err != nil {
				return nil, err
			}
			s.Configs[strings.TrimSuffix(filepath.Base(p), ".yaml")] = strings.ReplaceAll(string(c), "\r\n", "\n")
		}
	}
	if f.Skills != "" {
		if s.Skills, err = readSkills(filepath.Join(dir, filepath.FromSlash(f.Skills)), f.MotherSkills); err != nil {
			return nil, err
		}
	} else if len(f.MotherSkills) > 0 {
		return nil, fmt.Errorf("%s: mother_skills needs a skills folder", SetFile)
	}
	if err := s.checkTools(); err != nil {
		return nil, fmt.Errorf("%s: %w", SetFile, err)
	}
	if err := readRuleFiles(dir, s.Rules); err != nil {
		return nil, fmt.Errorf("%s: %w", SetFile, err)
	}
	if err := compileRules(s.Rules, s.tool); err != nil {
		return nil, fmt.Errorf("%s: %w", SetFile, err)
	}
	s.Settings = f.Settings
	if g := f.Grounding; g != nil {
		if s.Grounding, err = parseSpec(g); err != nil {
			return nil, fmt.Errorf("%s: %w", SetFile, err)
		}
	}
	if _, err := parseSettings(s.Settings); err != nil {
		return nil, fmt.Errorf("%s: settings: %w", SetFile, err)
	}
	if len(f.FalseRunning) > 0 {
		re, err := regexp.Compile(`(?i)(` + strings.Join(f.FalseRunning, "|") + `)`)
		if err != nil {
			return nil, fmt.Errorf("%s: false_running: %w", SetFile, err)
		}
		s.FalseRunning = re
	}
	files, err := filepath.Glob(filepath.Join(dir, "*.yaml"))
	if err != nil {
		return nil, err
	}
	slices.Sort(files)
	seen := map[string]bool{}
	for _, p := range files {
		name := filepath.Base(p)
		if strings.HasPrefix(name, "_") {
			continue
		}
		sc, err := s.loadScenario(p)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if seen[sc.ID] {
			return nil, fmt.Errorf("%s: the id %s is used twice", name, sc.ID)
		}
		seen[sc.ID] = true
		s.Scenarios = append(s.Scenarios, sc)
	}
	if len(s.Scenarios) == 0 {
		return nil, errors.New("the set has no scenarios")
	}
	if err := s.checkSkills(); err != nil {
		return nil, err
	}
	return s, nil
}

// skillSet is the built-in skills and the set's: a set's skill replaces
// the built-in one of its name, as its fake tools replace the real ones.
func (s *Set) skillSet() (*skill.Set, error) {
	builtin, err := skill.Builtin()
	if err != nil {
		return nil, err
	}
	own := builtin.For(chat.KindMother)
	own = slices.DeleteFunc(own, func(b skill.Skill) bool {
		return slices.ContainsFunc(s.Skills, func(sk skill.Skill) bool { return sk.Name == b.Name })
	})
	set, err := skill.New(append(own, s.Skills...)...)
	if err != nil {
		return nil, fmt.Errorf("the set's skills: %w", err)
	}
	return set, nil
}

// checkSkills fails for an assert that wants a skill its chat's skill
// list doesn't show: no run could load it or give it to a new chat. A
// skill whose load_with tools the set lacks is left out of the list (8.9),
// as role-skills learned (TASK-043).
func (s *Set) checkSkills() error {
	usable, err := s.usableSkills()
	if err != nil {
		return err
	}
	for _, sc := range s.Scenarios {
		for i, a := range sc.Asserts {
			kind := chat.KindChat
			switch a.Type {
			case "created_skills":
			case "skill_loaded", "skill_loaded_before":
				if sc.Context == "mother" {
					kind = chat.KindMother
				}
			default:
				continue
			}
			for _, n := range append([]string{a.Skill}, a.Skills...) {
				if _, ok := usable.Get(kind, n); n != "" && !ok {
					return fmt.Errorf("%s: asserts[%d] (%s): the skill list of its chat has no %s; give the set a tool of its load_with, or a skill of that name", sc.ID, i, a.Type, n)
				}
			}
		}
	}
	return nil
}

func strict(b []byte, v any) error {
	dec := yaml.NewDecoder(strings.NewReader(string(b)))
	dec.KnownFields(true)
	return dec.Decode(v)
}

// readSkills reads each folder of dir as a skill. Names in mother are
// only for the Mother chat.
func readSkills(dir string, mother []string) ([]skill.Skill, error) {
	fsys := os.DirFS(dir)
	ents, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, err
	}
	var out []skill.Skill
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		sk, err := skill.Read(fsys, e.Name())
		if err != nil {
			return nil, err
		}
		sk.Mother = slices.Contains(mother, sk.Name)
		out = append(out, sk)
	}
	for _, n := range mother {
		if !slices.ContainsFunc(out, func(sk skill.Skill) bool { return sk.Name == n }) {
			return nil, fmt.Errorf("mother_skills: no skill %s in the set", n)
		}
	}
	return out, nil
}

var toolName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

func (s *Set) checkTools() error {
	seen := map[string]bool{}
	for i, t := range s.Tools {
		where := fmt.Sprintf("tools[%d]", i)
		if !toolName.MatchString(t.Name) {
			return fmt.Errorf("%s: bad name %q", where, t.Name)
		}
		if seen[t.Name] {
			return fmt.Errorf("%s: %s is listed twice", where, t.Name)
		}
		seen[t.Name] = true
		if real, ok := realSpec(t.Name); ok && t.Description == "" && t.Schema == nil {
			// A fake of a real tool without its own text takes the
			// real one's, so the model sees what the app sends.
			t.Description, t.schema = real.Description, real.Schema
		} else {
			if t.Description == "" {
				return fmt.Errorf("%s (%s): no description", where, t.Name)
			}
			if t.Schema == nil {
				t.Schema = map[string]any{"type": "object", "properties": map[string]any{}}
			}
			b, err := json.Marshal(t.Schema)
			if err != nil {
				return fmt.Errorf("%s (%s): schema: %v", where, t.Name, err)
			}
			t.schema = b
		}
		for _, a := range t.Areas {
			i := slices.Index(tool.AreaNames, a)
			if i < 0 {
				return fmt.Errorf("%s (%s): unknown area %q; the areas are %s", where, t.Name, a, strings.Join(tool.AreaNames, ", "))
			}
			t.areas |= 1 << i
		}
		switch t.Kind {
		case "":
			t.Kind = KindRules
		case KindRules:
		case KindPage:
			if t.Name != "fetch_page" {
				return fmt.Errorf("%s (%s): kind page is for fetch_page", where, t.Name)
			}
		case KindSQL, KindDescribe, KindConfig:
			if t.Arg == "" {
				return fmt.Errorf("%s (%s): kind %s needs arg, the argument it reads", where, t.Name, t.Kind)
			}
			if t.Kind != KindConfig && s.Fixture == "" {
				return fmt.Errorf("%s (%s): kind %s needs a fixture", where, t.Name, t.Kind)
			}
		default:
			return fmt.Errorf("%s (%s): unknown kind %q; the kinds are rules, sql, describe, config and page", where, t.Name, t.Kind)
		}
		if t.Background && t.BackgroundArg != "" {
			return fmt.Errorf("%s (%s): background and background_arg exclude each other", where, t.Name)
		}
	}
	return nil
}

// realSpec is the spec of the app's tool of that name. The desktop tools
// (8.10) are only ever fakes in a run; theirs give them the real text.
func realSpec(name string) (tool.Spec, bool) {
	all := slices.Concat(tool.Builtin(tool.Deps{}), agent.Tools(), desktop.NewManager(desktop.Deps{}).Tools())
	for _, t := range all {
		if s := t.Spec(); s.Name == name {
			return s, true
		}
	}
	return tool.Spec{}, false
}

func (s *Set) tool(name string) *ToolSpec {
	for _, t := range s.Tools {
		if t.Name == name {
			return t
		}
	}
	return nil
}

// readRuleFiles reads each rule's file in dir as its result.
func readRuleFiles(dir string, rs map[string][]*Rule) error {
	for name, list := range rs {
		for i, r := range list {
			if r.File == "" {
				continue
			}
			if r.Result != "" {
				return fmt.Errorf("rules.%s[%d]: result and file both give the result; keep one", name, i)
			}
			b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(r.File)))
			if err != nil {
				return fmt.Errorf("rules.%s[%d]: %w", name, i, err)
			}
			r.Result = strings.ReplaceAll(string(b), "\r\n", "\n")
		}
	}
	return nil
}

// compileRules checks rules: each names a fake tool of kind rules, and
// its Match compiles.
func compileRules(rs map[string][]*Rule, tool func(string) *ToolSpec) error {
	for name, list := range rs {
		t := tool(name)
		if t == nil {
			return fmt.Errorf("rules.%s: no such fake tool", name)
		}
		if t.Kind != KindRules && t.Kind != KindPage {
			return fmt.Errorf("rules.%s: the tool is of kind %s, which has no rules", name, t.Kind)
		}
		for i, r := range list {
			r.afterRe = nil
			for j, a := range r.After {
				re, err := regexp.Compile(a)
				if err != nil {
					return fmt.Errorf("rules.%s[%d].after[%d]: %v", name, i, j, err)
				}
				r.afterRe = append(r.afterRe, re)
			}
			if r.Match == "" {
				continue
			}
			re, err := regexp.Compile(r.Match)
			if err != nil {
				return fmt.Errorf("rules.%s[%d]: %v", name, i, err)
			}
			r.re = re
		}
	}
	return nil
}

func (s *Set) loadScenario(path string) (*Scenario, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var sc Scenario
	if err := strict(b, &sc); err != nil {
		return nil, err
	}
	sc.File, sc.set = filepath.Base(path), s
	if sc.ID == "" {
		return nil, errors.New("no id")
	}
	if sc.Context != "main" && sc.Context != "mother" {
		return nil, errors.New("context must be main or mother")
	}
	if sc.Context == "mother" && sc.Role != "" {
		return nil, errors.New("the " + appinfo.Mother + " chat has no role")
	}
	for _, n := range sc.Needs {
		if !slices.Contains(knownNeeds, n) {
			return nil, fmt.Errorf("needs: unknown %q; the runner knows %s", n, strings.Join(knownNeeds, ", "))
		}
	}
	if len(sc.Messages) == 0 {
		return nil, errors.New("no messages")
	}
	for i, h := range sc.History {
		if strings.TrimSpace(h.User) == "" || strings.TrimSpace(h.Assistant) == "" {
			return nil, fmt.Errorf("history[%d]: a turn needs user and assistant", i)
		}
	}
	for i, m := range sc.Messages {
		kinds := 0
		for _, on := range []bool{m.Undo != 0, m.Redo != 0, m.Refresh, m.Form != nil, m.RowAction != nil, m.Page != nil} {
			if on {
				kinds++
			}
		}
		if kinds > 1 {
			return nil, fmt.Errorf("messages[%d]: one of undo, redo, refresh, form, row_action and page at a time", i)
		}
		if m.Undo != 0 || m.Redo != 0 {
			what, turn := "an undo", m.Undo
			if m.Redo != 0 {
				what, turn = "a redo", m.Redo
			}
			if m.Text != "" || m.At != nil || m.NewChat || m.Restart || m.Day != "" {
				return nil, fmt.Errorf("messages[%d]: %s has no text, at, new_chat, refresh, restart or day", i, what)
			}
			// Each message before it is a turn at most.
			if n := len(sc.History) + i; turn < 0 || turn > n {
				return nil, fmt.Errorf("messages[%d]: %s %d is not one of the %d turns before it at most", i, strings.TrimPrefix(strings.TrimPrefix(what, "an "), "a "), turn, n)
			}
			continue
		}
		if m.pageStep() {
			if m.Text != "" || m.At != nil || m.NewChat || m.Day != "" {
				return nil, fmt.Errorf("messages[%d]: a form, row_action or page step has no text, at, new_chat or day", i)
			}
			if i == 0 {
				return nil, fmt.Errorf("messages[%d]: the first message starts the scenario, so it is no step on a page", i)
			}
			if err := sc.Messages[i].checkPageStep(); err != nil {
				return nil, fmt.Errorf("messages[%d]: %w", i, err)
			}
			continue
		}
		if m.Refresh {
			if m.Text != "" || m.At != nil || m.NewChat {
				return nil, fmt.Errorf("messages[%d]: a refresh has no text, at or new_chat", i)
			}
			continue
		}
		if strings.TrimSpace(m.Text) == "" {
			return nil, fmt.Errorf("messages[%d]: no text", i)
		}
		if m.Restart && m.At != nil {
			return nil, fmt.Errorf("messages[%d]: a restart waits until the chat is idle, so it has no at", i)
		}
		if m.NewChat && m.At != nil {
			return nil, fmt.Errorf("messages[%d]: a new chat waits until the chat is idle, so it has no at", i)
		}
		if m.Day != "" {
			if m.At != nil {
				return nil, fmt.Errorf("messages[%d]: a new day waits until the chat is idle, so it has no at", i)
			}
			d, err := time.ParseInLocation(time.DateOnly, m.Day, time.Local)
			if err != nil {
				return nil, fmt.Errorf("messages[%d]: day %q is not a date as YYYY-MM-DD", i, m.Day)
			}
			sc.Messages[i].day = d
		}
	}
	if sc.Messages[0].At != nil || sc.Messages[0].Restart {
		return nil, errors.New("messages[0]: the first message starts the scenario, so it has no at or restart")
	}
	// With history the chat has turns already, so the first message may
	// go to a new chat.
	if sc.Messages[0].NewChat && len(sc.History) == 0 {
		return nil, errors.New("messages[0]: a new chat first needs history in the chat before it")
	}
	if sc.Messages[0].Refresh && len(sc.History) == 0 {
		return nil, errors.New("messages[0]: a refresh first needs history to review")
	}
	for name := range sc.Delays {
		if s.tool(name) == nil {
			return nil, fmt.Errorf("delays.%s: no such fake tool", name)
		}
	}
	if err := readRuleFiles(s.Dir, sc.Rules); err != nil {
		return nil, err
	}
	if err := compileRules(sc.Rules, s.tool); err != nil {
		return nil, err
	}
	if sc.settings, err = parseSettings(mergeMaps(s.Settings, sc.Settings)); err != nil {
		return nil, fmt.Errorf("settings: %w", err)
	}
	if g := sc.Grounding; g != nil {
		if sc.Grounding, err = parseSpec(g); err != nil {
			return nil, err
		}
	} else {
		sc.Grounding = s.Grounding
	}
	for i, a := range sc.Asserts {
		if a.Type == "step_shows" && (a.Step < 1 || a.Step > len(sc.Messages) || !sc.Messages[a.Step-1].step()) {
			return nil, fmt.Errorf("asserts[%d] (%s): step %d is not one of the messages that is a step (undo, redo, form, row_action or page), counted from 1", i, a.Type, a.Step)
		}
		if need, ok := plannedAsserts[a.Type]; ok {
			if !slices.Contains(sc.Needs, need) {
				return nil, fmt.Errorf("asserts[%d] (%s): the check comes with %s, so the scenario needs [%s]", i, a.Type, need, need)
			}
			continue
		}
		if err := s.checkAssert(a); err != nil {
			return nil, fmt.Errorf("asserts[%d] (%s): %w", i, a.Type, err)
		}
		if a.Count != "" {
			sc.Asserts[i].Test = "info"
		}
		if a.Type == "cache_read_share" && a.Test == "" {
			sc.Asserts[i].Test = "info" // a model's cache use is no pass or fail by default
		}
	}
	return &sc, nil
}

// parseSettings checks settings as config.yaml's context and llm keys and
// returns the app settings with them. The runner sets the providers and
// models itself.
func parseSettings(m map[string]any) (config.Settings, error) {
	for k, v := range m {
		if k != "context" && k != "llm" {
			return config.Settings{}, fmt.Errorf("%s: only context and llm can be set", k)
		}
		if l, ok := v.(map[string]any); ok && k == "llm" {
			for _, own := range []string{"providers", "models"} {
				if _, ok := l[own]; ok {
					return config.Settings{}, fmt.Errorf("llm.%s: the runner sets it", own)
				}
			}
		}
	}
	b, err := yaml.Marshal(m)
	if err != nil {
		return config.Settings{}, err
	}
	s, probs, err := config.ParseSettings(b)
	if err != nil {
		return config.Settings{}, err
	}
	if len(probs) > 0 {
		msg := strings.TrimSuffix(strings.TrimSuffix(probs[0].Msg, "; the default is used"), ", ignored")
		return config.Settings{}, fmt.Errorf("%s: %s", probs[0].Path, msg)
	}
	return s, nil
}

// mergeMaps is a with b's keys over it, nested maps merged.
func mergeMaps(a, b map[string]any) map[string]any {
	out := maps.Clone(a)
	if out == nil {
		out = map[string]any{}
	}
	for k, v := range b {
		am, ok1 := out[k].(map[string]any)
		bm, ok2 := v.(map[string]any)
		if ok1 && ok2 {
			out[k] = mergeMaps(am, bm)
		} else {
			out[k] = v
		}
	}
	return out
}

func (s *Set) checkAssert(a Assert) error {
	need, ok := assertFields[a.Type]
	if !ok {
		return fmt.Errorf("unknown type; the types are %s", strings.Join(assertTypes(), ", "))
	}
	if len(a.Other) > 0 {
		return fmt.Errorf("unknown field %s", slices.Sorted(maps.Keys(a.Other))[0])
	}
	if n, err := strconv.Atoi(a.Turn); !slices.Contains(turnNames, a.Turn) && (err != nil || n < 1) {
		return fmt.Errorf("turn must be first, last, finish, any or a turn number")
	}
	if a.Agent != "" && !slices.Contains([]string{"tool_called", "tool_not_called", "max_calls"}, a.Type) {
		return fmt.Errorf("agent is for tool_called, tool_not_called and max_calls")
	}
	if a.Agent != "" && !slices.Contains(agent.Subagents, a.Agent) {
		return fmt.Errorf("unknown agent %q; the subagents are %s", a.Agent, strings.Join(agent.Subagents, ", "))
	}
	if (a.Query != "" || a.Table != "") && a.Type != "db_query" {
		return fmt.Errorf("query and table are for db_query")
	}
	if (a.Step != 0) != (a.Type == "step_shows") {
		return fmt.Errorf("step is for step_shows, which needs it")
	}
	if a.Harness != "" && !slices.Contains(Harnesses, a.Harness) {
		return fmt.Errorf("harness %q: the harnesses are %s", a.Harness, strings.Join(Harnesses, ", "))
	}
	if len(a.BeforeCall)+len(a.AfterCall) > 0 {
		if !slices.Contains(partAsserts, a.Type) || a.Agent != "" {
			return fmt.Errorf("before_call and after_call are for the chat's %s", strings.Join(partAsserts, ", "))
		}
		if len(a.BeforeCall) > 0 && len(a.AfterCall) > 0 {
			return fmt.Errorf("before_call and after_call don't go together")
		}
	}
	if a.Except != "" && a.Type != "answer_lacks" {
		return fmt.Errorf("except is for answer_lacks")
	}
	if answer := a.Type == "answer_contains" || a.Type == "answer_lacks"; len(a.OrResult) > 0 &&
		!(a.Type == "notice_shown" && a.Turn == "" || answer && a.Turn == "finish") {
		return fmt.Errorf("or_result is for notice_shown without a turn, and for answer_contains and answer_lacks with turn: finish")
	}
	for name, re := range a.OrResult {
		if _, ok := realSpec(name); !ok && s.tool(name) == nil {
			return fmt.Errorf("or_result: no tool %q", name)
		}
		if _, err := regexp.Compile(re); err != nil || re == "" {
			return fmt.Errorf("or_result of %s: %q is no regex", name, re)
		}
	}
	if a.Count != "" && a.Test != "" {
		return fmt.Errorf("a counted check has no test: it never fails a run")
	}
	for _, re := range slices.Concat([]string{a.Match, a.ArgsMatch, a.ArgsNot, a.AnswerMatch, a.ResultMatch, a.Table, a.Except}, a.ResultLine, a.Markers) {
		if _, err := regexp.Compile(re); err != nil {
			return err
		}
	}
	if a.When != "" && (a.Type != "after_message" || a.When != whenDuring && a.When != whenBetween) {
		return fmt.Errorf("when is for after_message, and is during or between")
	}
	if a.Min < 0 || a.Min > 1 {
		return fmt.Errorf("min is a share from 0 to 1")
	}
	has := map[string]bool{
		"match": a.Match != "", "tools": a.Tool != "" || len(a.Tools) > 0, "n": a.N > 0,
		"skills": a.Skill != "" || len(a.Skills) > 0, "min": a.Min > 0, "query": a.Query != "", "result": a.ResultMatch != "",
	}
	for _, f := range need {
		if !has[f] {
			return fmt.Errorf("needs %s", f)
		}
	}
	return nil
}

// skip reports why the scenario can't run yet, or "".
func (sc *Scenario) skip() string {
	if len(sc.Needs) > 0 {
		return "needs " + strings.Join(sc.Needs, ", ")
	}
	return ""
}

// delay is how long a call of a fake tool takes: the rule's delay, the
// scenario's, then the tool's. t is nil for a page only pipelines read.
func (sc *Scenario) delay(t *ToolSpec, r *Rule) time.Duration {
	if r != nil && r.Delay > 0 {
		return time.Duration(r.Delay)
	}
	if t == nil {
		return 0
	}
	if d, ok := sc.Delays[t.Name]; ok {
		return time.Duration(d)
	}
	return time.Duration(t.Delay)
}

// rule is the first rule for a call of tool with args: the scenario's,
// then the set's. calls are the run's earlier fake calls, for After.
func (sc *Scenario) rule(tool, args string, calls []string) *Rule {
	for _, list := range [][]*Rule{sc.Rules[tool], sc.set.Rules[tool]} {
		for _, r := range list {
			if (r.re == nil || r.re.MatchString(args)) && r.follows(calls) {
				return r
			}
		}
	}
	return nil
}

// checkPageStep checks a form, row_action or page step's fields.
func (m *Message) checkPageStep() error {
	switch {
	case m.Page != nil:
		if m.Page.ID != "" {
			re, err := regexp.Compile(m.Page.ID)
			if err != nil {
				return fmt.Errorf("page: id: %w", err)
			}
			m.Page.re = re
		}
		for k, v := range m.Page.Filters {
			if strings.TrimSpace(k) == "" {
				return errors.New("page: a filter needs its param")
			}
			if _, err := filterValue(v, time.Now()); err != nil {
				return fmt.Errorf("page: filters.%s: %w", k, err)
			}
		}
	case m.Form != nil:
		if m.Form.Table == "" || len(m.Form.Values) == 0 {
			return errors.New("form: needs table and values")
		}
	case m.RowAction != nil:
		if len(m.RowAction.Row) == 0 {
			return errors.New("row_action: needs row, the row's cells by field")
		}
		pat := m.RowAction.Action
		if pat == "" {
			pat = `(?i)delete`
		}
		re, err := regexp.Compile(pat)
		if err != nil {
			return fmt.Errorf("row_action: action: %w", err)
		}
		m.RowAction.re = re
	}
	if m.Restart && m.Page == nil {
		return errors.New("a restart comes before a page step only")
	}
	return nil
}
