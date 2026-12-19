// Package workspace is a project's linked folder and its rules (SPEC 8.5):
// paths stay inside the folder, links that lead out aren't followed,
// .gitignore is respected, .git/ and binary files are skipped, and
// credential files are blocked. The read-only tools use it; Phase 6's
// edit_file and write_file are to reuse the same checks.
//
// Every path the agent gives is checked twice: Resolve walks it one name
// at a time, each name as its folder lists it, so a Windows short name,
// a trailing dot, a stream (name:stream) or a device name can't stand in
// for a blocked file; and the file is then opened through an os.Root,
// which refuses any escape that a change on disk might make in between.
package workspace

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// DefaultBlocked is the blocked list a project starts with: credential
// files the agent never reads, in .gitignore syntax (SPEC 8.5). The user
// can change it per project.
var DefaultBlocked = []string{
	".env*", "*.env", "*.pem", "*.key", "id_*",
	"*.p12", "*.pfx", "*.jks", "*.keystore", "*.ppk", "*.kdbx", "*.p8", "*.gpg", "*.ovpn",
	".netrc", "_netrc", ".npmrc", ".yarnrc*", ".pypirc", ".git-credentials", ".htpasswd",
	"credentials.json", "service-account*.json", "secrets.*", "wallet.dat",
	".pgpass", ".my.cnf", ".dockercfg", ".boto", ".s3cfg", ".vault_pass", ".vault-pass",
	"*.tfvars", "*.tfstate", ".terraformrc", "terraform.rc", "kubeconfig", "*_history",
	".ssh/", ".aws/", ".azure/", ".docker/", ".gnupg/", ".kube/", "gcloud/", "**/.config/gh/",
}

// CheckBlocked checks a blocked list: each line must be a pattern in
// .gitignore syntax. The error names the first line that isn't.
func CheckBlocked(patterns []string) error {
	for _, p := range patterns {
		if strings.ContainsAny(p, "\r\n") {
			return fmt.Errorf("workspace: %q: one pattern a line", p)
		}
		if _, _, err := parseRule(p, true); err != nil {
			return fmt.Errorf("workspace: %w", err)
		}
	}
	return nil
}

// Kind is why a path can't be used.
type Kind int

const (
	Outside  Kind = iota + 1 // the path leads outside the folder
	NotFound                 // nothing there, as the folder lists it
	Blocked                  // on the blocked list
	Ignored                  // left out by a .gitignore, or in .git/
	Link                     // a link or junction that isn't followed
	Binary                   // not a text file
	NotFile                  // a folder where a file is needed
	NotDir                   // a file where a folder is needed
	// HardLinked is a file with more than one name: another may be outside
	// the folder or blocked, and no check can tell, so it isn't read.
	HardLinked
)

// Error is a path the agent can't use, with a message it can act on.
type Error struct {
	Path string // as the agent gave it
	Kind Kind
	Msg  string
}

func (e *Error) Error() string { return e.Msg }

func errorf(p string, k Kind, format string, a ...any) *Error {
	return &Error{Path: p, Kind: k, Msg: fmt.Sprintf(format, a...)}
}

// IsKind reports whether err is an *Error of kind k.
func IsKind(err error, k Kind) bool {
	e, ok := errors.AsType[*Error](err)
	return ok && e.Kind == k
}

// Root is a linked folder, opened for one tool call or one card: it keeps
// the .gitignore files and folder listings it read until it is closed.
type Root struct {
	dir     string
	root    *os.Root
	fold    bool  // names compare without case, as on Windows and macOS
	blocked rules // matched without case, from the folder's top
	ignores map[string]rules
	names   map[string][]string // a folder's names as it lists them
	// final is the folder's path as the system has it, after links, for
	// checking where an opened file really is; "" where it can't be told.
	final string
}

// Open opens the folder dir with the blocked list. dir must be an
// absolute path to a folder.
func Open(dir string, blocked []string) (*Root, error) {
	if !filepath.IsAbs(dir) {
		return nil, fmt.Errorf("workspace: %q is not an absolute path", dir)
	}
	bl, err := parseRules([]byte(strings.Join(blocked, "\n")), true, true)
	if err != nil {
		return nil, fmt.Errorf("workspace: blocked list: %w", err)
	}
	fi, err := os.Stat(dir)
	if err != nil {
		return nil, fmt.Errorf("workspace: %w", err)
	}
	if !fi.IsDir() {
		return nil, fmt.Errorf("workspace: %s is not a folder", dir)
	}
	r, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("workspace: %w", err)
	}
	ws := &Root{dir: dir, root: r, fold: runtime.GOOS == "windows" || runtime.GOOS == "darwin", blocked: bl,
		ignores: map[string]rules{}, names: map[string][]string{}}
	if f, err := r.Open("."); err == nil {
		ws.final, _ = finalPath(f)
		f.Close()
	}
	return ws, nil
}

