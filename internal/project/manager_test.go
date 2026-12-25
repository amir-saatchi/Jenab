package project

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/config"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/limit"
	"github.com/amir-saatchi/jenab/internal/store"
)

// recorder is a Publisher that keeps what it gets.
type recorder struct {
	mu       sync.Mutex
	notices  []Notice
	activity []Activity
	configs  []ConfigsChanged
	links    []LinksChanged
	tables   []TablesChanged
}

func (r *recorder) Tables(c TablesChanged) {
	r.mu.Lock()
	r.tables = append(r.tables, c)
	r.mu.Unlock()
}

func (r *recorder) Configs(c ConfigsChanged) {
	r.mu.Lock()
	r.configs = append(r.configs, c)
	r.mu.Unlock()
}

func (r *recorder) Links(c LinksChanged) {
	r.mu.Lock()
	r.links = append(r.links, c)
	r.mu.Unlock()
}

func (r *recorder) Notice(n Notice) {
	r.mu.Lock()
	r.notices = append(r.notices, n)
	r.mu.Unlock()
}

func (r *recorder) Activity(a Activity) {
	r.mu.Lock()
	r.activity = append(r.activity, a)
	r.mu.Unlock()
}

func (r *recorder) noticeKinds() []NoticeKind {
	r.mu.Lock()
	defer r.mu.Unlock()
	var ks []NoticeKind
	for _, n := range r.notices {
		ks = append(ks, n.Kind)
	}
	return ks
}

func testPaths(root string) config.Paths {
	return config.Paths{Root: root, Registry: filepath.Join(root, "registry.db"), LastData: filepath.Join(root, "data-folder")}.WithDataFolder(filepath.Join(root, "data"))
}

// env is a manager on a fresh app folder.
type env struct {
	paths config.Paths
	reg   *store.Registry
	pub   *recorder
	m     *Manager
}

func newEnv(t *testing.T, root string) *env {
	t.Helper()
	e := &env{paths: testPaths(root), pub: &recorder{}}
	var err error
	if e.reg, err = store.OpenRegistry(context.Background(), e.paths.Registry); err != nil {
		t.Fatal(err)
	}
	e.m = NewManager(Deps{Paths: e.paths, Registry: e.reg, Events: e.pub})
	return e
}

// stop closes every project and the registry.
func (e *env) stop(t *testing.T) {
	t.Helper()
	if err := e.m.CloseAll(context.Background()); err != nil {
		t.Error(err)
	}
	if err := e.reg.Close(); err != nil {
		t.Error(err)
	}
}

func create(t *testing.T, m *Manager, name string) id.Project {
	t.Helper()
	pid, err := m.Create(context.Background(), name)
	if err != nil {
		t.Fatal(err)
	}
	return pid
}

