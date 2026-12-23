package proc

import (
	"bytes"
	"strconv"
)

// over reports whether a worker whose memory peaked at peak bytes went over
// its limit; 0 is no limit.
func over(peak, limit uint64) bool { return limit > 0 && peak > limit }

// peakIn returns the peak resident memory, in bytes, that a Linux
// /proc/<pid>/status gives as "VmHWM:	  1234 kB".
func peakIn(status []byte) (uint64, bool) {
	for line := range bytes.Lines(status) {
		v, ok := bytes.CutPrefix(line, []byte("VmHWM:"))
		if !ok {
			continue
		}
		f := bytes.Fields(v)
		if len(f) != 2 || string(f[1]) != "kB" {
			return 0, false
		}
		n, err := strconv.ParseUint(string(f[0]), 10, 64)
		return n << 10, err == nil && n < 1<<54
	}
	return 0, false
}
