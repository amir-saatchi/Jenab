package web

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"
)

func feedURL(s *services, name string) string {
	return "http://feeds.test:" + s.port + "/feeds/" + name
}

func TestFeedRSS2(t *testing.T) {
	s := newServices(t)
	f, err := s.client().Feed(t.Context(), feedURL(s, "rss2.xml"), testHosts)
	if err != nil {
		t.Fatal(err)
	}
	if f.Title != "Coin Desk Test & Friends" || len(f.Items) != 4 {
		t.Fatalf("title %q, %d items", f.Title, len(f.Items))
	}
	want := []FeedItem{
		{Title: "Bitcoin rises above $90,000", URL: "https://news.example.com/markets/bitcoin-rises",
			Summary: "Bitcoin rose on Monday as ETF inflows grew.", Published: time.Date(2026, 12, 21, 8, 30, 0, 0, time.UTC)},
		{Title: "Ethereum upgrade date set", URL: "http://feeds.test:" + s.port + "/tech/eth-upgrade", // relative, against the feed
			Summary: "The upgrade is planned for March & needs node updates.", Published: time.Date(2026, 12, 19, 14, 0, 0, 0, time.UTC)},
		{Title: "Regulators publish stablecoin rules", URL: "https://news.example.com/policy/stablecoin-rules", // the guid
			Summary: "The rules cover reserves and audits.", Published: time.Date(2026, 12, 3, 14, 0, 0, 0, time.UTC)}, // EST
		{Title: "Evergreen: what is a blockchain?", URL: "https://news.example.com/learn/blockchain", Summary: "A guide for beginners."},
	}
	for i, w := range want {
		w.Feed = "Coin Desk Test & Friends"
		if g := f.Items[i]; g != w {
			t.Errorf("item %d:\n got %+v\nwant %+v", i, g, w)
		}
	}
}

func TestFeedAtom(t *testing.T) {
	s := newServices(t)
	f, err := s.client().Feed(t.Context(), feedURL(s, "atom.xml"), testHosts)
	if err != nil {
		t.Fatal(err)
	}
	if f.Title != "Release Notes" || len(f.Items) != 3 {
		t.Fatalf("title %q, %d items", f.Title, len(f.Items))
	}
	if g := f.Items[0]; g.URL != "https://releases.example.org/v2.4" || g.Summary != "Faster Bitcoin sync and a new API." ||
		!g.Published.Equal(time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)) {
		t.Errorf("entry 0 %+v", g)
	}
	// XHTML title and content, a relative link, updated as the date.
	if g := f.Items[1]; g.Title != "Security fix 2.3.9" || g.URL != "http://feeds.test:"+s.port+"/feeds/v2.3.9" ||
		g.Summary != "Fixes a crash when sync stops." || !g.Published.Equal(time.Date(2026, 12, 16, 8, 0, 0, 0, time.UTC)) {
		t.Errorf("entry 1 %+v", g)
	}
}

func TestFeedCharsets(t *testing.T) {
	s := newServices(t)
	c := s.client()
	f, err := c.Feed(t.Context(), feedURL(s, "bom-utf8.xml"), testHosts)
	if err != nil {
		t.Fatal(err)
	}
	if f.Title != "خبرهای رمزارز" || f.Items[0].Title != "قیمت بیت\u200cکوین امروز بالا رفت" ||
		!f.Items[0].Published.Equal(time.Date(2026, 12, 20, 2, 30, 0, 0, time.UTC)) {
		t.Errorf("BOM feed: %q %+v", f.Title, f.Items[0])
	}
	for _, name := range []string{"latin1.xml", "latin1-header.xml"} {
		f, err := c.Feed(t.Context(), feedURL(s, name), testHosts)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if f.Title != "Börse Nachrichten" || f.Items[0].Title != "Bitcoin über 90.000 Dollar" ||
			f.Items[0].Summary != "Der Kurs stieg am Montag; Anleger in Zürich und Köln kauften." {
			t.Errorf("%s: %q %+v", name, f.Title, f.Items[0])
		}
	}
}

