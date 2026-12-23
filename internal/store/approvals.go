package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/limit"
)

// Approval is one decision on an approval card, as _jenab_approvals keeps
// it (SPEC 8.8).
type Approval struct {
	ID        id.Approval
	Kind      string // host, migration, starlark, …
	Target    string // what is approved: a host, a script's hash
	Answer    chat.Grant
	Note      string
	Source    id.Source // user, or auto for the Auto level
	CreatedAt time.Time
}

// RecordApproval stores a decision. The time is set if empty.
func (p *ProjectDB) RecordApproval(ctx context.Context, a Approval) error {
	return p.RecordApprovals(ctx, []Approval{a})
}

// RecordApprovals stores the decisions of one card that covers several
// targets, all or none.
func (p *ProjectDB) RecordApprovals(ctx context.Context, as []Approval) error {
	_, err := Do(ctx, p.DB, limit.Interactive, func(tx *sql.Tx) (struct{}, error) {
		for _, a := range as {
			if a.CreatedAt.IsZero() {
				a.CreatedAt = now()
			}
			if _, err := tx.Exec(`INSERT INTO _jenab_approvals (id, kind, target, answer, note, source, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
				a.ID, a.Kind, a.Target, a.Answer, a.Note, a.Source, formatTime(a.CreatedAt)); err != nil {
				return struct{}{}, err
			}
		}
		return struct{}{}, nil
	})
	return err
}

// newestAnswer is the answer of the newest decision on a kind and target.
const newestAnswer = `SELECT answer FROM _jenab_approvals WHERE kind = ? AND target = ?
	ORDER BY created_at DESC, rowid DESC LIMIT 1`

// Unapproved are the targets of kind that aren't Approved, in order.
func (p *ProjectDB) Unapproved(ctx context.Context, kind string, targets []string) ([]string, error) {
	var out []string
	for _, t := range targets {
		ok, err := p.Approved(ctx, kind, t)
		if err != nil {
			return nil, err
		}
		if !ok {
			out = append(out, t)
		}
	}
	return out, nil
}

// Approved is ProjectDB.Approved in the migration's transaction.
func (t *DependentTx) Approved(kind, target string) (bool, error) {
	var g chat.Grant
	err := t.tx.QueryRowContext(t.ctx, newestAnswer, kind, target).Scan(&g)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil && g == chat.GrantAlways, err
}

// Approved reports whether the newest decision on the target is
// GrantAlways, so it isn't asked for again.
func (p *ProjectDB) Approved(ctx context.Context, kind, target string) (bool, error) {
	rows, err := Query(ctx, p.DB, newestAnswer, []any{kind, target}, func(r *sql.Rows) (chat.Grant, error) {
		var g chat.Grant
		return g, r.Scan(&g)
	})
	if err != nil || len(rows) == 0 {
		return false, err
	}
	return rows[0] == chat.GrantAlways, nil
}

// LatestApproval returns the newest decision on the target; false when
// there is none.
func (p *ProjectDB) LatestApproval(ctx context.Context, kind, target string) (Approval, bool, error) {
	rows, err := Query(ctx, p.DB, `SELECT id, answer, source, created_at FROM _jenab_approvals WHERE kind = ? AND target = ?
		ORDER BY created_at DESC, rowid DESC LIMIT 1`, []any{kind, target}, func(r *sql.Rows) (Approval, error) {
		a := Approval{Kind: kind, Target: target}
		var at string
		if err := r.Scan(&a.ID, &a.Answer, &a.Source, &at); err != nil {
			return a, err
		}
		var err error
		a.CreatedAt, err = parseTime(at)
		return a, err
	})
	if err != nil || len(rows) == 0 {
		return Approval{}, false, err
	}
	return rows[0], true, nil
}

// Approvals returns every decision, the newest first.
func (p *ProjectDB) Approvals(ctx context.Context) ([]Approval, error) {
	return Query(ctx, p.DB, `SELECT id, kind, target, answer, note, source, created_at FROM _jenab_approvals
		ORDER BY created_at DESC, rowid DESC`, nil, func(r *sql.Rows) (Approval, error) {
		var a Approval
		var at string
		if err := r.Scan(&a.ID, &a.Kind, &a.Target, &a.Answer, &a.Note, &a.Source, &at); err != nil {
			return a, err
		}
		var err error
		a.CreatedAt, err = parseTime(at)
		return a, err
	})
}
