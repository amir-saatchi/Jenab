package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/amir-saatchi/jenab/internal/pagespeed"
)

// The page-speed run (P3-12, N-03, N-04, N-05): the six-block page of
// internal/pagespeed, docked next to a chat of the Bench project, in the
// app's window. It measures, from the bench build's marks and MyGo's
// frames:
//
//   - the click to the first frame with every block filled (N-05), cold
//     and warm;
//   - a 500-row page of the table from Go, to its frame (N-03);
//   - scrolling the table with the mouse wheel (N-03's 60 fps);
//   - the 10,000-row line chart's own time and when it showed (N-04);
//   - a change of the page filter;
//   - resizing the window;
//   - memory: the chat alone, the page open, and after closing it.
//
// go build -tags bench -o bin/jenab-bench-app.exe ./cmd/desktop
// go run ./cmd/jenab-bench -page

type pageBlock struct {
	Type   string  `json:"type"`
	TookMs float64 `json:"took_ms"` // its queries and the work on their rows, in Go
	AtMs   float64 `json:"at_ms"`   // from the request to its answer in the store
	Rows   int     `json:"rows"`
}

type pageAnswer struct {
	Blocks map[string]pageBlock `json:"blocks"`
}

// pageShown is one request, from its mark to the end of the first frame
// that drew every block filled again.
type pageShown struct {
	FilledMs  float64              `json:"filled_ms"` // to every block's answer in the store
	FrameMs   float64              `json:"frame_ms"`  // to the end of the frame that shows them
	Frames    int                  `json:"frames"`    // frames in between
	LongestMs float64              `json:"longest_frame_ms"`
	Longest   string               `json:"longest_frame"` // its phases, as MyGo logs them
	Blocks    map[string]pageBlock `json:"blocks"`
}

type pageFrames struct {
	Frames    int     `json:"frames"`
	Seconds   float64 `json:"seconds"`
	FPS       float64 `json:"fps"`
	GapP95Ms  float64 `json:"gap_p95_ms"`
	GapMaxMs  float64 `json:"gap_max_ms"`
	WorkP50Ms float64 `json:"work_p50_ms"`
	WorkP95Ms float64 `json:"work_p95_ms"`
	WorkMaxMs float64 `json:"work_max_ms"`
	Over16Pct float64 `json:"work_over_16_7_ms_pct"`
	// The phases of the median frame by work: build, layout, paint and
	// present, in ms.
	Phases string `json:"median_frame"`
}

type pageReport struct {
	Started    time.Time   `json:"started"`
	Took       float64     `json:"took_s"`
	App        string      `json:"app"`
	Surface    string      `json:"surface"`
	Window     string      `json:"window"`
	Idle       memory      `json:"chat_only"`
	Opens      []pageShown `json:"opens"` // the first is cold: the project's query workers start
	PageOpen   memory      `json:"page_open"`
	TablePages []pageShown `json:"table_pages"`
	Scroll     pageFrames  `json:"scroll"`
	Filters    []pageShown `json:"filters"`
	Resize     pageFrames  `json:"resize"`
	Closed     memory      `json:"after_close"`
	Cycles     []float64   `json:"cycles_mb"` // after each of 10 more opens and closes
}

