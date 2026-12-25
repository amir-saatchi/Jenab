package project

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/amir-saatchi/jenab/internal/config"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/store"
	"github.com/amir-saatchi/jenab/internal/view"
)

// IdleAfter is how long a project stays open with no leases (SPEC 2.7).
const IdleAfter = 10 * time.Minute

// closeTimeout bounds an idle close: draining the writer and checkpointing
// (Q30 step 3).
const closeTimeout = 3 * time.Second

var (
	ErrClosed = errors.New("project: the app is shutting down")
	ErrNoName = errors.New("project: a project needs a name")
)

// Meta keys in _jenab_meta (SPEC 2.2).
const (
	metaID      = "id"
	metaName    = "name"
	metaCreated = "created_at"
)

// Deps are the Manager's dependencies.
type Deps struct {
	Paths    config.Paths
	Registry *store.Registry
	Log      *slog.Logger
	Events   Publisher     // nil sends nothing
	Idle     time.Duration // 0 means IdleAfter
	// Level is the approval level for new projects
	// (approvals.default_level); nil means Standard.
	Level func() Level
	// ChangeKeep is how long change-log rows are kept (SPEC 2.5); 0 means
	// store.ChangeKeep.
	ChangeKeep time.Duration
	// RunKeep gives how long the run log keeps step previews and runs
	// (SPEC 6.6, scheduler.run_preview_days and run_keep_days); nil, or a
	// 0, means store.RunPreviewKeep and store.RunKeep.
	RunKeep func() (previews, runs time.Duration)
	// OldTables tells which tables of a project from before TASK-093 hold
	// data from outside, once after it opened (agent.OldTables). Nil leaves
	// it: until it has run, every table of such a project counts as one
	// that does (SPEC 8.8).
	OldTables func(ctx context.Context, p *Project) error
	// Opened is told of each project that opened and isn't damaged, for
	// work that waited while it was closed, such as finish notices (SPEC
	// 8.3). It must not block or open the project itself: that waits for
	// the open that calls it. nil tells nothing.
	Opened func(p id.Project)
}

// Manager keeps one Project per open project, with its leases (Q29).
type Manager struct {
	d Deps

	mu     sync.Mutex
	open   map[id.Project]*Project
	closed bool

	warnOnce sync.Once
	warning  *FolderWarning

	// skipped are folders in the projects folder that aren't readable
	// projects, with their modification time: scan opens one again only
	// when it changed, and logs it once per run of the app.
	skipMu  sync.Mutex
	skipped map[string]time.Time
}

// NewManager returns a Manager. It does no I/O.
func NewManager(d Deps) *Manager {
	if d.Log == nil {
		d.Log = slog.New(slog.DiscardHandler)
	}
	if d.Events == nil {
		d.Events = noPublisher{}
	}
	if d.Idle <= 0 {
		d.Idle = IdleAfter
	}
	if d.Level == nil {
		d.Level = func() Level { return Standard }
	}
	return &Manager{d: d, open: map[id.Project]*Project{}, skipped: map[string]time.Time{}}
}

// FolderWarning reports whether the data folder is on a network drive or in
// a synced folder (SPEC 2.1). It is checked once.
func (m *Manager) FolderWarning() *FolderWarning {
	m.warnOnce.Do(func() { m.warning = CheckFolder(m.d.Paths.DataFolder) })
	return m.warning
}

// Create makes a project folder with the 2.1 layout, project.db and
// chats.db with the Mother chat, and adds it to the registry. It does not
// open the project.
func (m *Manager) Create(ctx context.Context, name string) (id.Project, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", ErrNoName
	}
	pid := id.Project(id.New())
	dir := filepath.Join(m.d.Paths.Projects, string(pid))
	if err := m.create(ctx, pid, name, dir); err != nil {
		os.RemoveAll(dir) // only what this call made: the ID is new
		return "", fmt.Errorf("project: create %q: %w", name, err)
	}
	return pid, nil
}

