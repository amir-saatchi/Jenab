package web

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/secret"
)

// testNow is the tests' clock: Monday 21 December 2026, noon UTC.
var testNow = time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)

const testKey = "tvly-test-0123456789abcdef"

// services is one local server for every search service and feed, with
// what each request asked.
type services struct {
	srv  *httptest.Server
	port string

	mu   sync.Mutex
	reqs []*http.Request
	body map[string]string // the POST bodies, by path
}

func (s *services) last(path string) *http.Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.reqs) - 1; i >= 0; i-- {
		if s.reqs[i].URL.Path == path {
			return s.reqs[i]
		}
	}
	return nil
}

func recorded(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// newServices serves the recorded answers. Each name below resolves to
// 127.0.0.1 through the fake resolver; no test uses real DNS.
func newServices(t *testing.T) *services {
	t.Helper()
	s := &services{body: map[string]string{}}
	mux := http.NewServeMux()
	agentOK := func(w http.ResponseWriter, r *http.Request) bool {
		ua := r.UserAgent()
		if !strings.Contains(ua, "Jenab/") || !strings.Contains(ua, ProjectURL) {
			http.Error(w, "a User-Agent with the app, its version and its URL is required", http.StatusForbidden)
			return false
		}
		return true
	}
	mux.HandleFunc("/w/api.php", func(w http.ResponseWriter, r *http.Request) {
		if !agentOK(w, r) {
			return
		}
		switch strings.Split(r.Host, ".")[0] {
		case "fa":
			w.Write(recorded(t, "search/wikipedia-fa.json"))
		default:
			w.Write(recorded(t, "search/wikipedia-en.json"))
		}
	})
	mux.HandleFunc("/api/v1/search_by_date", func(w http.ResponseWriter, r *http.Request) {
		if agentOK(w, r) {
			w.Write(recorded(t, "search/hn.json"))
		}
	})
	mux.HandleFunc("/search", func(w http.ResponseWriter, r *http.Request) {
		if !agentOK(w, r) {
			return
		}
		if r.Method == http.MethodPost { // Tavily
			if r.Header.Get("Authorization") != "Bearer "+testKey {
				http.Error(w, `{"detail":{"error":"Unauthorized: missing or invalid API key."}}`, http.StatusUnauthorized)
				return
			}
			w.Write(recorded(t, "search/tavily.json"))
			return
		}
		if r.URL.Query().Get("format") != "json" {
			http.Error(w, "format", http.StatusForbidden)
			return
		}
		w.Write(recorded(t, "search/searxng.json"))
	})
	mux.HandleFunc("/searx-html/search", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		io.WriteString(w, "<html><body>Too many requests</body></html>")
	})
	mux.HandleFunc("/limited", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "slow down", http.StatusTooManyRequests)
	})
	mux.HandleFunc("/away", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://elsewhere.test:"+s.port+"/w/api.php", http.StatusFound)
	})
	mux.HandleFunc("/feeds/", func(w http.ResponseWriter, r *http.Request) {
		if !agentOK(w, r) {
			return
		}
		name := strings.TrimPrefix(r.URL.Path, "/feeds/")
		switch name {
		case "page":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			io.WriteString(w, "<!doctype html><html><head><title>Not a feed</title></head><body><p>Hello</p></body></html>")
			return
		case "latin1-header.xml":
			// The header names the charset; the declaration says nothing.
			b := recorded(t, "feeds/latin1.xml")
			b = []byte(strings.Replace(string(b), ` encoding="ISO-8859-1"`, "", 1))
			w.Header().Set("Content-Type", "application/rss+xml; charset=iso-8859-1")
			w.Write(b)
			return
		}
		b, err := os.ReadFile(filepath.Join("testdata", "feeds", name))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/xml")
		w.Write(b)
	})
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.reqs = append(s.reqs, r.Clone(context.Background()))
		if r.Body != nil {
			b, _ := io.ReadAll(r.Body)
			s.body[r.URL.Path] = string(b)
			r.Body = io.NopCloser(strings.NewReader(string(b)))
		}
		s.mu.Unlock()
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(s.srv.Close)
	u, _ := url.Parse(s.srv.URL)
	s.port = u.Port()
	return s
}

// testResolver resolves the test names to 127.0.0.1 and nothing else.
type testResolver struct{}

func (testResolver) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	if strings.HasSuffix(host, ".test") {
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
	}
	return fakeResolver{}.LookupNetIP(context.Background(), "ip", host)
}

func (s *services) client() *Client {
	return NewClient(Options{Resolver: testResolver{}, Now: func() time.Time { return testNow },
		Sources: Sources{
			Wikipedia: "http://{lang}.wiki.test:" + s.port,
			HN:        "http://hn.test:" + s.port,
			Tavily:    "http://tavily.test:" + s.port,
		}})
}

