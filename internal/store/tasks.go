package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/limit"
)

// chatTasksTable is chats.db format step 7 (P4-09): the background tasks
// started in a chat whose end the chat hasn't been told (SPEC 8.3). A row
// leaves in the transaction that writes the finish notice, so there is
// never a second one, also after a crash.
func chatTasksTable(tx *sql.Tx) error {
	return execAll(
		`CREATE TABLE chat_tasks (
			id         TEXT PRIMARY KEY,
			chat_id    TEXT NOT NULL REFERENCES chats (id) ON DELETE CASCADE,
			title      TEXT NOT NULL,
			turn       INTEGER NOT NULL,
			started_at TEXT NOT NULL
		) WITHOUT ROWID`,
		`CREATE INDEX chat_tasks_chat ON chat_tasks (chat_id, started_at)`,
	)(tx)
}

// chatMarks is chats.db format step 8 (P4-09), for the turns the app
// starts: stopped is that the user stopped the chat's turn and hasn't
// written since, and resumed the first message of the last such turn that
// went on by itself at an open.
func chatMarks(tx *sql.Tx) error {
	return execAll(
		`ALTER TABLE chats ADD COLUMN stopped INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE chats ADD COLUMN resumed TEXT NOT NULL DEFAULT ''`,
	)(tx)
}

// SetStopped notes whether the user stopped the chat's turn. The user's
// next message takes the mark back in its own transaction (AppendMessage).
func (c *ChatsDB) SetStopped(ctx context.Context, ch id.Chat, stopped bool) error {
	_, err := Do(ctx, c.DB, limit.Interactive, func(tx *sql.Tx) (struct{}, error) {
		_, err := tx.Exec(`UPDATE chats SET stopped = ? WHERE id = ?`, stopped, ch)
		return struct{}{}, err
	})
	return err
}

// Stopped reports whether the user stopped the chat's turn and hasn't
// written since.
func (c *ChatsDB) Stopped(ctx context.Context, ch id.Chat) (bool, error) {
	got, err := Query(ctx, c.DB, `SELECT stopped FROM chats WHERE id = ?`, []any{ch}, func(r *sql.Rows) (bool, error) {
		var b bool
		return b, r.Scan(&b)
	})
	return len(got) > 0 && got[0], err
}

// SetResumed notes that the finish turn whose first message is first goes
// on by itself. It reports false, and notes nothing, if it did before.
func (c *ChatsDB) SetResumed(ctx context.Context, ch id.Chat, first id.Message) (bool, error) {
	return Do(ctx, c.DB, limit.Interactive, func(tx *sql.Tx) (bool, error) {
		res, err := tx.Exec(`UPDATE chats SET resumed = ?1 WHERE id = ?2 AND resumed <> ?1`, first, ch)
		if err != nil {
			return false, err
		}
		n, err := res.RowsAffected()
		return n > 0, err
	})
}

// FinishTurnChats lists the chats, but for archived ones, whose last turn
// began with a finish notice: the ones a closing app can have left without
// an answer.
func (c *ChatsDB) FinishTurnChats(ctx context.Context) ([]id.Chat, error) {
	return Query(ctx, c.DB, `SELECT c.id FROM chats c
		JOIN messages m ON m.id = (SELECT id FROM messages WHERE chat_id = c.id ORDER BY turn DESC, id LIMIT 1)
		WHERE c.archived = 0 AND EXISTS (SELECT 1 FROM message_parts p
			WHERE p.message_id = m.id AND p.type = 'notice' AND json_extract(p.content, '$.kind') = ?)
		ORDER BY c.id`, []any{chat.NoticeTaskFinished}, func(r *sql.Rows) (id.Chat, error) {
		var ch id.Chat
		return ch, r.Scan(&ch)
	})
}

// ChatTask is a background task whose finish notice is still to come.
type ChatTask struct {
	ID    string // tool.Task.ID, such as "run:<id>"
	Chat  id.Chat
	Title string
	Turn  int // the turn that started it; 0 once the chat was cleared: its notice starts no turn
	At    time.Time
}

// AddChatTask notes a task before it starts, so its end is never missed.
func (c *ChatsDB) AddChatTask(ctx context.Context, t ChatTask) error {
	_, err := Do(ctx, c.DB, limit.Interactive, func(tx *sql.Tx) (struct{}, error) {
		_, err := tx.Exec(`INSERT INTO chat_tasks (id, chat_id, title, turn, started_at) VALUES (?, ?, ?, ?, ?)`,
			t.ID, t.Chat, t.Title, t.Turn, formatTime(now()))
		return struct{}{}, err
	})
	return err
}

// DropChatTasks forgets tasks of a chat without a notice: one that didn't
// start, or whose end the agent has answered. Another chat's stay, as it
// hasn't been told.
func (c *ChatsDB) DropChatTasks(ctx context.Context, ch id.Chat, ids ...string) error {
	_, err := Do(ctx, c.DB, limit.Interactive, func(tx *sql.Tx) (struct{}, error) {
		for _, t := range ids {
			if _, err := tx.Exec(`DELETE FROM chat_tasks WHERE id = ? AND chat_id = ?`, t, ch); err != nil {
				return struct{}{}, err
			}
		}
		return struct{}{}, nil
	})
	return err
}

// ChatTasks lists the tasks of a chat, or with "" of every chat, the
// oldest first.
func (c *ChatsDB) ChatTasks(ctx context.Context, ch id.Chat) ([]ChatTask, error) {
	return Query(ctx, c.DB, `SELECT id, chat_id, title, turn, started_at FROM chat_tasks WHERE ?1 = '' OR chat_id = ?1 ORDER BY started_at, id`, []any{ch}, scanTask)
}

func scanTask(r *sql.Rows) (ChatTask, error) {
	var t ChatTask
	var at string
	if err := r.Scan(&t.ID, &t.Chat, &t.Title, &t.Turn, &at); err != nil {
		return t, err
	}
	var err error
	t.At, err = parseTime(at)
	return t, err
}

// TellChatTasks writes m, the finish notices of the tasks ids, and forgets
// the tasks, in one transaction. It is ErrNotFound, and writes nothing,
// when one of them is gone: its notice was written already.
func (c *ChatsDB) TellChatTasks(ctx context.Context, ids []string, m chat.Message) (chat.Message, uint64, error) {
	s, err := Do(ctx, c.DB, limit.Interactive, func(tx *sql.Tx) (uint64, error) {
		for _, t := range ids {
			res, err := tx.Exec(`DELETE FROM chat_tasks WHERE id = ? AND chat_id = ?`, t, m.Chat)
			if err != nil {
				return 0, err
			}
			if n, _ := res.RowsAffected(); n == 0 {
				return 0, fmt.Errorf("store: task %s: %w", t, ErrNotFound)
			}
		}
		if err := insertMessage(tx, &m); err != nil {
			return 0, err
		}
		return bump(tx, m.Chat)
	})
	return m, s, err
}
