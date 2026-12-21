package state

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/amir-saatchi/jenab/internal/app"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/pipeline"
)

// The rail's schedules and the bottom bar's runs (SPEC 5.12, P4-11).

// PipelinesAPI is what they read; *app.PipelineService has it.
type PipelinesAPI interface {
	Schedules(ctx context.Context) (app.Schedules, error)
	PauseAll(ctx context.Context, on bool) (app.Schedules, error)
}

// LoginAPI is Start at login, for Settings → General and the ask that
// comes with the first schedule; *app.SettingsService has it.
type LoginAPI interface {
	StartAtLogin(ctx context.Context) (app.LoginState, error)
	SetStartAtLogin(ctx context.Context, on bool) (app.LoginState, error)
	LoginAskShown(ctx context.Context) (app.LoginState, error)
}

// Schedules is the next scheduled runs across projects with Pause all,
// and the runs in progress. It reads every BarEvery while the window
// shows, as the bottom bar does, and at once after Pause all.
type Schedules struct {
	app.Schedules
	// Read is true once a read came back; Err is the last read's error.
	Read bool
	Err  string
	// Visible tells whether the window shows. Without it Start starts no
	// ticker: the lists are read on Refresh and Pause all only, as in
	// the native tests, which have no window.
	Visible func() bool
	// Now is the clock for the times shown; nil is time.Now.
	Now func() time.Time

	api   PipelinesAPI
	post  Post
	err   func(error)
	once  sync.Once
	stop  chan struct{}
	gen   int // reads started; an older one's answer is dropped
	shown int // the newest read applied
	// onShown is called on the UI thread with each tick while the window
	// shows (Stores.windowShown).
	onShown func()
}

// NewSchedules makes the store; Start starts its reads.
func NewSchedules(api PipelinesAPI, post Post, err func(error)) *Schedules {
	return &Schedules{api: api, post: post, err: err, stop: make(chan struct{})}
}

// Start reads at once, then every BarEvery while the window shows, until
// Stop; each of those ticks calls onShown too. Without a PipelinesAPI it
// only ticks for onShown; without Visible it starts nothing.
func (s *Schedules) Start() {
	if s.Visible == nil || s.api == nil && s.onShown == nil {
		return
	}
	s.once.Do(func() {
		visible, shown := s.Visible, s.onShown
		go func() {
			t := time.NewTicker(BarEvery)
			defer t.Stop()
			for {
				if visible() {
					s.post(func() {
						s.Refresh()
						if shown != nil {
							shown()
						}
					})
				}
				select {
				case <-t.C:
				case <-s.stop:
					return
				}
			}
		}()
	})
}

// Stop ends the reads.
func (s *Schedules) Stop() {
	select {
	case <-s.stop:
	default:
		close(s.stop)
	}
}

// Refresh reads the lists now. It runs on the UI thread.
func (s *Schedules) Refresh() {
	if s.api == nil {
		return
	}
	s.gen++
	g := s.gen
	go func() {
		sc, err := s.api.Schedules(background)
		s.post(func() { s.apply(g, sc, err) })
	}()
}

func (s *Schedules) apply(g int, sc app.Schedules, err error) {
	if g < s.shown {
		return
	}
	s.shown = g
	if err != nil {
		s.Err = errorText(err)
		return
	}
	s.Schedules, s.Read, s.Err = sc, true, ""
}

// PauseAll is Pause all (on) or Resume all; a failure shows as a toast.
func (s *Schedules) PauseAll(on bool) {
	if s.api == nil {
		return
	}
	s.gen++
	g := s.gen
	go func() {
		sc, err := s.api.PauseAll(background, on)
		s.post(func() {
			if err != nil {
				s.err(err)
				s.Refresh()
				return
			}
			s.apply(g, sc, nil)
		})
	}()
}

func (s *Schedules) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// RunningIn is the runs in progress in project p, the oldest first.
func (s *Schedules) RunningIn(p id.Project) []pipeline.Status {
	var out []pipeline.Status
	for _, r := range s.Running {
		if r.Project == p {
			out = append(out, r)
		}
	}
	return out
}

