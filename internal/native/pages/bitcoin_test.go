package pages_test

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/app"
	"github.com/amir-saatchi/jenab/internal/config"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/limit"
	"github.com/amir-saatchi/jenab/internal/native/kit"
	"github.com/amir-saatchi/jenab/internal/native/pages"
	"github.com/amir-saatchi/jenab/internal/native/state"
	"github.com/amir-saatchi/jenab/internal/native/state/statetest"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/sqlworker"
	"github.com/amir-saatchi/jenab/internal/store"
)

// TestMain lets the test binary be its own query worker, for the views'
// queries on the real services.
func TestMain(m *testing.M) {
	sqlworker.IfWorker()
	os.Exit(m.Run())
}

// bitcoin is the project of the views-and-pages scenarios (SPEC 9.1),
// from its fixture, on the real services in a scratch data folder.
func bitcoin(t *testing.T) (state.API, id.Project) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "scenarios", "views-and-pages", "data.sql"))
	if err != nil {
		t.Fatal(err)
	}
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
	pid, err := pm.Create(ctx, "Bitcoin")
	if err != nil {
		t.Fatal(err)
	}
	p, err := pm.Open(ctx, pid)
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.Do(ctx, p.DB.DB, limit.Interactive, func(tx *sql.Tx) (sql.Result, error) {
		return tx.ExecContext(ctx, string(data))
	})
	p.Release()
	if err != nil {
		t.Fatal(err)
	}
	return state.API{Projects: b.Project, Chats: b.Chat, Bucket: app.NativeBucket{BucketService: b.Bucket},
		Views: b.Views, Configs: b.Config, Forms: b.Forms}, pid
}

// The Bitcoin page from its fixture: its views run on the project's
// database and the screen shows their data.
func TestBitcoinPageFromFixtures(t *testing.T) {
	api, pid := bitcoin(t)
	loop := &statetest.Loop{}
	st := state.NewStores(api, loop.Post)
	t.Cleanup(st.Close)
	scr := pages.New(st)
	ch := id.Chat("chat-1")
	// The fixture's prices are of September 2026; from_date's default,
	// today-30d, would leave them out on a later day.
	const filters = `{"from_date":"2026-09-01"}`
	st.OpenPage(pid, ch, "bitcoin", filters)
	d := state.Docked{Kind: "page", Key: "bitcoin", Filters: filters}
	for _, dark := range []bool{false, true} {
		tt, err := kit.NewTester(func(c *kit.Context) {
			kit.Root(c, func() {
				kit.Column(c).Grow(1).AlignItems(kit.Stretch).Children(func() { scr.View(c, pid, ch, d, nil) })
			})
		}, 1280, 900, dark)
		if err != nil {
			t.Fatal(err)
		}
		tt.UseScreenReader()
		ready := func() bool {
			tt.Frame()
			pg := st.OpenPages.Open[state.ChatRef{Project: pid, Chat: ch}]
			if pg == nil || pg.Page == nil {
				return false
			}
			for _, bl := range pg.Blocks {
				if bl.Loading || bl.Refreshing {
					return false
				}
			}
			return len(pg.Blocks) == 3
		}
		end := time.Now().Add(60 * time.Second)
		for !loop.Drain(ready) {
			if time.Now().After(end) {
				t.Fatalf("the page didn't load: %q", tt.Texts())
			}
		}
		for range 3 {
			tt.Frame()
			loop.Drain(nil)
		}
		x := &fixture{tt: tt}
		if dark {
			t.Run("dark", func(t *testing.T) { shot(t, x, "bitcoin") })
		} else {
			t.Run("light", func(t *testing.T) { shot(t, x, "bitcoin") })
		}
		for _, s := range []string{"Bitcoin", "Price and news", "From", "$63,020", "USD, last close",
			"Exchange outage delays withdrawals", "ETF inflows reach a monthly high"} {
			if !kit.Shows(tt, s) {
				t.Errorf("dark %v: the page doesn't show %q: %q", dark, s, tt.Texts())
			}
		}
		for _, name := range []string{"Last price", "BTC price", "News"} {
			if !kit.HasRole(tt, "region", name) {
				t.Errorf("dark %v: no block %s", dark, name)
			}
		}
		// The page's from_date covers each view's own: no block shows one.
		if kit.HasRole(tt, "search", "Filters of News") || kit.HasRole(tt, "search", "Filters of BTC price") {
			t.Errorf("dark %v: a block shows the filter the page covers", dark)
		}
	}
}

// posted keeps what the stores post, to run on the test goroutine, the UI
// thread here, only when the test drains it.
type posted struct {
	mu sync.Mutex
	fn []func()
}

func (q *posted) post(fn func()) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.fn = append(q.fn, fn)
}

func (q *posted) take() []func() {
	q.mu.Lock()
	defer q.mu.Unlock()
	fn := q.fn
	q.fn = nil
	return fn
}

// The real ViewService answers the open page only through post: between
// drains, while the read, the run and its answers are under way on their
// goroutines, the page in the store doesn't change (P3-09 review).
func TestRealViewsAnswerOnlyThroughPost(t *testing.T) {
	api, pid := bitcoin(t)
	q := &posted{}
	st := state.NewStores(api, q.post)
	t.Cleanup(st.Close)
	ref := state.ChatRef{Project: pid, Chat: "chat-1"}
	const filters = `{"from_date":"2026-09-01"}`
	st.OpenPage(ref.Project, ref.Chat, "bitcoin", filters)
	p := st.OpenPages.Show(ref, "bitcoin", filters)
	// seen is what the page shows, for the test to see it doesn't change
	// but in a drain.
	seen := func() string {
		out := fmt.Sprintf("page %v reading %v err %q run err %q bound %d;", p.Page != nil, p.Reading, p.Err, p.RunErr, len(p.Bound))
		for _, place := range slices.Sorted(maps.Keys(p.Blocks)) {
			b := p.Blocks[place]
			out += fmt.Sprintf(" %s loading %v refreshing %v block %p;", place, b.Loading, b.Refreshing, b.Block)
		}
		return out
	}
	done := func() bool {
		if p.Page == nil || len(p.Blocks) != 3 {
			return false
		}
		for _, b := range p.Blocks {
			if b.Loading || b.Refreshing || b.Block == nil {
				return false
			}
		}
		return true
	}
	end := time.Now().Add(60 * time.Second)
	drains := 0
	for !done() {
		before := seen()
		var fns []func()
		for len(fns) == 0 {
			if time.Now().After(end) {
				t.Fatalf("the page didn't load: %s", seen())
			}
			time.Sleep(5 * time.Millisecond)
			if now := seen(); now != before {
				t.Fatalf("the page changed outside a drain:\n%s\n%s", before, now)
			}
			fns = q.take()
		}
		// Give what is under way the time to change the page, if it did
		// so on its own goroutine.
		time.Sleep(20 * time.Millisecond)
		if now := seen(); now != before {
			t.Fatalf("the page changed outside a drain:\n%s\n%s", before, now)
		}
		for _, fn := range fns {
			fn()
		}
		drains++
	}
	if drains < 2 || p.Bound == nil || p.Blocks["0.0"].Block.Stat == nil {
		t.Fatalf("after %d drains: %s", drains, seen())
	}
}
