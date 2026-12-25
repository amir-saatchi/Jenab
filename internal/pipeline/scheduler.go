package pipeline

import (
	gocmp "cmp" // the package has a cmp of its own (steps_data.go)
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/amir-saatchi/jenab/internal/cron"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/power"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/store"
	"github.com/amir-saatchi/jenab/internal/view"
)

// The scheduler's limits (SPEC 6.2).
const (
	// CatchUpWindow is how far back a missed time counts: older ones are
	// neither caught up nor recorded.
	CatchUpWindow = 24 * time.Hour
	// lateAfter: a scheduled time found due later than this was missed
	// (the computer slept, the app was closed, the clock moved on). The
	// minute check finds a time within a minute, and within 1.5 s of a
	// wake.
	lateAfter = 2 * time.Minute
	// gapAfter: two checks further apart than this mean the app wasn't
	// checking in between; the log says so.
	gapAfter = 2*time.Minute + 30*time.Second
	// checkMargin is how long after the minute the check runs, so a timer
	// that fires a hair early still sees the minute's times as due.
	checkMargin = 250 * time.Millisecond
	// maxSkipRows caps the skipped rows one catch_up: skip check writes for
	// a pipeline; the oldest row says how many earlier times it stands for.
	maxSkipRows = 24
	// maxSlots caps the missed times one check counts for a pipeline: a
	// job every minute has 1440 in the window.
	maxSlots = 1441
	// repeatAfter: a clock set back this far or more lets a * job run its
	// times again, as on the day DST ends (6.2). A smaller step, such as
	// a time sync's correction, never runs a time that ran already. The
	// check after the step sees it less the time since the last check, up
	// to a minute: an hour back shows as 59 minutes.
	repeatAfter = time.Hour
	// resyncEvery is how often the project list is compared with the
	// projects whose schedules are registered: one added (imported, or
	// copied into the projects folder) is read, one gone is dropped.
	resyncEvery = 5 * time.Minute
	// refreshWait bounds how long a check waits for changed pipelines to
	// be read: a project slow to open doesn't hold up the others' times.
	refreshWait = 2 * time.Second
)

// Scheduled is what the scheduler needs of the Runner.
type Scheduled interface {
	Start(ctx context.Context, req Request) (id.Run, error)
	RecordSkipped(ctx context.Context, req Request, at time.Time, why string) (id.Run, error)
}

// forgetter is a Scheduled that keeps something per pipeline (the
// Runner's runs that couldn't start), told when a schedule or a project
// goes.
type forgetter interface {
	ForgetPipeline(p id.Project, pipeline string)
}

// forget tells s.d.Runs that a pipeline's schedule (or, with "", a
// project's) is gone. s.mu isn't held.
func (s *Scheduler) forget(p id.Project, pipeline string) {
	if f, ok := s.d.Runs.(forgetter); ok {
		f.ForgetPipeline(p, pipeline)
	}
}

// ScheduleProjects is what the scheduler needs of project.Manager: the
// projects (List also points the registry at a project folder that was
// moved back into the projects folder), and a project that is open to
// read a pipeline that changed.
type ScheduleProjects interface {
	List(ctx context.Context) ([]store.ProjectEntry, error)
	OpenQuietly(ctx context.Context, p id.Project) (*project.Project, error)
}

// SchedulerDeps are the Scheduler's dependencies.
type SchedulerDeps struct {
	// Context is the app's; nil is context.Background. Stop ends the
	// scheduler too.
	Context  context.Context
	Runs     Scheduled
	Projects ScheduleProjects
	// Location is the user's time zone, for pipelines without one (6.1);
	// nil is time.Local.
	Location func() *time.Location
	Clock    Clock // nil is the real clock
	// Power watches the computer's sleep and wake (power.Watch); nil
	// watches nothing, and the minute check alone finds missed times.
	Power func(func(power.Event)) (stop func(), err error)
	// Paused is the app-wide pause at the start (scheduler.paused, Pause
	// all in the rail; P4-11); SetPaused changes it. Resumed is when the
	// user last resumed all, as the app kept it: missed times count from
	// no earlier, so a restart doesn't catch up the pause.
	Paused  bool
	Resumed time.Time
	// Scheduled hears of a save that gives a pipeline a schedule it
	// didn't have, or unpauses it, so the app can offer Start at login
	// (P4-11). It runs in a goroutine of its own; nil hears nothing.
	Scheduled func(p id.Project, pipeline string)
	Log       *slog.Logger
}

