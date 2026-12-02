package pages_test

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/app"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/native/kit"
	"github.com/amir-saatchi/jenab/internal/native/pages"
	"github.com/amir-saatchi/jenab/internal/native/state"
	"github.com/amir-saatchi/jenab/internal/native/state/statetest"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/store"
	"github.com/amir-saatchi/jenab/internal/view"
	"github.com/amir-saatchi/jenab/internal/viewrun"
	"github.com/amir-saatchi/jenab/internal/viewwrite"
)

// The page screen alone, on fake services: a page with every page block,
// its views answered by the test, in a light and a dark window.

const (
	faCard = "اخبار بیت‌کوین"
	faText = "قیمت‌ها هر روز به‌روز می‌شوند."
)

const overview = `version: 1
id: overview
title: Overview
description: Prices and news of the week.
filters:
  - { param: from_date, control: date, label: "From" }
  - { param: coin, control: text, label: "Coin" }
actions:
  - { label: "Add keyword", open_form: add_keyword }
rows:
  - [ { heading: "Prices" } ]
  - [ { view: btc_last_price, span: 4 }, { view: btc_price_chart } ]
  - [ { card: "` + faCard + `", rows: [ [ { view: btc_news_list, span: 8 }, { image: images/logo.png, alt: "Logo" } ] ] } ]
  - [ { text: "Read [web](https://example.com/notes) or [js](javascript:alert(1)). <b>Bold</b>\n\n` + faText + `", span: 8 }, { filter: coin } ]
  - [ { button: "Refresh prices", run_pipeline: btc_daily, tone: green, confirm: true } ]
`

// run is one Start of views.
type run struct {
	req  viewrun.PageRequest
	out  func(viewrun.Answer)
	done func(error)
}

// views records the runs; the test answers for them. A Start stops the
// run before it, as the ViewService does.
type views struct {
	mu   sync.Mutex
	runs []*run
}

func (v *views) Start(_ string, _ id.Project, _ string, req viewrun.PageRequest, out func(viewrun.Answer), done func(error)) {
	v.mu.Lock()
	var old *run
	if len(v.runs) > 0 {
		old = v.runs[len(v.runs)-1]
	}
	v.runs = append(v.runs, &run{req: req, out: out, done: done})
	v.mu.Unlock()
	if old != nil {
		old.done(context.Canceled)
	}
}

func (v *views) Stop(string) {}

func (v *views) last() *run {
	v.mu.Lock()
	defer v.mu.Unlock()
	if len(v.runs) == 0 {
		return nil
	}
	return v.runs[len(v.runs)-1]
}

func (v *views) count() int {
	v.mu.Lock()
	defer v.mu.Unlock()
	return len(v.runs)
}

type configs struct {
	mu    sync.Mutex
	pages map[string]string
	rev   int
}

func (f *configs) Read(_ context.Context, _ id.Project, kind store.ConfigKind, cid string) (store.Config, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	y, ok := f.pages[cid]
	if kind != store.KindPage || !ok {
		return store.Config{}, store.ErrNotFound
	}
	f.rev++
	return store.Config{Kind: kind, ID: cid, YAML: y, Revision: f.rev}, nil
}

type forms struct{ state.FormsAPI }

func (forms) Open(_ context.Context, _ id.Project, fid string, key any) (viewwrite.Form, error) {
	return viewwrite.Form{View: fid, Title: "Add keyword", Action: "insert", Key: key,
		Fields: []viewwrite.Field{{Field: "keyword", Label: "Keyword", Control: "text", Required: true}}}, nil
}

type fixture struct {
	f      *statetest.Fake
	loop   *statetest.Loop
	st     *state.Stores
	scr    *pages.Screen
	tt     *kit.Tester
	views  *views
	config *configs
	p      id.Project
	ch     id.Chat
	docked state.Docked
}

