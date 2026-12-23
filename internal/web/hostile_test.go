package web

import (
	"runtime"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/webpage/webpagetest"
)

// The pages of TASK-092, made to cost minutes or gigabytes: each ends
// within the limits, answered or refused, and little of its cost is the
// app's own.
func TestHostilePages(t *testing.T) {
	read := func(t *testing.T, p webpagetest.Page, css string) {
		var sel *Selector
		if css != "" {
			var err error
			if sel, err = ParseSelector(css); err != nil {
				t.Fatal(err)
			}
		}
		var a, b runtime.MemStats
		runtime.ReadMemStats(&a)
		start := time.Now()
		x, err := ExtractHTML(t.Context(), p.HTML, sel)
		d := time.Since(start)
		runtime.ReadMemStats(&b)
		mb := (b.TotalAlloc - a.TotalAlloc) >> 20
		t.Logf("%d KB: %v, %d MB allocated here, %d bytes of text, %v", len(p.HTML)>>10, d.Round(time.Millisecond), mb, len(x.Text), err)
		if d > 25*time.Second { // with a slow start of a worker
			t.Errorf("took %v", d)
		}
		if mb > 64 {
			t.Errorf("the app allocated %d MB", mb)
		}
	}
	// The meta page as measured ends before the time limit, and costs only
	// time, so a longer one too.
	slots := make(chan struct{}, 2) // as many as there are workers, so no page waits
	for _, p := range append(webpagetest.Ticket(), webpagetest.Page{Name: "a longer meta", HTML: webpagetest.Meta(700 << 10)}) {
		t.Run(p.Name, func(t *testing.T) {
			t.Parallel()
			slots <- struct{}{}
			defer func() { <-slots }()
			read(t, p, "")
			if p.Selector != "" {
				read(t, p, p.Selector)
			}
		})
	}
}
