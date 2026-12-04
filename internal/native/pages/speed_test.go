package pages_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/app"
	"github.com/amir-saatchi/jenab/internal/config"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/native/kit"
	"github.com/amir-saatchi/jenab/internal/native/pages"
	"github.com/amir-saatchi/jenab/internal/native/state"
	"github.com/amir-saatchi/jenab/internal/native/state/statetest"
	"github.com/amir-saatchi/jenab/internal/pagespeed"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/store"
	"github.com/amir-saatchi/jenab/internal/viewrun"
)

// The page-speed test (P3-12): the six-block page of internal/pagespeed
// on the real services, drawn headless by the CPU painter. It checks what
// the page shows and keeps loose limits for CI; cmd/jenab-bench -page
// measures the same page in the app's window on the GPU, where the
// numbers of SPEC 5.3, 5.4 and 5.9 come from.

// The CI limits: several times what the bench measures, so a slow runner
// passes and only a real regression fails.
const (
	speedOpenLimit   = 8 * time.Second // N-05 is 1.5 s in the window
	speedFilterLimit = 8 * time.Second
	speedPageLimit   = 2 * time.Second // N-03 is 50 ms for a 500-row page
	speedFrameLimit  = 2 * time.Second // a CPU-painted frame of the whole page
)

// speedProject is the page-speed project in a scratch data folder, on
// the real services.
func speedProject(t testing.TB) (state.API, id.Project) {
	t.Helper()
	ctx := context.Background()
	root := t.TempDir()
	paths := config.Paths{Root: root, Settings: filepath.Join(root, "config.yaml"), Registry: filepath.Join(root, "registry.db"),
		Logs: filepath.Join(root, "logs")}.WithDataFolder(filepath.Join(root, "data"))
	reg, err := store.OpenRegistry(ctx, paths.Registry)
	if err != nil {
		t.Fatal(err)
	}
	pm := project.NewManager(project.Deps{Paths: paths, Registry: reg})
	t.Cleanup(func() {
		if err := pm.CloseAll(context.Background()); err != nil {
			t.Error(err)
		}
		reg.Close()
	})
	b := app.NewServices(app.Services{Projects: pm, Registry: reg})
	pid, err := pm.Create(ctx, "Speed")
	if err != nil {
		t.Fatal(err)
	}
	p, err := pm.Open(ctx, pid)
	if err != nil {
		t.Fatal(err)
	}
	err = pagespeed.Fill(ctx, p.DB.DB)
	p.Release()
	if err != nil {
		t.Fatal(err)
	}
	return state.API{Projects: b.Project, Chats: b.Chat, Bucket: app.NativeBucket{BucketService: b.Bucket},
		Views: b.Views, Configs: b.Config, Forms: b.Forms}, pid
}

// speedRig is the page open in a headless window, with what the test
// drives it through.
type speedRig struct {
	t    testing.TB
	st   *state.Stores
	loop *statetest.Loop
	tt   *kit.Tester
	ref  state.ChatRef
	show func() // starts drawing the page, as the shell does once docked
}

func newSpeedRig(t testing.TB, w, h int) *speedRig {
	api, pid := speedProject(t)
	loop := &statetest.Loop{}
	st := state.NewStores(api, loop.Post)
	t.Cleanup(st.Close)
	scr := pages.New(st)
	r := &speedRig{t: t, st: st, loop: loop, ref: state.ChatRef{Project: pid, Chat: "chat-1"}}
	shown := false
	tt, err := kit.NewTester(func(c *kit.Context) {
		kit.Root(c, func() {
			kit.Column(c).Grow(1).AlignItems(kit.Stretch).Children(func() {
				// What the chat docks, as the shell draws it: a filter change
				// writes its values back there (P3-10), and a page drawn with
				// other filters than its own is another open.
				if d, ok := st.Shell.Open[r.ref]; shown && ok && d.Kind == "page" {
					scr.View(c, r.ref.Project, r.ref.Chat, d, nil)
				}
			})
		})
	}, w, h, false)
	if err != nil {
		t.Fatal(err)
	}
	r.tt = tt
	r.show = func() { shown = true }
	return r
}

func (r *speedRig) page() *state.OpenPage { return r.st.OpenPages.Open[r.ref] }

// filled reports whether every block of the page shows an answer of the
// latest run, and the form its fields.
func (r *speedRig) filled() bool {
	p := r.page()
	if p == nil || p.Page == nil || len(p.Blocks) != len(pagespeed.Blocks) {
		return false
	}
	for _, b := range p.Blocks {
		if b.Loading || b.Refreshing || b.Block == nil {
			return false
		}
		if b.Block.Type == "form" && (b.Form == nil || b.Form.Loading) {
			return false
		}
	}
	return true
}

