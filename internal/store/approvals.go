package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"strings"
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
	Text      string // the hash of the text it was answered for (chat.DataHosts)
	Answer    chat.Grant
	Note      string
	Source    id.Source // user, auto for the Auto level, or what CoverText is for: a message or a migration
	CreatedAt time.Time
}

// approvalTexts is project.db format step 14: the text an answer was given
// for, for a kind that has one.
func approvalTexts(tx *sql.Tx) error {
	_, err := tx.Exec(`ALTER TABLE _jenab_approvals ADD COLUMN text TEXT NOT NULL DEFAULT ''`)
	return err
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
			if err := insertApproval(tx, a); err != nil {
				return struct{}{}, err
			}
		}
		return struct{}{}, nil
	})
	return err
}

func insertApproval(tx *sql.Tx, a Approval) error {
	_, err := tx.Exec(`INSERT INTO _jenab_approvals (id, kind, target, text, answer, note, source, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		a.ID, a.Kind, a.Target, a.Text, a.Answer, a.Note, a.Source, formatTime(a.CreatedAt))
	return err
}

// TextHash is what an approval keeps of the text src. Line ends and blank
// lines at its end don't count.
func TextHash(src string) string {
	h := sha256.Sum256([]byte(strings.TrimRight(strings.ReplaceAll(src, "\r\n", "\n"), " \t\n")))
	return hex.EncodeToString(h[:])
}

// Standing is what the decisions on a target come to: Approved when the
// newest is GrantAlways, Denied when it is GrantDeny.
type Standing struct {
	Approved, Denied bool

	last  time.Time       // of the newest
	texts map[string]bool // the texts it is approved for
}

// Covers says that the approval counts for the text with this hash too, as
// one of the answers since the last that wasn't GrantAlways was for it.
func (s Standing) Covers(hash string) bool { return s.texts[hash] }

// standing reads the decisions on the target, from the newest to the last
// that counts.
func standing(ctx context.Context, tx *sql.Tx, kind, target string) (Standing, error) {
	s := Standing{texts: map[string]bool{}}
	rows, err := tx.QueryContext(ctx, `SELECT text, answer, created_at FROM _jenab_approvals WHERE kind = ? AND target = ?
		ORDER BY created_at DESC, rowid DESC`, kind, target)
	if err != nil {
		return s, err
	}
	defer rows.Close()
	for rows.Next() {
		var text, at string
		var g chat.Grant
		if err := rows.Scan(&text, &g, &at); err != nil {
			return s, err
		}
		if g != chat.GrantAlways {
			s.Denied = g == chat.GrantDeny && !s.Approved
			break
		}
		if !s.Approved {
			s.Approved = true
			if s.last, err = parseTime(at); err != nil {
				return s, err
			}
		}
		s.texts[text] = true
	}
	return s, rows.Err()
}

// Standing is what the decisions on the target come to.
func (p *ProjectDB) Standing(ctx context.Context, kind, target string) (Standing, error) {
	return readTx(ctx, p.DB, func(tx *sql.Tx) (Standing, error) { return standing(ctx, tx, kind, target) })
}

// Standing is ProjectDB.Standing in the migration's transaction.
func (t *DependentTx) Standing(kind, target string) (Standing, error) {
	return standing(t.ctx, t.tx, kind, target)
}

// CoverText extends the target's approval to the text with this hash, and
// reports false when there is none: a decision taken back meanwhile stays
// so.
func (p *ProjectDB) CoverText(ctx context.Context, src id.Source, kind, target, hash string) (bool, error) {
	return Do(ctx, p.DB, limit.Interactive, func(tx *sql.Tx) (bool, error) { return coverText(ctx, tx, src, kind, target, hash) })
}

// CoverText is ProjectDB.CoverText in the migration's transaction.
func (t *DependentTx) CoverText(kind, target, hash string) (bool, error) {
	return coverText(t.ctx, t.tx, t.src, kind, target, hash)
}

func coverText(ctx context.Context, tx *sql.Tx, src id.Source, kind, target, hash string) (bool, error) {
	s, err := standing(ctx, tx, kind, target)
	if err != nil || !s.Approved || s.Covers(hash) {
		return s.Approved, err
	}
	// At the approval's own time: a Deny answered before now that is
	// stored after this still counts as the newer one.
	return true, insertApproval(tx, Approval{ID: id.Approval(id.New()), Kind: kind, Target: target, Text: hash,
		Answer: chat.GrantAlways, Source: src, CreatedAt: s.last})
}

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
	s, err := t.Standing(kind, target)
	return s.Approved, err
}

// Approved reports whether the newest decision on the target is
// GrantAlways, so it isn't asked for again.
func (p *ProjectDB) Approved(ctx context.Context, kind, target string) (bool, error) {
	s, err := p.Standing(ctx, kind, target)
	return s.Approved, err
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
	return Query(ctx, p.DB, `SELECT id, kind, target, text, answer, note, source, created_at FROM _jenab_approvals
		ORDER BY created_at DESC, rowid DESC`, nil, func(r *sql.Rows) (Approval, error) {
		var a Approval
		var at string
		if err := r.Scan(&a.ID, &a.Kind, &a.Target, &a.Text, &a.Answer, &a.Note, &a.Source, &at); err != nil {
			return a, err
		}
		var err error
		a.CreatedAt, err = parseTime(at)
		return a, err
	})
}
