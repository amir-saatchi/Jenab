package chat_test

// TASK-109: a card's buttons act only on what the user meant.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/agent"
	jc "github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/native/kit"
	"github.com/amir-saatchi/jenab/internal/native/state"
	"github.com/amir-saatchi/jenab/internal/native/state/statetest"
)

func window(n int, label, group string) jc.ApprovalOption {
	return jc.ApprovalOption{Label: label, Grant: jc.Grant(fmt.Sprintf("pick:w-%d", n)), Group: group}
}

// windowCard is the card asking for a window of the options os.
func windowCard(os ...jc.ApprovalOption) jc.Message {
	m := answer(1, jc.Part{Kind: jc.PartApproval, Approval: &jc.Approval{ID: "ap1", Kind: "desktop_window", Target: "Editor",
		Ask: "Let the agent use a window?", Why: "I need the editor.", Options: append(os, jc.ApprovalOption{Label: "Deny", Grant: jc.GrantDeny})}})
	m.ID = "card1"
	return m
}

// oneWindow is a card with *Allow*, listWindows one with a list and two
// other windows folded.
func oneWindow() jc.Message {
	return windowCard(window(1, "Editor", jc.OptionMatch), window(2, "Mail", "other"))
}

func listWindows() jc.Message {
	return windowCard(window(1, "Editor", jc.OptionMatch), window(2, persian, jc.OptionMatch), window(3, "Mail", "other"), window(4, "Bank", "other"))
}

// ask has the turn wait for card m, shown in the frame drawn now.
func (x *fixture) ask(t *testing.T, m jc.Message) {
	t.Helper()
	x.f.AddMessages(x.ch, m)
	x.reload(t)
	x.status(jc.Status{State: jc.StateWaiting, Waiting: &jc.Waiting{Message: m.ID, Index: 0, Kind: jc.PartApproval, Text: "A window?"}})
	x.tt.Frame()
}

// reload shows the chat as the fake has it now; the clock stands still.
func (x *fixture) reload(t *testing.T) {
	t.Helper()
	x.f.SetLive(x.ch, agent.Live{Running: true, Turn: 1, Waiting: x.waiting()})
	done := x.st.Threads.Reload(x.ch)
	if !x.loop.Drain(func() bool { return len(done) == 1 }) {
		t.Fatal("the chat was not read again")
	}
}

func (x *fixture) waiting() *jc.Waiting {
	return x.st.Threads.Threads[x.ch].Waiting
}

func center(t *testing.T, x *fixture, name string) (float32, float32) {
	t.Helper()
	for _, a := range x.tt.AccessAll() {
		if a.Name == name && a.Bounds.W > 0 && a.Bounds.H > 0 {
			return a.Bounds.X + a.Bounds.W/2, a.Bounds.Y + a.Bounds.H/2
		}
	}
	t.Fatalf("no %q in %q", name, x.tt.Texts())
	return 0, 0
}

// tap clicks the button name where it shows now; the clock stands still.
func tap(t *testing.T, x *fixture, name string) {
	t.Helper()
	x.tt.ClickAt(center(t, x, name))
	x.tt.Frame()
}

// ignored tells that nothing was sent by now: a card is busy from the
// click that answers it until the answer is in, which runs in Drain only.
func ignored(t *testing.T, x *fixture, name, when string) {
	t.Helper()
	a, ok := x.tt.Access(name)
	if !ok || a.Disabled {
		t.Fatalf("a click on %q %s was sent (shown %v)", name, when, ok)
	}
	if got := toasts(x); len(got) != 1 {
		t.Errorf("a click on %q %s said %q, want one line", name, when, got)
	}
}

// taken clicks name and wants grant sent, and nothing else.
func taken(t *testing.T, x *fixture, name string, grant jc.Grant) {
	t.Helper()
	tap(t, x, name)
	granted(t, x, name, grant)
}

func granted(t *testing.T, x *fixture, name string, grant jc.Grant) {
	t.Helper()
	x.until(t, "the answer to "+name, func() bool { return len(x.f.Answers()) > 0 })
	var got []jc.Grant
	for _, a := range x.f.Answers() {
		got = append(got, a.Grant)
	}
	if !slices.Equal(got, []jc.Grant{grant}) {
		t.Errorf("answered %q, want %q", got, grant)
	}
	if got := toasts(x); len(got) != 0 {
		t.Errorf("the click on %q said %q", name, got)
	}
}

const (
	soon = 499 * time.Millisecond
	rest = time.Millisecond // soon and rest are the 500 ms
)