// logo is a picture for the image block.
func logo(t *testing.T) []byte {
	img := image.NewRGBA(image.Rect(0, 0, 60, 40))
	for y := range 40 {
		for x := range 60 {
			img.Set(x, y, color.RGBA{200, 120, 30, 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func open(t *testing.T, dark bool, w, h int) *fixture {
	t.Helper()
	return openPage(t, dark, w, h, overview, nil)
}

// openPage opens the page overview as y has it; files, if not nil, adds
// files to the project first.
func openPage(t *testing.T, dark bool, w, h int, y string, files func(f *statetest.Fake, p id.Project)) *fixture {
	t.Helper()
	x := &fixture{f: statetest.New(), loop: &statetest.Loop{}, views: &views{},
		config: &configs{pages: map[string]string{"overview": y}}}
	x.p, x.ch = x.f.AddProject("Prices")
	x.f.AddFile(x.p, "images/logo.png", statetest.File{Data: logo(t), MIME: "image/png"})
	if files != nil {
		files(x.f, x.p)
	}
	api := x.f.API()
	api.Views, api.Configs, api.Forms = x.views, x.config, forms{}
	x.st = state.NewStores(api, x.loop.Post)
	t.Cleanup(x.st.Close)
	x.st.OpenPage(x.p, x.ch, "overview", `{"from_date":"2026-09-01"}`)
	x.docked = state.Docked{Kind: "page", Key: "overview", Filters: `{"from_date":"2026-09-01"}`}
	x.scr = pages.New(x.st)
	tt, err := kit.NewTester(func(c *kit.Context) {
		kit.Root(c, func() {
			kit.Column(c).Grow(1).AlignItems(kit.Stretch).Children(func() {
				// What the chat docks, as the shell draws it.
				if d, ok := x.st.Shell.Open[state.ChatRef{Project: x.p, Chat: x.ch}]; ok {
					x.docked = d
				}
				x.scr.View(c, x.p, x.ch, x.docked, nil)
			})
		})
	}, w, h, dark)
	if err != nil {
		t.Fatal(err)
	}
	tt.UseScreenReader()
	x.tt = tt
	x.draw()
	if !x.loop.Drain(func() bool { return x.views.count() > 0 }) {
		t.Fatal("the page didn't run")
	}
	return x
}

// draw draws and runs what the frames started.
func (x *fixture) draw() {
	for range 3 {
		x.tt.Frame()
		x.loop.Drain(nil)
	}
	x.tt.Advance(time.Second)
	x.tt.Frame()
}

func both(t *testing.T, test func(t *testing.T, dark bool)) {
	for _, dark := range []bool{false, true} {
		name := "light"
		if dark {
			name = "dark"
		}
		t.Run(name, func(t *testing.T) { test(t, dark) })
	}
}

var (
	lastPrice = &viewrun.Block{Place: "1.0", View: "btc_last_price", Type: "stat", Title: "Last price",
		Params: []string{"from_date"},
		Stat:   &viewrun.Stat{Value: 64250.5, Format: "currency", Options: viewrun.FormatOptions{Currency: "USD"}, Caption: "On 2026-09-30"}}
	priceChart = &viewrun.Block{Place: "1.1", View: "btc_price_chart", Type: "chart", Title: "Price",
		Params: []string{"from_date"},
		Chart: &viewrun.Chart{Type: "line", Categories: []string{"09-28", "09-29", "09-30"},
			Series: []viewrun.ChartSeries{{Name: "Close", Y: []float64{63000, 63800, 64250}}}}}
	newsList = &viewrun.Block{Place: "2.0.0.0", View: "btc_news_list", Type: "table", Title: "News",
		Params:  []string{"from_date", "coin", "source"},
		Filters: []viewrun.Filter{{Param: "source", Control: "text", Label: "Source"}},
		Table: &viewrun.Table{Columns: []viewrun.Column{{Field: "title", Label: "Title", Format: "text"}},
			Rows: [][]any{{"ETF inflows rise"}, {"Miners hold"}}, Total: 2, PageSize: 25}}
)

// answer answers the run r with the page's filters and the blocks given.
func answer(r *run, blocks ...*viewrun.Block) {
	r.out(viewrun.Answer{Filters: []viewrun.Filter{
		{Param: "from_date", Control: "date", Label: "From", Value: "2026-09-01"},
		{Param: "coin", Control: "text", Label: "Coin"},
	}})
	for _, b := range blocks {
		r.out(viewrun.Answer{Block: b})
	}
}

// region is the bounds of the element named name, the largest of them: a
// block's region over its heading.
func region(t *testing.T, tt *kit.Tester, name string) kit.AccessInfo {
	t.Helper()
	var out kit.AccessInfo
	found := false
	for _, a := range tt.AccessAll() {
		if a.Name == name && (!found || a.Bounds.W*a.Bounds.H > out.Bounds.W*out.Bounds.H) {
			out, found = a, true
		}
	}
	if !found {
		t.Fatalf("nothing is named %q in %q", name, tt.Texts())
	}
	return out
}

func tabTo(t *testing.T, tt *kit.Tester, name string) {
	t.Helper()
	for range 80 {
		tt.Key(0, kit.KeyTab)
		if tt.Focused(name) {
			return
		}
	}
	t.Fatalf("Tab did not reach %q", name)
}

// shot saves the window as pages-name-theme.png in the folder JENAB_SHOTS
// names, for a look outside the repo; without it, nothing.
func shot(t *testing.T, x *fixture, name string) {
	t.Helper()
	dir := os.Getenv("JENAB_SHOTS")
	if dir == "" {
		return
	}
	theme := "light"
	if filepath.Base(t.Name()) == "dark" {
		theme = "dark"
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, x.tt.Image()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "pages-"+name+"-"+theme+".png"), buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Every page block, a card in a row, and the header: each block in its
// place, named for a screen reader, reached by the keyboard.
func TestPageShowsEveryBlock(t *testing.T) {
	both(t, func(t *testing.T, dark bool) {
		x := open(t, dark, 1280, 1400)
		r := x.views.last()
		if r.req.Only != nil || r.req.Values["from_date"] != "2026-09-01" {
			t.Fatalf("first run: only %v, values %v", r.req.Only, r.req.Values)
		}
		answer(r, lastPrice, priceChart, newsList)
		x.draw()
		x.draw()
		shot(t, x, "overview")
		tt := x.tt
		// The header: the title in the bar, the description, the actions.
		for _, s := range []string{"Overview", "Prices and news of the week.", "Add keyword"} {
			if !kit.Shows(tt, s) {
				t.Errorf("the header doesn't show %q", s)
			}
		}
		if d, _ := kit.Description(tt, "Overview"); d != "Page overview" {
			t.Errorf("the title's tooltip is %q", d)
		}
		// Blocks: heading, stat, chart, the card with a table and a
		// picture, the text, the filter and the button.
		if !kit.HasRole(tt, "heading", "Prices") {
			t.Error("the heading block is no heading")
		}
		for _, name := range []string{"Last price", "Price", "News"} {
			if !kit.HasRole(tt, "region", name) {
				t.Errorf("the block %s is no region", name)
			}
		}
		if !kit.Shows(tt, "ETF inflows rise") || !kit.Shows(tt, "09-30") || !kit.Shows(tt, "$64,250.50") {
			t.Errorf("the table or the chart shows no data: %q", tt.Texts())
		}
		if !kit.Shows(tt, faCard) || !kit.HasRole(tt, "image", "Logo") {
			t.Errorf("the card or its picture is missing: %q", tt.Texts())
		}
		if !kit.HasRole(tt, "button", "Refresh prices") {
			t.Error("no button block")
		}
		// The filter block shows Coin; the header leaves it out and shows
		// From. The table shows its own filter, Source.
		if !kit.HasRole(tt, "search", "Filter Coin") || !kit.HasRole(tt, "search", "Filters of Overview") ||
			!kit.HasRole(tt, "search", "Filters of News") {
			t.Fatal("the filters aren't where they belong")
		}
		header, coin := region(t, tt, "Filters of Overview"), region(t, tt, "Filter Coin")
		if from := region(t, tt, "From"); from.Bounds.Y > header.Bounds.Y+header.Bounds.H {
			t.Error("From isn't in the header")
		}
		if c := region(t, tt, "Coin"); c.Bounds.Y < coin.Bounds.Y || c.Bounds.Y > coin.Bounds.Y+coin.Bounds.H {
			t.Errorf("Coin %v isn't in its filter block %v", c.Bounds, coin.Bounds)
		}
		// The grid: 4 and 8 columns in a row; the card's table 8 of its 12.
		four, eight := region(t, tt, "Last price"), region(t, tt, "Price")
		if q := eight.Bounds.W / four.Bounds.W; q < 1.9 || q > 2.1 || four.Bounds.Y != eight.Bounds.Y {
			t.Errorf("4 and 8 columns: %v and %v", four.Bounds, eight.Bounds)
		}
		// A Persian card title starts on the right of its card.
		card, title := region(t, tt, faCard), smallest(tt, faCard)
		if title.Bounds.X+title.Bounds.W < card.Bounds.X+card.Bounds.W-30 || title.Bounds.X < card.Bounds.X+card.Bounds.W/2 {
			t.Errorf("the Persian card title is at %v in %v", title.Bounds, card.Bounds)
		}
		if !kit.Shows(tt, faText) {
			t.Errorf("the Persian text is missing: %q", tt.Texts())
		}
	})
}

// A text block's Markdown: links open only through SafeLink, and raw
// HTML is no markup.
func TestTextBlockLinks(t *testing.T) {
	x := open(t, false, 1280, 1400)
	answer(x.views.last(), lastPrice, priceChart, newsList)
	x.draw()
	if got := kit.Links(x.tt); !slices.Contains(got, "web") || !slices.Contains(got, "js") {
		t.Fatalf("links %q", got)
	}
	for _, l := range []string{"web", "js"} {
		if err := x.tt.Click(l); err != nil {
			t.Fatal(err)
		}
		x.draw()
	}
	if got := x.tt.OpenedURLs(); !slices.Equal(got, []string{"https://example.com/notes"}) {
		t.Errorf("the system opened %q", got)
	}
	// The tag is no markup: MyGo's Markdown leaves raw HTML out, and
	// the words stay as text.
	if !kit.Shows(x.tt, "Read web or js. Bold") {
		t.Errorf("the text: %q", x.tt.Texts())
	}
}

// One slow block: the others show their data while it loads.
func TestSlowBlockHoldsNoOther(t *testing.T) {
	x := open(t, false, 1280, 1400)
	r := x.views.last()
	answer(r, lastPrice, newsList)
	x.draw()
	if !kit.Shows(x.tt, "ETF inflows rise") || !kit.Shows(x.tt, "Last price") {
		t.Fatalf("the answered blocks don't show: %q", x.tt.Texts())
	}
	if !hasName(x.tt, "Loading btc_price_chart") || !kit.HasRole(x.tt, "region", "btc_price_chart") {
		t.Fatalf("the slow block shows no loading: %q", x.tt.Texts())
	}
	r.out(viewrun.Answer{Block: priceChart})
	x.draw()
	if !kit.Shows(x.tt, "09-30") {
		t.Fatal("the slow block didn't show its data")
	}
}

// Typing in a page filter runs only the blocks that bind it, with the
// value; the others keep their data.
func TestPageFilterRunsItsBlocks(t *testing.T) {
	x := open(t, false, 1280, 1400)
	answer(x.views.last(), lastPrice, priceChart, newsList)
	x.draw()
	tabTo(t, x.tt, "Coin")
	x.tt.Type("BTC")
	x.tt.Key(0, kit.KeyEnter)
	x.draw()
	r := x.views.last()
	if x.views.count() != 2 || !slices.Equal(r.req.Only, []string{"2.0.0.0"}) || r.req.Values["coin"] != "BTC" {
		t.Fatalf("the coin filter ran %v with %v", r.req.Only, r.req.Values)
	}
	if !hasName(x.tt, "Refreshing News") {
		t.Error("the news block shows no refresh")
	}
	if hasName(x.tt, "Refreshing Price") || !kit.Shows(x.tt, "ETF inflows rise") {
		t.Error("a block the filter doesn't reach refreshes, or the news went away")
	}
}

// smallest is the element named name with the smallest bounds: a title
// over the frame it names.
func smallest(tt *kit.Tester, name string) kit.AccessInfo {
	var out kit.AccessInfo
	found := false
	for _, a := range tt.AccessAll() {
		if a.Name == name && a.Bounds.W > 0 && (!found || a.Bounds.W*a.Bounds.H < out.Bounds.W*out.Bounds.H) {
			out, found = a, true
		}
	}
	return out
}

func hasName(tt *kit.Tester, name string) bool {
	for _, a := range tt.AccessAll() {
		if a.Name == name {
			return true
		}
	}
	return false
}

// A page changed by another chat: a deleted view's block shows its
// error, and the page read again shows its new title.
func TestLiveChange(t *testing.T) {
	x := open(t, false, 1280, 1400)
	answer(x.views.last(), lastPrice, priceChart, newsList)
	x.draw()
	runs := x.views.count()
	x.st.Apply(app.EventConfigs, project.ConfigsChanged{Project: x.p, Changes: []store.ConfigChange{
		{Kind: store.KindView, ID: "btc_price_chart", Op: "delete", Revision: 9}}})
	x.draw()
	r := x.views.last()
	if x.views.count() != runs+1 || !slices.Equal(r.req.Only, []string{"1.1"}) {
		t.Fatalf("a deleted view ran %v", r.req.Only)
	}
	r.out(viewrun.Answer{Block: &viewrun.Block{Place: "1.1", View: "btc_price_chart",
		Error: "There is no view btc_price_chart.", Issues: []string{"It was deleted."}}})
	x.draw()
	if !kit.Shows(x.tt, "There is no view btc_price_chart.") || !kit.Shows(x.tt, "ETF inflows rise") {
		t.Fatalf("the deleted view's block: %q", x.tt.Texts())
	}
	// The page saved again in another chat is read again.
	x.config.mu.Lock()
	x.config.pages["overview"] = strings.Replace(overview, "title: Overview", "title: Market", 1)
	x.config.mu.Unlock()
	x.st.Apply(app.EventConfigs, project.ConfigsChanged{Project: x.p, Changes: []store.ConfigChange{
		{Kind: store.KindPage, ID: "overview", Op: "save", Revision: 10}}})
	x.draw()
	if !kit.Shows(x.tt, "Market") {
		t.Fatalf("the changed page's title: %q", x.tt.Texts())
	}
	// Deleted, it says so.
	x.config.mu.Lock()
	delete(x.config.pages, "overview")
	x.config.mu.Unlock()
	x.st.Apply(app.EventConfigs, project.ConfigsChanged{Project: x.p, Changes: []store.ConfigChange{
		{Kind: store.KindPage, ID: "overview", Op: "delete", Revision: 11}}})
	x.draw()
	if pg := x.st.OpenPages.Open[state.ChatRef{Project: x.p, Chat: x.ch}]; pg != nil && pg.Err == "" && pg.Page != nil {
		t.Error("a deleted page is still shown as it was")
	}
}

// The button block in its tone asks first, then says pipelines can't
// run yet; the keyboard does it all.
func TestButtonConfirms(t *testing.T) {
	both(t, func(t *testing.T, dark bool) {
		x := open(t, dark, 1280, 1400)
		answer(x.views.last(), lastPrice, priceChart, newsList)
		x.draw()
		tabTo(t, x.tt, "Refresh prices")
		x.tt.Key(0, kit.KeyEnter)
		x.draw()
		if !kit.HasRole(x.tt, "dialog", "Run btc_daily?") && !kit.Shows(x.tt, "Run btc_daily?") {
			t.Fatalf("no question: %q", x.tt.Texts())
		}
		shot(t, x, "confirm")
		// Its default button is named for the action; Enter clicks it.
		x.tt.Key(0, kit.KeyEnter)
		x.draw()
		toasts := x.st.TakeToasts()
		if len(toasts) != 1 || toasts[0].Text != state.NoPipelines {
			t.Errorf("toasts %+v", toasts)
		}
		if kit.Shows(x.tt, "Run btc_daily?") {
			t.Error("the question stayed open")
		}
	})
}

// The header's open_form action opens the form in a dialog.
func TestActionOpensForm(t *testing.T) {
	x := open(t, false, 1280, 1400)
	answer(x.views.last(), lastPrice, priceChart, newsList)
	x.draw()
	if err := x.tt.Click("Add keyword"); err != nil {
		t.Fatal(err)
	}
	x.draw()
	if !kit.HasRole(x.tt, "dialog", "Add keyword") || !kit.Shows(x.tt, "Keyword") {
		t.Fatalf("no form dialog: %q", x.tt.Texts())
	}
}

// Below about 900 px the rows stack, each block the window's width.
func TestNarrowStacks(t *testing.T) {
	both(t, func(t *testing.T, dark bool) {
		x := open(t, dark, 700, 2400)
		answer(x.views.last(), lastPrice, priceChart, newsList)
		x.draw()
		shot(t, x, "narrow")
		four, eight := region(t, x.tt, "Last price"), region(t, x.tt, "Price")
		if four.Bounds.W != eight.Bounds.W || eight.Bounds.Y < four.Bounds.Y+four.Bounds.H || four.Bounds.W < 600 {
			t.Errorf("narrow: %v and %v should stack, full width", four.Bounds, eight.Bounds)
		}
	})
}

// A page that isn't there says so in place of its rows.
func TestMissingPage(t *testing.T) {
	x := open(t, false, 1000, 700)
	x.st.OpenPage(x.p, x.ch, "nothing", "")
	x.draw()
	if !kit.Shows(x.tt, "There is no page nothing.") {
		t.Fatalf("a missing page: %q", x.tt.Texts())
	}
}

// A run that fails as a whole says why over the blocks, which stay with
// Refresh; Refresh runs the page again, and its answers clear the error
// (P3-09 review).
func TestRunErrorKeepsThePage(t *testing.T) {
	both(t, func(t *testing.T, dark bool) {
		x := open(t, dark, 1280, 1400)
		r := x.views.last()
		answer(r, lastPrice)
		r.done(&app.UIError{Kind: app.KindInternal, Message: "The database is locked."})
		x.draw()
		shot(t, x, "run-error")
		tt := x.tt
		if !kit.Shows(tt, "This page didn't run") || !kit.Shows(tt, "The database is locked.") {
			t.Fatalf("no run error: %q", tt.Texts())
		}
		if kit.Shows(tt, "This page can't be shown") || !kit.HasRole(tt, "region", "Last price") || !kit.Shows(tt, "Prices and news of the week.") {
			t.Fatalf("the page should stay under the error: %q", tt.Texts())
		}
		// The blocks with no answer say so; the page says why, once.
		if !kit.Shows(tt, state.NotRun) {
			t.Errorf("the blocks with no answer: %q", tt.Texts())
		}
		alert, header := region(t, tt, "This page didn't run"), smallest(tt, "Prices and news of the week.")
		if alert.Bounds.Y > header.Bounds.Y {
			t.Errorf("the error %v should be over the page %v", alert.Bounds, header.Bounds)
		}
		runs := x.views.count()
		if err := tt.Click("Refresh the page"); err != nil {
			t.Fatal(err)
		}
		x.draw()
		if x.views.count() != runs+1 || kit.Shows(tt, "This page didn't run") {
			t.Fatalf("Refresh should run the page and clear the error: %d runs, %q", x.views.count()-runs, tt.Texts())
		}
		answer(x.views.last(), lastPrice, priceChart, newsList)
		x.draw()
		if kit.Shows(tt, "The database is locked.") || !kit.Shows(tt, "ETF inflows rise") {
			t.Fatalf("after the answers: %q", tt.Texts())
		}
	})
}

const brokenBlocks = `version: 1
id: overview
title: Overview
filters:
  - { param: coin, control: text, label: "Coin" }
rows:
  - [ { filter: nope } ]
  - [ { image: images/big.png, alt: "Big" } ]
`

// A filter block whose filter the page doesn't have, and a picture too
// large to read, say so in their place (P3-09 review).
func TestBlocksThatCantShowSaySo(t *testing.T) {
	both(t, func(t *testing.T, dark bool) {
		x := openPage(t, dark, 1000, 700, brokenBlocks, func(f *statetest.Fake, p id.Project) {
			f.AddFile(p, "images/big.png", statetest.File{Data: make([]byte, state.ImageLimit+1), MIME: "image/png"})
		})
		answer(x.views.last())
		x.draw()
		x.draw()
		shot(t, x, "cant-show")
		if !kit.Shows(x.tt, pages.NoFilter) || !kit.HasRole(x.tt, "status", "Filter nope") {
			t.Errorf("the filter block shows nothing: %q", x.tt.Texts())
		}
		if !kit.Shows(x.tt, pages.TooLarge) || kit.Shows(x.tt, "The picture can't be read.") {
			t.Errorf("a picture too large: %q", x.tt.Texts())
		}
	})
}

const (
	faTitle  = "نمای کلی"
	faDesc   = "قیمت‌ها و اخبار این هفته، هر روز به‌روز."
	faFilter = "از تاریخ"
	faAction = "افزودن کلیدواژه"
	faButton = "به‌روزرسانی قیمت‌ها"
)

const persianPage = `version: 1
id: overview
title: "` + faTitle + `"
description: "` + faDesc + `"
filters:
  - { param: from_date, control: date, label: "` + faFilter + `" }
actions:
  - { label: "` + faAction + `", open_form: add_keyword }
rows:
  - [ { button: "` + faButton + `", run_pipeline: btc_daily, tone: green } ]
`

// inkSpan is the left and right edges of what is drawn in a's box: the
// pixels unlike its most common one, its background.
func inkSpan(tt *kit.Tester, a kit.AccessInfo) (lo, hi int) {
	img := tt.Image()
	x0, x1, y0, y1 := int(a.Bounds.X), int(a.Bounds.X+a.Bounds.W), int(a.Bounds.Y), int(a.Bounds.Y+a.Bounds.H)
	count := map[color.RGBA]int{}
	var bg color.RGBA
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			c := img.RGBAAt(x, y)
			if count[c]++; count[c] > count[bg] {
				bg = c
			}
		}
	}
	lo, hi = x1, x0
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			if img.RGBAAt(x, y) != bg {
				lo, hi = min(lo, x), max(hi, x)
			}
		}
	}
	return lo, hi
}

// A Persian page: its title in the bar, its description and its filter's
// label start on the right, and its actions and buttons read in Persian
// (P3-09 review).
func TestPersianPage(t *testing.T) {
	both(t, func(t *testing.T, dark bool) {
		x := openPage(t, dark, 1000, 700, persianPage, nil)
		x.views.last().out(viewrun.Answer{Filters: []viewrun.Filter{
			{Param: "from_date", Control: "date", Label: faFilter, Value: "2026-09-01"},
		}})
		x.draw()
		shot(t, x, "persian")
		tt := x.tt
		for _, s := range []string{faTitle, faDesc, faFilter, faAction} {
			if !kit.Shows(tt, s) {
				t.Errorf("the page doesn't show %q: %q", s, tt.Texts())
			}
		}
		if d, _ := kit.Description(tt, faTitle); d != "Page overview" {
			t.Errorf("the title's tooltip is %q", d)
		}
		if !kit.HasRole(tt, "button", faButton) || !kit.HasRole(tt, "button", faAction) {
			t.Error("the Persian buttons aren't named")
		}
		desc := smallest(tt, faDesc)
		if lo, hi := inkSpan(tt, desc); hi < int(desc.Bounds.X+desc.Bounds.W)-8 || lo < int(desc.Bounds.X+desc.Bounds.W/3) {
			t.Errorf("the description inks %d..%d of %v: it should start on the right", lo, hi, desc.Bounds)
		}
		label := smallest(tt, faFilter)
		field := region(t, tt, faFilter)
		if lo, hi := inkSpan(tt, label); hi < int(field.Bounds.X+field.Bounds.W)-12 || lo < int(field.Bounds.X+field.Bounds.W/3) {
			t.Errorf("the filter label inks %d..%d of the field %v: it should start on the right", lo, hi, field.Bounds)
		}
	})
}

// Every built-in unit has its component (R-47).
func TestRegisterFillsEveryUnit(t *testing.T) {
	for _, kind := range []view.Kind{view.PageBlock, view.Data} {
		for _, typ := range view.Default.Types(kind) {
			if _, ok := view.Default.Component(kind, typ).(pages.Component); !ok {
				t.Errorf("%v %s has no component", kind, typ)
			}
		}
	}
}
