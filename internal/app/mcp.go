package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/amir-saatchi/jenab/internal/config"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/limit"
	"github.com/amir-saatchi/jenab/internal/mcpserver"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/store"
	"github.com/amir-saatchi/jenab/internal/tool"
	"github.com/amir-saatchi/jenab/internal/view"
	"github.com/amir-saatchi/jenab/internal/viewrun"
)

// MCPService runs the tools that other apps call over MCP (SPEC 8.12),
// with the agent's own tools and the app's services, so the guard and the
// agent's limits hold. Every result goes through the agent's
// preview-and-ref rule (3.7) and carries the marks of 8.12. Call is
// called by the channel (mcpserver.Host); the UI calls the rest, which
// answer the writes that wait and list and undo the changes other apps
// made (mcpwrite.go). No MCP tool reaches those.
type MCPService struct {
	base
	projects *project.Manager
	views    *ViewService
	settings *Settings
	log      *slog.Logger
	// waits are the writes that wait for the user's answer (SPEC 8.12).
	waits *mcpWaits
	// emit sends the app's events, such as a project made over MCP.
	emit func(name string, data any)
	// onStart and onEnd, if set, are told when a call starts and ends;
	// for tests.
	onStart, onEnd func(client, tool string)
}

// Call runs one tool for client, a source ID (mcpserver.ClientName). It
// never fails: a failure is an error result, and a panic is logged.
func (s *MCPService) Call(ctx context.Context, client, name string, args json.RawMessage) (res mcpserver.ToolResult) {
	start := time.Now()
	if s.onStart != nil {
		s.onStart(client, name)
	}
	defer func() {
		if p := recover(); p != nil {
			s.log.Error("mcp: tool panicked", "tool", name, "panic", p)
			res = mcpserver.TextResult(name+" failed inside Jenab; the app's log has the details.", true)
		}
		s.log.Info("mcp: call", "client", client, "tool", name, "took", time.Since(start).Round(time.Millisecond), "error", res.IsError)
		if s.onEnd != nil {
			s.onEnd(client, name)
		}
	}()
	if !mcpserver.Known(name) {
		return mcpserver.TextResult("there is no tool "+name, true)
	}
	if s.settings != nil && !s.settings.Get().MCPOn() {
		// The channel closes when the setting goes off; a call already on
		// its way gets the bridge's text.
		return mcpserver.TextResult(mcpserver.SettingOffText, true)
	}
	if t := bytes.TrimSpace(args); len(t) == 0 || string(t) == "null" {
		args = json.RawMessage("{}")
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(args, &m); err != nil {
		return mcpserver.TextResult("the arguments must be a JSON object", true)
	}
	if m == nil {
		m = map[string]json.RawMessage{}
	}
	var pname string
	if raw, ok := m["project"]; ok {
		if err := json.Unmarshal(raw, &pname); err != nil {
			return mcpserver.TextResult("project must be a string: the project's name or ID", true)
		}
		delete(m, "project")
	}
	switch name {
	case "list_projects":
		return s.listProjects(ctx)
	case "config_guide":
		return s.configGuide(m)
	case "create_project":
		if !s.writesOn() {
			return mcpserver.TextResult(readOnlyText, true)
		}
		return s.createProject(ctx, client, m)
	}
	pid, err := s.resolve(ctx, pname)
	if err != nil {
		return mcpserver.TextResult(err.Error(), true)
	}
	if !s.projectOn(pid) {
		return mcpserver.TextResult(projectOffText, true)
	}
	if mcpserver.IsWrite(name) && !s.writesOn() {
		return mcpserver.TextResult(readOnlyText, true)
	}
	// Quietly: a read from another app isn't the user opening the
	// project, so the recent list keeps its order and the UI hears nothing.
	p, err := s.projects.OpenQuietly(ctx, pid)
	if err != nil {
		return mcpserver.TextResult(fmt.Sprintf("the project can't be opened: %v", err), true)
	}
	defer p.Release()
	env := &tool.Env{
		Project: p, Chat: id.Chat("mcp-" + client), Message: id.Message(id.New()),
		Source: id.SourceOf("mcp", client), Priority: limit.Interactive, PreviewTokens: s.previewTokens(),
	}
	if mcpserver.IsWrite(name) {
		return mcpserver.Mark(name, s.write(ctx, env, client, name, m))
	}
	return mcpserver.Mark(name, s.run(ctx, env, name, m))
}

// previewTokens is the settings' tool_preview_tokens, or its default
// without settings. tool.Output has no default of its own: at 0 it would
// store every result as a ref.
func (s *MCPService) previewTokens() int {
	if s.settings == nil {
		return config.Defaults().Context.ToolPreviewTokens
	}
	return s.settings.Get().Context.ToolPreviewTokens
}

// run runs a tool on an open project. Every result goes through
// tool.Output, as the agent's do: one over the preview size is stored and
// answered with a preview and a ref that read_ref reads on (cut on a rune
// boundary). The project card alone comes whole, as the agent gets it.
func (s *MCPService) run(ctx context.Context, env *tool.Env, name string, m map[string]json.RawMessage) mcpserver.ToolResult {
	p := env.Project
	var text string
	var err error
	whole := false
	switch name {
	case "project_card":
		text, err = view.Card(ctx, p.DB, time.Now())
		whole = true
	case "read_memory":
		text, err = s.readMemory(ctx, p, m)
	case "list_views":
		text, err = s.listConfigs(ctx, p, store.KindView, m)
	case "list_pages":
		text, err = s.listConfigs(ctx, p, store.KindPage, m)
	case "read_page":
		text, err = s.readPage(ctx, p, m)
	default:
		at, ok := mcpserver.Builtins()[name]
		if !ok || !slices.Contains(mcpserver.AgentTools, name) {
			return mcpserver.TextResult("there is no tool "+name, true)
		}
		if name == "search_history" {
			if _, ok := m["scope"]; ok {
				return mcpserver.TextResult("search_history searches the whole project here; it takes no scope", true)
			}
			m["scope"] = json.RawMessage(`"project"`)
		}
		rest, _ := json.Marshal(m)
		call := tool.Call{ID: id.New(), Args: rest, Env: env}
		r, err := tool.Run(ctx, at, call)
		out, err := tool.Output(ctx, call, name, 0, r, err)
		if err != nil {
			return failed(name, err)
		}
		return mcpserver.TextResult(out.Text, out.IsError)
	}
	var fix *mcpFix
	if errors.As(err, &fix) {
		return mcpserver.TextResult(fix.msg, true)
	}
	if err != nil {
		return failed(name, err)
	}
	out, err := tool.Output(ctx, tool.Call{ID: id.New(), Env: env}, name, 0, tool.Result{Text: text, Whole: whole}, nil)
	if err != nil {
		return failed(name, err)
	}
	return mcpserver.TextResult(out.Text, out.IsError)
}

// mcpFix is an error the calling model can fix, such as a wrong argument:
// its text is the result.
type mcpFix struct{ msg string }

func (e *mcpFix) Error() string { return e.msg }

func fixf(format string, a ...any) error { return &mcpFix{msg: fmt.Sprintf(format, a...)} }

// failed is a system failure: the model sees that it failed, the log the
// error.
func failed(name string, err error) mcpserver.ToolResult {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return mcpserver.TextResult(name+" was stopped before it finished.", true)
	}
	return mcpserver.TextResult(fmt.Sprintf("%s failed inside Jenab: %v", name, err), true)
}

