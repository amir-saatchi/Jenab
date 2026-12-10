package projects

import (
	"fmt"
	"strings"

	"github.com/amir-saatchi/jenab/internal/app"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/native/kit"
	"github.com/amir-saatchi/jenab/internal/native/state"
	"github.com/amir-saatchi/jenab/internal/store"
)

// pageOther is the section of the changes other apps made over MCP.
const pageOther = "Changes from other apps"

// otherText is the line under it.
const otherText = "What other apps, such as Claude Code, changed in this project over MCP, the newest first. Undo puts it back as it was; Redo makes the change again."

// others lists the project's changes from other apps (SPEC 8.12), each
// by app and time, with Undo, or Redo once undone. A new table has no
// Undo: the agent drops it in a chat.
func (s *Screens) others(c *kit.Context, p id.Project) {
	st := s.Stores
	if st.MCP == nil {
		return
	}
	cs, loaded := st.MCP.Changes[p]
	kit.SettingsSection(c, pageOther, otherText, func() {
		if !loaded {
			kit.Muted(c, "Reading…")
			return
		}
		if len(cs) == 0 {
			kit.Muted(c, "No other app has changed this project.")
			return
		}
		kit.Column(c).Gap(8).AlignItems(kit.Stretch).Children(func() {
			for _, ch := range cs {
				line := ChangeLine(ch)
				kit.ItemRow(c.Key(string(ch.ID)), line, func() {
					kit.Column(c).Gap(2).Grow(1).Shrink(1).MinWidth(0).Children(func() {
						kit.Text(c, line).FontSize(14)
						kit.Muted(c, ChangeSub(ch, kit.MediumDate(c, ch.At.Local())+" "+kit.Clock(c, ch.At.Local())))
						if why := NoUndo(ch); why != "" {
							kit.Muted(c, why)
						}
					})
					if ch.Undone {
						kit.Badge(c, "Undone", kit.Neutral)
					}
					if NoUndo(ch) != "" {
						return
					}
					label, redo := "Undo", ch.Undone
					if redo {
						label = "Redo"
					}
					b := kit.Button(c, label, kit.Outline)
					if kit.Disable(b, st.MCP.Undoing[ch.ID]).Clicked() {
						st.MCP.Undo(p, ch.ID, redo, func(_ store.UndoResult, err error) {
							if err != nil {
								st.Error(err)
								return
							}
							text := "Undone: " + line
							if redo {
								text = "Made again: " + line
							}
							st.Toasts = append(st.Toasts, state.Toast{Text: text})
						})
					}
				})
			}
		})
	})
}

// ChangeLine says what a change from another app did, as "Added 3 rows
// to news" or "Saved the view btc".
func ChangeLine(ch app.MCPChange) string {
	kind, name, _ := strings.Cut(ch.Target, ":")
	switch kind {
	case "table":
		if ch.Op == "migrate" {
			return "Created the table " + name
		}
		var parts []string
		if n := ch.Inserted; n > 0 {
			parts = append(parts, "added "+rows(n))
		}
		if n := ch.Updated; n > 0 {
			parts = append(parts, "changed "+rows(n))
		}
		if n := ch.Deleted; n > 0 {
			parts = append(parts, "removed "+rows(n))
		}
		if len(parts) == 0 {
			return "Wrote to " + name
		}
		s := strings.Join(parts, ", ")
		return strings.ToUpper(s[:1]) + s[1:] + " in " + name
	case "view":
		return "Saved the view " + name
	case "page":
		return "Saved the page " + name
	case "memory":
		_, section, _ := strings.Cut(name, "/")
		return "Changed the memory section " + section
	}
	return ch.Target
}

// NoUndo is why a change has no Undo, or "" when it has one.
func NoUndo(ch app.MCPChange) string {
	if ch.Op == "migrate" {
		return "No Undo: Jenab doesn't undo a new table. To remove it, ask the agent in a chat to drop it."
	}
	return ""
}

// ChangeSub is a change's second line: its app and when.
func ChangeSub(ch app.MCPChange, when string) string {
	who := state.MCPCardTitle(app.MCPApproval{Client: ch.Client})
	return who + " · " + when
}

func rows(n int) string {
	if n == 1 {
		return "1 row"
	}
	return fmt.Sprintf("%d rows", n)
}