func runPage(o options, exe string, h home, opens int, shots string) error {
	ctx := context.Background()
	rep := &pageReport{Started: time.Now().UTC(), App: exe, Surface: h.surface, Window: "1280×800"}
	log := func(f string, a ...any) { fmt.Printf(f+"\n", a...) }
	a, err := startNative(exe, h, filepath.Join(o.out, "page.log"))
	if err != nil {
		return err
	}
	defer a.quit()
	if err := a.until(ctx, "the projects", 30*time.Second, func(s benchState) bool { return s.Loaded }); err != nil {
		return err
	}
	a.call(ctx, "POST", "/front", nil, nil)
	a.call(ctx, "POST", "/size", url.Values{"w": {"1280"}, "h": {"800"}}, nil)
	a.call(ctx, "POST", "/open", url.Values{"title": {""}}, nil)
	if err := a.until(ctx, "the Mother chat", 20*time.Second, func(s benchState) bool { return s.Open != "" }); err != nil {
		return err
	}
	if err := a.open(ctx, busyChat); err != nil {
		return err
	}
	time.Sleep(5 * time.Second)
	if rep.Idle, err = a.memorySamples(5, time.Second); err != nil {
		return err
	}
	log("the chat alone: %.0f MB private", rep.Idle.PrivateMB)

	open := url.Values{"page": {pagespeed.Page}, "filters": {pagespeed.Filters}}
	for i := range opens {
		s, err := a.pageCall(ctx, "/page/open", open, "page open")
		if err != nil {
			return fmt.Errorf("open %d: %w", i+1, err)
		}
		if err := wantRows(s, len(pagespeed.Blocks), map[string]int{pagespeed.TablePlace: pagespeed.PageSize, pagespeed.LinePlace: pagespeed.Rows}); err != nil {
			return fmt.Errorf("open %d: %w", i+1, err)
		}
		rep.Opens = append(rep.Opens, s)
		line := s.Blocks[pagespeed.LinePlace]
		log("open %d: filled %.0f ms, shown %.0f ms; %d frames, longest %.0f ms; line chart %d points in %.0f ms", i+1, s.FilledMs, s.FrameMs, s.Frames, s.LongestMs, line.Rows, line.TookMs)
		if i == 0 {
			time.Sleep(2 * time.Second)
			if shots != "" {
				a.call(ctx, "POST", "/shot", url.Values{"path": {filepath.Join(shots, "page-open.png")}}, nil)
			}
			if rep.PageOpen, err = a.memorySamples(3, time.Second); err != nil {
				return err
			}
			log("the page open: %.0f MB private", rep.PageOpen.PrivateMB)
		}
		if i < opens-1 {
			a.call(ctx, "POST", "/page/close", nil, nil)
			time.Sleep(time.Second)
		}
	}
	time.Sleep(500 * time.Millisecond)

	for _, n := range []int{1, 7, 13, 19, 0} {
		s, err := a.pageCall(ctx, "/page/table", url.Values{"place": {pagespeed.TablePlace}, "page": {strconv.Itoa(n)}}, "page table")
		if err != nil {
			return fmt.Errorf("table page %d: %w", n+1, err)
		}
		if err := wantRows(s, 1, map[string]int{pagespeed.TablePlace: pagespeed.PageSize}); err != nil {
			return fmt.Errorf("table page %d: %w", n+1, err)
		}
		rep.TablePages = append(rep.TablePages, s)
		t := s.Blocks[pagespeed.TablePlace]
		log("table page %d: %d rows, %.1f ms in Go, in the store at %.0f ms, shown %.0f ms", n+1, t.Rows, t.TookMs, s.FilledMs, s.FrameMs)
		time.Sleep(300 * time.Millisecond)
	}

	// The wheel over the table: the page's first row, under its bar and
	// header (cmd/desktop's page surface, 1280 wide).
	from := time.Now()
	if err := a.call(ctx, "POST", "/wheel", url.Values{"x": {"640"}, "y": {"520"}, "delta": {"-120"}, "n": {"150"}, "every": {"16"}}, nil); err != nil {
		return err
	}
	time.Sleep(300 * time.Millisecond)
	if shots != "" {
		a.call(ctx, "POST", "/shot", url.Values{"path": {filepath.Join(shots, "page-scrolled.png")}}, nil)
	}
	if rep.Scroll, err = framesBetween(a.path, "wheel -120", "wheel end", from); err != nil {
		return err
	}
	s := rep.Scroll
	log("scroll: %.1f fps, gaps p95 %.1f ms, work p50 %.1f p95 %.1f max %.1f ms (%s)", s.FPS, s.GapP95Ms, s.WorkP50Ms, s.WorkP95Ms, s.WorkMaxMs, s.Phases)
	a.call(ctx, "POST", "/wheel", url.Values{"x": {"640"}, "y": {"520"}, "delta": {"120"}, "n": {"150"}, "every": {"5"}}, nil)
	time.Sleep(time.Second)

	for i := range 6 {
		v, points := pagespeed.Later, pagespeed.LaterRows
		if i%2 == 1 {
			v, points = pagespeed.From, pagespeed.Rows
		}
		s, err := a.pageCall(ctx, "/page/filter", url.Values{"param": {pagespeed.Param}, "value": {v}}, "page filter")
		if err != nil {
			return fmt.Errorf("filter %d: %w", i+1, err)
		}
		// Every data block but the form binds the filter and runs again.
		if err := wantRows(s, len(pagespeed.Blocks)-1, map[string]int{pagespeed.TablePlace: pagespeed.PageSize, pagespeed.LinePlace: points}); err != nil {
			return fmt.Errorf("filter %s: %w", v, err)
		}
		rep.Filters = append(rep.Filters, s)
		log("filter %s: filled %.0f ms, shown %.0f ms, longest frame %.0f ms", v, s.FilledMs, s.FrameMs, s.LongestMs)
		time.Sleep(500 * time.Millisecond)
	}

	from = time.Now()
	sizes := []string{"1000", "1280"}
	for i := range 20 {
		a.call(ctx, "POST", "/size", url.Values{"w": {sizes[i%2]}, "h": {"800"}}, nil)
		time.Sleep(100 * time.Millisecond)
	}
	if rep.Resize, err = framesBetween(a.path, "", "", from); err != nil {
		return err
	}
	s = rep.Resize
	log("resize: %d frames, work p50 %.1f p95 %.1f max %.1f ms (%s)", s.Frames, s.WorkP50Ms, s.WorkP95Ms, s.WorkMaxMs, s.Phases)
	a.call(ctx, "POST", "/size", url.Values{"w": {"1280"}, "h": {"800"}}, nil)

	a.call(ctx, "POST", "/page/close", nil, nil)
	time.Sleep(5 * time.Second)
	if rep.Closed, err = a.memorySamples(3, time.Second); err != nil {
		return err
	}
	for range 10 {
		if _, err := a.pageCall(ctx, "/page/open", open, "page open"); err != nil {
			return err
		}
		time.Sleep(300 * time.Millisecond)
		a.call(ctx, "POST", "/page/close", nil, nil)
		time.Sleep(time.Second)
		m, err := treeMemory(a.cmd.Process.Pid)
		if err != nil {
			return err
		}
		rep.Cycles = append(rep.Cycles, round(m.PrivateMB))
	}
	log("closed: %.0f MB private; cycles %v", rep.Closed.PrivateMB, rep.Cycles)
	if err := a.quit(); err != nil {
		return err
	}
	rep.Took = time.Since(rep.Started).Seconds()
	b, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return err
	}
	p := filepath.Join(o.out, "page-"+rep.Started.Local().Format("20060102-150405")+".json")
	if err := os.WriteFile(p, b, 0o644); err != nil {
		return err
	}
	fmt.Println("report:", p)
	return nil
}

