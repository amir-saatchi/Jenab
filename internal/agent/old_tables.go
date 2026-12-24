package agent

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/store"
	"github.com/amir-saatchi/jenab/internal/tool"
	"github.com/amir-saatchi/jenab/internal/view"
)

// OldTables returns the check of a project from before TASK-093, for
// project.Deps: which of the messages that wrote to its tables can have
// copied something from outside (store.CheckOutside). It only reads
// chats.db and the project's pages.
func OldTables(tools *tool.Registry) func(ctx context.Context, p *project.Project) error {
	return func(ctx context.Context, p *project.Project) error {
		return p.DB.CheckOutside(ctx, func(ctx context.Context, srcs []id.Source, old store.OldTables) ([]id.Source, error) {
			return outsideWriters(ctx, tools, p, srcs, old)
		})
	}
}

// outsideWriters are the messages among srcs whose chat had read outside
// data in their turn or one before it: a result of a tool with the
// Untrusted effect, a call that names one of the tables old, one to the
// schema agent once there are any, or a notice that can carry such data. A
// message that is gone, or that a rewind took out of its chat, counts.
func outsideWriters(ctx context.Context, tools *tool.Registry, p *project.Project, srcs []id.Source, old store.OldTables) ([]id.Source, error) {
	type write struct {
		src  id.Source
		turn int
	}
	var out []id.Source
	by := map[id.Chat][]write{}
	for _, s := range srcs {
		m, err := p.Chats.MessageHead(ctx, id.Message(s.ID()))
		switch {
		case errors.Is(err, store.ErrNotFound):
			out = append(out, s)
		case err != nil:
			return nil, err
		default:
			by[m.Chat] = append(by[m.Chat], write{s, m.Turn})
		}
	}
	for ch, ws := range by {
		last := 0
		for _, w := range ws {
			last = max(last, w.turn)
		}
		first, err := outsideFrom(ctx, tools, p, ch, last, old)
		if errors.Is(err, store.ErrNotFound) { // deleted meanwhile
			first, err = 1, nil
		}
		if err != nil {
			return nil, err
		}
		for _, w := range ws {
			if first > 0 && w.turn >= first {
				out = append(out, w.src)
			}
		}
	}
	return out, nil
}

// oldTurns is how many turns of a chat are read at a time.
const oldTurns = 20

// outsideFrom is the chat's first turn, up to last, that can have read
// outside data, 0 for none. The chat doesn't keep what the schema agent
// read, but it does keep its answer, so a turn that asked it for a change
// counts when there are old tables at all.
func outsideFrom(ctx context.Context, tools *tool.Registry, proj *project.Project, ch id.Chat, last int, old store.OldTables) (int, error) {
	for from := 1; from <= last; from += oldTurns {
		ms, _, err := proj.Chats.Messages(ctx, ch, from, min(last, from+oldTurns-1))
		if err != nil {
			return 0, err
		}
		for len(ms) > 0 {
			n := ms[0].Turn
			end := slices.IndexFunc(ms, func(m chat.Message) bool { return m.Turn != n })
			if end < 0 {
				end = len(ms)
			}
			turn := ms[:end]
			ms = ms[end:]
			if web, rows := outsideTurns(tools, turn); web > 0 || rows > 0 {
				return n, nil
			}
			for _, m := range turn {
				for _, p := range m.Parts {
					// An old notice doesn't say whether its error came from
					// outside.
					if x := p.Notice; x != nil && x.Kind == chat.NoticeRunFinished && (strings.Contains(x.Text, ": failed") || strings.Contains(x.Text, ": partial")) {
						return n, nil
					}
					if picked, err := oldPicked(ctx, proj, p.Notice, old); picked || err != nil {
						return n, err
					}
					if p.ToolCall == nil {
						continue
					}
					if old.Named(plainArgs(p.ToolCall.Args)) || p.ToolCall.Name == "request_schema_change" && old.Any() {
						return n, nil
					}
				}
			}
		}
	}
	return 0, nil
}

// oldPicked reports whether x is a page notice with a value that can have
// been picked from one of the tables old: the notice doesn't say, so the
// page as it is now does. A page that is gone counts, and so does a filter
// that the page no longer has. A value can hold " = " itself and look like
// such a filter: that marks too much, never too little.
func oldPicked(ctx context.Context, p *project.Project, x *chat.Notice, old store.OldTables) (bool, error) {
	if x == nil || x.Kind != chat.NoticePageOpened || !old.Any() || !strings.Contains(x.Text, " = ") {
		return false, nil
	}
	page, err := savedPage(ctx, p.DB, strings.TrimPrefix(x.Target, "page:"))
	if err != nil || page == nil {
		return err == nil, err
	}
	parts := strings.Split(x.Text, " = ")
	for _, s := range parts[:len(parts)-1] {
		param := s[strings.LastIndexByte(s, ' ')+1:]
		i := slices.IndexFunc(page.Filters, func(f view.Filter) bool { return f.Param == param })
		if i < 0 || fromQuery(page.Filters[i]) && old.Named(page.Filters[i].Options.Query) {
			return true, nil
		}
	}
	return false, nil
}

// plainArgs is a call's arguments without JSON's escapes, which can hide a
// name; as they are if they don't parse.
func plainArgs(args json.RawMessage) string {
	var v any
	if json.Unmarshal(args, &v) != nil {
		return string(args)
	}
	var b []byte
	var walk func(v any)
	walk = func(v any) {
		switch v := v.(type) {
		case string:
			b = append(append(b, v...), '\n')
		case []any:
			for _, x := range v {
				walk(x)
			}
		case map[string]any:
			for k, x := range v {
				walk(k)
				walk(x)
			}
		}
	}
	walk(v)
	return string(b)
}