func TestFeedRDF(t *testing.T) {
	s := newServices(t)
	f, err := s.client().Feed(t.Context(), feedURL(s, "rdf.xml"), testHosts)
	if err != nil {
		t.Fatal(err)
	}
	if f.Title != "Science Wire" || len(f.Items) != 2 {
		t.Fatalf("%+v", f)
	}
	// The second item has no <link>: its rdf:about is the link.
	if g := f.Items[1]; g.URL != "https://science.example.net/2026/12/bitcoin-energy" || !g.Published.Equal(time.Date(2026, 12, 17, 9, 0, 0, 0, time.UTC)) {
		t.Errorf("item 1 %+v", g)
	}
}

func TestFeedErrors(t *testing.T) {
	s := newServices(t)
	c := s.client()
	if _, err := c.Feed(t.Context(), feedURL(s, "page"), testHosts); !errors.Is(err, ErrNotFeed) {
		t.Errorf("HTML page: %v", err)
	}
	var st *StatusError
	if _, err := c.Feed(t.Context(), feedURL(s, "missing.xml"), testHosts); !errors.As(err, &st) || st.Status != 404 {
		t.Errorf("missing: %v", err)
	}
	var be *BlockedError
	if _, err := c.Feed(t.Context(), feedURL(s, "rss2.xml"), Rules{}); !errors.As(err, &be) || !be.Private {
		t.Errorf("private without rules: %v", err)
	}
	if _, err := c.Feed(t.Context(), "file:///etc/passwd", testHosts); !errors.As(err, &be) {
		t.Errorf("file URL: %v", err)
	}
	base, _ := url.Parse("https://x.example/")
	for name, body := range map[string]string{
		"empty":   "",
		"html":    "<html><body>x</body></html>",
		"broken":  "<rss><channel><title>T</title><item><title>A",
		"unknown": `<?xml version="1.0" encoding="x-nope"?><rss/>`,
	} {
		f, err := ParseFeed([]byte(body), "", base)
		if name == "broken" {
			// Lenient, as feed readers are: what parsed is kept.
			if err != nil && !errors.Is(err, ErrNotFeed) {
				t.Errorf("%s: %v", name, err)
			}
			continue
		}
		if err == nil {
			t.Errorf("%s: no error, %+v", name, f)
		}
	}
	// Invalid UTF-8 becomes U+FFFD; a javascript: link is dropped.
	f, err := ParseFeed([]byte("<rss><channel><title>T\xff</title><item><title>A</title><link>javascript:x()</link></item></channel></rss>"), "", base)
	if err != nil || f.Title != "T\uFFFD" || f.Items[0].URL != "" || f.Items[0].Feed != "T\uFFFD" {
		t.Errorf("%+v %v", f, err)
	}
	// A feed with no title is named by its host.
	f, err = ParseFeed([]byte("<feed xmlns='http://www.w3.org/2005/Atom'><entry><title>A</title></entry></feed>"), "", base)
	if err != nil || f.Items[0].Feed != "x.example" {
		t.Errorf("%+v %v", f, err)
	}
}

func TestFilterItems(t *testing.T) {
	d := func(day int) time.Time { return time.Date(2026, 12, day, 12, 0, 0, 0, time.UTC) }
	items := []FeedItem{
		{Title: "Old bitcoin news", Published: d(1)},
		{Title: "Ether update", Summary: "nothing on BTC", Published: d(18)},
		{Title: "No date", Summary: "Bitcoin explained"},
		{Title: "BITCOIN today", Published: d(21)},
		{Title: "Markets", Summary: "bitcoin and gold", Published: d(20)},
		{Title: "Weather", Published: d(20)},
	}
	got := FilterItems(items, FeedFilter{Match: []string{"bitcoin", " BTC ", ""}, Since: d(14)})
	var titles []string
	for _, it := range got {
		titles = append(titles, it.Title)
	}
	if want := "BITCOIN today|Markets|Ether update|No date"; strings.Join(titles, "|") != want {
		t.Errorf("got %v, want %s", titles, want)
	}
	if got := FilterItems(items, FeedFilter{Limit: 2}); len(got) != 2 || got[0].Title != "BITCOIN today" {
		t.Errorf("limit: %+v", got)
	}
	if got := FilterItems(items, FeedFilter{}); len(got) != 6 || got[5].Title != "No date" {
		t.Errorf("all: %+v", got)
	}
}

