package pageworker

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"net/url"

	"github.com/amir-saatchi/jenab/internal/webcheck"
	"github.com/amir-saatchi/jenab/internal/webpage"
)

// The pipe protocol. The app writes one request to the worker's stdin and
// reads one answer from its stdout, then the next. Each is a 4-byte
// little-endian length and that many bytes; neither side reads one over its
// maximum, so a worker that misbehaves can't make the app allocate more.
//
//	request: links, URL, selector, the page to the end
//	answer:  code, and for a page that was read: title, text, matches,
//	         needs JavaScript, links (text, URL)…
//
// Numbers are uvarints, and texts a uvarint length and the bytes.

const (
	// maxRequest is far over a page of web.MaxBody in UTF-8, with its
	// address.
	maxRequest = 32 << 20
	// maxAnswer has room for the text of a page of web.MaxBody and for what
	// webpage lets its links, addresses and tables add.
	maxAnswer = 32 << 20
)

// What a worker answers. A worker that gives anything but ansRead is
// replaced.
const (
	ansReady    byte = iota // the first answer of a new worker
	ansRead                 // the page was read
	ansHTML                 // webpage.ErrHTML
	ansSelector             // webcheck.ErrSelectorTime
	ansTooLarge             // ErrTooLarge
	ansFailed               // ErrPage: anything else, a panic too
)

var errBroken = errors.New("pageworker: a broken frame")

func readFrame(r *bufio.Reader, most uint32) ([]byte, error) {
	var h [4]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return nil, err
	}
	n := binary.LittleEndian.Uint32(h[:])
	if n > most {
		return nil, fmt.Errorf("%w: %d bytes, at most %d are allowed", errBroken, n, most)
	}
	b := make([]byte, n)
	_, err := io.ReadFull(r, b)
	return b, err
}

func appendText(b []byte, s string) []byte {
	return append(binary.AppendUvarint(b, uint64(len(s))), s...)
}

func boolByte(b bool) byte {
	if b {
		return 1
	}
	return 0
}

// requestHead is what goes before the page itself, which is written on its
// own so it isn't copied.
func requestHead(r webpage.Request) ([]byte, error) {
	b := append(make([]byte, 4, 256), boolByte(r.Links))
	b = appendText(b, r.URL.String())
	sel := ""
	if r.Selector != nil {
		sel = r.Selector.String()
	}
	b = appendText(b, sel)
	n := len(b) - 4 + len(r.Page)
	if n > maxRequest {
		return nil, fmt.Errorf("web: the page is larger than %d MB", maxRequest>>20)
	}
	binary.LittleEndian.PutUint32(b, uint32(n))
	return b, nil
}

func decodeRequest(b []byte) (webpage.Request, error) {
	d := dec{b: b}
	r := webpage.Request{Links: d.byte() == 1}
	addr, sel := d.text(), d.text()
	if d.bad {
		return r, errBroken
	}
	r.Page = d.b
	var err error
	if r.URL, err = url.Parse(addr); err != nil {
		return r, errBroken
	}
	if sel != "" {
		if r.Selector, err = webcheck.ParseSelector(sel); err != nil {
			return r, errBroken
		}
	}
	return r, nil
}

// encodeAnswer writes x, or the code of err.
func encodeAnswer(x webpage.Extract, err error) []byte {
	code := ansRead
	size := len(x.Title) + len(x.Text) + 64
	for _, l := range x.Links {
		size += len(l.Text) + len(l.URL) + 8
	}
	switch {
	case errors.Is(err, webpage.ErrHTML):
		code = ansHTML
	case errors.Is(err, webcheck.ErrSelectorTime):
		code = ansSelector
	case err != nil:
		code = ansFailed
	case size > maxAnswer:
		code = ansTooLarge
	}
	if code != ansRead {
		return []byte{1, 0, 0, 0, code}
	}
	b := append(make([]byte, 4, 4+size), code)
	b = appendText(b, x.Title)
	b = appendText(b, x.Text)
	b = binary.AppendUvarint(b, uint64(x.Matches))
	b = append(b, boolByte(x.NeedsJavaScript))
	b = binary.AppendUvarint(b, uint64(len(x.Links)))
	for _, l := range x.Links {
		b = appendText(b, l.Text)
		b = appendText(b, l.URL)
	}
	binary.LittleEndian.PutUint32(b, uint32(len(b)-4))
	return b
}

// decodeAnswer reads a worker's answer. Its error is one of those the codes
// stand for, or errBroken for what no worker sends.
func decodeAnswer(b []byte) (webpage.Extract, error) {
	var x webpage.Extract
	d := dec{b: b}
	switch code := d.byte(); code {
	case ansRead:
	case ansHTML:
		return x, webpage.ErrHTML
	case ansSelector:
		return x, webcheck.ErrSelectorTime
	case ansTooLarge:
		return x, ErrTooLarge
	case ansFailed:
		return x, ErrPage
	default:
		return x, errBroken
	}
	x.Title, x.Text = d.text(), d.text()
	x.Matches = int(min(d.uvarint(), math.MaxInt32))
	x.NeedsJavaScript = d.byte() == 1
	n := d.uvarint()
	if n > webpage.MaxLinks {
		return webpage.Extract{}, errBroken
	}
	for range n {
		x.Links = append(x.Links, webpage.Link{Text: d.text(), URL: d.text()})
	}
	if d.bad || len(d.b) > 0 {
		return webpage.Extract{}, errBroken
	}
	return x, nil
}

// dec reads a frame. Once something isn't there, bad is set and every read
// gives the zero value.
type dec struct {
	b   []byte
	bad bool
}

func (d *dec) byte() byte {
	if len(d.b) == 0 {
		d.bad = true
		return 0
	}
	c := d.b[0]
	d.b = d.b[1:]
	return c
}

func (d *dec) uvarint() uint64 {
	v, n := binary.Uvarint(d.b)
	if n <= 0 {
		d.bad, d.b = true, nil
		return 0
	}
	d.b = d.b[n:]
	return v
}

func (d *dec) text() string {
	n := d.uvarint()
	if n > uint64(len(d.b)) {
		d.bad, d.b = true, nil
		return ""
	}
	s := string(d.b[:n])
	d.b = d.b[n:]
	return s
}
