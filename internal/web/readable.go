package web

import (
	"bytes"
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	readability "codeberg.org/readeck/go-readability/v2"
	"github.com/JohannesKaufmann/html-to-markdown/v2/converter"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/base"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/commonmark"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/table"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
	"golang.org/x/text/unicode/norm"
)

// maxTitle bounds a page title, in characters.
const maxTitle = 300

// readable is the main content of a decoded HTML page as Markdown, and its
// title (SPEC 3.7, SPIKE-015).
func readable(page []byte, u *url.URL) (title, text string, err error) {
	doc, err := html.Parse(bytes.NewReader(page))
	if err != nil {
		return "", "", err
	}
	title, text, _, err = readableNode(doc, u, nil)
	return title, text, err
}

// readableNode is readable for a parsed page, which it changes. With a
// base for them, it also gives the content's links. u without a host is a
// page whose address isn't known.
func readableNode(doc *html.Node, u, base *url.URL) (title, text string, links []Link, err error) {
	boundPage(doc)
	u = linkBase(u) // short, in case addressCost misses something
	if addressCost(doc, u) > maxAddresses {
		u = &url.URL{}
	}
	address := u
	if u.Host == "" {
		address = nil // links stay as the page wrote them; an empty one would change them
	}
	art, err := readability.FromDocument(doc, address)
	if err != nil {
		return "", "", nil, err
	}
	title = art.Title()
	if art.Node != nil {
		dropData(art.Node)
		if base != nil {
			l := linkSet{base: base}
			l.add(art.Node)
			links = l.links
		}
		boundTables(art.Node)
		var opts []converter.ConvertOptionFunc
		if u.Host != "" {
			opts = append(opts, converter.WithDomain(u.Scheme+"://"+u.Host))
		}
		md, err := newConverter().ConvertNode(art.Node, opts...)
		if err != nil {
			return "", "", nil, err
		}
		text = tidy(string(md))
	}
	return cleanTitle(title), text, links, nil
}

// Bounds for what the readability library does once for each attribute,
// <noscript> or heading: it has no limits of its own and can't be stopped.
const (
	maxAttrs     = 100      // of an element
	maxNoscript  = 16 << 10 // bytes of text
	maxTitleWork = 8 << 20  // bytes of the title and of headings, split into words
)

// lazySrcset and lazySrc are what the readability library takes for an
// address of a picture, in an attribute of any name.
var (
	lazySrcset = regexp.MustCompile(`(?i)\.(jpg|jpeg|png|webp)\s+\d`)
	lazySrc    = regexp.MustCompile(`(?i)^\s*\S+\.(jpg|jpeg|png|webp)\S*\s*$`)
)

// boundPage drops the parts of doc that would make the readability library
// work for the product of two sizes, and that no ordinary page has:
//   - attributes past maxAttrs;
//   - all but the first attribute of a <figure> that names a picture. For
//     each of them the library walks the whole figure, and only the first
//     gives it a picture;
//   - a <noscript> longer than maxNoscript, whose text is parsed again and
//     may be a picture with any number of attributes, and one with elements
//     in it, which only SVG and MathML allow: there each <noscript> around
//     a text parses it once more. The library itself drops every <noscript>
//     that isn't a single picture.
func boundPage(doc *html.Node) {
	var drop []*html.Node
	walkElements(doc, func(n *html.Node) bool {
		if n.Data == "noscript" {
			size := 0
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				size += len(c.Data)
				if c.Type == html.ElementNode || size > maxNoscript {
					drop = append(drop, n)
					return false
				}
			}
		}
		if n.Data == "figure" {
			named := false
			n.Attr = slices.DeleteFunc(n.Attr, func(a html.Attribute) bool {
				if a.Key == "src" || a.Key == "srcset" || a.Key == "alt" || !namesPicture(a.Val) {
					return false
				}
				again := named
				named = true
				return again
			})
		}
		if len(n.Attr) > maxAttrs {
			n.Attr = n.Attr[:maxAttrs]
		}
		return true
	})
	for _, n := range drop {
		n.Parent.RemoveChild(n)
	}
	boundHeadings(doc)
}

