package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/limit"
)

// notificationTables is project.db format step 11: the notifications
// that runs and app.notify leave (SPEC 2.2, 6.2, 6.5). One row per
// notification, newest last by its ULID; read_at is set once the user
// has seen it. Like the run log, it is a log and not project state: its
// writes have no change-log entry and no undo.
var notificationTables = execAll(
	`CREATE TABLE _jenab_notifications (
		id       TEXT PRIMARY KEY,
		at       TEXT NOT NULL,
		source   TEXT NOT NULL,
		pipeline TEXT NOT NULL DEFAULT '',
		run_id   TEXT NOT NULL DEFAULT '',
		level    TEXT NOT NULL,
		title    TEXT NOT NULL,
		message  TEXT NOT NULL,
		read_at  TEXT,
		dedupe   TEXT NOT NULL DEFAULT ''
	) WITHOUT ROWID`,
	`CREATE INDEX _jenab_notifications_at ON _jenab_notifications (at)`,
	`CREATE UNIQUE INDEX _jenab_notifications_dedupe ON _jenab_notifications (dedupe) WHERE dedupe <> ''`,
	`CREATE INDEX _jenab_notifications_unread ON _jenab_notifications (read_at) WHERE read_at IS NULL`,
)

// Notification levels.
const (
	NotifyInfo    = "info"
	NotifyWarning = "warning"
	NotifyError   = "error" // a failed run (6.2)
)

// Notification is one entry of _jenab_notifications.
type Notification struct {
	ID       string
	At       time.Time
	Source   id.Source // run:<id> for a run's, app for the app's own
	Pipeline string
	Run      id.Run
	Level    string // NotifyInfo, NotifyWarning or NotifyError
	Title    string
	Message  string
	ReadAt   time.Time // zero while unread
	// Dedupe, when not empty, makes the entry one of a kind: AddNotification
	// with a Dedupe already stored stores nothing and returns the entry
	// there, so a step's retry doesn't notify twice.
	Dedupe string
	// Repeated is set by AddNotification when it found the Dedupe stored
	// already; it isn't stored.
	Repeated bool
}

// Limits of a notification's texts, in bytes; longer texts are refused.
const (
	MaxNotifyTitle   = 200
	MaxNotifyMessage = 4000
)

// AddNotification stores n as one short background request (7.3) and
// returns it with its ID and time. n.ID and n.At are set when empty. A
// notification needs a source, a known level and a title and message
// within their limits. One whose Dedupe is stored already isn't stored
// again: the entry there comes back, with Repeated.
func (p *ProjectDB) AddNotification(ctx context.Context, n Notification) (Notification, error) {
	if err := checkSource(n.Source); err != nil {
		return n, err
	}
	switch n.Level {
	case NotifyInfo, NotifyWarning, NotifyError:
	default:
		return n, fault("store: %q is not a notification level", n.Level)
	}
	switch {
	case n.Title == "" || n.Message == "":
		return n, fault("store: a notification needs a title and a message")
	case len(n.Title) > MaxNotifyTitle:
		return n, fault("store: a notification's title is at most %d bytes, not %d", MaxNotifyTitle, len(n.Title))
	case len(n.Message) > MaxNotifyMessage:
		return n, fault("store: a notification's message is at most %d bytes, not %d", MaxNotifyMessage, len(n.Message))
	}
	if n.ID == "" {
		n.ID = id.New()
	}
	if n.At.IsZero() {
		n.At = time.Now()
	}
	n.At = n.At.UTC().Truncate(time.Millisecond)
	out, err := Do(ctx, p.DB, limit.Background, func(tx *sql.Tx) (Notification, error) {
		res, err := tx.Exec(`INSERT INTO _jenab_notifications (id, at, source, pipeline, run_id, level, title, message, dedupe)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`, n.ID, formatTime(n.At), string(n.Source), n.Pipeline, string(n.Run), n.Level, n.Title, n.Message, n.Dedupe)
		if err != nil {
			return n, err
		}
		if k, err := res.RowsAffected(); err != nil || k == 1 {
			return n, err
		}
		if n.Dedupe == "" {
			return n, fault("store: a notification with the ID %s is stored already", n.ID)
		}
		there, err := scanNotification(tx.QueryRow(`SELECT `+notificationCols+` FROM _jenab_notifications WHERE dedupe = ?`, n.Dedupe))
		there.Repeated = true
		return there, err
	})
	if err != nil {
		return n, fmt.Errorf("store: add notification: %w", err)
	}
	return out, nil
}

const notificationCols = `id, at, source, pipeline, run_id, level, title, message, read_at, dedupe`

func scanNotification(r interface{ Scan(...any) error }) (Notification, error) {
	var n Notification
	var at, src, run string
	var read sql.NullString
	if err := r.Scan(&n.ID, &at, &src, &n.Pipeline, &run, &n.Level, &n.Title, &n.Message, &read, &n.Dedupe); err != nil {
		return n, err
	}
	n.Source, n.Run = id.Source(src), id.Run(run)
	var err error
	if n.At, err = parseTime(at); err != nil {
		return n, err
	}
	if read.Valid {
		n.ReadAt, err = parseTime(read.String)
	}
	return n, err
}

// Notifications returns the newest notifications, at most max (1 to
// 1000), newest first.
func (p *ProjectDB) Notifications(ctx context.Context, max int) ([]Notification, error) {
	if max <= 0 || max > 1000 {
		max = 1000
	}
	return Query(ctx, p.DB, `SELECT `+notificationCols+` FROM _jenab_notifications ORDER BY id DESC LIMIT ?`, []any{max},
		func(r *sql.Rows) (Notification, error) { return scanNotification(r) })
}
