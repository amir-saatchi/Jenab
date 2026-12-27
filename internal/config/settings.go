package config

import (
	"bytes"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"go.yaml.in/yaml/v4"
)

// defaultYAML holds every setting with its default and a comment. A new
// config.yaml is written from it, so the defaults live in one place.
//
//go:embed default.yaml
var defaultYAML []byte

// Settings are the user settings in config.yaml (SPEC 2.1).
type Settings struct {
	DataFolder string            `yaml:"data_folder" json:"data_folder"` // "" means ~/Jenab
	Context    ContextSettings   `yaml:"context" json:"context"`
	LLM        LLMSettings       `yaml:"llm" json:"llm"`
	Scheduler  SchedulerSettings `yaml:"scheduler" json:"scheduler"`
	Approvals  ApprovalSettings  `yaml:"approvals" json:"approvals"`
	UI         UISettings        `yaml:"ui" json:"ui"`
	Updates    UpdateSettings    `yaml:"updates" json:"updates"`
	// Search is the optional search provider (SPEC 6.5).
	Search    SearchSettings   `yaml:"search" json:"search"`
	Downloads DownloadSettings `yaml:"downloads" json:"downloads"`
	DevTools  bool             `yaml:"dev_tools" json:"dev_tools"`
	// DesktopControl is "Let agents use other apps' windows" (SPEC 8.10).
	DesktopControl bool `yaml:"desktop_control" json:"desktop_control"`
	// MCP is "Other apps (MCP)" (SPEC 8.12): off, read (read only) or
	// change (read and change).
	MCP string `yaml:"mcp" json:"mcp"`
	// MCPAsk is "Ask before changes", with MCP at change: never (don't
	// ask), always (ask, allow Always) or every (ask every time).
	MCPAsk string `yaml:"mcp_ask" json:"mcp_ask"`
	// MCPOff are the projects, by ID, kept from other apps: "Other apps can
	// use this project" is off in their settings.
	MCPOff []string `yaml:"mcp_off" json:"mcp_off"`

	// DataFolderUnset is a file that gives no data folder: it can't be
	// read or isn't there, its data_folder is missing or has no value, or
	// it can't be used. DataFolder is "" then, and doesn't mean ~/Jenab: nothing says
	// where the projects are to be, so they stay (LoadStart). A save with
	// it on leaves the file's data_folder as it is.
	DataFolderUnset bool `yaml:"-" json:"-"`
}

// MaxAnswerMinutes is the most llm.answer_max_minutes takes, a day: no
// answer streams that long, and a value far above it would overflow a
// time.Duration.
const MaxAnswerMinutes = 24 * 60

// The values of mcp and mcp_ask (SPEC 8.12).
const (
	MCPModeOff    = "off"
	MCPModeRead   = "read"
	MCPModeChange = "change"

	MCPAskNever  = "never"
	MCPAskAlways = "always"
	MCPAskEvery  = "every"
)

// MCPOn reports whether other apps may use Jenab over MCP at all.
func (s Settings) MCPOn() bool { return s.MCP == MCPModeRead || s.MCP == MCPModeChange }

// MCPWrites reports whether other apps may change projects over MCP.
func (s Settings) MCPWrites() bool { return s.MCP == MCPModeChange }

// MCPProjectOn reports whether other apps may use project p: the project
// isn't kept from them in its settings.
func (s Settings) MCPProjectOn(p string) bool { return !slices.Contains(s.MCPOff, p) }

// ContextSettings size the history window (SPEC 3.6).
type ContextSettings struct {
	HistoryMinTurns   int     `yaml:"history_min_turns" json:"history_min_turns"`
	HistoryMaxTurns   int     `yaml:"history_max_turns" json:"history_max_turns"`
	HistoryMaxTokens  int     `yaml:"history_max_tokens" json:"history_max_tokens"`
	ToolPreviewTokens int     `yaml:"tool_preview_tokens" json:"tool_preview_tokens"`
	TurnTrimRatio     float64 `yaml:"turn_trim_ratio" json:"turn_trim_ratio"`
}

// LLMSettings are the limits for model calls (SPEC 7.6, 8.3) and the model
// aliases (SPEC 3.9).
type LLMSettings struct {
	MaxParallelCalls          int            `yaml:"max_parallel_calls" json:"max_parallel_calls"`                   // background calls; chats never wait
	ProviderMaxParallelCalls  map[string]int `yaml:"provider_max_parallel_calls" json:"provider_max_parallel_calls"` // provider name → background calls; a local Ollama defaults to 1
	MaxBackgroundTasksPerChat int            `yaml:"max_background_tasks_per_chat" json:"max_background_tasks_per_chat"`
	MaxSubagentsPerChat       int            `yaml:"max_subagents_per_chat" json:"max_subagents_per_chat"`
	TurnMaxRequests           int            `yaml:"turn_max_requests" json:"turn_max_requests"`
	SystemTurnMaxRequests     int            `yaml:"system_turn_max_requests" json:"system_turn_max_requests"`
	SystemTurnMaxTokens       int            `yaml:"system_turn_max_tokens" json:"system_turn_max_tokens"`
	// AnswerMaxMinutes is how long one model answer may stream, from its
	// first event, before it is cut (SPEC 3.8, TASK-089): 1 to
	// MaxAnswerMinutes.
	AnswerMaxMinutes int               `yaml:"answer_max_minutes" json:"answer_max_minutes"`
	Models           map[string]string `yaml:"models" json:"models"` // alias → model, e.g. "default"
	// Providers are the connected providers by name, e.g. "gemini" or
	// "zai". Their keys are in the OS keychain as "provider:<name>".
	Providers map[string]ProviderSettings `yaml:"providers" json:"providers"`
}

