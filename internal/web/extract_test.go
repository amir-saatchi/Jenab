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
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/http/httpguts"
)

const newsPage = `<!doctype html><html><head><title> News &amp; more </title><base href="/en/"></head><body>
<svg><title>icon</title></svg>
<ul class="news">
 <li><a href="/a/1?x=1&amp;y=2"><img src="i.png"></a><h2><a href="/a/1?x=1&amp;y=2">First
   story</a></h2><p>Line one<br>line  two</p><script>bad()</script></li>
 <li><h2><a href="b">Second</a></h2><a href="javascript:x()">js</a><a href="#top">top</a><a href="mailto:a@b.test">m</a><a href="https://user:pw@other.test/z">Z</a></li>
</ul>
<table><tr><td>a</td><td>b</td></tr><tr><td>c</td><td>d</td></tr></table>
<script type="application/ld+json">{"a": [1,
 2]}</script><template><p>hidden</p></template></body></html>`

func TestExtractSelector(t *testing.T) {
	run := func(css string) Extract {
		t.Helper()
		sel, err := ParseSelector(css)
		if err != nil {
			t.Fatal(err)
		}
		u, _ := url.Parse("https://site.test/news/index.html")
		x, err := extract(t.Context(), []byte(newsPage), u, sel)
		if err != nil {
			t.Fatal(err)
		}
		return x
	}
	x := run(".news li")
	if want := "First story\nLine one\nline two\nSecond\njstopmZ"; x.Text != want {
		t.Errorf("text %q, want %q", x.Text, want)
	}
	if x.Title != "News & more" || x.Matches != 2 {
		t.Errorf("title %q, %d matches", x.Title, x.Matches)
	}
	want := []Link{{"First story", "https://site.test/a/1?x=1&y=2"}, {"Second", "https://site.test/en/b"}, {"Z", "https://other.test/z"}}
	if !slices.Equal(x.Links, want) {
		t.Errorf("links %+v", x.Links)
	}
	for css, text := range map[string]string{
		"h2":                                 "First story\nSecond",
		"tr":                                 "a b\nc d",
		"td":                                 "a\nb\nc\nd",
		`script[type="application/ld+json"]`: "{\"a\": [1,\n 2]}",
		"h5":                                 "",
	} {
		if x := run(css); x.Text != text {
			t.Errorf("%s: %q, want %q", css, x.Text, text)
		}
	}

	// Without an address only whole links stay.
	sel, _ := ParseSelector("body")
	x, err := ExtractHTML(t.Context(), newsPage, sel)
	if err != nil || len(x.Links) != 1 || x.Links[0].URL != "https://other.test/z" {
		t.Errorf("links %+v, %v", x.Links, err)
	}
	if _, err := ExtractHTML(t.Context(), strings.Repeat("x", MaxBody+1), sel); !errors.As(err, new(*TooLargeError)) {
		t.Errorf("over the limit: %v", err)
	}
}

func TestExtractReadable(t *testing.T) {
	_, c, port := server(t)
	site := "http://site.test:" + port
	x, err := c.ExtractPage(t.Context(), site+"/article", nil, Rules{Private: onlySite})
	if err != nil {
		t.Fatal(err)
	}
	if x.Title != "Laptop X review" || !strings.Contains(x.Text, "| Laptop X 15 | 1,299 EUR |") || x.NeedsJavaScript {
		t.Errorf("%+v", x)
	}
	if !slices.ContainsFunc(x.Links, func(l Link) bool { return l.URL == site+"/specs" && l.Text != "" }) {
		t.Errorf("links %+v", x.Links)
	}
	if x, err = c.ExtractPage(t.Context(), site+"/text", nil, Rules{Private: onlySite}); err != nil || x.Text != "plain words" {
		t.Errorf("text: %+v, %v", x, err)
	}
	sel, _ := ParseSelector("p")
	if _, err = c.ExtractPage(t.Context(), site+"/text", sel, Rules{Private: onlySite}); !errors.Is(err, ErrNotPage) {
		t.Errorf("selector on text: %v", err)
	}
	if _, err = c.ExtractPage(t.Context(), site+"/big", nil, Rules{Private: onlySite}); !errors.As(err, new(*TooLargeError)) {
		t.Errorf("big: %v", err)
	}

	// A page whose address isn't known.
	x, err = ExtractHTML(t.Context(), "<title>T</title><article><h1>H</h1>"+strings.Repeat("<p>Some words that make a paragraph long enough to be read, with <a href='/r'>r</a> and <a href='https://o.test/x'>o</a>.</p>", 8)+"</article>", nil)
	if err != nil || !strings.Contains(x.Text, "Some words") || len(x.Links) != 1 || x.Links[0].URL != "https://o.test/x" || x.NeedsJavaScript {
		t.Errorf("html: %+v, %v", x, err)
	}
	if x, err = ExtractHTML(t.Context(), "", nil); err != nil || !x.NeedsJavaScript {
		t.Errorf("empty: %+v, %v", x, err)
	}
}

