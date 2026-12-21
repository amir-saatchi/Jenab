package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/amir-saatchi/jenab/internal/id"
)

// A pipeline whose scheduled runs failed three times in a row is flagged
// (SPEC 6.2): in the Pipelines tab, the rail's schedules and the project
// card. Its schedule keeps running, and the next success clears the flag.
// The flag isn't stored: it is read from the run log (P4-10 decision 13).

// FlagAfter is how many failures in a row flag a pipeline.
const FlagAfter = 3

// NotStartedText starts the text of a scheduled run that couldn't start
// (its inputs don't resolve, or the pipeline doesn't load), and
// SameFailures is how such a row says how many unrecorded failures of the
// same kind it stands for besides itself (P4-10): the Runner writes them,
// NotStartedFailures reads them back.
const NotStartedText = "failed before the run started: "

// SameFailures is the tail of a failed-before-start row that stands for
// n more failures since since (RFC 3339): "; the same failure 1 more time
// since …", "; the same failure 59 more times since …".
func SameFailures(n int, since string) string {
	word := "times"
	if n == 1 {
		word = "time"
	}
	return fmt.Sprintf("; the same failure %d more %s since %s", n, word, since)
}

// sameFailures reads SameFailures back; rows written before P4-11 say
// "1 more times".
var sameFailures = regexp.MustCompile(`; the same failure ([0-9]+) more times? since (\S+)$`)

// NotStartedRow is the text of a failed-before-start row: text, and the
// count of the same failures since since when there are any. A text that
// already ends as if it had a count (the failure's own message can say
// anything) gets a count of 0, so it is read back as it is.
func NotStartedRow(text string, n int, since string) string {
	if n > 0 {
		return text + SameFailures(n, since)
	}
	if _, _, ok := NotStartedRepeats(text); ok {
		return text + SameFailures(0, since)
	}
	return text
}

// NotStartedRepeats is what a failed-before-start row's SameFailures
// says: how many more failures it stands for, and since when. ok is
// false for another text.
func NotStartedRepeats(text string) (n int, since time.Time, ok bool) {
	n, since, i := notStartedTail(text)
	return n, since, i >= 0
}

// NotStartedError is a run's failure text without the count a
// failed-before-start row adds; other texts are returned as they are.
func NotStartedError(text string) string {
	if _, _, i := notStartedTail(text); i >= 0 {
		return text[:i]
	}
	return text
}

// notStartedTail reads the count at the end of a failed-before-start
// row, and where it begins; -1 when it has none.
func notStartedTail(text string) (n int, since time.Time, at int) {
	if !strings.HasPrefix(text, NotStartedText) {
		return 0, time.Time{}, -1
	}
	m := sameFailures.FindStringSubmatchIndex(text)
	if m == nil {
		return 0, time.Time{}, -1
	}
	n, err := strconv.Atoi(text[m[2]:m[3]])
	if err != nil || n < 0 {
		return 0, time.Time{}, -1
	}
	since, _ = time.Parse(time.RFC3339, text[m[4]:m[5]])
	return n, since, m[0]
}

// NotStartedFailures is how many scheduled runs a failed-before-start row
// stands for: itself, and the same failures since the row before that
// weren't recorded each. Any other text counts as one.
func NotStartedFailures(text string) int {
	n, _, ok := NotStartedRepeats(text)
	if !ok {
		return 1
	}
	return n + 1
}

// streakRows is how many of a pipeline's newest ended runs the streak
// reads; a streak longer than that reads as at least what it counted.
const streakRows = 200

// FailureStreak is how many times in a row pipeline's scheduled runs
// failed, newest first (SPEC 6.2): a failed or partial run whose trigger
// is schedule or catch_up counts (a failed-before-start row for as many
// failures as it stands for), and a success of any trigger ends the
// streak, so a run the user starts by hand after a fix clears the flag.
// Every other run is passed over: skipped and interrupted ones, and
// manual or form runs that failed. except, when not empty, is a run left
// out, as the run that just ended to see the streak before it. A project
// without a run log has none.
func (p *ProjectDB) FailureStreak(ctx context.Context, pipeline string, except id.Run) (int, error) {
	return readTx(ctx, p.DB, func(tx *sql.Tx) (int, error) { return failureStreak(ctx, tx, pipeline, except) })
}

// FailureStreaks are the streaks of every pipeline that has one, by its
// ID, read in one transaction.
func (p *ProjectDB) FailureStreaks(ctx context.Context) (map[string]int, error) {
	return readTx(ctx, p.DB, func(tx *sql.Tx) (map[string]int, error) { return failureStreaks(ctx, tx) })
}

