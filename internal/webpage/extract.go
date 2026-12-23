package webpage

import (
	"net/url"
	"strings"
	"unicode"

	"golang.org/x/net/html"
)

// Bounds for the links of a page.
const (
	MaxLinks    = 1000
	MaxLinkURL  = 4096 // bytes; a search result's and a feed item's too
	maxLinkText = 300  // characters
	// MaxBase is the longest address links are resolved against: each
	// relative link takes a copy of it, and a redirect can make a page's
	// address a megabyte long.
	MaxBase = 2048 // bytes
	// maxAddresses bounds what readable's Markdown grows by when a page's
	// relative addresses are written out whole.
	maxAddresses = 16 << 20 // bytes
)

// minText is the text length below which an HTML page needs JavaScript.
const minText = 200

func almostNoText(s string) bool { return len([]rune(strings.TrimSpace(s))) < minText }

// first returns the first element under n that ok accepts.
func first(n *html.Node, ok func(*html.Node) bool) *html.Node {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type != html.ElementNode {
			continue
		}
		if ok(c) {
			return c
		}
		if f := first(c, ok); f != nil {
			return f
		}
	}
	return nil
}

// baseURL is what doc's links are relative to: its first <base href>, or
// its own address u.
func baseURL(doc *html.Node, u *url.URL) *url.URL {
	u = LinkBase(u)
	b := first(doc, func(n *html.Node) bool { return n.Data == "base" && attr(n, "href") != "" })
	if b == nil {
		return u
	}
	if s := Absolute(u, attr(b, "href")); s != "" {
		if v, err := url.Parse(s); err == nil {
			return LinkBase(v)
		}
	}
	return u
}

// docTitle is doc's <title>, not one inside an SVG.
func docTitle(doc *html.Node) string {
	t := first(doc, func(n *html.Node) bool { return n.Data == "title" && n.Namespace == "" })
	if t == nil {
		return ""
	}
	var w lineWriter
	w.node(t)
	return cleanTitle(w.String())
}

// linkSet collects links, each address once, with the first text that
// isn't empty: a picture often links where the headline under it does.
type linkSet struct {
	base  *url.URL
	links []Link
	at    map[string]int // address → its place in links
}

// add takes the links at and under n, up to MaxLinks in all: a selector's
// matches may themselves be links, so the limit is checked for n too.
func (l *linkSet) add(n *html.Node) {
	if len(l.links) >= MaxLinks {
		return
	}
	if n.Type == html.ElementNode && n.Data == "a" {
		l.link(n)
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		l.add(c)
	}
}

func (l *linkSet) link(a *html.Node) {
	href := strings.TrimSpace(attr(a, "href"))
	if href == "" || len(href) > MaxLinkURL || href[0] == '#' {
		return
	}
	u := Absolute(l.base, href)
	if u == "" {
		return
	}
	i, seen := l.at[u]
	if seen && l.links[i].Text != "" {
		return
	}
	w := lineWriter{limit: 8 * maxLinkText}
	w.node(a)
	text := cleanLine(w.String(), maxLinkText)
	if seen {
		l.links[i].Text = text
		return
	}
	if l.at == nil {
		l.at = map[string]int{}
	}
	l.at[u] = len(l.links)
	l.links = append(l.links, Link{Text: text, URL: u})
}

// cleanLine is s on one line, at most max characters. Unlike cleanText it
// reads no HTML: s is text already.
func cleanLine(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > max {
		s = strings.TrimSpace(string(r[:max-1])) + "…"
	}
	return s
}

// rawText are the elements whose content isn't text to read. A selector
// that names one gets its content as it is, such as the JSON of
// script[type="application/ld+json"].
var rawText = map[string]bool{"script": true, "style": true, "noscript": true, "template": true}

// blocks are the elements that start and end a line.
var blocks = map[string]bool{
	"address": true, "article": true, "aside": true, "blockquote": true, "body": true, "caption": true, "dd": true, "details": true,
	"dialog": true, "div": true, "dl": true, "dt": true, "fieldset": true, "figcaption": true, "figure": true, "footer": true,
	"form": true, "h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true, "header": true, "hgroup": true,
	"hr": true, "legend": true, "li": true, "main": true, "menu": true, "nav": true, "ol": true, "option": true, "p": true,
	"pre": true, "search": true, "section": true, "summary": true, "table": true, "tr": true, "ul": true,
}

// lineWriter writes the text of a page: whitespace made single spaces, a
// new line around a block, no empty lines.
type lineWriter struct {
	b     strings.Builder
	gap   byte // what goes before the next word: 0, ' ' or '\n'
	limit int  // stop after about this many bytes, or nodes; 0 is no limit
	nodes int
}

func (w *lineWriter) String() string { return w.b.String() }

func (w *lineWriter) full() bool { return w.limit > 0 && max(w.b.Len(), w.nodes) >= w.limit }

func (w *lineWriter) line() { w.gap = '\n' }

func (w *lineWriter) space() {
	if w.gap == 0 {
		w.gap = ' '
	}
}

func (w *lineWriter) text(s string) {
	for s != "" && !w.full() {
		i := strings.IndexFunc(s, unicode.IsSpace)
		if i != 0 {
			if w.gap != 0 && w.b.Len() > 0 {
				w.b.WriteByte(w.gap)
			}
			w.gap = 0
		}
		if i < 0 {
			w.b.WriteString(s)
			return
		}
		w.b.WriteString(s[:i])
		w.space()
		s = strings.TrimLeftFunc(s[i:], unicode.IsSpace)
	}
}

func (w *lineWriter) node(n *html.Node) {
	w.nodes++
	switch {
	case w.full():
		return
	case n.Type == html.TextNode:
		w.text(n.Data)
		return
	case n.Type == html.ElementNode && rawText[n.Data]:
		return
	}
	block := n.Type == html.ElementNode && blocks[n.Data]
	cell := n.Type == html.ElementNode && (n.Data == "td" || n.Data == "th")
	switch {
	case block || n.Type == html.ElementNode && n.Data == "br":
		w.line()
	case cell:
		w.space()
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		w.node(c)
	}
	switch {
	case block:
		w.line()
	case cell:
		w.space()
	}
}

// raw writes the text under n as it is.
func (w *lineWriter) raw(n *html.Node) {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	s := strings.TrimSpace(b.String())
	if s == "" {
		return
	}
	if w.b.Len() > 0 {
		w.b.WriteByte('\n')
	}
	w.b.WriteString(s)
	w.line()
}