// Scheduler runs pipelines at their scheduled times, in their time zones
// (SPEC 6.2, 2.7). It compares the wall clock with each pipeline's next
// time once a minute and on every wake: job times are never long timers,
// which don't follow clock changes. Times missed in the last 24 hours
// (the app closed, the computer asleep) give one catch-up run, or skipped
// rows with catch_up: skip. Its methods are safe for concurrent use.
type Scheduler struct {
	d     SchedulerDeps
	clock Clock
	ctx   context.Context
	stop  context.CancelFunc
	done  chan struct{}  // closed when the loop has ended
	wg    sync.WaitGroup // starts, skipped rows and project list reads
	bg    sync.WaitGroup // reads of changed pipelines, which may outlast a check
	kick  chan struct{}

	refreshWait time.Duration // refreshWait; tests shorten it

	mu        sync.Mutex
	jobs      map[runKey]*job
	known     map[id.Project]bool            // projects whose schedules are registered
	unread    map[id.Project]bool            // projects that didn't read last time (warned once)
	pending   map[id.Project]map[string]bool // pipelines changed since the last check; empty: read the whole project
	reading   map[id.Project]bool            // projects whose changed pipelines are being read
	during    map[id.Project]bool            // projects that changed during their read
	resyncAt  time.Time                      // the last read of the project list
	resyncing bool
	since     time.Time // when Start registered the triggers
	last      time.Time // the last check
	asleep    time.Time // when the computer went to sleep; zero while awake
	gaps      []span    // sleeps and checkless gaps, newest last, of the last day
	timer     Stopper
	started   bool
	down      bool      // Start couldn't read the projects: nothing runs
	paused    bool      // Pause all (P4-11)
	resumed   time.Time // the last Resume all
	stopPower func()

	checks atomic.Int64 // checks done, for tests
	armed  atomic.Int64 // timers set, for tests: the loop sets one after each check
}

// job is one pipeline's schedule.
type job struct {
	key     runKey
	expr    string
	sched   *cron.Schedule
	loc     *time.Location
	ownZone bool   // the pipeline names loc; else it is the computer's
	catchUp string // once or skip
	paused  bool
	next    time.Time // the next scheduled time not yet handled
	fired   time.Time // the newest scheduled time handled: run, caught up or skipped
	failing string    // why its last start failed, "" if it didn't: the log warned once for it
	// failures is how many times in a row its scheduled runs failed
	// (store.FailureStreak), read at the start and kept by SetFailures.
	failures int
}

// span is a time the scheduler didn't check: asleep, or a gap.
type span struct {
	from, to time.Time
	asleep   bool // from power events; else a gap between two checks
}

// NewScheduler returns a Scheduler; Start registers the triggers.
func NewScheduler(d SchedulerDeps) *Scheduler {
	if d.Context == nil {
		d.Context = context.Background()
	}
	if d.Location == nil {
		d.Location = func() *time.Location { return time.Local }
	}
	if d.Log == nil {
		d.Log = slog.New(slog.DiscardHandler)
	}
	clock := d.Clock
	if clock == nil {
		clock = realClock{}
	}
	ctx, stop := context.WithCancel(d.Context)
	return &Scheduler{d: d, clock: clock, paused: d.Paused, resumed: d.Resumed, ctx: ctx, stop: stop, done: make(chan struct{}), kick: make(chan struct{}, 1),
		refreshWait: refreshWait, jobs: map[runKey]*job{}, known: map[id.Project]bool{}, unread: map[id.Project]bool{},
		pending: map[id.Project]map[string]bool{}, reading: map[id.Project]bool{}, during: map[id.Project]bool{}}
}

// now is the wall clock, without the monotonic reading, so a clock that
// is set back or on is seen as it is.
func (s *Scheduler) now() time.Time { return s.clock.Now().Round(0) }

// Start reads _jenab_pipelines of every project and registers their
// schedules, then closes the projects again: each is read through a
// read-only connection of its own, and none is opened in the app (2.7). It
// runs the catch-up for times missed while the app was closed, then checks
// every minute and on every wake until Stop.
func (s *Scheduler) Start() error {
	s.mu.Lock()
	if s.started {
		s.mu.Unlock()
		return errors.New("pipeline: the scheduler runs already")
	}
	s.started = true
	s.mu.Unlock()
	now := s.now()
	entries, err := s.d.Projects.List(s.ctx)
	if err != nil {
		s.mu.Lock()
		s.down = true
		s.mu.Unlock()
		close(s.done)
		return fmt.Errorf("pipeline: scheduler: %w", err)
	}
	jobs := map[runKey]*job{}
	known := map[id.Project]bool{}
	for _, e := range entries {
		if s.ctx.Err() != nil {
			break
		}
		js, ok := s.read(s.ctx, e, now)
		if !ok {
			continue
		}
		known[e.ID] = true
		for _, j := range js {
			jobs[j.key] = j
		}
	}
	if s.ctx.Err() != nil { // stopped while reading
		close(s.done)
		return s.ctx.Err()
	}
	s.mu.Lock()
	s.jobs, s.known, s.since, s.last, s.resyncAt = jobs, known, now, now, now
	s.mu.Unlock()
	s.d.Log.Info("pipeline: scheduler started", "projects", len(entries), "schedules", len(jobs))
	if s.d.Paused {
		s.d.Log.Info("pipeline: scheduler: every schedule is paused (scheduler.paused); no scheduled or catch-up run starts until Resume all")
	}
	if s.d.Power != nil {
		stop, err := s.d.Power(s.powerEvent)
		switch {
		case errors.Is(err, errors.ErrUnsupported):
			s.d.Log.Info("pipeline: scheduler: no sleep and wake events here; the minute check finds missed times", "err", err)
		case err != nil:
			s.d.Log.Warn("pipeline: scheduler: sleep and wake events not watched; the minute check finds missed times", "err", err)
		default:
			s.mu.Lock()
			if s.ctx.Err() != nil { // Stop came while registering: it saw no watch to stop
				s.mu.Unlock()
				stop()
				close(s.done)
				return s.ctx.Err()
			}
			s.stopPower = stop
			s.mu.Unlock()
		}
	}
	s.poke() // the first check: times missed while the app was closed
	go s.loop()
	return nil
}

