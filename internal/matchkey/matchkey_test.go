package matchkey

import (
	"math/rand/v2"
	"strings"
	"testing"
	"unicode"
)

func TestFold(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"", ""},
		{"   ", ""},
		// Case, spacing and punctuation.
		{"PhD Position in Coastal Ecology", "phd position in coastal ecology"},
		{"  PhD position in Coastal  Ecology ", "phd position in coastal ecology"},
		{"PhD — Coastal Ecology (Fully funded!)", "phd coastal ecology fully funded"},
		{"Ecology/Evolution, 2027", "ecology evolution 2027"},
		{"line\tbreak\nand\x1fcontrol", "line break and control"},
		// Latin accents, compatibility forms, case folding.
		{"Université de Genève", "universite de geneve"},
		{"ÉCOLE Polytechnique Fédérale", "ecole polytechnique federale"},
		{"Ångström Laboratory, Uppsala", "angstrom laboratory uppsala"},
		{"Straße", "strasse"},
		{"ＰｈＤ　ｉｎ　ＡＩ", "phd in ai"}, // fullwidth letters and space (NFKC)
		{"ﬁnance", "finance"},      // the fi ligature
		{"İstanbul Teknik", "istanbul teknik"},
		// Persian and Arabic letter variants.
		{"دانشگاه كرمان", "دانشگاه کرمان"},
		{"دكتري زبانشناسي", "دکتری زبانشناسی"},
		{"مصطفى", "مصطفی"},
		{"آموزش", "آموزش"},   // the madda stays
		{"مُحَمَّد", "محمد"}, // harakat
		{"كَتَبَ", "کتب"},    // harakat, and ك
		{"علـــوم", "علوم"},  // tatweel
		{"שָׁלוֹם", "שלום"},  // Hebrew points
		// Greek and Cyrillic accents.
		{"Αθήνα", "αθηνα"},
		{"Ёлка", "елка"},
		{"Йошкар-Ола", "йошкар ола"},
		// Other marks stay, composed.
		{"がん", "がん"},
		{"की", "की"},
		// The zero-width non-joiner joins the halves.
		{"زبان‌شناسی", "زبانشناسی"},
		{"می‌خواهم", "میخواهم"},
		// Digits.
		{"ورودی ۱۴۰۶", "ورودی 1406"},
		{"ورودي ١٤٠٦", "ورودی 1406"},
		// Arabic punctuation is punctuation.
		{"دکتری، ورودی؛ ۱۴۰۶؟", "دکتری ورودی 1406"},
		// Hangul stays composed.
		{"서울 대학교", "서울 대학교"},
	} {
		if got := Fold(c.in); got != c.want {
			t.Errorf("Fold(%q) = %q; want %q", c.in, got, c.want)
		}
		if got := Fold(Fold(c.in)); got != Fold(c.in) {
			t.Errorf("Fold isn't stable on %q: %q then %q", c.in, Fold(c.in), got)
		}
	}
}

// Marks that tell words apart keep them apart; accents and harakat
// don't (M2 of the review).
func TestFoldMarks(t *testing.T) {
	for _, c := range []struct {
		a, b string
		same bool
	}{
		{"かん", "がん", false}, // the Japanese voicing mark
		{"कि", "की", false}, // Devanagari vowel signs
		{"कि", "कु", false},
		{"कि", "क", false},
		{"آب", "اب", false},   // madda
		{"أمل", "امل", false}, // hamza
		{"مسؤول", "مسوول", false},
		{"é", "e", true},
		{"Café Crème", "cafe creme", true},
		{"كَتَبَ", "كتب", true},
		{"й", "и", false}, // a letter of its own (Main-Session's review)
		{"Йод", "иод", false},
		{"Мой", "мои", false},
		{"ё", "е", true}, // often written е
		{"Ёлка", "елка", true},
		{"l´Oréal", "l'Oréal", true}, // a spacing accent, which NFKC splits into a space and a mark (M-A)
		{"l´Oréal", "L Oreal", true},
		{"a´", "a", true},
		{"¨über", "uber", true},
		{"Ꮺ", "ꮺ", true},       // Cherokee capital and small
		{"5\u0301", "5", true}, // a mark after a digit or symbol is on nothing
		{"№\u0308 5", "№ 5", true},
		{"x5\u0301", "x5", true},
		{"か゛", "が", true}, // the spacing voicing marks stand for the combining ones
		{"ハ゜", "パ", true},
		{"か゛", "か", false},
		{"ハ゜", "ハ", false},
	} {
		if got := Fold(c.a) == Fold(c.b); got != c.same {
			t.Errorf("%q and %q: same %v; want %v (%q, %q)", c.a, c.b, got, c.same, Fold(c.a), Fold(c.b))
		}
	}
}

func TestFoldPersianSpellingsMatch(t *testing.T) {
	a := "دکتری زبان‌شناسی رایانشی، ورودی ۱۴۰۶"
	b := "دكتري زبانشناسي رايانشي - ورودي 1406"
	c := "دكترى زبانـشناسى رايانشى ورودى ١٤٠٦"
	if Fold(a) != Fold(b) || Fold(a) != Fold(c) {
		t.Errorf("the spellings fold apart:\n%q\n%q\n%q", Fold(a), Fold(b), Fold(c))
	}
}