func failureStreaks(ctx context.Context, tx *sql.Tx) (map[string]int, error) {
	out := map[string]int{}
	rows, err := tx.QueryContext(ctx, `SELECT DISTINCT pipeline FROM _jenab_runs WHERE status IN ('failed', 'partial')
		AND trigger IN ('schedule', 'catch_up')`)
	if err != nil {
		if noRunLog(err) {
			return out, nil
		}
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, s)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	for _, pl := range ids {
		n, err := failureStreak(ctx, tx, pl, "")
		if err != nil {
			return nil, err
		}
		if n > 0 {
			out[pl] = n
		}
	}
	return out, nil
}

func failureStreak(ctx context.Context, tx *sql.Tx, pipeline string, except id.Run) (int, error) {
	rows, err := tx.QueryContext(ctx, `SELECT trigger, status, COALESCE(error, '') FROM _jenab_runs
		WHERE pipeline = ? AND id != ? AND status IN ('success', 'failed', 'partial')
		ORDER BY started_at DESC, id DESC LIMIT ?`, NormConfigID(pipeline), string(except), streakRows)
	if err != nil {
		if noRunLog(err) {
			return 0, nil
		}
		return 0, err
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var trigger, status, text string
		if err := rows.Scan(&trigger, &status, &text); err != nil {
			return 0, err
		}
		if RunStatus(status) == RunSuccess {
			break
		}
		if trigger == "schedule" || trigger == "catch_up" {
			n += NotStartedFailures(text)
		}
	}
	return n, rows.Err()
}

// noRunLog tells a project from before the run log (format step 10), or
// before the notifications (step 11): a table that isn't there.
func noRunLog(err error) bool { return err != nil && strings.Contains(err.Error(), "no such table") }

// toldQuery finds a run's failure notification by its dedupe key, on the
// partial unique index: its condition is a dedupe that isn't empty, and
// the query says so too, so SQLite can use it.
const toldQuery = `SELECT ` + notificationCols + ` FROM _jenab_notifications WHERE dedupe = ? AND dedupe <> ''`

// StreakTold is the failure of a pipeline's current streak that was told
// last: its notification, its run's status and error, and how many of
// the streak's failures came after it (Repeats). After a restart the
// Runner's alert throttle starts again from it (P4-11).
type StreakTold struct {
	Notification Notification
	Status       RunStatus
	Error        string
	Repeats      int
}

// LastStreakTold finds the newest run of pipeline's current streak (the
// scheduled failures since its newest success, except run except) that
// has a failure notification, looked up by its dedupe key "failed:<run>".
// It reads at most the streak's rows. ok is false when none of them was
// told.
func (p *ProjectDB) LastStreakTold(ctx context.Context, pipeline string, except id.Run) (StreakTold, bool, error) {
	type found struct {
		t  StreakTold
		ok bool
	}
	f, err := readTx(ctx, p.DB, func(tx *sql.Tx) (found, error) {
		type row struct{ id, trigger, status, text string }
		rows, err := tx.QueryContext(ctx, `SELECT id, trigger, status, COALESCE(error, '') FROM _jenab_runs
			WHERE pipeline = ? AND id != ? AND status IN ('success', 'failed', 'partial')
			ORDER BY started_at DESC, id DESC LIMIT ?`, NormConfigID(pipeline), string(except), streakRows)
		if err != nil {
			if noRunLog(err) {
				return found{}, nil
			}
			return found{}, err
		}
		var rs []row
		for rows.Next() {
			var x row
			if err := rows.Scan(&x.id, &x.trigger, &x.status, &x.text); err != nil {
				rows.Close()
				return found{}, err
			}
			rs = append(rs, x)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return found{}, err
		}
		repeats := 0
		for _, x := range rs {
			if RunStatus(x.status) == RunSuccess {
				break
			}
			if x.trigger != "schedule" && x.trigger != "catch_up" {
				continue
			}
			n, err := scanNotification(tx.QueryRowContext(ctx, toldQuery, "failed:"+x.id))
			switch {
			case err == nil:
				return found{StreakTold{Notification: n, Status: RunStatus(x.status), Error: x.text, Repeats: repeats}, true}, nil
			case noRunLog(err):
				return found{}, nil // a project from before the notifications (format step 11)
			case !errors.Is(err, sql.ErrNoRows):
				return found{}, err
			}
			repeats += NotStartedFailures(x.text)
		}
		return found{}, nil
	})
	return f.t, f.ok, err
}
