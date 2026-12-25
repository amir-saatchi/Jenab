package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/limit"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/provider/fake"
	"github.com/amir-saatchi/jenab/internal/sqlworker"
	"github.com/amir-saatchi/jenab/internal/store"
)

// In a project from before TASK-093, the tables the agent wrote are marked
// when its chat had read outside data by then, as far as chats.db tells.
func TestOldTables(t *testing.T) {
	if !withWorkers(t) {
		return
	}
	root, n := t.TempDir(), newNeedy()
	h := rowsHarness(t, root, n)
	names := []string{"clean", "page", "before_page", "saved", "chain", "cleared", "rewound", "told"}
	h.open(func(p *project.Project) {
		var m store.Migration
		for _, n := range names {
			m.Steps = append(m.Steps, json.RawMessage(fmt.Sprintf(
				`{"op": "create_table", "table": %q, "columns": [{"name": "id", "type": "INTEGER"}, {"name": "text", "type": "TEXT"}], "primary_key": ["id"]}`, n)))
		}
		if _, err := p.DB.Migrate(context.Background(), id.SourceUser, m, store.MigrateOptions{}); err != nil {
			t.Fatal(err)
		}
	})
	write := func(table string) fake.Reply {
		return insertCall("w", table, map[string]any{"id": 1, "text": "x"})
	}
	page := fake.ToolCall("p", "outside", map[string]any{})
	chats := 0
	run := func(turns ...[]fake.Reply) id.Chat {
		chats++
		c := h.newChat(chat.Chat{Title: fmt.Sprint("Notes ", chats)})
		for _, rs := range turns {
			h.fp.Push(append(rs, fake.Text("done"))...)
			h.turn(c.ID, "go on")
		}
		return c.ID
	}
	turn := func(rs ...fake.Reply) []fake.Reply { return rs }
	run(turn(sqlCall("q", "SELECT close FROM prices"), write("clean")))
	run(turn(page), turn(write("page")))
	run(turn(write("before_page")), turn(page))
	run(turn(sqlCall("q", `SELECT title FROM "News"`)), turn(write("saved")))
	run(turn(sqlCall("q", "SELECT text FROM saved"), write("chain")))
	cleared := run(turn(write("cleared")))
	rewound := run(turn(), turn(write("rewound")))
	// The notice of a failed run, which doesn't say where its error is from.
	h.fp.Push(fake.Text("ok"))
	h.turn(h.mother().ID, "hi")
	h.o.RunEnded(h.pid, RunNotice{Pipeline: "p", Run: "r1", Trigger: "schedule", State: "failed", At: time.Now(), Error: "bad", Flag: 3})
	h.wait()
	h.fp.Push(write("told"), fake.Text("done"))
	h.turn(h.mother().ID, "go on")
	h.open(func(p *project.Project) {
		ctx := context.Background()
		if _, err := p.Chats.Clear(ctx, cleared); err != nil {
			t.Fatal(err)
		}
		if _, err := p.Chats.Rewind(ctx, rewound, 1, nil); err != nil {
			t.Fatal(err)
		}
		// The file as the app before TASK-093 left it.
		if _, err := store.Do(ctx, p.DB.DB, limit.Interactive, func(tx *sql.Tx) (struct{}, error) {
			for _, q := range []string{"DROP TABLE " + sqlworker.OutsideTable, "DROP TABLE " + sqlworker.OutsideCheck, "ALTER TABLE _jenab_approvals DROP COLUMN text", "PRAGMA user_version = 11"} {
				if _, err := tx.Exec(q); err != nil {
					return struct{}{}, err
				}
			}
			return struct{}{}, nil
		}); err != nil {
			t.Fatal(err)
		}
	})
	h.stop()

	h = newHarness(t, root, h.pid, testSettings(), rowsTools(n)...)
	defer h.stop()
	h.open(func(p *project.Project) {
		ctx := context.Background()
		if ts, pending, err := p.DB.OutsideTables(ctx); err != nil || !pending || strings.Join(ts, " ") != "news" {
			t.Fatalf("after the update: marked %q, pending %v, %v", ts, pending, err)
		}
		if err := OldTables(h.tools)(ctx, p); err != nil {
			t.Fatal(err)
		}
	})
	if got, want := strings.Join(h.marked(), " "), "chain cleared news page rewound saved told"; got != want {
		t.Errorf("marked %q, want %q", got, want)
	}
}