// until drains the posted work until cond holds, and returns how long
// it took.
func (r *speedRig) until(what string, cond func() bool) time.Duration {
	r.t.Helper()
	start := time.Now()
	end := start.Add(60 * time.Second)
	for !r.loop.Drain(cond) {
		if time.Now().After(end) {
			r.t.Fatalf("%s: timed out: %q", what, r.tt.Texts())
		}
	}
	return time.Since(start)
}

// frame draws a frame and returns how long it took.
func (r *speedRig) frame() time.Duration {
	start := time.Now()
	r.tt.Frame()
	return time.Since(start)
}

// speedOpen is one open of the page: from the click to the frame with
// every block filled.
type speedOpen struct {
	total, filled, lastFrame time.Duration
	took                     map[string]time.Duration // each block's own, viewrun.Block.Took
}

// open docks the page, as a click in the Pages tab does, and draws until
// every block is filled.
func (r *speedRig) open() speedOpen {
	r.t.Helper()
	start := time.Now()
	r.st.OpenPage(r.ref.Project, r.ref.Chat, pagespeed.Page, pagespeed.Filters)
	r.show()
	r.tt.Frame() // the frame after the click: the screen starts the load
	r.until("open", r.filled)
	o := speedOpen{filled: time.Since(start), took: map[string]time.Duration{}}
	o.lastFrame = r.frame()
	o.total = time.Since(start)
	for place, b := range r.page().Blocks {
		o.took[place] = b.Block.Took
	}
	return o
}