func TestParseDate(t *testing.T) {
	want := time.Date(2026, 12, 3, 14, 0, 0, 0, time.UTC)
	for _, s := range []string{
		"Thu, 3 Dec 2026 09:00:00 EST", "Thu, 03 Dec 2026 14:00:00 GMT", "Thu, 03 Dec 2026 14:00:00 +0000", "Thu, 3 Dec 2026 14:00:00 Z",
		"2026-12-03T14:00:00Z", "2026-12-03T15:00:00+01:00", "2026-12-03T14:00:00.000Z", "2026-12-03 14:00:00", " 3 Dec 2026 14:00:00 +0000 ",
		"Thu, 03 Dec 26 14:00:00 +0000", "Thu, 3 Dec 2026 14:00 GMT", "2026-12-03T14:00:00",
	} {
		if got := ParseDate(s); !got.Equal(want) {
			t.Errorf("%q: %v", s, got)
		}
	}
	for _, s := range []string{"", "yesterday", "32 Dec 2026"} {
		if got := ParseDate(s); !got.IsZero() {
			t.Errorf("%q: %v", s, got)
		}
	}
}

// Real feeds have stray control bytes and references to them; encoding/xml
// refuses both, so one would fail the whole feed (P4-05 review M1).
func TestFeedControlCharacters(t *testing.T) {
	base, _ := url.Parse("https://x.example/")
	body := "<rss><channel><title>Co\x0bntrol\x1f News\x08</title><item><title>A&#0;B&#x1F;C &#x41;&#8217;</title>" +
		"<description>one\x00two\ttab</description></item></channel></rss>"
	f, err := ParseFeed([]byte(body), "", base)
	if err != nil {
		t.Fatal(err)
	}
	if f.Title != "Control News" || f.Items[0].Title != "ABC A\u2019" || f.Items[0].Summary != "onetwo tab" {
		t.Errorf("%+v", f)
	}
	for in, want := range map[string]string{
		// U+FFFE and U+FFFF aren't XML characters either.
		"a\uFFFEb\uFFFFc&#xFFFE;&#65535;d": "abcd",
		// Any number of digits; past the last character too.
		"a&#000000000000;b&#x00000000000;c&#99999999999999999999999;d": "abcd",
		"&#00000000000065;": "&#00000000000065;",
		// In CDATA and comments a reference is text.
		"&#0;<![CDATA[a&#0;b]]>&#0;<!-- &#0; -->&#0;": "<![CDATA[a&#0;b]]><!-- &#0; -->",
		"&#0;<![CDATA[a&#0;b":                         "<![CDATA[a&#0;b", // to the end when nothing ends it
		"&#0;<!--a&#0;-- >&#0;":                       "<!--a&#0;-- >&#0;",
	} {
		if got := string(xmlChars([]byte(in))); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
	f, err = ParseFeed([]byte("<rss><channel><title>A&#000000000000;&#00000000000066;</title></channel></rss>"), "", base)
	if err != nil || f.Title != "AB" {
		t.Errorf("many digits: %+v %v", f, err)
	}
}

// A feed nested deeper than any real one is refused before the decoder
// keeps every open element (P4-05 review M4).
func TestFeedDepth(t *testing.T) {
	base, _ := url.Parse("https://x.example/")
	deep := func(n int) []byte {
		return []byte("<rss><channel><title>T</title><item><title>" + strings.Repeat("<a>", n) + "x" + strings.Repeat("</a>", n) + "</title></item></channel></rss>")
	}
	f, err := ParseFeed(deep(maxFeedDepth-6), "", base)
	if err != nil || f.Items[0].Title != "x" {
		t.Errorf("within the cap: %+v %v", f, err)
	}
	if _, err := ParseFeed(deep(200_000), "", base); err == nil || !strings.Contains(err.Error(), "nests elements more than 64 deep") {
		t.Errorf("deep: %v", err)
	}
	// Unclosed elements count too.
	if _, err := ParseFeed([]byte("<rss>"+strings.Repeat("<a>", 100)), "", base); err == nil || !strings.Contains(err.Error(), "deep") {
		t.Errorf("unclosed: %v", err)
	}
}

// An extension's element of the same local name, such as media:title or
// media:description, doesn't replace the feed's own (P4-05 review L1).
func TestFeedNamespaces(t *testing.T) {
	base, _ := url.Parse("https://x.example/")
	rss := `<rss xmlns:media="http://search.yahoo.com/mrss/" xmlns:itunes="http://www.itunes.com/dtds/podcast-1.0.dtd"><channel>
<title>Show</title><itunes:title>iTunes name</itunes:title>
<item><media:title>Media first</media:title><title>Real title</title><itunes:title>Episode name</itunes:title>
<description>Real text</description><media:description>Media text</media:description></item>
<item><media:title>Only media</media:title></item></channel></rss>`
	f, err := ParseFeed([]byte(rss), "", base)
	if err != nil || f.Title != "Show" || f.Items[0].Title != "Real title" || f.Items[0].Summary != "Real text" || f.Items[1].Title != "Only media" {
		t.Errorf("rss %+v %v", f, err)
	}
	atom := `<feed xmlns="http://www.w3.org/2005/Atom" xmlns:media="http://search.yahoo.com/mrss/"><title>Atom</title>
<entry><title>Entry</title><media:title>Media</media:title><content>Body</content><media:content url="https://x.example/v.mp4"/></entry></feed>`
	f, err = ParseFeed([]byte(atom), "", base)
	if err != nil || f.Title != "Atom" || f.Items[0].Title != "Entry" || f.Items[0].Summary != "Body" {
		t.Errorf("atom %+v %v", f, err)
	}
}

// since: items without a date, or with one that doesn't read, are kept,
// after the dated ones; the limit is capped at MaxFeedLimit (review L9).
func TestFilterItemsUndatedAndLimit(t *testing.T) {
	base, _ := url.Parse("https://x.example/")
	f, err := ParseFeed([]byte(`<rss><channel><title>T</title>
<item><title>Old</title><pubDate>Mon, 01 Dec 2025 10:00:00 GMT</pubDate></item>
<item><title>Bad date</title><pubDate>sometime last week</pubDate></item>
<item><title>No date</title></item>
<item><title>New</title><pubDate>Mon, 21 Dec 2026 10:00:00 GMT</pubDate></item></channel></rss>`), "", base)
	if err != nil {
		t.Fatal(err)
	}
	var titles []string
	for _, it := range FilterItems(f.Items, FeedFilter{Since: time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)}) {
		titles = append(titles, it.Title)
	}
	if want := "New|Bad date|No date"; strings.Join(titles, "|") != want {
		t.Errorf("got %v, want %s", titles, want)
	}
	many := make([]FeedItem, MaxFeedLimit+50)
	if got := FilterItems(many, FeedFilter{Limit: 10_000}); len(got) != MaxFeedLimit {
		t.Errorf("limit: %d items", len(got))
	}
}