// ProviderSettings is one connected provider (SPEC 3.9).
type ProviderSettings struct {
	Kind string `yaml:"kind" json:"kind"` // anthropic, openai, gemini, openai_compatible or ollama
	// BaseURL is needed for openai_compatible; "" means the kind's own. It
	// may hold placeholders such as {account_id}, whose values are kept in
	// the keychain like the key, not in this file.
	BaseURL string `yaml:"base_url,omitempty" json:"base_url,omitempty"`
	// Models are the models that are on, as the provider names them.
	Models []ModelSettings `yaml:"models" json:"models"`
}

// ModelSettings is a model that is on.
type ModelSettings struct {
	ID      string `yaml:"id" json:"id"`
	Context int    `yaml:"context,omitempty" json:"context,omitempty"` // tokens; for models the catalog doesn't know
}

// ProviderKinds are the kinds a provider can have.
var ProviderKinds = []string{"anthropic", "openai", "gemini", "openai_compatible", "ollama"}

type SchedulerSettings struct {
	MaxParallelRuns int `yaml:"max_parallel_runs" json:"max_parallel_runs"`
	// RunPreviewDays and RunKeepDays are the run log's retention (SPEC
	// 6.6): step previews, and runs with their steps.
	RunPreviewDays int `yaml:"run_preview_days" json:"run_preview_days"`
	RunKeepDays    int `yaml:"run_keep_days" json:"run_keep_days"`
	// Paused is Pause all in the rail's schedules (P4-11): no scheduled
	// or catch-up run starts while it is on; manual runs still work.
	Paused bool `yaml:"paused" json:"paused"`
	// ResumedAt is when Resume all was last used: missed times count
	// from no earlier, so a restart doesn't catch up the pause.
	ResumedAt time.Time `yaml:"resumed_at,omitempty" json:"resumed_at,omitzero"`
}

// SearchSettings are the user's search provider for web_search's web
// source (SPEC 6.5). It is optional: most users have none. Tavily's key is
// in the OS keychain, never here.
type SearchSettings struct {
	Provider string `yaml:"provider" json:"provider"` // "", tavily or searxng
	URL      string `yaml:"url" json:"url"`           // the SearXNG instance, for searxng
}

// DownloadSettings are the pipeline step http.download's (SPEC 6.5).
type DownloadSettings struct {
	// AllowedMIME are the types it keeps, as type/subtype or type/*,
	// compared with the type found in the file's bytes.
	AllowedMIME []string `yaml:"allowed_mime" json:"allowed_mime"`
}

// Allows reports whether the type mt, without its parameters, is one it
// keeps.
func (d DownloadSettings) Allows(mt string) bool {
	mt = strings.ToLower(mt)
	major, _, _ := strings.Cut(mt, "/")
	return slices.ContainsFunc(d.AllowedMIME, func(p string) bool {
		p = strings.ToLower(p)
		return p == mt || p == major+"/*"
	})
}

var mimePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.+-]*/(\*|[A-Za-z0-9][A-Za-z0-9.+_-]*)$`)

// The search providers (SPEC 6.5).
const (
	SearchTavily  = "tavily"
	SearchSearXNG = "searxng"
)

type ApprovalSettings struct {
	DefaultLevel string `yaml:"default_level" json:"default_level"` // strict, standard, auto (SPEC 8.8)
}

type UISettings struct {
	Theme string `yaml:"theme" json:"theme"` // light, dark, system (SPEC 5.11)
	// StartAtLoginAsked: the app asked whether to start at login, when
	// the first pipeline with a schedule was saved (SPEC 3.9); it asks
	// once.
	StartAtLoginAsked bool `yaml:"start_at_login_asked" json:"start_at_login_asked"`
}

type UpdateSettings struct {
	Mode    string `yaml:"mode" json:"mode"`       // automatic, notify, off (SPEC 2.8)
	Channel string `yaml:"channel" json:"channel"` // stable, beta
}

// Defaults returns the settings of a new install.
func Defaults() Settings {
	var s Settings
	if err := yaml.Unmarshal(defaultYAML, &s); err != nil {
		panic("config: default.yaml: " + err.Error()) // caught by the tests
	}
	return s
}

// Problem is a setting that was ignored: unknown, of the wrong type or out
// of range. The default is used instead.
type Problem struct {
	Path string `json:"path"` // e.g. "context.history_min_turns"
	Line int    `json:"line"`
	Msg  string `json:"msg"`
}

func (p Problem) String() string {
	if p.Line == 0 {
		if p.Path == "" {
			return "config.yaml: " + p.Msg
		}
		return "config.yaml: " + p.Path + ": " + p.Msg
	}
	if p.Path == "" {
		return fmt.Sprintf("config.yaml:%d: %s", p.Line, p.Msg)
	}
	return fmt.Sprintf("config.yaml:%d: %s: %s", p.Line, p.Path, p.Msg)
}

// noFolder are the defaults for a file that gives no data folder.
func noFolder() Settings {
	s := Defaults()
	s.DataFolderUnset = true
	return s
}

// LoadSettings reads config.yaml. A missing file gives the defaults. Unknown
// keys (for example from a newer version), wrong types and values out of
// range are returned as problems and replaced by their defaults, so the app
// still starts. Only a file that can't be read or parsed is an error.
// DataFolderUnset is on when the file gives no data folder.
func LoadSettings(path string) (Settings, []Problem, error) {
	src, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return noFolder(), nil, nil
	}
	if err != nil {
		return noFolder(), nil, fmt.Errorf("config: %w", err)
	}
	s, probs, err := ParseSettings(src)
	if err != nil {
		return s, nil, fmt.Errorf("config: %s: %w", filepath.Base(path), err)
	}
	return s, probs, nil
}

// ParseSettings reads settings from YAML as LoadSettings reads
// config.yaml, for callers that build them, such as the scenario runner.
func ParseSettings(src []byte) (Settings, []Problem, error) {
	doc, err := parse(src)
	if err != nil {
		// At the end of the text, as with a quote never closed, the line
		// is past the file's last one: the line the open construct starts
		// on says more.
		var le *yaml.LoadError
		if errors.As(err, &le) && le.Mark.Index >= len(src) && le.ContextMark.Line > 0 {
			err = fmt.Errorf("yaml: line %d: %s", le.ContextMark.Line, le.Message)
		}
		return noFolder(), nil, err
	}
	root := docRoot(doc)
	if root == nil {
		return noFolder(), nil, nil
	}
	if root.Kind != yaml.MappingNode {
		return noFolder(), nil, fmt.Errorf("line %d: expected settings, found %s", root.Line, kindName(root))
	}
	return decode(root)
}

// parse reads config.yaml, for a load and for a save alike. The settings
// are one YAML document: a second one is an error, since a load would leave
// it out and a save would remove it. An empty one at the end, or one with
// only comments, is fine.
func parse(src []byte) (*yaml.Node, error) {
	first := &yaml.Node{}
	dec := yaml.NewDecoder(bytes.NewReader(src))
	for i := 0; ; i++ {
		var doc yaml.Node
		if err := dec.Decode(&doc); errors.Is(err, io.EOF) {
			return first, nil
		} else if err != nil {
			return nil, err
		}
		if i == 0 {
			*first = doc
		} else if root := docRoot(&doc); root != nil && !noValue(root) {
			return nil, fmt.Errorf("line %d: another YAML document is here, after a line with --- or ...; the settings must be in one, so remove that line or what follows it", root.Line)
		}
	}
}

// LoadSettingsOrDefaults is LoadSettings for the MCP bridge, which only
// reads the settings (the app starts with LoadStart): a file that can't be
// read or parsed gives the defaults and a problem saying so (SPEC 2.1).
func LoadSettingsOrDefaults(path string) (Settings, []Problem) {
	s, probs, err := LoadSettings(path)
	if err != nil {
		probs = []Problem{unreadable(path, err)}
	}
	return s, probs
}

// unreadable is the problem of a file LoadSettings gave err for.
func unreadable(path string, err error) Problem {
	msg := strings.TrimPrefix(err.Error(), "config: ")
	msg = strings.TrimPrefix(msg, filepath.Base(path)+": ")
	msg = strings.TrimPrefix(msg, "yaml: ")
	var line int
	if _, err := fmt.Sscanf(msg, "line %d:", &line); err == nil {
		_, msg, _ = strings.Cut(msg, ": ")
	}
	return Problem{Line: line, Msg: msg + "; the file can't be used, so every setting except the data folder has its default." +
		" Fix it and start the app again, or save in Settings, which keeps a copy of it as " + filepath.Base(path) + ".broken"}
}

// decode reads the settings in root, a mapping.
func decode(root *yaml.Node) (Settings, []Problem, error) {
	s := Defaults()
	var probs []Problem
	s.DataFolder = folderUnread
	read := *root
	if keys := folderKeys(root); len(keys) > 1 {
		// None of them counts (checkFolder), and without them the decoder
		// reads the other settings.
		read.Content = without(root, keys)
	}
	twice := keyTwice(&read)
	if err := read.Decode(&s); err != nil {
		var te *yaml.TypeError
		if !errors.As(err, &te) {
			return noFolder(), nil, err
		}
		if twice {
			// The decoder stops at such a key and reads no setting at all.
			for _, msg := range te.Errors {
				p := typeProblem(msg)
				p.Msg = strings.TrimSuffix(p.Msg, "; the default is used") +
					"; no setting can be read until one of the two is removed, so every setting except the data folder has its default"
				probs = append(probs, p)
			}
			te.Errors = nil
		}
		for _, msg := range te.Errors { // "line 3: cannot unmarshal …"; the field keeps its default
			probs = append(probs, typeProblem(msg))
		}
	}
	legacyMCP(root, &s)
	if msg := s.checkFolder(root); msg != "" {
		if _, v := lookup(root, "data_folder"); v != nil && !twice {
			// It replaces what the decoder said of the value.
			probs = slices.DeleteFunc(probs, func(p Problem) bool { return p.Line == v.Line })
		}
		probs = append(probs, Problem{Path: "data_folder", Line: lineOf(root, "data_folder"), Msg: msg + "; it isn't used"})
	}
	probs = append(probs, unknownKeys(root, reflect.TypeFor[Settings](), "")...)
	probs = append(probs, s.check(root)...)
	return s, probs, nil
}

// folderUnread is the data folder before the settings are decoded. No path
// has it, so one the decoder didn't read is never taken for an empty one.
const folderUnread = "\x00"

// checkFolder checks the data folder decoded from root. One that can't be
// used is taken out, and it says why; DataFolderUnset is set then, and also
// when root has none, or no value for it. An empty string is one: ~/Jenab.
func (s *Settings) checkFolder(root *yaml.Node) (msg string) {
	k, v := lookup(root, "data_folder")
	var own string
	switch {
	case len(folderKeys(root)) > 1:
		msg = "it is there more than once"
	case noValue(v), k == nil && (s.DataFolder == "" || s.DataFolder == folderUnread):
		// It says nothing, so there is nothing wrong with it.
	case v != nil && v.Decode(&own) != nil:
		msg = "it is not a folder's path"
	case s.DataFolder == folderUnread:
		msg = "it can't be read because of another error in the file"
	case s.DataFolder != "" && !filepath.IsAbs(s.DataFolder):
		msg = fmt.Sprintf("%q is not a full path", s.DataFolder)
	case strings.ContainsFunc(s.DataFolder, unicode.IsControl):
		msg = fmt.Sprintf("%q has a control character: between double quotes a backslash starts an escape, so use single quotes", s.DataFolder)
	default:
		return ""
	}
	s.DataFolder, s.DataFolderUnset = "", true
	return msg
}

// folderKeys are the keys of root that name the data folder, also through
// an alias.
func folderKeys(root *yaml.Node) (keys []*yaml.Node) {
	for i := 0; root != nil && i+1 < len(root.Content); i += 2 {
		k := root.Content[i]
		if k.Value == "data_folder" && k.Kind == yaml.ScalarNode || k.Alias != nil && k.Alias.Value == "data_folder" {
			keys = append(keys, k)
		}
	}
	return keys
}

// without is root's content without keys and their values.
func without(root *yaml.Node, keys []*yaml.Node) []*yaml.Node {
	var content []*yaml.Node
	for i := 0; i+1 < len(root.Content); i += 2 {
		if k := root.Content[i]; !slices.Contains(keys, k) {
			content = append(content, k, root.Content[i+1])
		}
	}
	return content
}

// noValue reports whether v is there but says nothing: null, or nothing
// after the key. An empty string in quotes is a value.
func noValue(v *yaml.Node) bool {
	if v != nil && v.Alias != nil {
		v = v.Alias
	}
	return v != nil && v.Kind == yaml.ScalarNode &&
		(v.ShortTag() == "!!null" || v.Value == "" && v.Style&(yaml.SingleQuotedStyle|yaml.DoubleQuotedStyle) == 0)
}

// keyTwice reports whether a key of root is there more than once.
func keyTwice(root *yaml.Node) bool {
	type key struct {
		kind  yaml.Kind
		value string
	}
	seen := map[key]bool{}
	for i := 0; i+1 < len(root.Content); i += 2 {
		k := key{root.Content[i].Kind, root.Content[i].Value}
		if seen[k] {
			return true
		}
		seen[k] = true
	}
	return false
}

// DataFolderLines counts the data_folder lines of the settings file at
// path, ones that can be used or not.
func DataFolderLines(path string) int {
	src, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	doc, err := parse(src)
	if err != nil {
		return 0
	}
	return len(folderKeys(docRoot(doc)))
}

// legacyKeys are the MCP settings of TASK-085 and TASK-086, which mcp,
// mcp_ask and mcp_off replaced (TASK-087). They are read while the file
// has no mcp, and a save removes them.
var legacyKeys = []string{"mcp_server", "mcp_writes", "mcp_create_projects"}

// legacyMCP maps the old MCP settings in root to mcp, when root has no
// mcp of its own: mcp_server off is off; on with no project in
// mcp_writes and mcp_create_projects off is read; any write switch on is
// change. A value of the wrong type counts as off or empty.
func legacyMCP(root *yaml.Node, s *Settings) {
	if k, _ := lookup(root, "mcp"); k != nil {
		return
	}
	var server, create bool
	var writes []string
	found := false
	for key, into := range map[string]any{"mcp_server": &server, "mcp_writes": &writes, "mcp_create_projects": &create} {
		if _, v := lookup(root, key); v != nil {
			found = true
			_ = v.Decode(into)
		}
	}
	if !found {
		return
	}
	switch {
	case !server:
		s.MCP = MCPModeOff
	case len(writes) == 0 && !create:
		s.MCP = MCPModeRead
	default:
		s.MCP = MCPModeChange
	}
}

// HasLegacyKeys reports whether the settings file at path has the old MCP
// settings, which MigrateSettings removes.
func HasLegacyKeys(path string) bool {
	src, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	doc, err := parse(src)
	if err != nil {
		return false
	}
	root := docRoot(doc)
	for _, key := range legacyKeys {
		if k, _ := lookup(root, key); k != nil {
			return true
		}
	}
	return false
}

// MigrateSettings rewrites config.yaml at the app's start when it has the
// old MCP settings (TASK-087): their value goes to mcp, in the place of
// mcp_server, and the old keys go. A file that can't be read or parsed is
// left as it is. It reports whether it rewrote the file.
func MigrateSettings(path string) (bool, error) {
	if !HasLegacyKeys(path) {
		return false, nil
	}
	s, _, err := LoadSettings(path)
	if err != nil {
		return false, nil
	}
	if err := SaveSettings(path, s); err != nil {
		return false, err
	}
	return true, nil
}

// dropLegacy removes the old MCP settings from root, the file being
// saved. While root has no mcp, the new keys take the place of the first
// old one, with default.yaml's comments, so the file reads as a new one.
func dropLegacy(root *yaml.Node) {
	at := -1
	for i := 0; i+1 < len(root.Content); i += 2 {
		if slices.Contains(legacyKeys, root.Content[i].Value) {
			at = i
			break
		}
	}
	if at < 0 {
		return
	}
	var fresh []*yaml.Node
	if k, _ := lookup(root, "mcp"); k == nil {
		var def yaml.Node
		if yaml.Unmarshal(defaultYAML, &def) == nil {
			for _, key := range []string{"mcp", "mcp_ask", "mcp_off"} {
				if _, has := lookup(root, key); has != nil {
					continue
				}
				if k, v := lookup(docRoot(&def), key); k != nil {
					fresh = append(fresh, k, v)
				}
			}
		}
	}
	content := make([]*yaml.Node, 0, len(root.Content)+len(fresh))
	for i := 0; i+1 < len(root.Content); i += 2 {
		if i == at {
			content = append(content, fresh...)
		}
		if slices.Contains(legacyKeys, root.Content[i].Value) {
			continue
		}
		content = append(content, root.Content[i], root.Content[i+1])
	}
	root.Content = content
}

func typeProblem(msg string) Problem {
	var line int
	if _, err := fmt.Sscanf(msg, "line %d:", &line); err == nil {
		_, msg, _ = strings.Cut(msg, ": ")
	}
	return Problem{Line: line, Msg: msg + "; the default is used"}
}

// unknownKeys lists keys in a mapping that t has no field for.
func unknownKeys(n *yaml.Node, t reflect.Type, prefix string) []Problem {
	if n.Kind != yaml.MappingNode || t.Kind() != reflect.Struct {
		return nil
	}
	var probs []Problem
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		path := prefix + k.Value
		f, ok := fieldByKey(t, k.Value)
		if !ok && prefix == "" && slices.Contains(legacyKeys, k.Value) {
			continue // read by legacyMCP, removed by the next save
		}
		if !ok {
			probs = append(probs, Problem{Path: path, Line: k.Line, Msg: "unknown setting, ignored"})
			continue
		}
		probs = append(probs, unknownKeys(v, f.Type, path+".")...)
	}
	return probs
}

func fieldByKey(t reflect.Type, key string) (reflect.StructField, bool) {
	for i := range t.NumField() {
		f := t.Field(i)
		if name, _, _ := strings.Cut(f.Tag.Get("yaml"), ","); name == key {
			return f, true
		}
	}
	return reflect.StructField{}, false
}

// check replaces values out of range with their defaults.
func (s *Settings) check(root *yaml.Node) []Problem {
	d := Defaults()
	var probs []Problem
	bad := func(path, msg string) {
		probs = append(probs, Problem{Path: path, Line: lineOf(root, path), Msg: msg + "; the default is used"})
	}
	atLeast := func(path string, v *int, min, def int) {
		if *v < min {
			bad(path, fmt.Sprintf("%d is below %d", *v, min))
			*v = def
		}
	}
	between := func(path string, v *int, min, max, def int) {
		atLeast(path, v, min, def)
		if *v > max {
			bad(path, fmt.Sprintf("%d is above %d", *v, max))
			*v = def
		}
	}
	oneOf := func(path string, v *string, def string, allowed ...string) {
		if !slices.Contains(allowed, *v) {
			bad(path, fmt.Sprintf("%q is not one of %s", *v, strings.Join(allowed, ", ")))
			*v = def
		}
	}

	c, dc := &s.Context, d.Context
	atLeast("context.history_min_turns", &c.HistoryMinTurns, 1, dc.HistoryMinTurns)
	// Max at min would cut at every turn, so the prompt cache never holds.
	atLeast("context.history_max_turns", &c.HistoryMaxTurns, c.HistoryMinTurns+1, max(dc.HistoryMaxTurns, c.HistoryMinTurns+1))
	atLeast("context.history_max_tokens", &c.HistoryMaxTokens, 1000, dc.HistoryMaxTokens)
	atLeast("context.tool_preview_tokens", &c.ToolPreviewTokens, 100, dc.ToolPreviewTokens)
	if c.TurnTrimRatio <= 0 || c.TurnTrimRatio > 1 {
		bad("context.turn_trim_ratio", fmt.Sprintf("%g is not between 0 and 1", c.TurnTrimRatio))
		c.TurnTrimRatio = dc.TurnTrimRatio
	}

	l, dl := &s.LLM, d.LLM
	atLeast("llm.max_parallel_calls", &l.MaxParallelCalls, 1, dl.MaxParallelCalls)
	for p, n := range l.ProviderMaxParallelCalls {
		if n < 1 {
			bad("llm.provider_max_parallel_calls."+p, fmt.Sprintf("%d is below 1", n))
			delete(l.ProviderMaxParallelCalls, p) // the provider gets the global limit
		}
	}
	atLeast("llm.max_background_tasks_per_chat", &l.MaxBackgroundTasksPerChat, 0, dl.MaxBackgroundTasksPerChat)
	atLeast("llm.max_subagents_per_chat", &l.MaxSubagentsPerChat, 1, dl.MaxSubagentsPerChat)
	atLeast("llm.turn_max_requests", &l.TurnMaxRequests, 2, dl.TurnMaxRequests) // the last request has no tools (8.3)
	atLeast("llm.system_turn_max_requests", &l.SystemTurnMaxRequests, 2, dl.SystemTurnMaxRequests)
	atLeast("llm.system_turn_max_tokens", &l.SystemTurnMaxTokens, 1000, dl.SystemTurnMaxTokens)
	between("llm.answer_max_minutes", &l.AnswerMaxMinutes, 1, MaxAnswerMinutes, dl.AnswerMaxMinutes)
	if l.Models == nil {
		l.Models = map[string]string{}
	}
	if l.ProviderMaxParallelCalls == nil {
		l.ProviderMaxParallelCalls = map[string]int{}
	}
	if l.Providers == nil {
		l.Providers = map[string]ProviderSettings{}
	}
	for name, p := range l.Providers {
		path := "llm.providers." + name
		switch {
		case name == "" || strings.ContainsAny(name, "/: "):
			bad(path, fmt.Sprintf("%q is not a usable name: no slash, colon or space", name))
		case !slices.Contains(ProviderKinds, p.Kind):
			bad(path+".kind", fmt.Sprintf("%q is not one of %s", p.Kind, strings.Join(ProviderKinds, ", ")))
		case p.Kind == "openai_compatible" && p.BaseURL == "":
			bad(path+".base_url", "an OpenAI-compatible provider needs a base URL")
		default:
			continue
		}
		delete(l.Providers, name) // the provider is left out until it is fixed
	}

	atLeast("scheduler.max_parallel_runs", &s.Scheduler.MaxParallelRuns, 1, d.Scheduler.MaxParallelRuns)
	atLeast("scheduler.run_preview_days", &s.Scheduler.RunPreviewDays, 1, d.Scheduler.RunPreviewDays)
	atLeast("scheduler.run_keep_days", &s.Scheduler.RunKeepDays, 1, d.Scheduler.RunKeepDays)
	oneOf("approvals.default_level", &s.Approvals.DefaultLevel, d.Approvals.DefaultLevel, "strict", "standard", "auto")
	oneOf("ui.theme", &s.UI.Theme, d.UI.Theme, "light", "dark", "system")
	oneOf("updates.mode", &s.Updates.Mode, d.Updates.Mode, "automatic", "notify", "off")
	oneOf("updates.channel", &s.Updates.Channel, d.Updates.Channel, "stable", "beta")
	s.Downloads.AllowedMIME = slices.DeleteFunc(slices.Clone(s.Downloads.AllowedMIME), func(p string) bool {
		if mimePattern.MatchString(p) {
			return false
		}
		probs = append(probs, Problem{Path: "downloads.allowed_mime", Line: lineOf(root, "downloads.allowed_mime"),
			Msg: fmt.Sprintf("%q is not a type such as image/png or image/*; it is left out", p)})
		return true
	})
	oneOf("search.provider", &s.Search.Provider, d.Search.Provider, "", SearchTavily, SearchSearXNG)
	switch sr := &s.Search; {
	case sr.Provider == SearchSearXNG && strings.Contains(sr.URL, "@"):
		// The URL would reach the model in errors; a SearXNG behind a
		// password isn't supported, so the password never gets that far.
		// Any @ counts, and the URL isn't quoted: one that doesn't parse, or
		// parses wrongly, such as http://user:p#ss@host, holds one too.
		bad("search.url", "the URL has a user name or password (an @), which isn't supported; give the instance's address without them")
		*sr = d.Search
	case sr.Provider == SearchSearXNG && !httpURL(sr.URL):
		bad("search.url", fmt.Sprintf("%q is not an http or https URL, which provider searxng needs", sr.URL))
		*sr = d.Search
	case sr.Provider != SearchSearXNG && sr.URL != "":
		sr.URL = "" // only SearXNG has a URL
	}
	oneOf("mcp", &s.MCP, d.MCP, MCPModeOff, MCPModeRead, MCPModeChange)
	oneOf("mcp_ask", &s.MCPAsk, d.MCPAsk, MCPAskNever, MCPAskAlways, MCPAskEvery)
	return probs
}

// lineOf returns the line of a dotted key, or 0 if the file doesn't have it.
func lineOf(root *yaml.Node, path string) int {
	n := root
	line := 0
	for key := range strings.SplitSeq(path, ".") {
		k, v := lookup(n, key)
		if k == nil {
			return line
		}
		line, n = k.Line, v
	}
	return line
}

func lookup(n *yaml.Node, key string) (k, v *yaml.Node) {
	if n == nil || n.Kind != yaml.MappingNode {
		return nil, nil
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			return n.Content[i], n.Content[i+1]
		}
	}
	return nil, nil
}

// SaveSettings writes s to path. Values in the existing file are updated in
// place, so the user's comments and keys this version doesn't know stay. A
// new file starts from default.yaml, with its comments. Map entries that
// were left out at load (a provider with an unknown kind, say) stay in the
// file until they are fixed. A file that can't be parsed is copied to
// config.yaml.broken first. The file is replaced in one step, so a crash
// leaves the old or the new file.
//
// With s.DataFolderUnset the file's data_folder lines stay as they are, and
// a new file gets none: an empty one would mean ~/Jenab, and move the
// projects there. Otherwise one line stays, with s.DataFolder.
func SaveSettings(path string, s Settings) error {
	base, err := os.ReadFile(path)
	fresh := false // the new file starts from default.yaml
	if errors.Is(err, os.ErrNotExist) {
		base, fresh = defaultYAML, true
	} else if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	doc, err := parse(base)
	if err != nil || docRoot(doc) == nil || docRoot(doc).Kind != yaml.MappingNode {
		// A broken file isn't merged: keep a copy, then start again from
		// the defaults.
		if len(bytes.TrimSpace(base)) > 0 {
			if err := backup(path, base); err != nil {
				return err
			}
		}
		fresh = true
		if doc, err = parse(defaultYAML); err != nil {
			return fmt.Errorf("config: default.yaml: %w", err)
		}
	}
	root := docRoot(doc)
	// The old MCP settings go; mcp takes the place of the first.
	dropLegacy(root)
	// loaded is what LoadSettings makes of the file. An entry the file has
	// but loaded doesn't was rejected at load, not removed by the user.
	cur, _, err := decode(root)
	if err != nil {
		cur = s // can't tell: an entry s doesn't have was removed
	}
	var loaded, next yaml.Node
	if err := loaded.Encode(cur); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	if err := next.Encode(s); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	if s.DataFolderUnset {
		_, line := lookup(root, "data_folder")
		if k, v := lookup(&next, "data_folder"); line != nil && !fresh {
			*v = *line
		} else {
			next.Content = slices.DeleteFunc(next.Content, func(n *yaml.Node) bool { return n == k || n == v })
		}
	} else if keys := folderKeys(root); len(keys) > 1 {
		// The folder saved settles which one it is: one line stays.
		first, _ := lookup(root, "data_folder")
		root.Content = without(root, slices.DeleteFunc(keys, func(k *yaml.Node) bool { return k == first }))
	}
	merge(root, &next, &loaded, reflect.TypeFor[Settings]())

	var b strings.Builder
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	if err := enc.Close(); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	// A line that went can hold an anchor used elsewhere in the file.
	if _, err := parse([]byte(b.String())); err != nil {
		return fmt.Errorf("config: nothing was saved, since config.yaml couldn't be read afterwards: %w", err)
	}
	return writeFile(path, []byte(b.String()))
}

// CopyUnread keeps a copy of the settings file at path, as SaveSettings
// does of one that can't be parsed, before a save by an app that couldn't
// read the file when it started: the save changes settings the user never
// saw. One that can't be parsed is left to SaveSettings.
func CopyUnread(path string) error {
	src, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	doc, err := parse(src)
	if err != nil || docRoot(doc) == nil || docRoot(doc).Kind != yaml.MappingNode {
		return nil
	}
	return backup(path, src)
}

// backup copies a broken config.yaml to config.yaml.broken, or to a name
// with the time if that is taken, so a save never loses the user's file.
func backup(path string, data []byte) error {
	name := path + ".broken"
	if _, err := os.Stat(name); err == nil {
		name += "-" + time.Now().Format("20060102-150405")
	}
	return writeFile(name, data)
}

// merge copies the values of next into old. Struct fields are merged key by
// key; a known field next leaves out (omitempty) is removed, keys this
// version doesn't know stay. A map such as llm.models gets the keys of
// next, plus the keys of old that loaded doesn't have: those were rejected
// at load, and stay until they are fixed. Entries it already had keep
// their node, so their comments stay, and struct values are merged too. A
// list of items with an id is merged item by item. A scalar is replaced.
// Comments on the old nodes stay. loaded may be nil.
func merge(old, next, loaded *yaml.Node, t reflect.Type) {
	for i := 0; i+1 < len(next.Content); i += 2 {
		nk, nv := next.Content[i], next.Content[i+1]
		f, ok := fieldByKey(t, nk.Value)
		if !ok {
			continue
		}
		ok2, ov := lookup(old, nk.Value)
		_, lv := lookup(loaded, nk.Value)
		switch {
		case ok2 == nil:
			old.Content = append(old.Content, nk, nv)
		case f.Type.Kind() == reflect.Struct && ov.Kind == yaml.MappingNode:
			merge(ov, nv, lv, f.Type)
		case f.Type.Kind() == reflect.Map && ov.Kind == yaml.MappingNode:
			mergeMap(ov, nv, lv, f.Type.Elem())
			lineComment(ok2, ov)
		case f.Type.Kind() == reflect.Slice && ov.Kind == yaml.SequenceNode && hasID(f.Type.Elem()):
			mergeList(ov, nv, f.Type.Elem())
		case f.Type.Kind() == reflect.Slice:
			// A list such as mcp_off: its comment stays on the key's line,
			// as a filled map's does.
			setValue(ov, nv)
			lineComment(ok2, ov)
		default:
			setValue(ov, nv)
		}
	}
	content := old.Content[:0]
	for i := 0; i+1 < len(old.Content); i += 2 {
		k := old.Content[i]
		if _, known := fieldByKey(t, k.Value); known {
			if nk, _ := lookup(next, k.Value); nk == nil {
				continue // empty, so next omits it
			}
		}
		content = append(content, k, old.Content[i+1])
	}
	old.Content = content
}

func mergeMap(old, next, loaded *yaml.Node, elem reflect.Type) {
	content := make([]*yaml.Node, 0, len(old.Content)+len(next.Content))
	for i := 0; i+1 < len(old.Content); i += 2 {
		ok, ov := old.Content[i], old.Content[i+1]
		nk, nv := lookup(next, ok.Value)
		if nk == nil {
			if lk, _ := lookup(loaded, ok.Value); lk == nil {
				content = append(content, ok, ov) // rejected at load: kept
			}
			continue // removed
		}
		if elem.Kind() == reflect.Struct && ov.Kind == yaml.MappingNode && nv.Kind == yaml.MappingNode {
			_, lv := lookup(loaded, ok.Value)
			merge(ov, nv, lv, elem)
		} else {
			setValue(ov, nv)
		}
		content = append(content, ok, ov)
	}
	for i := 0; i+1 < len(next.Content); i += 2 {
		if k, _ := lookup(old, next.Content[i].Value); k == nil {
			content = append(content, next.Content[i], next.Content[i+1])
		}
	}
	old.Content = content
	if len(content) == 0 {
		old.Style = yaml.FlowStyle // an empty map as {}
	} else if old.Style == yaml.FlowStyle {
		old.Style = 0 // a map that was {} gets one entry per line
	}
}

// mergeList merges a list of structs with an id, such as a provider's
// models: an item whose id was there keeps its node and comments. The
// items and their order are next's.
func mergeList(old, next *yaml.Node, elem reflect.Type) {
	byID := map[string]*yaml.Node{}
	for _, item := range old.Content {
		if _, v := lookup(item, "id"); v != nil && v.Kind == yaml.ScalarNode {
			if _, dup := byID[v.Value]; !dup {
				byID[v.Value] = item
			}
		}
	}
	content := make([]*yaml.Node, 0, len(next.Content))
	for _, nv := range next.Content {
		var ov *yaml.Node
		if _, id := lookup(nv, "id"); id != nil {
			ov = byID[id.Value]
			delete(byID, id.Value) // a second item with this id is new
		}
		if ov == nil {
			content = append(content, nv)
			continue
		}
		merge(ov, nv, nil, elem)
		content = append(content, ov)
	}
	old.Content = content
	if len(content) == 0 {
		old.Style = yaml.FlowStyle // an empty list as []
	} else if old.Style == yaml.FlowStyle {
		old.Style = 0
	}
}

// hasID reports whether t is a struct with an id field.
func hasID(t reflect.Type) bool {
	if t.Kind() != reflect.Struct {
		return false
	}
	_, ok := fieldByKey(t, "id")
	return ok
}

// lineComment keeps a map's line comment on its key's line. The encoder
// writes a {} value's comment after it, on the same line, but a block
// map's after its last entry, where it would look like the next key's.
func lineComment(k, v *yaml.Node) {
	if v.Style == yaml.FlowStyle {
		if v.LineComment == "" {
			k.LineComment, v.LineComment = "", k.LineComment
		}
		return
	}
	if k.LineComment == "" {
		k.LineComment, v.LineComment = v.LineComment, ""
	}
}

func setValue(old, next *yaml.Node) {
	old.Kind, old.Tag, old.Value, old.Content, old.Style = next.Kind, next.Tag, next.Value, next.Content, next.Style
	if next.Kind == yaml.MappingNode && len(next.Content) == 0 {
		old.Style = yaml.FlowStyle
	}
}

func docRoot(doc *yaml.Node) *yaml.Node {
	if doc.Kind == yaml.DocumentNode && len(doc.Content) == 1 {
		return doc.Content[0]
	}
	return nil
}

func kindName(n *yaml.Node) string {
	switch n.Kind {
	case yaml.SequenceNode:
		return "a list"
	case yaml.ScalarNode:
		return "a single value"
	default:
		return "something else"
	}
}

func writeFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".config-*.yaml")
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	tmp := f.Name()
	defer os.Remove(tmp) // no-op after the rename
	if _, err := f.Write(data); err != nil {
		f.Close()
		return fmt.Errorf("config: %w", err)
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return fmt.Errorf("config: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	return nil
}

// httpURL reports whether s is an absolute http or https URL with a host.
func httpURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}