func (m *Manager) create(ctx context.Context, pid id.Project, name, dir string) error {
	for _, sub := range []string{"objects", "snapshots", "tmp"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			return err
		}
	}
	db, err := store.OpenProject(ctx, dir)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	err = db.SetMeta(ctx, map[string]string{metaID: string(pid), metaName: name, metaCreated: now.Format(time.RFC3339Nano), metaLevel: string(m.d.Level())})
	if err = errors.Join(err, db.Close(ctx)); err != nil {
		return err
	}
	if err := newChats(ctx, dir); err != nil {
		return err
	}
	return m.d.Registry.SaveProject(ctx, store.ProjectEntry{ID: pid, Name: name, Folder: dir, CreatedAt: now})
}

// List returns every project. Project folders the registry doesn't know,
// for example after registry.db was lost, are added first from their
// _jenab_meta (SPEC 2.1).
func (m *Manager) List(ctx context.Context) ([]store.ProjectEntry, error) {
	if err := m.scan(ctx); err != nil {
		m.d.Log.Warn("project: scan of the projects folder failed", "err", err)
	}
	return m.d.Registry.Projects(ctx)
}

func (m *Manager) scan(ctx context.Context) error {
	ents, err := os.ReadDir(m.d.Paths.Projects)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	known, err := m.d.Registry.Projects(ctx)
	if err != nil {
		return err
	}
	have := map[id.Project]store.ProjectEntry{}
	for _, p := range known {
		have[p.ID] = p
	}
	for _, e := range ents {
		pid := id.Project(e.Name())
		if !e.IsDir() || !id.Valid(e.Name()) {
			continue
		}
		if p, ok := have[pid]; ok {
			m.relocate(ctx, p)
			continue
		}
		dir := filepath.Join(m.d.Paths.Projects, e.Name())
		var mod time.Time
		if info, err := e.Info(); err == nil {
			mod = info.ModTime()
		}
		m.skipMu.Lock()
		at, seen := m.skipped[dir]
		m.skipMu.Unlock()
		if seen && at.Equal(mod) {
			continue // skipped before, and unchanged since
		}
		meta, err := store.ReadProjectMeta(ctx, dir)
		if err != nil || meta[metaID] != string(pid) {
			m.skipMu.Lock()
			m.skipped[dir] = mod
			m.skipMu.Unlock()
			if !seen {
				m.d.Log.Warn("project: folder skipped, not a readable project", "folder", dir, "err", err)
			}
			continue
		}
		m.skipMu.Lock()
		delete(m.skipped, dir)
		m.skipMu.Unlock()
		created, err := time.Parse(time.RFC3339Nano, meta[metaCreated])
		if err != nil {
			created = time.Now()
		}
		if err := m.d.Registry.SaveProject(ctx, store.ProjectEntry{ID: pid, Name: meta[metaName], Folder: dir, CreatedAt: created}); err != nil {
			return err
		}
		m.d.Log.Info("project: added to the registry from its folder", "project", pid)
	}
	return nil
}

// relocate points the registry at the project's folder in the projects
// folder when the registered folder is gone, as a move that stopped before
// it updated the registry leaves it (SPEC 2.1). It returns the entry.
func (m *Manager) relocate(ctx context.Context, e store.ProjectEntry) store.ProjectEntry {
	dir := filepath.Join(m.d.Paths.Projects, string(e.ID))
	if _, err := os.Stat(filepath.Join(e.Folder, "project.db")); err == nil || samePath(e.Folder, dir) || !hasProject(ctx, dir, e.ID) {
		return e
	}
	e.Folder = dir
	if err := m.d.Registry.SaveProject(ctx, e); err != nil {
		m.d.Log.Warn("project: could not point the registry at the project's folder", "project", e.ID, "err", err)
		return e // still opens from there
	}
	m.d.Log.Info("project: registry pointed at the project's folder", "project", e.ID, "folder", dir)
	return e
}