// HTML left unescaped in a feed, with elements nothing closes, doesn't add
// up to a deep feed (review round 2, N1).
func TestFeedSloppyHTML(t *testing.T) {
	base, _ := url.Parse("https://x.example/")
	item := func(desc string) string {
		return "<item><title>A</title><description>" + desc + "</description><link>https://x.example/a</link></item>"
	}
	rss := func(items string) []byte {
		return []byte("<rss><channel><title>T</title>" + items + "</channel></rss>")
	}
	for name, tc := range map[string]struct {
		body    []byte
		items   int
		summary string
	}{
		"a <br> in each item":   {rss(strings.Repeat(item("one<br>two"), 70)), 70, "one two"},
		"70 <br> in one item":   {rss(item("one" + strings.Repeat("<br>", 70) + "two")), 1, "one two"},
		"a <p> in each item":    {rss(strings.Repeat(item("<p>one<img src=x>"), 70)), 70, "one"},
		"70 <p> in one item":    {rss(item(strings.Repeat("<p>x", 70))), 1, strings.TrimSpace(strings.Repeat("x ", 70))},
		"70 <li> in one item":   {rss(item("<ul>" + strings.Repeat("<li><b>x</b>", 70) + "</ul>")), 1, strings.TrimSpace(strings.Repeat("x ", 70))},
		"an unclosed <b>":       {rss(strings.Repeat(item("<b>one"), 70)), 70, "one"},
		"</br>, </p> and <br/>": {rss(strings.Repeat(item("one</br><br/></p>two"), 70)), 70, "one two"},
	} {
		f, err := ParseFeed(tc.body, "", base)
		if err != nil || len(f.Items) != tc.items {
			t.Errorf("%s: %d items, %v", name, len(f.Items), err)
			continue
		}
		last := f.Items[len(f.Items)-1]
		if last.Title != "A" || last.URL != "https://x.example/a" || last.Summary != tc.summary {
			t.Errorf("%s: %+v", name, last)
		}
	}
}