// TestPageSpeed opens the six-block page, changes its filter, pages its
// table, scrolls it and resizes the window, checking what each shows and
// keeping each under a loose limit.
func TestPageSpeed(t *testing.T) {
	r := newSpeedRig(t, 1280, 900)
	o := r.open()
	t.Logf("open: %v to the filled frame (filled %v, that frame %v); blocks %v", o.total, o.filled, o.lastFrame, o.took)
	if o.total > speedOpenLimit {
		t.Errorf("the page took %v to show every block, over %v", o.total, speedOpenLimit)
	}
	p := r.page()
	for place, typ := range pagespeed.Blocks {
		b := p.Blocks[place]
		if b.Block.Error != "" || b.Block.Notice != "" || b.Block.Type != typ {
			t.Errorf("block %s: %s, error %q, notice %q; want a %s", place, b.Block.Type, b.Block.Error, b.Block.Notice, typ)
		}
	}
	tb := p.Blocks[pagespeed.TablePlace].Block.Table
	if tb == nil || len(tb.Rows) != pagespeed.PageSize || tb.Total != pagespeed.Rows || len(tb.Columns) != 12 {
		t.Fatalf("the table: %+v", tb)
	}
	line := p.Blocks[pagespeed.LinePlace].Block.Chart
	if line == nil || len(line.Series) != 1 || len(line.Series[0].Y) != pagespeed.Rows {
		t.Fatalf("the line chart: %+v", line)
	}
	bars := p.Blocks[pagespeed.BarPlace].Block.Chart
	if bars == nil || len(bars.Categories) != 8 || len(bars.Series) != 1 {
		t.Fatalf("the bar chart: %+v", bars)
	}
	stat := p.Blocks[pagespeed.StatPlace].Block.Stat
	if stat == nil || stat.Value == nil {
		t.Fatalf("the stat: %+v", stat)
	}
	// The form's select reads its choices from regions.
	if f := p.Blocks[pagespeed.FormPlace].Form; f == nil || f.Err != "" || len(f.Form.Fields) == 0 ||
		f.Form.Fields[0].Field != "region" || len(f.Form.Fields[0].Options) != 8 || f.Form.Fields[0].Problem != "" {
		t.Fatalf("the form: %+v", f)
	}
	// Every data block but the form binds the page filter, so it runs
	// again when the filter changes.
	for place, typ := range pagespeed.Blocks {
		if binds := slices.Contains(p.Blocks[place].Block.Params, pagespeed.Param); binds != (typ != "form") {
			t.Errorf("block %s (%s) binds %s: %v", place, typ, pagespeed.Param, binds)
		}
	}
	for _, s := range []string{"Readings", "Mean value", "Value by hour", "Samples by region", "Add a note", "How to read it.", "Rows 1–500 of 10,000"} {
		if !kit.Shows(r.tt, s) {
			t.Errorf("the page doesn't show %q", s)
		}
	}
	for _, name := range []string{"Readings", "Mean value", "Value by hour", "Samples by region", "Add a note"} {
		if !kit.HasRole(r.tt, "region", name) {
			t.Errorf("no block %s", name)
		}
	}

	// A 500-row page of the table from Go (N-03).
	start := time.Now()
	r.st.OpenPages.SetTable(r.ref, pagespeed.TablePlace, viewrun.TableRequest{Page: 7})
	got := r.until("page 8", r.filled)
	f := r.frame()
	took := r.page().Blocks[pagespeed.TablePlace].Block.Took
	t.Logf("table page 8: %v in Go, %v to answer, then a frame of %v (%v in all)", took, got, f, time.Since(start))
	if tb := r.page().Blocks[pagespeed.TablePlace].Block.Table; tb.Page != 7 || len(tb.Rows) != pagespeed.PageSize {
		t.Errorf("page 8: page %d, %d rows", tb.Page, len(tb.Rows))
	}
	if took > speedPageLimit || f > speedFrameLimit {
		t.Errorf("a table page took %v in Go and a frame of %v, over %v and %v", took, f, speedPageLimit, speedFrameLimit)
	}

	// Scrolling the table, a frame a move.
	tx, ty, tw, th, ok := kit.RoleBounds(r.tt, "table", "Readings")
	if !ok {
		t.Fatal("no table Readings")
	}
	t.Logf("the table is at %v,%v, %v by %v", tx, ty, tw, th)
	// On a page the table shows at most pages.TableRows rows and scrolls
	// its own, so it builds only those in view.
	if rows := kit.TableRowsIn(th + 0.5); rows < pages.MinTableRows || rows > pages.TableRows || th > kit.TableRowsHeight(rows)+1 {
		t.Errorf("the table is %v tall, %d rows", th, rows)
	}
	// Page 8, newest first: IDs 6,500 down to 6,001.
	if !kit.Shows(r.tt, "6,500") || kit.Shows(r.tt, "6,300") {
		t.Errorf("page 8 doesn't start at 6,500, or builds rows out of view: %q", r.tt.Texts())
	}
	var scroll []time.Duration
	x, y := tx+tw/2, ty+min(th/2, 200)
	// 30 touchpad moves of 600 px, at once each: the 500 rows are
	// 18,000 px.
	for range 30 {
		r.tt.Scroll(x, y, 0, 600)
		scroll = append(scroll, r.frame())
	}
	if kit.Shows(r.tt, "6,500") || !kit.Shows(r.tt, "6,001") {
		t.Errorf("the wheel didn't scroll the table to its last row: %q", r.tt.Texts())
	}
	slices.Sort(scroll)
	t.Logf("scroll: frames median %v, max %v", scroll[len(scroll)/2], scroll[len(scroll)-1])
	if scroll[len(scroll)-1] > speedFrameLimit {
		t.Errorf("a scroll frame took %v, over %v", scroll[len(scroll)-1], speedFrameLimit)
	}

	// The page filter (N-05's filter change): every data block runs again.
	start = time.Now()
	r.st.OpenPages.SetFilter(r.ref, pagespeed.Param, pagespeed.Later)
	got = r.until("the filter", r.filled)
	f = r.frame()
	t.Logf("filter: %v to answer, then a frame of %v (%v in all)", got, f, time.Since(start))
	if d := time.Since(start); d > speedFilterLimit {
		t.Errorf("the filter change took %v, over %v", d, speedFilterLimit)
	}
	p = r.page()
	if line := p.Blocks[pagespeed.LinePlace].Block.Chart; len(line.Series[0].Y) != pagespeed.LaterRows {
		t.Errorf("after the filter the line has %d points, want %d", len(line.Series[0].Y), pagespeed.LaterRows)
	}
	if tb := p.Blocks[pagespeed.TablePlace].Block.Table; tb.Total != pagespeed.LaterRows || tb.Page != 0 {
		t.Errorf("after the filter the table has %d rows, on page %d; want %d on the first", tb.Total, tb.Page, pagespeed.LaterRows)
	}
	// The stat and the bars ran again on the filter, with new values.
	if st := p.Blocks[pagespeed.StatPlace].Block.Stat; st == nil || st.Value == stat.Value {
		t.Errorf("the stat didn't change with the filter: %v, then %+v", stat.Value, st)
	}
	if b := p.Blocks[pagespeed.BarPlace].Block.Chart; b == nil || len(b.Series) != 1 || slices.Equal(b.Series[0].Y, bars.Series[0].Y) {
		t.Errorf("the bars didn't change with the filter: %+v", b)
	}

	// Resizing the window: wide and narrower, a frame each.
	var resize []time.Duration
	for i := range 10 {
		r.tt.SetSize(1280-280*(i%2), 900)
		resize = append(resize, r.frame())
	}
	slices.Sort(resize)
	t.Logf("resize: frames median %v, max %v", resize[len(resize)/2], resize[len(resize)-1])
	if resize[len(resize)-1] > speedFrameLimit {
		t.Errorf("a resize frame took %v, over %v", resize[len(resize)-1], speedFrameLimit)
	}

	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	t.Logf("Go heap after: %.0f MB in use", float64(ms.HeapInuse)/(1<<20))
	if os.Getenv("JENAB_SHOTS") != "" {
		shot(t, &fixture{tt: r.tt}, "speed")
	}
}

