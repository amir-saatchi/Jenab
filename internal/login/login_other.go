//go:build !windows

package login

// Windows is start at login on Windows; elsewhere it is unsupported
// until TASK-060.
func Windows() Starter { return Starter{} }