// testHosts lets the test names reach the local server, as the project's
// exceptions would (6.7).
var testHosts = Rules{Private: func(h string) bool { return strings.HasSuffix(h, ".test") }}

func TestSearchWikipedia(t *testing.T) {
	s := newServices(t)
	c := s.client()
	got, err := c.Search(t.Context(), SearchReq{Query: "  interest   rates ", Source: SourceWikipedia, Freshness: FreshWeek, Limit: 2}, nil, testHosts)
	if err != nil {
		t.Fatal(err)
	}
	if got.Lang != "en" || len(got.Results) != 2 {
		t.Fatalf("lang %q, %d results", got.Lang, len(got.Results))
	}
	r := got.Results[0]
	if r.Title != "Interest rate" || r.Snippet != "An interest rate is the amount of interest due per period & more" ||
		r.URL != "http://en.wiki.test:"+s.port+"/wiki/Interest_rate" || !r.Published.IsZero() {
		t.Errorf("first result %+v", r)
	}
	if len(got.Warnings) != 1 || !strings.Contains(got.Warnings[0], "freshness is ignored") {
		t.Errorf("warnings %q", got.Warnings)
	}
	req := s.last("/w/api.php")
	q := req.URL.Query()
	if q.Get("srsearch") != "interest rates" || q.Get("srlimit") != "2" || q.Get("list") != "search" || q.Get("format") != "json" {
		t.Errorf("query %v", q)
	}
	if req.Host != "en.wiki.test:"+s.port {
		t.Errorf("host %q", req.Host)
	}

	// The wiki follows the query's language.
	got, err = c.Search(t.Context(), SearchReq{Query: "بیت‌کوین", Source: SourceWikipedia}, nil, testHosts)
	if err != nil {
		t.Fatal(err)
	}
	if got.Lang != "fa" || got.Results[0].Title != "بیت‌کوین" || len(got.Warnings) != 0 {
		t.Errorf("Persian: %+v", got)
	}
	if h := s.last("/w/api.php").Host; h != "fa.wiki.test:"+s.port {
		t.Errorf("Persian host %q", h)
	}
	// lang picks it.
	if _, err := c.Search(t.Context(), SearchReq{Query: "Bundesbank Zinsen", Source: SourceWikipedia, Lang: "de"}, nil, testHosts); err != nil {
		t.Fatal(err)
	}
	if h := s.last("/w/api.php").Host; h != "de.wiki.test:"+s.port {
		t.Errorf("lang de: host %q", h)
	}
	// A lang that isn't on the list never makes a host.
	n := len(s.reqs)
	for _, lang := range []string{"evil.com/x", "xx", "xx-US", "en.evil", "en-evil.com", "-en", "e n"} {
		_, err := c.Search(t.Context(), SearchReq{Query: "x", Source: SourceWikipedia, Lang: lang}, nil, testHosts)
		var se *SourceError
		if !errors.As(err, &se) || !strings.Contains(se.Msg, "en, de") {
			t.Errorf("lang %q: %v", lang, err)
		}
	}
	if len(s.reqs) != n {
		t.Errorf("a bad lang sent %d requests", len(s.reqs)-n)
	}
	// Case, spaces and a locale are normalised to a known code (review L7).
	for lang, want := range map[string]string{"EN": "en", " fa ": "fa", "en-US": "en", "pt_BR": "pt", "ZH-hans": "zh"} {
		got, err := c.Search(t.Context(), SearchReq{Query: "x", Source: SourceWikipedia, Lang: lang}, nil, testHosts)
		if err != nil || got.Lang != want || s.last("/w/api.php").Host != want+".wiki.test:"+s.port {
			t.Errorf("lang %q: %+v %v", lang, got, err)
		}
	}
}

func TestGuessWikiLang(t *testing.T) {
	for q, want := range map[string]string{
		"interest rates":      "en",
		"Bundesbank Zinsen":   "en", // no letter tells
		"Zinsen für Sparer":   "de",
		"قیمت بیت‌کوین":       "fa",
		"سعر البيتكوين":       "ar",
		"процентная ставка":   "ru",
		"процентна ставка її": "uk",
		"ビットコイン":              "ja",
		"比特币":                 "zh",
		"비트코인":                "ko",
		"ביטקוין":             "he",
		"Ελλάδα":              "el",
		"İstanbul ağı":        "tr",
		"Łódź":                "pl",
		"año nuevo":           "es",
	} {
		if got := GuessWikiLang(q); got != want {
			t.Errorf("%q: %q, want %q", q, got, want)
		}
	}
	if !slices.IsSorted(wikiLangs) {
		t.Error("wikiLangs must be sorted")
	}
	for _, l := range wikiLangs {
		if !IsWikiLang(l) || len(l) < 2 || len(l) > 3 || strings.Trim(l, "abcdefghijklmnopqrstuvwxyz") != "" {
			t.Errorf("bad code %q", l)
		}
	}
	// Every guess is a code on the list.
	for _, q := range []string{"a", "ä", "ش", "ж", "і", "あ", "中", "한", "ש", "α", "ก", "क", "ব", "த", "Հ", "ქ", "ğ", "ł", "ř", "ơ", "ñ", "ã"} {
		if l := GuessWikiLang(q); !IsWikiLang(l) {
			t.Errorf("%q guesses %q, not on the list", q, l)
		}
	}
}