func open(t *testing.T, m *Manager, pid id.Project) *Project {
	t.Helper()
	p, err := m.Open(context.Background(), pid)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func TestCreateMakesTheLayout(t *testing.T) {
	e := newEnv(t, t.TempDir())
	defer e.stop(t)
	pid := create(t, e.m, "  بیت‌کوین  ")
	dir := filepath.Join(e.paths.Projects, string(pid))
	for _, f := range []string{"project.db", "chats.db", "objects", "snapshots", "tmp"} {
		if !exists(filepath.Join(dir, f)) {
			t.Errorf("%s is missing", f)
		}
	}
	if exists(lockPath(dir)) {
		t.Error("Create left a lock file")
	}
	// The Mother chat is made by Create, before the first open.
	chats, err := store.OpenChatsReadOnly(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	cs, err := chats.Chats(context.Background())
	chats.Close(context.Background())
	if err != nil || len(cs) != 1 || cs[0].Kind != chat.KindMother {
		t.Errorf("chats after Create = %+v, %v", cs, err)
	}
	got, err := e.reg.Project(context.Background(), pid)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "بیت‌کوین" || got.Folder != dir {
		t.Errorf("registry entry = %+v", got)
	}
	p := open(t, e.m, pid)
	defer p.Release()
	meta, err := p.DB.Meta(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if meta[metaID] != string(pid) || meta[metaName] != "بیت‌کوین" || meta[metaCreated] == "" {
		t.Errorf("meta = %v", meta)
	}
	if p.Name != "بیت‌کوین" || p.Dir != dir {
		t.Errorf("project = %q in %s", p.Name, p.Dir)
	}
	if _, err := e.m.Create(context.Background(), " "); !errors.Is(err, ErrNoName) {
		t.Errorf("empty name: err = %v", err)
	}
}

// TestMotherChat: every project has its Mother chat (SPEC 8.6), from
// Create on, and it survives Clear and a restart.
func TestMotherChat(t *testing.T) {
	e := newEnv(t, t.TempDir())
	ctx := context.Background()
	pid := create(t, e.m, "BTC")
	p := open(t, e.m, pid)
	cs, err := p.Chats.Chats(ctx)
	if err != nil || len(cs) != 1 || cs[0].Kind != chat.KindMother || cs[0].CreatedBy != id.SourceApp {
		t.Fatalf("chats of a new project = %+v, %v", cs, err)
	}
	mother := cs[0]
	if _, _, err := p.Chats.AppendMessage(ctx, chat.Message{Chat: mother.ID, Turn: 1, Role: chat.RoleUser,
		Parts: []chat.Part{{Kind: chat.PartText, Text: &chat.Text{Text: "hi"}}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Chats.Clear(ctx, mother.ID); err != nil {
		t.Fatal(err)
	}
	if a := p.Activity(); a.Chats.Done < 2 {
		t.Errorf("Activity's chats writer = %+v, want its writes counted", a.Chats)
	}
	p.Release()
	e.stop(t)

	e = newEnv(t, filepath.Dir(e.paths.DataFolder))
	p = open(t, e.m, pid)
	cs, err = p.Chats.Chats(ctx)
	if err != nil || len(cs) != 1 || cs[0].ID != mother.ID {
		t.Fatalf("after Clear and a restart: %+v, %v", cs, err)
	}
	if ms, _, _ := p.Chats.Messages(ctx, mother.ID, 0, 0); len(ms) != 0 {
		t.Errorf("Clear kept %d messages", len(ms))
	}
	dir := p.Dir
	p.Release()
	e.stop(t)

	// A project whose chats.db is gone, e.g. one made before it existed,
	// gets a new Mother chat when it opens.
	if err := os.Remove(filepath.Join(dir, "chats.db")); err != nil {
		t.Fatal(err)
	}
	e = newEnv(t, filepath.Dir(e.paths.DataFolder))
	defer e.stop(t)
	p = open(t, e.m, pid)
	defer p.Release()
	cs, err = p.Chats.Chats(ctx)
	if err != nil || len(cs) != 1 || cs[0].Kind != chat.KindMother {
		t.Fatalf("chats after chats.db was removed = %+v, %v", cs, err)
	}
}

func TestLeasesAndLock(t *testing.T) {
	e := newEnv(t, t.TempDir())
	pid := create(t, e.m, "BTC")
	a := open(t, e.m, pid)
	b := open(t, e.m, pid)
	if a != b {
		t.Fatal("two opens gave two projects")
	}
	if !exists(lockPath(a.Dir)) {
		t.Error("no lock file while open")
	}
	if n := a.Activity().Leases; n != 2 {
		t.Errorf("leases = %d, want 2", n)
	}
	if !e.m.Busy() {
		t.Error("not busy with two leases")
	}
	a.Release()
	b.Release()
	if e.m.Busy() {
		t.Error("busy with no leases")
	}
	if kinds := e.pub.noticeKinds(); len(kinds) != 0 {
		t.Errorf("notices after a clean open: %v", kinds)
	}
	e.stop(t)
	if exists(lockPath(a.Dir)) {
		t.Error("the lock file is still there after CloseAll")
	}
	if a.Context().Err() == nil {
		t.Error("the project context was not cancelled")
	}
	if _, err := e.m.Open(context.Background(), pid); !errors.Is(err, ErrClosed) {
		t.Errorf("open after CloseAll: err = %v", err)
	}
}

func TestOpenUnknownProject(t *testing.T) {
	e := newEnv(t, t.TempDir())
	defer e.stop(t)
	if _, err := e.m.Open(context.Background(), id.Project(id.New())); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
}

func TestConcurrentOpensShareOneProject(t *testing.T) {
	e := newEnv(t, t.TempDir())
	defer e.stop(t)
	pid := create(t, e.m, "BTC")
	const n = 20
	got := make([]*Project, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() { got[i] = open(t, e.m, pid) })
	}
	wg.Wait()
	for _, p := range got {
		if p != got[0] {
			t.Fatal("concurrent opens gave different projects")
		}
	}
	if l := got[0].Activity().Leases; l != n {
		t.Errorf("leases = %d, want %d", l, n)
	}
	for _, p := range got {
		p.Release()
	}
	if e.m.Busy() {
		t.Error("busy after every release")
	}
}

func TestIdleClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t, t.TempDir())
		defer e.stop(t)
		pid := create(t, e.m, "BTC")
		p := open(t, e.m, pid)
		closed := false
		p.OnClose(func() { closed = true })
		p.Release()

		time.Sleep(IdleAfter - time.Minute)
		synctest.Wait()
		if closed || !exists(lockPath(p.Dir)) {
			t.Fatal("closed before the idle time")
		}
		// An open in the window stops the timer; the time starts again at
		// the next release, so the first timer's time passes without a close.
		q := open(t, e.m, pid)
		if q != p {
			t.Fatal("reopen in the window gave a new project")
		}
		q.Release()
		time.Sleep(IdleAfter - time.Second)
		synctest.Wait()
		if closed {
			t.Fatal("the first timer closed the project")
		}
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if !closed || exists(lockPath(p.Dir)) || p.Context().Err() == nil {
			t.Fatalf("not closed after the idle time: OnClose %v, lock %v", closed, exists(lockPath(p.Dir)))
		}
		e.pub.mu.Lock()
		last := e.pub.activity[len(e.pub.activity)-1]
		e.pub.mu.Unlock()
		if last.Open || last.Project != pid {
			t.Errorf("last activity = %+v, want closed", last)
		}
		// Opening again opens a new instance.
		r := open(t, e.m, pid)
		if r == p {
			t.Error("open after idle close gave the closed project")
		}
		r.Release()
	})
}

// The change-log cleanup runs a minute after the open, then once a day,
// and stops with the project (SPEC 2.5).
func TestChangeCleanup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t, t.TempDir())
		e.m = NewManager(Deps{Paths: e.paths, Registry: e.reg, Events: e.pub, ChangeKeep: 30 * time.Second})
		defer e.stop(t)
		ctx := context.Background()
		p := open(t, e.m, create(t, e.m, "BTC"))
		defer p.Release()
		if _, err := store.Do(ctx, p.DB.DB, limit.Interactive, func(tx *sql.Tx) (int, error) {
			_, err := tx.Exec(`CREATE TABLE t (id INTEGER PRIMARY KEY)`)
			return 0, err
		}); err != nil {
			t.Fatal(err)
		}
		r, err := p.DB.Insert(ctx, limit.Interactive, id.SourceUser, "t", []store.Row{{"id": 1}}, store.ConflictFail)
		if err != nil {
			t.Fatal(err)
		}
		rows := func() int {
			n, err := store.Query(ctx, p.DB.DB, "SELECT count(*) FROM _jenab_change_rows WHERE change_id = ?", []any{string(r.Change)},
				func(r *sql.Rows) (int, error) {
					var n int
					return n, r.Scan(&n)
				})
			if err != nil {
				t.Fatal(err)
			}
			return n[0]
		}
		cleanedAt := func() time.Time {
			at, err := p.DB.CleanedAt(ctx)
			if err != nil {
				t.Fatal(err)
			}
			return at
		}

		time.Sleep(cleanFirst - time.Second)
		synctest.Wait()
		if !cleanedAt().IsZero() || rows() != 1 {
			t.Fatal("cleaned before the first minute")
		}
		time.Sleep(2 * time.Second)
		synctest.Wait()
		first := cleanedAt()
		if first.IsZero() || rows() != 0 {
			t.Fatalf("not cleaned after the first minute: at %v, %d rows", first, rows())
		}
		// The hourly checks wait for the day to pass.
		time.Sleep(cleanCheck)
		synctest.Wait()
		if !cleanedAt().Equal(first) {
			t.Error("cleaned again within the day")
		}
		time.Sleep(cleanEvery)
		synctest.Wait()
		if !cleanedAt().After(first) {
			t.Error("not cleaned again after a day")
		}
		// e.stop closes the project; synctest.Test then waits for the
		// cleanup goroutine, which must end with it.
	})
}

