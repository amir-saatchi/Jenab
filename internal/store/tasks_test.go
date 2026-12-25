package store

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"

	"github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/id"
)

func taskIDs(t *testing.T, c *ChatsDB, ch id.Chat) []string {
	t.Helper()
	ts, err := c.ChatTasks(context.Background(), ch)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, x := range ts {
		out = append(out, x.ID)
	}
	return out
}

func finished(ch id.Chat, turn int) chat.Message {
	return chat.Message{Chat: ch, Turn: turn, Role: chat.RoleUser, Parts: []chat.Part{{Kind: chat.PartNotice, Notice: &chat.Notice{Kind: chat.NoticeTaskFinished, Text: "[done]"}}}}
}

// TestChatTasks: a task's notice is written once, with its row's end, and
// tasks follow their chat.
func TestChatTasks(t *testing.T) {
	c := openTestChats(t)
	ctx := context.Background()
	a, b := newChat(t, c, chat.Chat{Title: "a"}), newChat(t, c, chat.Chat{Title: "b"})
	for _, x := range []ChatTask{{ID: "run:1", Chat: a.ID, Title: "p", Turn: 1}, {ID: "run:2", Chat: a.ID, Title: "q", Turn: 2}, {ID: "run:3", Chat: b.ID, Title: "r", Turn: 1}} {
		if err := c.AddChatTask(ctx, x); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.AddChatTask(ctx, ChatTask{ID: "run:1", Chat: b.ID}); err == nil {
		t.Error("the same task was added twice")
	}
	if got := taskIDs(t, c, ""); !slices.Equal(got, []string{"run:1", "run:2", "run:3"}) {
		t.Errorf("tasks of every chat = %v", got)
	}

	m, seq, err := c.TellChatTasks(ctx, []string{"run:1"}, finished(a.ID, 1))
	if err != nil || m.ID == "" || seq == 0 {
		t.Fatalf("TellChatTasks = %+v, %d, %v", m, seq, err)
	}
	// A second notice for run:1 is refused whole: run:2 stays.
	if _, _, err := c.TellChatTasks(ctx, []string{"run:2", "run:1"}, finished(a.ID, 1)); !errors.Is(err, ErrNotFound) {
		t.Errorf("a second notice: %v, want ErrNotFound", err)
	}
	if ms, _, _ := c.Messages(ctx, a.ID, 0, 0); len(ms) != 1 {
		t.Errorf("%d messages, want the one notice", len(ms))
	}
	if got := taskIDs(t, c, a.ID); !slices.Equal(got, []string{"run:2"}) {
		t.Errorf("tasks of a = %v", got)
	}

	// Clear keeps the task, out of any turn; a deleted chat's tasks go.
	if _, err := c.Clear(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if ts, _ := c.ChatTasks(ctx, a.ID); len(ts) != 1 || ts[0].Turn != 0 || ts[0].Title != "q" || ts[0].At.IsZero() {
		t.Errorf("tasks after Clear = %+v", ts)
	}
	if err := c.DeleteChat(ctx, b.ID); err != nil {
		t.Fatal(err)
	}
	if err := c.DropChatTasks(ctx, b.ID, "run:2"); err != nil {
		t.Fatal(err)
	}
	if got := taskIDs(t, c, a.ID); !slices.Equal(got, []string{"run:2"}) {
		t.Errorf("another chat dropped a's task: %v", got)
	}
	if err := c.DropChatTasks(ctx, a.ID, "run:2", "run:9"); err != nil {
		t.Fatal(err)
	}
	if got := taskIDs(t, c, ""); len(got) != 0 {
		t.Errorf("tasks at the end = %v", got)
	}
}

// TestRewindKeepsChatTasks: the tasks of the turns that leave go with
// them, and an undo brings them back, so their notices come after all.
func TestRewindKeepsChatTasks(t *testing.T) {
	c := openTestChats(t)
	ctx := context.Background()
	ch, _ := rewindChat(t, c)
	for _, x := range []ChatTask{{ID: "run:0", Turn: 0}, {ID: "run:1", Turn: 1}, {ID: "run:2", Turn: 2}, {ID: "run:3", Turn: 3}} {
		x.Chat = ch.ID
		if err := c.AddChatTask(ctx, x); err != nil {
			t.Fatal(err)
		}
	}
	r, err := c.Rewind(ctx, ch.ID, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := taskIDs(t, c, ch.ID); !slices.Equal(got, []string{"run:0", "run:1"}) {
		t.Errorf("tasks after the rewind = %v", got)
	}
	if _, err := c.UndoRewind(ctx, ch.ID, r.ID); err != nil {
		t.Fatal(err)
	}
	ts, err := c.ChatTasks(ctx, ch.ID)
	if err != nil || len(ts) != 4 || ts[3].ID != "run:3" || ts[3].Turn != 3 || ts[3].At.IsZero() {
		t.Errorf("tasks after the undo = %+v, %v", ts, err)
	}
}

// TestChatStopped: the mark of a stop holds until the user's next message,
// also when a rewind takes that message out, and goes with Clear.
func TestChatStopped(t *testing.T) {
	c := openTestChats(t)
	ctx := context.Background()
	ch, _ := rewindChat(t, c)
	want := func(when string, want bool) {
		t.Helper()
		if got, err := c.Stopped(ctx, ch.ID); err != nil || got != want {
			t.Errorf("%s: stopped %v, %v; want %v", when, got, err, want)
		}
	}
	want("at first", false)
	if err := c.SetStopped(ctx, ch.ID, true); err != nil {
		t.Fatal(err)
	}
	want("after the stop", true)
	if _, _, err := c.AppendMessage(ctx, finished(ch.ID, 3)); err != nil {
		t.Fatal(err)
	}
	want("after a notice", true)
	addTurn(t, c, ch.ID, 4, "go on")
	want("after a message", false)
	if _, err := c.Rewind(ctx, ch.ID, 3, nil); err != nil {
		t.Fatal(err)
	}
	want("after a rewind", false)
	if _, err := c.Clear(ctx, ch.ID); err != nil {
		t.Fatal(err)
	}
	want("after Clear", false)
}

// TestFinishTurnChats lists the chats whose last turn a finish notice
// started, but for archived ones.
func TestFinishTurnChats(t *testing.T) {
	c := openTestChats(t)
	ctx := context.Background()
	var want []id.Chat
	for _, x := range []struct {
		title          string
		last, archived bool
	}{{"last", true, false}, {"went on", false, false}, {"archived", true, true}} {
		ch := newChat(t, c, chat.Chat{Title: x.title})
		addTurn(t, c, ch.ID, 1, "run it")
		if _, _, err := c.AppendMessage(ctx, finished(ch.ID, 2)); err != nil {
			t.Fatal(err)
		}
		if !x.last {
			addTurn(t, c, ch.ID, 3, "thanks")
		}
		if x.archived {
			if _, err := c.Archive(ctx, ch.ID, true); err != nil {
				t.Fatal(err)
			}
		} else if x.last {
			want = append(want, ch.ID)
		}
	}
	if got, err := c.FinishTurnChats(ctx); err != nil || !slices.Equal(got, want) {
		t.Errorf("FinishTurnChats = %v, %v; want %v", got, err, want)
	}
}

// TestExportCopyLeavesTasks: a copy has no tasks to tell of, and none of
// its chats goes on by itself.
func TestExportCopyLeavesTasks(t *testing.T) {
	c := openTestChats(t)
	ctx := context.Background()
	ch, _ := rewindChat(t, c)
	if err := c.AddChatTask(ctx, ChatTask{ID: "run:1", Chat: ch.ID, Turn: 2}); err != nil {
		t.Fatal(err)
	}
	if err := c.AddChatTask(ctx, ChatTask{ID: "run:2", Chat: ch.ID, Turn: 3}); err != nil {
		t.Fatal(err)
	}
	r, err := c.Rewind(ctx, ch.ID, 2, nil) // takes run:2 with it
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := c.ExportCopy(ctx, filepath.Join(dir, "chats.db")); err != nil {
		t.Fatal(err)
	}
	cp, err := OpenChats(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer cp.Close(ctx)
	if got := taskIDs(t, cp, ""); len(got) != 0 {
		t.Errorf("the copy's tasks = %v", got)
	}
	if _, err := cp.UndoRewind(ctx, ch.ID, r.ID); err != nil {
		t.Fatal(err)
	}
	if got := taskIDs(t, cp, ""); len(got) != 0 {
		t.Errorf("the copy's tasks after Undo rewind = %v", got)
	}
	if stopped, err := cp.Stopped(ctx, ch.ID); err != nil || !stopped {
		t.Errorf("the copy's chat goes on by itself: %v, %v", stopped, err)
	}
	if got := taskIDs(t, c, ""); !slices.Equal(got, []string{"run:1"}) {
		t.Errorf("the project's own tasks = %v", got)
	}
}

// TestChatTasksFormatStep opens a chats.db from before P4-09.
func TestChatTasksFormatStep(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	old := Format{Name: ChatsFormat.Name, Steps: ChatsFormat.Steps[:6]}
	db, err := Open(ctx, dir+"/chats.db", Options{Format: old, Snapshots: dir + "/snapshots"})
	if err != nil {
		t.Fatal(err)
	}
	c := &ChatsDB{DB: db}
	ch, err := c.EnsureMother(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if c, err = OpenChats(ctx, dir); err != nil {
		t.Fatal(err)
	}
	defer c.Close(ctx)
	if err := c.AddChatTask(ctx, ChatTask{ID: "run:1", Chat: ch.ID, Title: "p", Turn: 1}); err != nil {
		t.Fatal(err)
	}
	if got := taskIDs(t, c, ch.ID); !slices.Equal(got, []string{"run:1"}) {
		t.Errorf("tasks = %v", got)
	}
}