// Open returns the open project and takes a lease on it; call Release when
// done. The first Open opens the databases and, if the last session did not
// end cleanly, recovers the project first (SPEC 2.7). It marks the project
// opened: the registry saves the open time, which orders the recent list,
// and the UI gets its Activity.
func (m *Manager) Open(ctx context.Context, pid id.Project) (*Project, error) {
	return m.openProject(ctx, pid, false)
}

// OpenQuietly is Open for readers from outside the app, such as other apps
// over MCP (SPEC 8.12): it doesn't mark the project opened, so the recent
// list keeps its order and the UI gets no Activity. A later Open marks it.
func (m *Manager) OpenQuietly(ctx context.Context, pid id.Project) (*Project, error) {
	return m.openProject(ctx, pid, true)
}

func (m *Manager) openProject(ctx context.Context, pid id.Project, quiet bool) (*Project, error) {
	for {
		m.mu.Lock()
		if m.closed {
			m.mu.Unlock()
			return nil, ErrClosed
		}
		p := m.open[pid]
		if p == nil {
			p = &Project{ID: pid, Registry: m.d.Registry, m: m, ready: make(chan struct{}), done: make(chan struct{}), leases: 1}
			m.open[pid] = p
			m.mu.Unlock()
			p.err = m.load(ctx, p)
			if p.err != nil {
				m.mu.Lock()
				delete(m.open, pid)
				m.mu.Unlock()
				close(p.done)
			}
			close(p.ready)
			if p.err != nil {
				return nil, p.err
			}
			if !quiet {
				m.markOpened(ctx, p)
			}
			return p, nil
		}
		if p.closing {
			m.mu.Unlock()
			select {
			case <-p.done:
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		p.leases++
		m.stopIdle(p)
		m.mu.Unlock()
		select {
		case <-p.ready:
		case <-ctx.Done():
			p.Release()
			return nil, ctx.Err()
		}
		if p.err != nil {
			return nil, p.err
		}
		if !quiet {
			m.markOpened(ctx, p)
		}
		return p, nil
	}
}

// markOpened saves the project's open time and sends its Activity, once
// for each time it is loaded.
func (m *Manager) markOpened(ctx context.Context, p *Project) {
	m.mu.Lock()
	first := !p.shown
	p.shown = true
	m.mu.Unlock()
	if !first {
		return
	}
	if err := m.d.Registry.TouchProject(ctx, p.ID, time.Now()); err != nil {
		m.d.Log.Warn("project: could not save the open time", "project", p.ID, "err", err)
	}
	m.d.Events.Activity(p.Activity())
}

// load opens the project's storage, recovering it first if the lock file
// is there.
func (m *Manager) load(ctx context.Context, p *Project) error {
	e, err := m.d.Registry.Project(ctx, p.ID)
	if err != nil {
		return err
	}
	e = m.relocate(ctx, e)
	p.Name, p.Dir = e.Name, e.Folder
	if _, err := os.Stat(filepath.Join(p.Dir, "project.db")); err != nil {
		return fmt.Errorf("project %s: %w", p.ID, err)
	}
	cleanExports(p.Dir, m.d.Log)
	if err := store.RemoveDryCopies(filepath.Join(p.Dir, "tmp")); err != nil {
		m.d.Log.Warn("project: what a dry run left in tmp/ could not be removed", "project", p.ID, "err", err)
	}
	crashed := false
	if _, err := os.Stat(lockPath(p.Dir)); err == nil {
		crashed = true
		m.d.Log.Warn("project: the last session did not end cleanly; recovering", "project", p.ID)
		if p.Damage, err = recoverProject(ctx, p.Dir); err != nil {
			return fmt.Errorf("project %s: recovery: %w", p.ID, err)
		}
	}
	if err := writeLock(p.Dir); err != nil {
		return fmt.Errorf("project %s: %w", p.ID, err)
	}
	if err := p.openFiles(ctx); err != nil {
		if !crashed {
			os.Remove(lockPath(p.Dir)) // the files were closed again, cleanly
		}
		return fmt.Errorf("project %s: %w", p.ID, err)
	}
	// Changes to views and pages go to the UI, so open pages read them
	// again and a deleted page closes (SPEC 5.9).
	p.DB.OnConfigs(func(cs []store.ConfigChange) {
		m.d.Events.Configs(ConfigsChanged{Project: p.ID, Changes: cs})
	})
	// So do changes to saved links, for the Links tab (P3-11).
	p.DB.OnLinks(func() { m.d.Events.Links(LinksChanged{Project: p.ID}) })
	// And changes to agent tables, by anyone, so open pages that read them
	// run again (SPEC 8.12).
	p.DB.OnTables(func(ts []string) { m.d.Events.Tables(TablesChanged{Project: p.ID, Tables: ts}) })
	if p.Damage == nil {
		// Recovery step 2: runs still marked running belong to a session
		// that ended, since no run can start here before the project has
		// opened (SPEC 2.7). It runs at every open, not only after a crash:
		// a run that outlived the shutdown's wait is marked here too.
		if n, err := p.DB.InterruptRuns(ctx); err != nil {
			m.d.Log.Warn("project: marking interrupted runs failed", "project", p.ID, "err", err)
		} else if n > 0 {
			m.d.Log.Info("project: runs of the last session marked interrupted", "project", p.ID, "runs", n)
		}
	}
	if crashed && p.Damage == nil {
		// Recovery step 4: bytes a put wrote before it crashed (SPEC 2.7).
		rep, err := p.DB.SweepObjects(ctx)
		if err != nil {
			m.d.Log.Warn("project: the objects sweep failed", "project", p.ID, "err", err)
		} else if rep.Files > 0 {
			m.d.Log.Info("project: removed bytes no object points to", "project", p.ID, "files", rep.Files, "bytes", rep.Bytes)
		}
	}
	p.ctx, p.cancel = context.WithCancel(context.Background())
	if p.Damage == nil {
		go m.cleanChanges(p)
		if m.d.OldTables != nil {
			go m.safely("old tables check", p.ID, func() {
				if err := m.d.OldTables(p.ctx, p); err != nil && p.ctx.Err() == nil {
					m.d.Log.Warn("project: checking the tables of an old project failed; it runs again at the next open", "project", p.ID, "err", err)
				}
			})
		}
		if m.d.Opened != nil {
			m.d.Opened(p.ID)
		}
	}
	switch {
	case p.Damage != nil:
		m.d.Log.Error("project: damaged, opened read-only", "project", p.ID, "file", p.Damage.File, "problem", p.Damage.Problem)
		m.d.Events.Notice(Notice{Project: p.ID, Kind: NoticeDamaged, Damage: p.Damage,
			Text: p.Damage.File + " is damaged, so the project is open read-only."})
	case crashed:
		m.d.Events.Notice(Notice{Project: p.ID, Kind: NoticeRecovered,
			Text: "The last session did not end cleanly. The project was checked and works."})
	}
	return nil
}

// openFiles opens project.db and chats.db, both read-only after damage. A
// project without a Mother chat, for example after a crash while it was
// created, gets one. A missing chats.db holds nothing to protect, so it is
// made new even when project.db is damaged.
func (p *Project) openFiles(ctx context.Context) error {
	var err error
	if p.Damage != nil {
		p.DB, err = store.OpenProjectReadOnly(ctx, p.Dir)
	} else {
		p.DB, err = store.OpenProject(ctx, p.Dir)
	}
	if err != nil {
		return err
	}
	p.DB.Warm()
	// A migration saves and checks the views and forms that use the
	// tables it changes (SPEC 7.5, P3-04).
	view.AddDependents(p.DB)
	if p.Damage != nil {
		if _, statErr := os.Stat(filepath.Join(p.Dir, "chats.db")); errors.Is(statErr, os.ErrNotExist) {
			err = newChats(ctx, p.Dir)
		}
		if err == nil {
			p.Chats, err = store.OpenChatsReadOnly(ctx, p.Dir)
		}
	} else {
		p.Chats, err = store.OpenChats(ctx, p.Dir)
	}
	if err == nil && p.Damage == nil {
		if _, err = p.Chats.EnsureMother(ctx); err != nil {
			p.Chats.Close(ctx)
		}
	}
	if err != nil {
		p.DB.Close(ctx)
		return err
	}
	return nil
}

// newChats creates dir/chats.db, or opens it, with its Mother chat.
func newChats(ctx context.Context, dir string) error {
	chats, err := store.OpenChats(ctx, dir)
	if err != nil {
		return err
	}
	_, err = chats.EnsureMother(ctx)
	return errors.Join(err, chats.Close(ctx))
}

// release gives back one lease; the last one starts the idle timer.
func (m *Manager) release(p *Project) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p.leases <= 0 {
		m.d.Log.Error("project: Release without a lease", "project", p.ID)
		return
	}
	p.leases--
	// A failed open never reaches 0 here: its opener keeps its lease.
	if p.leases > 0 || p.closing {
		return
	}
	p.gen++
	g := p.gen
	p.idle = time.AfterFunc(m.d.Idle, func() { m.closeIdle(p, g) })
}

// stopIdle stops the idle timer. A timer that already fired sees the new
// generation and does nothing. m.mu is held.
func (m *Manager) stopIdle(p *Project) {
	if p.idle != nil {
		p.idle.Stop()
		p.idle = nil
	}
	p.gen++
}

func (m *Manager) closeIdle(p *Project, gen int) {
	m.mu.Lock()
	if p.gen != gen || p.leases > 0 || p.closing {
		m.mu.Unlock()
		return
	}
	p.closing = true
	p.idle = nil
	m.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), closeTimeout)
	defer cancel()
	m.finish(ctx, p)
}

