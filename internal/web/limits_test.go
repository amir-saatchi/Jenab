package web

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	readability "codeberg.org/readeck/go-readability/v2"
	"github.com/amir-saatchi/jenab/internal/secret"
	"golang.org/x/net/html"
)

// Each limit on what comes from outside, gone over on each path that fills
// it (P4-06 review round 1).

func parse(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

// kept is the memory that what f returns takes.
func kept(f func() any) int64 {
	var a, b runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&a)
	v := f()
	runtime.GC()
	runtime.ReadMemStats(&b)
	runtime.KeepAlive(v)
	return int64(b.HeapAlloc) - int64(a.HeapAlloc)
}

// numbered is unit once for each i in 0..n-1, %d being i.
func numbered(unit string, n int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, unit, i)
	}
	return b.String()
}

// At most maxLinks links are kept, whether the selector matches the links
// themselves or what holds them, and in readable mode.
func TestLinkLimit(t *testing.T) {
	const n = 50_000
	src := `<base href="https://x.test/` + strings.Repeat("a", 4000) + `/"><body><ul>` + numbered("<li><a class=t href=%d>y</a></li>", n) + "</ul>"
	for _, css := range []string{"a", "a.t", "li > a", "li", "ul", "body", "h1, a"} {
		sel, err := ParseSelector(css)
		if err != nil {
			t.Fatal(err)
		}
		for _, base := range []string{src, strings.Replace(src, strings.Repeat("a", 4000), strings.Repeat("a", 2000), 1), strings.Replace(src, strings.Repeat("a", 4000), "a", 1)} {
			want := maxLinks
			if base == src {
				want = 0 // a base over maxBase isn't used
			}
			var x Extract
			size := kept(func() any {
				x, err = ExtractHTML(t.Context(), base, sel)
				return x
			})
			if err != nil || len(x.Links) != want {
				t.Errorf("%s: %d links, want %d, %v", css, len(x.Links), want, err)
			}
			if want > 0 && !strings.HasSuffix(x.Links[want-1].URL, fmt.Sprint("/", want-1)) {
				t.Errorf("%s: not the first ones: the last is %.80s", css, x.Links[want-1].URL)
			}
			if size > 20<<20 {
				t.Errorf("%s: %d MB kept", css, size>>20)
			}
		}
	}

	para := "<p>Some words here, with commas, and more words, to look like an article, long enough for its text to count. <a href=/%d>y</a></p>"
	x, err := extract(t.Context(), []byte("<body><article>"+numbered(para, 2*maxLinks)), parse(t, "https://x.test/"), nil)
	if err != nil || len(x.Links) != maxLinks {
		t.Errorf("readable: %d links, %v", len(x.Links), err)
	}
}

// A link's address and text are cut or left out at their limits.
func TestLinkSizes(t *testing.T) {
	long := strings.Repeat("b", maxLinkURL)
	src := `<title>` + strings.Repeat("t ", 500) + `</title><body><article>` + strings.Repeat("<p>Some words here, with commas, to look like an article, long enough to count.</p>", 5) +
		`<p>And <a href="https://x.test/` + long + `">too long</a>, <a href="https://x.test/` + strings.Repeat("é", maxLinkURL/4) + `">too long once encoded</a>, <a href="https://x.test/ok">` + strings.Repeat("word ", 200) + `</a>.</p></article>`
	body, _ := ParseSelector("body")
	for name, sel := range map[string]*Selector{"readable": nil, "selector": body} {
		x, err := ExtractHTML(t.Context(), src, sel)
		if err != nil || len(x.Links) != 1 || x.Links[0].URL != "https://x.test/ok" {
			t.Errorf("%s: links %.200v, %v", name, x.Links, err)
			continue
		}
		if n := utf8.RuneCountInString(x.Links[0].Text); n > maxLinkText || n < maxLinkText/2 || !strings.HasSuffix(x.Links[0].Text, "…") {
			t.Errorf("%s: a text of %d characters", name, n)
		}
		if n := utf8.RuneCountInString(x.Title); n > maxTitle || n < maxTitle/2 {
			t.Errorf("%s: a title of %d characters", name, n)
		}
	}
}

