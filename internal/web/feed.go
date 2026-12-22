package web

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/net/html/charset"
	"golang.org/x/text/encoding/unicode"
)

// Feed defaults (6.5).
const (
	DefaultFeedSince = 7 * 24 * time.Hour
	DefaultFeedLimit = 50
	MaxFeedLimit     = 200
	// maxFeedDepth is how deep a feed may nest elements. Real feeds, with
	// the HTML inside them, stay well under it; the decoder keeps every
	// open element, so a deep one would cost memory in proportion (P4-05
	// review).
	maxFeedDepth = 64
	// maxFeedItems is how many items of a feed are read, far more than any
	// result shows. Real feeds have tens or hundreds; MaxBody of empty
	// items would be some 750,000.
	maxFeedItems = 5000
)

// Feed is a fetched RSS or Atom feed.
type Feed struct {
	URL   string // after redirects
	Title string // the feed's own title; "" if it has none
	Items []FeedItem
	// Truncated: the feed has more than maxFeedItems items, and Items are
	// its first ones. Most feeds have the newest first; one with the oldest
	// first loses its newest, which a reader of the result must know.
	// Keeping the newest instead would take reading every item's date.
	Truncated bool
}

// FeedItem is one item of a feed.
type FeedItem struct {
	Title     string
	URL       string // "" when the item has no http or https link
	Summary   string
	Published time.Time // zero when the item has no date that reads
	Feed      string    // the feed's title, or its host when it has none
}

// ErrNotFeed is a document that isn't an RSS or Atom feed, such as a web
// page.
var ErrNotFeed = errors.New("web: not an RSS or Atom feed")

// Feed fetches the feed at rawURL under the rules r (6.7) and parses it.
func (c *Client) Feed(ctx context.Context, rawURL string, r Rules) (Feed, error) {
	h := http.Header{"Accept": {"application/rss+xml, application/atom+xml, application/rdf+xml;q=0.9, application/xml;q=0.9, text/xml;q=0.9, */*;q=0.5"}}
	resp, err := c.call(ctx, rawURL, h, nil, r)
	if err != nil {
		return Feed{}, err
	}
	if resp.Truncated {
		return Feed{}, fmt.Errorf("web: the feed %s is larger than %d MB", resp.URL, MaxBody>>20)
	}
	base, err := url.Parse(resp.URL)
	if err != nil {
		return Feed{}, err
	}
	return ParseFeed(resp.Body, resp.ContentType, base)
}

// ParseFeed reads an RSS 2.0, RSS 1.0 or Atom feed. The charset comes from
// the byte-order mark, then the Content-Type's charset, then the XML
// declaration (RFC 7303), and is UTF-8 without any; bytes that aren't
// valid in it become U+FFFD. Characters XML 1.0 doesn't allow, such as
// stray control bytes, are dropped, as are references to them. Links are
// made absolute against base.
func ParseFeed(body []byte, contentType string, base *url.URL) (Feed, error) {
	text, err := feedUTF8(body, contentType)
	if err != nil {
		return Feed{}, err
	}
	var d xmlFeed
	tokens := newFeedTokens(xmlChars(text))
	if err := xml.NewTokenDecoder(tokens).Decode(&d); err != nil {
		if errors.Is(err, errFeedDepth) {
			return Feed{}, err
		}
		if errors.Is(err, io.EOF) {
			return Feed{}, ErrNotFeed
		}
		return Feed{}, fmt.Errorf("%w (%v)", ErrNotFeed, err)
	}
	f := Feed{URL: base.String(), Truncated: tokens.full}
	switch strings.ToLower(d.XMLName.Local) {
	case "rss", "rdf":
		f.Title = cleanText(d.Channel.Title.text(), maxResultTitle)
		for _, it := range append(d.Channel.Items, d.Items...) {
			f.Items = append(f.Items, it.item(base))
		}
	case "feed":
		f.Title = cleanText(d.Title.text(), maxResultTitle)
		for _, e := range d.Entries {
			f.Items = append(f.Items, e.item(base))
		}
	default:
		return Feed{}, fmt.Errorf("%w (the document is <%s>)", ErrNotFeed, d.XMLName.Local)
	}
	name := f.Title
	if name == "" {
		name = Host(base)
	}
	for i := range f.Items {
		f.Items[i].Feed = name
	}
	return f, nil
}