// Pages made to be slow for the extraction: 5 MB of one thing.
func TestExtractHostile(t *testing.T) {
	fill := func(head, unit string) string {
		return head + strings.Repeat(unit, (MaxBody-len(head))/len(unit))
	}
	all, _ := ParseSelector("body")
	for name, src := range map[string]string{
		"links":        fill("", "<a href=/x>y</a>"),
		"nested links": fill(strings.Repeat("<a href=/q><object>", 150), "<b></b>"),
		"spaces":       fill("<p>", " "),
		"deep":         fill(strings.Repeat("<div>", 400), "<i>x</i>"),
		"one href":     "<a href='https://x.test/" + strings.Repeat("a", 5_000_000) + "'>x</a>",
		"blocks":       fill("", "<p>x"),
	} {
		start := time.Now()
		x, err := ExtractHTML(t.Context(), src, all)
		d := time.Since(start)
		if err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if d > 20*time.Second || len(x.Links) > maxLinks {
			t.Errorf("%s: %v, %d links", name, d, len(x.Links))
		}
		t.Logf("%s: %v", name, d.Round(time.Millisecond))
	}
}

// headerServer answers any path with the headers it got, redirecting to
// the "to" of its query first.
func headerServer(t *testing.T) (c *Client, port string, seen func() []http.Header) {
	var got []http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := r.Header.Clone()
		h.Set("Host", r.Host)
		got = append(got, h)
		if to := r.URL.Query().Get("to"); to != "" {
			code := http.StatusFound
			if r.URL.Query().Get("code") == "307" {
				code = http.StatusTemporaryRedirect
			}
			http.Redirect(w, r, to, code)
			return
		}
		w.Header().Set("X-Answer", "a")
		fmt.Fprint(w, "ok")
	}))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	local := []netip.Addr{netip.MustParseAddr("127.0.0.1")}
	c = NewClient(Options{Resolver: fakeResolver{"site.test": local, "other.test": local}})
	return c, u.Port(), func() []http.Header { g := got; got = nil; return g }
}

func all(string) bool { return true }

func TestHeadersStayOnTheOrigin(t *testing.T) {
	c, port, seen := headerServer(t)
	site, other := "http://site.test:"+port, "http://other.test:"+port
	get := func(u string) []http.Header {
		t.Helper()
		_, err := c.Get(t.Context(), Request{URL: u, Header: http.Header{"X-Key": {"k"}, "Authorization": {"Bearer b"}, "Accept": {"text/csv"}}}, Rules{Private: all})
		if err != nil {
			t.Fatal(err)
		}
		return seen()
	}
	hop := func(u, to string) string { return u + "/?to=" + url.QueryEscape(to) }
	check := func(name string, h http.Header, has bool) {
		t.Helper()
		if got := h.Get("X-Key") != "" && h.Get("Authorization") != ""; got != has {
			t.Errorf("%s: headers %v, want the step's: %t", name, h, has)
		}
		if h.Get("Accept") != "text/csv" || h.Get("User-Agent") != DefaultUserAgent() {
			t.Errorf("%s: %v", name, h)
		}
		if !has && h.Get("Referer") != "" {
			t.Errorf("%s: a Referer went to another host: %s", name, h.Get("Referer"))
		}
	}
	hs := get(hop(site, "/end"))
	check("same host, first", hs[0], true)
	check("same host, second", hs[1], true)

	hs = get(hop(site, hop(other, site+"/end")))
	if len(hs) != 3 {
		t.Fatal(len(hs), "requests")
	}
	check("first", hs[0], true)
	check("other host", hs[1], false)
	check("back again", hs[2], false)
}

