//go:build bench

package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strconv"
	"time"
	"unsafe"

	"github.com/egoist/mygo"

	"github.com/amir-saatchi/jenab/internal/native/kit"
	"github.com/amir-saatchi/jenab/internal/native/pages"
	"github.com/amir-saatchi/jenab/internal/native/state"
	"github.com/amir-saatchi/jenab/internal/viewrun"
)

// The page-speed routes (P3-12): cmd/jenab-bench -page opens a page next
// to the open chat, changes its filter, pages its table, scrolls it with
// the mouse wheel and closes it, and reads the marks below next to
// MyGo's frames.
//
// Until the shell docks pages (P3-10), JENAB_BENCH_SURFACE=page draws the
// page screen alone in the window while a page is docked in the open
// chat, so the bench measures it at the window's width. Without it the
// window draws the shell, which then must show the docked page itself.

func init() {
	benchContent = pageSurface
	benchRoutes = append(benchRoutes, func(b *bench, mux *http.ServeMux) {
		mux.HandleFunc("POST /page/open", b.pageOpen)
		mux.HandleFunc("POST /page/filter", b.pageFilter)
		mux.HandleFunc("POST /page/table", b.pageTable)
		mux.HandleFunc("POST /page/close", b.pageClose)
		mux.HandleFunc("POST /wheel", b.wheel)
	})
}

// drawWatch is armed by a page request: the first build of the window's
// content after it that has every block of the page next to ref filled
// marks "page drawn", so the frame that ends after the mark is the one
// that shows them. On the UI thread only.
var drawWatch struct {
	ref   state.ChatRef
	armed bool
}

// armDraw arms drawWatch for ref; on the UI thread.
func armDraw(ref state.ChatRef) { drawWatch.ref, drawWatch.armed = ref, true }

func pageSurface(st *state.Stores, shell func(*kit.Context)) func(*kit.Context) {
	draw := pageOrShell(st, shell)
	return func(c *kit.Context) {
		draw(c)
		if drawWatch.armed && pageFilled(st.OpenPages.Open[drawWatch.ref]) {
			drawWatch.armed = false
			mark("page drawn")
		}
	}
}

func pageOrShell(st *state.Stores, shell func(*kit.Context)) func(*kit.Context) {
	if os.Getenv("JENAB_BENCH_SURFACE") != "page" {
		return shell
	}
	scr := pages.New(st)
	return func(c *kit.Context) {
		if pl := st.Nav.Current(); pl != nil {
			ref := state.ChatRef{Project: pl.Project, Chat: pl.Chat}
			if d, ok := st.Shell.Open[ref]; ok && d.Kind == "page" {
				kit.Root(c, func() {
					kit.Column(c).Grow(1).AlignItems(kit.Stretch).Children(func() {
						scr.View(c, ref.Project, ref.Chat, d, nil)
					})
				})
				return
			}
		}
		shell(c)
	}
}

// pageRef is the open chat, where the routes dock the page; on the UI
// thread.
func (b *bench) pageRef() (state.ChatRef, bool) {
	pl := b.st.Nav.Current()
	if pl == nil || pl.View != state.ViewChat {
		return state.ChatRef{}, false
	}
	return state.ChatRef{Project: pl.Project, Chat: pl.Chat}, true
}

// pageAnswer is what the bench gets back once every block is filled:
// each block's own time in Go (viewrun.Block.Took), and when it reached
// the store after the request.
type pageAnswer struct {
	Blocks map[string]pageBlockTime `json:"blocks"`
}

type pageBlockTime struct {
	Type   string  `json:"type"`
	TookMs float64 `json:"took_ms"`
	AtMs   float64 `json:"at_ms"`
	Rows   int     `json:"rows"` // a table's rows, a chart's points
}

// pageFilled reports whether every block of the page shows an answer of
// its latest run with no error and no notice, and the form its fields: a
// block that failed, or didn't run, isn't filled (P3-12 review).
func pageFilled(p *state.OpenPage) bool {
	if p == nil || p.Page == nil || len(p.Blocks) == 0 || p.Err != "" || p.RunErr != "" {
		return false
	}
	for _, b := range p.Blocks {
		if b.Loading || b.Refreshing || b.Block == nil || b.Block.Error != "" || b.Block.Notice != "" {
			return false
		}
		if b.Block.Type == "form" && (b.Form == nil || b.Form.Loading || b.Form.Err != "") {
			return false
		}
	}
	return true
}