var errFeedDepth = fmt.Errorf("web: the feed nests elements more than %d deep, which no RSS or Atom feed does", maxFeedDepth)

// feedTokens reads a feed's UTF-8 text as balanced tokens for the decoder,
// leniently, as feed readers do with the HTML some feeds hold unescaped:
//   - an HTML element without content, such as <br> or <img>, ends at once;
//   - a <p>, <li> or the like ends the one of the same name just before it;
//   - an end tag ends the elements still open inside its own, and one
//     without a start tag is dropped.
//
// So unclosed HTML doesn't add up over a feed. An element nested deeper
// than maxFeedDepth is errFeedDepth. After maxFeedItems items the feed ends:
// every open element is closed, and the rest isn't read. RawToken itself keeps no stack, so
// memory stays small for any feed.
type feedTokens struct {
	dec  *xml.Decoder
	open []xml.Name  // the open elements, at most maxFeedDepth
	next []xml.Token // tokens to give before reading on

	items int
	full  bool // an item past maxFeedItems was found
}

func newFeedTokens(text []byte) *feedTokens {
	dec := xml.NewDecoder(bytes.NewReader(text))
	dec.Strict = false
	dec.Entity = xml.HTMLEntity
	// The text is UTF-8 by now, whatever the declaration says.
	dec.CharsetReader = func(_ string, r io.Reader) (io.Reader, error) { return r, nil }
	return &feedTokens{dec: dec}
}

// voidElement reports whether n is an HTML element without content. <link>
// isn't one here: RSS's <link> holds the item's URL.
func voidElement(n xml.Name) bool {
	return n.Space == "" && !strings.EqualFold(n.Local, "link") &&
		slices.ContainsFunc(xml.HTMLAutoClose, func(s string) bool { return strings.EqualFold(s, n.Local) })
}

// endsItself reports whether n is an HTML element whose end tag may be
// left out before the next of its name.
func endsItself(n xml.Name) bool {
	switch strings.ToLower(n.Local) {
	case "p", "li", "dt", "dd", "tr", "td", "th", "option":
		return n.Space == ""
	}
	return false
}

// close ends the open elements from the i-th on, the inmost first.
func (f *feedTokens) close(i int) {
	for j := len(f.open) - 1; j >= i; j-- {
		f.next = append(f.next, xml.EndElement{Name: f.open[j]})
	}
	f.open = f.open[:i]
}

// isItem reports whether an element n opened now is one of the feed's
// items: <item> in RSS's channel or RDF's root, <entry> in Atom's root.
func (f *feedTokens) isItem(n xml.Name) bool {
	return (n.Local == "item" || n.Local == "entry") && (len(f.open) == 1 || len(f.open) == 2)
}

// Token is the next token, as xml.TokenReader has it.
func (f *feedTokens) Token() (xml.Token, error) {
	for {
		if len(f.next) > 0 {
			t := f.next[0]
			f.next = f.next[1:]
			return t, nil
		}
		if f.full {
			return nil, io.EOF
		}
		tok, err := f.dec.RawToken()
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if voidElement(t.Name) {
				f.next = append(f.next, xml.EndElement{Name: t.Name})
				return t, nil
			}
			if n := len(f.open); n > 0 && f.open[n-1] == t.Name && endsItself(t.Name) {
				f.next = append(f.next, t)
				return xml.EndElement{Name: t.Name}, nil
			}
			if len(f.open) == maxFeedDepth {
				return nil, errFeedDepth
			}
			if f.isItem(t.Name) {
				if f.items == maxFeedItems {
					f.full = true
					f.close(0)
					continue
				}
				f.items++
			}
			f.open = append(f.open, t.Name)
			return t, nil
		case xml.EndElement:
			i := len(f.open) - 1
			for i >= 0 && f.open[i] != t.Name {
				i--
			}
			if i < 0 {
				continue
			}
			f.close(i)
		default:
			return tok, nil
		}
	}
}