// pageCall makes a page request of the bench build, which answers once
// every block is filled, then reads from the log when its frame came.
func (a *nativeApp) pageCall(ctx context.Context, path string, q url.Values, markPrefix string) (pageShown, error) {
	var s pageShown
	from := time.Now().Add(-100 * time.Millisecond) // the clocks may differ by a millisecond or so
	var ans pageAnswer
	cctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	if err := a.call(cctx, "POST", path, q, &ans); err != nil {
		return s, err
	}
	s.Blocks = ans.Blocks
	start, _, err := waitMark(a.path, markPrefix, from, 5*time.Second)
	if err != nil {
		return s, err
	}
	filled, _, err := waitMark(a.path, "page filled", start.at, 5*time.Second)
	if err != nil {
		return s, err
	}
	s.FilledMs = round(ms(filled.at.Sub(start.at)))
	// The build that first had every block filled marks "page drawn";
	// its frame ends after the mark.
	drawn, _, err := waitMark(a.path, "page drawn", start.at, 5*time.Second)
	if err != nil {
		return s, err
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		frames, err := readFrames(a.path)
		if err != nil {
			return s, err
		}
		var shown *detailedFrame
		for i := range frames {
			f := &frames[i]
			if f.end.Before(start.at) {
				continue
			}
			if !f.end.Before(drawn.at) {
				shown = f
				break
			}
		}
		if shown != nil {
			s.FrameMs = round(ms(shown.end.Sub(start.at)))
			for _, f := range frames {
				if f.end.Before(start.at) || f.end.After(shown.end) {
					continue
				}
				s.Frames++
				if f.took > s.LongestMs {
					s.LongestMs, s.Longest = f.took, f.phases
				}
			}
			s.LongestMs = round(s.LongestMs)
			return s, nil
		}
		if time.Now().After(deadline) {
			return s, errors.New("no frame drew the page filled")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

type detailedFrame struct {
	frame
	phases string
}

var phasesRe = regexp.MustCompile(`took [0-9.]+ ms: (build [0-9.]+[^,]*, layout [0-9.]+, paint [0-9.]+, present [0-9.]+)`)

// readFrames reads the frames of the log with their phases.
func readFrames(path string) ([]detailedFrame, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []detailedFrame
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		if len(line) < 27 {
			continue
		}
		at, err := time.ParseInLocation("2006/01/02 15:04:05.000000", line[:26], time.Local)
		if err != nil {
			continue
		}
		text := line[27:]
		m := frameRe.FindStringSubmatch(text)
		if m == nil {
			continue
		}
		took, _ := strconv.ParseFloat(m[1], 64)
		d := detailedFrame{frame: frame{end: at, took: took}}
		if p := phasesRe.FindStringSubmatch(text); p != nil {
			d.phases = p[1]
		}
		out = append(out, d)
	}
	return out, sc.Err()
}

// framesBetween sums up the frames from the mark first to the mark last
// (both after from), or from from until now when first is "".
func framesBetween(path, first, last string, from time.Time) (pageFrames, error) {
	var r pageFrames
	t0, t1 := from, time.Now()
	if first != "" {
		m, _, err := waitMark(path, first, from.Add(-100*time.Millisecond), 5*time.Second)
		if err != nil {
			return r, err
		}
		e, _, err := waitMark(path, last, m.at, 10*time.Second)
		if err != nil {
			return r, err
		}
		t0, t1 = m.at, e.at.Add(100*time.Millisecond)
	}
	frames, err := readFrames(path)
	if err != nil {
		return r, err
	}
	var gaps, work []float64
	var inside []detailedFrame
	var prev time.Time
	for _, f := range frames {
		if f.end.Before(t0) || f.end.After(t1) {
			continue
		}
		inside = append(inside, f)
		work = append(work, f.took)
		if !prev.IsZero() {
			gaps = append(gaps, ms(f.end.Sub(prev)))
		}
		prev = f.end
	}
	r.Frames = len(work)
	r.Seconds = round(t1.Sub(t0).Seconds())
	r.FPS = round(float64(r.Frames) / t1.Sub(t0).Seconds())
	r.GapP95Ms, r.GapMaxMs = round(pct(gaps, 95)), round(slices.Max(append(gaps, 0)))
	r.WorkP50Ms, r.WorkP95Ms, r.WorkMaxMs = round(pct(work, 50)), round(pct(work, 95)), round(slices.Max(append(work, 0)))
	over := 0
	for _, w := range work {
		if w > 16.7 {
			over++
		}
	}
	r.Over16Pct = round(100 * float64(over) / float64(max(1, len(work))))
	if len(inside) > 0 {
		slices.SortFunc(inside, func(x, y detailedFrame) int {
			switch {
			case x.took < y.took:
				return -1
			case x.took > y.took:
				return 1
			}
			return 0
		})
		r.Phases = strings.TrimSpace(inside[len(inside)/2].phases)
	}
	return r, nil
}

// wantRows checks a request's answers: blocks new answers, and the rows
// or points of the blocks in rows, so a run whose page showed the wrong
// data fails instead of measuring it.
func wantRows(s pageShown, blocks int, rows map[string]int) error {
	if len(s.Blocks) != blocks {
		return fmt.Errorf("%d blocks answered, want %d", len(s.Blocks), blocks)
	}
	for _, place := range slices.Sorted(maps.Keys(rows)) {
		b, ok := s.Blocks[place]
		if !ok || b.Rows != rows[place] {
			return fmt.Errorf("block %s has %d rows, want %d", place, b.Rows, rows[place])
		}
	}
	return nil
}
