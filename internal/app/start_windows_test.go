package app

import (
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// hold opens file as another program would, sharing only what share says,
// until free.
func hold(t *testing.T, file string, share uint32) (free func()) {
	t.Helper()
	name, err := syscall.UTF16PtrFromString(file)
	if err != nil {
		t.Fatal(err)
	}
	h, err := syscall.CreateFile(name, syscall.GENERIC_READ, share, nil, syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	return func() {
		t.Helper()
		if err := syscall.CloseHandle(h); err != nil {
			t.Fatal(err)
		}
	}
}

// Another program holds the record of the last data folder during a move:
// the projects move, the log says that only the record failed, and the
// next start writes it.
func TestARecordAnotherProgramHolds(t *testing.T) {
	root := t.TempDir()
	paths, dir, ps := custom(t, root)
	next := filepath.Join(root, "next")
	write(t, paths.Settings, folderLine(next))
	free := hold(t, paths.LastData, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE)
	r := startApp(t, root)
	free()
	if r.moved == nil || r.moved.Moved != len(ps) || len(r.moved.Failed) != 0 {
		t.Errorf("moved %+v", r.moved)
	}
	if got := r.log.String(); !strings.Contains(got, "only the record") || strings.Contains(got, "msg=move") {
		t.Errorf("the log says:\n%s", got)
	}
	if got := strings.TrimSpace(read(t, paths.LastData)); got != dir {
		t.Errorf("recorded %q", got)
	}
	ps = append(ps, r.create("Between"))
	r.in(next, ps...)
	r.stop()
	r = startApp(t, root)
	defer r.stop()
	if r.moved == nil || r.moved.Moved != 0 || len(r.moved.Failed) != 0 {
		t.Errorf("next start: %+v", r.moved)
	}
	r.in(next, ps...)
	if got := strings.TrimSpace(read(t, paths.LastData)); got != next {
		t.Errorf("then recorded %q", got)
	}
}

// Another program holds config.yaml at the start: nothing moves, and the
// next start, when it is free, is as before.
func TestAConfigAnotherProgramHolds(t *testing.T) {
	root := t.TempDir()
	paths, dir, ps := custom(t, root)
	before := read(t, paths.Settings)
	free := hold(t, paths.Settings, 0)
	r := startApp(t, root)
	free()
	if r.moved != nil || r.paths.DataFolder != dir || !strings.Contains(r.problems(), "except the data folder") {
		t.Errorf("moved %+v, data folder %s, Settings says %s", r.moved, r.paths.DataFolder, r.problems())
	}
	r.in(dir, ps...)
	r.stop()
	if got := read(t, paths.Settings); got != before {
		t.Errorf("config.yaml has:\n%s", got)
	}
	r = startApp(t, root)
	defer r.stop()
	if r.moved != nil || r.problems() != "" {
		t.Errorf("next start: %+v, %s", r.moved, r.problems())
	}
	r.in(dir, ps...)
}