// read registers one project's schedules from a read-only connection;
// ok is false when the project doesn't read, which the log says once
// until it reads again.
func (s *Scheduler) read(ctx context.Context, e store.ProjectEntry, now time.Time) (jobs []*job, ok bool) {
	if _, err := os.Stat(filepath.Join(e.Folder, "project.db")); err != nil {
		s.readFailed(e.ID, "pipeline: scheduler: the project's folder isn't there; its schedules aren't registered", "folder", e.Folder, "err", err)
		return nil, false
	}
	db, err := store.OpenProjectReadOnly(ctx, e.Folder)
	if err != nil {
		s.readFailed(e.ID, "pipeline: scheduler: project not read; its schedules aren't registered", "folder", e.Folder, "err", err)
		return nil, false
	}
	defer db.Close(ctx)
	jobs, err = s.readDB(ctx, e.ID, db, now)
	if err != nil {
		s.readFailed(e.ID, "pipeline: scheduler: pipelines not read; their schedules aren't registered", "err", err)
		return nil, false
	}
	s.readOK(e.ID)
	return jobs, true
}

// readDB reads a project's schedules. lastScheduled and the pipeline's own
// last change say where missed times start: a save, pause or resume while
// the app ran counts, so times from a paused spell aren't caught up.
func (s *Scheduler) readDB(ctx context.Context, pid id.Project, db *store.ProjectDB, now time.Time) ([]*job, error) {
	cfgs, err := db.Configs(ctx, store.KindPipeline)
	if err != nil {
		if strings.Contains(err.Error(), "no such table") { // a project from before pipelines: its saves come as changes
			return nil, nil
		}
		return nil, err
	}
	last, err := db.LastScheduled(ctx)
	if err != nil {
		s.d.Log.Warn("pipeline: scheduler: run log not read; missed times count from the pipelines' last change", "project", pid, "err", err)
	}
	streaks, err := db.FailureStreaks(ctx)
	if err != nil {
		s.d.Log.Warn("pipeline: scheduler: failure streaks not read; no pipeline shows flagged until its next run", "project", pid, "err", err)
	}
	s.mu.Lock()
	resumed := s.resumed
	s.mu.Unlock()
	var out []*job
	for _, c := range cfgs {
		j := s.newJob(pid, c, now)
		if j == nil {
			continue
		}
		j.failures = streaks[c.ID]
		base := later(later(later(last[c.ID], c.UpdatedAt), resumed), now.Add(-CatchUpWindow))
		// A clock set back since: by less than an hour (a correction),
		// count from there, so a time that ran doesn't run again after a
		// restart; by an hour or more, from now, as the check does.
		if base.Sub(now) >= repeatAfter {
			base = now
		}
		j.next = j.sched.Next(base, j.loc)
		out = append(out, j)
	}
	return out, nil
}

// readFailed logs a project that didn't read: a warning the first time,
// then at debug level until it reads again.
func (s *Scheduler) readFailed(pid id.Project, msg string, args ...any) {
	s.mu.Lock()
	first := !s.unread[pid]
	s.unread[pid] = true
	s.mu.Unlock()
	level := slog.LevelDebug
	if first {
		level = slog.LevelWarn
	}
	s.d.Log.Log(s.ctx, level, msg, append(args, "project", pid)...)
}

// readOK notes a project that read: its next failure warns again.
func (s *Scheduler) readOK(pid id.Project) {
	s.mu.Lock()
	delete(s.unread, pid)
	s.mu.Unlock()
}

// install registers the schedules of a project read whole, unless they
// were registered meanwhile; it reports whether it did.
func (s *Scheduler) install(pid id.Project, jobs []*job) bool {
	s.mu.Lock()
	if s.known[pid] {
		s.mu.Unlock()
		return false
	}
	s.known[pid] = true
	for _, j := range jobs {
		if s.jobs[j.key] == nil {
			s.jobs[j.key] = j
		}
	}
	s.mu.Unlock()
	s.d.Log.Info("pipeline: scheduler: a project's schedules registered", "project", pid, "schedules", len(jobs))
	return true
}

// dropProject takes out the schedules of a project that is gone (deleted,
// or its folder moved away), with one log line.
func (s *Scheduler) dropProject(pid id.Project, why string) {
	s.mu.Lock()
	n := 0
	for k := range s.jobs {
		if k.project == pid {
			delete(s.jobs, k)
			n++
		}
	}
	had := s.known[pid] || n > 0
	delete(s.known, pid)
	delete(s.pending, pid)
	s.unread[pid] = true // it reads again only if it comes back: no warning each time it doesn't
	s.mu.Unlock()
	s.forget(pid, "")
	if had {
		s.d.Log.Info("pipeline: scheduler: project gone; its schedules are removed", "project", pid, "schedules", n, "why", why)
	}
}

