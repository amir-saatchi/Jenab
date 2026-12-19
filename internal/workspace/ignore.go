package workspace

import (
	"bufio"
	"bytes"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

// rule is one line of a .gitignore file, or of the blocked list, which
// uses the same syntax (SPEC 8.5).
type rule struct {
	re      *regexp.Regexp // matches the path relative to the rule's folder
	negate  bool           // "!": the line includes what earlier lines left out
	dirOnly bool           // a trailing "/": the line matches folders only
}

// match reports whether r matches rel, a slash path relative to the
// rule's folder.
func (r rule) match(rel string, dir bool) bool {
	if r.dirOnly && !dir {
		return false
	}
	return r.re.MatchString(rel)
}

// rules are the lines of one file, in their order: the last line that
// matches decides.
type rules []rule

// parseRules reads gitignore syntax: blank lines and lines starting with
// # are skipped; "!" negates; a trailing "/" matches folders only; a
// pattern with a slash before its end is anchored to the file's folder,
// one without matches a name at any depth below it; * and ? don't match a
// slash, ** matches any number of folders, [...] is a class, and a
// backslash quotes the next character. Trailing spaces are dropped unless
// quoted. With fold, matching ignores case. A line that can't be made
// into a pattern is an error with its line number when strict, and is
// skipped otherwise, as git skips it.
func parseRules(data []byte, fold, strict bool) (rules, error) {
	var out rules
	data = bytes.TrimPrefix(data, []byte("\ufeff"))
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 4096), maxIgnoreBytes)
	n := 0
	for sc.Scan() {
		n++
		r, ok, err := parseRule(sc.Text(), fold)
		if err != nil && strict {
			return nil, fmt.Errorf("line %d: %w", n, err)
		}
		if ok {
			out = append(out, r)
		}
	}
	return out, sc.Err()
}

// parseRule parses one line; ok is false for a blank line or a comment.
func parseRule(line string, fold bool) (rule, bool, error) {
	line = strings.TrimSuffix(line, "\r")
	if line == "" || line[0] == '#' {
		return rule{}, false, nil
	}
	line = trimTrailingSpaces(line)
	if line == "" {
		return rule{}, false, nil
	}
	var r rule
	if line[0] == '!' {
		r.negate, line = true, line[1:]
	}
	if strings.HasSuffix(line, "/") && !strings.HasSuffix(line, `\/`) {
		r.dirOnly, line = true, strings.TrimRight(line, "/")
	}
	if line == "" {
		return rule{}, false, nil
	}
	anchored := strings.Contains(line, "/")
	line = strings.TrimPrefix(line, "/")
	var b strings.Builder
	if fold {
		b.WriteString("(?i)")
	}
	b.WriteString("^")
	if !anchored {
		b.WriteString("(?:.*/)?")
	}
	g, err := globRE(line)
	if err != nil {
		return rule{}, false, fmt.Errorf("pattern %q: %w", line, err)
	}
	b.WriteString(g)
	b.WriteString("$")
	re, err := regexp.Compile(b.String())
	if err != nil {
		return rule{}, false, fmt.Errorf("pattern %q: %w", line, err)
	}
	r.re = re
	return r, true, nil
}

