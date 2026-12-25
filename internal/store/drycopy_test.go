package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/limit"
)

func dryProject(t *testing.T) (*ProjectDB, string) {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	p, err := OpenProject(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Close(ctx) })
	if _, err := Do(ctx, p.DB, limit.Interactive, func(tx *sql.Tx) (struct{}, error) {
		_, err := tx.Exec(`CREATE TABLE t (k TEXT PRIMARY KEY); INSERT INTO t VALUES ('mine')`)
		return struct{}{}, err
	}); err != nil {
		t.Fatal(err)
	}
	return p, dir
}

func tmpNames(t *testing.T, dir string) []string {
	t.Helper()
	ents, err := os.ReadDir(filepath.Join(dir, "tmp"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	var out []string
	for _, e := range ents {
		out = append(out, e.Name())
	}
	return out
}

// A dry run's copy has the project's rows, keeps what is written to it
// and put in its bucket to itself, and is gone once discarded (6.8).
func TestDryCopy(t *testing.T) {
	ctx := context.Background()
	p, dir := dryProject(t)
	c, err := p.DryCopy(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(c.Dir) != filepath.Join(dir, "tmp") {
		t.Errorf("the copy is in %s", c.Dir)
	}
	if _, err := c.Insert(ctx, limit.Background, id.SourceUser, "t", []Row{{"k": "copy"}}, ConflictFail); err != nil {
		t.Fatal(err)
	}
	if _, err := c.PutObject(ctx, limit.Background, id.SourceUser, "a.txt", strings.NewReader("hello"), PutOptions{Source: "tool"}); err != nil {
		t.Fatal(err)
	}
	// An agent query runs in a worker of the copy's own.
	rows, err := c.AgentQuery(ctx, "SELECT k FROM t ORDER BY k", nil, 10)
	if err != nil || len(rows.Values) != 2 {
		t.Errorf("the copy's rows: %+v, %v", rows, err)
	}
	mine, err := Query(ctx, p.DB, "SELECT k FROM t", nil, scanString)
	if err != nil || len(mine) != 1 {
		t.Errorf("the project's rows: %v, %v", mine, err)
	}
	if _, err := p.HeadObject(ctx, "a.txt"); !errors.Is(err, ErrNotFound) {
		t.Errorf("the project's bucket has the copy's file: %v", err)
	}
	if ents, _ := os.ReadDir(filepath.Join(dir, "objects")); len(ents) != 0 {
		t.Errorf("the project's objects: %v", ents)
	}
	if err := c.Discard(ctx); err != nil {
		t.Fatal(err)
	}
	if left := tmpNames(t, dir); len(left) != 0 {
		t.Errorf("left in tmp: %v", left)
	}
}

// Without enough disk space, or when it is stopped, there is no copy and
// nothing stays behind.
func TestDryCopyFails(t *testing.T) {
	p, dir := dryProject(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := p.DryCopy(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("a stopped copy: %v", err)
	}
	defer func(f func(string) (uint64, string, bool)) { freeSpace = f }(freeSpace)
	freeSpace = func(string) (uint64, string, bool) { return 10, "vol", true }
	if _, err := p.DryCopy(context.Background()); !errors.Is(err, ErrNoCopySpace) {
		t.Errorf("a full drive: %v", err)
	}
	if left := tmpNames(t, dir); len(left) != 0 {
		t.Errorf("left in tmp: %v", left)
	}
}

// The free space must hold the copy with room for what the run writes, and
// the copies that go on count.
func TestDryCopyHeadroom(t *testing.T) {
	p, _ := dryProject(t)
	ctx := context.Background()
	defer func(f func(string) (uint64, string, bool)) { freeSpace = f }(freeSpace)
	free := fileSize(p.path) + fileSize(p.path+"-wal") + dryRoom/2
	freeSpace = func(string) (uint64, string, bool) { return uint64(free), "vol", true }
	if _, err := p.DryCopy(ctx); !errors.Is(err, ErrNoCopySpace) {
		t.Errorf("no room beside the copy: %v", err)
	}
	free += dryRoom
	c, err := p.DryCopy(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.DryCopy(ctx); !errors.Is(err, ErrNoCopySpace) {
		t.Errorf("a second copy while the first one may still grow: %v", err)
	}
	for range 2 { // a second Discard gives nothing back again
		if err := c.Discard(ctx); err != nil {
			t.Fatal(err)
		}
	}
	c, err = p.DryCopy(ctx)
	if err != nil {
		t.Fatalf("once the first is gone: %v", err)
	}
	defer c.Discard(ctx)
	if _, err := p.DryCopy(ctx); !errors.Is(err, ErrNoCopySpace) {
		t.Errorf("the room was given back twice: %v", err)
	}
}

// A copy that can't be removed gives its room back all the same: the run
// has ended, and what stays there counts in the drive's free space.
func TestDryCopyRoomOfAFolderThatStays(t *testing.T) {
	p, _ := dryProject(t)
	ctx := context.Background()
	c, err := p.DryCopy(ctx)
	if err != nil {
		t.Fatal(err)
	}
	dir := c.Dir
	c.Dir = "\x00" // no such name can be removed
	if err := c.Discard(ctx); err == nil {
		t.Fatal("the folder went")
	}
	drySpace.Lock()
	held := len(drySpace.by)
	drySpace.Unlock()
	if held != 0 {
		t.Error("the room is still taken")
	}
	c.Dir = dir
	if err := c.Discard(ctx); err != nil {
		t.Fatal(err)
	}
}

// Stopping stops a copy that is being written, not only one that hasn't
// begun. A copy that was done before the stop reached it is tried again
// with more rows, so a fast machine changes nothing.
func TestDryCopyStopsMidway(t *testing.T) {
	p, dir := dryProject(t)
	for try := range 5 {
		if _, err := Do(context.Background(), p.DB, limit.Interactive, func(tx *sql.Tx) (struct{}, error) {
			_, err := tx.Exec(`CREATE TABLE IF NOT EXISTS big (b BLOB);
				WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < ?) INSERT INTO big SELECT zeroblob(4000) FROM n`, 4000<<try)
			return struct{}{}, err
		}); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(dir, fmt.Sprintf("copy%d.db", try))
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- copyInto(ctx, p.path, target) }()
		var err error
		for writing := false; !writing; { // until the copy has begun, or is over
			select {
			case err = <-done:
				done <- err
				writing = true
			default:
				writing = fileSize(target) > 0
				runtime.Gosched()
			}
		}
		cancel()
		if err = <-done; err == nil {
			continue // it was faster
		}
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		// The driver gives the stop's error also when the copy was whole.
		db, err := sql.Open("sqlite", dsn(target, true))
		if err != nil {
			t.Fatal(err)
		}
		var n int
		err = db.QueryRow(`SELECT count(*) FROM big`).Scan(&n)
		db.Close()
		if err != nil || n == 0 {
			return // stopped with nothing to use
		}
	}
	t.Error("no copy stopped before it was whole")
}

// RemoveDryCopies removes what dry runs left, and nothing else.
func TestRemoveDryCopies(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{dryPrefix + id.New(), "dry-goods", "export-" + id.New()} {
		if err := os.MkdirAll(filepath.Join(dir, "tmp", n, "objects"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := RemoveDryCopies(filepath.Join(dir, "tmp")); err != nil {
		t.Fatal(err)
	}
	if left := tmpNames(t, dir); len(left) != 2 {
		t.Errorf("left in tmp: %v", left)
	}
	if err := RemoveDryCopies(filepath.Join(dir, "no")); err != nil {
		t.Error(err)
	}
}