// gone reports whether err says the project isn't there: not in the
// registry, or its folder gone.
func gone(err error) bool { return errors.Is(err, store.ErrNotFound) || errors.Is(err, fs.ErrNotExist) }

// resync compares the project list with the projects whose schedules are
// registered: an added project is read, a gone one dropped.
func (s *Scheduler) resync() {
	defer func() {
		s.mu.Lock()
		s.resyncing = false
		s.mu.Unlock()
	}()
	entries, err := s.d.Projects.List(s.ctx)
	if err != nil {
		if s.ctx.Err() == nil {
			s.d.Log.Warn("pipeline: scheduler: project list not read", "err", err)
		}
		return
	}
	listed := map[id.Project]bool{}
	for _, e := range entries {
		listed[e.ID] = true
	}
	s.mu.Lock()
	var dropped []id.Project
	for pid := range s.known {
		if !listed[pid] {
			dropped = append(dropped, pid)
		}
	}
	var added []store.ProjectEntry
	for _, e := range entries {
		if !s.known[e.ID] {
			added = append(added, e)
		}
	}
	s.mu.Unlock()
	for _, pid := range dropped {
		s.dropProject(pid, "it is no longer in the project list")
	}
	for _, e := range added {
		if s.ctx.Err() != nil {
			return
		}
		if js, ok := s.read(s.ctx, e, s.now()); ok {
			s.install(e.ID, js)
		}
	}
}

// projectGone checks whether a project whose open failed as not there
// is gone: no longer in the project list, or its folder or project.db
// missing on disk. An error that only looks like it (a file inside, say)
// isn't taken for a gone project.
func (s *Scheduler) projectGone(pid id.Project) (bool, string) {
	entries, err := s.d.Projects.List(s.ctx)
	if err != nil {
		return false, ""
	}
	i := slices.IndexFunc(entries, func(e store.ProjectEntry) bool { return e.ID == pid })
	if i < 0 {
		return true, "it is no longer in the project list"
	}
	if _, err := os.Stat(filepath.Join(entries[i].Folder, "project.db")); errors.Is(err, fs.ErrNotExist) {
		return true, "its folder or its project.db isn't there"
	}
	return false, ""
}

func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// newJob reads a pipeline's schedule; nil when it has none or it doesn't
// read, which the log says.
func (s *Scheduler) newJob(p id.Project, c store.Config, now time.Time) *job {
	pl, err := view.ParsePipeline([]byte(c.YAML))
	if err != nil || pl == nil {
		s.d.Log.Warn("pipeline: scheduler: pipeline doesn't load; its schedule is not registered", "project", p, "pipeline", c.ID, "err", err)
		return nil
	}
	if pl.Trigger.Schedule == "" {
		return nil
	}
	loc := s.d.Location()
	z := pl.Trigger.Timezone
	if z != "" {
		if loc, err = time.LoadLocation(z); err != nil {
			s.d.Log.Warn("pipeline: scheduler: unknown time zone; its schedule is not registered", "project", p, "pipeline", c.ID, "timezone", z)
			return nil
		}
	}
	sc, err := cron.Parse(pl.Trigger.Schedule, now)
	if err != nil {
		s.d.Log.Warn("pipeline: scheduler: schedule refused; not registered", "project", p, "pipeline", c.ID, "schedule", pl.Trigger.Schedule, "err", err)
		return nil
	}
	return &job{key: runKey{p, c.ID}, expr: pl.Trigger.Schedule, sched: sc, loc: loc, ownZone: z != "",
		catchUp: gocmp.Or(pl.Trigger.CatchUp, "once"), paused: c.Paused}
}

// Changed takes a committed change to a project's configs, as the
// project's Publisher gets it (project.ConfigsChanged): saving, deleting,
// pausing or resuming a pipeline, and undoing any of those, update its
// trigger at once. It doesn't block: it runs on the project's writer.
func (s *Scheduler) Changed(c project.ConfigsChanged) {
	s.mu.Lock()
	n := 0
	for _, ch := range c.Changes {
		if ch.Kind != store.KindPipeline {
			continue
		}
		if s.pending[c.Project] == nil {
			s.pending[c.Project] = map[string]bool{}
		}
		s.pending[c.Project][ch.ID] = true
		if s.reading[c.Project] {
			s.during[c.Project] = true
		}
		n++
	}
	s.mu.Unlock()
	if n > 0 {
		s.poke()
	}
}

// Opened takes a project the app opened. One whose schedules aren't
// registered (added after the start, or unreadable then) is read now.
func (s *Scheduler) Opened(pid id.Project) {
	s.mu.Lock()
	queued := !s.known[pid] && s.pending[pid] == nil
	if queued {
		s.pending[pid] = map[string]bool{}
		if s.reading[pid] {
			s.during[pid] = true
		}
	}
	s.mu.Unlock()
	if queued {
		s.poke()
	}
}

