package login

import (
	"errors"
	"os"

	"golang.org/x/sys/windows/registry"
)

// runKey is the current user's Run key.
const runKey = `Software\Microsoft\Windows\CurrentVersion\Run`

// Windows is start at login through the current user's Run key. Only the
// app calls it; tests use a Starter with their own Values.
func Windows() Starter {
	return Starter{Open: openRun, Exe: os.Executable}
}

func openRun() (Values, func(), error) {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return nil, nil, err
	}
	return regValues{k}, func() { k.Close() }, nil
}

type regValues struct{ k registry.Key }

func (r regValues) Get(name string) (string, bool, error) {
	v, _, err := r.k.GetStringValue(name)
	if errors.Is(err, registry.ErrNotExist) {
		return "", false, nil
	}
	return v, err == nil, err
}

func (r regValues) Set(name, value string) error { return r.k.SetStringValue(name, value) }

func (r regValues) Delete(name string) error {
	if err := r.k.DeleteValue(name); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	return nil
}
