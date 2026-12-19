package project

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/store"
	"github.com/amir-saatchi/jenab/internal/workspace"
)

// The workspace (SPEC 8.5): one folder on disk a project links, which the
// agent can read but not change. Its path is machine-specific, so it is
// kept in registry.db and never in the project folder or its exports; the
// blocked list belongs to the project, in _jenab_meta.

// metaBlocked is the workspace's blocked list, as JSON; missing is
// workspace.DefaultBlocked.
const metaBlocked = "workspace_blocked"

// WorkspaceFolder is the folder the project links, "" for none.
func (p *Project) WorkspaceFolder(ctx context.Context) (string, error) {
	if p.Registry == nil {
		return "", nil
	}
	e, err := p.Registry.Project(ctx, p.ID)
	if errors.Is(err, store.ErrNotFound) {
		return "", nil
	}
	return e.Workspace, err
}

// WorkspaceBlocked is the project's blocked list, and whether it is the
// default one.
func (p *Project) WorkspaceBlocked(ctx context.Context) ([]string, bool, error) {
	meta, err := p.DB.Meta(ctx)
	if err != nil {
		return nil, false, err
	}
	v, ok := meta[metaBlocked]
	if !ok || v == "" {
		return slices.Clone(workspace.DefaultBlocked), true, nil
	}
	var out []string
	if err := json.Unmarshal([]byte(v), &out); err != nil {
		return nil, false, fmt.Errorf("project: %s: %w", metaBlocked, err)
	}
	return out, false, nil
}

// BlockedError is a blocked list with a line that isn't a pattern.
type BlockedError struct{ Err error }

func (e *BlockedError) Error() string { return strings.TrimPrefix(e.Err.Error(), "workspace: ") }
func (e *BlockedError) Unwrap() error { return e.Err }

// SetWorkspaceBlocked replaces the blocked list and returns it as stored:
// trimmed, without empty lines or repeats. Nil goes back to the default.
// A line that isn't a pattern is a *BlockedError, and nothing changes.
func (p *Project) SetWorkspaceBlocked(ctx context.Context, patterns []string) ([]string, error) {
	if patterns == nil {
		return slices.Clone(workspace.DefaultBlocked), p.DB.SetMeta(ctx, map[string]string{metaBlocked: ""})
	}
	out := []string{}
	for _, s := range patterns {
		if s = strings.TrimSpace(s); s != "" && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	if err := workspace.CheckBlocked(out); err != nil {
		return nil, &BlockedError{Err: err}
	}
	b, err := json.Marshal(out)
	if err != nil {
		return nil, err
	}
	return out, p.DB.SetMeta(ctx, map[string]string{metaBlocked: string(b)})
}

// ErrNoWorkspace is a workspace tool called in a project that links no
// folder.
var ErrNoWorkspace = errors.New("project: no folder is linked")

// Workspace opens the linked folder with the project's blocked list for
// one call; the caller closes it. ErrNoWorkspace when none is linked. The
// folder is checked again each time (checkLinked): since it was linked it
// may have become a link into the app's data, or a project may have been
// made inside it. That is a *WorkspaceError.
func (p *Project) Workspace(ctx context.Context) (*workspace.Root, error) {
	dir, err := p.WorkspaceFolder(ctx)
	if err != nil {
		return nil, err
	}
	if dir == "" {
		return nil, ErrNoWorkspace
	}
	real := ""
	if p.m != nil {
		if real, err = p.m.checkLinked(ctx, dir); err != nil {
			return nil, err
		}
	}
	blocked, _, err := p.WorkspaceBlocked(ctx)
	if err != nil {
		return nil, err
	}
	r, err := workspace.Open(dir, blocked)
	if err != nil {
		return nil, err
	}
	// The folder opened must be the one checked, should it change between.
	if f := r.Final(); real != "" && f != "" && !samePath(f, real) {
		r.Close()
		return nil, &WorkspaceError{Msg: "The linked folder changed while it was opened. Try again."}
	}
	return r, nil
}

// WorkspaceError is a folder that can't be linked, with the reason for
// the user.
type WorkspaceError struct{ Msg string }

func (e *WorkspaceError) Error() string { return e.Msg }

// LinkWorkspace links folder dir to project pid, or unlinks it when dir
// is "", and returns the path as stored. The folder must exist and be
// outside the app's own folders: the data folder, the app's folder and
// every project's folder, so the agent never reads a project's files
// through it. Its path goes into registry.db only.
func (m *Manager) LinkWorkspace(ctx context.Context, pid id.Project, dir string) (string, error) {
	if dir = strings.TrimSpace(dir); dir != "" {
		var err error
		if dir, _, err = m.checkWorkspace(ctx, dir); err != nil {
			return "", err
		}
	}
	if err := m.d.Registry.SetWorkspace(ctx, pid, dir); err != nil {
		return "", err
	}
	return dir, nil
}

// checkWorkspace checks folder dir for LinkWorkspace and returns it
// cleaned, with real, where it leads after every link and junction on
// the way. Both must be outside the app's own folders and hold none, as
// those folders are and as they lead, so a link can't lead into a
// project's files.
func (m *Manager) checkWorkspace(ctx context.Context, dir string) (clean, real string, err error) {
	if !filepath.IsAbs(dir) {
		return "", "", &WorkspaceError{Msg: "Choose a full path to a folder."}
	}
	dir = filepath.Clean(dir)
	fi, err := os.Stat(dir)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return "", "", &WorkspaceError{Msg: "There is no folder at " + dir + "."}
	case err != nil:
		return "", "", &WorkspaceError{Msg: "The folder can't be read: " + err.Error()}
	case !fi.IsDir():
		return "", "", &WorkspaceError{Msg: dir + " is a file. Choose a folder."}
	}
	real, err = workspace.FinalPath(dir)
	if err != nil {
		return "", "", &WorkspaceError{Msg: "The folder can't be read: " + err.Error()}
	}
	own, err := m.ownFolders(ctx)
	if err != nil {
		return "", "", err
	}
	fs := statCache{}
	for _, o := range own {
		ways := []string{o}
		if f, err := workspace.FinalPath(o); err == nil {
			ways = append(ways, f)
		}
		for _, a := range []string{dir, real} {
			for _, b := range ways {
				if fs.same(a, b) || fs.inside(a, b) || fs.inside(b, a) {
					return "", "", ownError(o)
				}
			}
		}
	}
	return dir, real, nil
}

