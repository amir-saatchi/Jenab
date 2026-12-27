package config

import (
	"bytes"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v4"

	"github.com/amir-saatchi/jenab/internal/id"
)

// The settings that guard access or delete history are strict in doubt
// (TASK-102): one that is there and can't be used gets the strictest value,
// not the default, which may allow more than the user asked for.

// MaxKeepDays is the most scheduler.run_keep_days and run_preview_days
// take, 100 years: a value far above it would overflow a time.Duration, and
// delete the history it is to keep.
const MaxKeepDays = 36500

// Keep is how long step previews and runs are kept (SPEC 6.6).
func (s SchedulerSettings) Keep() (previews, runs time.Duration) {
	keep := func(days int) time.Duration {
		if days < 1 || days > MaxKeepDays {
			days = MaxKeepDays
		}
		return time.Duration(days) * 24 * time.Hour
	}
	return keep(s.RunPreviewDays), keep(s.RunKeepDays)
}

// strict gives every guarding setting its strictest value, for a file that
// says nothing of them that can be used.
func (s *Settings) strict() {
	s.MCP, s.MCPAsk, s.MCPOffUnread = MCPModeOff, MCPAskEvery, true
	s.Approvals.DefaultLevel = "strict"
	s.Scheduler.RunKeepDays, s.Scheduler.RunPreviewDays = MaxKeepDays, MaxKeepDays
	s.Scheduler.Paused, s.Scheduler.PausedUnread = true, true
	s.Downloads.AllowedMIME = []string{}
}

// unusable are the settings for a file that can't be parsed, or read (src
// is nil).
func unusable(src []byte) Settings {
	s := noFolder()
	s.strict()
	if src != nil {
		s.MCPOffUnread, s.Scheduler.Paused, s.Scheduler.PausedUnread = false, false, false
		s.Downloads = Defaults().Downloads
		s.heed(src)
		// Nothing else tells which projects are kept from other apps.
		s.MCPOffUnread = s.MCPOffUnread || len(s.MCPOff) > 0
		s.Scheduler.Paused = s.Scheduler.Paused || s.Scheduler.PausedUnread
	}
	return s
}

// guards are the guarding settings, each with how s takes the stricter of
// its own value and t's. It reports whether s changed.
var guards = []struct {
	path    string
	tighten func(s, t *Settings) bool
}{
	{"scheduler.paused", func(s, t *Settings) bool {
		was, now := s.Scheduler, &s.Scheduler
		if t.Scheduler.PausedUnread {
			now.PausedUnread = true // Pause all stays as it is
		} else if t.Scheduler.Paused {
			now.Paused, now.PausedUnread = true, false // no doubt any more
		}
		return *now != was
	}},
	{"mcp", func(s, t *Settings) bool { return stricter(&s.MCP, t.MCP, MCPModeChange, MCPModeRead, MCPModeOff) }},
	{"mcp_ask", func(s, t *Settings) bool {
		return stricter(&s.MCPAsk, t.MCPAsk, MCPAskNever, MCPAskAlways, MCPAskEvery)
	}},
	{"mcp_off", func(s, t *Settings) bool {
		more := slices.DeleteFunc(slices.Clone(t.MCPOff), func(p string) bool { return slices.Contains(s.MCPOff, p) })
		changed := len(more) > 0 || t.MCPOffUnread && !s.MCPOffUnread
		s.MCPOff = slices.Concat(s.MCPOff, more)
		s.MCPOffUnread = s.MCPOffUnread || t.MCPOffUnread
		return changed
	}},
	{"approvals.default_level", func(s, t *Settings) bool {
		return stricter(&s.Approvals.DefaultLevel, t.Approvals.DefaultLevel, "auto", "standard", "strict")
	}},
	{"scheduler.run_preview_days", func(s, t *Settings) bool { return longer(&s.Scheduler.RunPreviewDays, t.Scheduler.RunPreviewDays) }},
	{"scheduler.run_keep_days", func(s, t *Settings) bool { return longer(&s.Scheduler.RunKeepDays, t.Scheduler.RunKeepDays) }},
	{"downloads.allowed_mime", func(s, t *Settings) bool {
		if !slices.ContainsFunc(s.Downloads.AllowedMIME, func(p string) bool { return !t.Downloads.Allows(p) }) {
			return false // t allows all of it
		}
		both := DownloadSettings{AllowedMIME: []string{}}
		for _, p := range slices.Concat(s.Downloads.AllowedMIME, t.Downloads.AllowedMIME) {
			if s.Downloads.Allows(p) && t.Downloads.Allows(p) && !both.Allows(p) {
				both.AllowedMIME = append(both.AllowedMIME, p)
			}
		}
		s.Downloads = both
		return true
	}},
}

