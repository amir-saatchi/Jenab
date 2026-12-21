package login

import (
	"errors"
	"testing"
)

// fakeValues is a Run key in memory: no test writes the registry.
type fakeValues struct {
	m      map[string]string
	opened int
	closed int
	err    error
}

func (f *fakeValues) starter(exe string) Starter {
	return Starter{
		Open: func() (Values, func(), error) {
			if f.err != nil {
				return nil, nil, f.err
			}
			f.opened++
			return f, func() { f.closed++ }, nil
		},
		Exe: func() (string, error) { return exe, nil },
	}
}

func (f *fakeValues) Get(name string) (string, bool, error) {
	v, ok := f.m[name]
	return v, ok, nil
}

func (f *fakeValues) Set(name, value string) error { f.m[name] = value; return nil }

func (f *fakeValues) Delete(name string) error { delete(f.m, name); return nil }

const exe = `C:\Program Files\Jenab\Jenab.exe`

// On writes the quoted path and the background flag; off removes it; the
// key is closed after each use.
func TestStarter(t *testing.T) {
	f := &fakeValues{m: map[string]string{"Other": "x.exe"}}
	s := f.starter(exe)
	if !s.Supported() {
		t.Fatal("not supported")
	}
	if on, err := s.Enabled(); on || err != nil {
		t.Fatalf("enabled at first: %v %v", on, err)
	}
	if err := s.Set(true); err != nil {
		t.Fatal(err)
	}
	if got := f.m[ValueName]; got != `"C:\Program Files\Jenab\Jenab.exe" --background` {
		t.Errorf("value %q", got)
	}
	if on, err := s.Enabled(); !on || err != nil {
		t.Errorf("enabled after on: %v %v", on, err)
	}
	if err := s.Set(false); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.m[ValueName]; ok || f.m["Other"] != "x.exe" {
		t.Errorf("after off: %v", f.m)
	}
	if f.opened == 0 || f.opened != f.closed {
		t.Errorf("opened %d, closed %d", f.opened, f.closed)
	}
}

// A value for another copy of the app reads as off; off leaves it, on
// points it here. Case doesn't matter, as in Windows paths.
func TestStarterOtherCopy(t *testing.T) {
	f := &fakeValues{m: map[string]string{ValueName: `"D:\old\Jenab.exe" --background`}}
	s := f.starter(exe)
	if on, _ := s.Enabled(); on {
		t.Error("another copy's value reads as on")
	}
	if err := s.Set(false); err != nil || f.m[ValueName] == "" {
		t.Errorf("off removed another copy's value: %v %v", f.m, err)
	}
	if err := s.Set(true); err != nil || f.m[ValueName] != Command(exe) {
		t.Errorf("on: %v %v", f.m, err)
	}
	f.m[ValueName] = `c:\program files\jenab\JENAB.EXE --background`
	if on, _ := s.Enabled(); on {
		t.Error("an unquoted path with a space was taken for this copy")
	}
	f.m[ValueName] = `"c:\program files\jenab\JENAB.EXE"`
	if on, _ := s.Enabled(); !on {
		t.Error("the same path in other case reads as off")
	}
}

// Without a key, start at login is unsupported; an open that fails is
// an error.
func TestStarterUnsupported(t *testing.T) {
	var s Starter
	if s.Supported() {
		t.Error("supported")
	}
	if on, err := s.Enabled(); on || err != nil {
		t.Errorf("enabled %v %v", on, err)
	}
	if err := s.Set(true); !errors.Is(err, ErrUnsupported) {
		t.Errorf("set: %v", err)
	}
	f := &fakeValues{err: errors.New("denied")}
	if _, err := f.starter(exe).Enabled(); err == nil {
		t.Error("a failed open read as off")
	}
}

func TestBackground(t *testing.T) {
	if !Background([]string{"--background"}) || Background(nil) || Background([]string{"mcp"}) {
		t.Error("Background")
	}
}