// TestPageTableCap: in a short window the table shows fewer rows, never
// under pages.MinTableRows, so the next block shows below it, and the
// wheel, which turns the table first, scrolls the page once the table's
// rows end (P3-12 review). 640×480 is SPEC 5.12's least window.
func TestPageTableCap(t *testing.T) {
	for _, size := range [][2]int{{640, 480}, {1280, 800}} {
		w, h := size[0], size[1]
		t.Run(fmt.Sprintf("%dx%d", w, h), func(t *testing.T) {
			r := newSpeedRig(t, w, h)
			r.open()
			r.frame() // the tables take their height from the page's last frame
			// MyGo v0.11's bounds are only what shows, so the page scrolls
			// the table's block to its top first, the wheel on the block's
			// title.
			_, by, _, _, _ := kit.RoleBounds(r.tt, "region", "Readings")
			tx, ty, tw, th, ok := kit.RoleBounds(r.tt, "table", "Readings")
			if !ok {
				t.Fatal("no table Readings")
			}
			if top := float32(48 + 24); by > top {
				r.tt.Scroll(tx+tw/2, (by+ty)/2, 0, by-top)
				r.frame()
				tx, ty, tw, th, _ = kit.RoleBounds(r.tt, "table", "Readings")
			}
			rows := kit.TableRowsIn(th + 0.5)
			want := min(pages.TableRows, max(pages.MinTableRows, kit.TableRowsIn(0.6*float32(h-48))))
			t.Logf("the table: %d rows, %v tall at %v", rows, th, ty)
			if rows < pages.MinTableRows || rows > pages.TableRows || rows < want-1 || rows > want+1 {
				t.Errorf("the table shows %d rows; want about %d", rows, want)
			}
			// The next block shows under the table block when that is at
			// the top of the page: the block, the rows' gap, the page's
			// padding and the bar fit the window with room to spare.
			// At 640×480 the table's least rows leave about 29 px: the next
			// block's border and the top of its title.
			_, _, _, bh, _ := kit.RoleBounds(r.tt, "region", "Readings")
			room := float32(h) - (48 + 24 + bh + 24)
			t.Logf("the table block is %v tall: %v left for the next one", bh, room)
			if room < 20 {
				t.Errorf("the table block is %v tall: only %v left for the next one", bh, room)
			}
			// The wheel turns the table's rows until they end; the page
			// stays.
			x, y := tx+tw/2, ty+min(th/2, 100)
			for i := 0; !kit.Shows(r.tt, "9,501"); i++ {
				if i == 100 {
					t.Fatal("the wheel never reached the table's last row")
				}
				r.tt.Scroll(x, y, 0, 300)
				r.frame()
				if _, ny, _, _, _ := kit.RoleBounds(r.tt, "table", "Readings"); ny != ty {
					t.Fatalf("the page scrolled while the table had rows left: the table went from %v to %v", ty, ny)
				}
			}
			// At the table's end the wheel scrolls the page, and the next
			// block comes into view.
			for range 4 {
				r.tt.Scroll(x, y, 0, 300)
				r.frame()
			}
			_, ny, _, _, _ := kit.RoleBounds(r.tt, "table", "Readings")
			_, my, _, mh, ok := kit.RoleBounds(r.tt, "region", "Mean value")
			if ny >= ty || !ok || my+mh/2 > float32(h) {
				t.Errorf("past the table's end the page didn't scroll to the next block: table %v then %v, Mean value at %v of %v", ty, ny, my, h)
			}
			if os.Getenv("JENAB_SHOTS") != "" {
				shot(t, &fixture{tt: r.tt}, fmt.Sprintf("speed-cap-%dx%d", w, h))
			}
		})
	}
}