// xmlChar reports whether XML 1.0 allows r in a document.
func xmlChar(r rune) bool {
	return r == '\t' || r == '\n' || r == '\r' || (r >= 0x20 && r <= 0xD7FF) ||
		(r >= 0xE000 && r <= 0xFFFD) || (r >= 0x10000 && r <= 0x10FFFF)
}

// charRef is a numeric character reference, with any number of digits, or
// a whole CDATA section or comment, where a reference is literal text. One
// that nothing ends runs to the end of the text: else each such opener
// would be searched to the end again, which takes hours on MaxBody of them.
var charRef = regexp.MustCompile(`(?s)<!\[CDATA\[.*?(?:\]\]>|$)|<!--.*?(?:-->|$)|&#(?:[xX][0-9a-fA-F]+|[0-9]+);`)

// xmlChars drops the characters XML 1.0 doesn't allow from valid UTF-8,
// and character references to them or past the last one: encoding/xml
// refuses both even when not strict, and real feeds have stray \x0b, \x1f
// or \x08 bytes and &#0;.
func xmlChars(text []byte) []byte {
	clean := !bytes.Contains(text, []byte("&#"))
	for i := 0; clean && i < len(text); {
		r, n := utf8.DecodeRune(text[i:])
		clean = xmlChar(r)
		i += n
	}
	if clean {
		return text
	}
	text = bytes.Map(func(r rune) rune {
		if xmlChar(r) {
			return r
		}
		return -1
	}, text)
	return charRef.ReplaceAllFunc(text, func(ref []byte) []byte {
		if ref[0] == '<' {
			return ref
		}
		num := string(ref[2 : len(ref)-1])
		base := 10
		if num[0] == 'x' || num[0] == 'X' {
			num, base = num[1:], 16
		}
		n, err := strconv.ParseUint(num, base, 32)
		if err != nil || !xmlChar(rune(n)) {
			return nil
		}
		return ref
	})
}

var xmlDecl = regexp.MustCompile(`^\s*<\?xml[^>]*?encoding\s*=\s*["']([A-Za-z0-9._:\-]+)["']`)

// feedUTF8 decodes the feed's bytes into UTF-8 (ParseFeed).
func feedUTF8(body []byte, contentType string) ([]byte, error) {
	switch {
	case bytes.HasPrefix(body, []byte{0xEF, 0xBB, 0xBF}):
		return bytes.ToValidUTF8(body[3:], []byte("\uFFFD")), nil
	case bytes.HasPrefix(body, []byte{0xFE, 0xFF}), bytes.HasPrefix(body, []byte{0xFF, 0xFE}):
		out, err := unicode.UTF16(unicode.BigEndian, unicode.ExpectBOM).NewDecoder().Bytes(body)
		if err != nil {
			return nil, fmt.Errorf("web: decoding the feed: %w", err)
		}
		return bytes.ToValidUTF8(out, []byte("\uFFFD")), nil
	}
	label := ""
	if _, params, err := mime.ParseMediaType(contentType); err == nil {
		label = params["charset"]
	}
	if label == "" {
		head := body[:min(len(body), 1024)]
		if m := xmlDecl.FindSubmatch(head); m != nil {
			label = string(m[1])
		}
	}
	if label == "" || strings.EqualFold(label, "utf-8") || strings.EqualFold(label, "utf8") {
		return bytes.ToValidUTF8(body, []byte("\uFFFD")), nil
	}
	enc, name := charset.Lookup(label)
	if enc == nil {
		return nil, fmt.Errorf("web: the feed's charset %q is unknown", label)
	}
	if name == "utf-8" {
		return bytes.ToValidUTF8(body, []byte("\uFFFD")), nil
	}
	out, err := enc.NewDecoder().Bytes(body)
	if err != nil {
		return nil, fmt.Errorf("web: decoding the feed as %s: %w", name, err)
	}
	if !utf8.Valid(out) {
		out = bytes.ToValidUTF8(out, []byte("\uFFFD"))
	}
	return out, nil
}

