package project

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/store"
	"github.com/amir-saatchi/jenab/internal/workspace"
)

// A folder links once it exists and holds none of the app's own data. Its
// path goes into registry.db only: never into the project's folder, so no
// export carries it (SPEC 8.5).
func TestLinkWorkspace(t *testing.T) {
	root := t.TempDir()
	e := newEnv(t, root)
	defer e.stop(t)
	ctx := context.Background()
	pid := create(t, e.m, "Linked")
	other := create(t, e.m, "Other")
	p := open(t, e.m, pid)
	defer p.Release()
	if dir, err := p.WorkspaceFolder(ctx); err != nil || dir != "" {
		t.Errorf("a new project links %q, %v", dir, err)
	}
	if _, err := p.Workspace(ctx); !errors.Is(err, ErrNoWorkspace) {
		t.Errorf("Workspace without a link: %v", err)
	}

	repo := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(filepath.Join(repo, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(repo, "src", "a.go")
	if err := os.WriteFile(file, []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	q := open(t, e.m, other)
	otherDir := q.Dir
	q.Release()
	bad := map[string]string{
		"relative":         "repo",
		"missing":          filepath.Join(repo, "nothing"),
		"a file":           file,
		"the data folder":  e.paths.DataFolder,
		"the projects":     e.paths.Projects,
		"the app's folder": root,
		"inside a project": filepath.Join(p.Dir, "objects"),
		"another project":  otherDir,
		"above the data":   filepath.Dir(root),
	}
	for name, dir := range bad {
		if _, err := e.m.LinkWorkspace(ctx, pid, dir); !errors.As(err, new(*WorkspaceError)) {
			t.Errorf("%s: %v, want a *WorkspaceError", name, err)
		}
	}
	got, err := e.m.LinkWorkspace(ctx, pid, " "+repo+string(filepath.Separator)+" ")
	if err != nil || got != repo {
		t.Fatalf("LinkWorkspace = %q, %v", got, err)
	}
	if dir, err := p.WorkspaceFolder(ctx); err != nil || dir != repo {
		t.Errorf("WorkspaceFolder = %q, %v", dir, err)
	}
	r, err := p.Workspace(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if f, err := r.ReadFile("src/a.go", 1<<20); err != nil || f.Text != "package a\n" {
		t.Errorf("read through the link: %+v, %v", f, err)
	}
	r.Close()
	q = open(t, e.m, other)
	if dir, _ := q.WorkspaceFolder(ctx); dir != "" {
		t.Errorf("the other project links %q", dir)
	}
	q.Release()

	// Nothing in the project's folder names the linked folder.
	if _, err := p.DB.Checkpoint(ctx); err != nil {
		t.Log(err)
	}
	needle := []byte(repo)
	err = filepath.WalkDir(p.Dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return nil // a file held open by SQLite on Windows
		}
		if bytes.Contains(b, needle) {
			t.Errorf("%s holds the linked folder's path", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	if got, err := e.m.LinkWorkspace(ctx, pid, ""); err != nil || got != "" {
		t.Errorf("unlink: %q, %v", got, err)
	}
	if dir, _ := p.WorkspaceFolder(ctx); dir != "" {
		t.Errorf("after unlinking: %q", dir)
	}
}

func TestWorkspaceBlocked(t *testing.T) {
	e := newEnv(t, t.TempDir())
	defer e.stop(t)
	ctx := context.Background()
	p := open(t, e.m, create(t, e.m, "Blocked"))
	defer p.Release()
	bl, def, err := p.WorkspaceBlocked(ctx)
	if err != nil || !def || !slices.Equal(bl, workspace.DefaultBlocked) {
		t.Errorf("a new project's list = %q (default %v), %v", bl, def, err)
	}
	got, err := p.SetWorkspaceBlocked(ctx, []string{" .env* ", "", "secrets/", ".env*", "!.env.example"})
	if want := []string{".env*", "secrets/", "!.env.example"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("SetWorkspaceBlocked = %q, %v; want %q", got, err, want)
	}
	if bl, def, _ := p.WorkspaceBlocked(ctx); def || !slices.Equal(bl, got) {
		t.Errorf("stored %q (default %v)", bl, def)
	}
	if _, err := p.SetWorkspaceBlocked(ctx, []string{"ok", "[z-a]"}); !errors.As(err, new(*BlockedError)) {
		t.Errorf("a bad pattern: %v", err)
	}
	if bl, _, _ := p.WorkspaceBlocked(ctx); !slices.Equal(bl, got) {
		t.Errorf("a refused list changed it: %q", bl)
	}
	if bl, err := p.SetWorkspaceBlocked(ctx, []string{}); err != nil || len(bl) != 0 {
		t.Errorf("an empty list: %q, %v", bl, err)
	}
	if bl, def, _ := p.WorkspaceBlocked(ctx); def || len(bl) != 0 {
		t.Errorf("an empty list stored as %q (default %v)", bl, def)
	}
	if bl, err := p.SetWorkspaceBlocked(ctx, nil); err != nil || !slices.Equal(bl, workspace.DefaultBlocked) {
		t.Errorf("back to the default: %q, %v", bl, err)
	}
	if _, def, _ := p.WorkspaceBlocked(ctx); !def {
		t.Error("not the default after nil")
	}
}

// junction makes a Windows junction at link to target.
func junction(link, target string) error {
	out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput()
	if err != nil {
		return fmt.Errorf("mklink /J: %v: %s", err, out)
	}
	return nil
}

// A link that leads into the app's data is refused like the folder it
// leads to: a symlink and, on Windows, a junction, into a project's
// folder and into the data folder. The check runs again whenever the
// folder is opened.
func TestLinkWorkspaceThroughLinks(t *testing.T) {
	e := newEnv(t, t.TempDir())
	defer e.stop(t)
	ctx := context.Background()
	pid := create(t, e.m, "Linked")
	p := open(t, e.m, pid)
	defer p.Release()
	inProject := filepath.Join(p.Dir, "objects")
	inData := filepath.Join(e.paths.DataFolder, "sub")
	for _, d := range []string{inProject, inData} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// A relative target: an absolute one needs a privilege on Windows.
	symlink := func(link, target string) error {
		rel, err := filepath.Rel(filepath.Dir(link), target)
		if err != nil {
			return err
		}
		return os.Symlink(rel, link)
	}
	makers := map[string]func(link, target string) error{"symlink": symlink}
	if runtime.GOOS == "windows" {
		makers["junction"] = junction
	}
	links := t.TempDir()
	for kind, mk := range makers {
		for name, target := range map[string]string{"a project": inProject, "the data folder": inData} {
			link := filepath.Join(links, fmt.Sprintf("%s-%d", kind, len(name)))
			if err := mk(link, target); err != nil {
				t.Logf("no %s here: %v", kind, err)
				continue
			}
			if _, err := e.m.LinkWorkspace(ctx, pid, link); !errors.As(err, new(*WorkspaceError)) {
				t.Errorf("a %s into %s: %v, want a *WorkspaceError", kind, name, err)
			}
		}
	}

	repo := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := e.m.LinkWorkspace(ctx, pid, repo); err != nil {
		t.Fatal(err)
	}
	works := func(want bool, what string) {
		t.Helper()
		r, err := p.Workspace(ctx)
		if err == nil {
			r.Close()
		}
		if want && err != nil || !want && !errors.As(err, new(*WorkspaceError)) {
			t.Errorf("%s: %v", what, err)
		}
	}
	works(true, "a plain folder")
	// The linked folder becomes a link into a project.
	mk := makers["symlink"]
	if runtime.GOOS == "windows" {
		mk = junction
	}
	if err := os.Rename(repo, repo+"-was"); err != nil {
		t.Fatal(err)
	}
	if err := mk(repo, inProject); err != nil {
		t.Fatal(err)
	}
	works(false, "the folder became a link into a project")
	if err := os.Rename(repo, repo+"-link"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(repo+"-was", repo); err != nil {
		t.Fatal(err)
	}
	works(true, "a plain folder again")
	// A project registered inside the linked folder.
	if err := e.m.d.Registry.SaveProject(ctx, store.ProjectEntry{ID: id.Project(id.New()), Name: "Inside", Folder: filepath.Join(repo, "inner")}); err != nil {
		t.Fatal(err)
	}
	works(false, "a project inside the folder")
}

// Opening the linked folder checks it against every project's folder at
// each use, so it must stay quick with many projects: the check compares
// final paths as text (checkLinked), not every ancestor on disk. Linking
// runs the full check, with each path's stat read once.
func TestWorkspaceCheckIsQuick(t *testing.T) {
	e := newEnv(t, t.TempDir())
	defer e.stop(t)
	ctx := context.Background()
	pid := create(t, e.m, "Linked")
	p := open(t, e.m, pid)
	defer p.Release()
	for i := range 50 {
		other := id.Project(id.New())
		dir := filepath.Join(e.paths.Projects, string(other))
		if err := os.MkdirAll(filepath.Join(dir, "objects"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := e.m.d.Registry.SaveProject(ctx, store.ProjectEntry{ID: other, Name: fmt.Sprint("Other ", i), Folder: dir}); err != nil {
			t.Fatal(err)
		}
	}
	repo := filepath.Join(t.TempDir(), "a", "b", "c", "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	linkStart := time.Now()
	if _, err := e.m.LinkWorkspace(ctx, pid, repo); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(linkStart); took > 500*time.Millisecond {
		t.Errorf("LinkWorkspace takes %v with 51 projects", took)
	} else {
		t.Logf("LinkWorkspace with 51 projects: %v", took)
	}
	const calls = 10
	start := time.Now()
	for range calls {
		r, err := p.Workspace(ctx)
		if err != nil {
			t.Fatal(err)
		}
		r.Close()
	}
	each := time.Since(start) / calls
	t.Logf("Workspace with 51 projects: %v a call", each)
	if each > 150*time.Millisecond {
		t.Errorf("Workspace takes %v a call with 51 projects", each)
	}
}
