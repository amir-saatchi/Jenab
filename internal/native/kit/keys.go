package kit

import (
	"runtime"

	"github.com/egoist/mygo/ui"
)

// The window's keys for moving between chats and places (SPEC 5.12,
// P3-10): Ctrl+Tab, and Alt+←/→ or ⌘[ and ⌘] on macOS.
const (
	Alt             = ui.Alt
	Super           = ui.Super // Command on macOS
	KeyBracketLeft  = ui.KeyBracketLeft
	KeyBracketRight = ui.KeyBracketRight
)

// Mac tells whether the app runs on macOS, where back and forward are ⌘[
// and ⌘].
var Mac = runtime.GOOS == "darwin"

// WindowKey runs fn when mods+key is pressed, wherever the focus is,
// unless what has the focus takes the key first.
func WindowKey(c *Context, mods Modifiers, key Key, fn func()) {
	c.OnWindowShortcut(mods, key, fn)
}

// Held reports whether the modifiers mods are held now; the view draws
// again as they change.
func Held(c *Context, mods Modifiers) bool { return c.Modifiers()&mods == mods }
