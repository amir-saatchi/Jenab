package workspace

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// errStop ends a walk early.
var errStop = errors.New("workspace: stop")

// walk visits the shown files and folders under dir, depth first in name
// order: not in .git/, blocked, ignored or links, which a walk never
// follows, as git doesn't. A folder that can't be read is passed over.
// late, when set, is asked before each entry, shown or not, and ends the
// walk when it says so; skip, when set, gets each entry left out.
func (r *Root) walk(ctx context.Context, dir string, late func() bool, skip func(e Entry), fn func(e Entry) error) error {
	f, err := r.root.Open(dotted(dir))
	if err != nil {
		return nil
	}
	ds, err := f.ReadDir(-1)
	f.Close()
	if err != nil {
		return nil
	}
	slices.SortFunc(ds, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	for _, d := range ds {
		if err := ctx.Err(); err != nil {
			return err
		}
		if late != nil && late() {
			return errStop
		}
		if !r.ok(dir, d) {
			if skip != nil {
				skip(Entry{Path: join(dir, d.Name()), Dir: d.IsDir()})
			}
			continue
		}
		e := Entry{Path: join(dir, d.Name()), Dir: d.IsDir()}
		if !e.Dir {
			if fi, err := d.Info(); err == nil {
				e.Size = fi.Size()
			}
		}
		if err := fn(e); err != nil {
			return err
		}
		if e.Dir {
			if err := r.walk(ctx, e.Path, late, skip, fn); err != nil {
				return err
			}
		}
	}
	return nil
}

// Pattern is a glob for list_files and search_code, in .gitignore syntax:
// without a slash it matches a name at any depth (*.go), with one it
// matches the path from the folder searched (cmd/**/*.go).
type Pattern struct{ rule rule }

// ParsePattern parses a glob; "" matches everything.
func (r *Root) ParsePattern(glob string) (*Pattern, error) {
	g := strings.TrimSpace(strings.ReplaceAll(glob, `\`, "/"))
	if g == "" {
		return nil, nil
	}
	if strings.HasPrefix(g, "!") {
		return nil, fmt.Errorf("the pattern %q can't start with !", glob)
	}
	x, ok, err := parseRule(g, r.fold)
	if err != nil {
		return nil, fmt.Errorf("the pattern %q isn't a glob: %v", glob, errors.Unwrap(err))
	}
	if !ok {
		return nil, nil
	}
	return &Pattern{rule: x}, nil
}

// Match reports whether a path relative to the folder searched matches;
// a nil Pattern matches everything.
func (p *Pattern) Match(rel string, dir bool) bool { return p == nil || p.rule.match(rel, dir) }

// Listing is what is under a folder.
type Listing struct {
	Dir     string  // the folder, as the folder names it; "" is the top
	Entries []Entry // folders first, then files, by name; or a walk's order
	Hidden  int     // entries left out: in .git/, blocked, ignored, or links; with a pattern, those it matches
	More    bool    // the list stopped at its most entries
	TimedUp bool    // the walk stopped at its time limit
}

// ListOptions bound a listing.
type ListOptions struct {
	Max  int           // the most entries
	Time time.Duration // the longest a walk with a pattern runs
	// Now is the clock for Time; nil is time.Now.
	Now func() time.Time
}

// List lists folder p: its own entries when pattern is "", else every
// file and folder under it that matches pattern.
func (r *Root) List(ctx context.Context, p, pattern string, o ListOptions) (Listing, error) {
	e, err := r.Resolve(p)
	if err != nil {
		return Listing{}, err
	}
	if !e.Dir {
		return Listing{}, errorf(p, NotDir, "%s is a file, not a folder: use read_file to read it", p)
	}
	pat, err := r.ParsePattern(pattern)
	if err != nil {
		return Listing{}, errorf(p, NotFound, "%s", err)
	}
	l := Listing{Dir: e.Path}
	if pat == nil {
		return r.children(l, o.Max, true)
	}
	now := o.Now
	if now == nil {
		now = time.Now
	}
	deadline := now().Add(o.Time)
	late := func() bool {
		if o.Time > 0 && !now().Before(deadline) {
			l.TimedUp = true
			return true
		}
		return false
	}
	err = r.walk(ctx, e.Path, late, func(x Entry) {
		if pat.Match(below(e.Path, x.Path), x.Dir) {
			l.Hidden++
		}
	}, func(x Entry) error {
		if !pat.Match(below(e.Path, x.Path), x.Dir) {
			return nil
		}
		if len(l.Entries) == o.Max {
			l.More = true
			return errStop
		}
		if !x.Dir {
			x.HardLinked, x.LinksUnknown = r.multiNamed(x.Path)
		}
		l.Entries = append(l.Entries, x)
		return nil
	})
	if err != nil && !errors.Is(err, errStop) {
		return Listing{}, err
	}
	return l, nil
}

// children lists l.Dir's own entries. A link is shown with where it
// leads when that is inside the folder and shown itself. With mark, the
// files shown are checked for hard links.
func (r *Root) children(l Listing, max int, mark bool) (Listing, error) {
	names, err := r.list(l.Dir)
	if err != nil {
		return Listing{}, err
	}
	for _, n := range names {
		rel := join(l.Dir, n)
		fi, err := r.root.Lstat(rel)
		if err != nil || r.visible("", rel, fi.IsDir()) != nil {
			l.Hidden++
			continue
		}
		x := Entry{Path: rel, Dir: fi.IsDir()}
		switch m := fi.Mode(); {
		case m&fs.ModeSymlink != 0 || !m.IsDir() && !m.IsRegular():
			t, err := r.Resolve(rel)
			if err != nil {
				l.Hidden++
				continue
			}
			x.Dir, x.Size, x.Link = t.Dir, t.Size, t.Path
		case !x.Dir:
			x.Size = fi.Size()
		}
		l.Entries = append(l.Entries, x)
	}
	slices.SortFunc(l.Entries, func(a, b Entry) int {
		if a.Dir != b.Dir {
			if a.Dir {
				return -1
			}
			return 1
		}
		return strings.Compare(strings.ToLower(a.Path), strings.ToLower(b.Path))
	})
	if max > 0 && len(l.Entries) > max {
		l.Entries, l.More = l.Entries[:max], true
	}
	for i, x := range l.Entries {
		if mark && !x.Dir {
			at := x.Path
			if x.Link != "" {
				at = x.Link
			}
			l.Entries[i].HardLinked, l.Entries[i].LinksUnknown = r.multiNamed(at)
		}
	}
	return l, nil
}

// multiNamed reports whether the file rel has more than one name, a hard
// link, or whether that can't be told: read_file and search_code read
// neither.
func (r *Root) multiNamed(rel string) (multi, unknown bool) {
	fi, err := r.root.Lstat(rel)
	if err != nil {
		return false, true
	}
	if n, ok := linksOf(fi); ok {
		return n > 1, false
	}
	f, err := r.root.Open(rel)
	if err != nil {
		return false, true
	}
	defer f.Close()
	n, err := links(f)
	if err != nil {
		return false, true
	}
	return n > 1, false
}

// below is rel relative to folder dir, which holds it.
func below(dir, rel string) string {
	if dir == "" {
		return rel
	}
	return strings.TrimPrefix(rel, dir+"/")
}

// Match is one line that matched a search.
type Match struct {
	Path string // as the folder names it
	Line int    // from 1
	Text string // the line, or the part of a long line around the match
}

// SearchOptions bound a search.
type SearchOptions struct {
	MaxMatches   int           // stop after this many matches
	Time         time.Duration // stop after this long
	MaxFileBytes int64         // files larger than this are passed over
	// Now is the clock for Time; nil is time.Now.
	Now func() time.Time
}

// Stop is why a search stopped before its end.
type Stop string

const (
	StopMatches Stop = "matches"
	StopTime    Stop = "time"
)

// Searched is a search's outcome.
type Searched struct {
	Matches []Match
	Files   int // text files searched
	Skipped int // files passed over: binary, larger than MaxFileBytes, or unreadable
	Linked  int // hard-linked files, and files whose links couldn't be checked, which aren't read
	// LongLines are lines longer than MaxLineBytes, searched in their
	// first MaxLineBytes only.
	LongLines int
	Stopped   Stop // "" when the search ran to its end
}

// snippetBytes is about the most of a long line a match shows.
const snippetBytes = 200

// MaxLineBytes is the most of one line a search matches, so a huge line,
// as in minified code, can't hold a search past its time limit.
const MaxLineBytes = 64 << 10

// Search finds the lines that match re in the text files under p, or in
// the file p, that match glob, until o's limits.
func (r *Root) Search(ctx context.Context, re *regexp.Regexp, p, glob string, o SearchOptions) (Searched, error) {
	e, err := r.Resolve(p)
	if err != nil {
		return Searched{}, err
	}
	pat, err := r.ParsePattern(glob)
	if err != nil {
		return Searched{}, errorf(glob, NotFound, "%s", err)
	}
	var s Searched
	now := o.Now
	if now == nil {
		now = time.Now
	}
	deadline := now().Add(o.Time)
	late := func() bool {
		if o.Time > 0 && !now().Before(deadline) {
			s.Stopped = StopTime
			return true
		}
		return false
	}
	if !e.Dir {
		if !late() {
			err = r.searchFile(ctx, re, p, e, o, &s, late)
		}
	} else {
		err = r.walk(ctx, e.Path, late, nil, func(x Entry) error {
			if x.Dir || !pat.Match(below(e.Path, x.Path), false) {
				return nil
			}
			return r.searchFile(ctx, re, x.Path, x, o, &s, late)
		})
	}
	if err != nil && !errors.Is(err, errStop) {
		return Searched{}, err
	}
	return s, nil
}

// searchFile adds file x's matches to s; errStop once a limit is reached.
// given is its path as the agent wrote it.
func (r *Root) searchFile(ctx context.Context, re *regexp.Regexp, given string, x Entry, o SearchOptions, s *Searched, late func() bool) error {
	if o.MaxFileBytes > 0 && x.Size > o.MaxFileBytes {
		s.Skipped++
		return nil
	}
	f, _, err := r.opened(given, x.Path)
	switch {
	case IsKind(err, HardLinked):
		s.Linked++
		return nil
	case err != nil:
		s.Skipped++
		return nil
	}
	limit := o.MaxFileBytes
	if limit <= 0 {
		limit = math.MaxInt64
	}
	data, err := io.ReadAll(io.LimitReader(f, limit))
	f.Close()
	if err != nil {
		s.Skipped++
		return nil
	}
	text, ok := decode(data)
	if !ok {
		s.Skipped++
		return nil
	}
	s.Files++
	n, since := 0, 0
	for line := range strings.Lines(text) {
		n++
		// The clock every 256 lines, and before each long line.
		if since += len(line); n%256 == 0 || since >= MaxLineBytes {
			since = 0
			if err := ctx.Err(); err != nil {
				return err
			}
			if late() {
				return errStop
			}
		}
		line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
		if len(line) > MaxLineBytes {
			cut := MaxLineBytes
			for cut > 0 && !utf8.RuneStart(line[cut]) {
				cut--
			}
			line = line[:cut]
			s.LongLines++
		}
		loc := re.FindStringIndex(line)
		if loc == nil {
			continue
		}
		if len(s.Matches) == o.MaxMatches {
			s.Stopped = StopMatches
			return errStop
		}
		s.Matches = append(s.Matches, Match{Path: x.Path, Line: n, Text: snippet(line, loc)})
	}
	return nil
}

// snippet is line for a match at loc: whole, without its indent, when it
// is short; else about snippetBytes around the match, with … where it was
// cut.
func snippet(line string, loc []int) string {
	t := strings.TrimSpace(line)
	if len(t) <= snippetBytes {
		return oneLine(t)
	}
	from := max(loc[0]-snippetBytes/4, 0)
	to := min(from+snippetBytes, len(line))
	for from > 0 && !utf8.RuneStart(line[from]) {
		from--
	}
	for to < len(line) && !utf8.RuneStart(line[to]) {
		to++
	}
	out := strings.TrimSpace(line[from:to])
	if from > 0 {
		out = "…" + out
	}
	if to < len(line) {
		out += "…"
	}
	return oneLine(out)
}

// breaks are what can end a line inside a line of a file, written as
// escapes in a match's text, so it can't fake a line of the result.
var breaks = strings.NewReplacer("\r", `\r`, "\u0085", `\u0085`, "\u2028", `\u2028`, "\u2029", `\u2029`)

func oneLine(s string) string { return breaks.Replace(s) }
