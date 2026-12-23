//go:build unix && !linux

package proc

import "os/exec"

// deathSignal: other systems have none; the worker exits when its stdin
// closes.
func deathSignal(*exec.Cmd) {}