// A page or a feed at a very long address, as a redirect can give it,
// doesn't grow by a copy of it for each relative link.
func TestLongAddress(t *testing.T) {
	const limit = 60 << 20 // the page has about 40,000 relative addresses
	para := "<p>Some words here, with commas, and more words, to look like an article. <a href=x%d>y</a><img src=i.png srcset='a.png 1x, b.png 2x'></p>"
	page := []byte("<body><article>" + numbered(para, 10_000))
	for _, n := range []int{100, 2000, 4000} {
		u := parse(t, "https://x.test/"+strings.Repeat("a", n)+"/page")
		var x Extract
		var err error
		if size := kept(func() any { x, err = extract(t.Context(), page, u, nil); return x }); size > limit || err != nil {
			t.Errorf("page at %d: %d MB kept, %v", n, size>>20, err)
		}
		// An ordinary address is still resolved.
		if whole := strings.Contains(x.Text, "(https://x.test/"+strings.Repeat("a", n)+"/x7)"); n == 100 && !whole {
			t.Errorf("page at %d: links not resolved: %.300s", n, x.Text)
		}
		if !strings.Contains(x.Text, "Some words here") {
			t.Errorf("page at %d: no text", n)
		}
	}
	feed := []byte("<rss><channel>" + strings.Repeat("<item><link>x</link></item>", 2*maxFeedItems) + "</channel></rss>")
	atom := []byte("<feed xmlns='http://www.w3.org/2005/Atom'>" + strings.Repeat("<entry><link href='x'/></entry>", 2*maxFeedItems) + "</feed>")
	for _, n := range []int{100, 2000, 300_000} {
		u := parse(t, "https://x.test/"+strings.Repeat("a", n)+"/feed")
		for _, src := range [][]byte{feed, atom} {
			var f Feed
			var err error
			start := time.Now()
			if size := kept(func() any { f, err = ParseFeed(src, "", u); return f }); size > limit || err != nil {
				t.Errorf("feed at %d: %d MB kept, %v", n, size>>20, err)
			}
			if d := time.Since(start); d > 10*time.Second {
				t.Errorf("feed at %d: %v", n, d)
			}
			if n < maxBase-100 && !strings.HasSuffix(f.Items[0].URL, "a/x") {
				t.Errorf("feed at %d: link %.60q", n, f.Items[0].URL)
			}
		}
	}
	// A link that would be short, as /x is, shows that a base over maxBase
	// isn't used at all: resolving against one takes time for each link.
	at := parse(t, "https://x.test/"+strings.Repeat("a", 300_000)+"/page")
	sel, _ := ParseSelector("a")
	x, err := extract(t.Context(), []byte("<a href=/x>x</a><a href=https://y.test/z>z</a>"), at, sel)
	if err != nil || len(x.Links) != 1 || x.Links[0].URL != "https://y.test/z" {
		t.Errorf("links at a long address: %.200v, %v", x.Links, err)
	}
	f, err := ParseFeed([]byte("<rss><channel><item><link>/x</link></item><item><link>https://y.test/z</link></item></channel></rss>"), "", at)
	if err != nil || f.Items[0].URL != "" || f.Items[1].URL != "https://y.test/z" || f.Items[0].Feed != "x.test" {
		t.Errorf("a feed at a long address: %.200v, %v", f.Items, err)
	}
	// Every place an address can stand in counts.
	for src, want := range map[string]int{
		"<a href=x>": 1,
		"<img srcset='" + strings.Repeat("a.png 1x, ", 500) + "'>":                          500,
		"<noscript><img src=x><img srcset='" + strings.Repeat("a, ", 500) + "'></noscript>": 500,
	} {
		doc, err := parseHTML([]byte(src))
		if err != nil {
			t.Fatal(err)
		}
		if got := addressCost(doc, parse(t, "https://x.test/abcde")) / 20; got < want {
			t.Errorf("%.60s: %d addresses, want %d", src, got, want)
		}
	}
	// The query counts for the length but isn't part of a relative link.
	if got := linkBase(parse(t, "https://x.test/a/b?q="+strings.Repeat("q", 3000))).String(); got != "https://x.test/a/b" {
		t.Errorf("base %.80s", got)
	}
}

