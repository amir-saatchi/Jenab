package kit

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
)

// NumberRead is what ReadNumber made of a whole-number field's text.
type NumberRead int

const (
	// NumberSame is the value shown: nothing to save.
	NumberSame NumberRead = iota
	// NumberBad is no whole number, or one the spec does not take.
	NumberBad
	// NumberNew is a value to save.
	NumberNew
)

// ReadNumber reads what was typed in a whole-number field that shows
// shown (the old frontend's readNumber): the same, bad (not a whole
// number, or outside spec), or the value to save. With Optional, an empty
// field is nil. Persian (۱۲) and Arabic (١٢) digits read as 0 to 9.
func ReadNumber(text, shown string, spec NumberSpec) (NumberRead, *int) {
	t := latinDigits(strings.TrimSpace(text))
	switch {
	case t == shown:
		return NumberSame, nil
	case t == "":
		if spec.Optional {
			return NumberNew, nil
		}
		return NumberBad, nil
	}
	n, err := strconv.Atoi(t)
	if err != nil || n < spec.Min || spec.Max > 0 && n > spec.Max {
		return NumberBad, nil
	}
	return NumberNew, &n
}

// latinDigits writes Persian and Arabic-Indic digits as 0 to 9.
func latinDigits(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= '۰' && r <= '۹':
			return '0' + r - '۰'
		case r >= '٠' && r <= '٩':
			return '0' + r - '٠'
		}
		return r
	}, s)
}

// Number is a whole-number field as NumberInput built it in this frame.
// Committed is set in the frame the user committed a new value, Value
// then (nil for an emptied optional field); the commit's save then calls
// Saved, or Failed if it failed.
type Number struct {
	Element
	Committed bool
	Value     *int
	st        *numberState
	send      int // the commit's number, for Saved
}

type numberState struct {
	text, shown string
	bad         string // the tooltip while the field is marked
	// sent is the value last committed, as text, while sending holds:
	// until its save ends (Saved or Failed) or the value shown changes, so
	// Enter and then leaving the field commit it once. sends counts the
	// commits, so an older commit's save doesn't end a newer one's.
	sent    string
	sending bool
	sends   int
}

// NumberSpec is what a number field takes: the least value, the most (0
// for no such limit), and whether it may be left empty (Optional) to use
// a default.
type NumberSpec struct {
	Min, Max int
	Optional bool
}

// hint is what a field says that got a value it doesn't take.
func (s NumberSpec) hint() string {
	if s.Max > 0 {
		return "From " + strconv.Itoa(s.Min) + " to " + strconv.Itoa(s.Max)
	}
	return "At least " + strconv.Itoa(s.Min)
}

// NumberInput edits a whole number, value (nil for none), as Settings'
// number input: it commits on Enter or as the focus leaves it, and
// Escape puts the value back. A value spec doesn't take goes back, and the
// field is marked "At least N", or "From N to M", until the next commit.
// label names it.
func NumberInput(c *Context, value *int, label string, spec NumberSpec) Number {
	shown := numberText(value)
	box := ui.Box(c)
	st := ui.Local(box, "number", func() numberState { return numberState{text: shown, shown: shown} })
	if st.shown != shown {
		st.shown, st.text, st.sending = shown, shown, false
	}
	n := Number{st: st}
	box.Children(func() {
		in := field(c, ui.TextInput(c, &st.text)).Height(36).Width(96).Label(label).
			TextAlign(ui.End).FontFeatures("tnum").Direction(ui.LeftToRight)
		in.OnTextKey(func(k ui.TextKey) bool {
			if k.Key != ui.KeyEscape || k.Mods != 0 || strings.TrimSpace(k.Text()) == st.shown {
				return false
			}
			k.SetText(st.shown)
			return true
		})
		if in.Submitted() || in.FocusLeft() {
			switch r, v := ReadNumber(st.text, st.shown, spec); r {
			case NumberBad:
				st.bad, st.text = spec.hint(), st.shown
			case NumberNew:
				st.bad = ""
				if sent := numberText(v); !st.sending || sent != st.sent {
					st.sent, st.sending = sent, true
					st.sends++
					n.Committed, n.Value, n.send = true, v, st.sends
				}
			}
		}
		if st.bad != "" {
			in.Invalid(true).Tooltip(st.bad)
		}
		n.Element = in
	})
	return n
}

// Saved ends the commit's save: the same text commits again, even if the
// value shown stayed as it was (TASK-076). A newer commit's save, still
// on its way, still holds.
func (n Number) Saved() {
	if n.st != nil && n.send == n.st.sends {
		n.st.sending = false
	}
}

// Failed marks the field as not saved and puts back the value shown, as
// the commit's save failed; the caller shows the error.
func (n Number) Failed() {
	if n.st != nil {
		n.st.bad, n.st.text, n.st.sending = "Not saved", n.st.shown, false
	}
}

// numberText is v as a number field shows it: empty for none.
func numberText(v *int) string {
	if v == nil {
		return ""
	}
	return strconv.Itoa(*v)
}