// boundHeadings makes every <h1> and <h2> an <h3> when comparing them with
// the title would take the library long: for each of them it splits the
// whole title into words again, and the heading's own text, which is also
// that of the headings in it.
func boundHeadings(doc *html.Node) {
	var heads, pictures []*html.Node
	title, work, count := 0, 0, 0
	var walk func(n *html.Node, around int) int // around: headings around n; gives the size of n's text
	walk = func(n *html.Node, around int) int {
		switch n.Data {
		case "h1", "h2":
			heads = append(heads, n)
			around++
		case "meta":
			if s := attr(n, "name") + attr(n, "property"); strings.Contains(strings.ToLower(s), "title") {
				title = max(title, len(attr(n, "content")))
			}
		}
		size := 0
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			switch c.Type {
			case html.ElementNode:
				size += walk(c, around)
			case html.TextNode:
				size += len(c.Data)
				work += around * len(c.Data)
			}
		}
		switch n.Data {
		case "title", "h1":
			title = max(title, size)
		case "script":
			if attr(n, "type") == "application/ld+json" {
				title = max(title, jsonTitle(n))
			}
		case "noscript":
			// The library may put its picture into the page, with the
			// headings around it.
			if h := noscriptHeadings(n); h > 0 {
				count += h
				pictures = append(pictures, n)
			}
		}
		return size
	}
	walk(doc, 0)
	if (count+len(heads))*title+work <= maxTitleWork {
		return
	}
	for _, n := range heads {
		n.Data, n.DataAtom = "h3", atom.H3
	}
	for _, n := range pictures {
		n.Parent.RemoveChild(n)
	}
}

var cdata = regexp.MustCompile(`^\s*<!\[CDATA\[|\]\]>\s*$`)

// jsonTitle is the length of the longest text in the JSON-LD script n that
// the library may take as the title: an article's name or headline.
func jsonTitle(n *html.Node) int {
	var v any
	if json.Unmarshal([]byte(cdata.ReplaceAllString(nodeText(n), "")), &v) != nil {
		return 0 // the library reads it in the same way
	}
	longest := 0
	var walk func(v any)
	walk = func(v any) {
		switch v := v.(type) {
		case []any:
			for _, x := range v {
				walk(x)
			}
		case map[string]any:
			for k, x := range v {
				if s, ok := x.(string); ok && (k == "name" || k == "headline") {
					longest = max(longest, len(s))
				}
				walk(x)
			}
		}
	}
	walk(v)
	return longest
}

// noscriptHeadings counts the <h1> and <h2> in the text of the <noscript> n.
func noscriptHeadings(n *html.Node) int {
	s := strings.ToLower(nodeText(n))
	return strings.Count(s, "<h1") + strings.Count(s, "<h2")
}

// nodeText is the text in n, also below elements, which a <script> in an
// SVG may hold.
func nodeText(n *html.Node) string {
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
	return b.String()
}

func namesPicture(s string) bool {
	if !lazySrcset.MatchString(s) && !lazySrc.MatchString(s) {
		return false
	}
	_, err := url.ParseRequestURI(s)
	return err == nil
}

// media are the elements whose src, poster and srcset the readability
// library resolves.
var media = map[string]bool{"img": true, "picture": true, "figure": true, "video": true, "audio": true, "source": true}

