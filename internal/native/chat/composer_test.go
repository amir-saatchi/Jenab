package chat_test

// TASK-109: a failed send and a failed read of earlier turns lose nothing
// and repeat nothing.

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/app"
	jc "github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/native/kit"
	"github.com/amir-saatchi/jenab/internal/native/state"
	"github.com/amir-saatchi/jenab/internal/native/state/statetest"
)

// lateSends holds each send until the test ends it: end gives a message's
// first line its result.
type lateSends struct {
	state.ActionsAPI
	came chan string
	ends map[string]chan error
}

func (l *lateSends) Send(ctx context.Context, p id.Project, c id.Chat, text string, q *jc.Quote) (id.Message, error) {
	first, _, _ := strings.Cut(text, "\n")
	l.came <- first
	if err := <-l.ends[first]; err != nil {
		return "", err
	}
	return l.ActionsAPI.Send(ctx, p, c, text, q)
}

// late opens a chat whose sends of texts wait to be ended.
func late(t *testing.T, texts ...string) (*fixture, *lateSends) {
	t.Helper()
	f := statetest.New()
	api := f.API()
	l := &lateSends{ActionsAPI: api.Actions, came: make(chan string, 8), ends: map[string]chan error{}}
	for _, s := range texts {
		l.ends[s] = make(chan error, 1)
	}
	api.Actions = l
	x := openWith(t, false, f, api, statetest.Text(1, jc.RoleUser, "Hi"), answer(1, text("An answer to quote")))
	x.st.Actions.Upload = func(_ context.Context, _ id.Project, path string) (app.Uploaded, error) {
		n := filepath.Base(path)
		return app.Uploaded{Key: "uploads/" + n, Link: "jenab://p/uploads/" + n, Name: n, Size: 2}, nil
	}
	return x, l
}

// say sends s with Enter and waits until the send is on its way.
func say(t *testing.T, x *fixture, l *lateSends, s string) {
	t.Helper()
	focus(t, x, "Message")
	x.tt.Type(s)
	x.tt.Key(0, kit.KeyEnter)
	x.tt.Frame()
	// The composer empties as it sends, so without that nothing will come.
	if a, _ := x.tt.Access("Message"); a.Value != "" {
		t.Fatalf("Enter sent nothing: the composer holds %q", a.Value)
	}
	if got := <-l.came; got != s {
		t.Fatalf("sent %q, want %q", got, s)
	}
}

// fail ends the send of s with an error, applied once the UI thread runs.
func fail(t *testing.T, x *fixture, l *lateSends, s string) {
	t.Helper()
	before := len(x.st.Toasts)
	l.ends[s] <- errors.New("no room on the disk")
	if !x.loop.Drain(func() bool { return len(x.st.Toasts) == before+1 }) {
		t.Fatalf("%q did not fail", s)
	}
}

// drop attaches a file named name.
func drop(t *testing.T, x *fixture, name string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte("hi"), 0o600); err != nil {
		t.Fatal(err)
	}
	px, py := center(t, x, "Message")
	if !x.tt.DropFiles(px, py, path) {
		t.Fatal("the composer takes no file")
	}
	x.until(t, name, func() bool { return x.tt.HasText(name) && !x.tt.HasText("Uploading…") })
}

// holds wants s in the composer and in the stored draft.
func holds(t *testing.T, x *fixture, s string) {
	t.Helper()
	if a, _ := x.tt.Access("Message"); a.Value != s {
		t.Errorf("the composer holds %q, want %q", a.Value, s)
	}
	if d := x.st.Threads.Drafts[x.ch]; d != s {
		t.Errorf("the draft is %q, want %q", d, s)
	}
}

// attachedNames are the files in the composer, in order.
func attachedNames(x *fixture) []string {
	var out []string
	for _, a := range x.tt.AccessAll() {
		if n, ok := strings.CutPrefix(a.Name, "Remove "); ok && n != "the quote" {
			out = append(out, n)
		}
	}
	return out
}

func quote(s string) *jc.Quote {
	return &jc.Quote{Text: s, Message: "m1", Turn: 1, Role: jc.RoleAssistant}
}

func (x *fixture) quotes(t *testing.T, want string) {
	t.Helper()
	if q := x.st.Quotes[x.ch]; q.Text != want {
		t.Errorf("the quote is %q, want %q", q.Text, want)
	}
}

