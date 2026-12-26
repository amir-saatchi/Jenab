package expr

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/expr-lang/expr/file"
)

// Error is an expression that doesn't compile or fails when evaluated.
// Line and Column point into the expression's source, counted in
// characters from 1; both are 0 when the place isn't known. In a
// Template they count from Offset in the string: from the expression's
// source, or, for a ${{ or a quote that isn't closed (Offset 0), from
// the start of the string.
type Error struct {
	Line, Column int
	Msg          string
	Hint         string // a short fix, or ""
	// Path and Offset are set for an expression inside a value (Template):
	// the JSON pointer of the string that holds it, relative to the
	// value, and the byte offset of the expression's source in that
	// string.
	Path   string
	Offset int
	// Item is the item an error of Template.EvalEach belongs to, counted
	// from 1; 0 otherwise.
	Item int
}

func (e *Error) Error() string {
	var b strings.Builder
	if e.Item > 0 {
		fmt.Fprintf(&b, "item %d: ", e.Item)
	}
	if e.Path != "" {
		b.WriteString(e.Path)
		b.WriteString(": ")
	}
	if e.Line > 1 {
		fmt.Fprintf(&b, "line %d ", e.Line)
	}
	if e.Column > 0 {
		fmt.Fprintf(&b, "col %d: ", e.Column)
	}
	b.WriteString(e.Msg)
	if e.Hint != "" {
		b.WriteString(" (")
		b.WriteString(e.Hint)
		b.WriteString(")")
	}
	return b.String()
}

// hinted is an error from one of the sandbox's functions with a fix.
type hinted struct{ msg, hint string }

func (h *hinted) Error() string { return h.msg }

func hint(h, format string, args ...any) error {
	return &hinted{msg: fmt.Sprintf(format, args...), hint: h}
}

// at makes an Error at a character offset into src.
func at(src string, offset int, msg, hint string) *Error {
	line, col := place(src, offset)
	return &Error{Line: line, Column: col, Msg: msg, Hint: hint}
}

// place turns a character offset into a line and column, both from 1.
func place(src string, offset int) (line, col int) {
	if offset < 0 {
		return 0, 0
	}
	line, col = 1, 1
	i := 0
	for _, r := range src {
		if i == offset {
			break
		}
		i++
		if r == '\n' {
			line++
			col = 1
		} else {
			col++
		}
	}
	return line, col
}

// fromEngine turns an error from the engine into an Error with the place
// and a hint where one is known.
func fromEngine(src string, err error) *Error {
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	msg := err.Error()
	offset := -1
	var fe *file.Error
	if errors.As(err, &fe) {
		msg = fe.Message
		offset = fe.From
	}
	h := ""
	var hd *hinted
	var ms *missing
	switch {
	case errors.As(err, &hd):
		msg, h = hd.msg, hd.hint
	case errors.As(err, &ms):
		return at(src, offset, ms.Error(), ms.hint)
	}
	if h == "" {
		h = engineHint(src, msg)
	}
	msg = engineMessage(msg)
	return at(src, offset, msg, h)
}

// argMessage is the engine's message for an argument of the wrong type.
var argMessage = regexp.MustCompile(`^cannot use (.+) as argument \(type (.+)\) to call (\w+)\s*$`)

// engineMessage words the engine's messages with the names a pipeline
// author knows: text, number, list, not Go's types.
func engineMessage(msg string) string {
	if m := argMessage.FindStringSubmatch(msg); m != nil {
		return fmt.Sprintf("%s needs %s, not %s", m[3], goKind(m[2]), goKind(m[1]))
	}
	return strings.TrimSpace(msg)
}

func goKind(t string) string {
	switch t {
	case "string":
		return "text"
	case "int", "int64", "float64":
		return "a number"
	case "bool":
		return "true/false"
	case "[]interface {}", "[]any":
		return "a list"
	case "map[string]interface {}", "map[string]any":
		return "an object"
	case "<nil>", "nil":
		return "null"
	}
	return t
}

// engineHint gives a fix for the engine's own messages.
func engineHint(src, msg string) string {
	switch {
	case strings.Contains(msg, "unexpected token") && predicateMap.MatchString(src):
		return "a map literal as a predicate body needs parentheses: map(list, ({k: v}))"
	case strings.HasPrefix(msg, "unknown name null"):
		return "write nil for null"
	case strings.HasPrefix(msg, "unknown name"):
		return "names are steps, inputs, item and the listed functions"
	case strings.Contains(msg, "float64 % "), strings.Contains(msg, " % float64"):
		return "% needs whole numbers: int(x) % n"
	case strings.Contains(msg, "memory budget exceeded"):
		return "the expression builds too large a list; work on fewer items"
	}
	return ""
}
