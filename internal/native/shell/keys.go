package shell

import "github.com/amir-saatchi/jenab/internal/native/kit"

// keys are the window's keys for moving between chats and places (SPEC
// 5.12): Ctrl+Tab and Ctrl+Shift+Tab walk the chats in the order they
// were used, each with its page, and letting Ctrl go ends the walk;
// Alt+← and Alt+→, ⌘[ and ⌘] on macOS, go back and forward through the
// places shown, pages opened next to a chat among them (P3-10).
func (s *Shell) keys(c *kit.Context) {
	st := s.Stores
	kit.WindowKey(c, kit.Ctrl, kit.KeyTab, func() { st.NextChat(1) })
	kit.WindowKey(c, kit.Ctrl|kit.Shift, kit.KeyTab, func() { st.NextChat(-1) })
	if kit.Mac {
		kit.WindowKey(c, kit.Super, kit.KeyBracketLeft, st.Back)
		kit.WindowKey(c, kit.Super, kit.KeyBracketRight, st.Forward)
	} else {
		kit.WindowKey(c, kit.Alt, kit.KeyLeft, st.Back)
		kit.WindowKey(c, kit.Alt, kit.KeyRight, st.Forward)
	}
	if st.Nav.Cycle >= 0 && !kit.Held(c, kit.Ctrl) {
		st.Nav.EndCycle()
	}
}