// addressCost is an upper bound of what doc grows by when each relative
// address in it is resolved against u, which the readability library does
// without a limit of its own: for a link's href, and for src, poster and
// every picture of the srcset of the media elements. Into src and srcset it
// first copies any attribute, whatever its name, that looks like a
// picture's file name, so one with a dot counts too. A <noscript> may hold
// more of them, as text, at any depth in an SVG or MathML; there each
// <noscript> around a text parses it once more.
func addressCost(doc *html.Node, u *url.URL) int {
	addresses := 0
	var walk func(n *html.Node, hidden int) // how many <noscript> are around n
	walk = func(n *html.Node, hidden int) {
		if n.Type == html.ElementNode {
			if n.Data == "noscript" {
				hidden++
			}
			for _, a := range n.Attr {
				switch {
				case n.Data == "a" && a.Key == "href":
					addresses++
				case media[n.Data] && (a.Key == "src" || a.Key == "srcset" || a.Key == "poster" || strings.Contains(a.Val, ".")):
					addresses += 1 + strings.Count(a.Val, ",")
				}
			}
		} else {
			// Each & may be a comma, as &#44; is.
			addresses += hidden * (strings.Count(n.Data, "=") + strings.Count(n.Data, ",") + strings.Count(n.Data, "&"))
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c, hidden)
		}
	}
	walk(doc, 0)
	return addresses * len(u.Scheme+"://"+u.Host+u.EscapedPath())
}

// newConverter keeps tables that have line breaks in cells; the defaults
// skip them, which drops most Wikipedia tables (SPIKE-015).
func newConverter() *converter.Converter {
	return converter.NewConverter(converter.WithPlugins(
		base.NewBasePlugin(),
		commonmark.NewCommonmarkPlugin(),
		table.NewTablePlugin(
			table.WithNewlineBehavior(table.NewlineBehaviorPreserve),
			table.WithCellPaddingBehavior(table.CellPaddingBehaviorMinimal),
			table.WithSpanCellBehavior(table.SpanBehaviorMirror),
			table.WithSkipEmptyRows(true),
			table.WithHeaderPromotion(true),
		),
	))
}

// dropData removes data: URLs, which can be megabytes of base64 (an
// inlined screenshot): such an image becomes its alt text, such a link
// its text.
func dropData(n *html.Node) {
	for c := n.FirstChild; c != nil; {
		next := c.NextSibling
		if c.Type == html.ElementNode {
			switch {
			case c.Data == "img" && isData(attr(c, "src")):
				if alt := strings.TrimSpace(attr(c, "alt")); alt != "" {
					n.InsertBefore(&html.Node{Type: html.TextNode, Data: alt}, c)
				}
				n.RemoveChild(c)
			case c.Data == "a" && isData(attr(c, "href")):
				c.Attr = without(c.Attr, "href")
				dropData(c)
			default:
				dropData(c)
			}
		}
		c = next
	}
}

func isData(s string) bool {
	s = strings.TrimSpace(s)
	return len(s) >= 5 && strings.EqualFold(s[:5], "data:")
}

func without(as []html.Attribute, key string) []html.Attribute {
	var out []html.Attribute
	for _, a := range as {
		if a.Key != key {
			out = append(out, a)
		}
	}
	return out
}

// Bounds for a Markdown table. The table plugin pads every row to the
// widest one and copies a spanning cell into each cell it covers, so a
// small hostile table (rowspan=999999) can take gigabytes.
const (
	maxCells     = 250_000 // rows × columns, spans counted
	maxCols      = 1000
	maxSpanCells = 50_000  // cells covered by spans
	maxSpanText  = 2 << 20 // bytes copied into them
)

// boundTables turns each table over the bounds into plain blocks, which
// keeps its text.
func boundTables(root *html.Node) {
	var tables, over []*html.Node
	walkElements(root, func(n *html.Node) bool {
		if n.Data == "table" {
			tables = append(tables, n)
		}
		return true
	})
	if len(tables) == 0 {
		return
	}
	sizes := cellText(root)
	for _, t := range tables {
		if !tableFits(t, sizes) {
			over = append(over, t)
		}
	}
	for _, t := range over {
		flatten(t)
	}
}