// The check of an old project's tables runs beside the open project, at
// every open, and stops with it (TASK-093).
func TestOldTablesCheck(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t, t.TempDir())
		started, ended := 0, 0
		e.m = NewManager(Deps{Paths: e.paths, Registry: e.reg, Events: e.pub, OldTables: func(ctx context.Context, p *Project) error {
			started++
			<-ctx.Done()
			ended++
			return ctx.Err()
		}})
		defer e.stop(t)
		pid := create(t, e.m, "BTC")
		for i := 1; i <= 2; i++ {
			p := open(t, e.m, pid) // returns while the check runs
			synctest.Wait()
			if started != i || ended != i-1 {
				t.Errorf("open %d: %d checks started, %d ended", i, started, ended)
			}
			p.Release()
			time.Sleep(IdleAfter + time.Second) // closes the project
			synctest.Wait()
			if ended != i {
				t.Errorf("open %d: the check goes on after the project closed", i)
			}
		}
	})
}

// Each open of a project is told once, and the one told can open the
// project itself from another goroutine (P4-09).
func TestOpenedTold(t *testing.T) {
	e := newEnv(t, t.TempDir())
	told := make(chan error, 5)
	calls := 0 // Opened is called before Open returns
	e.m = NewManager(Deps{Paths: e.paths, Registry: e.reg, Events: e.pub, Opened: func(p id.Project) {
		calls++
		go func() {
			q, err := e.m.OpenQuietly(context.Background(), p)
			if err == nil {
				q.Release()
			}
			told <- err
		}()
	}})
	defer e.stop(t)
	pid := create(t, e.m, "BTC")
	p := open(t, e.m, pid)
	defer p.Release()
	open(t, e.m, pid).Release() // open already
	if err := <-told; err != nil {
		t.Error(err)
	}
	if calls != 1 {
		t.Errorf("told %d times", calls)
	}
}