// NextIn is project p's next scheduled run, if it has one.
func (s *Schedules) NextIn(p id.Project) (pipeline.Upcoming, bool) {
	for _, u := range s.Next {
		if u.Project == p {
			return u, true
		}
	}
	return pipeline.Upcoming{}, false
}

// FlaggedCount is how many pipelines are flagged, listed or not.
func (s *Schedules) FlaggedCount() int { return len(s.Flagged) }

// FlaggedElsewhere is the flagged pipelines Next doesn't list: past its
// cap, or with their schedule paused.
func (s *Schedules) FlaggedElsewhere() []pipeline.Upcoming {
	var out []pipeline.Upcoming
	for _, f := range s.Flagged {
		if !slices.ContainsFunc(s.Next, func(u pipeline.Upcoming) bool { return u.Project == f.Project && u.Pipeline == f.Pipeline }) {
			out = append(out, f)
		}
	}
	return out
}

// RunText is a run in progress on the bottom bar: "daily_btc 2m 05s", or
// "daily_btc queued" while it waits for a slot.
func (s *Schedules) RunText(r pipeline.Status) string {
	if r.StartedAt.IsZero() {
		return r.Pipeline + " queued"
	}
	return r.Pipeline + " " + elapsed(s.now().Sub(r.StartedAt))
}

// elapsed is a run's time so far: "45s", "2m 05s", "1h 02m".
func elapsed(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	d = d.Truncate(time.Second)
	switch {
	case d < time.Minute:
		return d.String()
	case d < time.Hour:
		return fmt.Sprintf("%dm %02ds", d/time.Minute, d%time.Minute/time.Second)
	default:
		return fmt.Sprintf("%dh %02dm", d/time.Hour, d%time.Hour/time.Minute)
	}
}

// NextText is when a scheduled run comes, for the rail and the bar:
// "today 08:00", "tomorrow 08:00", or "Mon 28 Sep 08:00", in the user's
// zone.
func (s *Schedules) NextText(t time.Time) string {
	now := s.now()
	t = t.In(now.Location())
	y, m, d := now.Date()
	today := time.Date(y, m, d, 0, 0, 0, 0, now.Location())
	switch day := t.Sub(today); {
	case day >= 0 && day < 24*time.Hour:
		return "today " + t.Format("15:04")
	case day >= 24*time.Hour && day < 48*time.Hour:
		return "tomorrow " + t.Format("15:04")
	default:
		return t.Format("Mon 2 Jan 15:04")
	}
}

// StartAtLogin is Start at login for Settings → General: read when the
// page shows, set by its switch.
type StartAtLogin struct {
	// State is nil until read.
	State *app.LoginState

	api     LoginAPI
	post    Post
	err     func(error)
	reading bool
}

// NewStartAtLogin makes the store; a nil api shows nothing.
func NewStartAtLogin(api LoginAPI, post Post, err func(error)) *StartAtLogin {
	return &StartAtLogin{api: api, post: post, err: err}
}

// Ensure reads the state once. It runs on the UI thread.
func (l *StartAtLogin) Ensure() {
	if l.api == nil || l.State != nil || l.reading {
		return
	}
	l.reading = true
	go func() {
		st, err := l.api.StartAtLogin(background)
		l.post(func() {
			l.reading = false
			if err != nil {
				l.err(err)
				l.State = &app.LoginState{}
				return
			}
			l.State = &st
		})
	}()
}

// Set turns it on or off; the switch shows the new state at once, and
// the old one back with a toast if it fails.
func (l *StartAtLogin) Set(on bool) {
	if l.api == nil {
		return
	}
	old := l.State
	if old != nil {
		next := *old
		next.On = on
		l.State = &next
	}
	go func() {
		st, err := l.api.SetStartAtLogin(background, on)
		l.post(func() {
			if err != nil {
				l.State = old
				l.err(err)
				return
			}
			l.State = &st
		})
	}()
}

// shown records that the ask showed.
func (l *StartAtLogin) shown() {
	if l.api == nil {
		return
	}
	go func() {
		st, err := l.api.LoginAskShown(background)
		l.post(func() {
			if err != nil {
				l.err(err)
				return
			}
			l.State = &st
		})
	}()
}
