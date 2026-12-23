// Package webpage takes the title, the text and the links out of a page's
// HTML (SPEC 3.7, 6.5). It only computes: it opens no connection, file or
// database.
//
// The HTML parser, the readability library and the Markdown converter can't
// be stopped, and a small page made for it takes them minutes or gigabytes.
// So nothing in the app calls Read but the page workers (internal/pageworker).
package webpage

import (
	"bytes"
	"context"
	"errors"
	"net/url"

	"golang.org/x/net/html"

	"github.com/amir-saatchi/jenab/internal/webcheck"
)

// ErrHTML is a page the HTML parser gives up on: it allows 512 elements
// inside each other.
var ErrHTML = errors.New("web: the page's HTML can't be read; its elements may be nested too deep")

// Link is a link of a page.
type Link struct {
	Text string
	URL  string // http or https, absolute
}

// Extract is what Read takes out of a page.
type Extract struct {
	Title string
	// Text is the main content as Markdown; with a selector, the text of
	// what it matched, each match from a line of its own.
	Text  string
	Links []Link // those in Text's part of the page, at most MaxLinks
	// Matches is how many elements the selector matched.
	Matches int
	// NeedsJavaScript is set for a page with almost no text without
	// JavaScript, which v1 doesn't run (SPEC 3.7); not with a selector.
	NeedsJavaScript bool
}

// Request is a page and what to take from it.
type Request struct {
	Page []byte // UTF-8
	// URL is the page's address, which its links are relative to. An empty
	// one is an address that isn't known: only links written out whole are
	// kept.
	URL *url.URL
	// Selector takes what it matches; nil takes the main content.
	Selector *webcheck.Selector
	// Links asks for the main content's links; a selector's always come.
	Links bool
}

// Read takes the main content of a page, or what a selector matches.
func Read(r Request) (Extract, error) {
	doc, err := html.Parse(bytes.NewReader(r.Page))
	if err != nil {
		// Its own error isn't kept: nothing of the page may be in one.
		return Extract{}, ErrHTML
	}
	base := baseURL(doc, r.URL)
	if r.Selector == nil {
		if !r.Links {
			base = nil
		}
		title, text, links, err := readableNode(doc, r.URL, base)
		if err != nil {
			return Extract{}, err
		}
		return Extract{Title: title, Text: text, Links: links, NeedsJavaScript: almostNoText(text)}, nil
	}
	found, err := r.Selector.Find(context.Background(), doc)
	if err != nil {
		return Extract{}, err
	}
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
}