// FinalPath is folder dir's path as the system has it, after every link
// and junction on the way; where the system can't tell, the path with its
// symlinks evaluated.
func FinalPath(dir string) (string, error) {
	f, err := os.Open(dir)
	if err != nil {
		return "", err
	}
	defer f.Close()
	p, err := finalPath(f)
	if errors.Is(err, errors.ErrUnsupported) {
		return filepath.EvalSymlinks(dir)
	}
	return p, err
}

// Close closes the folder.
func (r *Root) Close() error { return r.root.Close() }

// Final is the folder's path as the system has it, after links; "" where
// it can't be told.
func (r *Root) Final() string { return r.final }

// Name is the folder's own name, as the project card shows it.
func (r *Root) Name() string { return filepath.Base(r.dir) }

// clean checks a path as the agent gave it and makes it a clean slash path
// relative to the folder: "" is the folder itself. Absolute paths, drive
// letters, streams and paths that climb out with .. are refused.
func clean(p string) (string, error) {
	s := strings.ReplaceAll(strings.TrimSpace(p), `\`, "/")
	switch {
	case strings.ContainsRune(s, 0):
		return "", errorf(p, NotFound, "%q has a NUL character", p)
	case strings.HasPrefix(s, "/") || filepath.IsAbs(p) || filepath.VolumeName(p) != "":
		return "", errorf(p, Outside, "%s is an absolute path: give a path relative to the linked folder, such as src/main.go", p)
	case strings.Contains(s, ":"):
		return "", errorf(p, NotFound, "%s: a path in the linked folder has no colon", p)
	}
	s = path.Clean(s)
	if s == ".." || strings.HasPrefix(s, "../") {
		return "", errorf(p, Outside, "%s leads outside the linked folder", p)
	}
	if s == "." {
		s = ""
	}
	return s, nil
}

// Entry is a file or folder in the folder.
type Entry struct {
	Path string // slash path from the folder's top
	Dir  bool
	Size int64 // a file's size in bytes
	// Link is the path a link leads to, when the entry is a link that
	// stays inside the folder; Dir and Size are then its target's.
	Link string
	// HardLinked is a file with more than one name, which read_file and
	// search_code don't read; set in listings.
	HardLinked bool
	// LinksUnknown is a file whose names couldn't be counted, which isn't
	// read either; set in listings.
	LinksUnknown bool
}

// Resolve checks a path the agent gave and returns it as the folder names
// it, with what is there: inside the folder, through links only where
// they lead to a place inside it, and not blocked, ignored or in .git/.
// A link that leads out, an absolute link and a junction are refused.
func (r *Root) Resolve(p string) (Entry, error) {
	rel, err := clean(p)
	if err != nil {
		return Entry{}, err
	}
	real, fi, err := r.resolve(p, rel, 0)
	if err != nil {
		return Entry{}, err
	}
	e := Entry{Path: real, Dir: fi.IsDir()}
	if !e.Dir {
		e.Size = fi.Size()
	}
	return e, nil
}

// maxLinks is how many links one path may pass through.
const maxLinks = 16

// resolve walks rel one name at a time from the folder's top; given is
// the path as the agent wrote it, for messages.
func (r *Root) resolve(given, rel string, links int) (string, fs.FileInfo, error) {
	cur := ""
	fi, err := r.root.Stat(".")
	if err != nil {
		return "", nil, err
	}
	if rel == "" {
		return "", fi, nil
	}
	parts := strings.Split(rel, "/")
	for i, name := range parts {
		if !fi.IsDir() {
			return "", nil, errorf(given, NotFound, "%s: %s is a file, not a folder", given, show(cur))
		}
		real, err := r.lookup(cur, name)
		if err != nil {
			return "", nil, err
		}
		if real == "" {
			return "", nil, errorf(given, NotFound, "%s: no %s in the linked folder", given, show(join(cur, name)))
		}
		next := join(cur, real)
		if fi, err = r.root.Lstat(next); err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return "", nil, errorf(given, NotFound, "%s: no %s in the linked folder", given, show(next))
			}
			return "", nil, err
		}
		if err := r.visible(given, next, fi.IsDir()); err != nil {
			return "", nil, err
		}
		switch m := fi.Mode(); {
		case m&fs.ModeSymlink != 0:
			if links >= maxLinks {
				return "", nil, errorf(given, Link, "%s passes through more than %d links", given, maxLinks)
			}
			target, err := r.root.Readlink(next)
			if err != nil {
				return "", nil, errorf(given, Link, "%s: %s is a link that can't be read", given, show(next))
			}
			t := strings.ReplaceAll(target, `\`, "/")
			if strings.HasPrefix(t, "/") || filepath.IsAbs(target) || filepath.VolumeName(target) != "" || strings.Contains(t, ":") {
				return "", nil, errorf(given, Link, "%s: %s is a link to an absolute path, which isn't followed", given, show(next))
			}
			to := path.Join(append([]string{path.Dir("/" + next)[1:], t}, parts[i+1:]...)...)
			if to == ".." || strings.HasPrefix(to, "../") {
				return "", nil, errorf(given, Link, "%s: %s is a link that leads outside the linked folder, which isn't followed", given, show(next))
			}
			if to == "." {
				to = ""
			}
			return r.resolve(given, to, links+1)
		case !m.IsDir() && !m.IsRegular():
			return "", nil, errorf(given, Link, "%s: %s is a junction or a special file, which isn't followed", given, show(next))
		}
		cur = next
	}
	return cur, fi, nil
}

// lookup finds name in folder dir as the folder lists it: the same bytes,
// or the same letters in another case where names compare without case.
// "" means it isn't there.
func (r *Root) lookup(dir, name string) (string, error) {
	names, err := r.list(dir)
	if err != nil {
		return "", err
	}
	if slices.Contains(names, name) {
		return name, nil
	}
	if r.fold {
		for _, n := range names {
			if strings.EqualFold(n, name) {
				return n, nil
			}
		}
	}
	return "", nil
}

// list is folder dir's names, read once per Root.
func (r *Root) list(dir string) ([]string, error) {
	if names, ok := r.names[dir]; ok {
		return names, nil
	}
	f, err := r.root.Open(dotted(dir))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	names, err := f.Readdirnames(-1)
	if err != nil {
		return nil, err
	}
	r.names[dir] = names
	return names, nil
}

// visible checks that rel, whose folders are visible, is neither in .git/
// nor blocked nor ignored.
func (r *Root) visible(given, rel string, dir bool) error {
	base := path.Base(rel)
	switch {
	case strings.EqualFold(base, ".git"):
		return errorf(given, Ignored, "%s: .git is skipped", given)
	case r.isBlocked(rel, dir):
		return errorf(given, Blocked, "%s: %s is on the project's blocked list (credential files), so it can't be read; the user can change the list in project settings", given, show(rel))
	case r.isIgnored(rel, dir):
		return errorf(given, Ignored, "%s: %s is ignored by .gitignore", given, show(rel))
	}
	return nil
}

func (r *Root) isBlocked(rel string, dir bool) bool {
	return decide(r.blocked, rel, dir, false)
}

// isIgnored applies the .gitignore files of the folders above rel, the
// top's first, and .git/info/exclude before them: the last line that
// matches decides, so a deeper file overrides a higher one.
func (r *Root) isIgnored(rel string, dir bool) bool {
	ignored := false
	parts := strings.Split(rel, "/")
	d := ""
	for i := range parts {
		ignored = decide(r.ignoreRules(d), strings.Join(parts[i:], "/"), dir, ignored)
		d = join(d, parts[i])
	}
	return ignored
}

// decide runs rs over rel, starting from was.
func decide(rs rules, rel string, dir, was bool) bool {
	for _, x := range rs {
		if x.match(rel, dir) {
			was = !x.negate
		}
	}
	return was
}

// ignoreRules are folder dir's .gitignore lines, and for the top
// .git/info/exclude's before them; read once per Root. A file that is a
// link, or can't be read, counts as empty.
func (r *Root) ignoreRules(dir string) rules {
	if rs, ok := r.ignores[dir]; ok {
		return rs
	}
	var rs rules
	if dir == "" {
		rs = append(rs, r.readRules(".git/info/exclude")...)
	}
	rs = append(rs, r.readRules(join(dir, ".gitignore"))...)
	r.ignores[dir] = rs
	return rs
}

func (r *Root) readRules(name string) rules {
	fi, err := r.root.Lstat(name)
	if err != nil || !fi.Mode().IsRegular() {
		return nil
	}
	f, err := r.root.Open(name)
	if err != nil {
		return nil
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxIgnoreBytes))
	if err != nil {
		return nil
	}
	rs, _ := parseRules(data, r.fold, false)
	return rs
}

// ok reports whether entry d of folder dir is shown: not in .git/,
// blocked or ignored, and a plain file or folder, not a link.
func (r *Root) ok(dir string, d fs.DirEntry) bool {
	t := d.Type()
	if t&fs.ModeSymlink != 0 || !t.IsDir() && !t.IsRegular() {
		return false
	}
	return r.visible("", join(dir, d.Name()), d.IsDir()) == nil
}

func join(dir, name string) string {
	if dir == "" {
		return name
	}
	return dir + "/" + name
}

// dotted is rel for os.Root: "." for the top.
func dotted(rel string) string {
	if rel == "" {
		return "."
	}
	return rel
}

// show is rel in a message: "the linked folder" for the top, else as Show
// writes a name from disk.
func show(rel string) string {
	if rel == "" {
		return "the linked folder"
	}
	return Show(rel)
}
