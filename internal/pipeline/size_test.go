package pipeline

import (
	"encoding/json"
	"fmt"
	"math"
	"runtime"
	"strings"
	"testing"
	"time"
)

// sizeOf is no less than what values really take, and not far more (P4-06
// review round 1, B4).
func TestSizeOf(t *testing.T) {
	object := func(n int) string {
		var ps []string
		for i := range n {
			ps = append(ps, fmt.Sprintf(`"k%04d": null`, i))
		}
		return "{" + strings.Join(ps, ",") + "}"
	}
	for _, c := range []struct {
		name, src string
		most      float64 // times the real size
	}{
		{"empty object", `{}`, 1.6}, {"one", object(1), 1.6}, {"8", object(8), 1.6}, {"9", object(9), 2.2}, {"15", object(15), 2.2}, {"29", object(29), 2.2},
		{"112", object(112), 2.8}, {"449", object(449), 2.2}, {"897", object(897), 2.2}, {"5000", object(5000), 2.2},
		{"link", `{"text": "First story", "url": "https://site.test/a/1"}`, 1.6},
		{"long text in an object", `{"text": "` + strings.Repeat("x", 1000) + `"}`, 1.6}, {"long text in a list", `["` + strings.Repeat("x", 1000) + `"]`, 1.6},
		{"empty lists", `[[],[],[],[],[]]`, 3}, {"numbers", `[1000,2000,3000,4000,5000,6000]`, 3}, {"text", `"` + strings.Repeat("x", 1000) + `"`, 1.6},
	} {
		// The heap is the whole process's, so what other tests left behind
		// may disturb a measurement: one out of range is repeated.
		var got, took float64
		for range 5 {
			if got, took = measured(t, c.src); got >= 0.95*took && got <= c.most*took+16 {
				break
			}
		}
		if got < 0.95*took || got > c.most*took+16 {
			t.Errorf("%s: sizeOf %.0f, takes %.0f", c.name, got, took)
		}
	}
}

// measured is sizeOf the value of the JSON text src, and the memory it
// takes, averaged over many.
func measured(t *testing.T, src string) (got, took float64) {
	hold := make([]any, max(20, 4<<20/(len(src)*10+400)))
	before := settledHeap()
	for i := range hold {
		if err := json.Unmarshal([]byte(src), &hold[i]); err != nil {
			t.Fatal(err)
		}
	}
	took = float64(settledHeap()-before) / float64(len(hold))
	got = float64(sizeOf(hold[0]))
	runtime.KeepAlive(hold)
	return got, took
}

// settledHeap is the heap in use once collecting frees no more. One
// collection isn't enough: a sync.Pool is emptied by the second, and
// finalizers and goroutines that are ending let go of memory later still.
func settledHeap() int64 {
	var m runtime.MemStats
	low := int64(math.MaxInt64)
	for still := 0; still < 3; {
		runtime.GC()
		runtime.ReadMemStats(&m)
		if h := int64(m.HeapAlloc); h < low {
			low, still = h, 0
		} else {
			still++
		}
		time.Sleep(time.Millisecond)
	}
	return low
}

// A step's and a run's recorded error are cut at MaxError.
func TestLongError(t *testing.T) {
	e := newEnv(t, opts{})
	e.save("version: 1\nid: p\ntrigger: {manual: true}\nsteps:\n  - {id: s, use: test.fail, with: {message: \"" + strings.Repeat("x", 3*MaxError) + "\"}}\n")
	row, steps := e.wait(e.start("p", TriggerManual, nil))
	for _, s := range []string{row.Error, steps[0].Error} {
		if len(s) > MaxError || len(s) < MaxError/2 || !strings.HasSuffix(s, cutMark) {
			t.Errorf("an error of %d bytes: %.200s", len(s), s)
		}
	}
}