// Without an address, or at one too long to write out for each, relative
// links and pictures stay as the page wrote them.
func TestLinksWithoutAddress(t *testing.T) {
	refs := []string{"//upload.example.org/0", "/next0", "next1", "?q=2", "#part"}
	para := "<p>Some words here, with commas, and more words, to look like an article, long enough for its text to count.</p>"
	src := "<body><article>" + strings.Repeat(para, 5)
	for i, r := range refs {
		src += fmt.Sprintf(`<p>Words, and <a href="%s">link%d</a> with <img src="%s" alt="pic%d"> in them.</p>`, r, i, r, i)
	}
	long := parse(t, "https://x.test/"+strings.Repeat("a", 1500)+"/page") // shorter than maxBase
	fill := strings.Repeat("<a href=x></a>", maxAddresses/1500)
	for name, read := range map[string]func() (string, error){
		"no address": func() (string, error) { x, err := ExtractHTML(t.Context(), src, nil); return x.Text, err },
		"a long address": func() (string, error) {
			x, err := extract(t.Context(), []byte(src+fill), long, nil)
			return x.Text, err
		},
		"fetch_page at a long address": func() (string, error) { _, text, err := readable([]byte(src+fill), long); return text, err },
	} {
		text, err := read()
		if err != nil {
			t.Fatal(err)
		}
		for i, r := range refs {
			for _, want := range []string{fmt.Sprintf("[link%d](%s)", i, r), fmt.Sprintf("![pic%d](%s)", i, r)} {
				if !strings.Contains(text, want) {
					t.Errorf("%s: no %s in\n%s", name, want, text)
				}
			}
		}
	}
	// With an ordinary address they are resolved.
	x, err := extract(t.Context(), []byte(src), parse(t, "https://x.test/a/b?old=1"), nil)
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"https://upload.example.org/0", "https://x.test/next0", "https://x.test/a/next1", "https://x.test/a/b?q=2"} {
		if !strings.Contains(x.Text, fmt.Sprintf("[link%d](%s)", i, want)) || !strings.Contains(x.Text, fmt.Sprintf("![pic%d](%s)", i, want)) {
			t.Errorf("no %s in\n%s", want, x.Text)
		}
	}
}

// addressCost is at least what the readability library writes out, for
// every way it finds an address, and doesn't count what it leaves alone.
func TestAddressCostBounds(t *testing.T) {
	u := parse(t, "https://address.test/a/page")
	size := len("https://address.test/a/page")
	para := "<p>Some words here, with commas, and more words, to look like an article, long enough for its text to count.</p>"
	many := strings.Repeat("/a.png 1x, ", 40)
	// In an SVG or MathML a noscript holds elements, and its text, which the
	// library parses, may be below them.
	inText := "&lt;img src=x srcset='" + many + "'>"
	for name, c := range map[string]struct {
		src  string
		most int // 0: not checked
	}{
		"links":                   {strings.Repeat("<p>word <a class='a.b, c.d' title='x, y.z' href='q,r,s'>y</a></p>", 40), 40},
		"other elements":          {strings.Repeat("<p class='a.b,c' data-x='d.png, e.png' style='top:0.5em'>word, word</p>", 40), 0},
		"pictures":                {strings.Repeat("<p>w <img src=i.png class='a, b' width=10 sizes='(max-width: 9px) 1vw, 2vw'></p>", 40), 40},
		"a srcset":                {"<p><img srcset='" + many + "'></p>", 0},
		"a lazy srcset":           {"<p><img class=lazy data-any='" + many + "'></p>", 0},
		"lazy pictures":           {strings.Repeat("<p>w <img class=lazy data-any=/b.jpg></p>", 40), 0},
		"figures":                 {strings.Repeat("<figure data-any=/b.jpg><figcaption>w</figcaption></figure>", 40), 0},
		"picture and source":      {strings.Repeat("<p>w <picture><source srcset='a 1x, b 2x'><img src=c></picture></p>", 40), 0},
		"video":                   {strings.Repeat("<p>w <video src=a poster=b><source src=c></video></p>", 40), 0},
		"noscript":                {strings.Repeat("<p>w <noscript><img src=a srcset='b 1x, c 2x'></noscript></p>", 40), 0},
		"noscript after an image": {strings.Repeat("<div><img src=x.png alt=old.png data-b=/z.png><noscript><img class=lazy src=a alt=n></noscript></div>", 40), 0},
		"noscript in an SVG":      {"<p>w <svg><noscript><g>" + inText + "</g></noscript></svg></p>", 0},
		"noscript in MathML":      {"<p>w <math><noscript><mrow>" + inText + "</mrow></noscript></math></p>", 0},
		"two levels below":        {"<p>w <svg><noscript><g><g>" + inText + "</g></g></noscript></svg></p>", 0},
		"noscript in a noscript":  {"<p>w <svg><noscript><noscript><g>" + inText + "</g></noscript></noscript></svg></p>", 0},
		"one text parsed twice": {"<p>w <svg><foreignObject><img src=x></foreignObject><noscript><noscript><g>" + inText + "</g></noscript></noscript>" +
			"<noscript>&lt;img src=z></noscript></svg></p>", 0},
		"commas as entities": {"<p>w <noscript><img src=x srcset='" + strings.ReplaceAll(many, ",", "&#44;") + "'></noscript></p>", 0},
	} {
		doc, err := parseHTML([]byte("<body><article>" + strings.Repeat(para, 5) + c.src + strings.Repeat(para, 5)))
		if err != nil {
			t.Fatal(err)
		}
		bound := addressCost(doc, u) / size
		art, err := readability.FromDocument(doc, u)
		if err != nil || art.Node == nil {
			t.Fatal(name, err)
		}
		var b strings.Builder
		if err := html.Render(&b, art.Node); err != nil {
			t.Fatal(err)
		}
		got := strings.Count(b.String(), "address.test")
		if got > bound {
			t.Errorf("%s: %d addresses written out, the bound is %d", name, got, bound)
		}
		if name == "other elements" {
			if bound != 0 {
				t.Errorf("%s: bound %d, want 0", name, bound)
			}
		} else if got == 0 {
			t.Errorf("%s: nothing was resolved, so this tests nothing:\n%s", name, b.String())
		}
		if c.most > 0 && bound > c.most {
			t.Errorf("%s: bound %d, want at most %d", name, bound, c.most)
		}
	}
}

