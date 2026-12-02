package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/limit"
)

// MaxUIState is the most a chat's ui_state holds, in bytes: a layout
// with a page's filter values, which open_page keeps under 4 KiB
// (P3-03, SPEC 5.9).
const MaxUIState = 16 << 10

// UIState is a chat's ui_state, the layout the app keeps for it: a JSON
// object, "{}" until the app saved one; and whether the chat is archived.
type UIState struct {
	JSON     string
	Archived bool
}

// UIStates returns the ui_state of each chat, archived ones too, so a chat
// unarchived keeps its layout (SPEC 5.9).
func (c *ChatsDB) UIStates(ctx context.Context) (map[id.Chat]UIState, error) {
	type row struct {
		id id.Chat
		ui UIState
	}
	rows, err := Query(ctx, c.DB, `SELECT id, ui_state, archived FROM chats`, nil, func(r *sql.Rows) (row, error) {
		var x row
		return x, r.Scan(&x.id, &x.ui.JSON, &x.ui.Archived)
	})
	if err != nil {
		return nil, err
	}
	out := make(map[id.Chat]UIState, len(rows))
	for _, x := range rows {
		out[x.id] = x.ui
	}
	return out, nil
}

// SetUIState saves the chat's ui_state, a JSON object. It is UI state,
// not the chat's content: the chat's sequence number stays, so no event
// follows, and the change log doesn't record it (SPEC 5.9).
func (c *ChatsDB) SetUIState(ctx context.Context, ch id.Chat, ui string) error {
	if len(ui) > MaxUIState {
		return fmt.Errorf("store: chat %s: ui_state of %d bytes, more than %d: %w", ch, len(ui), MaxUIState, ErrTooLong)
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(ui), &obj); err != nil || obj == nil {
		return fmt.Errorf("store: chat %s: ui_state is not a JSON object", ch)
	}
	_, err := Do(ctx, c.DB, limit.Interactive, func(tx *sql.Tx) (struct{}, error) {
		res, err := tx.Exec(`UPDATE chats SET ui_state = ? WHERE id = ?`, ui, ch)
		if err != nil {
			return struct{}{}, err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return struct{}{}, fmt.Errorf("store: chat %s: %w", ch, ErrNotFound)
		}
		return struct{}{}, nil
	})
	return err
}
