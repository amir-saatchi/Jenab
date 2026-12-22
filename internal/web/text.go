package web

import (
	"html"
	"regexp"
	"slices"
	"strings"
	"time"

	xhtml "golang.org/x/net/html"
)

// Lengths of the texts a result keeps, in characters.
const (
	maxResultTitle = 300
	maxSnippet     = 500
)

// cleanText is s as plain text: HTML tags taken out (the text of script
// and style too), entities decoded, whitespace made single spaces, and at
// most max characters, with "…" where it was cut.
func cleanText(s string, max int) string {
	if strings.ContainsAny(s, "<&") {
		s = htmlText(s)
	}
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > max {
		s = strings.TrimSpace(string(r[:max-1])) + "…"
	}
	return s
}

// htmlText is the text of an HTML fragment. A feed's summary is sometimes
// HTML escaped once more than it should be ("&lt;p&gt;…"), so when the
// fragment has no tags and its text looks like HTML, that is read as HTML
// too. When it isn't clear, the text stays: "the &lt;script&gt; tag" is
// about a tag.
func htmlText(s string) string {
	out, tags := htmlPass(s)
	if !tags && looksLikeHTML(out) {
		out, _ = htmlPass(textIfUnclosed(out))
	}
	return out
}

// htmlTag is a tag: its slash if it ends an element, its name and its
// attributes.
var htmlTag = regexp.MustCompile(`<(/?)([A-Za-z][A-Za-z0-9-]*)(\s[^<>]*)?/?>`)

// looksLikeHTML reports whether text is itself HTML, not text that names a
// tag or compares numbers: it starts with a comment or with a tag that has
// an attribute, starts with <p>, <br>, <hr> or <img> right before its
// text, or has an element with both its tags. For script and style, whose
// text would be lost, only an element at the start counts.
func looksLikeHTML(s string) bool {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "<!--") && strings.Contains(s, "-->") {
		return true
	}
	opened := map[string]bool{}
	for _, m := range htmlTag.FindAllStringSubmatchIndex(s, -1) {
		name := strings.ToLower(s[m[4]:m[5]])
		if m[2] != m[3] {
			if opened[name] {
				return true
			}
			continue
		}
		// Right before text: "<p>One", not "<p> is a tag".
		tight := m[1] < len(s) && s[m[1]] != ' '
		if m[0] == 0 {
			switch {
			case m[6] >= 0 && strings.Contains(s[m[6]:m[7]], "="):
				return true
			case tight && (name == "p" || name == "br" || name == "hr" || name == "img"):
				return true
			}
		}
		if (name != "script" && name != "style") || m[0] == 0 && tight {
			opened[name] = true
		}
	}
	return false
}

var (
	scriptOrStyle = regexp.MustCompile(`(?i)<(/?)(script|style)[\s/>]`)
	commentMark   = regexp.MustCompile(`<!--|-->`)
)

// textIfUnclosed escapes each <script>, <style> and <!-- in s that nothing
// ends, so they are read as text: as HTML they would take everything after
// them away.
func textIfUnclosed(s string) string {
	var starts []int // to escape, in no order
	open := map[string][]int{}
	mark := func(name string, at int, end bool) {
		if end {
			delete(open, name)
		} else {
			open[name] = append(open[name], at)
		}
	}
	for _, m := range scriptOrStyle.FindAllStringSubmatchIndex(s, -1) {
		mark(strings.ToLower(s[m[4]:m[5]]), m[0], m[2] != m[3])
	}
	for _, m := range commentMark.FindAllStringIndex(s, -1) {
		mark("!--", m[0], s[m[0]] == '-')
	}
	for _, at := range open {
		starts = append(starts, at...)
	}
	slices.Sort(starts)
	var b strings.Builder
	last := 0
	for _, at := range starts {
		b.WriteString(s[last:at] + "&lt;")
		last = at + 1
	}
	return b.String() + s[last:]
}

// breaksText reports whether an HTML element separates the text around it.
func breaksText(name string) bool {
	switch name {
	case "br", "p", "div", "li", "td", "h1", "h2", "h3", "h4":
		return true
	}
	return false
}

// htmlPass takes the tags out of s and decodes its entities; tags is
// whether it had any tags or comments.
func htmlPass(s string) (text string, tags bool) {
	z := xhtml.NewTokenizer(strings.NewReader(s))
	var b strings.Builder
	skip := 0
	for {
		switch z.Next() {
		case xhtml.ErrorToken:
			out := b.String()
			if strings.Contains(out, "&") {
				out = html.UnescapeString(out)
			}
			return out, tags
		case xhtml.TextToken:
			if skip == 0 {
				b.Write(z.Text())
			}
		case xhtml.StartTagToken, xhtml.SelfClosingTagToken:
			tags = true
			name, _ := z.TagName()
			switch n := string(name); {
			case n == "script" || n == "style":
				skip++
			case breaksText(n):
				b.WriteByte(' ')
			}
		case xhtml.EndTagToken:
			tags = true
			name, _ := z.TagName()
			switch n := string(name); {
			case n == "script" || n == "style":
				skip = max(skip-1, 0)
			case breaksText(n):
				b.WriteByte(' ')
			}
		default:
			tags = true
		}
	}
}

