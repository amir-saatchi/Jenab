package kit

import (
	"time"

	"github.com/egoist/mygo/ui"
)

// MoveGuardHold is how long a card must hold still before a click on it
// counts (SPEC 8.10).
const MoveGuardHold = 500 * time.Millisecond

// MoveGuardText tells the user that a click was ignored.
const MoveGuardText = "This card had just appeared, moved or changed, so nothing was chosen. Choose again."

// MoveGuard tells whether a click on a card's button was meant for that
// button: the card must have held its place, its size and what it offers
// for MoveGuardHold before the click. Keep one for each card between
// frames; its zero value is a card that wasn't shown yet.
type MoveGuard struct {
	now     func() time.Time
	seen    bool
	at      ui.Rect // the card's box since it last moved
	shows   string
	movedAt time.Time

	pressed   any // the button held down, by its key
	pressedAt time.Time
}

// Watch follows the card e, which offers shows. Call it on each build,
// before the card's buttons are read. e must be the card's own: it uses
// its Draw. shows must also tell whether the buttons are off.
func (g *MoveGuard) Watch(c *Context, e Element, shows string, now func() time.Time) {
	g.now = now
	if g.shows != shows {
		g.shows, g.movedAt = shows, now()
		c.Invalidate() // a button that is on again takes its keys from the next build
	}
	// The box as last painted is the one the user sees and clicks on; it is
	// empty when the last frame didn't have the card. It is noted as it is
	// painted: noted only here, a move would count from the next build,
	// which may be the click's own.
	g.box(e.LayoutBounds())
	e.Draw(func(_ *ui.Painter, r ui.Rect) { g.box(r) })
}

// box notes the card's box. Less than a pixel is no move: no one sees it,
// and a card that trembles so would never take a click.
func (g *MoveGuard) box(r ui.Rect) {
	near := func(a, b float32) bool { return a-b < 1 && b-a < 1 }
	if g.seen && near(r.X, g.at.X) && near(r.Y, g.at.Y) && near(r.W, g.at.W) && near(r.H, g.at.H) {
		return
	}
	g.seen, g.at, g.movedAt = true, r, g.now()
}

// Clicked reports a click on the card's button b, which has the key key,
// and whether the user meant it. A press held down counts from its start:
// a card that moved under it was not the one chosen on.
//
// Enter and Space choose as they go down. The button takes them itself, as
// its own click on Enter also comes from each repeat of a key held down,
// which may have gone down on another card, button or window: a repeat
// chooses nothing, and needs no key-up to be told from a new press.
func (g *MoveGuard) Clicked(c *Context, b Element, key any) (clicked, meant bool) {
	at := g.now()
	if g.pressed == key {
		at = g.pressedAt
	}
	switch down := HeldDown(b); {
	case down && g.pressed != key:
		g.pressed, g.pressedAt = key, g.now()
	case !down && g.pressed == key:
		g.pressed = nil
	}
	clicked = b.Clicked()
	for _, k := range []ui.Key{ui.KeyEnter, ui.KeySpace} {
		if b.Shortcut(0, k) && !c.ShortcutRepeated() {
			clicked, at = true, g.now()
		}
	}
	return clicked, clicked && at.Sub(g.movedAt) >= MoveGuardHold
}

// HeldDown reports whether the button b is held down, by a pointer or Space.
// Pressed alone is false while the pointer is off the button, as when the
// button moved from under it and back.
func HeldDown(b Element) bool {
	_, held := b.PressedButton()
	return held || b.Pressed()
}