// refresh reads the pipelines that changed again, from their open
// projects, one goroutine per project. It waits at most refreshWait: a
// read that takes longer finishes in the background, checks again when
// done, and its project's next changes wait for it.
func (s *Scheduler) refresh() {
	s.mu.Lock()
	type work struct {
		pid id.Project
		ids map[string]bool
	}
	var todo []work
	for pid, ids := range s.pending {
		if s.reading[pid] {
			continue
		}
		s.reading[pid] = true
		delete(s.pending, pid)
		todo = append(todo, work{pid, ids})
	}
	s.mu.Unlock()
	if len(todo) == 0 {
		return
	}
	var all sync.WaitGroup
	var late atomic.Bool
	for _, w := range todo {
		all.Add(1)
		s.bg.Go(func() {
			defer all.Done()
			s.refreshProject(w.pid, w.ids)
			s.readDone(w.pid, late.Load())
		})
	}
	done := make(chan struct{})
	go func() { all.Wait(); close(done) }()
	// A bound on waiting for a disk, not a scheduled time: the real clock.
	t := time.NewTimer(s.refreshWait)
	defer t.Stop()
	select {
	case <-done:
	case <-s.ctx.Done():
	case <-t.C:
		late.Store(true)
		s.d.Log.Info("pipeline: scheduler: changed pipelines still being read; the check goes on without them", "projects", len(todo))
	}
}

// readDone ends a project's read. A check comes at once when the read
// outlasted the check that started it, or when changes to the project
// came in during the read (they waited for it), so they apply now, not
// at the next minute. Changes the read put back because it failed wait
// for the next minute: a project that doesn't open isn't tried in a loop.
func (s *Scheduler) readDone(pid id.Project, late bool) {
	s.mu.Lock()
	delete(s.reading, pid)
	waiting := s.during[pid]
	delete(s.during, pid)
	s.mu.Unlock()
	if late || waiting {
		s.poke()
	}
}

// refreshProject reads one project's changed pipelines; the whole project
// when its schedules aren't registered yet. A project that doesn't open
// is tried again at the next check; one that is gone is dropped.
func (s *Scheduler) refreshProject(pid id.Project, ids map[string]bool) {
	p, err := s.d.Projects.OpenQuietly(s.ctx, pid)
	switch {
	case err == nil:
	case s.ctx.Err() != nil:
		return
	case gone(err):
		if g, why := s.projectGone(pid); g {
			s.dropProject(pid, why)
			return
		}
		fallthrough
	default:
		s.requeue(pid, ids)
		s.readFailed(pid, "pipeline: scheduler: changed pipelines not read; tried again at the next check", "err", err)
		return
	}
	defer p.Release()
	s.mu.Lock()
	known := s.known[pid]
	s.mu.Unlock()
	if !known {
		jobs, err := s.readDB(s.ctx, pid, p.DB, s.now())
		if err != nil {
			s.requeue(pid, ids)
			s.readFailed(pid, "pipeline: scheduler: pipelines not read; tried again at the next check", "err", err)
			return
		}
		s.readOK(pid)
		if s.install(pid, jobs) {
			return
		}
	}
	ok := true
	for pl := range ids {
		cfg, err := p.DB.Config(s.ctx, store.KindPipeline, pl)
		switch {
		case errors.Is(err, store.ErrNotFound):
			s.update(runKey{pid, store.NormConfigID(pl)}, nil)
		case err != nil:
			ok = false
			s.requeue(pid, map[string]bool{pl: true})
			s.readFailed(pid, "pipeline: scheduler: changed pipeline not read; tried again at the next check", "pipeline", pl, "err", err)
		default:
			s.update(runKey{pid, cfg.ID}, s.newJob(pid, cfg, s.now()))
		}
	}
	if ok {
		s.readOK(pid)
	}
}

// requeue puts changes that weren't read back, for the next check.
func (s *Scheduler) requeue(pid id.Project, ids map[string]bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pending[pid] == nil {
		s.pending[pid] = map[string]bool{}
	}
	for pl := range ids {
		s.pending[pid][pl] = true
	}
}

// nextTime is j's next time once it takes old's place; old is nil for a
// new schedule. One that keeps the schedule keeps the next time; a new
// one, or a resume, starts from now: nothing before it is caught up.
func nextTime(old, j *job, now time.Time) time.Time {
	switch {
	case old == nil:
		return j.sched.Next(now, j.loc)
	case old.expr == j.expr && old.loc.String() == j.loc.String() && !(old.paused && !j.paused):
		return old.next
	}
	return j.sched.Next(later(now, old.fired), j.loc) // a clock set back: not a time that ran again
}