// xmlFeed is the root of RSS 2.0 (<rss><channel>), RSS 1.0 (<rdf:RDF>,
// items beside the channel) and Atom (<feed>). Elements match by their
// local names, in any namespace, except where a tag names one; texts are
// lists, so an extension's element of the same name, such as media:title,
// doesn't replace the feed's own (xmlTexts.text).
type xmlFeed struct {
	XMLName xml.Name
	Channel struct {
		Title xmlTexts  `xml:"title"`
		Items []xmlItem `xml:"item"`
	} `xml:"channel"`
	Items   []xmlItem  `xml:"item"`
	Title   xmlTexts   `xml:"title"`
	Entries []xmlEntry `xml:"entry"`
}

type xmlItem struct {
	Title       xmlTexts  `xml:"title"`
	Links       []xmlLink `xml:"link"`
	Description xmlTexts  `xml:"description"`
	Encoded     xmlText   `xml:"http://purl.org/rss/1.0/modules/content/ encoded"`
	PubDate     string    `xml:"pubDate"`
	Date        string    `xml:"http://purl.org/dc/elements/1.1/ date"`
	GUID        struct {
		Value     string `xml:",chardata"`
		PermaLink string `xml:"isPermaLink,attr"`
	} `xml:"guid"`
	About string `xml:"http://www.w3.org/1999/02/22-rdf-syntax-ns# about,attr"`
}

type xmlEntry struct {
	Title     xmlTexts  `xml:"title"`
	Links     []xmlLink `xml:"link"`
	Summary   xmlTexts  `xml:"summary"`
	Content   xmlTexts  `xml:"content"`
	Published string    `xml:"published"`
	Updated   string    `xml:"updated"`
	Issued    string    `xml:"issued"` // Atom 0.3
	ID        string    `xml:"id"`
}

type xmlLink struct {
	Text string `xml:",chardata"`
	Href string `xml:"href,attr"`
	Rel  string `xml:"rel,attr"`
}

// xmlText is all the text inside an element, also inside child elements,
// as Atom's XHTML content has them, and the element's namespace.
type xmlText struct{ s, space string }

// feedSpaces are the namespaces of the feed formats' own elements; "" is
// RSS 2.0's, which has none.
var feedSpaces = []string{"", "http://www.w3.org/2005/Atom", "http://purl.org/atom/ns#", "http://purl.org/rss/1.0/", "http://backend.userland.com/rss2"}

// xmlTexts are the elements of one local name.
type xmlTexts []xmlText

// text is the first of the feed format's own elements, else the first of
// any namespace.
func (ts xmlTexts) text() string {
	for _, t := range ts {
		if slices.Contains(feedSpaces, t.space) {
			return t.s
		}
	}
	if len(ts) > 0 {
		return ts[0].s
	}
	return ""
}

func (t *xmlText) UnmarshalXML(d *xml.Decoder, start xml.StartElement) error {
	t.space = start.Name.Space
	var b strings.Builder
	for depth := 1; depth > 0; {
		tok, err := d.Token()
		if err != nil {
			return err
		}
		switch v := tok.(type) {
		case xml.StartElement:
			// feedTokens bounds the depth.
			depth++
			if breaksText(strings.ToLower(v.Name.Local)) {
				b.WriteByte(' ')
			}
		case xml.EndElement:
			depth--
		case xml.CharData:
			b.Write(v)
		}
	}
	t.s = b.String()
	return nil
}

