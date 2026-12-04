//go:build bench

package main

import (
	"fmt"
	"math"
	"net/http"
	"strconv"
	"time"
	"unicode/utf16"
	"unsafe"
)

// The input routes (P3-13): a click and typed text, posted to the app's
// own window as the mouse and the keyboard send them, so a run in the
// built app can press the page's buttons, fill its form and answer its
// dialogs the way a person does. They reach this window only.

func init() {
	benchRoutes = append(benchRoutes, func(b *bench, mux *http.ServeMux) {
		mux.HandleFunc("POST /click", b.click)
		mux.HandleFunc("POST /type", b.typeText)
	})
}

const (
	wmLButtonDown = 0x0201
	wmLButtonUp   = 0x0202
	mkLButton     = 0x0001
)

// click clicks the point x, y of the window, in device-independent
// pixels: a /shot screenshot's pixels divided by the display's scale
// (1.25 at 125 %). The pointer moves there, then the left button goes
// down and up. A point that isn't a number, or lies outside the window,
// is refused with 400.
func (b *bench) click(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	surface := b.surface()
	if surface == 0 {
		http.Error(w, "no surface", http.StatusInternalServerError)
		return
	}
	dpi, _, _ := procGetDpiForWindow.Call(surface)
	scale := float64(max(dpi, 96)) / 96
	var rc struct{ L, T, R, B int32 }
	procGetClientRect.Call(surface, uintptr(unsafe.Pointer(&rc)))
	pt, err := clickPoint(q.Get("x"), q.Get("y"), scale, int(rc.R-rc.L), int(rc.B-rc.T))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	mark("click %s,%s", q.Get("x"), q.Get("y"))
	procPostMessage.Call(surface, wmMouseMove, 0, pt)
	time.Sleep(30 * time.Millisecond)
	procPostMessage.Call(surface, wmLButtonDown, mkLButton, pt)
	time.Sleep(30 * time.Millisecond)
	procPostMessage.Call(surface, wmLButtonUp, 0, pt)
	w.WriteHeader(http.StatusNoContent)
}

// clickPoint is the mouse message's point for x, y in device-independent
// pixels, at scale, in a client area of width × height pixels: the
// pixel's x in the low word and its y in the high word. A value that
// isn't a number, or a point outside the client area, is an error.
func clickPoint(xs, ys string, scale float64, width, height int) (uintptr, error) {
	var px [2]int
	for i, s := range []string{xs, ys} {
		v, err := strconv.ParseFloat(s, 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, fmt.Errorf("x and y must be numbers, in device-independent pixels; got %q, %q", xs, ys)
		}
		px[i] = int(math.Floor(v * scale))
	}
	if px[0] < 0 || px[1] < 0 || px[0] >= width || px[1] >= height {
		return 0, fmt.Errorf("the point %s, %s is outside the window, %.0f × %.0f device-independent pixels",
			xs, ys, float64(width)/scale, float64(height)/scale)
	}
	return uintptr(uint16(px[0])) | uintptr(uint16(px[1]))<<16, nil
}

// typeText types text into the focused field, one character at a time,
// as the keyboard's characters arrive.
func (b *bench) typeText(w http.ResponseWriter, r *http.Request) {
	text := r.URL.Query().Get("text")
	surface := b.surface()
	if surface == 0 {
		http.Error(w, "no surface", http.StatusInternalServerError)
		return
	}
	mark("type %d characters", len([]rune(text)))
	for _, u := range charUnits(text) {
		procPostMessage.Call(surface, wmChar, uintptr(u), 1)
		time.Sleep(5 * time.Millisecond)
	}
	w.WriteHeader(http.StatusNoContent)
}

// charUnits are the WM_CHAR messages that type text: UTF-16 code units,
// so a character above U+FFFF, such as an emoji, goes as its surrogate
// pair, as the keyboard sends it.
func charUnits(text string) []uint16 { return utf16.Encode([]rune(text)) }