func TestOnCloseNewestFirstAndPanics(t *testing.T) {
	e := newEnv(t, t.TempDir())
	p := open(t, e.m, create(t, e.m, "BTC"))
	var order []int
	p.OnClose(func() { order = append(order, 1) })
	remove := p.OnClose(func() { order = append(order, 2) })
	p.OnClose(func() { panic("boom") })
	p.OnClose(func() { order = append(order, 3) })
	remove()
	p.Release()
	e.stop(t)
	if !slices.Equal(order, []int{3, 1}) {
		t.Errorf("OnClose order = %v, want [3 1]", order)
	}
	if exists(lockPath(p.Dir)) {
		t.Error("a panic in OnClose kept the lock")
	}
}

type fixedReporter []Status

func (f fixedReporter) Status() []Status { return f }

func TestActivityCollectsReporters(t *testing.T) {
	e := newEnv(t, t.TempDir())
	defer e.stop(t)
	p := open(t, e.m, create(t, e.m, "BTC"))
	defer p.Release()
	p.Report(fixedReporter{{ID: "turn-1", Kind: "turn", State: "running"}})
	un := p.Report(fixedReporter{{ID: "run-1", Kind: "run", State: "running"}, {ID: "run-2", Kind: "run", State: "waiting"}})
	if a := p.Activity(); len(a.Work) != 3 || a.Work[0].ID != "turn-1" || !a.Open || a.Leases != 1 {
		t.Errorf("activity = %+v", a)
	}
	un()
	if a := p.Activity(); len(a.Work) != 1 {
		t.Errorf("after unregister: %d items", len(a.Work))
	}
}