// finish closes p and removes it from the open set.
func (m *Manager) finish(ctx context.Context, p *Project) error {
	err := p.close(ctx)
	if err != nil {
		m.d.Log.Error("project: close", "project", p.ID, "err", err)
	} else {
		m.d.Log.Info("project: closed", "project", p.ID)
	}
	m.mu.Lock()
	if m.open[p.ID] == p {
		delete(m.open, p.ID)
	}
	m.mu.Unlock()
	close(p.done)
	m.d.Events.Activity(Activity{Project: p.ID, Work: []Status{}})
	return err
}

// Busy reports whether any project has work holding a lease, for the update
// restart, which waits until nothing runs (Q30).
func (m *Manager) Busy() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, p := range m.open {
		if p.leases > 0 {
			return true
		}
	}
	return false
}

// Activities is a snapshot of every open project's work, by name, for the
// runtime panel (SPEC 8.4). It opens nothing.
func (m *Manager) Activities() []Activity {
	m.mu.Lock()
	var ps []*Project
	for _, p := range m.open {
		select {
		case <-p.ready:
			if p.err == nil && !p.closing {
				ps = append(ps, p)
			}
		default: // still opening
		}
	}
	m.mu.Unlock()
	slices.SortFunc(ps, func(a, b *Project) int {
		return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(string(a.ID), string(b.ID)))
	})
	out := make([]Activity, 0, len(ps))
	for _, p := range ps {
		out = append(out, p.Activity())
	}
	return out
}

