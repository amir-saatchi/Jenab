package web

import (
	"bytes"
	"context"
	"fmt"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/html"
)

// Bounds for the links of a page.
const (
	maxLinks    = 1000
	maxLinkURL  = 4096 // bytes; a search result's and a feed item's too
	maxLinkText = 300  // characters
	// maxBase is the longest address links are resolved against: each
	// relative link takes a copy of it, and a redirect can make a page's
	// address a megabyte long.
	maxBase = 2048 // bytes
	// maxAddresses bounds what readable's Markdown grows by when a page's
	// relative addresses are written out whole.
	maxAddresses = 16 << 20 // bytes
)

// Link is a link of a page.
type Link struct {
	Text string
	URL  string // http or https, absolute
}

// Extract is what ExtractPage and ExtractHTML take out of a page.
type Extract struct {
	Title string
	// Text is the main content as Markdown; with a selector, the text of
	// what it matched, each match from a line of its own.
	Text  string
	Links []Link // those in Text's part of the page, at most maxLinks
	// Matches is how many elements the selector matched.
	Matches int
	// NeedsJavaScript is set for a page with almost no text without
	// JavaScript, as in Page; not with a selector.
	NeedsJavaScript bool
}

// ExtractPage gets rawURL under the rules r and takes its main content, or
// what sel matches when it isn't nil (SPEC 6.5). A page over MaxBody is a
// *TooLargeError: a run has no one to tell that a part is missing.
func (c *Client) ExtractPage(ctx context.Context, rawURL string, sel *Selector, r Rules) (Extract, error) {
	p, err := c.page(ctx, rawURL, r)
	if err != nil {
		return Extract{}, err
	}
	if p.truncated {
		return Extract{}, &TooLargeError{Max: MaxBody}
	}
	if p.kind == plain {
		if sel != nil {
			return Extract{}, fmt.Errorf("%w: it is %s, and a selector needs HTML", ErrNotPage, p.mime)
		}
		return Extract{Text: string(p.text)}, nil
	}
	return extract(ctx, p.text, p.url, sel)
}

// ExtractHTML is ExtractPage for HTML that a step has already. Without an
// address, only links written out whole are kept.
func ExtractHTML(ctx context.Context, src string, sel *Selector) (Extract, error) {
	if len(src) > MaxBody {
		return Extract{}, &TooLargeError{Max: MaxBody}
	}
	return extract(ctx, bytes.ToValidUTF8([]byte(src), []byte(string(utf8.RuneError))), &url.URL{}, sel)
}

func extract(ctx context.Context, page []byte, u *url.URL, sel *Selector) (Extract, error) {
	if err := ctx.Err(); err != nil {
		return Extract{}, err
	}
	doc, err := parseHTML(page)
	if err != nil {
		return Extract{}, err
	}
	base := baseURL(doc, u)
	if sel == nil {
		return abandon(ctx, func() (Extract, error) {
			title, text, links, err := readableNode(doc, u, base)
			if err != nil {
				return Extract{}, err
			}
			return Extract{Title: title, Text: text, Links: links, NeedsJavaScript: almostNoText(text)}, nil
		})
	}
	found, err := sel.Find(ctx, doc)
	if err != nil {
		return Extract{}, err
	}
	return abandon(ctx, func() (Extract, error) {
		out := Extract{Title: docTitle(doc), Matches: len(found)}
		var w lineWriter
		l := linkSet{base: base}
		for _, n := range found {
			w.line()
			if rawText[n.Data] {
				w.raw(n)
			} else {
				w.node(n)
			}
			l.add(n)
		}
		out.Text, out.Links = w.String(), l.links
		return out, nil
	})
}

// abandon runs f, and returns as soon as ctx ends without waiting for it:
// the readability library can't be stopped, and a page made to be slow (5
// MB, nested 400 deep) takes it about half a minute. f then ends on its
// own.
func abandon[T any](ctx context.Context, f func() (T, error)) (T, error) {
	type result struct {
		v   T
		err error
	}
	done := make(chan result, 1)
	go func() {
		var r result
		defer func() {
			if p := recover(); p != nil {
				r.err = fmt.Errorf("web: reading the page: %v", p)
			}
			done <- r
		}()
		r.v, r.err = f()
	}()
	select {
	case r := <-done:
		return r.v, r.err
	case <-ctx.Done():
		var zero T
		return zero, ctx.Err()
	}
}

func parseHTML(page []byte) (*html.Node, error) {
	doc, err := html.Parse(bytes.NewReader(page))
	if err != nil {
		return nil, fmt.Errorf("web: reading the HTML: %w", err)
	}
	return doc, nil
}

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

// linkBase is u for resolving links: without its query, which only a link
// that is empty or a fragment takes, when it is longer than maxBase. One
// that is still longer gives an empty URL, so only links written out whole
// are kept.
func linkBase(u *url.URL) *url.URL {
	if len(u.String()) <= maxBase {
		return u
	}
	v := *u
	v.RawQuery, v.Fragment, v.RawFragment = "", "", ""
	if len(v.String()) <= maxBase {
		return &v
	}
	return &url.URL{}
}

// baseURL is what doc's links are relative to: its first <base href>, or
// its own address u.
func baseURL(doc *html.Node, u *url.URL) *url.URL {
	u = linkBase(u)
	b := first(doc, func(n *html.Node) bool { return n.Data == "base" && attr(n, "href") != "" })
	if b == nil {
		return u
	}
	if s := absolute(u, attr(b, "href")); s != "" {
		if v, err := url.Parse(s); err == nil {
			return linkBase(v)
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

// add takes the links at and under n, up to maxLinks in all: a selector's
// matches may themselves be links, so the limit is checked for n too.
func (l *linkSet) add(n *html.Node) {
	if len(l.links) >= maxLinks {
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
	if href == "" || len(href) > maxLinkURL || href[0] == '#' {
		return
	}
	u := absolute(l.base, href)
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