// dateLayouts are the dates feeds and search services write: RFC 3339
// (Atom, APIs) and RFC 822 with its variants (RSS).
var dateLayouts = []string{
	time.RFC3339Nano, time.RFC3339,
	"2006-01-02T15:04:05Z0700", "2006-01-02T15:04:05", "2006-01-02T15:04Z07:00", "2006-01-02 15:04:05Z07:00", "2006-01-02 15:04:05",
	"Mon, 2 Jan 2006 15:04:05 -0700", "Mon, 2 Jan 2006 15:04:05 MST", "Mon, 2 Jan 2006 15:04 -0700", "Mon, 2 Jan 2006 15:04 MST",
	"2 Jan 2006 15:04:05 -0700", "2 Jan 2006 15:04:05 MST", "Mon, 2 Jan 06 15:04:05 -0700", "Mon, 2 Jan 06 15:04:05 MST",
	"Monday, 2 Jan 2006 15:04:05 MST", "Mon, 2 January 2006 15:04:05 -0700", "Mon, 2 January 2006 15:04:05 MST",
	"Mon Jan 2 15:04:05 2006", "Mon Jan 2 15:04:05 -0700 2006", "20060102T150405Z", "2006-01-02",
}

// zones are the zone names dates in feeds use, by their offsets. time.Parse
// gives a name the offset it has in the computer's own zone, if any, and
// else reads it as UTC; ParseDate replaces every name, so a date reads the
// same on every computer. IST is India's, the most common in feeds.
var zones = map[string]string{
	"UT": "+0000", "UTC": "+0000", "GMT": "+0000", "Z": "+0000",
	"EST": "-0500", "EDT": "-0400", "CST": "-0600", "CDT": "-0500", "MST": "-0700", "MDT": "-0600",
	"PST": "-0800", "PDT": "-0700", "AKST": "-0900", "AKDT": "-0800", "HST": "-1000",
	"WET": "+0000", "WEST": "+0100", "BST": "+0100", "CET": "+0100", "CEST": "+0200", "MET": "+0100", "MEST": "+0200",
	"EET": "+0200", "EEST": "+0300", "MSK": "+0300", "IST": "+0530", "PKT": "+0500", "SGT": "+0800", "HKT": "+0800",
	"JST": "+0900", "KST": "+0900", "AWST": "+0800", "ACST": "+0930", "AEST": "+1000", "AEDT": "+1100",
	"NZST": "+1200", "NZDT": "+1300",
}

// meridiem is AM or PM after a time's digits, in the forms people write:
// PM, pm, p.m., with or without a space.
var meridiem = regexp.MustCompile(`(:\d\d) ?([AaPp])\.?[Mm]\b\.?`)

// date12Layouts are the dates with a 12-hour time.
var date12Layouts = func() (out []string) {
	for _, d := range []string{"Mon, 2 Jan 2006", "2 Jan 2006", "Mon, 2 January 2006", "2 January 2006", "Jan 2, 2006", "January 2, 2006", "2006-01-02"} {
		for _, t := range []string{" 3:04 PM", " 3:04:05 PM"} {
			out = append(out, d+t, d+t+" -0700")
		}
	}
	return out
}()

// zoneName is a zone abbreviation at the end of a date.
var zoneName = regexp.MustCompile(`^[A-Za-z]{1,5}$`)

// ParseDate reads a date in the forms feeds and search services use; the
// zero time if none fits. The result is in UTC. A zone name ParseDate
// doesn't know is read as UTC, on every computer: the date is then off
// by some hours at most.
func ParseDate(s string) time.Time {
	s = strings.Join(strings.Fields(s), " ")
	if s == "" {
		return time.Time{}
	}
	layouts := dateLayouts
	if meridiem.MatchString(s) {
		// 12-hour times have layouts of their own: "PM" is not a zone.
		s = strings.NewReplacer(" aM", " AM", " pM", " PM").Replace(meridiem.ReplaceAllString(s, "$1 ${2}M"))
		layouts = date12Layouts
	}
	if i := strings.LastIndexByte(s, ' '); i > 0 && !strings.HasSuffix(s, " AM") && !strings.HasSuffix(s, " PM") && strings.Contains(s[:i], ":") && zoneName.MatchString(s[i+1:]) {
		off, ok := zones[strings.ToUpper(s[i+1:])]
		if !ok {
			off = "+0000"
		}
		s = s[:i+1] + off
	}
	for _, l := range layouts {
		if t, err := time.Parse(l, s); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}