func TestRegistryRebuiltFromFolders(t *testing.T) {
	root := t.TempDir()
	e := newEnv(t, root)
	ids := []id.Project{create(t, e.m, "BTC"), create(t, e.m, "ETH"), create(t, e.m, "Notes")}
	before, err := e.m.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	e.stop(t)
	// A folder without a project and a folder that isn't a project ID are
	// skipped.
	os.MkdirAll(filepath.Join(e.paths.Projects, id.New()), 0o755)
	os.MkdirAll(filepath.Join(e.paths.Projects, "not-a-project"), 0o755)
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if err := os.Remove(e.paths.Registry + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
	}

	e = newEnv(t, root)
	defer e.stop(t)
	after, err := e.m.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(ids) {
		t.Fatalf("listed %d projects after the rebuild, want %d", len(after), len(ids))
	}
	byID := map[id.Project]store.ProjectEntry{}
	for _, p := range before {
		byID[p.ID] = p
	}
	for _, p := range after {
		b, ok := byID[p.ID]
		if !ok || b.Name != p.Name || b.Folder != p.Folder || !b.CreatedAt.Equal(p.CreatedAt) {
			t.Errorf("rebuilt %+v, was %+v", p, b)
		}
	}
	// The rebuilt projects open.
	p := open(t, e.m, ids[1])
	if p.Name != "ETH" {
		t.Errorf("name = %q", p.Name)
	}
	p.Release()
}

