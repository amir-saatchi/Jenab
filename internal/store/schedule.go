package store

import (
	"context"
	"database/sql"
	"strings"
	"time"
)

// LastScheduled returns, by pipeline, when its newest run from the
// schedule (trigger schedule or catch_up) was queued, recorded skipped
// ones included. The scheduler counts missed times from there (SPEC 6.2).
// A project from before the run log (format step 10) has none.
func (p *ProjectDB) LastScheduled(ctx context.Context) (map[string]time.Time, error) {
	type last struct {
		pipeline string
		at       time.Time
	}
	rows, err := Query(ctx, p.DB, `SELECT pipeline, MAX(queued_at) FROM _jenab_runs
		WHERE trigger IN ('schedule', 'catch_up') GROUP BY pipeline`, nil, func(r *sql.Rows) (last, error) {
		var l last
		var at string
		if err := r.Scan(&l.pipeline, &at); err != nil {
			return l, err
		}
		t, err := parseTime(at)
		l.at = t
		return l, err
	})
	if err != nil {
		if strings.Contains(err.Error(), "no such table") {
			return map[string]time.Time{}, nil
		}
		return nil, err
	}
	out := make(map[string]time.Time, len(rows))
	for _, l := range rows {
		out[l.pipeline] = l.at
	}
	return out, nil
}