func TestAClickRightAfterTheCardAppearsIsIgnored(t *testing.T) {
	for _, c := range []struct {
		name, button string
		card         jc.Message
		grant        jc.Grant
	}{
		{"allow", "Allow", oneWindow(), "pick:w-1"},
		{"list", persian, listWindows(), "pick:w-2"},
	} {
		t.Run(c.name, func(t *testing.T) {
			x := open(t, false, statetest.Text(1, jc.RoleUser, "Use the editor"))
			x.ask(t, c.card)
			tap(t, x, c.button)
			ignored(t, x, c.button, "as the card appears")
			x.tt.Advance(soon)
			tap(t, x, c.button)
			ignored(t, x, c.button, "499 ms later")
			x.tt.Advance(rest)
			taken(t, x, c.button, c.grant)
		})
	}
}

// The first click after a long rest counts, with no frame drawn meanwhile.
func TestAClickOnACardAtRestCounts(t *testing.T) {
	x := open(t, false, statetest.Text(1, jc.RoleUser, "Use the editor"))
	x.ask(t, listWindows())
	x.tt.Advance(time.Hour)
	taken(t, x, "Editor", "pick:w-1")
}

func TestDenyAlwaysWorks(t *testing.T) {
	x := open(t, false, statetest.Text(1, jc.RoleUser, "Use the editor"))
	x.ask(t, listWindows())
	taken(t, x, "Deny", jc.GrantDeny)
}

// moves are what can put another button under the pointer.
var moves = []struct {
	name string
	move func(t *testing.T, x *fixture)
}{
	{"content grows above", func(t *testing.T, x *fixture) {
		x.f.Msgs[x.ch][0].Parts = []jc.Part{text("Use the editor\n\nand\n\nmore")}
		x.reload(t)
		x.tt.Frame()
	}},
	{"the window is narrower", func(t *testing.T, x *fixture) { x.tt.SetSize(700, 800); x.tt.Frame() }},
	{"the user scrolls", func(t *testing.T, x *fixture) { scroll(t, x, -40) }},
	{"the reason changes in place", func(t *testing.T, x *fixture) {
		x.card().Why = "I must use it."
		x.reload(t)
		x.tt.Frame()
	}},
	{"another card takes its place", func(t *testing.T, x *fixture) {
		m := x.f.Msgs[x.ch][len(x.f.Msgs[x.ch])-1]
		m.ID = "card2"
		x.f.Msgs[x.ch][len(x.f.Msgs[x.ch])-1] = m
		x.status(jc.Status{State: jc.StateWaiting, Waiting: &jc.Waiting{Message: "card2", Index: 0, Kind: jc.PartApproval, Text: "A window?"}})
		x.reload(t)
		x.tt.Frame()
	}},
	{"the user comes back to the chat", func(t *testing.T, x *fixture) {
		was := x.ch
		x.ch = x.f.AddChat(x.p, "Other")
		x.st.OpenChat(x.p, x.ch)
		if !x.loop.Drain(func() bool { return x.st.Threads.Threads[x.ch] != nil }) {
			t.Fatal("the other chat did not open")
		}
		x.tt.Frame()
		x.ch = was
		x.tt.Frame()
	}},
}

// scroll scrolls the chat by dy, which moves the card.
func scroll(t *testing.T, x *fixture, dy float32) {
	t.Helper()
	_, was := center(t, x, "Editor")
	x.tt.Scroll(500, 300, 0, dy)
	x.tt.Frame()
	if _, now := center(t, x, "Editor"); now == was {
		t.Fatal("the card did not move")
	}
}

// card is the fake's approval, for a change in place: a copy, since the
// thread shown shares the messages it was read from.
func (x *fixture) card() *jc.Approval {
	ms := x.f.Msgs[x.ch]
	m := &ms[len(ms)-1]
	a := *m.Parts[0].Approval
	a.Options = slices.Clone(a.Options)
	m.Parts = []jc.Part{{Kind: jc.PartApproval, Approval: &a}}
	return &a
}

// rested shows card and lets it rest. The chat scrolls a little, and is
// at its end.
func rested(t *testing.T, card jc.Message) *fixture {
	t.Helper()
	x := open(t, false, statetest.Text(1, jc.RoleUser, "Use the editor"), answer(1, text("one\n\ntwo\n\nthree")))
	x.tt.SetSize(1100, 560)
	x.ask(t, card)
	x.tt.Scroll(500, 300, 0, 1000)
	x.tt.Advance(5 * time.Second)
	x.tt.Frame()
	return x
}

