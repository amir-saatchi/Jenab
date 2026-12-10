package store

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/limit"
)

// OnTables names every agent table a committed write changed, including
// the tables foreign-key actions reached, which the write's SQL doesn't
// name; its undo names them too. Open pages rerun the blocks that read
// them (SPEC 8.12).
func TestOnTablesNamesCascades(t *testing.T) {
	p, _ := openTestProject(t)
	ctx := context.Background()
	var mu sync.Mutex
	var got [][]string
	p.OnTables(func(ts []string) {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, slices.Clone(ts))
	})
	next := func(want string) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for {
			mu.Lock()
			var ev []string
			if len(got) > 0 {
				ev, got = got[0], got[1:]
			}
			mu.Unlock()
			if ev != nil {
				lower := make([]string, len(ev))
				for i, x := range ev {
					lower[i] = strings.ToLower(x)
				}
				slices.Sort(lower)
				if s := strings.Join(lower, ","); s != want {
					t.Errorf("tables %s, want %s", s, want)
				}
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("no event, want %s", want)
			}
			time.Sleep(time.Millisecond)
		}
	}
	mustExec(t, p.DB, `CREATE TABLE parent (id INTEGER PRIMARY KEY)`)
	mustExec(t, p.DB, `CREATE TABLE child (id INTEGER PRIMARY KEY, pid INTEGER REFERENCES parent ON DELETE CASCADE)`)
	mustExec(t, p.DB, `CREATE TABLE other (id INTEGER PRIMARY KEY)`)
	mustExec(t, p.DB, `INSERT INTO parent VALUES (1), (2)`)
	mustExec(t, p.DB, `INSERT INTO child VALUES (10, 1), (11, 1), (12, 2)`)
	mustExec(t, p.DB, `INSERT INTO other VALUES (1)`)

	r, err := p.Delete(ctx, limit.Interactive, id.SourceUser, "parent", []Row{{"id": 1}})
	if err != nil || r.Deleted != 1 || r.Cascaded != 2 {
		t.Fatalf("delete: %+v, %v", r, err)
	}
	next("child,parent")
	if _, err := p.UndoChange(ctx, r.Change, UndoOptions{}); err != nil {
		t.Fatal(err)
	}
	next("child,parent")

	// A write that reaches no other table names its own only.
	r, err = p.Delete(ctx, limit.Interactive, id.SourceUser, "other", []Row{{"id": 1}})
	if err != nil || r.Deleted != 1 {
		t.Fatalf("delete other: %+v, %v", r, err)
	}
	next("other")
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 0 {
		t.Errorf("more events: %v", got)
	}
}
