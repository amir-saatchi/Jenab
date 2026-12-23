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

	"github.com/amir-saatchi/jenab/internal/secret"
	"github.com/amir-saatchi/jenab/internal/webpage"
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

// A feed at a very long address, as a redirect can give it, doesn't grow by
// a copy of it for each relative link.
func TestLongFeedAddress(t *testing.T) {
	const limit = 60 << 20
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
			if n < webpage.MaxBase-100 && !strings.HasSuffix(f.Items[0].URL, "a/x") {
				t.Errorf("feed at %d: link %.60q", n, f.Items[0].URL)
			}
		}
	}
	// A link that would be short, as /x is, shows that a base over
	// webpage.MaxBase isn't used at all: resolving against one takes time
	// for each link.
	at := parse(t, "https://x.test/"+strings.Repeat("a", 300_000)+"/page")
	f, err := ParseFeed([]byte("<rss><channel><item><link>/x</link></item><item><link>https://y.test/z</link></item></channel></rss>"), "", at)
	if err != nil || f.Items[0].URL != "" || f.Items[1].URL != "https://y.test/z" || f.Items[0].Feed != "x.test" {
		t.Errorf("a feed at a long address: %.200v, %v", f.Items, err)
	}
}

// The texts and links of a feed's items are cut at their limits, in both
// formats.
func TestFeedSizes(t *testing.T) {
	words, long := strings.Repeat("word ", 500), "https://x.test/"+strings.Repeat("b", webpage.MaxLinkURL)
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
	words, long := strings.Repeat("word ", 500), "https://a.example/"+strings.Repeat("b", webpage.MaxLinkURL)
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
			if utf8.RuneCountInString(r.Title) > maxResultTitle || utf8.RuneCountInString(r.Snippet) > maxSnippet || len(r.URL) > webpage.MaxLinkURL {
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