func TestAClickRightAfterTheCardMovesIsIgnored(t *testing.T) {
	for _, m := range moves {
		t.Run(m.name, func(t *testing.T) {
			x := rested(t, listWindows())
			m.move(t, x)
			x.tt.Advance(soon)
			tap(t, x, "Editor")
			ignored(t, x, "Editor", "after "+m.name)
			x.tt.Advance(rest)
			taken(t, x, "Editor", "pick:w-1")
		})
	}
}

// Options that change in place, at the same size, are another choice.
func TestAClickRightAfterTheOptionsChangeIsIgnored(t *testing.T) {
	x := rested(t, listWindows())
	a := x.card()
	a.Options[0], a.Options[1] = a.Options[1], a.Options[0]
	x.reload(t)
	x.tt.Frame()
	x.tt.Advance(soon)
	tap(t, x, "Editor")
	ignored(t, x, "Editor", "after the windows changed places")
	x.tt.Advance(rest)
	taken(t, x, "Editor", "pick:w-1")
}

// Other windows and Show all windows change the card's size, under the
// pointer that unfolded them.
func TestAClickRightAfterTheListUnfoldsIsIgnored(t *testing.T) {
	for _, c := range []struct {
		unfold string
		card   jc.Message
		grant  jc.Grant
	}{{"Other windows (2)", listWindows(), "pick:w-3"}, {"Show all windows", oneWindow(), "pick:w-2"}} {
		t.Run(c.unfold, func(t *testing.T) {
			x := rested(t, c.card)
			tap(t, x, c.unfold)
			// It unfolds over a moment; the 500 ms run from its end.
			x.tt.Advance(400 * time.Millisecond)
			tap(t, x, "Mail")
			ignored(t, x, "Mail", "after "+c.unfold)
			x.tt.Advance(time.Second)
			taken(t, x, "Mail", c.grant)
		})
	}
}

// Two windows can have the same title.
func TestWindowsOfTheSameTitleAreToldApart(t *testing.T) {
	x := rested(t, windowCard(window(1, "Untitled", jc.OptionMatch), window(2, "Untitled", jc.OptionMatch)))
	clickLast(t, x.tt, "Untitled")
	granted(t, x, "Untitled", "pick:w-2")
}

func TestAKeyRightAfterTheCardMovesIsIgnored(t *testing.T) {
	for _, c := range []struct {
		name string
		key  kit.Key
	}{{"Enter", kit.KeyEnter}, {"Space", kit.KeySpace}} {
		t.Run(c.name, func(t *testing.T) {
			x := rested(t, listWindows())
			focus(t, x, "Editor")
			x.tt.Advance(time.Second)
			moves[0].move(t, x)
			x.tt.Key(0, c.key)
			x.tt.Frame()
			ignored(t, x, "Editor", "after content grew above")
			x.tt.Advance(500 * time.Millisecond)
			x.tt.Key(0, c.key)
			x.tt.Frame()
			granted(t, x, "Editor", "pick:w-1")
		})
	}
}

// hold keeps key down for d, as a keyboard repeats it; down is false when
// it went down before.
func hold(x *fixture, key kit.Key, down bool, d time.Duration) {
	if down {
		x.tt.KeyDown(key)
	}
	for ; d > 0; d -= 30 * time.Millisecond {
		x.tt.Advance(30 * time.Millisecond)
		x.tt.KeyRepeat(0, key)
	}
	x.tt.Frame()
}

