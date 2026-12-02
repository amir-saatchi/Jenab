package store

import (
	"context"
	"errors"
	"maps"
	"strings"
	"testing"

	"github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/id"
)

// TestUIState: a chat's layout is saved and read back without touching
// its sequence number; archived chats are listed too, so unarchiving keeps
// the layout; a missing chat, a
// value that is no JSON object and one too long are refused (SPEC 5.9).
func TestUIState(t *testing.T) {
	ctx := context.Background()
	c := openTestChats(t)
	mother, err := c.EnsureMother(ctx)
	if err != nil {
		t.Fatal(err)
	}
	a, err := c.CreateChat(ctx, id.SourceUser, chat.Chat{Title: "قیمت‌ها", Model: "default"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := c.CreateChat(ctx, id.SourceUser, chat.Chat{Title: "Old", Model: "default"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Archive(ctx, b.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := c.SetUIState(ctx, b.ID, `{"side":"right"}`); err != nil {
		t.Fatal(err)
	}
	seq, _ := c.Seq(ctx, a.ID)
	layout := `{"dock":{"kind":"page","key":"bitcoin","filters":{"from_date":"2026-07-01"}},"side":"left","width":420}`
	if err := c.SetUIState(ctx, a.ID, layout); err != nil {
		t.Fatal(err)
	}
	if now, _ := c.Seq(ctx, a.ID); now != seq {
		t.Errorf("the sequence number moved from %d to %d", seq, now)
	}
	got, err := c.UIStates(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := map[id.Chat]UIState{a.ID: {JSON: layout}, mother.ID: {JSON: "{}"}, b.ID: {JSON: `{"side":"right"}`, Archived: true}}
	if !maps.Equal(got, want) {
		t.Errorf("UIStates = %v", got)
	}
	if err := c.SetUIState(ctx, "nope", "{}"); !errors.Is(err, ErrNotFound) {
		t.Errorf("a missing chat: %v", err)
	}
	for _, bad := range []string{"", "[]", "null", "{"} {
		if err := c.SetUIState(ctx, a.ID, bad); err == nil {
			t.Errorf("%q was saved", bad)
		}
	}
	long := `{"x":"` + strings.Repeat("a", MaxUIState) + `"}`
	if err := c.SetUIState(ctx, a.ID, long); !errors.Is(err, ErrTooLong) {
		t.Errorf("a long ui_state: %v", err)
	}
}