// stricter sets v to t if that comes later in order.
func stricter(v *string, t string, order ...string) bool {
	if i := slices.Index(order, *v); i < 0 || slices.Index(order, t) <= i {
		return false
	}
	*v = t
	return true
}

func longer(v *int, t int) bool {
	if t <= *v {
		return false
	}
	*v = t
	return true
}

// Tighten gives s every guarding setting that is stricter in t, or only
// those at paths, and returns the paths of those it changed. It changes no
// list s shares with other settings.
func (s *Settings) Tighten(t Settings, paths ...string) (changed []string) {
	for _, g := range guards {
		if (len(paths) == 0 || slices.Contains(paths, g.path)) && g.tighten(s, &t) {
			changed = append(changed, g.path)
		}
	}
	return changed
}

// heed makes s as strict as the lines of src ask for. src can't be parsed,
// so each line that names a guarding setting is judged by itself, with the
// lines that belong to it, as guard would: one that can't be read is in
// doubt. A line that asks for less than s has changes nothing.
func (s *Settings) heed(src []byte) (changed []string) {
	if bytes.IndexByte(src, 0) >= 0 { // not text
		var t Settings
		t.strict()
		return s.Tighten(t)
	}
	lines := strings.Split(strings.ReplaceAll(string(src), "\r\n", "\n"), "\n")
	for i, line := range lines {
		for _, at := range keyWords(line) {
			word := keyWord.FindString(line[at:])
			for _, g := range guards {
				group, name, nested := strings.Cut(g.path, ".")
				if !nested {
					group, name = "", g.path
				}
				if !strings.EqualFold(word, name) && (len(name) < 4 || !near(word, name)) {
					continue // mcp is too short for a typo
				}
				t := judge(group, name, block(lines[i:], at))
				for _, p := range s.Tighten(t, g.path) {
					if !slices.Contains(changed, p) {
						changed = append(changed, p)
					}
				}
			}
		}
	}
	return changed
}

var (
	keyWord   = regexp.MustCompile(`^[\w-]+`)
	keyColon  = regexp.MustCompile(`([\w-]+)["']?[ \t]*:`)
	firstWord = regexp.MustCompile(`^[\s{,?"'-]*([\w-]+)`)
	comment   = regexp.MustCompile(`(^|\s)#`)
)

// keyWords returns where line has a word that is a key or, as the first of
// the line, may be meant for one.
func keyWords(line string) (at []int) {
	if c := comment.FindStringIndex(line); c != nil {
		if before := line[:c[0]]; strings.Count(before, `"`)%2 == 0 && strings.Count(before, "'")%2 == 0 {
			line = before
		}
	}
	if m := firstWord.FindStringSubmatchIndex(line); m != nil {
		at = append(at, m[2])
	}
	for _, m := range keyColon.FindAllStringSubmatchIndex(line, -1) {
		if !slices.Contains(at, m[2]) {
			at = append(at, m[2])
		}
	}
	return at
}

// block is the setting whose key is at in the first of lines: the rest of
// that line, and the lines after it that are further in or are its list.
func block(lines []string, at int) string {
	in := func(l string) int { return len(l) - len(strings.TrimLeft(l, " \t")) }
	indent := in(lines[0])
	first := lines[0][at:]
	if at > 0 && (lines[0][at-1] == '"' || lines[0][at-1] == '\'') {
		first = lines[0][at-1:]
	}
	out := []string{first}
	for _, l := range lines[1:] {
		if text := strings.TrimSpace(l); text == "" || text[0] == '#' {
			continue
		} else if in(l) < indent || in(l) == indent && text[0] != '-' {
			break
		}
		out = append(out, l[indent:])
	}
	return strings.Join(out, "\n")
}

// judge returns the settings text gives, which is to have only the setting
// name of group ("" is none). One that can't be read is in doubt.
func judge(group, name, text string) Settings {
	for _, text := range []string{text, name + ":"} {
		if group != "" {
			text = group + ":\n  " + strings.ReplaceAll(text, "\n", "\n  ")
		}
		if root, err := parseRoot([]byte(text)); err == nil && root != nil {
			if s, _, err := decode(root); err == nil {
				return s
			}
		}
	}
	s := Defaults()
	s.strict()
	return s
}

