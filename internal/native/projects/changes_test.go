package projects

import (
	"strings"
	"testing"

	"github.com/amir-saatchi/jenab/internal/app"
	"github.com/amir-saatchi/jenab/internal/store"
)

func TestChangeLine(t *testing.T) {
	ch := func(target, op string, ins, upd, del int) app.MCPChange {
		return app.MCPChange{ChangeEntry: store.ChangeEntry{Target: target, Op: op, Inserted: ins, Updated: upd, Deleted: del}, Client: "claude-code"}
	}
	for _, tc := range []struct {
		c    app.MCPChange
		want string
	}{
		{ch("table:news", "insert", 3, 0, 0), "Added 3 rows in news"},
		{ch("table:news", "insert", 1, 2, 0), "Added 1 row, changed 2 rows in news"},
		{ch("table:opportunities", "migrate", 0, 0, 0), "Created the table opportunities"},
		{ch("view:btc", "save", 0, 0, 0), "Saved the view btc"},
		{ch("page:dash", "save", 0, 0, 0), "Saved the page dash"},
		{ch("memory:project/goals", "save", 0, 0, 0), "Changed the memory section goals"},
	} {
		if got := ChangeLine(tc.c); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.c.Target, got, tc.want)
		}
	}
	if got := ChangeSub(ch("table:news", "insert", 1, 0, 0), "today"); got != "Claude Code · today" {
		t.Errorf("sub %q", got)
	}
	// A new table has no Undo, and says why; a row write has one.
	if got := NoUndo(ch("table:opportunities", "migrate", 0, 0, 0)); got == "" || !strings.Contains(got, "ask the agent in a chat to drop it") {
		t.Errorf("no undo %q", got)
	}
	if got := NoUndo(ch("table:news", "insert", 1, 0, 0)); got != "" {
		t.Errorf("an insert has no undo: %q", got)
	}
}