// The chat doesn't keep what the schema agent read, but its answer stays, so
// from the turn that asked it for a change on, the chat can have written
// rows from outside once there are any.
func TestOldTablesSchemaTurn(t *testing.T) {
	h := newHarness(t, t.TempDir(), "", testSettings(), outside())
	defer h.stop()
	c := h.newChat(chat.Chat{Title: "Tables"})
	h.open(func(p *project.Project) {
		ctx := context.Background()
		var srcs []id.Source
		for i, name := range []string{"echo", "request_schema_change", "echo"} {
			for _, m := range []chat.Message{
				{Chat: c.ID, Turn: i + 1, Role: chat.RoleUser, Parts: []chat.Part{{Kind: chat.PartText, Text: &chat.Text{Text: "go"}}}},
				{Chat: c.ID, Turn: i + 1, Role: chat.RoleAssistant, Parts: []chat.Part{{Kind: chat.PartToolCall, ToolCall: &chat.ToolCall{ID: "c", Name: name, Args: json.RawMessage([]string{`{}`, `{"goal": "a table of n\u0065ws"}`, `{}`}[i])}}}},
			} {
				got, _, err := p.Chats.AppendMessage(ctx, m)
				if err != nil {
					t.Fatal(err)
				}
				if m.Role == chat.RoleAssistant {
					srcs = append(srcs, id.SourceOf("message", string(got.ID)))
				}
			}
		}
		for _, tc := range []struct {
			old  store.OldTables
			want []id.Source
		}{{store.OldTablesOf(), nil}, {store.OldTablesOf("feed"), srcs[1:]}, {store.OldTablesOf("news"), srcs[1:]}} {
			if out, err := outsideWriters(ctx, h.tools, p, srcs, tc.old); err != nil || !slices.Equal(out, tc.want) {
				t.Errorf("%+v: %v, %v; want %v", tc.old, out, err, tc.want)
			}
			// A write in a later turn alone.
			if out, err := outsideWriters(ctx, h.tools, p, srcs[2:], tc.old); err != nil || len(out) != min(1, len(tc.want)) {
				t.Errorf("%+v, the turn after: %v, %v", tc.old, out, err)
			}
		}
	})
}

// A page notice from before TASK-093 doesn't say where its filter values are
// from: they count when the page has a select over one of the old tables, or
// is gone.
func TestOldTablesPageNotice(t *testing.T) {
	h := newHarness(t, t.TempDir(), "", testSettings(), outside())
	defer h.stop()
	h.savePage("news", newsPage)
	h.savePage("prices", strings.Replace(newsPage, "FROM news", "FROM prices", 1))
	for _, tc := range []struct {
		name, page, text string
		old              store.OldTables
		want             bool
	}{
		{"picked from an old table", "news", "[user opened page news: title = x]", store.OldTablesOf("news"), true},
		{"no old tables", "news", "[user opened page news: title = x]", store.OldTablesOf(), false},
		{"another filter's value", "news", "[user opened page news: words = x]", store.OldTablesOf("news"), false},
		{"a filter the page no longer has", "news", "[user opened page news: words = x, other = y]", store.OldTablesOf("news"), true},
		{"the same with no old tables", "news", "[user opened page news: other = x]", store.OldTablesOf(), false},
		{"a value that reads like a filter", "news", "[user opened page news: words = a, b = c]", store.OldTablesOf("news"), true},
		{"no filters", "news", "[user opened page news]", store.OldTablesOf("news"), false},
		{"picked from another table", "prices", "[user opened page prices: title = x]", store.OldTablesOf("news"), false},
		{"a page no longer there", "deleted", "[user opened page deleted: title = x]", store.OldTablesOf("news"), true},
		{"no filters of a page no longer there", "deleted", "[user opened page deleted]", store.OldTablesOf("news"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := h.newChat(chat.Chat{Title: tc.name})
			h.open(func(p *project.Project) {
				ctx := context.Background()
				var src id.Source
				for _, m := range []chat.Message{
					{Chat: c.ID, Turn: 1, Role: chat.RoleUser, Parts: []chat.Part{{Kind: chat.PartNotice, Notice: &chat.Notice{Kind: chat.NoticePageOpened, Text: tc.text, Target: "page:" + tc.page}}}},
					{Chat: c.ID, Turn: 1, Role: chat.RoleAssistant, Parts: []chat.Part{{Kind: chat.PartText, Text: &chat.Text{Text: "ok"}}}},
				} {
					got, _, err := p.Chats.AppendMessage(ctx, m)
					if err != nil {
						t.Fatal(err)
					}
					src = id.SourceOf("message", string(got.ID))
				}
				if out, err := outsideWriters(ctx, h.tools, p, []id.Source{src}, tc.old); err != nil || len(out) == 1 != tc.want {
					t.Errorf("%v, %v; want %v", out, err, tc.want)
				}
			})
		})
	}
}
