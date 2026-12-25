package pipeline

import (
	"context"
	"fmt"
	"time"

	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/store"
)

// Failure notifications (SPEC 6.2, P4-11): a scheduled or catch-up run
// that ends failed or partial adds an entry to _jenab_notifications and is
// handed to Deps.Alerts, which shows a desktop notification and tells
// Mother (8.6). After store.FlagAfter failures in a row the pipeline is
// flagged; its schedule keeps running, and the next success clears it.
//
// A failure that repeats is told at most every alertEvery, as P4-10's
// failed-before-start rows are written: the first failure of a streak,
// the failure that flags the pipeline and a different failure are told
// at once; the same failure again within the hour is only counted, and
// the next one told says how many times it happened since. "The same"
// is failureKey: the run's state, the failing steps and the error with
// what varies between runs taken out (durations, times, IDs), so an
// error that names a duration, a time or a request ID still counts as
// one failure; "HTTP 401" and "HTTP 503" are two. What was told last
// is kept in memory; after a restart it is read back from the newest
// failure notification, so a restart within the hour doesn't tell it
// again.

// alertEvery is how often the same failure of a pipeline is told.
const alertEvery = time.Hour

// Alert is a scheduled or catch-up run that ended failed, partial or
// success, as Deps.Alerts hears of it.
type Alert struct {
	Project     id.Project
	ProjectName string
	Run         id.Run
	Pipeline    string
	Trigger     Trigger
	Chat        id.Chat         // the chat that started it, or ""
	State       store.RunStatus // failed, partial or success
	At          time.Time       // when it ended
	Error       string          // what went wrong, redacted; "" for a success
	Outside     bool            // Error can quote data from outside the project
	// Failures is how many times in a row the pipeline's scheduled runs
	// failed, this run included (store.FailureStreak); 0 after a success.
	Failures int
	// Before is the streak before this run. A success with Before at
	// store.FlagAfter or more cleared the flag.
	Before int
	// Repeats is how many times the same failure happened since Since,
	// the last time it was told, without being told each.
	Repeats int
	Since   time.Time
	// Notification is a failure's _jenab_notifications entry; its ID is
	// "" for a success, or when the entry couldn't be written.
	Notification store.Notification
	// Quiet is a failure that isn't told: the same one again within
	// alertEvery. Only its counts (Failures) are news; nothing is stored
	// or shown for it.
	Quiet bool
}

// Failed reports a run that ended failed or partial.
func (a Alert) Failed() bool { return a.State == store.RunFailed || a.State == store.RunPartial }

// Flagged reports a pipeline flagged after this run.
func (a Alert) Flagged() bool { return a.Failures >= store.FlagAfter }

// Cleared reports a success that ended a flagged streak.
func (a Alert) Cleared() bool { return a.State == store.RunSuccess && a.Before >= store.FlagAfter }

// Title is the notification's title, such as "daily_btc failed".
func (a Alert) Title() string {
	switch {
	case a.Cleared():
		return a.Pipeline + " ran again"
	case a.State == store.RunPartial:
		return a.Pipeline + " partly failed"
	case a.Failed():
		return a.Pipeline + " failed"
	}
	return a.Pipeline + " ran"
}

// Message is the notification's text: which run, what went wrong, how
// often since it was last told, and the flag once there is one.
func (a Alert) Message() string {
	how := "The scheduled run"
	switch a.Trigger {
	case TriggerCatchUp:
		how = "The catch-up run"
	case TriggerManual:
		how = "The run you started"
	case TriggerForm:
		how = "The run from a form"
	}
	at := a.At.Local().Format("15:04")
	if a.Cleared() {
		return fmt.Sprintf("%s at %s worked, after %d failures in a row; the flag is cleared.", how, at, a.Before)
	}
	end := "failed"
	switch a.State {
	case store.RunPartial:
		end = "ended with failed steps"
	case store.RunSuccess:
		end = "worked"
	}
	msg := fmt.Sprintf("%s at %s %s", how, at, end)
	if a.Error != "" {
		msg += ": " + a.Error
	}
	if last := msg[len(msg)-1]; last != '.' && last != '!' && last != '?' {
		msg += "."
	}
	if a.Repeats > 0 {
		msg += fmt.Sprintf(" The same failure happened %d more %s since %s.", a.Repeats, times(a.Repeats), a.Since.Local().Format("15:04"))
	}
	if a.Flagged() {
		msg += fmt.Sprintf(" It failed %d times in a row; its schedule keeps running.", a.Failures)
	}
	return msg
}

func times(n int) string {
	if n == 1 {
		return "time"
	}
	return "times"
}

// Alerts hears of the ends of scheduled and catch-up runs, once their
// rows and a failure's notification entry are written: every failure
// that is told, and every success. It must not block: the run's end
// waits for it.
type Alerts interface{ RunAlert(Alert) }

// alerted is the failure last told for a pipeline, and the same failures
// since that weren't.
type alerted struct {
	key     string    // failureKey of the failure
	at      time.Time // when it was told
	repeats int
}

// failureText is a run's failure without the count of repeats a
// failed-before-start row carries, so two rows of one failure compare
// equal.
func failureText(s string) string { return store.NotStartedError(s) }

