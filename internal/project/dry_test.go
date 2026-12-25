package project

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/amir-saatchi/jenab/internal/id"
)

// A dry run's copy that is still there is removed at the next open, after
// a clean close too: a file held open then can have kept it (P4-09).
func TestOpenRemovesDryCopies(t *testing.T) {
	e := newEnv(t, t.TempDir())
	defer e.stop(t)
	pid := create(t, e.m, "dry")
	tmp := filepath.Join(e.paths.Projects, string(pid), "tmp")
	left := filepath.Join(tmp, "dry-"+id.New())
	if err := os.MkdirAll(filepath.Join(left, "objects"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(left, "project.db"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(tmp, "other")
	if err := os.Mkdir(other, 0o755); err != nil {
		t.Fatal(err)
	}
	p := open(t, e.m, pid)
	defer p.Release()
	if exists(left) {
		t.Error("the copy is still there")
	}
	if !exists(other) {
		t.Error("another folder is gone")
	}
}
