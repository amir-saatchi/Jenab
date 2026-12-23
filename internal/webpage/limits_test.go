package webpage

import (
	"fmt"
	"net/url"
	"runtime"
	"strings"
	"testing"
	"unicode/utf8"

	readability "codeberg.org/readeck/go-readability/v2"
	"golang.org/x/net/html"

	"github.com/amir-saatchi/jenab/internal/webcheck"
)

// Each limit on what a page adds up to (P4-06 review round 1).

// extract reads a page with its links, as html.extract does.
func extract(page []byte, u *url.URL, sel *webcheck.Selector) (Extract, error) {
	return Read(Request{Page: page, URL: u, Selector: sel, Links: true})
}

// extractHTML is extract for a page whose address isn't known.
func extractHTML(page string, sel *webcheck.Selector) (Extract, error) {
	return extract([]byte(page), &url.URL{}, sel)
}

// readable reads a page's text, as fetch_page does.
func readable(page []byte, u *url.URL) (title, text string, err error) {
	x, err := Read(Request{Page: page, URL: u})
	return x.Title, x.Text, err
}

func parseHTML(page []byte) (*html.Node, error) { return html.Parse(strings.NewReader(string(page))) }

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

// At most MaxLinks links are kept, whether the selector matches the links
// themselves or what holds them, and in readable mode.
func TestLinkLimit(t *testing.T) {
	const n = 50_000
	src := `<base href="https://x.test/` + strings.Repeat("a", 4000) + `/"><body><ul>` + numbered("<li><a class=t href=%d>y</a></li>", n) + "</ul>"
	for _, css := range []string{"a", "a.t", "li > a", "li", "ul", "body", "h1, a"} {
		sel, err := webcheck.ParseSelector(css)
		if err != nil {
			t.Fatal(err)
		}
		for _, base := range []string{src, strings.Replace(src, strings.Repeat("a", 4000), strings.Repeat("a", 2000), 1), strings.Replace(src, strings.Repeat("a", 4000), "a", 1)} {
			want := MaxLinks
			if base == src {
				want = 0 // a base over MaxBase isn't used
			}
			var x Extract
			size := kept(func() any {
				x, err = extractHTML(base, sel)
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
	x, err := extract([]byte("<body><article>"+numbered(para, 2*MaxLinks)), parse(t, "https://x.test/"), nil)
	if err != nil || len(x.Links) != MaxLinks {
		t.Errorf("readable: %d links, %v", len(x.Links), err)
	}
}

// A link's address and text are cut or left out at their limits.
func TestLinkSizes(t *testing.T) {
	long := strings.Repeat("b", MaxLinkURL)
	src := `<title>` + strings.Repeat("t ", 500) + `</title><body><article>` + strings.Repeat("<p>Some words here, with commas, to look like an article, long enough to count.</p>", 5) +
		`<p>And <a href="https://x.test/` + long + `">too long</a>, <a href="https://x.test/` + strings.Repeat("é", MaxLinkURL/4) + `">too long once encoded</a>, <a href="https://x.test/ok">` + strings.Repeat("word ", 200) + `</a>.</p></article>`
	body, _ := webcheck.ParseSelector("body")
	for name, sel := range map[string]*webcheck.Selector{"readable": nil, "selector": body} {
		x, err := extractHTML(src, sel)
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

// A page at a very long address, as a redirect can give it, doesn't grow by
// a copy of it for each relative link.
func TestLongAddress(t *testing.T) {
	const limit = 60 << 20 // the page has about 40,000 relative addresses
	para := "<p>Some words here, with commas, and more words, to look like an article. <a href=x%d>y</a><img src=i.png srcset='a.png 1x, b.png 2x'></p>"
	page := []byte("<body><article>" + numbered(para, 10_000))
	for _, n := range []int{100, 2000, 4000} {
		u := parse(t, "https://x.test/"+strings.Repeat("a", n)+"/page")
		var x Extract
		var err error
		if size := kept(func() any { x, err = extract(page, u, nil); return x }); size > limit || err != nil {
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
	// A link that would be short, as /x is, shows that a base over MaxBase
	// isn't used at all: resolving against one takes time for each link.
	at := parse(t, "https://x.test/"+strings.Repeat("a", 300_000)+"/page")
	sel, _ := webcheck.ParseSelector("a")
	x, err := extract([]byte("<a href=/x>x</a><a href=https://y.test/z>z</a>"), at, sel)
	if err != nil || len(x.Links) != 1 || x.Links[0].URL != "https://y.test/z" {
		t.Errorf("links at a long address: %.200v, %v", x.Links, err)
	}
	// Every place an address can stand in counts.
	for src, want := range map[string]int{
		"<a href=x>": 1,
		"<img srcset='" + strings.Repeat("a.png 1x, ", 500) + "'>":                      500,
		"<noscript><p><img srcset='" + strings.Repeat("a, ", 500) + "'></p></noscript>": 500,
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
	if got := LinkBase(parse(t, "https://x.test/a/b?q="+strings.Repeat("q", 3000))).String(); got != "https://x.test/a/b" {
		t.Errorf("base %.80s", got)
	}
}

// What a <noscript> holds besides a single picture never reaches the text,
// so a page with much of it keeps its relative links.
func TestLongNoscriptKeepsLinks(t *testing.T) {
	u := parse(t, "https://x.test/a/page")
	marks := strings.Repeat("a=b, c &amp; ", maxAddresses/len("https://x.test/a/page")/2) // three each
	for name, in := range map[string]string{
		"text":                 marks,
		"many of them":         strings.Repeat(marks[:len(marks)/1000]+"<b>w</b></noscript><p>Some words.</p><noscript>", 1000),
		"a frame and its text": "<iframe src='/t?a=1&amp;b=2'></iframe>" + marks,
		"two pictures":         "<img src=/a.png><img src=/b.png alt='" + marks + "'>",
	} {
		x, err := extract([]byte("<body><article><p>Some words, and <a href=/next>a link</a>.</p>"+strings.Repeat("<p>Some words here, with commas, and more words, to look like an article.</p>", 5)+"<noscript>"+in+"</noscript></article>"), u, nil)
		if err != nil || !strings.Contains(x.Text, "[a link](https://x.test/next)") {
			t.Errorf("%s: %.200s, %v", name, x.Text, err)
		}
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
	long := parse(t, "https://x.test/"+strings.Repeat("a", 1500)+"/page") // shorter than MaxBase
	fill := strings.Repeat("<a href=x></a>", maxAddresses/1500)
	for name, read := range map[string]func() (string, error){
		"no address": func() (string, error) { x, err := extractHTML(src, nil); return x.Text, err },
		"a long address": func() (string, error) {
			x, err := extract([]byte(src+fill), long, nil)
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
	x, err := extract([]byte(src), parse(t, "https://x.test/a/b?old=1"), nil)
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

// A page with much JSON-LD about the article keeps its headings, and its
// title, which is its only h1 when the title element is short.
func TestMuchJSONLD(t *testing.T) {
	words := strings.Repeat("Words, and more. ", 25_000)
	ld := `<script type="application/ld+json">{"@context": "https://schema.org", "@type": "Product", "name": "p", "description": "` + words + `", "review": [{"name": "good", "reviewBody": "` + words + `"}]}</script>`
	meta := "<title>Site</title><meta name=description content='" + words + "'><meta property=og:image content='" + words + "'>"
	rich := meta + ld + "<body><article><h1>The long title of this very page</h1>" + strings.Repeat("<h2>Part</h2><p>Some words here, with commas, and more words, to look like an article, long enough for its text to count.</p>", 30)
	title, text, err := readable([]byte(rich), parse(t, "https://x.test/"))
	if err != nil || title != "The long title of this very page" || strings.Count(text, "\n## Part\n") < 29 {
		t.Errorf("a page with much JSON-LD: title %q, %v, %.300s", title, err, text)
	}
}

// What the library resolves is short even where the cost is missed: it
// gets no address over MaxBase, and an ordinary query changes no link.
func TestReadableAddress(t *testing.T) {
	para := strings.Repeat("<p>Some words here, with commas, and more words, to look like an article, long enough for its text to count.</p>", 5)
	src := []byte("<body><article>" + para + "<p>Words and <a href=next>one</a>, <a href='?q=2'>two</a>.</p>" + para)
	for _, c := range []struct{ path, one, two string }{
		{"/a/page?q=1", "https://x.test/a/next", "https://x.test/a/page?q=2"},
		{"/a/page?q=" + strings.Repeat("q", 3*MaxBase), "https://x.test/a/next", "https://x.test/a/page?q=2"},
		{"/a/" + strings.Repeat("p", MaxBase), "next", "?q=2"},
	} {
		_, text, err := readable(src, parse(t, "https://x.test"+c.path))
		if want := "[one](" + c.one + "), [two](" + c.two + ")"; err != nil || !strings.Contains(text, want) {
			t.Errorf("%.30s: no %s in\n%.900s\n%v", c.path, want, text, err)
		}
	}
}