// CloseAll closes every project for shutdown, leases or not (Q30 steps 3–4),
// and refuses later opens. Projects still opening finish opening first.
func (m *Manager) CloseAll(ctx context.Context) error {
	m.mu.Lock()
	m.closed = true
	var mine, others []*Project
	for _, p := range m.open {
		m.stopIdle(p)
		if p.closing {
			others = append(others, p) // an idle close is already running
			continue
		}
		p.closing = true
		mine = append(mine, p)
	}
	m.mu.Unlock()

	errs := make([]error, len(mine))
	var wg sync.WaitGroup
	for i, p := range mine {
		wg.Go(func() {
			select {
			case <-p.ready:
			case <-ctx.Done():
				errs[i] = fmt.Errorf("project %s: still opening at shutdown: %w", p.ID, ctx.Err())
				return
			}
			if p.err == nil {
				errs[i] = m.finish(ctx, p)
			}
		})
	}
	wg.Wait()
	for _, p := range others {
		select {
		case <-p.done:
		case <-ctx.Done():
			errs = append(errs, fmt.Errorf("project %s: still closing at shutdown: %w", p.ID, ctx.Err()))
		}
	}
	return errors.Join(errs...)
}

// safely runs fn and logs a panic instead of passing it on (Q26).
func (m *Manager) safely(what string, pid id.Project, fn func()) {
	defer func() {
		if r := recover(); r != nil {
			m.d.Log.Error("project: panic", "in", what, "project", pid, "panic", r)
		}
	}()
	fn()
}