// noArgs refuses arguments a tool doesn't take.
func noArgs(name string, m map[string]json.RawMessage, takes ...string) error {
	for k := range m {
		if !slices.Contains(takes, k) {
			return fixf("%s takes %s, not %s", name, strings.Join(append(slices.Clone(takes), "project"), ", "), k)
		}
	}
	return nil
}

// projectOffText is a call on a project the user keeps from other apps.
const projectOffText = "Jenab doesn't let other apps use this project: the user turned off \"Other apps can use this project\" in its settings. " +
	"Leave it alone, or ask the user to turn that on in Jenab, under the project's settings; then call the tool again."

// readOnlyText is a write while other apps may only read.
const readOnlyText = "Jenab lets other apps read its projects but not change them: Settings › General › Other apps (MCP) is Read only. " +
	"To write, the user chooses Read and change there in Jenab; then call the tool again."

// projectOn reports whether other apps may use project p: the user
// hasn't kept it from them in its settings.
func (s *MCPService) projectOn(p id.Project) bool {
	return s.settings == nil || s.settings.Get().MCPProjectOn(string(p))
}

// writesOn reports whether other apps may change projects: Other apps
// (MCP) is Read and change.
func (s *MCPService) writesOn() bool {
	return s.settings != nil && s.settings.Get().MCPWrites()
}

// visible are the projects other apps may use: those the user hasn't
// kept from them.
func (s *MCPService) visible(ps []store.ProjectEntry) []store.ProjectEntry {
	return slices.DeleteFunc(slices.Clone(ps), func(p store.ProjectEntry) bool { return !s.projectOn(p.ID) })
}

