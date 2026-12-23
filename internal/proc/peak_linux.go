package proc

import (
	"os"

	"golang.org/x/sys/unix"
)

// peak is this process's peak resident memory in bytes. It isn't taken from
// getrusage: Linux carries that value over an exec, and Go's children share
// the app's memory until theirs, so a new worker would start at the app's
// own peak. VmHWM belongs to the memory that the exec made.
func peak() (uint64, bool) {
	if b, err := os.ReadFile("/proc/self/status"); err == nil {
		if n, ok := peakIn(b); ok {
			return n, true
		}
	}
	// Without /proc, too high a value is safer than no limit.
	var ru unix.Rusage
	err := unix.Getrusage(unix.RUSAGE_SELF, &ru)
	return uint64(ru.Maxrss) << 10, err == nil // it is in kilobytes
}