// The change-log cleanup runs once a day while a project is open (SPEC
// 2.5): an open project checks every cleanCheck whether cleanEvery has
// passed, the first time cleanFirst after it opened.
const (
	cleanEvery = 24 * time.Hour
	cleanCheck = time.Hour
	cleanFirst = time.Minute
)

// cleanChanges runs the cleanup until p closes.
func (m *Manager) cleanChanges(p *Project) {
	t := time.NewTimer(cleanFirst)
	defer t.Stop()
	for {
		select {
		case <-p.ctx.Done():
			return
		case <-t.C:
		}
		m.safely("change-log cleanup", p.ID, func() {
			last, err := p.DB.CleanedAt(p.ctx)
			if err != nil || time.Since(last) < cleanEvery {
				return
			}
			rep, err := p.DB.CleanChanges(p.ctx, m.d.ChangeKeep)
			switch {
			case err != nil && p.ctx.Err() == nil:
				m.d.Log.Warn("project: the change-log cleanup failed", "project", p.ID, "err", err)
			case rep.Rows > 0:
				m.d.Log.Info("project: dropped old change-log rows", "project", p.ID, "changes", rep.Changes, "rows", rep.Rows)
			}
			// The run log has its own retention (SPEC 6.6).
			var previews, runs time.Duration
			if m.d.RunKeep != nil {
				previews, runs = m.d.RunKeep()
			}
			if rr, err := p.DB.CleanRuns(p.ctx, time.Now(), previews, runs); err != nil && p.ctx.Err() == nil {
				m.d.Log.Warn("project: the run log cleanup failed", "project", p.ID, "err", err)
			} else if rr.Previews > 0 || rr.Runs > 0 {
				m.d.Log.Info("project: dropped old run log entries", "project", p.ID, "previews", rr.Previews, "runs", rr.Runs)
			}
			// Rewound turns keep to the same window (TASK-018).
			keep := m.d.ChangeKeep
			if keep <= 0 {
				keep = store.ChangeKeep
			}
			if n, err := p.Chats.PurgeRewinds(p.ctx, time.Now().Add(-keep)); err != nil && p.ctx.Err() == nil {
				m.d.Log.Warn("project: dropping old rewinds failed", "project", p.ID, "err", err)
			} else if n > 0 {
				m.d.Log.Info("project: dropped rewinds past the undo window", "project", p.ID, "rewinds", n)
			}
			// User memory's log keeps to the same window. Any open project
			// may run it; a second run that day drops nothing.
			if m.d.Registry != nil {
				if n, err := m.d.Registry.CleanUserMemory(p.ctx, m.d.ChangeKeep); err != nil && p.ctx.Err() == nil {
					m.d.Log.Warn("project: the user memory log cleanup failed", "err", err)
				} else if n > 0 {
					m.d.Log.Info("project: dropped old user memory log entries", "entries", n)
				}
			}
		})
		t.Reset(cleanCheck)
	}
}