func TestAFailedSendComesBackAsItWas(t *testing.T) {
	x, l := late(t, persian)
	x.st.Quotes.Set(x.ch, quote("old"))
	x.draw()
	drop(t, x, "a.txt")
	say(t, x, l, persian)
	holds(t, x, "")
	fail(t, x, l, persian)
	x.draw()
	holds(t, x, persian)
	x.quotes(t, "old")
	if got := attachedNames(x); !slices.Equal(got, []string{"a.txt"}) {
		t.Errorf("attached %q", got)
	}
	x.tt.Type("!") // the caret is at its end
	x.draw()
	holds(t, x, persian+"!")
}

func TestAFailedSendKeepsWhatWasTypedSince(t *testing.T) {
	for _, old := range []string{"old", ""} {
		t.Run("old quote "+old, func(t *testing.T) {
			x, l := late(t, "First")
			if old != "" {
				x.st.Quotes.Set(x.ch, quote(old))
			}
			x.draw()
			drop(t, x, "a.txt")
			say(t, x, l, "First")
			x.tt.Type(persian)
			x.draw()
			drop(t, x, "b.txt")
			x.st.Quotes.Set(x.ch, quote("new"))
			x.draw()

			fail(t, x, l, "First")
			x.draw()
			holds(t, x, "First\n\n"+persian)
			x.quotes(t, "new")
			if got := attachedNames(x); !slices.Equal(got, []string{"a.txt", "b.txt"}) {
				t.Errorf("attached %q", got)
			}
			// The user types on where they were.
			x.tt.Type("!")
			x.draw()
			holds(t, x, "First\n\n"+persian+"!")

			// Sent again, each file goes once.
			l.ends["First"] <- nil
			x.tt.Key(0, kit.KeyEnter)
			x.until(t, "the send", func() bool { return len(x.f.Sent()) == 1 })
			want := "First\n\n" + persian + "!\n\njenab://p/uploads/a.txt\njenab://p/uploads/b.txt"
			if s := x.f.Sent()[0]; s.Text != want || s.Quote == nil || s.Quote.Text != "new" {
				t.Errorf("sent %+v, want %q", s, want)
			}
			holds(t, x, "")
		})
	}
}

// A quote comes back when no newer one took its place, and a letter typed
// as the send fails, before a frame took it, stays.
func TestAFailedSendKeepsALetterTypedAsItFails(t *testing.T) {
	x, l := late(t, "First")
	x.st.Quotes.Set(x.ch, quote("old"))
	x.draw()
	say(t, x, l, "First")
	x.tt.Type("ne")
	x.draw()
	l.ends["First"] <- errors.New("no room on the disk")
	x.first = func() { x.loop.Drain(func() bool { return len(x.st.Toasts) == 1 }) }
	x.tt.Type("w")
	x.draw()
	holds(t, x, "First\n\nnew")
	x.quotes(t, "old")
}

// A message comes back only once the input method is done with the word it
// composes, which would be lost.
func TestAFailedSendWaitsForAnInputMethod(t *testing.T) {
	x, l := late(t, "First")
	say(t, x, l, "First")
	x.tt.Type("so ")
	x.tt.Compose("ni", 2)
	fail(t, x, l, "First")
	x.draw()
	if a, _ := x.tt.Access("Message"); strings.Contains(a.Value, "First") {
		t.Errorf("the message came back into the word: %q", a.Value)
	}
	if d := x.st.Threads.Drafts[x.ch]; d != "so " {
		t.Errorf("the draft is %q meanwhile", d)
	}
	x.tt.Compose("nih", 3)
	x.tt.Type("你")
	x.draw()
	holds(t, x, "First\n\nso 你")
	x.tt.Type("!")
	x.draw()
	holds(t, x, "First\n\nso 你!")
}

// Going to another chat ends the wait.
func TestAFailedSendIsNotLostWithAnInputMethod(t *testing.T) {
	x, l := late(t, "First")
	say(t, x, l, "First")
	x.tt.Type("so ")
	x.tt.Compose("ni", 2)
	fail(t, x, l, "First")
	x.draw()
	was := x.ch
	x.ch = x.f.AddChat(x.p, "Other")
	x.st.OpenChat(x.p, x.ch)
	x.until(t, "the other chat", func() bool { return x.st.Threads.Threads[x.ch] != nil })
	x.draw()
	holds(t, x, "")
	if d := x.st.Threads.Drafts[was]; !strings.HasPrefix(d, "First\n\nso ") {
		t.Errorf("the chat's draft is %q", d)
	}
}

