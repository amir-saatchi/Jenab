package store

import (
	"slices"
	"strings"
	"sync"
)

// tableHook is the function a project's changes to agent tables go to
// (OnTables).
type tableHook struct {
	mu sync.Mutex
	fn func(tables []string)
}

// OnTables sets fn to get the agent tables each committed write changed:
// inserts, updates and deletes by anyone (the agent, a form, a pipeline,
// another app over MCP), the undos and redos that revert them, and
// migrations. Names are as the write named them; a write sends each table
// once. It runs on the writer right after the commit, so changes come in
// the order they were committed, and it must not block, as it holds up
// every write. The project sends them as the project:tables event, so
// open pages that read those tables run again (SPEC 8.12).
func (p *ProjectDB) OnTables(fn func(tables []string)) {
	p.tables.mu.Lock()
	defer p.tables.mu.Unlock()
	p.tables.fn = fn
}

func (p *ProjectDB) tablesChanged(tables []string) {
	if len(tables) == 0 {
		return
	}
	p.tables.mu.Lock()
	fn := p.tables.fn
	p.tables.mu.Unlock()
	if fn != nil {
		afterCommit(fn, tables)
	}
}

// entryTables are the agent tables of a write's row entries, each once,
// in the order they first come.
func entryTables(rows []rowEntry) []string {
	var out []string
	for _, r := range rows {
		out = addTable(out, r.table)
	}
	return out
}

// addTable adds an agent table to list, once (any case); internal tables,
// such as memory or views, are left out.
func addTable(list []string, t string) []string {
	if t == "" || internalTable(t) || slices.ContainsFunc(list, func(x string) bool { return strings.EqualFold(x, t) }) {
		return list
	}
	return append(list, t)
}

// internalTable reports whether t is Jenab's own, not an agent table:
// a _jenab_ table, or an item kind of the undo plan such as chat roles.
func internalTable(t string) bool {
	if reservedName(t) {
		return true
	}
	_, ok := internalNouns[t]
	return ok
}

// undoTables are the agent tables an undo's plan touched.
func undoTables(res UndoResult) []string {
	var out []string
	for _, r := range res.Plan.Rows {
		out = addTable(out, r.Table)
	}
	return out
}

// migrationTables are the agent tables a migration's steps name, before
// and after a rename.
func migrationTables(rep MigrationReport) []string {
	var out []string
	for _, s := range rep.Steps {
		out = addTable(out, s.Table)
		out = addTable(out, s.To)
	}
	return out
}