// update puts a pipeline's new trigger in place; nil takes it out.
func (s *Scheduler) update(k runKey, j *job) {
	now := s.now()
	removed := false
	defer func() {
		if removed {
			s.forget(k.project, k.pipeline)
		}
	}()
	s.mu.Lock()
	defer s.mu.Unlock()
	if j != nil && !s.known[k.project] {
		// Dropped while its change was read: a project that comes back
		// is read whole again (resync, Opened).
		return
	}
	old := s.jobs[k]
	if j == nil {
		if old != nil {
			delete(s.jobs, k)
			removed = true
			s.d.Log.Info("pipeline: schedule removed", "project", k.project, "pipeline", k.pipeline)
		}
		return
	}
	if old != nil {
		j.fired, j.failures = old.fired, old.failures
	}
	j.next = nextTime(old, j, now)
	s.jobs[k] = j
	if old == nil || old.expr != j.expr || old.paused != j.paused || old.loc.String() != j.loc.String() {
		s.d.Log.Info("pipeline: schedule registered", "project", k.project, "pipeline", k.pipeline, "schedule", j.expr,
			"timezone", j.loc.String(), "paused", j.paused, "next", timeText(j.next))
	}
	if fn := s.d.Scheduled; fn != nil && !j.paused && (old == nil || old.paused) {
		s.wg.Go(func() { fn(k.project, k.pipeline) })
	}
}

// NextRun is a pipeline's next scheduled time, for the pipeline page's
// header (6.10); ok is false when it has no schedule, or it is paused.
func (s *Scheduler) NextRun(p id.Project, pipeline string) (time.Time, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j := s.jobs[runKey{p, store.NormConfigID(pipeline)}]
	if j == nil || j.paused || j.next.IsZero() {
		return time.Time{}, false
	}
	return j.next, true
}

// powerEvent takes a sleep or a wake. It runs on a thread of Windows' and
// doesn't block.
func (s *Scheduler) powerEvent(e power.Event) {
	now := s.now()
	s.mu.Lock()
	switch e {
	case power.Suspend:
		s.asleep = now
		s.mu.Unlock()
		s.d.Log.Info("pipeline: scheduler: the computer is going to sleep", "at", now.Format(time.RFC3339))
		return
	case power.Resume:
		from := s.asleep
		s.asleep = time.Time{}
		if !from.IsZero() {
			s.addGap(span{from: from, to: now, asleep: true})
		}
		s.mu.Unlock()
		if from.IsZero() {
			s.d.Log.Info("pipeline: scheduler: the computer woke up", "at", now.Format(time.RFC3339))
		} else {
			s.d.Log.Info("pipeline: scheduler: the computer woke up", "asleep_from", from.Format(time.RFC3339),
				"asleep_to", now.Format(time.RFC3339), "asleep_for", now.Sub(from).Round(time.Second).String())
		}
		s.poke()
		return
	}
	s.mu.Unlock()
}

// addGap keeps a span, and drops those older than a day. s.mu is held.
func (s *Scheduler) addGap(g span) {
	s.gaps = append(s.gaps, g)
	cut := g.to.Add(-CatchUpWindow)
	s.gaps = slices.DeleteFunc(s.gaps, func(x span) bool { return x.to.Before(cut) })
}

// poke asks the loop for a check now.
func (s *Scheduler) poke() {
	select {
	case s.kick <- struct{}{}:
	default:
	}
}

// loop checks on every kick: the minute's timer, a wake, a change.
func (s *Scheduler) loop() {
	defer close(s.done)
	for {
		s.arm()
		select {
		case <-s.ctx.Done():
			s.mu.Lock()
			if s.timer != nil {
				s.timer.Stop()
			}
			s.mu.Unlock()
			return
		case <-s.kick:
		}
		s.resyncDue(s.now())
		s.refresh()
		s.check(s.now())
	}
}

// resyncDue reads the project list again in the background every
// resyncEvery, one read at a time.
func (s *Scheduler) resyncDue(now time.Time) {
	s.mu.Lock()
	due := !s.resyncing && (now.Sub(s.resyncAt) >= resyncEvery || now.Before(s.resyncAt))
	if due {
		s.resyncing, s.resyncAt = true, now
	}
	s.mu.Unlock()
	if due {
		s.wg.Go(s.resync)
	}
}

// arm sets the one timer for the next minute's check.
func (s *Scheduler) arm() {
	now := s.now()
	d := now.Truncate(time.Minute).Add(time.Minute).Sub(now) + checkMargin
	s.mu.Lock()
	if s.timer != nil {
		s.timer.Stop()
	}
	s.timer = s.clock.AfterFunc(d, s.poke)
	s.mu.Unlock()
	s.armed.Add(1)
}

// due is what one check found for a pipeline.
type due struct {
	j      job         // a copy, as it was at the check
	late   []time.Time // missed times, oldest first
	onTime []time.Time
}