// Work of the readability library that grows with the product of two parts
// of a page is bounded before it runs, and an ordinary page stays as it is.
func TestBoundPage(t *testing.T) {
	const many = 5000
	pics := numbered(" a%d=/b.jpg", many)
	doc, err := parseHTML([]byte("<body><p" + pics + ">a</p><img" + pics + "><picture" + pics + "></picture><figure class=c.d data-n=1.5 src=s.jpg" + pics + ">" + strings.Repeat("<b>w</b>", 10) + "</figure>" +
		"<noscript><img" + pics + "></noscript><noscript>" + strings.Repeat("<i>", maxNoscript) + "</noscript>" +
		"<svg>" + strings.Repeat("<noscript>", 100) + "deep" + strings.Repeat("</noscript>", 100) + "</svg>"))
	if err != nil {
		t.Fatal(err)
	}
	boundPage(doc)
	lazy := 0
	walkElements(doc, func(n *html.Node) bool {
		if len(n.Attr) > maxAttrs || n.Data == "img" && len(n.Attr) < maxAttrs {
			t.Errorf("%s keeps %d attributes", n.Data, len(n.Attr))
		}
		if n.Data == "noscript" {
			t.Errorf("a noscript stays in %s", n.Parent.Data)
		}
		if n.Data == "figure" {
			if attr(n, "class") != "c.d" || attr(n, "data-n") != "1.5" || attr(n, "src") != "s.jpg" || attr(n, "a0") != "/b.jpg" {
				t.Errorf("the figure lost %v", n.Attr)
			}
			for _, a := range n.Attr {
				if a.Val == "/b.jpg" {
					lazy++
				}
			}
		}
		return true
	})
	if lazy != 1 {
		t.Errorf("the library walks a figure's elements %d times, want once", lazy)
	}

	// The library gives a figure the same picture as without the bounds,
	// whichever attributes name one.
	para := strings.Repeat("<p>Some words here, with commas, and more words, to look like an article, long enough for its text to count.</p>", 5)
	for _, c := range []struct{ attrs, src string }{
		{"a=/1.jpg b=/2.jpg", "/1.jpg"},
		{"a='/1.jpg 1x, /2.jpg 2x' b='/3.jpg 1x, /4.jpg 2x'", "/1.jpg 1x"},
		{"a=1.jpg b=/2.jpg c=/3.jpg", "/2.jpg"}, // the library wants a slash or a scheme
		{"class=lazy src=/1.jpg b=/2.jpg c=/3.jpg", "/2.jpg"},
		{"class=lazy srcset='/1.jpg 1x' b=/2.jpg c=/3.jpg", "/2.jpg"},
		{"alt=/1.jpg b=/2.jpg c=/3.jpg", "/2.jpg"},
	} {
		var got [2]string
		for i := range got {
			doc, err := parseHTML([]byte("<body><article>" + para + "<figure " + c.attrs + "><figcaption>w</figcaption></figure>" + para))
			if err != nil {
				t.Fatal(err)
			}
			if i == 1 {
				boundPage(doc)
			}
			art, err := readability.FromDocument(doc, nil)
			if err != nil || art.Node == nil {
				t.Fatal(c.attrs, err)
			}
			img := first(art.Node, func(n *html.Node) bool { return n.Data == "img" })
			if img == nil {
				t.Fatalf("%s: no picture, bounds %v", c.attrs, i == 1)
			}
			got[i] = attr(img, "src") + attr(img, "srcset")
		}
		if got[0] != got[1] || !strings.HasPrefix(got[1], c.src) {
			t.Errorf("%s: picture %q, and %q with the bounds, want %s", c.attrs, got[0], got[1], c.src)
		}
		doc, err := parseHTML([]byte("<body><figure " + c.attrs + ">"))
		if err != nil {
			t.Fatal(err)
		}
		boundPage(doc)
		if f := first(doc, func(n *html.Node) bool { return n.Data == "figure" }); len(f.Attr) != strings.Count(c.attrs, "=")-1 {
			t.Errorf("%s: attributes %v, want one fewer", c.attrs, f.Attr)
		}
	}

	page := "<body><p class=x>w</p><figure id=f data-src=/a.jpg data-n=1.5><figcaption>c</figcaption></figure><noscript><img src='/n.jpg?a=1&amp;b=2' srcset='/n.jpg 1x, /m.jpg 2x'></noscript>" +
		"<img" + numbered(" a%d=/b.jpg", maxAttrs) + "><svg><g><title>t</title></g></svg></body>"
	render := func(bound bool) string {
		doc, err := parseHTML([]byte(page))
		if err != nil {
			t.Fatal(err)
		}
		if bound {
			boundPage(doc)
		}
		var b strings.Builder
		if err := html.Render(&b, doc); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	if got, want := render(true), render(false); got != want {
		t.Errorf("an ordinary page changed:\n%s\nfrom\n%s", got, want)
	}
}

// Pages that took the library minutes at 5 MB, at a tenth of that. The
// limit is far from tight: without the bounds each takes over 10 seconds
// here.
func TestReadableHostileAttributes(t *testing.T) {
	para := strings.Repeat("<p>Some words here, with commas, and more words, to look like an article, long enough for its text to count.</p>", 10)
	a, b := numbered(" a%d=/b.jpg", 25_000), numbered(" b%d=/b.jpg", 25_000)
	long, heads := strings.Repeat("ab cd ", 5000), strings.Repeat("<h2>w</h2>", 6000)
	for name, src := range map[string]string{
		"noscript after an image": "<p><img src=x" + a + "><noscript><img src=y" + b + "></noscript></p>",
		"figure":                  "<figure" + a + ">" + strings.Repeat("<b>w</b>", 25_000) + "</figure>",
		"title and headings":      "<title>" + long + "</title>" + heads,
		"one h1 as the title":     heads + "<h1>" + long + "</h1>",
		"nested headings":         strings.Repeat("<h2><div>", 200) + strings.Repeat("words, ", 35_000) + strings.Repeat("</div></h2>", 200),
		"headings in noscripts":   "<title>" + long + "</title>" + strings.Repeat("<p><img src=x><noscript><H2><img src=y></H2></noscript></p>", 6000),
		"meta title":              "<meta property=og:title content='" + long + "'>" + heads,
		"JSON-LD":                 `<script type="application/ld+json">{"@context": "https://schema.org", "@type": "Article", "name": "` + long + `"}</script>` + heads,
	} {
		start := time.Now()
		_, text, err := readable([]byte("<body><article>"+para+src+para), parse(t, "https://x.test/a/"))
		if d := time.Since(start); d > 8*time.Second || err != nil || !strings.Contains(text, "Some words here") {
			t.Errorf("%s: %v, %v, %.100q", name, d, err, text)
		}
	}
}

// Headings keep their level but on a page where comparing them with the
// title would take long.
func TestBoundHeadings(t *testing.T) {
	// A page with much JSON-LD about the article keeps its headings, and its
	// title, which is its only h1 when the title element is short.
	words := strings.Repeat("Words, and more. ", 25_000)
	ld := `<script type="application/ld+json">{"@context": "https://schema.org", "@type": "Product", "name": "p", "description": "` + words + `", "review": [{"name": "good", "reviewBody": "` + words + `"}]}</script>`
	meta := "<title>Site</title><meta name=description content='" + words + "'><meta property=og:image content='" + words + "'>"
	rich := meta + ld + "<body><article><h1>The long title of this very page</h1>" + strings.Repeat("<h2>Part</h2><p>Some words here, with commas, and more words, to look like an article, long enough for its text to count.</p>", 30)
	title, text, err := readable([]byte(rich), parse(t, "https://x.test/"))
	if err != nil || title != "The long title of this very page" || strings.Count(text, "\n## Part\n") < 29 {
		t.Errorf("a page with much JSON-LD: title %q, %v, %.300s", title, err, text)
	}

	// Each place the title may come from counts, and no other text.
	name := strings.Repeat("t", 1<<20)
	heads := "<h1>a</h1>" + strings.Repeat("<h2>b</h2>", 100)
	article := func(s string) string { return "<script type='application/ld+json'>" + s + "</script>" + heads }
	for _, c := range []struct {
		name, src string
		kept      bool
	}{
		{"JSON-LD's name", article(`{"@type": "Article", "name": "` + name + `"}`), false},
		{"JSON-LD's headline in a graph", article(`{"@graph": [{"@type": "Article", "headline": "` + name + `"}]}`), false},
		{"JSON-LD in CDATA", article(` <![CDATA[[{"@type": "Article", "name": "` + name + `"}]]]> `), false},
		{"JSON-LD with an element in it", "<svg>" + strings.Replace(article(`{"@type": "Article", "name": "`+name+`"}`), name, "<g>"+name+"</g>", 1) + "</svg>" + heads, false},
		{"JSON-LD's text", article(`{"@type": "Article", "name": "n", "articleBody": "` + name + `"}`), true},
		{"JSON-LD that isn't JSON", article(`{"@type": "Article", "name": "` + name + `"`), true},
		{"a meta's property", "<meta property='OG : Title' content=" + name + ">" + heads, false},
		{"a meta's name", "<meta name=parsely-title content=" + name + ">" + heads, false},
		{"another meta", "<meta name=description content=" + name + ">" + heads, true},
		{"a long h1", "<h1>" + name + "</h1>" + heads, false},
		{"an h1 with elements", "<h1><b>" + name + "</b></h1>" + heads, false},
		{"h1 in noscripts", "<title>" + name + "</title><h1>a</h1><h2>b</h2>" + strings.Repeat("<noscript><h1><img src=x></h1></noscript>", 100), false},
		{"many short titles", strings.Repeat("<meta name=title content="+name[:10_000]+">", 100) + heads, true}, // only one is the title
		{"text between headings", heads + name + name, true},
		{"a long text in one heading", "<h1>a</h1><h2>" + name + name + "</h2>", true},
		{"a long text in nested headings", "<h1>a</h1>" + strings.Repeat("<h2><div>", 10) + name, false},
		{"ordinary", "<title>" + strings.Repeat("t", 300) + "</title><h1>a</h1>" + strings.Repeat("<h2>b</h2>", 1000), true},
		{"many headings", "<title>t</title><h1>a</h1>" + strings.Repeat("<h2>b</h2>", 100_000), true},
		{"a long title", "<title>" + strings.Repeat("t", 1<<20) + "</title><h1>a</h1><h2>b</h2>", true},
		{"both", "<title>" + strings.Repeat("t", 1<<20) + "</title><h1>a</h1>" + strings.Repeat("<h2>b</h2>", 100), false},
	} {
		doc, err := parseHTML([]byte(c.src))
		if err != nil {
			t.Fatal(err)
		}
		boundPage(doc)
		h1 := first(doc, func(n *html.Node) bool { return n.Data == "h1" })
		h2 := first(doc, func(n *html.Node) bool { return n.Data == "h2" })
		if (h1 != nil) != c.kept || (h2 != nil) != c.kept {
			t.Errorf("%s: h1 %v, h2 %v, want kept %v", c.name, h1 != nil, h2 != nil, c.kept)
		}
	}
}

// What the library resolves is short even where the cost is missed: it
// gets no address over maxBase, and an ordinary query changes no link.
func TestReadableAddress(t *testing.T) {
	para := strings.Repeat("<p>Some words here, with commas, and more words, to look like an article, long enough for its text to count.</p>", 5)
	src := []byte("<body><article>" + para + "<p>Words and <a href=next>one</a>, <a href='?q=2'>two</a>.</p>" + para)
	for _, c := range []struct{ path, one, two string }{
		{"/a/page?q=1", "https://x.test/a/next", "https://x.test/a/page?q=2"},
		{"/a/page?q=" + strings.Repeat("q", 3*maxBase), "https://x.test/a/next", "https://x.test/a/page?q=2"},
		{"/a/" + strings.Repeat("p", maxBase), "next", "?q=2"},
	} {
		_, text, err := readable(src, parse(t, "https://x.test"+c.path))
		if want := "[one](" + c.one + "), [two](" + c.two + ")"; err != nil || !strings.Contains(text, want) {
			t.Errorf("%.30s: no %s in\n%.900s\n%v", c.path, want, text, err)
		}
	}
}

// The texts and links of a feed's items are cut at their limits, in both
// formats.
func TestFeedSizes(t *testing.T) {
	words, long := strings.Repeat("word ", 500), "https://x.test/"+strings.Repeat("b", maxLinkURL)
	for name, src := range map[string]string{
		"RSS":     "<rss><channel><title>" + words + "</title><item><title>" + words + "</title><link>" + long + "</link><description>" + words + "</description></item></channel></rss>",
		"encoded": "<rss xmlns:content='http://purl.org/rss/1.0/modules/content/'><channel><title>" + words + "</title><item><title>" + words + "</title><guid>" + long + "</guid><content:encoded>" + words + "</content:encoded></item></channel></rss>",
		"Atom":    "<feed xmlns='http://www.w3.org/2005/Atom'><title>" + words + "</title><entry><title>" + words + "</title><link href='" + long + "'/><content>" + words + "</content></entry></feed>",
	} {
		f, err := ParseFeed([]byte(src), "", parse(t, "https://x.test/"))
		if err != nil || len(f.Items) != 1 {
			t.Errorf("%s: %d items, %v", name, len(f.Items), err)
			continue
		}
		it := f.Items[0]
		for what, n := range map[string][2]int{"title": {utf8.RuneCountInString(it.Title), maxResultTitle}, "summary": {utf8.RuneCountInString(it.Summary), maxSnippet},
			"the feed's title": {utf8.RuneCountInString(f.Title), maxResultTitle}, "feed": {utf8.RuneCountInString(it.Feed), maxResultTitle}} {
			if n[0] > n[1] || n[0] < n[1]/2 {
				t.Errorf("%s: %s of %d characters, limit %d", name, what, n[0], n[1])
			}
		}
		if it.URL != "" {
			t.Errorf("%s: a link of %d bytes", name, len(it.URL))
		}
	}
}

// Every path that reads a body whole refuses one over MaxBody with a
// *TooLargeError, whose text says so without an address; a header block
// has its limit too.
func TestBodyLimits(t *testing.T) {
	mux := http.NewServeMux()
	big := func(ct, head, unit string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", ct)
			io.WriteString(w, head+strings.Repeat(unit, (MaxBody+1000)/len(unit)))
		}
	}
	mux.HandleFunc("/feed", big("application/rss+xml", "<rss><channel>", "<item/>"))
	mux.HandleFunc("/page", big("text/html", "<html><body>", "<p>x</p>"))
	mux.HandleFunc("/get", big("text/plain", "", "x"))
	mux.HandleFunc("/hn/", big("application/json", `{"hits": [`, "    "))
	mux.HandleFunc("/wiki/", big("application/json", `{"query": `, "    "))
	mux.HandleFunc("/tavily/", big("application/json", `{"results": [`, "    "))
	mux.HandleFunc("/searx/", big("application/json", `{"results": [`, "    "))
	mux.HandleFunc("/headers", func(w http.ResponseWriter, _ *http.Request) {
		for i := range 200 {
			w.Header().Set(fmt.Sprint("X-", i), strings.Repeat("h", 10_000))
		}
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	site := "http://site.test:" + parse(t, srv.URL).Port()
	c := NewClient(Options{Resolver: fakeResolver{"site.test": {netip.MustParseAddr("127.0.0.1")}},
		Sources: Sources{HN: site + "/hn", Wikipedia: site + "/wiki", Tavily: site + "/tavily"}})
	r := Rules{Private: onlySite}
	sel, _ := ParseSelector("p")
	search := func(src string, p *Provider) func(context.Context) error {
		return func(ctx context.Context) error {
			_, err := c.Search(ctx, SearchReq{Query: "x", Source: src}, p, r)
			return err
		}
	}
	for name, do := range map[string]func(context.Context) error{
		"feed":          func(ctx context.Context) error { _, err := c.Feed(ctx, site+"/feed", r); return err },
		"page":          func(ctx context.Context) error { _, err := c.ExtractPage(ctx, site+"/page", nil, r); return err },
		"page selector": func(ctx context.Context) error { _, err := c.ExtractPage(ctx, site+"/page", sel, r); return err },
		"plain page":    func(ctx context.Context) error { _, err := c.ExtractPage(ctx, site+"/get", nil, r); return err },
		"get":           func(ctx context.Context) error { _, err := c.Get(ctx, Request{URL: site + "/get"}, r); return err },
		"hn":            search(SourceHN, nil),
		"wikipedia":     search(SourceWikipedia, nil),
		"tavily":        search(SourceWeb, &Provider{Kind: ProviderTavily, Key: secret.NewValue("provider:search/tavily", "tvly-x")}),
		"searxng":       search(SourceWeb, &Provider{Kind: ProviderSearXNG, URL: site + "/searx"}),
	} {
		err := do(t.Context())
		if !errors.As(err, new(*TooLargeError)) || !strings.Contains(fmt.Sprint(err), "is larger than 5 MB") || strings.Contains(fmt.Sprint(err), "://") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := c.Get(t.Context(), Request{URL: site + "/headers"}, r); err == nil {
		t.Error("2 MB of headers were taken")
	}
}

// A search service that gives more, or longer, than it was asked for.
func TestSearchLimits(t *testing.T) {
	words, long := strings.Repeat("word ", 500), "https://a.example/"+strings.Repeat("b", maxLinkURL)
	mux := http.NewServeMux()
	answer := func(p, head, first, unit, tail string) {
		mux.HandleFunc(p, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, head+first+numbered(unit, 60)+tail)
		})
	}
	res := `{"title": "` + words + `", "url": "https://a.example/%d", "content": "` + words + `"},`
	answer("/tavily/", `{"results": [`, `{"title": "L", "url": "`+long+`"},`, res, `{"title": "end"}]}`)
	answer("/searx/", `{"results": [`, `{"title": "L", "url": "`+long+`"},`, res, `{"title": "end"}]}`)
	answer("/wiki/", `{"query": {"search": [`, "", `{"title": "`+words+`", "snippet": "`+words+`", "pageid": %d},`, `{"title": "end"}]}}`)
	answer("/hn/", `{"hits": [`, `{"title": "I", "objectID": "`+strings.Repeat("7", 1<<20)+`"}, {"title": "L", "url": "`+long+`", "objectID": "1"},`,
		`{"title": "`+words+`", "url": "https://a.example/%d", "objectID": "2"},`, `{"title": "end", "objectID": "3"}]}`)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	site := "http://site.test:" + parse(t, srv.URL).Port()
	c := NewClient(Options{Resolver: fakeResolver{"site.test": {netip.MustParseAddr("127.0.0.1")}},
		Sources: Sources{HN: site + "/hn", Wikipedia: site + "/wiki", Tavily: site + "/tavily"}})
	for name, q := range map[string]struct {
		src string
		p   *Provider
	}{
		"hn": {SourceHN, nil}, "wikipedia": {SourceWikipedia, nil},
		"tavily":  {SourceWeb, &Provider{Kind: ProviderTavily, Key: secret.NewValue("provider:search/tavily", "tvly-x")}},
		"searxng": {SourceWeb, &Provider{Kind: ProviderSearXNG, URL: site + "/searx"}},
	} {
		got, err := c.Search(t.Context(), SearchReq{Query: "x", Source: q.src, Limit: 1000}, q.p, Rules{Private: onlySite})
		if err != nil || len(got.Results) != MaxSearchLimit {
			t.Errorf("%s: %d results, %v", name, len(got.Results), err)
			continue
		}
		cut := 0
		for _, r := range got.Results {
			if utf8.RuneCountInString(r.Title) > maxResultTitle || utf8.RuneCountInString(r.Snippet) > maxSnippet || len(r.URL) > maxLinkURL {
				t.Errorf("%s: title %d, snippet %d, URL %d", name, len(r.Title), len(r.Snippet), len(r.URL))
			}
			if strings.HasSuffix(r.Title, "…") {
				cut++
			}
		}
		if cut < MaxSearchLimit-2 {
			t.Errorf("%s: %d titles cut", name, cut)
		}
	}
}

func TestParseSpan(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	for s, want := range map[string]time.Time{
		"3660h": now.Add(-3660 * time.Hour), "3660d": now.AddDate(0, 0, -3660), "3660w": now.AddDate(0, 0, -7*3660),
		"3m": now.AddDate(0, -3, 0), "9999m": now.AddDate(0, -9999, 0), "2y": now.AddDate(-2, 0, 0), "9999y": now.AddDate(-9999, 0, 0),
	} {
		if got, err := ParseSpan(s, now); err != nil || !got.Equal(want) {
			t.Errorf("%s: %v, %v", s, got, err)
		}
	}
	for _, s := range []string{"3661h", "8760h", "4000d", "3661w", "10000m", "10000y", "99999999999999999999d"} {
		if _, err := ParseSpan(s, now); err == nil || !strings.Contains(err.Error(), "up to 3660") {
			t.Errorf("%s: %v", s, err)
		}
	}
	// read_feed takes no months, so a model isn't misread.
	if _, err := ParseSince("3m", now); err == nil {
		t.Error("ParseSince takes 3m")
	}
}