// A key held down chooses once at most, by when it went down: its repeats
// choose nothing, whenever the card came to rest.
func TestAKeyHeldDownCountsFromItsStart(t *testing.T) {
	for _, c := range []struct {
		name string
		key  kit.Key
	}{{"Enter", kit.KeyEnter}, {"Space", kit.KeySpace}} {
		for _, h := range []struct {
			name string
			hold func(t *testing.T, x *fixture)
		}{
			{"from just after the card changed", func(t *testing.T, x *fixture) {
				focus(t, x, "Editor")
				x.tt.Advance(time.Second)
				x.card().Why = "I must use it."
				x.reload(t)
				x.tt.Frame()
				hold(x, c.key, true, 2*time.Second)
			}},
			{"from before the button had the focus", func(t *testing.T, x *fixture) {
				focus(t, x, "Details")
				x.tt.KeyDown(c.key)
				focus(t, x, "Editor")
				x.tt.Advance(time.Second)
				hold(x, c.key, false, 2*time.Second)
			}},
			{"from before the window had the focus", func(t *testing.T, x *fixture) {
				focus(t, x, "Editor")
				x.tt.SetFocused(false)
				x.tt.Advance(time.Second)
				x.tt.SetFocused(true)
				hold(x, c.key, false, 2*time.Second)
			}},
		} {
			for _, up := range []bool{true, false} { // the window can miss the key going up
				t.Run(fmt.Sprintf("%s %s, up %v", c.name, h.name, up), func(t *testing.T) {
					m := listWindows()
					m.Parts[0].Approval.Details = "It is for the notes."
					x := rested(t, m)
					h.hold(t, x)
					if up {
						x.tt.KeyUp(c.key)
						x.tt.Frame()
					}
					if a, _ := x.tt.Access("Editor"); a.Disabled {
						t.Fatal("the key held down chose the window")
					}
					if got := toasts(x); len(got) > 1 {
						t.Errorf("it said %d lines", len(got))
					}
					x.tt.Advance(time.Second)
					x.tt.Key(0, c.key)
					x.tt.Frame()
					granted(t, x, "Editor", "pick:w-1")
				})
			}
		}
		t.Run(c.name+" on a card at rest", func(t *testing.T) {
			x := rested(t, listWindows())
			focus(t, x, "Editor")
			x.tt.Advance(time.Second)
			hold(x, c.key, true, time.Second)
			x.tt.KeyUp(c.key)
			x.tt.Frame()
			granted(t, x, "Editor", "pick:w-1")
		})
	}
}

// Many ignored clicks say it once.
func TestIgnoredClicksSayItOnce(t *testing.T) {
	x := open(t, false, statetest.Text(1, jc.RoleUser, "Use the editor"))
	x.ask(t, listWindows())
	for range 5 {
		tap(t, x, "Editor")
	}
	if got := toasts(x); !slices.Equal(got, []string{kit.MoveGuardText}) {
		t.Errorf("it said %q", got)
	}
}

// A button pressed before the card moved and released after it: the user
// chose on the card as it was.
func TestAPressBeforeAMoveIsIgnored(t *testing.T) {
	x := rested(t, listWindows())
	px, py := center(t, x, "Editor")
	x.tt.Press(px, py)
	scroll(t, x, -6) // the button stays under the pointer
	x.tt.Advance(2 * time.Second)
	x.tt.Release(px, py)
	x.tt.Frame()
	ignored(t, x, "Editor", "pressed before a move")
	taken(t, x, "Editor", "pick:w-1")
}

// A press held long on a card at rest counts.
func TestALongPressCounts(t *testing.T) {
	x := rested(t, listWindows())
	px, py := center(t, x, "Editor")
	x.tt.Press(px, py)
	x.tt.Advance(2 * time.Second)
	x.tt.Release(px, py)
	x.tt.Frame()
	granted(t, x, "Editor", "pick:w-1")
}

// The other approvals grant something too.
func TestAnyGrantRightAfterTheCardAppearsIsIgnored(t *testing.T) {
	m := answer(1, jc.Part{Kind: jc.PartApproval, Approval: &jc.Approval{ID: "ap1", Kind: "host", Target: "example.com",
		Ask: "Fetch pages from example.com?", Options: []jc.ApprovalOption{
			{Label: "Allow once", Grant: jc.GrantOnce}, {Label: "Deny", Grant: jc.GrantDeny}}}})
	m.ID = "card1"
	x := open(t, false, statetest.Text(1, jc.RoleUser, "Read example.com"))
	x.ask(t, m)
	tap(t, x, "Allow once")
	ignored(t, x, "Allow once", "as the card appears")
	x.tt.Advance(500 * time.Millisecond)
	taken(t, x, "Allow once", jc.GrantOnce)
}

// failingAnswers refuses every answer.
type failingAnswers struct{ state.ActionsAPI }

func (failingAnswers) Answer(context.Context, id.Project, id.Chat, agent.Answer) error {
	return errors.New("refused")
}

// form shows a form of the questions qs.
func form(t *testing.T, qs ...jc.QuestionItem) *fixture {
	t.Helper()
	q := answer(1, jc.Part{Kind: jc.PartQuestion, Question: &jc.Question{Questions: qs}})
	q.ID = "q1"
	x := open(t, false, statetest.Text(1, jc.RoleUser, "Make a page"), q)
	x.status(jc.Status{State: jc.StateWaiting, Waiting: &jc.Waiting{Message: "q1", Index: 0, Kind: jc.PartQuestion, Text: "Which?"}})
	x.draw()
	return x
}