// check compares the wall clock with each pipeline's next time.
func (s *Scheduler) check(now time.Time) {
	s.mu.Lock()
	last := s.last
	back := now.Before(last.Add(-time.Second))
	if !back && now.Sub(last) > gapAfter && !s.coveredBySleep(last, now) {
		s.addGap(span{from: last, to: now})
		s.d.Log.Info("pipeline: scheduler: no check ran in between (asleep, or the clock moved on)",
			"from", last.Format(time.RFC3339), "to", now.Format(time.RFC3339))
	}
	if back {
		s.d.Log.Info("pipeline: scheduler: the clock went back", "from", last.Format(time.RFC3339), "to", now.Format(time.RFC3339))
	}
	s.last = now
	var found []due
	for _, j := range s.sortedJobs() {
		// A clock set back: a fixed-time job doesn't run its times again
		// (as for DST, 6.2). A * job follows the real clock when it went
		// back an hour or more, as on the day DST ends; a smaller step
		// doesn't run a time that ran already.
		if back && !j.sched.Fixed() {
			from := now
			if last.Sub(now)+time.Minute+checkMargin < repeatAfter {
				from = later(now, j.fired)
			}
			j.next = j.sched.Next(from, j.loc)
		}
		if j.paused || j.next.IsZero() || j.next.After(now) {
			continue
		}
		if s.paused {
			// Pause all: the time is handled without a run, and nothing
			// of the pause is caught up (P4-11).
			j.fired, j.next = j.next, j.sched.Next(now, j.loc)
			continue
		}
		var d due
		t := j.next
		if cut := now.Add(-CatchUpWindow); !t.After(cut) {
			t = j.sched.Next(cut, j.loc)
		}
		for n := 0; !t.IsZero() && !t.After(now) && n < maxSlots; n++ {
			if now.Sub(t) > lateAfter {
				d.late = append(d.late, t)
			} else {
				d.onTime = append(d.onTime, t)
			}
			t = j.sched.Next(t, j.loc)
		}
		j.next = j.sched.Next(now, j.loc)
		if n := len(d.onTime); n > 0 {
			j.fired = d.onTime[n-1]
		} else if n := len(d.late); n > 0 {
			j.fired = d.late[n-1]
		}
		d.j = *j
		if len(d.late)+len(d.onTime) > 0 {
			found = append(found, d)
		}
	}
	s.mu.Unlock()
	for _, d := range found {
		s.act(d)
	}
	s.checks.Add(1)
}

// sortedJobs lists the jobs in a fixed order. s.mu is held.
func (s *Scheduler) sortedJobs() []*job {
	js := make([]*job, 0, len(s.jobs))
	for _, j := range s.jobs {
		js = append(js, j)
	}
	slices.SortFunc(js, func(a, b *job) int {
		return gocmp.Or(gocmp.Compare(a.key.project, b.key.project), gocmp.Compare(a.key.pipeline, b.key.pipeline))
	})
	return js
}

// coveredBySleep reports whether a known sleep ends within the gap. s.mu
// is held.
func (s *Scheduler) coveredBySleep(from, to time.Time) bool {
	return slices.ContainsFunc(s.gaps, func(g span) bool { return g.asleep && !g.to.Before(from) && !g.to.After(to) })
}

// act starts what a check found: a scheduled run for a time on time; one
// catch-up run for missed times (catch_up: once); or, with catch_up: skip,
// a skipped row per missed time and a run for one on time.
func (s *Scheduler) act(d due) {
	j := &d.j
	req := Request{Project: j.key.project, Pipeline: j.key.pipeline, Source: id.SourceApp}
	switch {
	case len(d.late) == 0:
		req.Trigger = TriggerSchedule
		s.start(req, "pipeline: scheduled run", "time", timeText(d.onTime[len(d.onTime)-1].In(j.loc)))
	case j.catchUp == "skip":
		s.skip(d)
		if len(d.onTime) > 0 {
			req.Trigger = TriggerSchedule
			s.start(req, "pipeline: scheduled run", "time", timeText(d.onTime[len(d.onTime)-1].In(j.loc)))
		}
	default:
		req.Trigger = TriggerCatchUp
		first, lastT := d.late[0].In(j.loc), d.late[len(d.late)-1].In(j.loc)
		s.start(req, "pipeline: catch-up run for missed times", "missed", len(d.late), "first", timeText(first),
			"last", timeText(lastT), "why", s.missedWhy(first, lastT, j.loc))
	}
}

// start starts a run in the background, so a project that is slow to
// open doesn't hold up the others; the log says how it went.
func (s *Scheduler) start(req Request, msg string, args ...any) {
	s.wg.Go(func() {
		args = append(args, "project", req.Project, "pipeline", req.Pipeline, "trigger", req.Trigger)
		rid, err := s.d.Runs.Start(s.ctx, req)
		if err == nil {
			s.failed(req, nil)
			s.d.Log.Info(msg, append(args, "run", rid)...)
			return
		}
		s.failure(req, msg+": not started", err, args...)
	})
}

