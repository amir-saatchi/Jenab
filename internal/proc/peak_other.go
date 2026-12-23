//go:build unix && !linux

package proc

import (
	"runtime"

	"golang.org/x/sys/unix"
)

// peak is this process's peak resident memory in bytes.
func peak() (uint64, bool) {
	var ru unix.Rusage
	err := unix.Getrusage(unix.RUSAGE_SELF, &ru)
	n := uint64(ru.Maxrss)
	if runtime.GOOS != "darwin" { // macOS gives bytes, the others kilobytes
		n <<= 10
	}
	return n, err == nil
}