// alert tells a scheduled run's end: a failure is written to
// _jenab_notifications and handed to Deps.Alerts, unless the same
// failure was told less than alertEvery ago; a success is handed on. A
// manual or form run is told only when it succeeds after scheduled
// failures, since a success from any trigger ends the streak; runs that
// were skipped or interrupted give none. It is best effort: what can't
// be read or written is logged.
func (r *Runner) alert(ctx context.Context, proj *project.Project, db *store.ProjectDB, st Status) {
	s := store.RunStatus(st.State)
	if s != store.RunSuccess && (!st.Trigger.scheduled() || (s != store.RunFailed && s != store.RunPartial)) {
		return
	}
	a := Alert{Project: proj.ID, ProjectName: proj.Name, Run: st.Run, Pipeline: st.Pipeline, Trigger: st.Trigger, Chat: st.Chat,
		State: s, At: st.FinishedAt, Error: st.Error, Outside: st.Outside && st.Error != ""}
	if a.At.IsZero() {
		a.At = r.clock.Now()
	}
	var err error
	if a.Before, err = db.FailureStreak(ctx, st.Pipeline, st.Run); err != nil {
		r.d.Log.Warn("pipeline: the failure streak can't be read", "project", proj.ID, "pipeline", st.Pipeline, "err", err)
	}
	k := runKey{proj.ID, st.Pipeline}
	if !a.Failed() {
		r.mu.Lock()
		delete(r.alerted, k)
		r.mu.Unlock()
		if st.Trigger.scheduled() || a.Before > 0 {
			r.tell(a)
		}
		return
	}
	if a.Failures, err = db.FailureStreak(ctx, st.Pipeline, ""); err != nil {
		a.Failures = a.Before + store.NotStartedFailures(st.Error)
	}
	key := failureKey(s, st.Error)
	flags := a.Before < store.FlagAfter && a.Failures >= store.FlagAfter
	r.mu.Lock()
	last, known := r.alerted[k]
	r.mu.Unlock()
	if !known && a.Before > 0 {
		// After a restart: what was told last is the newest failure
		// notification of the streak.
		last = r.lastTold(ctx, db, st.Pipeline, st.Run)
	}
	r.mu.Lock()
	if cur, ok := r.alerted[k]; ok {
		last = cur // told meanwhile
	}
	if last != nil && last.key == key && !flags && a.At.Sub(last.at) < alertEvery && !a.At.Before(last.at) {
		last.repeats += store.NotStartedFailures(st.Error)
		r.alerted[k] = last
		r.mu.Unlock()
		r.d.Log.Debug("pipeline: the same failure again; told within the hour", "project", proj.ID, "pipeline", st.Pipeline, "run", st.Run)
		a.Quiet = true
		if r.d.Alerts != nil {
			r.d.Alerts.RunAlert(a) // the counts only
		}
		return
	}
	if last != nil && last.key == key {
		a.Repeats, a.Since = last.repeats, last.at
	}
	r.alerted[k] = &alerted{key: key, at: a.At}
	r.mu.Unlock()
	// A failed-before-start row stands for the failures since its last
	// row (P4-10): they are this alert's repeats, said as the others are.
	if n, since, ok := store.NotStartedRepeats(st.Error); ok {
		a.Error = failureText(st.Error)
		a.Repeats += n
		if a.Since.IsZero() || !since.IsZero() && since.Before(a.Since) {
			a.Since = since
		}
	}
	n := store.Notification{At: a.At, Source: id.Source("run:" + string(st.Run)), Pipeline: st.Pipeline, Run: st.Run,
		Level: store.NotifyError, Title: cut(a.Title(), store.MaxNotifyTitle), Message: cut(a.Message(), store.MaxNotifyMessage),
		Dedupe: "failed:" + string(st.Run)}
	if a.Notification, err = db.AddNotification(ctx, n); err != nil {
		r.d.Log.Warn("pipeline: the failure notification can't be stored", "project", proj.ID, "pipeline", st.Pipeline, "run", st.Run, "err", err)
		a.Notification = n
		a.Notification.ID = ""
	} else if a.Notification.Repeated {
		return // told already
	}
	r.tell(a)
}

// lastTold reads back the failure told last for a pipeline whose streak
// goes on, after a restart: the newest run of the current streak, other
// than rid, with a failure notification, and the streak's failures since
// it (store.LastStreakTold). nil when there is none or it can't be read.
func (r *Runner) lastTold(ctx context.Context, db *store.ProjectDB, pipeline string, rid id.Run) *alerted {
	t, ok, err := db.LastStreakTold(ctx, pipeline, rid)
	if err != nil || !ok {
		return nil
	}
	return &alerted{key: failureKey(t.Status, t.Error), at: t.Notification.At, repeats: t.Repeats}
}

// tell hands a to Deps.Alerts.
func (r *Runner) tell(a Alert) {
	r.d.Log.Info("pipeline: scheduled run told", "project", a.Project, "pipeline", a.Pipeline, "run", a.Run,
		"status", a.State, "failures", a.Failures, "before", a.Before, "repeats", a.Repeats)
	if r.d.Alerts != nil {
		r.d.Alerts.RunAlert(a)
	}
}