// Enter or Send pressed as an earlier send fails sends only what the user
// saw in the composer.
func TestSendingAsAnEarlierSendFailsSendsOnlyWhatWasShown(t *testing.T) {
	for _, how := range []string{"Enter", "Send"} {
		t.Run(how, func(t *testing.T) {
			x, l := late(t, "First", "Second")
			say(t, x, l, "First")
			x.tt.Type("Second")
			x.draw()
			px, py := center(t, x, "Send")
			l.ends["First"] <- errors.New("no room on the disk")
			l.ends["Second"] <- nil
			fails := func() { x.loop.Drain(func() bool { return len(x.st.Toasts) == 1 }) }
			if how == "Enter" {
				x.first = fails
				x.tt.Key(0, kit.KeyEnter)
			} else {
				x.tt.Press(px, py)
				x.first = fails
				x.tt.Release(px, py)
			}
			x.until(t, "the send", func() bool { return len(x.f.Sent()) == 1 })
			if s := x.f.Sent()[0].Text; s != "Second" {
				t.Errorf("sent %q", s)
			}
			x.draw()
			holds(t, x, "First")
		})
	}
}

// A message that comes back while Send is held down isn't sent as it is let
// go: the user pressed it for what was there.
func TestAFailedSendWaitsWhileSendIsHeld(t *testing.T) {
	for _, tc := range []struct {
		name  string
		write func(x *fixture)
		sends string
	}{
		{"typed", func(x *fixture) { x.tt.Type("so on") }, "so on"},
		{"composed", func(x *fixture) { x.tt.Type("so "); x.tt.Compose("ni", 2) }, "so ni"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			x, l := late(t, "First", tc.sends)
			say(t, x, l, "First")
			tc.write(x)
			x.draw()
			px, py := center(t, x, "Send")
			if tc.name == "composed" {
				fail(t, x, l, "First")
				x.draw()
			}
			x.tt.Press(px, py)
			if tc.name == "typed" {
				fail(t, x, l, "First")
			}
			x.draw()
			x.tt.Release(px, py)
			x.draw()
			if got := <-l.came; got != tc.sends {
				t.Errorf("Send sent %q first, want %q", got, tc.sends)
			}
			holds(t, x, "First")
		})
	}
}

// Stop's place is Send's once there is text: a message that comes back
// while Stop is held down waits too.
func TestAFailedSendWaitsWhileStopIsHeld(t *testing.T) {
	x, l := late(t, "First")
	say(t, x, l, "First")
	x.status(jc.Status{State: jc.StateWorking})
	x.draw()
	px, py := center(t, x, "Stop")
	x.tt.Press(px, py)
	fail(t, x, l, "First")
	x.draw()
	x.tt.Release(px, py)
	x.until(t, "Stop", func() bool { return x.f.Stops() == 1 })
	holds(t, x, "First")
	if len(l.came) > 0 {
		t.Errorf("sent %q", <-l.came)
	}
}

// Let go beside the button, it sends nothing, and the message comes back.
func TestAFailedSendComesBackAsSendIsLeft(t *testing.T) {
	x, l := late(t, "First")
	say(t, x, l, "First")
	x.tt.Type("so on")
	x.draw()
	px, py := center(t, x, "Send")
	x.tt.Press(px, py)
	fail(t, x, l, "First")
	x.draw()
	holds(t, x, "so on")
	x.tt.Move(px, py-200)
	x.tt.Release(px, py-200)
	holds(t, x, "First\n\nso on")
	if len(l.came) > 0 {
		t.Errorf("sent %q", <-l.came)
	}
}

// Two sends that fail come back in the order they were written, whichever
// fails first.
func TestTwoFailedSendsKeepTheirOrder(t *testing.T) {
	for _, order := range [][]string{{"First", "Second"}, {"Second", "First"}} {
		for _, since := range []string{"", "Third"} {
			t.Run(strings.Join(order, " then ")+" "+since, func(t *testing.T) {
				x, l := late(t, "First", "Second")
				x.st.Quotes.Set(x.ch, quote("one"))
				x.draw()
				say(t, x, l, "First")
				x.st.Quotes.Set(x.ch, quote("two"))
				x.draw()
				say(t, x, l, "Second")
				x.tt.Type(since)
				x.draw()
				for _, s := range order {
					fail(t, x, l, s)
					x.draw()
				}
				want := "First\n\nSecond"
				if since != "" {
					want += "\n\n" + since
				}
				holds(t, x, want)
				x.quotes(t, "two")
			})
		}
	}
	// Both before a frame.
	x, l := late(t, "First", "Second")
	say(t, x, l, "First")
	say(t, x, l, "Second")
	fail(t, x, l, "Second")
	fail(t, x, l, "First")
	x.draw()
	holds(t, x, "First\n\nSecond")
}

