package proc

import "testing"

func TestOver(t *testing.T) {
	for _, c := range []struct {
		peak, limit uint64
		want        bool
	}{{99, 100, false}, {100, 100, false}, {101, 100, true}, {101, 0, false}} {
		if over(c.peak, c.limit) != c.want {
			t.Errorf("a peak of %d with a limit of %d: %v", c.peak, c.limit, !c.want)
		}
	}
}

func TestPeakIn(t *testing.T) {
	for _, c := range []struct {
		status string
		want   uint64
		ok     bool
	}{
		{"Name:\tjenab\nVmPeak:\t 1234567 kB\nVmSize:\t 1234000 kB\nVmHWM:\t   62348 kB\nVmRSS:\t   61000 kB\nThreads:\t9\n", 62348 << 10, true},
		{"VmHWM:\t0 kB\n", 0, true},
		{"VmHWM:\t12 kB", 12 << 10, true},
		{"Name:\tVmHWM: 5 kB\nVmRSS:\t7 kB\n", 0, false}, // only at the start of a line
		{"VmHWM:\t12 MB\n", 0, false},
		{"VmHWM:\t-1 kB\n", 0, false},
		{"VmHWM:\t18446744073709551615 kB\n", 0, false}, // too many bytes
		{"VmHWM:\n", 0, false},
		{"", 0, false},
	} {
		if n, ok := peakIn([]byte(c.status)); ok != c.ok || ok && n != c.want {
			t.Errorf("%q: %d, %v", c.status, n, ok)
		}
	}
}