// tableFits measures t's own rows as the table plugin lays them out: a
// row is as wide as its cells plus the cells reaching down into it from
// above. Nested tables sit in cells, so they are measured on their own.
func tableFits(t *html.Node, sizes map[*html.Node]int) bool {
	type down struct{ row, rows, cols int }
	var widths []int
	var downs []down
	spanCells, spanText := 0, 0
	walkElements(t, func(n *html.Node) bool {
		switch {
		case n == t:
			return true
		case n.Data != "tr":
			return true
		}
		w := 0
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if c.Type != html.ElementNode || c.Data != "td" && c.Data != "th" {
				continue
			}
			rs, cs := span(c, "rowspan"), span(c, "colspan")
			w += cs
			if rs > 1 {
				downs = append(downs, down{len(widths), rs, cs})
			}
			if a := rs * cs; a > 1 {
				spanCells += a - 1
				spanText += (a - 1) * (sizes[c] + 1)
			}
		}
		widths = append(widths, w)
		return false
	})
	if spanCells > maxSpanCells || spanText > maxSpanText {
		return false
	}
	rows := len(widths)
	for _, d := range downs {
		rows = max(rows, d.row+d.rows)
	}
	if rows > maxCells {
		return false
	}
	extra := make([]int, rows+1)
	for _, d := range downs {
		extra[d.row+1] += d.cols
		extra[d.row+d.rows] -= d.cols
	}
	cols, add := 0, 0
	for y := range rows {
		add += extra[y]
		w := add
		if y < len(widths) {
			w += widths[y]
		}
		cols = max(cols, w)
	}
	return cols <= maxCols && rows*cols <= maxCells
}

// cellText is the text size of every table cell, from one walk.
func cellText(root *html.Node) map[*html.Node]int {
	sizes := map[*html.Node]int{}
	var walk func(*html.Node) int
	walk = func(n *html.Node) int {
		size := 0
		if n.Type == html.TextNode {
			size = len(n.Data)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			size += walk(c)
		}
		if n.Type == html.ElementNode && (n.Data == "td" || n.Data == "th") {
			sizes[n] = size
		}
		return size
	}
	walk(root)
	return sizes
}

// span is a rowspan or colspan as the table plugin reads it, at most
// maxCells so products stay small.
func span(n *html.Node, key string) int {
	v, err := strconv.Atoi(attr(n, key))
	if err != nil || v < 1 {
		return 1
	}
	return min(v, maxCells)
}

// flatten makes t's own table elements plain blocks: rows become
// paragraphs, cells spans with a space after each.
func flatten(t *html.Node) {
	walkElements(t, func(n *html.Node) bool {
		if n != t && n.Data == "table" {
			return false
		}
		switch n.Data {
		case "table", "thead", "tbody", "tfoot", "caption", "colgroup", "col":
			n.Data, n.DataAtom = "div", atom.Div
		case "tr":
			n.Data, n.DataAtom = "p", atom.P
		case "td", "th":
			n.Data, n.DataAtom = "span", atom.Span
			n.AppendChild(&html.Node{Type: html.TextNode, Data: " "})
		}
		n.Attr = nil
		return true
	})
}

// walkElements calls f on n and the elements under it, going into an
// element's children when f returns true.
func walkElements(n *html.Node, f func(*html.Node) bool) {
	if n.Type == html.ElementNode && !f(n) {
		return
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		walkElements(c, f)
	}
}

var blankLines = regexp.MustCompile(`\n{3,}`)

func tidy(s string) string {
	return strings.TrimSpace(blankLines.ReplaceAllString(s, "\n\n"))
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

// cleanTitle is NFC with the ZWNJ kept, on one line, at most maxTitle
// characters.
func cleanTitle(s string) string {
	s = strings.Join(strings.Fields(norm.NFC.String(s)), " ")
	if r := []rune(s); len(r) > maxTitle {
		s = string(r[:maxTitle-1]) + "…"
	}
	return s
}