// guard makes the guarding settings decoded from root strict where root
// leaves them in doubt. It returns ps, the problems found so far, with what
// was wrong and what is in force instead of what the decoder said.
func (s *Settings) guard(root *yaml.Node, ps []Problem) []Problem {
	unknown := unknownKeys(root, settingsType, "")
	bad := func(path, why, now string) {
		line := 0
		if k := deepest(root, path); k != nil {
			line = k.Line
		} else if v, _ := value(root, path); v != nil {
			line = v.Line // from a merge key
		}
		ps = append(ps, Problem{Path: path, Line: line, Msg: why + "; " + now})
	}
	// doubt says why the value at path can't be used, or "". That takes the
	// place of what the decoder said of it.
	doubt := func(path string, into any) string {
		v, ok := value(root, path)
		switch {
		case !ok:
			group, _, _ := strings.Cut(path, ".")
			if f, _ := fieldByKey(settingsType, group); f.Type.NumField() == 1 {
				_, v = lookup(root, group)
				ps = unsay(ps, v, reflect.New(f.Type).Interface())
			}
			return "it can't be read"
		case v == nil:
			return misspelt(unknown, path)
		case noValue(v):
			return "it has no value"
		case v.Decode(into) != nil:
			ps = unsay(ps, v, into)
			return "it can't be read"
		}
		return ""
	}
	oneOf := func(path string, v *string, strictest string, allowed ...string) {
		var own string
		why := doubt(path, &own)
		if why == "" && !slices.Contains(allowed, *v) {
			why = fmt.Sprintf("%q is not one of %s", *v, strings.Join(allowed, ", "))
		}
		if why != "" {
			*v = strictest
			bad(path, why, fmt.Sprintf("the strictest value, %s, is used", strictest))
		}
	}
	keep := func(path, what string, v *int) {
		var own int
		why := doubt(path, &own)
		switch {
		case why != "":
		case *v < 1:
			why = fmt.Sprintf("%d is below 1", *v)
		case *v > MaxKeepDays:
			why = fmt.Sprintf("%d is above %d", *v, MaxKeepDays)
		default:
			return
		}
		*v = MaxKeepDays
		bad(path, why, fmt.Sprintf("%s are kept for %d days, the longest there is", what, MaxKeepDays))
	}

	oneOf("mcp_ask", &s.MCPAsk, MCPAskEvery, MCPAskNever, MCPAskAlways, MCPAskEvery)
	oneOf("approvals.default_level", &s.Approvals.DefaultLevel, "strict", "strict", "standard", "auto")
	keep("scheduler.run_preview_days", "the previews of runs", &s.Scheduler.RunPreviewDays)
	keep("scheduler.run_keep_days", "runs", &s.Scheduler.RunKeepDays)

	var types []string
	if why := doubt("downloads.allowed_mime", &types); why != "" {
		s.Downloads.AllowedMIME = []string{}
		bad("downloads.allowed_mime", why, "no file type is allowed until it is a list of types")
	}

	var paused bool
	if why := doubt("scheduler.paused", &paused); why != "" {
		s.Scheduler.Paused, s.Scheduler.PausedUnread = true, true
		bad("scheduler.paused", why, "no run is to start by mistake, so every schedule is paused when the app starts, and Pause all stays as it is while it runs,"+
			" until you use Resume all or Pause all in the app, or write true or false here")
	}

	var off []string
	why := doubt("mcp_off", &off)
	if v, _ := value(root, "mcp_off"); why == "" && v != nil {
		if v.Alias != nil {
			v = v.Alias
		}
		// A project's name, or an ID with a typo, would keep nothing.
		if i := slices.IndexFunc(off, func(p string) bool { return !id.Valid(p) }); i >= 0 {
			why = fmt.Sprintf("%q is not a project's ID", off[i])
		} else if len(off) < len(v.Content) {
			why = "an entry with no value is not a project's ID"
		}
	}
	if why == "" {
		why = misspelt(unknown, "mcp_off")
	}
	if why != "" {
		s.MCPOff, s.MCPOffUnread = []string{}, true
		now := "it may keep a project from other apps, so other apps (MCP) are off until it is corrected in config.yaml: a list of projects' IDs, or [] for none"
		if s.MCP == MCPModeRead || s.MCP == MCPModeChange {
			// The app shows Off already, so choosing that changes nothing.
			now += ". Once it is, mcp: " + s.MCP + " here applies again; to keep other apps off, write mcp: off there too"
		}
		bad("mcp_off", why, now)
	}
	return ps
}