// pageFailed is why the page, or one of its blocks, failed, as its latest
// run answered; "" while none has.
func pageFailed(p *state.OpenPage) string {
	if p == nil {
		return ""
	}
	if p.Err != "" || p.RunErr != "" {
		return "the page: " + p.Err + p.RunErr
	}
	for place, b := range p.Blocks {
		switch {
		case b.Loading || b.Refreshing || b.Block == nil:
		case b.Block.Error != "":
			return "block " + place + ": " + b.Block.Error
		case b.Block.Notice != "":
			return "block " + place + ": " + b.Block.Notice
		case b.Form != nil && b.Form.Err != "":
			return "block " + place + "'s form: " + b.Form.Err
		}
	}
	return ""
}

// watch waits, checking on the UI thread every millisecond without a
// redraw, until the page next to ref is filled, marking each block as its
// new answer comes and "page filled" at the end; a block that fails ends
// the wait with its error. before are the answers the blocks showed when
// the request was made.
func (b *bench) watch(ref state.ChatRef, start time.Time, before map[string]*viewrun.Block, wait time.Duration) (pageAnswer, error) {
	ans := pageAnswer{Blocks: map[string]pageBlockTime{}}
	deadline := time.Now().Add(wait)
	for {
		done, failed := false, ""
		mygo.RunOnMain(func() {
			p := b.st.OpenPages.Open[ref]
			if p == nil {
				return
			}
			for place, pb := range p.Blocks {
				if _, seen := ans.Blocks[place]; seen || pb.Block == nil || pb.Block == before[place] || pb.Loading || pb.Refreshing {
					continue
				}
				t := pageBlockTime{Type: pb.Block.Type, TookMs: float64(pb.Block.Took.Microseconds()) / 1000,
					AtMs: float64(time.Since(start).Microseconds()) / 1000}
				switch {
				case pb.Block.Table != nil:
					t.Rows = len(pb.Block.Table.Rows)
				case pb.Block.Chart != nil && len(pb.Block.Chart.Series) > 0:
					t.Rows = len(pb.Block.Chart.Series[0].Y)
				}
				ans.Blocks[place] = t
				mark("page block %s %s took %.1f ms", place, t.Type, t.TookMs)
			}
			if failed = pageFailed(p); failed != "" {
				mark("page failed: %s", failed)
			} else if done = pageFilled(p); done {
				mark("page filled")
			}
		})
		if failed != "" {
			return ans, errors.New(failed)
		}
		if done {
			return ans, nil
		}
		if time.Now().After(deadline) {
			return ans, errors.New("the page wasn't filled in time")
		}
		time.Sleep(time.Millisecond)
	}
}

// answers are the blocks' answers shown now, to tell the new ones.
func (b *bench) answers(ref state.ChatRef) map[string]*viewrun.Block {
	out := map[string]*viewrun.Block{}
	if p := b.st.OpenPages.Open[ref]; p != nil {
		for place, pb := range p.Blocks {
			out[place] = pb.Block
		}
	}
	return out
}

func (b *bench) reply(w http.ResponseWriter, ans pageAnswer, err error) {
	if err != nil {
		http.Error(w, err.Error(), http.StatusGatewayTimeout)
		return
	}
	json.NewEncoder(w).Encode(ans)
}

// pageOpen docks the page in the open chat, as a click in the Pages tab
// does, and answers once every block is filled.
func (b *bench) pageOpen(w http.ResponseWriter, r *http.Request) {
	page, filters := r.URL.Query().Get("page"), r.URL.Query().Get("filters")
	var ref state.ChatRef
	var ok bool
	var start time.Time
	b.ui(func() {
		if ref, ok = b.pageRef(); ok {
			armDraw(ref)
			mark("page open %s", page)
			start = time.Now()
			b.st.OpenPage(ref.Project, ref.Chat, page, filters)
		}
	})
	if !ok {
		http.Error(w, "no chat is open", http.StatusConflict)
		return
	}
	ans, err := b.watch(ref, start, nil, 30*time.Second)
	b.reply(w, ans, err)
}

