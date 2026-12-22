package agent

import (
	"context"
	"maps"
	"slices"

	"github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/tool"
)

// offerTools sets the tools the window's requests have until the next
// cut (TASK-033, TASK-047): those that are on (8.10) and whose tool.When
// the project or the chat has, the workspace tools among them only while
// the project links a folder (8.5). The list doesn't change between cuts,
// so the cached prefix and the model's thinking hold (3.1), with one
// exception: a tool that needs a table joins at the migration that makes
// the project's first one (joinTableTools). Offered before, query led a
// model to make a table for a note (TASK-047). A switch turned (switched)
// or a folder linked, changed or unlinked (relinked) cuts at the next
// turn, which sets the list again. Tools left out stay callable: a call
// to one runs as usual, unless Deps.ChatTools leaves it out of the chat's
// tools (SPIKE-044), which narrows the list first. When the project's
// tables, chats or bucket can't be read, every tool of the chat that is on
// is offered, the workspace tools only if the link was read. The link is
// read once here, for the list and for the window (w.workspace), so the
// two agree: a failed read leaves the workspace tools out and records no
// folder, and the first cut after a good read brings them in.
func (r *runner) offerTools(ctx context.Context, t *turn) {
	w := &r.cs.win
	dir, err := r.linked(ctx)
	if err != nil {
		r.o.d.Log.Warn("agent: reading the linked folder for the tool list", "project", r.cs.key.p, "err", err)
	}
	w.tools, w.switches, w.tablesAt, w.workspace = frozen(r.toolList(ctx, t, dir)), r.switches(t), -1, dir
	have := toolNamesOf(w.tools)
	for _, tl := range r.o.chatTools(t.ch) {
		if s := tl.Spec(); s.When&tool.WhenTables != 0 && s.IsOn() && !slices.Contains(have, s.Name) {
			if v, err := r.p.DB.SchemaVersion(ctx); err == nil {
				w.tablesAt = v
			}
			break
		}
	}
}

// joinTableTools adds the tools that wait for a table once a migration
// has made the project's first one since the cut, by this chat or
// another, like the project card (3.1). It happens once in a project's
// life, so the one change to the tool list is rare.
func (r *runner) joinTableTools(ctx context.Context, t *turn) {
	w := &r.cs.win
	if w.tablesAt < 0 {
		return
	}
	v, err := r.p.DB.SchemaVersion(ctx)
	if err != nil || v == w.tablesAt {
		return
	}
	w.tablesAt = v
	if tables, err := r.p.DB.Tables(ctx); err != nil || len(tables) == 0 {
		return
	}
	var tools []tool.Tool
	have := toolNamesOf(w.tools)
	for _, tl := range r.o.chatTools(t.ch) {
		if s := tl.Spec(); slices.Contains(have, s.Name) || s.When&tool.WhenTables != 0 && s.IsOn() {
			tools = append(tools, tl)
		}
	}
	w.tools, w.tablesAt = frozen(tools), -1
}

// frozen keeps each tool's form as it is now (tool.Frozen), so the
// window's tool list holds until the next cut.
func frozen(ts []tool.Tool) []tool.Tool {
	for i, tl := range ts {
		ts[i] = tool.Frozen(tl)
	}
	return ts
}

// switches are the tools with a Settings switch (8.10) or a form that
// follows a setting (tool.Spec.Variant, 6.5), and whether each is on now,
// in which form.
func (r *runner) switches(t *turn) map[string]string {
	var out map[string]string
	for _, tl := range r.o.d.Tools.For(t.ch.Kind) {
		if s := tl.Spec(); s.On != nil || s.Variant != "" {
			if out == nil {
				out = map[string]string{}
			}
			on := "off"
			if s.IsOn() {
				on = "on"
			}
			out[s.Name] = on + " " + s.Variant
		}
	}
	return out
}