// failure logs a start or a skipped row that failed. A gone project's
// schedules, or a gone pipeline's, are taken out; other failures warn
// once, then log at debug level until a start works again. A start that
// failed on its inputs or a pipeline that doesn't load has a failed row
// in the run log (the Runner's), so the user sees why.
func (s *Scheduler) failure(req Request, msg string, err error, args ...any) {
	args = append(args, "err", err)
	switch {
	case errors.Is(err, ErrPaused), errors.Is(err, ErrClosed), s.ctx.Err() != nil:
		s.d.Log.Debug(msg, args...)
	case gone(err):
		if g, why := s.projectGone(req.Project); g {
			s.dropProject(req.Project, why)
		} else if errors.Is(err, store.ErrNotFound) {
			s.update(runKey{req.Project, store.NormConfigID(req.Pipeline)}, nil) // the pipeline is gone
		} else {
			s.d.Log.Log(s.ctx, s.failed(req, err), msg, args...)
		}
	default:
		s.d.Log.Log(s.ctx, s.failed(req, err), msg, args...)
	}
}

// failed notes how a pipeline's last start went, and returns the level to
// log a failure at: a warning the first time, and again when the failure
// changes.
func (s *Scheduler) failed(req Request, err error) slog.Level {
	s.mu.Lock()
	defer s.mu.Unlock()
	j := s.jobs[runKey{req.Project, req.Pipeline}]
	if err == nil {
		if j != nil {
			j.failing = ""
		}
		return slog.LevelInfo
	}
	if j != nil && j.failing == err.Error() {
		return slog.LevelDebug
	}
	if j != nil {
		j.failing = err.Error()
	}
	return slog.LevelWarn
}

// skip records missed times as skipped (catch_up: skip), at most
// maxSkipRows of the newest, each stamped with its time; the oldest row
// recorded says how many earlier ones it stands for.
func (s *Scheduler) skip(d due) {
	j := &d.j
	late := d.late
	earlier := 0
	if len(late) > maxSkipRows {
		earlier = len(late) - maxSkipRows
		late = late[earlier:]
	}
	whys := make([]string, len(late))
	for i, t := range late {
		t = t.In(j.loc)
		whys[i] = fmt.Sprintf("skipped: the scheduled time %s was missed (%s), and catch_up is skip", timeText(t), s.missedWhy(t, t, j.loc))
	}
	if earlier > 0 {
		whys[0] += fmt.Sprintf("; %d earlier missed times in the last 24 hours aren't listed", earlier)
	}
	req := Request{Project: j.key.project, Pipeline: j.key.pipeline, Trigger: TriggerSchedule, Source: id.SourceApp}
	s.wg.Go(func() {
		for i, why := range whys {
			if _, err := s.d.Runs.RecordSkipped(s.ctx, req, late[i], why); err != nil {
				s.failure(req, "pipeline: missed time not recorded", err, "project", req.Project, "pipeline", req.Pipeline)
				return
			}
		}
		s.d.Log.Info("pipeline: missed times recorded as skipped", "project", req.Project, "pipeline", req.Pipeline,
			"missed", len(whys)+earlier, "first", timeText(d.late[0].In(j.loc)))
	})
}

// missedWhy says why the times from first to last were missed: the sleeps
// and gaps the scheduler saw around them, or the app being closed.
func (s *Scheduler) missedWhy(first, last time.Time, loc *time.Location) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var parts []string
	for _, g := range s.gaps {
		if g.to.Before(first) || g.from.After(last) {
			continue
		}
		what := "the app wasn't checking"
		if g.asleep {
			what = "the computer was asleep"
		}
		parts = append(parts, fmt.Sprintf("%s %s–%s", what, clockText(g.from, loc), clockText(g.to, loc)))
	}
	if !first.After(s.since) {
		parts = append(parts, "the app was closed")
	}
	if len(parts) == 0 {
		return "the app wasn't checking"
	}
	return strings.Join(parts, "; ")
}

// clockText is a time for the log's sleep spans: date and minute in the
// pipeline's zone.
func clockText(t time.Time, loc *time.Location) string { return t.In(loc).Format("2006-01-02 15:04") }

// Stop stops the checks and the power watch and waits for the starts in
// progress; runs already started go on (the Runner's shutdown ends them).
// It is safe to call more than once.
func (s *Scheduler) Stop() {
	s.stop()
	s.mu.Lock()
	started := s.started
	stopPower := s.stopPower
	s.stopPower = nil
	s.mu.Unlock()
	if stopPower != nil {
		stopPower()
	}
	if started {
		<-s.done
	}
	s.wg.Wait()
	s.bg.Wait()
}

// SchedulerEvents passes a project's events on, and its pipeline changes
// to the scheduler once Set: project.Manager is made before the Runner
// and the Scheduler it feeds.
type SchedulerEvents struct {
	project.Publisher
	s atomic.Pointer[Scheduler]
}

// Set gives the scheduler its changes from now on.
func (e *SchedulerEvents) Set(s *Scheduler) { e.s.Store(s) }

// Activity passes a on; a project the app opened goes to the scheduler,
// which reads it if its schedules aren't registered yet.
func (e *SchedulerEvents) Activity(a project.Activity) {
	e.Publisher.Activity(a)
	if s := e.s.Load(); s != nil && a.Open {
		s.Opened(a.Project)
	}
}

// Configs passes c on, then to the scheduler.
func (e *SchedulerEvents) Configs(c project.ConfigsChanged) {
	e.Publisher.Configs(c)
	if s := e.s.Load(); s != nil {
		s.Changed(c)
	}
}