func TestKey(t *testing.T) {
	k := Key([]string{"PhD in Ecology", "Northfield University"})
	if k != "phd in ecology"+Sep+"northfield university" {
		t.Errorf("key %q", k)
	}
	if Key([]string{" phd IN ecology. ", "NORTHFIELD university"}) != k {
		t.Error("two spellings of one item have two keys")
	}
	// An empty part is a value: the same title with no institution is
	// one item, and differs from the title at an institution.
	e1, e2 := Key([]string{"PhD in Ecology", ""}), Key([]string{"phd in ecology", "  "})
	if e1 != e2 || e1 == k || e1 == "" {
		t.Errorf("empty parts: %q %q", e1, e2)
	}
	// All parts empty: no key.
	if Key([]string{"", " - "}) != "" {
		t.Error("an empty row has a key")
	}
	if strings.Count(k, Sep) != 1 || len(Parts(k)) != 2 {
		t.Errorf("parts of %q", k)
	}
	// The separator can't come from a value.
	if Key([]string{"a" + Sep + "b"}) == Key([]string{"a", "b"}) {
		t.Error("a value holding the separator reads as two parts")
	}
}

func TestClose(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"phd in coastal ecology", "phd in coastal ecology and oceanography", true}, // whole words inside
		{"coastal ecology", "phd position in coastal ecology", true},
		{"eco", "ecology", false}, // not a whole word
		{"northfield university", "", true},
		{"", "northfield university", true},
		{"university of rivermouth", "rivermouth university of", true}, // the same words
		{"a b c d e", "a b c d f", true},                               // 4 of 5 (L2 of the review)
		{"a b c d e", "a b c x y", false},                              // 3 of 5
		{"a b c d e f g h i", "a b c d e f g h i j", true},             // inside
		{"a b c d e f g h i j k", "a b c d e f g h i j z", true},       // 10 of 11
		{"a b c d e f g h i", "a b c d e f g h x y", true},             // 8 of 9
		{"a b c d e f g h i j", "a b c d e f g x y z", false},          // 7 of 10
		{"phd in physics", "phd in chemistry", false},                  // 2 of 3
		{"x", "y", false},
		{"a b c d e f g h", "h g f e d c b a x", true}, // all 8
	} {
		if got := Close(c.a, c.b, Words(c.a), Words(c.b)); got != c.want {
			t.Errorf("Close(%q, %q) = %v; want %v", c.a, c.b, got, c.want)
		}
		if got := Close(c.b, c.a, Words(c.b), Words(c.a)); got != c.want {
			t.Errorf("Close(%q, %q) = %v; want %v", c.b, c.a, got, c.want)
		}
	}
}

func BenchmarkFold(b *testing.B) {
	for b.Loop() {
		Fold("PhD Position in Coastal Ecology and Oceanography")
	}
}

// The index finds what comparing with every value finds.
func TestIndexFindsWhatCloseFinds(t *testing.T) {
	var vals []string
	for i := range 400 {
		vals = append(vals, Fold(strings.Repeat("phd ", i%3)+"position "+string(rune('a'+i%26))+" in field "+string(rune('a'+i%7))+" study "+string(rune('a'+i%11))))
	}
	vals = append(vals, "", "coastal ecology", "phd in coastal ecology and oceanography", "a b c d e f g h", "h g f e d c b a x")
	x := NewIndex(vals)
	probes := append([]string{"phd in coastal ecology", "coastal", "a b c d e f g h i", "b c d e f g h a", "zzz", "position q in field c study d"}, vals[:50]...)
	for _, p := range probes {
		var want []int
		for i, v := range vals {
			if v != p && v != "" && Close(p, v, Words(p), Words(v)) {
				want = append(want, i)
			}
		}
		if got := x.Close(p); !slicesEqual(got, want) {
			t.Errorf("Close(%q): index %v, all %v", p, got, want)
		}
	}
}

func slicesEqual(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// Fold is idempotent for every code point, and for random strings mixing
// the scripts and marks it treats apart (L6 of the second review).
func TestFoldIdempotent(t *testing.T) {
	for r := rune(1); r <= unicode.MaxRune; r++ {
		if r >= 0x40000 && r < 0xE0000 { // planes 4 to 13 have nothing assigned; plane 3 (CJK Ext G, H) is swept
			r = 0xE0000
		}
		s := string(r)
		if f := Fold(s); Fold(f) != f {
			t.Errorf("U+%04X: %q, then %q", r, f, Fold(f))
		}
	}
	pool := []rune("aAeEiIoOuU iıİßẞ ´¨¯¸˘˜˙΄'-.,́̈̆̃ йЙиёЁ ΆάΐΰἈ ﬁﬀＰ ᄀ각ᅡᆨ 가 " +
		"کكیيىآاأإؤئءـ‌‍ًَِّٰٓٔ ۰۱٠١ " +
		"שָׁלָּ 가かががパ कििीु् ᏪꮺᏸᏰ ǅǆǄ Σσςῼ ﷺ㎏ ゛゜5№")
	rng := rand.New(rand.NewPCG(1, 2))
	for range 200000 {
		var b strings.Builder
		for range 1 + rng.IntN(8) {
			b.WriteRune(pool[rng.IntN(len(pool))])
		}
		s := b.String()
		if f := Fold(s); Fold(f) != f {
			t.Fatalf("%q: %q, then %q", s, f, Fold(f))
		}
	}
}