// toolList is the tools a cut would offer now (offerTools): the chat's
// tools (chatTools), then those that are on, then those whose tool.When
// the project or the chat has; ws is the folder the project links, "" for
// none (8.5).
func (r *runner) toolList(ctx context.Context, t *turn, ws string) []tool.Tool {
	all := slices.DeleteFunc(r.o.chatTools(t.ch), func(tl tool.Tool) bool { return !tl.Spec().IsOn() }) // the chat's groups first (SPIKE-044), then the switches
	// Left out without a link, even when the project's other parts can't be read.
	if ws == "" {
		all = slices.DeleteFunc(all, func(tl tool.Tool) bool { return tl.Spec().When&tool.WhenWorkspace != 0 })
	}
	if all == nil {
		all = []tool.Tool{} // not nil: nil is every tool
	}
	var have tool.When
	tables, err := r.p.DB.Tables(ctx)
	if err != nil {
		r.o.d.Log.Warn("agent: reading the tables for the tool list", "project", r.cs.key.p, "err", err)
		return all
	}
	if len(tables) > 0 {
		have |= tool.WhenTables
	}
	chats, err := r.p.Chats.Chats(ctx)
	if err != nil {
		r.o.d.Log.Warn("agent: reading the chats for the tool list", "project", r.cs.key.p, "err", err)
		return all
	}
	for _, c := range chats {
		if c.ID != t.ch.ID && c.Kind != chat.KindMother {
			have |= tool.WhenChats | tool.WhenHistory
		}
	}
	if r.cs.win.start > 1 {
		have |= tool.WhenHistory
	}
	if ws != "" {
		have |= tool.WhenWorkspace
	}
	cfgs, err := r.p.DB.HasConfigs(ctx)
	if err != nil {
		r.o.d.Log.Warn("agent: reading the configs for the tool list", "project", r.cs.key.p, "err", err)
		return all
	}
	if cfgs {
		have |= tool.WhenConfigs
	}
	// Two entries tell: cache/ and another one.
	l, err := r.p.DB.ListObjects(ctx, "", "", 2)
	if err != nil {
		r.o.d.Log.Warn("agent: listing the bucket for the tool list", "project", r.cs.key.p, "err", err)
		return all
	}
	if len(l.Objects) > 0 || l.Next != "" || slices.ContainsFunc(l.Folders, func(f string) bool { return f != "cache/" }) {
		have |= tool.WhenBucket
	}
	tools := make([]tool.Tool, 0, len(all))
	for _, tl := range all {
		if when := tl.Spec().When; when == 0 || when&have != 0 {
			tools = append(tools, tl)
		}
	}
	return tools
}

// toolNames are the tools' names, in their order.
func toolNamesOf(ts []tool.Tool) []string {
	out := make([]string, len(ts))
	for i, tl := range ts {
		out[i] = tl.Spec().Name
	}
	return out
}

// linked is the folder the project links now, "" for none (8.5).
func (r *runner) linked(ctx context.Context) (string, error) {
	return r.p.WorkspaceFolder(ctx)
}

// linkedNow is the folder the project links now for a check against the
// window's list: a failed read counts as no change, so it causes no cut.
func (r *runner) linkedNow(ctx context.Context) string {
	dir, err := r.linked(ctx)
	if err != nil {
		return r.cs.win.workspace
	}
	return dir
}

// withLink drops the workspace tools from tools when the project links no
// folder, or when that can't be read: for the lists made at each request,
// the plain harness's and a subagent's, which no cut keeps.
func (r *runner) withLink(ctx context.Context, tools []tool.Tool) []tool.Tool {
	needs := func(tl tool.Tool) bool { return tl.Spec().When&tool.WhenWorkspace != 0 }
	if !slices.ContainsFunc(tools, needs) {
		return tools
	}
	if dir, err := r.linked(ctx); err == nil && dir != "" {
		return tools
	}
	return slices.DeleteFunc(slices.Clone(tools), needs)
}

// relinked reports whether the project linked, unlinked or changed its
// folder (8.5) since the window's list was set: the workspace tools and
// the project card's workspace section follow it from the next turn, with
// a cut, as a switched tool does. A failed read counts as no change.
func (r *runner) relinked(ctx context.Context) bool {
	dir, err := r.linked(ctx)
	return err == nil && dir != r.cs.win.workspace
}

// switched reports whether a tool was turned on or off (8.10), or changed
// its form (tool.Spec.Variant), since the window's list was set. The
// change applies at the next turn, with a cut.
func (r *runner) switched(t *turn) bool {
	return !maps.Equal(r.switches(t), r.cs.win.switches)
}

// chatTools is the tools chat ch gets: every tool of its kind, or those
// Deps.ChatTools names (SPIKE-044, spike-only).
func (o *Orchestrator) chatTools(ch chat.Chat) []tool.Tool {
	all := o.d.Tools.For(ch.Kind)
	if o.d.ChatTools == nil {
		return all
	}
	names, _ := o.d.ChatTools(ch)
	if names == nil {
		return all
	}
	return slices.DeleteFunc(all, func(tl tool.Tool) bool { return !slices.Contains(names, tl.Spec().Name) })
}

// refusal is the error for a call to a tool chat ch doesn't have under
// Deps.ChatTools (SPIKE-044, spike-only), or "" when the call may run.
func (o *Orchestrator) refusal(ch chat.Chat, name string) string {
	if o.d.ChatTools == nil {
		return ""
	}
	names, refuse := o.d.ChatTools(ch)
	if names == nil || slices.Contains(names, name) {
		return ""
	}
	if refuse != nil {
		return refuse(name)
	}
	return name + " is not one of this chat's tools"
}