// A send that fails while another chat is open goes back to its own chat.
func TestAFailedSendGoesBackToItsOwnChat(t *testing.T) {
	x, l := late(t, "First")
	drop(t, x, "a.txt")
	say(t, x, l, "First")
	x.tt.Type("since")
	x.draw()
	was := x.ch
	x.ch = x.f.AddChat(x.p, "Other")
	x.st.OpenChat(x.p, x.ch)
	x.until(t, "the other chat", func() bool { return x.st.Threads.Threads[x.ch] != nil })
	focus(t, x, "Message")
	x.tt.Type("elsewhere")
	x.draw()
	fail(t, x, l, "First")
	x.draw()
	holds(t, x, "elsewhere")
	if got := attachedNames(x); len(got) != 0 {
		t.Errorf("the other chat got %q", got)
	}
	if d := x.st.Threads.Drafts[was]; d != "First\n\nsince" {
		t.Errorf("the chat's draft is %q", d)
	}
	x.ch = was
	x.draw()
	holds(t, x, "First\n\nsince")
	if got := attachedNames(x); !slices.Equal(got, []string{"a.txt"}) {
		t.Errorf("attached %q", got)
	}
}

// earlier is a chat with turns before those shown, whose reads of them
// fail while refuse is on.
type earlier struct {
	state.ChatAPI
	refuse atomic.Bool
	reads  atomic.Int32
}

func (e *earlier) Snapshot(ctx context.Context, p id.Project, c id.Chat) (app.ChatSnapshot, error) {
	s, err := e.ChatAPI.Snapshot(ctx, p, c)
	s.From = 21
	s.Messages = slices.DeleteFunc(s.Messages, func(m jc.Message) bool { return m.Turn < 21 })
	return s, err
}

func (e *earlier) Messages(ctx context.Context, p id.Project, c id.Chat, from, to int) ([]jc.Message, error) {
	e.reads.Add(1)
	if e.refuse.Load() {
		return nil, errors.New("the disk is gone")
	}
	return e.ChatAPI.Messages(ctx, p, c, from, to)
}

func TestAFailedReadOfEarlierMessagesIsNotRepeated(t *testing.T) {
	f := statetest.New()
	api := f.API()
	e := &earlier{ChatAPI: api.Chats}
	e.refuse.Store(true)
	api.ChatExport, _ = api.Chats.(state.ChatExportAPI)
	api.Chats = e
	var ms []jc.Message
	for i := 1; i <= 21; i++ {
		ms = append(ms, statetest.Text(i, jc.RoleUser, "question "+string(rune('a'+i-1))))
	}
	x := openWith(t, false, f, api, ms...)
	count := func(reads int32, toasts int, when string) {
		t.Helper()
		for range 5 {
			x.draw()
		}
		if got := e.reads.Load(); got != reads || len(x.st.Toasts) != toasts {
			t.Fatalf("%s: %d reads and %d toasts, want %d and %d", when, got, len(x.st.Toasts), reads, toasts)
		}
	}
	x.until(t, "the failure", func() bool { return len(x.st.Toasts) > 0 })
	count(1, 1, "in view")
	x.tt.Scroll(500, 300, 0, 200)
	x.tt.Scroll(500, 300, 0, -200)
	count(1, 1, "scrolled")
	click(t, x, "Earlier messages")
	x.until(t, "the second failure", func() bool { return len(x.st.Toasts) > 1 })
	count(2, 2, "clicked")
	e.refuse.Store(false)
	click(t, x, "Earlier messages")
	x.until(t, "the earlier turns", func() bool { return x.tt.HasText("question t") })
	// It works again: the turns before those load as they come into view.
	x.until(t, "the first turns", func() bool {
		x.tt.Scroll(500, 300, 0, -5000)
		x.tt.Advance(time.Second)
		return x.tt.HasText("question a")
	})
	count(4, 2, "after it worked")
}