// Hostile text of 1 MB is read in time that grows with its size, not with
// the square of it (review round 3, N14). Each of these takes well under a
// second; the quadratic ones took minutes to hours.
func TestHostileTextTime(t *testing.T) {
	const size = 1 << 20
	base, _ := url.Parse("https://x.example/")
	rep := func(s string) string { return strings.Repeat(s, size/len(s)) }
	feed := func(s string) func() {
		return func() { ParseFeed([]byte("<rss><channel>"+rep(s)), "", base) }
	}
	text := func(s string) func() {
		return func() { cleanText(rep(s), maxSnippet); cleanText("&lt;p&gt;x"+rep(s)+"&lt;/p&gt;", maxSnippet) }
	}
	date := func(s string) func() { return func() { ParseDate(rep(s)) } }
	// Many different letters: punycode's worst case.
	var host strings.Builder
	for i := 0; host.Len() < size; i++ {
		host.WriteRune(rune(0x4E00 + i*7%20000))
	}
	for name, f := range map[string]func(){
		"unclosed comments":    feed("<!--&#65;"),
		"unclosed CDATA":       feed("<![CDATA[&#65;"),
		"references":           feed("&#1"),
		"unclosed <p>":         feed("<p><b></p>"),
		"escaped script":       text("&lt;script&gt;"),
		"escaped script pairs": text("&lt;script&gt;x&lt;/script&gt;"),
		"escaped comments":     text("--&gt;&lt;!--"),
		"escaped open tags":    text("&lt;a x"),
		"escaped end tags":     text("&lt;/b&gt;"),
		"angle brackets":       text("<"),
		"times":                date("10:00 "),
		"times with PM":        date(":00PM"),
		"a link's host":        func() { resultURL("https://" + host.String() + "/") },
		"a host":               func() { Host(&url.URL{Host: host.String()}) },
	} {
		done := make(chan struct{})
		go func() { defer close(done); f() }()
		select {
		case <-done:
		case <-time.After(30 * time.Second):
			t.Errorf("%s: not done after 30 s", name)
		}
	}
}

// At most maxFeedItems items are read, the first in the feed, and the feed
// says so (review round 3, N15).
func TestFeedItemCap(t *testing.T) {
	base, _ := url.Parse("https://x.example/")
	items := func(tag string, n int) string {
		var b strings.Builder
		for i := range n {
			fmt.Fprintf(&b, "<%s><title>n%d</title></%s>", tag, i+1, tag)
		}
		return b.String()
	}
	for name, form := range map[string]struct{ head, tag, tail string }{
		"RSS 2.0": {"<rss><channel><title>T</title>", "item", "</channel></rss>"},
		"RSS 1.0": {"<rdf:RDF xmlns:rdf='http://www.w3.org/1999/02/22-rdf-syntax-ns#'><channel><title>T</title></channel>", "item", "</rdf:RDF>"},
		"Atom":    {"<feed xmlns='http://www.w3.org/2005/Atom'><title>T</title>", "entry", "</feed>"},
	} {
		for _, n := range []int{maxFeedItems, maxFeedItems + 1, 2 * maxFeedItems} {
			f, err := ParseFeed([]byte(form.head+items(form.tag, n)+form.tail), "", base)
			if err != nil {
				t.Errorf("%s, %d items: %v", name, n, err)
				continue
			}
			if f.Title != "T" || len(f.Items) != maxFeedItems || f.Truncated != (n > maxFeedItems) ||
				f.Items[0].Title != "n1" || f.Items[maxFeedItems-1].Title != fmt.Sprint("n", maxFeedItems) {
				t.Errorf("%s, %d items: title %q, %d items, truncated %v", name, n, f.Title, len(f.Items), f.Truncated)
			}
		}
	}
	// A body full of empty items.
	f, err := ParseFeed([]byte("<rss><channel>"+strings.Repeat("<item/>", MaxBody/len("<item/>"))+"</channel></rss>"), "", base)
	if err != nil || len(f.Items) != maxFeedItems || !f.Truncated {
		t.Errorf("empty items: %d, truncated %v, %v", len(f.Items), f.Truncated, err)
	}
}
