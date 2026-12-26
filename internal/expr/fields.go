package expr

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The bounds of the fields a missing field's error names.
const (
	fieldsMax     = 12  // names
	fieldsTextMax = 200 // characters of them all, with quotes and commas
	fieldNameMax  = 40  // characters of one
)

// fieldName is a name the error shows as it is. The names are data from
// outside: one with a quote, a line break, a control or format character,
// or more than three words could pass for something else than a name.
var fieldName = regexp.MustCompile(`^[\p{L}\p{M}\p{N}\x{200C}_\-.:/@$#%()]+(?: [\p{L}\p{M}\p{N}\x{200C}_\-.:/@$#%()]+){0,2}$`)

// invisible reports a letter or mark that shows as nothing, such as a Hangul
// filler or a variation selector; \p{L} and \p{M} have them too.
func invisible(r rune) bool {
	return unicode.In(r, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector)
}

// showable reports whether the error can name the field k. A name is shown
// whole or only counted: a cut or escaped one is no use in an expression,
// and could hold a part of a secret that the run log's redaction, which
// looks for the whole value, doesn't find.
func showable(k string) bool {
	return len(k) <= fieldNameMax*utf8.UTFMax && utf8.RuneCountInString(k) <= fieldNameMax && fieldName.MatchString(k) && !strings.ContainsFunc(k, invisible)
}

// thereAre tells which fields o has, for the error of one it doesn't have:
// the first ones in order, and how many more. MissingField and
// WithoutFields read what it writes.
func thereAre(o map[string]any) string {
	var names []string // the first fieldsMax, sorted
	for k := range o {
		i, _ := slices.BinarySearch(names, k)
		if i == fieldsMax || !showable(k) {
			continue
		}
		if len(names) == fieldsMax {
			names = names[:fieldsMax-1]
		}
		names = slices.Insert(names, i, k)
	}
	var b strings.Builder
	shown, size := 0, 0
	for _, k := range names {
		if size += utf8.RuneCountInString(k) + len(`"", `); size > fieldsTextMax {
			break
		}
		if shown > 0 {
			b.WriteString(", ")
		}
		b.WriteString(`"` + k + `"`)
		shown++
	}
	switch more := len(o) - shown; {
	case len(o) == 0:
		return "the object is empty"
	case shown == 0 && more == 1:
		return "there is 1 field with another name"
	case shown == 0:
		return fmt.Sprintf("there are %d fields with other names", more)
	case more > 0:
		return fmt.Sprintf("there are %s and %d more", b.String(), more)
	case shown == 1:
		return "there is only " + b.String()
	}
	return "there are " + b.String()
}

// missingField is a missing field's error in a text, such as a run's: the
// place and the field, then what thereAre wrote. A name may end with the
// text, as a long one is cut.
var missingField = regexp.MustCompile(`(\bcol \d+: missing field "(?:[^"\\]|\\.)*"); (?:the object is empty|there is 1 field with another name|there are \d+ fields with other names|there (?:is only|are) "[^"]*(?:"|$)(?:, "[^"]*(?:"|$))*(?: and \d+ more)?)`)

// MissingField reports whether an error's text, such as a step's in the run
// log, tells of a field that isn't there.
func MissingField(text string) bool { return missingField.MatchString(text) }

// WithoutFields is an error's text without the fields a missing field's
// error names: they can change from run to run while the failure is the
// same.
func WithoutFields(text string) string { return missingField.ReplaceAllString(text, "$1") }