// trimTrailingSpaces drops the spaces at the end of line, but for one a
// backslash quotes.
func trimTrailingSpaces(line string) string {
	for strings.HasSuffix(line, " ") {
		rest := line[:len(line)-1]
		if strings.HasSuffix(rest, `\`) && !strings.HasSuffix(rest, `\\`) {
			return line
		}
		line = rest
	}
	return line
}

// globRE turns a slash pattern into a regular expression, without the
// anchors: ** as a whole segment matches any number of folders, *, ? and
// classes stay within one segment.
func globRE(p string) (string, error) {
	segs := strings.Split(p, "/")
	var b strings.Builder
	for i, s := range segs {
		last := i == len(segs)-1
		if s == "**" {
			if last {
				b.WriteString(".*")
			} else {
				b.WriteString("(?:.*/)?")
			}
			continue
		}
		re, err := segmentRE(s)
		if err != nil {
			return "", err
		}
		b.WriteString(re)
		if !last {
			b.WriteString("/")
		}
	}
	return b.String(), nil
}

// segmentRE is one segment of a glob as a regular expression.
func segmentRE(s string) (string, error) {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		case '*':
			for i+1 < len(s) && s[i+1] == '*' {
				i++
			}
			b.WriteString("[^/]*")
		case '?':
			b.WriteString("[^/]")
		case '\\':
			if i+1 < len(s) {
				i++
				b.WriteString(quoteByte(s, &i))
			} else {
				b.WriteString(`\\`)
			}
		case '[':
			class, n, ok, err := classRE(s[i:])
			switch {
			case err != nil:
				return "", err
			case ok:
				b.WriteString(class)
				i += n - 1
			default:
				b.WriteString(`\[`)
			}
		default:
			b.WriteString(quoteByte(s, &i))
		}
	}
	return b.String(), nil
}

// quoteByte quotes the character starting at s[*i], a whole UTF-8
// sequence, and moves *i to its last byte.
func quoteByte(s string, i *int) string {
	j := *i + 1
	for j < len(s) && s[j]&0xC0 == 0x80 {
		j++
	}
	q := regexp.QuoteMeta(s[*i:j])
	*i = j - 1
	return q
}

// span is a range of characters in a class, both ends included.
type span struct{ lo, hi rune }

// posixClasses are the [:name:] classes git knows, in ASCII as Go's
// regexp has them.
var posixClasses = map[string][]span{
	"alnum":  {{'0', '9'}, {'A', 'Z'}, {'a', 'z'}},
	"alpha":  {{'A', 'Z'}, {'a', 'z'}},
	"blank":  {{'\t', '\t'}, {' ', ' '}},
	"cntrl":  {{0, 0x1F}, {0x7F, 0x7F}},
	"digit":  {{'0', '9'}},
	"graph":  {{'!', '~'}},
	"lower":  {{'a', 'z'}},
	"print":  {{' ', '~'}},
	"punct":  {{'!', '/'}, {':', '@'}, {'[', '`'}, {'{', '~'}},
	"space":  {{'\t', '\r'}, {' ', ' '}},
	"upper":  {{'A', 'Z'}},
	"xdigit": {{'0', '9'}, {'A', 'F'}, {'a', 'f'}},
}

// classRE reads a [...] class at the start of s, as git reads one: ! or
// ^ first negates, ] first is a member, a-z is a range, [:alpha:] and the
// other POSIX classes, and a backslash makes the next character a member
// as it is, so [\d] is the letter d. Like every glob character, a class
// never matches a slash. ok is false when the class isn't closed, so the
// [ is literal; a range that runs backwards or an unknown [:name:] is an
// error, which in a .gitignore file skips the line, as git matches nothing
// with it.
func classRE(s string) (string, int, bool, error) {
	i := 1
	neg := false
	if i < len(s) && (s[i] == '!' || s[i] == '^') {
		neg, i = true, i+1
	}
	var spans []span
	for first := true; i < len(s); first = false {
		if s[i] == ']' && !first {
			return classOf(spans, neg), i + 1, true, nil
		}
		if strings.HasPrefix(s[i:], "[:") {
			if end := strings.Index(s[i+2:], ":]"); end >= 0 {
				name := s[i+2 : i+2+end]
				set, ok := posixClasses[name]
				if !ok {
					return "", 0, false, fmt.Errorf("[:%s:] is not a character class", name)
				}
				spans = append(spans, set...)
				i += end + 4
				continue
			}
		}
		lo, n := member(s[i:])
		i += n
		hi := lo
		if i+1 < len(s) && s[i] == '-' && s[i+1] != ']' {
			hi, n = member(s[i+1:])
			i += 1 + n
		}
		if hi < lo {
			return "", 0, false, fmt.Errorf("the range %c-%c runs backwards", lo, hi)
		}
		spans = append(spans, span{lo, hi})
	}
	return "", 0, false, nil
}

// member is the class member at the start of s, a backslash making the
// character after it plain, and how many bytes it takes.
func member(s string) (rune, int) {
	if s[0] == '\\' && len(s) > 1 {
		c, n := utf8.DecodeRuneInString(s[1:])
		return c, 1 + n
	}
	c, n := utf8.DecodeRuneInString(s)
	return c, n
}

// classOf writes spans as a regular expression class without the slash.
func classOf(spans []span, neg bool) string {
	var b strings.Builder
	for _, x := range spans {
		for _, y := range []span{{x.lo, min(x.hi, '/'-1)}, {max(x.lo, '/'+1), x.hi}} {
			if y.lo > y.hi {
				continue
			}
			fmt.Fprintf(&b, `\x{%X}`, y.lo)
			if y.hi > y.lo {
				fmt.Fprintf(&b, `-\x{%X}`, y.hi)
			}
		}
	}
	switch {
	case neg:
		return "[^/" + b.String() + "]"
	case b.Len() == 0:
		return `[^\x00-\x{10FFFF}]` // only a slash: nothing matches
	}
	return "[" + b.String() + "]"
}

// maxIgnoreBytes is the largest .gitignore file read; a larger one is
// read to there.
const maxIgnoreBytes = 1 << 20
