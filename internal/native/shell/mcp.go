package shell

import (
	"fmt"
	"strings"

	"github.com/amir-saatchi/jenab/internal/app"
	"github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/native/kit"
	"github.com/amir-saatchi/jenab/internal/native/state"
)

// mcpCards shows the oldest write from another app that waits for the
// user, over every screen, with a line for the others (SPEC 8.12). The
// app answers nothing by itself: the card stays until the user answers, or
// until it has waited a while with no call waiting for it.
func (s *Shell) mcpCards(c *kit.Context) {
	m := s.Stores.MCP
	if m == nil || len(m.Waiting) == 0 {
		return
	}
	w := m.Waiting[0]
	if s.mcpShown != w.ID {
		s.mcpShown, s.mcpGuard = w.ID, kit.MoveGuard{}
	}
	box := kit.Column(c.Key("mcp:"+w.ID)).Padding(12, 16, 0, 16).AlignItems(kit.Stretch).Shrink(0)
	// As on the chat's cards: what allows a write counts only on a card at
	// rest, as when the next card takes the place of one just answered.
	s.mcpGuard.Watch(c, box, fmt.Sprint(w.Version, w.Card, m.Answering[w.ID]), s.now)
	box.Children(func() {
		s.mcpCard(c, w)
		if n := len(m.Waiting) - 1; n > 0 {
			kit.Muted(c, fmt.Sprintf("%d more waiting", n)).Padding(6, 4, 0, 4)
		}
	})
}

// MCPKicker is a waiting write's small line: the app and the project.
func MCPKicker(w app.MCPApproval) string {
	where := w.ProjectName
	if where == "" {
		where = "New project"
	}
	return strings.ToUpper("Approval · " + state.MCPCardTitle(w) + " · " + where)
}

// MCPDetachedText is a card's line while no call waits for it.
func MCPDetachedText(w app.MCPApproval) string {
	return state.MCPCardTitle(w) + " has stopped waiting for this answer. It counts if " + state.MCPCardTitle(w) +
		" asks for the same write again soon; until then nothing is written."
}

func (s *Shell) mcpCard(c *kit.Context, w app.MCPApproval) {
	m := s.Stores.MCP
	a := w.Card
	busy := m.Answering[w.ID]
	kit.Card(c, "Approval: "+a.Ask, func() {
		kit.Column(c).Gap(4).Children(func() {
			kit.Kicker(c, MCPKicker(w))
			kit.CardTitle(c, a.Ask)
			if a.Why != "" {
				kit.Text(c, a.Why).FontSize(14)
			}
			if a.Risk != "" {
				kit.Muted(c, a.Risk).MaxLines(4)
			}
			if w.Detached {
				kit.Muted(c, MCPDetachedText(w)).MaxLines(3)
			}
		})
		if a.Before != "" || a.After != "" {
			s.mcpBlock(c, w.ID+":before", "Now", a.Before)
			s.mcpBlock(c, w.ID+":after", "After", a.After)
		}
		if a.Details != "" {
			s.mcpBlock(c, w.ID+":details", "Details", a.Details)
		}
		deny := false
		kit.Row(c).Gap(8).Wrap().AlignItems(kit.Center).Children(func() {
			for i, o := range a.Options {
				v := kit.Default
				if o.Grant == chat.GrantDeny || i > 0 {
					v = kit.Outline
				}
				deny = deny || o.Grant == chat.GrantDeny
				clicked, meant := s.mcpGuard.Clicked(c, kit.Disable(kit.Button(c.Key(string(o.Grant)), o.Label, v), busy), o.Grant)
				switch {
				case meant, clicked && o.Grant == chat.GrantDeny:
					m.Answer(w.ID, o.Grant)
				case clicked:
					s.Stores.TellOnce(kit.MoveGuardText)
				}
			}
			if deny {
				kit.TextInput(c, m.Note(w.ID), "Note for "+state.MCPCardTitle(w)).
					Placeholder("Note for " + state.MCPCardTitle(w) + " (optional)").MinWidth(160).Grow(1)
			}
		})
	})
}

// mcpBlock is a folded block of a card's text, kept as written.
func (s *Shell) mcpBlock(c *kit.Context, key, label, text string) {
	if text == "" {
		text = "(empty)"
	}
	kit.Disclosure(c, label, s.mcpFlag(key), false, func() { kit.Text(c, label) }, func() {
		kit.Scroll(c).MaxHeight(240).Children(func() {
			kit.Panel(c, func() { kit.Text(c, text).PreserveSpaces().Selectable() })
		})
	})
}

// mcpFlag is a disclosure's state kept between frames under key.
func (s *Shell) mcpFlag(key string) *bool {
	if s.mcpOpen == nil {
		s.mcpOpen = map[string]*bool{}
	}
	b := s.mcpOpen[key]
	if b == nil {
		b = new(bool)
		s.mcpOpen[key] = b
	}
	return b
}