func TestSearchHN(t *testing.T) {
	s := newServices(t)
	got, err := s.client().Search(t.Context(), SearchReq{Query: "go release", Source: SourceHN, Freshness: FreshWeek, Limit: 5}, nil, testHosts)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Results) != 3 {
		t.Fatalf("%d results", len(got.Results))
	}
	if r := got.Results[0]; r.URL != "https://example.org/feedreader" || !r.Published.Equal(time.Date(2026, 12, 20, 9, 15, 0, 0, time.UTC)) ||
		!strings.Contains(r.Snippet, "42 points, 7 comments") {
		t.Errorf("first %+v", r)
	}
	if r := got.Results[1]; r.URL != "https://news.ycombinator.com/item?id=46000002" {
		t.Errorf("Ask HN without a URL: %+v", r)
	}
	if r := got.Results[2]; r.Title != "Go 1.27.3 & the new toolchain" {
		t.Errorf("entity: %q", r.Title)
	}
	q := s.last("/api/v1/search_by_date").URL.Query()
	week := testNow.Add(-7 * 24 * time.Hour).Unix()
	if q.Get("tags") != "story" || q.Get("hitsPerPage") != "5" || q.Get("numericFilters") != "created_at_i>"+itoa(week) {
		t.Errorf("query %v", q)
	}
	// No freshness, no filter.
	if _, err := s.client().Search(t.Context(), SearchReq{Query: "go", Source: SourceHN}, nil, testHosts); err != nil {
		t.Fatal(err)
	}
	if q := s.last("/api/v1/search_by_date").URL.Query(); q.Has("numericFilters") || q.Get("hitsPerPage") != "10" {
		t.Errorf("no freshness: %v", q)
	}
}

func itoa(n int64) string { b, _ := json.Marshal(n); return string(b) }

func TestSearchTavily(t *testing.T) {
	s := newServices(t)
	c := s.client()
	p := &Provider{Kind: ProviderTavily, Key: secret.NewValue("provider:search/tavily", testKey)}
	got, err := c.Search(t.Context(), SearchReq{Query: "solar panel recycling", Source: SourceWeb, Freshness: FreshMonth, Limit: 5}, p, testHosts)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Results) != 2 {
		t.Fatalf("%d results (the javascript: link is dropped): %+v", len(got.Results), got.Results)
	}
	if r := got.Results[0]; r.URL != "https://example.com/solar-recycling" || !r.Published.Equal(time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)) {
		t.Errorf("first %+v", r)
	}
	req := s.last("/search")
	if strings.Contains(req.URL.String(), testKey) {
		t.Error("the key is in the URL")
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(s.body["/search"]), &body); err != nil {
		t.Fatal(err)
	}
	if body["query"] != "solar panel recycling" || body["max_results"] != 5.0 || body["time_range"] != "month" || body["api_key"] != nil {
		t.Errorf("body %v", body)
	}

	// A wrong key: the error says so without the key.
	bad := &Provider{Kind: ProviderTavily, Key: secret.NewValue("provider:search/tavily", "tvly-wrong-key")}
	_, err = c.Search(t.Context(), SearchReq{Query: "x", Source: SourceWeb}, bad, testHosts)
	var st *StatusError
	if !errors.As(err, &st) || st.Status != 401 || strings.Contains(err.Error(), "tvly-") {
		t.Errorf("wrong key: %v", err)
	}
}

func TestSearchSearXNG(t *testing.T) {
	s := newServices(t)
	c := s.client()
	p := &Provider{Kind: ProviderSearXNG, URL: "http://searx.test:" + s.port + "/"}
	got, err := c.Search(t.Context(), SearchReq{Query: "solar panel recycling", Source: SourceWeb, Freshness: FreshDay}, p, testHosts)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Results) != 2 || got.Results[0].Snippet != "Most of a panel's mass is glass and aluminium." ||
		!got.Results[0].Published.Equal(time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)) || !got.Results[1].Published.IsZero() {
		t.Fatalf("%+v", got.Results)
	}
	q := s.last("/search").URL.Query()
	if q.Get("q") != "solar panel recycling" || q.Get("format") != "json" || q.Get("time_range") != "day" {
		t.Errorf("query %v", q)
	}
	// An instance with JSON turned off answers HTML.
	p.URL = "http://searx.test:" + s.port + "/searx-html"
	_, err = c.Search(t.Context(), SearchReq{Query: "x", Source: SourceWeb}, p, testHosts)
	var fe *FormatError
	if !errors.As(err, &fe) {
		t.Errorf("HTML answer: %v", err)
	}
}

