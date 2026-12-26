package pipeline

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/amir-saatchi/jenab/internal/store"
)

// What makes two failures the same: the state, the steps and the error
// with what varies between runs masked, in any script's digits; plain
// numbers, bracketed codes and words with digits stay (P4-11 reviews 1
// to 3).
func TestFailureKey(t *testing.T) {
	same := [][2]string{
		{"step fetch failed: deadline exceeded after 30.001s", "step fetch failed: deadline exceeded after 31.517s"},
		{"step fetch failed: took 1m30.5s", "step fetch failed: took 2m4s"},
		{"step fetch failed: gave up after 250ms", "step fetch failed: gave up after 1200ms"},
		{"step fetch failed: gave up after 3 seconds", "step fetch failed: gave up after 12 seconds"},
		{"step fetch failed: gave up after 250 milliseconds", "step fetch failed: gave up after 90 milliseconds"},
		{"step fetch failed: HTTP 503 at 2026-09-27T08:00:00Z (request 3f2a9c1e-77b0)", "step fetch failed: HTTP 503 at 2026-09-27T09:41:07Z (request a81d0e44-9c21)"},
		{"step fetch failed: at 2026-09-27 08:00:00.123+03:30", "step fetch failed: at 2026-09-28 11:12:13.999+03:30"},
		{"step fetch failed: at 08:00:01", "step fetch failed: at 23:59:59"},
		{"step fetch failed: trace 0b5c1f8e-2d7a-4c3e-9f10-7a6b5c4d3e2f", "step fetch failed: trace 9a8b7c6d-5e4f-4a3b-8c2d-1e0f9a8b7c6d"},
		{"step fetch failed: dial tcp 10.0.0.12:52344: refused", "step fetch failed: dial tcp 10.0.0.7:61002: refused"},
		{"step fetch failed: dial tcp [::1]:52344: refused", "step fetch failed: dial tcp [::1]:61002: refused"},
		{"step fetch failed: localhost:52344 refused", "step fetch failed: localhost:61002 refused"},
		{"step fetch failed: request id: Xy7-pQ2 rejected", "step fetch failed: request id: Lm4-zZ9 rejected"},
		{"step fetch failed: trace_id=ab12cd34 rejected", "step fetch failed: trace_id=ff00aa11 rejected"},
		{"step fetch failed: (req_8812ab) quota", "step fetch failed: (req_17ffe0) quota"},
		{"step fetch failed: token 9f86d081884c7d65 expired", "step fetch failed: token 2c26b46b68ffc68f expired"},
		{"step fetch failed: at 1727424000", "step fetch failed: at 1727427600"},
		{"step fetch failed: at 1727424000123", "step fetch failed: at 1727427600999"},
		{"step run failed: nil pointer at 0xc000123abc", "step run failed: nil pointer at 0xc000456def"},
		{"step fetch failed: at ۲۰۲۶-۰۹-۲۷T۰۸:۰۰:۰۰Z", "step fetch failed: at ۲۰۲۶-۰۹-۲۷T۰۹:۱۲:۰۰Z"},
		{"step fetch failed: ۱۲:۳۰:۰۵ failed", "step fetch failed: ۰۸:۱۵:۵۹ failed"},
		{"step fetch failed: after ۳٫۵s", "step fetch failed: after ۴٫۷s"},
		{"step fetch failed: after ۱٬۲۰۰ms", "step fetch failed: after ۹۰۰ms"},
		{"step fetch failed: at ۱۷۲۷۴۲۴۰۰۰", "step fetch failed: at ۱۷۲۷۴۲۷۶۰۰"},
		{"step fetch failed: after 250 ms", "step fetch failed: after 1200 ms"},
		{"step fetch failed: after 40 µs", "step fetch failed: after 900 ns"},
		{"step run failed: exit 1 ms", "step run failed: exit 2 ms"},
		{"step fetch failed: at 10:30pm", "step fetch failed: at 11:45pm"},
		{"step fetch failed: at 9:05 AM", "step fetch failed: at 12:40 PM"},
		{"step fetch failed: Date: Sat, 27 Sep 2026 08:00:00 GMT", "step fetch failed: Date: Sun, 28 Sep 2026 19:12:44 GMT"},
		{"step fetch failed: Sep 27 08:00:00 host sshd", "step fetch failed: Oct 3 11:22:33 host sshd"},
		{"step fetch failed: Sat Sep 27 08:00:00 2026", "step fetch failed: Mon Oct 13 23:01:02 2026"},
		{"step fetch failed: dial tcp [fe80::1%eth0]:80: refused", "step fetch failed: dial tcp [fe80::2%eth1]:8080: refused"},
		{"step fetch failed: after ۳ seconds", "step fetch failed: after ۱۲ seconds"},
		{"step fetch failed: after ۳۰s", "step fetch failed: after ۴۵s"},
		{store.NotStartedText + "input n: bad; the same failure 3 more times since 08:00", store.NotStartedText + "input n: bad"},
		{store.NotStartedText + "input n: bad; the same failure 1 more time since 08:00", store.NotStartedText + "input n: bad"},
		// The fields that are there can change while the same one is missing.
		{`step save failed: /row/price: col 16: missing field "close"; there are "price", "time"`, `step save failed: /row/price: col 16: missing field "close"; there are "a", "b" and 9 more`},
		{`step save failed: /row/price: col 16: missing field "close"; the object is empty`, `step save failed: /row/price: col 16: missing field "close"; there is only "error"`},
	}
	for _, p := range same {
		if a, b := failureKey(store.RunFailed, p[0]), failureKey(store.RunFailed, p[1]); a != b {
			t.Errorf("not the same:\n%s\n%s\nkeys %q\n     %q", p[0], p[1], a, b)
		}
	}
	differ := [][2]string{
		{"step fetch failed: HTTP 503", "step parse failed: HTTP 503"},
		{"step fetch failed: timeout", "step fetch failed: no such host"},
		{"step fetch failed: bad value 1", "step fetch failed: bad value 2"},
		{"step fetch failed: HTTP 401", "step fetch failed: HTTP 503"},
		{"step fetch failed: [401] unauthorized", "step fetch failed: [503] unavailable"},
		{"step fetch failed: status [401]", "step fetch failed: status [503]"},
		{"step run failed: exit 1", "step run failed: exit 2"},
		{"step read failed: item 2 m", "step read failed: item 3 m"},
		{"step run failed: slice bounds out of range [5:3]", "step run failed: slice bounds out of range [7:2]"},
		{"step parse failed: syntax error at 3:14", "step parse failed: syntax error at 9:22"},
		{"step parse failed: line 3:14", "step parse failed: line 9:22"},
		{"step run failed: exit status 0xc0000005", "step run failed: exit status 0xc0000135"},
		{"step parse failed: value 25:61:00", "step parse failed: value 26:70:00"},
		{"step fetch failed: at 1:23", "step fetch failed: at 4:56"},
		{"step read failed: cell A1 is empty", "step read failed: cell B7 is empty"},
		{"step read failed: row 12 is empty", "step read failed: row 13 is empty"},
		{"step read failed: facade12 missing", "step read failed: decade10 missing"},
		{"step build failed: main.go:12:34: undefined", "step build failed: main.go:40:2: undefined"},
		{"step fetch failed: req_timeout", "step fetch failed: req_refused"},
		{"step fetch failed: request id missing", "step fetch failed: request id invalid"},
		{"step fetch failed: request id is required", "step fetch failed: request id is malformed"},
		{"steps a1, b2 failed", "steps a1, c3 failed"},
		{"step a failed", "steps a, b failed"},
		{`step save failed: col 16: missing field "close"; there is only "x"`, `step save failed: col 16: missing field "open"; there is only "x"`},
	}
	for _, p := range differ {
		if a, b := failureKey(store.RunFailed, p[0]), failureKey(store.RunFailed, p[1]); a == b {
			t.Errorf("the same:\n%s\n%s\nkey %q", p[0], p[1], a)
		}
	}
	for _, s := range []string{"", "step fetch failed"} {
		if failureKey(store.RunFailed, s) == failureKey(store.RunPartial, s) {
			t.Errorf("a failed and a partial run with %q are the same", s)
		}
	}
	// What stays as it is.
	for _, s := range []string{"status [404]", "facade12", "decade10", "main.go:12:34", "req_timeout", "request id is required", "item 2 m",
		"cell A1", "out of range [5:3]", "error at 3:14", "exit status 0xc0000005", "value 25:61:00", "at 13:30pm"} {
		if got := maskVariable(s); got != s {
			t.Errorf("%q masked to %q", s, got)
		}
	}
	// A long text is keyed on its start, masked before it is cut: an
	// early time or address of another length is still the same failure
	// (review 4, M1).
	trace := strings.Repeat("goroutine 1 [running]: main.f() ", 2*keyTextMax/32)
	for _, p := range [][2]string{
		{"at 2026-09-27T08:00:00Z: ", "at 2026-09-27 08:00: "},
		{"dial 10.0.0.12:52344: ", "dial 10.0.0.7:1: "},
		{"ptr 0xc000123abcde: ", "ptr 0xc0001234567: "},
	} {
		a, b := "step x failed: "+p[0]+trace, "step x failed: "+p[1]+trace
		if failureKey(store.RunFailed, a) != failureKey(store.RunFailed, b) {
			t.Errorf("long texts split on %q and %q", p[0], p[1])
		}
	}
	long := "step x failed: " + strings.Repeat("a", 2*keyTextMax)
	if failureKey(store.RunFailed, long) != failureKey(store.RunFailed, long+" and more") {
		t.Error("a long text isn't cut")
	}
	// A cut that falls inside a rune moves back to its start.
	for pad := range 3 {
		s := "step x failed: " + strings.Repeat("a", keyTextMax-len(" failed: ")-1+pad) + strings.Repeat("ش", keyTextMax)
		if k := failureKey(store.RunFailed, s); !utf8.ValidString(k) {
			t.Errorf("pad %d: the key isn't valid UTF-8", pad)
		}
	}
}

// A text that isn't UTF-8 and has no rune start before the cut is cut
// at the limit, not to nothing (review 5, L3).
func TestCutRunes(t *testing.T) {
	bad := strings.Repeat("\x80", 10)
	if got := cutRunes(bad, 4); got != bad[:4] {
		t.Errorf("continuation bytes cut to %q", got)
	}
	if got := cutRunes("aش", 2); got != "a" {
		t.Errorf("a rune split: %q", got)
	}
	if got := cutRunes("abc", 5); got != "abc" {
		t.Errorf("a short text cut: %q", got)
	}
	if a, b := failureKey(store.RunFailed, strings.Repeat("\x80", 5*keyTextMax)), failureKey(store.RunFailed, ""); a == b {
		t.Error("an invalid text keys as an empty one")
	}
}

// Digits of any script have their values; the clock rule reads them.
func TestDigitValue(t *testing.T) {
	for r, want := range map[rune]int{'0': 0, '7': 7, '۰': 0, '۵': 5, '٩': 9, '𝟗': 9, '𝟘': 0, 'a': -1} {
		if got := digitValue(r); got != want {
			t.Errorf("%q: %d, want %d", r, got, want)
		}
	}
}
