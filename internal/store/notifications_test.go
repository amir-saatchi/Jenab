package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/limit"
)

// A format 10 project (before notifications) with a user table updates
// to step 11: the table is added, the user's rows are as they were.
func TestNotificationsFormatStep(t *testing.T) {
	ctx := context.Background()
	p, dir := openTestProject(t)
	mustExec(t, p.DB, `CREATE TABLE coins (id TEXT PRIMARY KEY, price REAL)`)
	mustExec(t, p.DB, `INSERT INTO coins VALUES ('btc', 1.5), ('eth', 2)`)
	mustExec(t, p.DB, `DROP TABLE _jenab_notifications`)
	mustExec(t, p.DB, `ALTER TABLE _jenab_approvals DROP COLUMN text`)
	mustExec(t, p.DB, `PRAGMA user_version = 10`)
	p.Close(ctx)
	p, err := OpenProject(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(ctx)
	if v := one[int](t, p.DB, `PRAGMA user_version`); v < 11 {
		t.Errorf("format %d", v)
	}
	if got := one[string](t, p.DB, `SELECT group_concat(id || price, ',') FROM (SELECT * FROM coins ORDER BY id)`); got != "btc1.5,eth2.0" {
		t.Errorf("the user's table: %s", got)
	}
	if _, err := p.AddNotification(ctx, Notification{Source: id.SourceOf("run", "R1"), Level: NotifyInfo, Title: "t", Message: "m"}); err != nil {
		t.Fatal(err)
	}
}

// A Dedupe stored already stores nothing and returns the entry there; the
// checks refuse bad entries.
func TestAddNotification(t *testing.T) {
	ctx := context.Background()
	p, _ := openTestProject(t)
	n := Notification{Source: id.SourceOf("run", "R1"), Run: "R1", Pipeline: "p", Level: NotifyWarning, Title: "t", Message: "m", Dedupe: "k1"}
	a, err := p.AddNotification(ctx, n)
	if err != nil || a.Repeated || a.ID == "" || a.At.IsZero() {
		t.Fatalf("%+v, %v", a, err)
	}
	b, err := p.AddNotification(ctx, n)
	if err != nil || !b.Repeated || b.ID != a.ID || b.Dedupe != "k1" || b.Level != NotifyWarning {
		t.Fatalf("again: %+v, %v", b, err)
	}
	n.Dedupe = ""
	if _, err := p.AddNotification(ctx, n); err != nil {
		t.Fatal(err)
	}
	if _, err := p.AddNotification(ctx, n); err != nil { // no Dedupe: stored again
		t.Fatal(err)
	}
	if ns, _ := p.Notifications(ctx, 10); len(ns) != 3 {
		t.Errorf("%d stored", len(ns))
	}
	for _, bad := range []Notification{
		{Source: id.SourceOf("run", "R1"), Level: "loud", Title: "t", Message: "m"},
		{Source: id.SourceOf("run", "R1"), Level: NotifyInfo, Message: "m"},
		{Level: NotifyInfo, Title: "t", Message: "m"},
		{Source: id.SourceOf("run", "R1"), Level: NotifyInfo, Title: string(make([]byte, MaxNotifyTitle+1)), Message: "m"},
	} {
		if _, err := p.AddNotification(ctx, bad); err == nil {
			t.Errorf("%+v was stored", bad)
		}
	}
	if _, err := p.AddNotification(ctx, Notification{ID: a.ID, Source: id.SourceOf("run", "R1"), Level: NotifyInfo, Title: "t", Message: "m"}); err == nil {
		t.Error("a taken ID was stored")
	}
}

// UpdateWhere stops between chunks when ctx ends: the chunks done stay,
// counted; the stamp is set on every row updated and wins over Set.
func TestUpdateWhereStopAndStamp(t *testing.T) {
	ctx := context.Background()
	p, _ := openTestProject(t)
	mustExec(t, p.DB, `CREATE TABLE items (id INTEGER PRIMARY KEY, n INTEGER, status TEXT, _run_id TEXT, _fetched_at TEXT)`)
	mustExec(t, p.DB, `WITH RECURSIVE x(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM x WHERE i < 1500) INSERT INTO items (id, n, status) SELECT i, i, 'new' FROM x`)
	cctx, cancel := context.WithCancel(ctx)
	holds := 0
	cctx = WithQueueHold(cctx, func() func() {
		if holds++; holds == 2 {
			cancel() // before the second chunk is queued
		}
		return func() {}
	})
	src := id.SourceOf("run", "RUPD")
	res, err := p.UpdateWhere(cctx, limit.Background, src, UpdateWhereReq{Table: "items", Set: Row{"status": "seen", "_run_id": "FOREIGN"},
		Where: "n > :min", Args: []any{sql.Named("min", 0)}, Stamp: Row{"_run_id": "RUPD", "_fetched_at": "2026-12-20T09:30:00Z"}})
	if !errors.Is(err, context.Canceled) || res.Updated != chunkSize {
		t.Fatalf("stopped: %+v, %v", res, err)
	}
	if one[int](t, p.DB, `SELECT count(*) FROM items WHERE status = 'seen' AND _run_id = 'RUPD' AND _fetched_at = '2026-12-20T09:30:00Z'`) != chunkSize {
		t.Error("the first chunk with its stamp")
	}
	if one[int](t, p.DB, `SELECT count(*) FROM _jenab_change_rows r JOIN _jenab_changes c ON c.id = r.change_id WHERE c.source = 'run:RUPD'`) != chunkSize {
		t.Error("its row entries")
	}
	// The stamp leaves out columns the table doesn't have, and the key.
	mustExec(t, p.DB, `CREATE TABLE plain (id INTEGER PRIMARY KEY, v TEXT)`)
	mustExec(t, p.DB, `INSERT INTO plain VALUES (1, 'a')`)
	if res, err := p.UpdateWhere(ctx, limit.Background, src, UpdateWhereReq{Table: "plain", Set: Row{"v": "b"}, Where: "1 = 1",
		Stamp: Row{"_run_id": "RUPD", "id": int64(9)}}); err != nil || res.Updated != 1 || one[string](t, p.DB, `SELECT id || v FROM plain`) != "1b" {
		t.Errorf("plain: %+v, %v", res, err)
	}
	// Set with only a stamp column, on a table without it, sets nothing.
	if _, err := p.UpdateWhere(ctx, limit.Background, src, UpdateWhereReq{Table: "plain", Set: Row{"_run_id": "x"}, Where: "1 = 1",
		Stamp: Row{"_run_id": "RUPD"}}); err == nil {
		t.Error("an update with nothing to set ran")
	}
}

// The stamp wins over a row's own values for its columns, on insert and
// on update; an update that changes only the stamp's columns is no change.
func TestInsertStampWins(t *testing.T) {
	ctx := context.Background()
	p, _ := openTestProject(t)
	mustExec(t, p.DB, `CREATE TABLE links (id INTEGER PRIMARY KEY, url TEXT UNIQUE, title TEXT, _run_id TEXT, _fetched_at TEXT)`)
	src := id.SourceOf("run", "RST")
	o := InsertOptions{Stamp: Row{"_run_id": "RST", "_FETCHED_AT": "T1"}}
	if _, err := p.InsertMatchedWith(ctx, limit.Background, src, "links", []Row{{"url": "u", "title": "a", "_run_id": "FOREIGN", "_fetched_at": "T0"}}, ConflictFail, o); err != nil {
		t.Fatal(err)
	}
	if got := one[string](t, p.DB, `SELECT _run_id || ' ' || _fetched_at FROM links`); got != "RST T1" {
		t.Errorf("insert: %s", got)
	}
	o.Stamp = Row{"_run_id": "RST2", "_fetched_at": "T2"}
	r, err := p.InsertMatchedWith(ctx, limit.Background, src, "links", []Row{{"url": "u", "title": "a", "_run_id": "FOREIGN"}}, ConflictUpsert, o)
	if err != nil || r.Updated != 0 || r.Skipped != 1 || one[string](t, p.DB, `SELECT _run_id FROM links`) != "RST" {
		t.Errorf("an update of the stamp only: %+v, %v", r, err)
	}
	r, err = p.InsertMatchedWith(ctx, limit.Background, src, "links", []Row{{"url": "u", "title": "b", "_run_id": "FOREIGN"}}, ConflictUpsert, o)
	if err != nil || r.Updated != 1 || one[string](t, p.DB, `SELECT title || _run_id || _fetched_at FROM links`) != "bRST2T2" {
		t.Errorf("an update: %+v, %v", r, err)
	}
	// A table without the stamp's columns: a row that gives one (a typo,
	// or a column that isn't there) is an unknown column, as any other.
	mustExec(t, p.DB, `CREATE TABLE plain (id INTEGER PRIMARY KEY, url TEXT)`)
	_, err = p.InsertMatchedWith(ctx, limit.Background, src, "plain", []Row{{"url": "u", "_run_id": "R"}}, ConflictFail, o)
	if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "_run_id") {
		t.Errorf("insert into a table without _run_id: %v", err)
	}
	_, err = p.UpdateWhere(ctx, limit.Background, src, UpdateWhereReq{Table: "plain", Set: Row{"_run_id": "R"}, Where: "1", Stamp: o.Stamp})
	if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "_run_id") {
		t.Errorf("update of a table without _run_id: %v", err)
	}
}
