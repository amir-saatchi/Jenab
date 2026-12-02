package app

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/amir-saatchi/jenab/internal/agent"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/store"
)

// Layouts returns the layout the app keeps for each of the project's
// chats, archived ones too (SPEC 5.9): chats.ui_state, a JSON object the
// native stores write, "{}" for a chat that has none yet. An archived
// chat's layout comes without "used", so a project never opens at a chat
// the list doesn't show.
func (s *ChatService) Layouts(ctx context.Context, p id.Project) (out map[id.Chat]string, err error) {
	defer s.guard("chat.layouts", &err)
	err = open(ctx, s.projects, p, func(proj *project.Project) error {
		uis, err := proj.Chats.UIStates(ctx)
		if err != nil {
			return err
		}
		out = make(map[id.Chat]string, len(uis))
		for c, ui := range uis {
			out[c] = ui.JSON
			if ui.Archived {
				out[c] = unused(ui.JSON)
			}
		}
		return nil
	})
	return out, err
}

// unused is the layout js without its "used".
func unused(js string) string {
	var m map[string]json.RawMessage
	if json.Unmarshal([]byte(js), &m) != nil || m == nil {
		return js
	}
	if _, ok := m["used"]; !ok {
		return js
	}
	delete(m, "used")
	b, err := json.Marshal(m)
	if err != nil {
		return js
	}
	return string(b)
}

// SaveLayout saves the chat's layout. It is UI state: no event follows,
// and the change log doesn't record it.
func (s *ChatService) SaveLayout(ctx context.Context, p id.Project, c id.Chat, layout string) (err error) {
	defer s.guard("chat.save_layout", &err)
	return open(ctx, s.projects, p, func(proj *project.Project) error {
		return proj.Chats.SetUIState(ctx, c, layout)
	})
}

// PageOpened tells the chat's agent the user opened a page next to it,
// or changed its filters: a notice at the chat's next request (5.9). An
// archived chat gets none: a page's first run can end after the archive.
func (s *ChatService) PageOpened(ctx context.Context, p id.Project, c id.Chat, v agent.PageView) (err error) {
	defer s.guard("chat.page_opened", &err)
	return open(ctx, s.projects, p, func(proj *project.Project) error {
		ch, err := proj.Chats.Chat(ctx, c)
		if errors.Is(err, store.ErrNotFound) {
			return nil // deleted meanwhile
		}
		if err != nil {
			return err
		}
		if !ch.Archived {
			s.orch.PageOpened(p, c, v)
		}
		return nil
	})
}

// PageClosed drops the chat's page notice still waiting: the user closed
// the page, or docked something else, before the chat's next request.
func (s *ChatService) PageClosed(ctx context.Context, p id.Project, c id.Chat) (err error) {
	defer s.guard("chat.page_closed", &err)
	s.orch.PageClosed(p, c)
	return nil
}

// Shown tells the agent which chat the user has in front, and whether a
// file the user opened is docked next to it; c "" for none. open_page
// docks its page at once only there (5.9).
func (s *ChatService) Shown(ctx context.Context, p id.Project, c id.Chat, file bool) (err error) {
	defer s.guard("chat.shown", &err)
	s.orch.Shown(p, c, file)
	return nil
}
