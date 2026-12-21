// Package login starts the app when the user signs in (SPEC 3.9, 5.12,
// P4-11), so schedules keep running after a restart. On Windows it is a
// value in the current user's Run key; macOS and Linux wait for
// TASK-060.
//
// The registry is reached only through Values, so tests use a map and
// never write the real Run key or any other registry value.
package login

import (
	"errors"
	"strings"

	"github.com/amir-saatchi/jenab/internal/appinfo"
)

// Flag starts the app with its window hidden, in the tray, as a start at
// login does.
const Flag = "--background"

// ValueName is the Run key's value for the app.
const ValueName = appinfo.Name

// ErrUnsupported is start at login where the app can't set it yet.
var ErrUnsupported = errors.New("login: starting at login isn't available on this system yet")

// Values is a registry key's string values; the Run key on Windows.
type Values interface {
	Get(name string) (string, bool, error)
	Set(name, value string) error
	Delete(name string) error
}

// Starter turns start at login on and off.
type Starter struct {
	// Open opens the key; nil is unsupported. The key is closed with
	// close after each use.
	Open func() (v Values, close func(), err error)
	// Exe is the app's path.
	Exe func() (string, error)
}

// Command is the value that starts exe at login: its path quoted, so a
// path with spaces works, and Flag.
func Command(exe string) string { return `"` + exe + `" ` + Flag }

// Supported reports whether start at login can be set here.
func (s Starter) Supported() bool { return s.Open != nil && s.Exe != nil }

// Enabled reports whether the app starts at login: the value is there
// and starts this copy of the app. A value for another copy (one moved
// or installed elsewhere) reads as off, and turning it on points it here.
func (s Starter) Enabled() (bool, error) {
	if !s.Supported() {
		return false, nil
	}
	exe, err := s.Exe()
	if err != nil {
		return false, err
	}
	v, done, err := s.Open()
	if err != nil {
		return false, err
	}
	defer done()
	got, ok, err := v.Get(ValueName)
	if err != nil || !ok {
		return false, err
	}
	return startsExe(got, exe), nil
}

// Set turns start at login on or off. Off removes the value only when it
// starts this copy of the app.
func (s Starter) Set(on bool) error {
	if !s.Supported() {
		return ErrUnsupported
	}
	exe, err := s.Exe()
	if err != nil {
		return err
	}
	v, done, err := s.Open()
	if err != nil {
		return err
	}
	defer done()
	if on {
		return v.Set(ValueName, Command(exe))
	}
	got, ok, err := v.Get(ValueName)
	if err != nil || !ok || !startsExe(got, exe) {
		return err
	}
	return v.Delete(ValueName)
}

// startsExe reports whether the command cmd starts exe, compared as
// Windows compares paths.
func startsExe(cmd, exe string) bool {
	cmd = strings.TrimSpace(cmd)
	var path string
	if rest, ok := strings.CutPrefix(cmd, `"`); ok {
		path, _, _ = strings.Cut(rest, `"`)
	} else {
		path, _, _ = strings.Cut(cmd, " ")
	}
	return path != "" && strings.EqualFold(path, exe)
}

// Background reports whether args (os.Args[1:]) ask for a start in the
// background.
func Background(args []string) bool {
	for _, a := range args {
		if a == Flag {
			return true
		}
	}
	return false
}
