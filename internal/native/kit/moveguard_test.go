package kit

import (
	"fmt"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// guarded is a card with one button, below a space of top.
type guarded struct {
	g              MoveGuard
	top            float32
	busy           bool
	tt             *Tester
	meant, ignored int
}

func newGuarded(t *testing.T) *guarded {
	t.Helper()
	x := &guarded{top: 20}
	var err error
	x.tt, err = NewTester(func(c *Context) {
		now := func() time.Time { // the Tester builds a frame before it is known here
			if x.tt == nil {
				return time.Time{}
			}
			return x.tt.Now()
		}
		Column(c).Width(400).Children(func() {
			Box(c).Height(x.top).Shrink(0)
			card := Column(c.Key("card")).Shrink(0)
			x.g.Watch(c, card, fmt.Sprint(x.busy), now)
			card.Children(func() {
				clicked, meant := x.g.Clicked(c, Disable(Button(c, "Allow", Default), x.busy), "allow")
				if meant {
					x.meant++
				} else if clicked {
					x.ignored++
				}
			})
		})
	}, 600, 400, false)
	if err != nil {
		t.Fatal(err)
	}
	x.tt.Frame()
	x.tt.Advance(time.Second)
	return x
}

// click clicks the button and wants it to have counted, or not.
func (x *guarded) click(t *testing.T, counts bool) {
	t.Helper()
	x.meant, x.ignored = 0, 0
	if err := x.tt.Click("Allow"); err != nil {
		t.Fatal(err)
	}
	if want := map[bool][2]int{true: {1, 0}, false: {0, 1}}[counts]; [2]int{x.meant, x.ignored} != want {
		t.Errorf("%d meant and %d ignored, want %v", x.meant, x.ignored, want)
	}
}

func (x *guarded) move(by float32) {
	x.top += by
	x.tt.Frame()
}

func TestMoveGuardAClickCountsOnceTheCardHeldStill(t *testing.T) {
	x := newGuarded(t)
	x.click(t, true)
	x.move(30)
	x.click(t, false)
	x.tt.Advance(MoveGuardHold - time.Millisecond)
	x.click(t, false) // an ignored click starts nothing anew
	x.tt.Advance(time.Millisecond)
	x.click(t, true)
}

// A card that trembles by less than a pixel can be answered; one that
// creeps away can't.
func TestMoveGuardLessThanAPixelIsNoMove(t *testing.T) {
	x := newGuarded(t)
	for i := range 9 {
		x.move([]float32{0.4, -0.4}[i%2])
		x.tt.Advance(100 * time.Millisecond)
	}
	x.click(t, true)
	for range 9 {
		x.move(0.4)
		x.tt.Advance(100 * time.Millisecond)
	}
	x.click(t, false)
}

// A key that went down while the button was off chooses nothing once it is
// on again: neither its repeats nor letting go of it.
func TestMoveGuardAKeyHeldAsTheButtonComesBack(t *testing.T) {
	for _, key := range []Key{KeyEnter, KeySpace} {
		x := newGuarded(t)
		x.tt.Key(0, ui.KeyTab)
		if !x.tt.Focused("Allow") {
			t.Fatal("Tab did not reach the button")
		}
		x.busy = true
		x.tt.Frame()
		x.tt.KeyDown(key)
		x.busy = false
		x.tt.Frame()
		x.tt.Advance(time.Second)
		x.tt.KeyRepeat(0, key)
		x.tt.Advance(time.Second)
		x.tt.KeyUp(key)
		x.tt.Frame()
		if x.meant+x.ignored != 0 {
			t.Errorf("key %v: %d meant and %d ignored", key, x.meant, x.ignored)
		}
		x.tt.Key(0, key)
		if x.meant != 1 {
			t.Errorf("key %v: a new press counted %d times", key, x.meant)
		}
	}
}