func (s *MCPService) listProjects(ctx context.Context) mcpserver.ToolResult {
	ps, err := s.projects.List(ctx)
	if err != nil {
		return failed("list_projects", err)
	}
	if len(ps) == 0 {
		return mcpserver.TextResult("There are no projects yet.", false)
	}
	if ps = s.visible(ps); len(ps) == 0 {
		return mcpserver.TextResult("There are no projects other apps may use: the user keeps each one from them in Jenab.", false)
	}
	var b strings.Builder
	b.WriteString("name | id | last opened\n")
	for _, p := range ps {
		last := "never"
		if !p.LastOpened.IsZero() {
			last = p.LastOpened.Local().Format("2006-01-02 15:04")
		}
		fmt.Fprintf(&b, "%s | %s | %s\n", p.Name, p.ID, last)
	}
	return mcpserver.TextResult(strings.TrimRight(b.String(), "\n"), false)
}

// resolve finds a project by ID or name (any case). With no name and one
// project, that one.
func (s *MCPService) resolve(ctx context.Context, name string) (id.Project, error) {
	ps, err := s.projects.List(ctx)
	if err != nil {
		return "", err
	}
	// A project kept from other apps isn't offered, but a call that
	// names it gets the text that says so (Call).
	shown := s.visible(ps)
	if len(ps) == 0 {
		return "", errors.New("there are no projects yet; create one in Jenab first")
	}
	names := make([]string, len(shown))
	for i, p := range shown {
		names[i] = p.Name
	}
	if strings.TrimSpace(name) == "" {
		switch len(shown) {
		case 1:
			return shown[0].ID, nil
		case 0:
			return "", errors.New("there are no projects other apps may use; the user can allow one in Jenab, under its settings")
		}
		return "", fmt.Errorf("say which project: %s", strings.Join(names, ", "))
	}
	var found []store.ProjectEntry
	for _, p := range ps {
		if string(p.ID) == name {
			return p.ID, nil
		}
		if strings.EqualFold(strings.TrimSpace(p.Name), strings.TrimSpace(name)) {
			found = append(found, p)
		}
	}
	if len(found) > 1 {
		// Only projects other apps may use are counted or offered: a name
		// kept from them by every project that has it finds one of them,
		// which Call refuses with projectOffText, saying nothing of how
		// many there are.
		v := s.visible(found)
		if len(v) == 0 {
			return found[0].ID, nil
		}
		found = v
	}
	switch len(found) {
	case 1:
		return found[0].ID, nil
	case 0:
		return "", fmt.Errorf("there is no project %q; the projects are: %s", name, strings.Join(names, ", "))
	}
	return "", fmt.Errorf("%d projects are named %q; give the ID from list_projects", len(found), name)
}

func (s *MCPService) readMemory(ctx context.Context, p *project.Project, m map[string]json.RawMessage) (string, error) {
	if err := noArgs("read_memory", m); err != nil {
		return "", err
	}
	secs, err := p.DB.Memory(ctx)
	if err != nil {
		return "", err
	}
	if len(secs) == 0 {
		return "The project's memory is empty.", nil
	}
	var b strings.Builder
	for _, sec := range secs {
		fmt.Fprintf(&b, "## %s (revision %d, by %s, %s)\n%s\n\n", sec.Section, sec.Revision, sec.Source,
			sec.UpdatedAt.Local().Format("2006-01-02 15:04"), strings.TrimSpace(sec.Content))
	}
	return strings.TrimRight(b.String(), "\n"), nil
}

func (s *MCPService) listConfigs(ctx context.Context, p *project.Project, kind store.ConfigKind, m map[string]json.RawMessage) (string, error) {
	if err := noArgs("list_"+string(kind)+"s", m); err != nil {
		return "", err
	}
	cs, err := p.DB.Configs(ctx, kind)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	n := 0
	for _, c := range cs {
		if !c.Live() {
			continue
		}
		if n == 0 {
			if kind == store.KindView {
				b.WriteString("id | type | title | revision\n")
			} else {
				b.WriteString("id | title | revision\n")
			}
		}
		n++
		if kind == store.KindView {
			fmt.Fprintf(&b, "%s | %s | %s | %d\n", c.ID, c.Type, c.Title, c.Revision)
		} else {
			fmt.Fprintf(&b, "%s | %s | %d\n", c.ID, c.Title, c.Revision)
		}
	}
	if n == 0 {
		return fmt.Sprintf("The project has no %ss.", kind), nil
	}
	return strings.TrimRight(b.String(), "\n"), nil
}

