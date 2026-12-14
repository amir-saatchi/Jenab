// Package matchkey builds the match key of a row in a table with match
// columns (SPEC 2.2, TASK-088): each column's value folded so that the
// same item, spelled another way by a re-run, gets the same key.
package matchkey

import (
	"slices"
	"strings"
	"unicode"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// Sep joins the folded parts of a key. Fold turns every control
// character into a space, so it never occurs in a folded value.
const Sep = "\x1f"

// Fold folds one value (SPEC 2.2): Unicode NFKC, case folded, accents
// removed (the combining marks after a Latin, Greek or Cyrillic letter),
// Arabic harakat and Hebrew points removed, Arabic and Persian variants
// made one (ي and ى to ی, ك to ک), tatweel and invisible format
// characters such as the zero-width non-joiner removed, Persian and Arabic
// digits to ASCII, and every run of spaces, punctuation and control
// characters made one space, trimmed. The breve of Cyrillic й stays: й
// is a letter of its own, not и with an accent (ё folds to е, as Russian
// text often writes it). Every other mark stays: the madda
// and hamza (آ and أ aren't ا), Japanese voicing marks (が isn't か),
// Indic vowel signs (की isn't कि), since there they tell words apart.
// A mark with no letter just before it, such as one at the start of a
// word or after a digit or symbol, is dropped; ゛ and ゜ count as the
// voicing marks they stand for, so か゛ is が. Fold(Fold(s))
// is Fold(s), for any s.
func Fold(s string) string {
	if s == "" {
		return ""
	}
	// The spacing voicing marks ゛ and ゜ are the combining ones, written
	// apart: NFKC would make them a space and a mark on nothing.
	s = voicing.Replace(s)
	s = norm.NFKC.String(s)
	s = cases.Fold().String(s) // a Caser keeps state, so one per call
	s = norm.NFD.String(s)
	var b strings.Builder
	b.Grow(len(s))
	gap := false
	accents := false // the last letter was Latin, Greek or Cyrillic: its marks are accents
	var last rune    // the letter just before, or 0 if the rune before isn't a letter
	for _, r := range s {
		switch {
		case unicode.Is(unicode.M, r):
			if last == 'и' && r == '\u0306' {
				break // й
			}
			// A mark with no letter just before it, such as the acute
			// that NFKC splits ´ into, or one after a digit, is an
			// accent on nothing.
			if last == 0 || accents || pointing(r) {
				continue // dropped, with no gap
			}
		case r == 'ـ', unicode.Is(unicode.Cf, r):
			// Tatweel, and the zero-width non-joiner and other invisible
			// format characters: dropped, with no gap.
			continue
		case unicode.IsSpace(r), unicode.IsPunct(r), unicode.IsControl(r):
			gap = true
			accents, last = false, 0
			continue
		default:
			accents = unicode.In(r, unicode.Latin, unicode.Greek, unicode.Cyrillic)
			last = 0
			if unicode.IsLetter(r) {
				last = r
			}
		}
		if gap && b.Len() > 0 {
			b.WriteByte(' ')
		}
		gap = false
		b.WriteRune(variant(r))
	}
	// NFD split Hangul syllables and the like into parts that aren't
	// marks; NFC puts them back together.
	return norm.NFC.String(b.String())
}

// voicing writes the spacing voicing marks as the combining ones.
var voicing = strings.NewReplacer("\u309B", "\u3099", "\u309C", "\u309A")

// pointing reports whether a mark is an Arabic haraka (U+064B to U+0652,
// and the superscript alef U+0670) or a Hebrew point or cantillation mark
// (U+0591 to U+05C7): marks that the same word is written with or without.
func pointing(r rune) bool {
	return r >= 0x064B && r <= 0x0652 || r == 0x0670 || r >= 0x0591 && r <= 0x05C7
}

// variant maps the Arabic forms of Persian letters, the Persian and
// Arabic-Indic digits, and the two cases of Cherokee letters (which
// cases.Fold swaps rather than folds) to one form each.
func variant(r rune) rune {
	switch {
	case r == 'ي', r == 'ى':
		return 'ی'
	case r == 'ك':
		return 'ک'
	case r >= '٠' && r <= '٩':
		return '0' + (r - '٠')
	case r >= '۰' && r <= '۹':
		return '0' + (r - '۰')
	case r >= 0xAB70 && r <= 0xABBF: // Cherokee small letters, to capitals as Unicode case folding has them
		return r - 0xAB70 + 0x13A0
	case r >= 0x13F8 && r <= 0x13FD:
		return r - 8
	}
	return r
}

// Key is the match key of a row whose match columns hold vals, in the
// order of the columns; a NULL is "". Each value is folded, and the parts
// are joined with Sep. A key whose parts all fold to "" is "": such a row
// has nothing that identifies it, so it matches no other.
func Key(vals []string) string {
	parts := make([]string, len(vals))
	empty := true
	for i, v := range vals {
		parts[i] = Fold(v)
		empty = empty && parts[i] == ""
	}
	if empty {
		return ""
	}
	return strings.Join(parts, Sep)
}

// Parts splits a key into its folded parts.
func Parts(key string) []string { return strings.Split(key, Sep) }

// Words is a folded value's words, sorted, each once.
func Words(folded string) []string {
	if folded == "" {
		return nil
	}
	w := strings.Split(folded, " ")
	slices.Sort(w)
	return slices.Compact(w)
}

// Close reports whether two folded values that differ may still name the
// same thing (TASK-088's possible duplicates): one is empty, or at least
// 80% of the words of the one with fewer words are in the other (the
// overlap coefficient; so one that holds the other is close). wa and wb
// are their Words.
func Close(a, b string, wa, wb []string) bool {
	if a == "" || b == "" {
		return true
	}
	shared := 0
	for i, j := 0, 0; i < len(wa) && j < len(wb); {
		switch strings.Compare(wa[i], wb[j]) {
		case 0:
			shared++
			i++
			j++
		case -1:
			i++
		default:
			j++
		}
	}
	return shared > 0 && shared*5 >= min(len(wa), len(wb))*4
}

// Index finds, among many folded values, the ones Close to a value
// without comparing it with each: a value is looked up only among values
// that share a word that the rule needs them to share. The one with fewer
// words, s, shares at least ceil(0.8 |s|) of its words with the other, so
// one of its first |s| - ceil(0.8 |s|) + 1 words is shared: the prefix
// filter of set-similarity joins. Words are ordered from the rarest among
// the values, so the words looked up are few. Either value may be the
// one with fewer words, so a value is looked up both ways:
//   - the values that hold a word of its prefix;
//   - the values with a word of theirs in their prefix.
type Index struct {
	vals  []string
	words [][]string // each value's words, rarest first
	df    map[string]int
	all   map[string][]int // values by each of their words
	pre   map[string][]int // values by the words of their prefix
}

// NewIndex indexes folded values.
func NewIndex(vals []string) *Index {
	x := &Index{vals: vals, words: make([][]string, len(vals)), df: map[string]int{},
		all: map[string][]int{}, pre: map[string][]int{}}
	for i, v := range vals {
		x.words[i] = Words(v)
		for _, w := range x.words[i] {
			x.df[w]++
			x.all[w] = append(x.all[w], i)
		}
	}
	for i := range vals {
		ws := x.order(x.words[i])
		x.words[i] = ws
		if len(ws) == 0 {
			continue
		}
		for _, w := range ws[:prefix(len(ws))] {
			x.pre[w] = append(x.pre[w], i)
		}
	}
	return x
}

// order sorts words from the rarest among the indexed values, a word
// none has first; ties by the word.
func (x *Index) order(ws []string) []string {
	ws = slices.Clone(ws)
	slices.SortFunc(ws, func(a, b string) int {
		if d := x.df[a] - x.df[b]; d != 0 {
			return d
		}
		return strings.Compare(a, b)
	})
	return ws
}

// prefix is how many of n words, rarest first, the set with fewer words
// must share one of with a set that holds 80% of them.
func prefix(n int) int { return n - (4*n+4)/5 + 1 }

// Close returns the indexed values Close to v, in index order, other than
// values equal to it. An empty v, or an empty indexed value, isn't
// looked up: Close calls those close to anything.
func (x *Index) Close(v string) []int {
	mine := Words(v)
	if len(mine) == 0 {
		return nil
	}
	ws := x.order(mine)
	cand := map[int]bool{}
	for _, w := range ws[:prefix(len(ws))] { // v has fewer words
		for _, i := range x.all[w] {
			cand[i] = true
		}
	}
	for _, w := range ws { // the value there has fewer words
		for _, i := range x.pre[w] {
			cand[i] = true
		}
	}
	var out []int
	for i := range cand {
		if x.vals[i] != v && x.vals[i] != "" && Close(v, x.vals[i], mine, Words(x.vals[i])) {
			out = append(out, i)
		}
	}
	slices.Sort(out)
	return out
}