func TestSearchSources(t *testing.T) {
	s := newServices(t)
	c := s.client()
	n := len(s.reqs)
	check := func(q SearchReq, p *Provider, want string) {
		t.Helper()
		_, err := c.Search(t.Context(), q, p, testHosts)
		var se *SourceError
		if !errors.As(err, &se) || !strings.Contains(se.Msg, want) {
			t.Errorf("%+v: %v, want %q", q, err, want)
		}
		if strings.Contains(strings.ToLower(err.Error()), "key") || strings.Contains(strings.ToLower(err.Error()), "provider") {
			t.Errorf("%+v: the error speaks of keys or providers: %v", q, err)
		}
	}
	check(SearchReq{Query: "x", Source: SourceWeb}, nil, "source web isn't available; the sources that work are wikipedia, hn")
	check(SearchReq{Query: "x", Source: SourceNews}, nil, "comes in a later version; the sources that work now are wikipedia, hn")
	check(SearchReq{Query: "x", Source: SourceNews}, &Provider{Kind: ProviderSearXNG, URL: "http://searx.test"}, "now are web, wikipedia, hn")
	check(SearchReq{Query: "x", Source: "bing"}, nil, `there is no source "bing"`)
	for _, q := range []SearchReq{{Query: "  ", Source: SourceHN}, {Query: strings.Repeat("a", 401), Source: SourceHN}} {
		if _, err := c.Search(t.Context(), q, nil, testHosts); !errors.Is(err, ErrBadQuery) {
			t.Errorf("query %q: %v", q.Query, err)
		}
	}
	if _, err := c.Search(t.Context(), SearchReq{Query: "x", Source: SourceHN, Freshness: "year"}, nil, testHosts); err == nil {
		t.Error("freshness year was taken")
	}
	if len(s.reqs) != n {
		t.Errorf("refused searches sent %d requests", len(s.reqs)-n)
	}
	// The limit is capped.
	if _, err := c.Search(t.Context(), SearchReq{Query: "x", Source: SourceHN, Limit: 500}, nil, testHosts); err != nil {
		t.Fatal(err)
	}
	if got := s.last("/api/v1/search_by_date").URL.Query().Get("hitsPerPage"); got != "20" {
		t.Errorf("limit %s", got)
	}
}

// TestSearchNetworkRules: a search follows 6.7 like a fetch.
func TestSearchNetworkRules(t *testing.T) {
	s := newServices(t)
	c := s.client()
	q := SearchReq{Query: "go", Source: SourceHN}
	// No exception and no one to ask: blocked.
	_, err := c.Search(t.Context(), q, nil, Rules{})
	var be *BlockedError
	if !errors.As(err, &be) || !be.Private {
		t.Fatalf("no rules: %v", err)
	}
	// The private card asks.
	var asked []PrivateRequest
	ask := func(_ context.Context, r PrivateRequest) error { asked = append(asked, r); return nil }
	if _, err := c.Search(t.Context(), q, nil, Rules{AskPrivate: ask}); err != nil {
		t.Fatal(err)
	}
	if len(asked) != 1 || asked[0].Host != "hn.test" || !asked[0].Local {
		t.Errorf("asked %+v", asked)
	}
	// A redirect to another host goes through the check.
	var to []string
	redirect := func(_ context.Context, u *url.URL) error {
		to = append(to, Host(u))
		return errors.New("the host is not approved")
	}
	c3 := NewClient(Options{Resolver: testResolver{}, Sources: Sources{Wikipedia: "http://{lang}.wiki.test:" + s.port + "/away?x="}})
	_, err = c3.Search(t.Context(), SearchReq{Query: "x", Source: SourceWikipedia}, nil, Rules{Private: testHosts.Private, Redirect: redirect})
	var re *RedirectError
	if !errors.As(err, &re) || len(to) != 1 || to[0] != "elsewhere.test" {
		t.Errorf("redirect: %v, checked %v", err, to)
	}
	// A rate limit is a status error.
	c4 := NewClient(Options{Resolver: testResolver{}, Sources: Sources{HN: "http://hn.test:" + s.port + "/limited?"}})
	_, err = c4.Search(t.Context(), q, nil, testHosts)
	var st *StatusError
	if !errors.As(err, &st) || st.Status != http.StatusTooManyRequests {
		t.Errorf("429: %v", err)
	}
}
