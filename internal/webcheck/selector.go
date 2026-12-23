package webcheck

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/andybalholm/cascadia"
	"golang.org/x/net/html"
)

// Bounds for a CSS selector. The parts fit in a bit mask, one bit each.
const (
	maxSelector      = 500 // characters
	maxSelectorParts = 64
)

// selectorTime bounds one selector's work on a page: a few parts, such as
// :contains() and :nth-last-child(2n), read much of the page for each
// element. A var for the tests.
var selectorTime = 10 * time.Second

// ErrSelectorTime is a selector that took too long on a page.
var ErrSelectorTime = errors.New("web: the selector takes too long on this page; use a simpler one, such as a tag, a class or an id")

// Selector is a parsed CSS selector.
//
// cascadia parses it and matches each part (a compound, such as
// a.title[href]), but the combinators between the parts are matched here,
// in one pass over the page. cascadia looks for every way the parts can
// line up, which on a hostile page is quadratic for "a ~ b" and grows
// with the page's depth to the power of the parts for "a b c d". Here each
// part is tried at most once for each element.
type Selector struct {
	src   string
	parts []part
	last  uint64 // the parts that end a selector of the group
}

// part is one compound with what stands before it.
type part struct {
	match cascadia.Sel
	comb  byte // 0 for the first of its selector, or one of " >+~"
}

// ParseSelector parses a CSS selector, or a group of them separated by
// commas. Its errors say what to write instead, and are for the model or
// the user who wrote the selector.
func ParseSelector(s string) (*Selector, error) {
	if len(s) > maxSelector {
		return nil, fmt.Errorf("web: the selector is over %d characters", maxSelector)
	}
	sc := scanner{s: s}
	groups, err := sc.group("")
	if err != nil {
		return nil, fmt.Errorf("web: %w", err)
	}
	if _, err := cascadia.ParseGroup(s); err != nil {
		return nil, fmt.Errorf("web: not a CSS selector: %w", err)
	}
	sel := &Selector{src: s}
	for _, g := range groups {
		for _, c := range g {
			m, err := cascadia.Parse(c.text)
			if err != nil {
				return nil, fmt.Errorf("web: not a CSS selector: %w", err)
			}
			if len(sel.parts) == maxSelectorParts {
				return nil, fmt.Errorf("web: the selector has over %d parts", maxSelectorParts)
			}
			sel.parts = append(sel.parts, part{match: m, comb: c.comb})
		}
		sel.last |= 1 << (len(sel.parts) - 1)
	}
	return sel, nil
}

// String is the selector as it was written.
func (s *Selector) String() string { return s.src }

// compound is a part's text, as the scanner finds it.
type compound struct {
	text string
	comb byte
}

// scanner splits a selector at its combinators and refuses the parts that
// can't be matched safely on a page someone else wrote.
type scanner struct {
	s string
	i int
}

const cssSpace = " \t\r\n\f"

func (c *scanner) space() bool {
	from := c.i
	for c.i < len(c.s) && strings.IndexByte(cssSpace, c.s[c.i]) >= 0 {
		c.i++
	}
	return c.i > from
}

// group reads selectors separated by commas, up to the end or, inside the
// pseudo-class in, up to its closing parenthesis, which stays.
func (c *scanner) group(in string) ([][]compound, error) {
	var out [][]compound
	for {
		sel, err := c.selector(in)
		if err != nil {
			return nil, err
		}
		out = append(out, sel)
		if c.i >= len(c.s) || c.s[c.i] == ')' {
			if in == "" && c.i < len(c.s) {
				return nil, errors.New("not a CSS selector: a ) has no ( before it")
			}
			return out, nil
		}
		c.i++ // the comma
	}
}

func (c *scanner) selector(in string) ([]compound, error) {
	var out []compound
	var comb byte
	c.space()
	for {
		text, err := c.compound(in)
		if err != nil {
			return nil, err
		}
		if text == "" {
			return nil, errors.New("not a CSS selector: a part is missing before or after a comma or a combinator")
		}
		out = append(out, compound{text: text, comb: comb})
		comb = 0
		if c.space() {
			comb = ' '
		}
		if c.i >= len(c.s) || c.s[c.i] == ',' || c.s[c.i] == ')' {
			return out, nil
		}
		if b := c.s[c.i]; b == '>' || b == '+' || b == '~' {
			comb = b
			c.i++
			c.space()
		}
		if comb == 0 {
			return nil, fmt.Errorf("not a CSS selector: %q is out of place", rune(c.s[c.i]))
		}
		if in != "" {
			return nil, fmt.Errorf(":%s() takes single parts here, such as :%s(.ad), without spaces, >, + or ~ between them", in, in)
		}
	}
}

// compound reads one part, up to a combinator, a comma or a closing
// parenthesis.
func (c *scanner) compound(in string) (string, error) {
	from := c.i
	for c.i < len(c.s) {
		switch b := c.s[c.i]; {
		case strings.IndexByte(cssSpace+">+~,)", b) >= 0:
			return c.s[from:c.i], nil
		case b == '\\':
			c.escape()
		case b == '[':
			if err := c.attribute(); err != nil {
				return "", err
			}
		case b == ':':
			if err := c.pseudo(in); err != nil {
				return "", err
			}
		case b == '/' || b == '(' || b == ']' || b == '"' || b == '\'':
			return "", fmt.Errorf("not a CSS selector: %q is out of place", rune(b))
		default:
			c.i++
		}
	}
	return c.s[from:c.i], nil
}