func color(multi bool) jc.QuestionItem {
	return jc.QuestionItem{Header: "Color", Question: "Which color?", Multi: multi,
		Options: []jc.Option{{Label: "Blue", Recommended: true}, {Label: "سبز"}}}
}

const blue = "Blue (Recommended)"

// write puts s in the form's Other field, after what it holds.
func write(t *testing.T, x *fixture, s string) {
	t.Helper()
	focus(t, x, "Other answer")
	x.tt.Type(s)
	x.draw()
}

// erase takes the n last letters out of the field with the focus.
func erase(x *fixture, n int) {
	for range n {
		x.tt.Key(0, kit.KeyBackspace)
	}
	x.draw()
}

func on(t *testing.T, x *fixture, name string, want bool) {
	t.Helper()
	if a, ok := x.tt.Access(name); !ok || a.Checked != want {
		t.Errorf("%q is chosen: %v, want %v", name, a.Checked, want)
	}
}

// submits sends the form and wants the answers to header.
func submits(t *testing.T, x *fixture, header string, want ...string) {
	t.Helper()
	if len(x.f.Answers()) == 0 {
		click(t, x, "Submit")
		x.until(t, "the answer", func() bool { return len(x.f.Answers()) == 1 })
	}
	if got := x.f.Answers()[0].Answers[header]; !slices.Equal(got, want) {
		t.Errorf("%s: answered %q, want %q", header, got, want)
	}
}

func TestATypedOtherAnswerTakesThePlaceOfTheOption(t *testing.T) {
	x := form(t, color(false))
	on(t, x, blue, true)
	write(t, x, persian)
	on(t, x, blue, false)
	submits(t, x, "Color", persian)
}

func TestAnOptionChosenAfterTypingIsTheAnswer(t *testing.T) {
	for _, label := range []string{blue, "سبز"} {
		x := form(t, color(false))
		write(t, x, "Red")
		click(t, x, label)
		on(t, x, label, true)
		if a, _ := x.tt.Access("Other answer"); a.Value != "" {
			t.Errorf("Other still shows %q, which isn't sent", a.Value)
		}
		want := "Blue"
		if label != blue {
			want = label
		}
		submits(t, x, "Color", want)
	}
}

func TestOtherClearedAgainLeavesTheOption(t *testing.T) {
	x := form(t, color(false))
	click(t, x, "سبز")
	write(t, x, "Red")
	erase(x, 3)
	on(t, x, "سبز", true)
	submits(t, x, "Color", "سبز")
}

func TestSpacesInOtherAreNoAnswer(t *testing.T) {
	x := form(t, color(false))
	write(t, x, "  ")
	on(t, x, blue, true)
	submits(t, x, "Color", "Blue")
}

func TestAMultiQuestionSendsBoth(t *testing.T) {
	x := form(t, color(true))
	click(t, x, "سبز")
	write(t, x, "Red")
	on(t, x, "سبز", true)
	submits(t, x, "Color", "سبز", "Red")
}

func TestEachQuestionKeepsItsOwnOther(t *testing.T) {
	size := jc.QuestionItem{Header: "Size", Question: "Which size?", Options: []jc.Option{{Label: "Small", Recommended: true}, {Label: "Large"}}}
	x := form(t, color(false), size)
	write(t, x, "Red")
	click(t, x, "Next")
	on(t, x, "Small (Recommended)", true)
	write(t, x, "Huge")
	click(t, x, "Large")
	click(t, x, "Previous")
	on(t, x, blue, false)
	if a, _ := x.tt.Access("Other answer"); a.Value != "Red" {
		t.Errorf("the first question holds %q", a.Value)
	}
	click(t, x, "Next")
	submits(t, x, "Color", "Red")
	submits(t, x, "Size", "Large")
}

// An answer refused leaves the card to answer again.
func TestARefusedAnswerCanBeGivenAgain(t *testing.T) {
	f := statetest.New()
	api := f.API()
	api.Actions = failingAnswers{api.Actions}
	x := openWith(t, false, f, api, statetest.Text(1, jc.RoleUser, "Use the editor"))
	x.ask(t, listWindows())
	x.tt.Advance(time.Second)
	tap(t, x, "Editor")
	x.until(t, "the refusal", func() bool { return len(x.st.Toasts) == 1 })
	if a, ok := x.tt.Access("Editor"); !ok || a.Disabled {
		t.Error("the card stays busy after a refusal")
	}
}