// value finds the setting at a dotted path as the decoder does, also
// through an alias or a merge key. v is nil if the file doesn't have it; ok
// is off if what holds it can't be read.
func value(root *yaml.Node, path string) (v *yaml.Node, ok bool) {
	v = root
	for key := range strings.SplitSeq(path, ".") {
		var m map[string]yaml.Node
		if v.Decode(&m) != nil {
			return nil, false
		}
		n, there := m[key]
		if !there {
			return nil, true
		}
		v = &n
	}
	return v, true
}

// deepest returns the last key of a dotted path that n has.
func deepest(n *yaml.Node, path string) (k *yaml.Node) {
	for key := range strings.SplitSeq(path, ".") {
		nk, nv := lookup(n, key)
		if nk == nil {
			break
		}
		k, n = nk, nv
	}
	return k
}

// defaultUsed ends what is said of a value that isn't a guarding setting's.
const defaultUsed = "; the default is used"

// unsay takes out of ps what the decoder said of v, a value for into that
// can't be read, and nothing it said of others on the same line.
func unsay(ps []Problem, v *yaml.Node, into any) []Problem {
	var te *yaml.TypeError
	if v == nil || !errors.As(v.Decode(into), &te) {
		return ps
	}
	for _, msg := range te.Errors {
		p := typeProblem(msg)
		if i := slices.IndexFunc(ps, func(q Problem) bool { return q.Path == "" && q.Line == p.Line && q.Msg == p.Msg+defaultUsed }); i >= 0 {
			ps = slices.Delete(ps, i, i+1)
		}
	}
	return ps
}

// misspelt finds a key the app doesn't know that may be the setting at path
// with a typo, or in the wrong place, or its group's name with a typo, and
// says so. "" is none.
func misspelt(unknown []Problem, path string) string {
	group, name, nested := strings.Cut(path, ".")
	if !nested {
		group, name = "", path
	}
	for _, u := range unknown {
		key := u.Path[strings.LastIndex(u.Path, ".")+1:]
		switch {
		case near(key, name):
			return fmt.Sprintf("%q on line %d may be meant for it", u.Path, u.Line)
		case nested && key == u.Path && near(key, group):
			return fmt.Sprintf("%q on line %d may be meant for %s", u.Path, u.Line, group)
		}
	}
	return ""
}

// near reports whether a is b with at most two letters wrong, missing or
// too many. Case, and - for _, don't count.
func near(a, b string) bool {
	a = strings.ReplaceAll(strings.ToLower(a), "-", "_")
	if d := len(a) - len(b); d < -2 || d > 2 {
		return false
	}
	row := make([]int, len(b)+1)
	for j := range row {
		row[j] = j
	}
	for i := range len(a) {
		diag := row[0]
		row[0] = i + 1
		for j := range len(b) {
			cost := diag
			if a[i] != b[j] {
				cost++
			}
			diag = row[j+1]
			row[j+1] = min(cost, row[j]+1, diag+1)
		}
	}
	return row[len(b)] <= 2
}

// keyTwiceMsg is in what the decoder says of a key that is there twice.
const keyTwiceMsg = "already defined at line"

// TwiceError is a settings file with a key twice. Nobody can say which of
// the two counts, so it isn't saved over: any choice could lose a value
// without a word (TASK-102).
type TwiceError struct {
	Line int
	Key  string // in quotes
	At   int    // the line it is on already
}

func (e *TwiceError) Error() string {
	return fmt.Sprintf("nothing was saved, since config.yaml has a setting twice: line %d: %s is on line %d already. Remove one of the two, then save again", e.Line, e.Key, e.At)
}

// findTwice returns the first key of root that is there twice where a setting
// is read, or nil. data_folder isn't one: a save keeps its lines, or
// settles them (File.Save).
func findTwice(root *yaml.Node) error {
	read := *root
	if keys := folderKeys(root); len(keys) > 1 {
		read.Content = without(root, keys)
	}
	var s Settings
	var te *yaml.TypeError
	if !errors.As(read.Decode(&s), &te) {
		return nil
	}
	for _, msg := range te.Errors {
		p := typeProblem(msg)
		if before, at, ok := strings.Cut(p.Msg, " "+keyTwiceMsg+" "); ok {
			e := &TwiceError{Line: p.Line, Key: strings.TrimPrefix(before, "mapping key ")}
			_, _ = fmt.Sscanf(at, "%d", &e.At)
			return e
		}
	}
	return nil
}