// escape reads a backslash escape: up to six hex digits and one space, or
// one character.
func (c *scanner) escape() {
	c.i++
	n := 0
	for n < 6 && c.i < len(c.s) && isHex(c.s[c.i]) {
		c.i++
		n++
	}
	switch {
	case n == 0 && c.i < len(c.s):
		c.i++
	case n > 0 && strings.HasPrefix(c.s[c.i:], "\r\n"):
		c.i += 2
	case n > 0 && c.i < len(c.s) && strings.IndexByte(cssSpace, c.s[c.i]) >= 0:
		c.i++
	}
}

func isHex(b byte) bool {
	return b >= '0' && b <= '9' || b >= 'a' && b <= 'f' || b >= 'A' && b <= 'F'
}

// quoted reads a string in quotes.
func (c *scanner) quoted() error {
	q := c.s[c.i]
	c.i++
	for c.i < len(c.s) {
		switch c.s[c.i] {
		case q:
			c.i++
			return nil
		case '\\':
			c.escape()
		default:
			c.i++
		}
	}
	return errors.New("not a CSS selector: a quote is not closed")
}

// attribute reads [name], [name="value"] and the like.
func (c *scanner) attribute() error {
	c.i++
	for c.i < len(c.s) {
		switch b := c.s[c.i]; {
		case b == ']':
			c.i++
			return nil
		case b == '"' || b == '\'':
			if err := c.quoted(); err != nil {
				return err
			}
		case b == '\\':
			c.escape()
		case b == '#':
			return errors.New("[name#=…], a regular expression, is not supported; use ^=, $= or *=")
		case b == '/' || b == '[' || b == '(' || b == ')':
			return fmt.Errorf("not a CSS selector: put an attribute's value in quotes, since it has %q", rune(b))
		default:
			c.i++
		}
	}
	return errors.New("not a CSS selector: a [ is not closed")
}

// cheap are the pseudo-classes :has() and :haschild() may hold: they look
// at the element alone. One that counts siblings or reads text would do it
// for everything under each element, with no point to stop at.
var cheap = map[string]bool{"checked": true, "empty": true, "input": true, "link": true}

// pseudo reads a pseudo-class with its argument, inside the pseudo-class
// in, if any.
func (c *scanner) pseudo(in string) error {
	from := c.i
	for c.i < len(c.s) && c.s[c.i] == ':' {
		c.i++
	}
	start := c.i
	for c.i < len(c.s) && (c.s[c.i] == '-' || c.s[c.i]|0x20 >= 'a' && c.s[c.i]|0x20 <= 'z') {
		c.i++
	}
	name := strings.ToLower(c.s[start:c.i])
	if name == "" || c.i < len(c.s) && c.s[c.i] == '\\' {
		return errors.New("not a CSS selector: a pseudo-class's name is written out in letters, as :first-child")
	}
	if start-from > 1 {
		return fmt.Errorf("::%s, a pseudo-element, is not part of a page's HTML; take it out", name)
	}
	relative := name == "not" || name == "has" || name == "haschild"
	switch {
	case name == "matches" || name == "matchesown":
		return fmt.Errorf(":%s(), a regular expression, is not supported; use :contains(\"…\")", name)
	case in != "" && relative:
		return fmt.Errorf(":%s() can't stand inside :%s()", name, in)
	case (in == "has" || in == "haschild") && !cheap[name]:
		return fmt.Errorf(":%s can't stand inside :%s(); use tags, classes, ids and attributes there", name, in)
	}
	if c.i >= len(c.s) || c.s[c.i] != '(' {
		return nil
	}
	c.i++
	if relative {
		if _, err := c.group(name); err != nil {
			return err
		}
	} else {
	arg:
		for c.i < len(c.s) {
			switch b := c.s[c.i]; {
			case b == ')':
				break arg
			case b == '"' || b == '\'':
				if err := c.quoted(); err != nil {
					return err
				}
			case b == '\\':
				c.escape()
			case b == '/' || b == '(':
				return fmt.Errorf("not a CSS selector: put the text of :%s() in quotes", name)
			default:
				c.i++
			}
		}
	}
	if c.i >= len(c.s) {
		return fmt.Errorf("not a CSS selector: the ( of :%s is not closed", name)
	}
	c.i++
	return nil
}

// Find returns the elements of doc that s matches, in the page's order. An
// element inside a match is not one of its own, so no text is given twice.
func (s *Selector) Find(ctx context.Context, doc *html.Node) ([]*html.Node, error) {
	stop := time.Now().Add(selectorTime)
	var out []*html.Node
	// walk matches n's children. above are the parts n's ancestors and n
	// match, parent those n matches.
	var walk func(n *html.Node, above, parent uint64) error
	walk = func(n *html.Node, above, parent uint64) error {
		var prev, before uint64 // of the element right before, and of all before
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if c.Type != html.ElementNode {
				continue
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if time.Now().After(stop) {
				return ErrSelectorTime
			}
			var got uint64
			for i, p := range s.parts {
				from := uint64(1)
				if i > 0 {
					from <<= i - 1
				}
				ok := true
				switch p.comb {
				case ' ':
					ok = above&from != 0
				case '>':
					ok = parent&from != 0
				case '+':
					ok = prev&from != 0
				case '~':
					ok = before&from != 0
				}
				if ok && p.match.Match(c) {
					got |= 1 << i
				}
			}
			if got&s.last != 0 {
				out = append(out, c)
			} else if err := walk(c, above|got, got); err != nil {
				return err
			}
			prev = got
			before |= got
		}
		return nil
	}
	if err := walk(doc, 0, 0); err != nil {
		return nil, err
	}
	return slices.Clip(out), nil
}