// statCache is samePath and inside for one check, with each path's
// os.Stat read once: the project folders share their ancestors, so a
// check of many reads few.
type statCache map[string]os.FileInfo

func (c statCache) stat(p string) os.FileInfo {
	fi, ok := c[p]
	if !ok {
		fi, _ = os.Stat(p)
		c[p] = fi
	}
	return fi
}

// same is samePath: the file system decides when both exist, else the
// paths, without case where the system ignores it.
func (c statCache) same(a, b string) bool {
	if sa, sb := c.stat(a), c.stat(b); sa != nil && sb != nil {
		return os.SameFile(sa, sb)
	}
	return overlapText(a, b, false)
}

// inside reports whether folder a is somewhere below folder b.
func (c statCache) inside(a, b string) bool {
	a, err := filepath.Abs(a)
	if err != nil {
		return false
	}
	for d := filepath.Dir(a); d != a; a, d = d, filepath.Dir(d) {
		if c.same(d, b) {
			return true
		}
	}
	return false
}

// checkLinked is the check of a linked folder at each use, which must be
// quick, as every workspace tool call and every project card runs it:
// the folder's and each own folder's final paths, compared as text, and
// the file system asked only whether the folder is one of them. The final
// paths have every link, junction, short name and case resolved, so the
// text decides the rest. LinkWorkspace runs the full check. It returns
// where dir leads.
func (m *Manager) checkLinked(ctx context.Context, dir string) (string, error) {
	real, err := workspace.FinalPath(dir)
	if err != nil {
		return "", &WorkspaceError{Msg: "The linked folder can't be read: " + err.Error()}
	}
	fi, err := os.Stat(real)
	if err != nil {
		return "", &WorkspaceError{Msg: "The linked folder can't be read: " + err.Error()}
	}
	own, err := m.ownFolders(ctx)
	if err != nil {
		return "", err
	}
	for _, o := range own {
		final := o
		if f, err := workspace.FinalPath(o); err == nil {
			final = f
		}
		for _, a := range []string{dir, real} {
			for _, b := range []string{o, final} {
				if overlap(a, b) {
					return "", ownError(o)
				}
			}
		}
		if oi, err := os.Stat(final); err == nil && os.SameFile(fi, oi) {
			return "", ownError(o)
		}
	}
	return real, nil
}

// ownFolders are the app's own folders: its folder, the data folder, the
// projects folder and every project's.
func (m *Manager) ownFolders(ctx context.Context) ([]string, error) {
	own := []string{m.d.Paths.Root, m.d.Paths.DataFolder, m.d.Paths.Projects}
	list, err := m.d.Registry.Projects(ctx)
	if err != nil {
		return nil, err
	}
	for _, e := range list {
		own = append(own, e.Folder)
	}
	return slices.DeleteFunc(own, func(o string) bool { return o == "" }), nil
}

func ownError(o string) error {
	return &WorkspaceError{Msg: "The folder holds Jenab's own data, is inside it, or leads into it through a link. Choose a folder outside " + o + "."}
}

// overlap reports whether paths a and b, made absolute and clean, are the
// same folder or one holds the other, by their text: without case where
// the system ignores it.
func overlap(a, b string) bool { return overlapText(a, b, true) }

// overlapText is overlap, or with nested false only whether a and b are
// the same path.
func overlapText(a, b string, nested bool) bool {
	clean := func(p string) string {
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
		return filepath.Clean(p)
	}
	a, b = clean(a), clean(b)
	same := func(x, y string) bool { return x == y || caseless(runtime.GOOS) && strings.EqualFold(x, y) }
	below := func(x, y string) bool { // x is below y
		if !os.IsPathSeparator(y[len(y)-1]) {
			y += string(filepath.Separator)
		}
		return len(x) > len(y) && same(x[:len(y)], y)
	}
	return same(a, b) || nested && (below(a, b) || below(b, a))
}