func TestDamagedProjectOpensReadOnly(t *testing.T) {
	e := newEnv(t, t.TempDir())
	ctx := context.Background()
	pid := create(t, e.m, "BTC")
	p := open(t, e.m, pid)
	dir := p.Dir
	_, err := store.Do(ctx, p.DB.DB, limit.Interactive, func(tx *sql.Tx) (int, error) {
		if _, err := tx.Exec("CREATE TABLE prices (day TEXT PRIMARY KEY, close REAL, pad TEXT)"); err != nil {
			return 0, err
		}
		for i := range 2000 {
			if _, err := tx.Exec("INSERT INTO prices VALUES (?, ?, ?)", time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, i).Format(time.DateOnly), i, "padding padding padding"); err != nil {
				return 0, err
			}
		}
		return 0, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	p.Release()
	e.stop(t)

	// Garbage over the table's pages, and a lock file as after a crash.
	// chats.db is gone too: a new one is made, since it holds nothing.
	if err := os.Remove(filepath.Join(dir, "chats.db")); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(filepath.Join(dir, "project.db"), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	st, _ := f.Stat()
	junk := make([]byte, st.Size()/2)
	for i := range junk {
		junk[i] = byte(i * 7)
	}
	f.WriteAt(junk, st.Size()/4)
	f.Close()
	os.WriteFile(lockPath(dir), nil, 0o644)
	snap := filepath.Join(dir, "snapshots", "project-pre-update-20261001-120000.000-v1.db")
	os.WriteFile(snap, []byte("x"), 0o644)
	os.WriteFile(filepath.Join(dir, "snapshots", "chats-pre-update-20261002-120000.000-v1.db"), []byte("x"), 0o644)

	e = newEnv(t, filepath.Dir(e.paths.DataFolder))
	defer e.stop(t)
	p = open(t, e.m, pid)
	defer p.Release()
	if p.Damage == nil || !p.ReadOnly() || !p.DB.ReadOnly() || !p.Chats.ReadOnly() {
		t.Fatalf("damage = %+v, read-only %v and %v", p.Damage, p.DB.ReadOnly(), p.Chats.ReadOnly())
	}
	if cs, err := p.Chats.Chats(ctx); err != nil || len(cs) != 1 {
		t.Errorf("chats of a damaged project: %d, %v", len(cs), err)
	}
	if p.Damage.File != "project.db" || p.Damage.Snapshot != snap || p.Damage.Problem == "" {
		t.Errorf("damage = %+v", p.Damage)
	}
	if err := p.DB.SetMeta(ctx, map[string]string{"x": "y"}); !errors.Is(err, store.ErrReadOnly) {
		t.Errorf("write: err = %v, want ErrReadOnly", err)
	}
	if kinds := e.pub.noticeKinds(); !slices.Equal(kinds, []NoticeKind{NoticeDamaged}) {
		t.Errorf("notices = %v", kinds)
	}
}

// A write to the saved links, and its undo, reach the Publisher as
// project:links for the project, as the Links tab reads them again.
func TestLinkWritesArePublished(t *testing.T) {
	e := newEnv(t, t.TempDir())
	defer e.stop(t)
	pid := create(t, e.m, "Links")
	p := open(t, e.m, pid)
	defer p.Release()
	ctx := context.Background()
	s, err := p.DB.SaveLink(ctx, store.LinkSave{URL: "https://example.com/a", Title: "A", Source: id.SourceUser})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.DB.UndoChange(ctx, s.Change, store.UndoOptions{}); err != nil {
		t.Fatal(err)
	}
	links := func() []LinksChanged {
		e.pub.mu.Lock()
		defer e.pub.mu.Unlock()
		return slices.Clone(e.pub.links)
	}
	deadline := time.Now().Add(5 * time.Second)
	for len(links()) < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	got := links()
	if len(got) != 2 || got[0].Project != pid || got[1].Project != pid {
		t.Fatalf("project:links %+v", got)
	}
}

// OpenQuietly doesn't mark the project opened: its open time stays and no
// Activity goes out. A later Open of the loaded project marks it, once.
func TestOpenQuietly(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	e := newEnv(t, root)
	pid := create(t, e.m, "Quiet")
	e.stop(t)

	e = newEnv(t, root)
	defer e.stop(t)
	entry, _ := e.reg.Project(ctx, pid)
	before := entry.LastOpened
	p, err := e.m.OpenQuietly(ctx, pid)
	if err != nil {
		t.Fatal(err)
	}
	p.Release()
	entry, _ = e.reg.Project(ctx, pid)
	e.pub.mu.Lock()
	n := len(e.pub.activity)
	e.pub.mu.Unlock()
	if !entry.LastOpened.Equal(before) || n != 0 {
		t.Fatalf("after OpenQuietly: open time %v (was %v), %d activity events", entry.LastOpened, before, n)
	}
	for range 2 {
		p, err = e.m.Open(ctx, pid)
		if err != nil {
			t.Fatal(err)
		}
		p.Release()
	}
	entry, _ = e.reg.Project(ctx, pid)
	e.pub.mu.Lock()
	n = len(e.pub.activity)
	e.pub.mu.Unlock()
	if entry.LastOpened.IsZero() || entry.LastOpened.Equal(before) || n != 1 {
		t.Fatalf("after Open: open time %v (was %v), %d activity events, want 1", entry.LastOpened, before, n)
	}
}

// A folder in the projects folder that isn't a project is logged once and
// not opened again while it doesn't change; once it holds the project its
// name says, it is added.
func TestScanSkipsFolderOnce(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, t.TempDir())
	defer e.stop(t)
	var logs bytes.Buffer
	e.m.d.Log = slog.New(slog.NewTextHandler(&logs, nil))
	pid := id.New()
	dir := filepath.Join(e.paths.Projects, pid)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if _, err := e.m.List(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if n := strings.Count(logs.String(), "folder skipped"); n != 1 {
		t.Errorf("%d lines for the folder:\n%s", n, logs.String())
	}
	if at, ok := e.m.skipped[dir]; !ok || at.IsZero() {
		t.Errorf("the folder isn't remembered: %v %v", at, ok)
	}
	// It changes (here: its time), so it is read again; still not a
	// project, and still not logged again.
	if err := os.Chtimes(dir, time.Now(), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := e.m.List(ctx); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(logs.String(), "folder skipped"); n != 1 {
		t.Errorf("%d lines for the folder after a change", n)
	}
}