// A request with a body isn't sent on to another host or port.
func TestBodyStaysOnTheOrigin(t *testing.T) {
	c, port, seen := headerServer(t)
	site := "http://site.test:" + port
	for to, want := range map[string]int{site + "/end": 2, "http://other.test:" + port + "/end": 1} {
		_, done, err := c.send(t.Context(), site+"/?code=307&to="+url.QueryEscape(to), nil, []byte("{}"), Rules{Private: all})
		if err == nil {
			done()
		}
		var re *RedirectError
		if got := len(seen()); got != want || (want == 1) != errors.As(err, &re) {
			t.Errorf("to %s: %d requests, %v", to, got, err)
		}
	}
}

func TestKeepsHeaders(t *testing.T) {
	for _, c := range []struct {
		from, to string
		want     bool
	}{
		{"https://a.test/x", "https://a.test:443/y", true},
		{"https://a.test/x", "https://A.test/y", true},
		{"http://a.test/x", "https://a.test/y", true},
		{"https://a.test/x", "http://a.test/y", false},
		{"https://a.test/x", "https://a.test:8443/y", false},
		{"http://a.test:8080/x", "https://a.test/y", false},
		{"https://a.test/x", "https://b.a.test/y", false},
	} {
		from, _ := url.Parse(c.from)
		to, _ := url.Parse(c.to)
		if got := keepsHeaders(from, to); got != c.want {
			t.Errorf("%s → %s: %t", c.from, c.to, got)
		}
	}
}

func TestCheckHeader(t *testing.T) {
	for _, n := range []string{"X-Key", "accept", "Authorization", "Cookie"} {
		if err := CheckHeader(n, "v"); err != nil {
			t.Error(err)
		}
	}
	for _, n := range []string{"Host", "user-agent", "Accept-Encoding", "Content-Length", "a b", "", "x:y", "transfer-encoding"} {
		if CheckHeader(n, "v") == nil {
			t.Errorf("%q is allowed", n)
		}
	}
	err := CheckHeader("X-Key", "secret\r\nX: y")
	if err == nil || strings.Contains(err.Error(), "secret") {
		t.Errorf("a line break: %v", err)
	}
}

// CheckHeader has its own copy of httpguts' checks, which net/http uses.
func TestCheckHeaderAsHTTP(t *testing.T) {
	for b := range 256 {
		c := string([]byte{byte(b)})
		if got, want := CheckHeader("x"+c, "v") == nil, httpguts.ValidHeaderFieldName("x"+c); got != want {
			t.Errorf("name with %q: %v, net/http %v", c, got, want)
		}
		if got, want := CheckHeader("X-Key", "a"+c+"b") == nil, httpguts.ValidHeaderFieldValue("a"+c+"b"); got != want {
			t.Errorf("value with %q: %v, net/http %v", c, got, want)
		}
	}
}

func TestGetAndOpen(t *testing.T) {
	_, c, port := server(t)
	site := "http://site.test:" + port
	r := Rules{Private: onlySite}
	if _, err := c.Get(t.Context(), Request{URL: site + "/big"}, r); !errors.As(err, new(*TooLargeError)) {
		t.Errorf("big: %v", err)
	}
	var se *StatusError
	if _, err := c.Get(t.Context(), Request{URL: site + "/missing"}, r); !errors.As(err, &se) || se.Status != 404 {
		t.Errorf("missing: %v", err)
	}
	got, err := c.Get(t.Context(), Request{URL: site + "/missing", AnyStatus: true}, r)
	if err != nil || got.Status != 404 || len(got.Body) == 0 {
		t.Errorf("any status: %+v, %v", got, err)
	}
	if _, err := c.Get(t.Context(), Request{URL: site + "/text", Header: http.Header{"Host": {"x"}}}, r); err == nil {
		t.Error("a Host header is allowed")
	}
	if _, err := c.Get(t.Context(), Request{URL: "file:///c:/x"}, r); !errors.As(err, new(*BlockedError)) {
		t.Errorf("file: %v", err)
	}
	s, err := c.Open(t.Context(), Request{URL: site + "/big"}, r)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if n, err := io.Copy(io.Discard, s); err != nil || n != 6<<20 {
		t.Errorf("stream: %d, %v", n, err)
	}
}

// A cancel ends the readable mode at once, though the library goes on.
func TestExtractCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	stop := make(chan struct{})
	defer close(stop)
	go cancel()
	if _, err := abandon(ctx, func() (int, error) { <-stop; return 1, nil }); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled: %v", err)
	}
	if _, err := abandon(t.Context(), func() (int, error) { panic("x") }); err == nil {
		t.Error("a panic gave no error")
	}
}