func (it xmlItem) item(base *url.URL) FeedItem {
	link := ""
	for _, l := range it.Links {
		if s := strings.TrimSpace(l.Text); s != "" {
			link = s
			break
		}
		if l.Href != "" && (l.Rel == "" || l.Rel == "alternate") && link == "" {
			link = l.Href
		}
	}
	if link == "" && !strings.EqualFold(strings.TrimSpace(it.GUID.PermaLink), "false") {
		link = strings.TrimSpace(it.GUID.Value)
	}
	if link == "" {
		link = it.About
	}
	summary := it.Description.text()
	if strings.TrimSpace(summary) == "" {
		summary = it.Encoded.s
	}
	date := it.PubDate
	if strings.TrimSpace(date) == "" {
		date = it.Date
	}
	return FeedItem{Title: cleanText(it.Title.text(), maxResultTitle), URL: absolute(base, link), Summary: cleanText(summary, maxSnippet), Published: ParseDate(date)}
}

func (e xmlEntry) item(base *url.URL) FeedItem {
	link := ""
	for _, l := range e.Links {
		if l.Href != "" && (l.Rel == "" || l.Rel == "alternate") {
			link = l.Href
			break
		}
	}
	if link == "" && httpURL(strings.TrimSpace(e.ID)) {
		link = strings.TrimSpace(e.ID)
	}
	summary := e.Summary.text()
	if strings.TrimSpace(summary) == "" {
		summary = e.Content.text()
	}
	date := e.Published
	for _, d := range []string{e.Updated, e.Issued} {
		if strings.TrimSpace(date) == "" {
			date = d
		}
	}
	return FeedItem{Title: cleanText(e.Title.text(), maxResultTitle), URL: absolute(base, link), Summary: cleanText(summary, maxSnippet), Published: ParseDate(date)}
}

// absolute is link resolved against base, or "" unless it is http or
// https.
func absolute(base *url.URL, link string) string {
	link = strings.TrimSpace(link)
	if link == "" {
		return ""
	}
	u, err := base.Parse(escapeRaw(link))
	if err != nil {
		return ""
	}
	return outsideURL(u)
}

// FeedFilter picks the items read_feed and feed.read return (6.5).
type FeedFilter struct {
	// Match keeps items whose title or summary contains one of these,
	// ignoring case; empty keeps all.
	Match []string
	// Since drops items published before it; zero keeps all. Items without
	// a date, or with one that doesn't read, are kept, after the dated
	// ones: a feed without dates would otherwise show nothing.
	Since time.Time
	Limit int // 0 is DefaultFeedLimit; at most MaxFeedLimit
}

// FilterItems returns the items f keeps, newest first, at most f.Limit.
func FilterItems(items []FeedItem, f FeedFilter) []FeedItem {
	var words []string
	for _, m := range f.Match {
		if m = strings.ToLower(strings.TrimSpace(m)); m != "" {
			words = append(words, m)
		}
	}
	var out []FeedItem
	for _, it := range items {
		if !it.Published.IsZero() && !f.Since.IsZero() && it.Published.Before(f.Since) {
			continue
		}
		if len(words) > 0 {
			text := strings.ToLower(it.Title + "\n" + it.Summary)
			if !slices.ContainsFunc(words, func(w string) bool { return strings.Contains(text, w) }) {
				continue
			}
		}
		out = append(out, it)
	}
	slices.SortStableFunc(out, func(a, b FeedItem) int {
		switch {
		case a.Published.IsZero() && b.Published.IsZero():
			return 0
		case a.Published.IsZero():
			return 1
		case b.Published.IsZero():
			return -1
		}
		return b.Published.Compare(a.Published)
	})
	limit := f.Limit
	if limit <= 0 {
		limit = DefaultFeedLimit
	}
	limit = min(limit, MaxFeedLimit)
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}