// pageFilter sets a page filter and answers once the blocks it ran again
// are filled.
func (b *bench) pageFilter(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var ref state.ChatRef
	var ok bool
	var start time.Time
	var before map[string]*viewrun.Block
	b.ui(func() {
		if ref, ok = b.pageRef(); ok && b.st.OpenPages.Open[ref] != nil {
			before = b.answers(ref)
			armDraw(ref)
			mark("page filter %s", q.Get("param"))
			start = time.Now()
			b.st.OpenPages.SetFilter(ref, q.Get("param"), q.Get("value"))
		}
	})
	if before == nil {
		http.Error(w, "no page is open", http.StatusConflict)
		return
	}
	ans, err := b.watch(ref, start, before, 30*time.Second)
	b.reply(w, ans, err)
}

// pageTable shows a page of a table block, as its pager does.
func (b *bench) pageTable(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	n, _ := strconv.Atoi(q.Get("page"))
	var ref state.ChatRef
	var start time.Time
	var before map[string]*viewrun.Block
	b.ui(func() {
		var ok bool
		if ref, ok = b.pageRef(); ok && b.st.OpenPages.Open[ref] != nil {
			before = b.answers(ref)
			armDraw(ref)
			mark("page table %d", n)
			start = time.Now()
			b.st.OpenPages.SetTable(ref, q.Get("place"), viewrun.TableRequest{Page: n})
		}
	})
	if before == nil {
		http.Error(w, "no page is open", http.StatusConflict)
		return
	}
	ans, err := b.watch(ref, start, before, 30*time.Second)
	b.reply(w, ans, err)
}

// pageClose closes what is docked in the open chat, as the dock's Close
// does; the page stops running.
func (b *bench) pageClose(w http.ResponseWriter, r *http.Request) {
	b.ui(func() {
		if ref, ok := b.pageRef(); ok {
			mark("page close")
			b.st.Shell.Close(ref)
		}
	})
	w.WriteHeader(http.StatusNoContent)
}

var (
	procClientToScreen  = user32.NewProc("ClientToScreen")
	procGetDpiForWindow = user32.NewProc("GetDpiForWindow")
)

const (
	wmMouseMove  = 0x0200
	wmMouseWheel = 0x020A
)

// wheel turns the mouse wheel over the point x, y of the window, in
// device-independent pixels: n notches of delta (120 is one notch up, -120
// one down), one every "every" milliseconds, after moving the pointer
// there. The marks are the first and the last.
func (b *bench) wheel(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	x, _ := strconv.ParseFloat(q.Get("x"), 64)
	y, _ := strconv.ParseFloat(q.Get("y"), 64)
	delta, _ := strconv.Atoi(q.Get("delta"))
	n, _ := strconv.Atoi(q.Get("n"))
	every, _ := strconv.Atoi(q.Get("every"))
	surface := b.surface()
	if surface == 0 {
		http.Error(w, "no surface", http.StatusInternalServerError)
		return
	}
	dpi, _, _ := procGetDpiForWindow.Call(surface)
	scale := float64(max(dpi, 96)) / 96
	pt := struct{ X, Y int32 }{int32(x * scale), int32(y * scale)}
	client := uintptr(uint16(pt.X)) | uintptr(uint16(pt.Y))<<16
	procPostMessage.Call(surface, wmMouseMove, 0, client)
	procClientToScreen.Call(surface, uintptr(unsafe.Pointer(&pt)))
	screen := uintptr(uint16(pt.X)) | uintptr(uint16(pt.Y))<<16
	for i := range max(n, 1) {
		if i == 0 {
			mark("wheel %d", delta)
		}
		procPostMessage.Call(surface, wmMouseWheel, uintptr(uint16(int16(delta)))<<16, screen)
		time.Sleep(time.Duration(every) * time.Millisecond)
	}
	mark("wheel end")
	w.WriteHeader(http.StatusNoContent)
}
