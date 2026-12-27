package app

import (
	"context"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/amir-saatchi/jenab/internal/provider"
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

// Another program holds config.yaml during a save, to read it alone or
// without letting it be replaced: the save says so, changes nothing, and
// works once the file is free.
func TestASaveWhileAnotherProgramHoldsTheConfig(t *testing.T) {
	root := t.TempDir()
	paths, dir, _ := custom(t, root)
	r := startApp(t, root)
	defer r.stop()
	text := folderLine(dir) + "llm:\n  turn_max_requests: 7\n"
	write(t, paths.Settings, text)
	for _, share := range []uint32{0, syscall.FILE_SHARE_READ} {
		free := hold(t, paths.Settings, share)
		err := r.change(dark)
		free()
		r.refused(err, text, "another program")
		if got := r.live.Get().UI.Theme; got == "dark" {
			t.Error("the setting applies without being saved")
		}
	}
	if err := r.change(dark); err != nil {
		t.Fatal(err)
	}
	if s := r.live.Get(); s.UI.Theme != "dark" || s.LLM.TurnMaxRequests != 7 {
		t.Errorf("in use: %s, %d", s.UI.Theme, s.LLM.TurnMaxRequests)
	}
}

// While another program holds config.yaml, Pause all is in force without
// being saved, and no key is changed for a provider that can't be.
func TestARestrictionWhileAnotherProgramHoldsTheConfig(t *testing.T) {
	ctx := context.Background()
	for _, share := range []uint32{0, syscall.FILE_SHARE_READ, syscall.FILE_SHARE_READ | syscall.FILE_SHARE_WRITE} {
		r := newSchedRun(t)
		r.fp.Listed = []provider.ModelInfo{{ID: "gemini-3.8-flash"}}
		free := hold(t, r.paths.Settings, share)
		_, err := r.ps.PauseAll(ctx, true)
		_, cerr := r.svc.Settings.Connect(ctx, ConnectRequest{Name: "g", Kind: string(provider.KindGemini), Key: "g-key-0123456789"})
		cheap := r.settings.savable()
		free()
		uiErr(t, err, KindBusy)
		if !strings.Contains(err.Error(), "until Jenab closes") || !strings.Contains(err.Error(), "another program") {
			t.Errorf("err = %v", err)
		}
		r.paused("held", true)
		uiErr(t, cerr, KindBusy)
		uiErr(t, cheap, KindBusy) // so the keychain wasn't touched
		if _, err := r.secrets.Get(provider.KeyName("g")); err == nil {
			t.Error("the key is stored")
		}
		r.theme("dark")
		r.restart()
		r.paused("the next start", true)
	}
}
