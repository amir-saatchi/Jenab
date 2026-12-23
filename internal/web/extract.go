package web

import (
	"bytes"
	"context"
	"fmt"
	"net/url"
	"unicode/utf8"

	"github.com/amir-saatchi/jenab/internal/pageworker"
	"github.com/amir-saatchi/jenab/internal/webpage"
)

// A page's HTML is read in a process of its own (internal/pageworker), never
// here: these are the names of what it gives.
type (
	Link    = webpage.Link
	Extract = webpage.Extract
	// PageLimitError is a page that reached the time or memory limit of its
	// worker, which it would again.
	PageLimitError = pageworker.LimitError
	// PageWaitError is a page whose caller stopped, or ran out of time,
	// after it had to wait for a worker.
	PageWaitError = pageworker.WaitError
)

// Errors of a page that arrived but can't be read. Trying again gives the
// same.
var (
	ErrPageHTML  = webpage.ErrHTML
	ErrPageRead  = pageworker.ErrPage
	ErrPageLarge = pageworker.ErrTooLarge
)

// ErrPageReader is this computer failing to start the reader, which may work
// the next time.
var ErrPageReader = pageworker.ErrStart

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
	return pageworker.Read(ctx, webpage.Request{Page: p.text, URL: p.url, Selector: sel, Links: true})
}

// ExtractHTML is ExtractPage for HTML that a step has already. Without an
// address, only links written out whole are kept.
func ExtractHTML(ctx context.Context, src string, sel *Selector) (Extract, error) {
	if len(src) > MaxBody {
		return Extract{}, &TooLargeError{Max: MaxBody}
	}
	page := bytes.ToValidUTF8([]byte(src), []byte(string(utf8.RuneError)))
	return pageworker.Read(ctx, webpage.Request{Page: page, URL: &url.URL{}, Selector: sel, Links: true})
}