// readPage runs a page as the page screen does and gives its data as
// lower-case JSON: the page's filters with what they bound, then each
// block in its place on the page.
func (s *MCPService) readPage(ctx context.Context, p *project.Project, m map[string]json.RawMessage) (string, error) {
	if err := noArgs("read_page", m, "id", "filters"); err != nil {
		return "", err
	}
	var pid string
	if err := json.Unmarshal(m["id"], &pid); err != nil || pid == "" {
		return "", fixf("read_page needs id, the page's ID from list_pages")
	}
	var values viewrun.Values
	if raw, ok := m["filters"]; ok && string(raw) != "null" {
		if err := json.Unmarshal(raw, &values); err != nil {
			return "", fixf("filters must be an object of values by param, such as {\"coin\": \"BTC\"}")
		}
	}
	var mu sync.Mutex
	var filters []viewrun.Filter
	var blocks []viewrun.Block
	err := s.views.page(ctx, p, pid, viewrun.PageRequest{Values: values}, func(a viewrun.Answer) {
		mu.Lock()
		defer mu.Unlock()
		if a.Block == nil {
			filters = a.Filters
			return
		}
		blocks = append(blocks, *a.Block)
	})
	if errors.Is(err, store.ErrNotFound) {
		return "", fixf("there is no page %s; list_pages gives the pages", pid)
	}
	if err != nil {
		return "", err
	}
	slices.SortFunc(blocks, func(a, b viewrun.Block) int { return strings.Compare(a.Place, b.Place) })
	data := map[string]any{"page": pid}
	f, err := lowerJSON(filters)
	if err != nil {
		return "", fmt.Errorf("the page's filters: %w", err)
	}
	if !empty(f) {
		data["filters"] = f
	}
	bs := []any{}
	for _, b := range blocks {
		lb, err := lowerJSON(b)
		if err != nil {
			return "", fmt.Errorf("block %s (view %s): %w", b.Place, b.View, err)
		}
		bs = append(bs, lb)
	}
	data["blocks"] = bs
	out, err := json.Marshal(data)
	if err != nil {
		return "", err
	}
	// The page screen runs a table's first page only, so the data is
	// bounded; over the preview size, run gives a preview and a ref.
	return string(out), nil
}

// pageSkip are the fields of a page's run that only the page screen
// uses: how long a block took, the parameters it binds, row keys and row
// actions.
var pageSkip = map[string]bool{"took": true, "params": true, "keys": true, "actions": true}

// keepValue are the fields that hold the data itself: a filter's bound
// value and a stat's value. They stay even when null, "" or false, which
// say something there. A stat's change stays when it is set.
var keepValue = map[string]bool{"value": true}

// lowerJSON is v as JSON with snake_case keys ("PageSize" is
// "page_size"), without empty fields or pageSkip's. Values in lists, such
// as a row's cells, stay as they are, nulls included, and so do
// keepValue's.
func lowerJSON(v any) (any, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var x any
	if err := json.Unmarshal(b, &x); err != nil {
		return nil, err
	}
	return lowerKeys(x), nil
}

func lowerKeys(x any) any {
	switch t := x.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, v := range t {
			k = snake(k)
			if pageSkip[k] {
				continue
			}
			v = lowerKeys(v)
			// Empty after its own empty fields went, too.
			if empty(v) && !keepValue[k] {
				continue
			}
			out[k] = v
		}
		return out
	case []any:
		for i, v := range t {
			t[i] = lowerKeys(v)
		}
		return t
	}
	return x
}

// empty reports whether a field adds nothing: null, "", false or an
// empty list or object. Zero numbers stay: a total of 0 says something.
func empty(v any) bool {
	switch t := v.(type) {
	case nil:
		return true
	case string:
		return t == ""
	case bool:
		return !t
	case []any:
		return len(t) == 0
	case map[string]any:
		return len(t) == 0
	}
	return false
}

// snake is a Go field name in snake_case: "PageSize" is "page_size",
// "XAxis" is "x_axis".
func snake(s string) string {
	rs := []rune(s)
	var b strings.Builder
	for i, r := range rs {
		if unicode.IsUpper(r) {
			if i > 0 && (unicode.IsLower(rs[i-1]) || (i+1 < len(rs) && unicode.IsLower(rs[i+1]) && unicode.IsUpper(rs[i-1]))) {
				b.WriteByte('_')
			}
			r = unicode.ToLower(r)
		}
		b.WriteRune(r)
	}
	return b.String()
}
