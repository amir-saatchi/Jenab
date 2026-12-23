package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/amir-saatchi/jenab/internal/secret"
	"github.com/amir-saatchi/jenab/internal/webcheck"
)

// Search sources (6.5, SPIKE-020).
const (
	SourceWeb       = "web"       // the user's search provider
	SourceWikipedia = "wikipedia" // MediaWiki search
	SourceHN        = "hn"        // Hacker News through Algolia
	SourceNews      = "news"      // GDELT; later (R-66)
)

// KeylessSources are the sources that work without a provider, in the
// order the tool names them.
var KeylessSources = []string{SourceWikipedia, SourceHN}

// Freshness values (6.5). "" is any.
const (
	FreshDay   = "day"
	FreshWeek  = "week"
	FreshMonth = "month"
	FreshAny   = "any"
)

// Search providers the user can set up (6.5).
const (
	ProviderTavily  = "tavily"
	ProviderSearXNG = "searxng"
)

// Limits on a search.
const (
	DefaultSearchLimit = 10
	maxQuery           = 400 // characters
	maxHNID            = 32  // an item's id, a number; it goes into its link and its snippet
)

// Sources are the search services' addresses. Tests point them at local
// servers.
type Sources struct {
	// Wikipedia is the wikis' base URL with {lang} for the language code,
	// such as https://{lang}.wikipedia.org.
	Wikipedia string
	HN        string // Algolia's HN API, such as https://hn.algolia.com
	Tavily    string // Tavily's API, such as https://api.tavily.com
}

func (s Sources) withDefaults() Sources {
	if s.Wikipedia == "" {
		s.Wikipedia = "https://{lang}.wikipedia.org"
	}
	if s.HN == "" {
		s.HN = "https://hn.algolia.com"
	}
	if s.Tavily == "" {
		s.Tavily = "https://api.tavily.com"
	}
	return s
}

// Provider is the user's search provider (6.5): Tavily with their key, or
// a SearXNG instance they run, by its URL.
type Provider struct {
	Kind string       // ProviderTavily or ProviderSearXNG
	URL  string       // SearXNG's base URL; unused for Tavily
	Key  secret.Value // Tavily's key, read from the keychain for this search
}

// SearchReq is one search.
type SearchReq struct {
	Query     string
	Limit     int    // 0 is DefaultSearchLimit; at most MaxSearchLimit
	Freshness string // FreshDay, FreshWeek, FreshMonth, FreshAny or ""
	Source    string // a Source* constant
	// Lang is the Wikipedia language code; "" picks it from the query.
	Lang string
}

// SearchResult is one hit.
type SearchResult struct {
	Title     string
	URL       string
	Snippet   string
	Published time.Time // zero when the source gives no date
}

// Searched is a search's answer.
type Searched struct {
	Source   string
	Lang     string // the wiki searched, for wikipedia
	Results  []SearchResult
	Warnings []string // such as freshness ignored
}

// SourceError is a search the source can't run, such as news, which comes
// later, or web without a provider. Its text names the sources that work.
type SourceError struct{ Msg string }

func (e *SourceError) Error() string { return e.Msg }

// ErrBadQuery is an empty or too long query.
var ErrBadQuery = errors.New("web: bad query")

// Search runs q on its source under the rules r (6.5, 6.7). p is the
// user's provider, nil for none; only source web uses it. Results are
// outside text: the caller marks them so.
func (c *Client) Search(ctx context.Context, q SearchReq, p *Provider, r Rules) (Searched, error) {
	q.Query = strings.Join(strings.Fields(q.Query), " ")
	if q.Query == "" {
		return Searched{}, fmt.Errorf("%w: the query is empty", ErrBadQuery)
	}
	if n := len([]rune(q.Query)); n > maxQuery {
		return Searched{}, fmt.Errorf("%w: the query has %d characters, more than %d", ErrBadQuery, n, maxQuery)
	}
	if q.Limit <= 0 {
		q.Limit = DefaultSearchLimit
	}
	q.Limit = min(q.Limit, MaxSearchLimit)
	switch q.Freshness {
	case "", FreshAny, FreshDay, FreshWeek, FreshMonth:
	default:
		return Searched{}, fmt.Errorf("web: freshness %q is not day, week, month or any", q.Freshness)
	}
	if q.Freshness == FreshAny {
		q.Freshness = ""
	}
	var s Searched
	var err error
	switch q.Source {
	case SourceWikipedia:
		s, err = c.wikipedia(ctx, q, r)
	case SourceHN:
		s, err = c.hn(ctx, q, r)
	case SourceWeb:
		switch {
		case p == nil:
			return Searched{}, &SourceError{Msg: "source web isn't available; the sources that work are " + strings.Join(KeylessSources, ", ")}
		case p.Kind == ProviderTavily:
			s, err = c.tavily(ctx, q, p.Key, r)
		case p.Kind == ProviderSearXNG:
			s, err = c.searxng(ctx, q, p.URL, r)
		default:
			return Searched{}, fmt.Errorf("web: unknown search provider %q", p.Kind)
		}
	case SourceNews:
		return Searched{}, &SourceError{Msg: "source news (GDELT) comes in a later version; the sources that work now are " + sourceList(p)}
	default:
		return Searched{}, &SourceError{Msg: fmt.Sprintf("there is no source %q; the sources are %s", q.Source, sourceList(p))}
	}
	if err != nil {
		return Searched{}, err
	}
	s.Source = q.Source
	if len(s.Results) > q.Limit {
		s.Results = s.Results[:q.Limit]
	}
	return s, nil
}

// SourceHost is the host a search of source goes to, with provider p for
// web: Settings → Search lets the user's own SearXNG be private without a
// card (6.7). "" if unknown.
func (c *Client) SourceHost(source string, p *Provider) string {
	raw := ""
	switch {
	case source == SourceHN:
		raw = c.sources.HN
	case source == SourceWeb && p != nil && p.Kind == ProviderTavily:
		raw = c.sources.Tavily
	case source == SourceWeb && p != nil && p.Kind == ProviderSearXNG:
		raw = p.URL
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return Host(u)
}

// sourceList names the sources that work with provider p.
func sourceList(p *Provider) string {
	ss := KeylessSources
	if p != nil {
		ss = append([]string{SourceWeb}, ss...)
	}
	return strings.Join(ss, ", ")
}

// days is how far back a freshness reaches.
func days(f string) int {
	switch f {
	case FreshDay:
		return 1
	case FreshWeek:
		return 7
	case FreshMonth:
		return 31
	}
	return 0
}

// getJSON calls rawURL and decodes its JSON answer into v. what names the
// service in errors.
func (c *Client) getJSON(ctx context.Context, rawURL string, h http.Header, body []byte, r Rules, what string, v any) error {
	if h == nil {
		h = http.Header{}
	}
	h.Set("Accept", "application/json")
	resp, err := c.call(ctx, rawURL, h, body, r)
	if err != nil {
		return err
	}
	if resp.Truncated {
		return &TooLargeError{Max: MaxBody, What: what + "'s answer"}
	}
	if err := json.Unmarshal(resp.Body, v); err != nil {
		return &FormatError{What: what, Err: err}
	}
	return nil
}

// FormatError is an answer that isn't the JSON a service gives, such as
// a SearXNG instance with its JSON format turned off.
type FormatError struct {
	What string
	Err  error
}

func (e *FormatError) Error() string {
	return "web: " + e.What + " didn't answer in JSON: " + e.Err.Error()
}
func (e *FormatError) Unwrap() error { return e.Err }

// ---- Wikipedia (MediaWiki search) ----

func (c *Client) wikipedia(ctx context.Context, q SearchReq, r Rules) (Searched, error) {
	lang := wikiLang(q.Lang)
	if lang == "" {
		lang = GuessWikiLang(q.Query)
	} else if !IsWikiLang(lang) {
		return Searched{}, &SourceError{Msg: fmt.Sprintf("lang %q is not a Wikipedia language code this tool knows; use one such as en, de, fr, es, fa, ar, ru, zh or ja, or leave it out", q.Lang)}
	}
	// The host comes from the fixed list only, never from the query.
	base := strings.ReplaceAll(c.sources.Wikipedia, "{lang}", lang)
	v := url.Values{"action": {"query"}, "list": {"search"}, "srsearch": {q.Query}, "srlimit": {strconv.Itoa(q.Limit)},
		"srprop": {"snippet"}, "format": {"json"}, "formatversion": {"2"}, "utf8": {"1"}}
	var d struct {
		Query struct {
			Search []struct {
				Title   string `json:"title"`
				Snippet string `json:"snippet"`
			} `json:"search"`
		} `json:"query"`
		Error *struct {
			Info string `json:"info"`
		} `json:"error"`
	}
	if err := c.getJSON(ctx, base+"/w/api.php?"+v.Encode(), nil, nil, r, "Wikipedia", &d); err != nil {
		return Searched{}, err
	}
	if d.Error != nil {
		return Searched{}, fmt.Errorf("web: Wikipedia: %s", cleanText(d.Error.Info, 200))
	}
	s := Searched{Lang: lang}
	if q.Freshness != "" {
		s.Warnings = append(s.Warnings, "freshness is ignored: Wikipedia articles have no publication dates")
	}
	for _, h := range d.Query.Search {
		title := strings.TrimSpace(h.Title)
		s.Results = append(s.Results, SearchResult{Title: cleanText(title, maxResultTitle), Snippet: cleanText(h.Snippet, maxSnippet),
			URL: base + "/wiki/" + url.PathEscape(strings.ReplaceAll(title, " ", "_"))})
	}
	return s, nil
}

// wikiLangs are the Wikipedia languages lang may name: the larger wikis.
var wikiLangs = []string{
	"af", "ar", "az", "be", "bg", "bn", "bs", "ca", "cs", "cy", "da", "de", "el", "en", "eo", "es", "et", "eu",
	"fa", "fi", "fr", "ga", "gl", "he", "hi", "hr", "hu", "hy", "id", "is", "it", "ja", "ka", "kk", "ko", "ku",
	"la", "lt", "lv", "mk", "ml", "mr", "ms", "nl", "nn", "no", "pa", "pl", "ps", "pt", "ro", "ru", "sh", "sk",
	"sl", "sq", "sr", "sv", "sw", "ta", "te", "tg", "th", "tl", "tr", "uk", "ur", "uz", "vi", "zh",
}

// wikiLang is lang as a wiki's code: trimmed, lower case, and for a
// locale such as en-US or pt_BR, its language when that is a known code.
// A code it doesn't know is returned as it is, for IsWikiLang to refuse.
func wikiLang(lang string) string {
	lang = strings.ToLower(strings.TrimSpace(lang))
	if m := locale.FindStringSubmatch(lang); m != nil && !IsWikiLang(lang) && IsWikiLang(m[1]) {
		lang = m[1]
	}
	return lang
}

// locale is a language code with a region or script, such as en-us,
// pt_br or zh-hans.
var locale = regexp.MustCompile(`^([a-z]{2,3})[-_][a-z0-9]{2,8}$`)

// IsWikiLang reports whether lang is a Wikipedia language code the search
// may use.
func IsWikiLang(lang string) bool {
	_, ok := slices.BinarySearch(wikiLangs, lang)
	return ok
}

// GuessWikiLang picks the wiki from the query's script and letters:
// Persian letters fa, other Arabic script ar, Ukrainian letters uk, other
// Cyrillic ru, and so on; Latin text with letters only one language
// uses picks it, and the rest is en.
func GuessWikiLang(q string) string {
	var arabic, persian, cyr, ukr, kana, han bool
	for _, r := range q {
		switch {
		case strings.ContainsRune("پچژگکی", r):
			persian = true
		case r >= 0x0600 && r <= 0x06FF, r >= 0x0750 && r <= 0x077F, r >= 0xFB50 && r <= 0xFEFF:
			arabic = true
		case strings.ContainsRune("іїєґІЇЄҐ", r):
			ukr = true
		case r >= 0x0400 && r <= 0x04FF:
			cyr = true
		case r >= 0x3040 && r <= 0x30FF:
			kana = true
		case r >= 0x4E00 && r <= 0x9FFF:
			han = true
		case r >= 0x0590 && r <= 0x05FF:
			return "he"
		case r >= 0x0370 && r <= 0x03FF:
			return "el"
		case r >= 0xAC00 && r <= 0xD7AF, r >= 0x1100 && r <= 0x11FF:
			return "ko"
		case r >= 0x0E00 && r <= 0x0E7F:
			return "th"
		case r >= 0x0900 && r <= 0x097F:
			return "hi"
		case r >= 0x0980 && r <= 0x09FF:
			return "bn"
		case r >= 0x0B80 && r <= 0x0BFF:
			return "ta"
		case r >= 0x0530 && r <= 0x058F:
			return "hy"
		case r >= 0x10A0 && r <= 0x10FF:
			return "ka"
		}
	}
	switch {
	case persian:
		return "fa"
	case arabic:
		return "ar"
	case ukr:
		return "uk"
	case cyr:
		return "ru"
	case kana:
		return "ja"
	case han:
		return "zh"
	}
	l := strings.ToLower(q)
	for _, c := range []struct{ lang, letters string }{
		{"tr", "ğış"}, {"pl", "ąęłńśźż"}, {"cs", "řěů"}, {"vi", "ơưđ"}, {"de", "ßäöü"}, {"es", "ñ¿¡"}, {"pt", "ãõ"},
	} {
		if strings.ContainsAny(l, c.letters) {
			return c.lang
		}
	}
	return "en"
}

// ---- Hacker News (Algolia) ----

func (c *Client) hn(ctx context.Context, q SearchReq, r Rules) (Searched, error) {
	v := url.Values{"query": {q.Query}, "tags": {"story"}, "hitsPerPage": {strconv.Itoa(q.Limit)}}
	if d := days(q.Freshness); d > 0 {
		v.Set("numericFilters", "created_at_i>"+strconv.FormatInt(c.now().Add(-time.Duration(d)*24*time.Hour).Unix(), 10))
	}
	var d struct {
		Hits []struct {
			Title       string `json:"title"`
			URL         string `json:"url"`
			CreatedAt   string `json:"created_at"`
			ObjectID    string `json:"objectID"`
			Points      int    `json:"points"`
			NumComments int    `json:"num_comments"`
		} `json:"hits"`
	}
	if err := c.getJSON(ctx, strings.TrimRight(c.sources.HN, "/")+"/api/v1/search_by_date?"+v.Encode(), nil, nil, r, "Hacker News", &d); err != nil {
		return Searched{}, err
	}
	var s Searched
	for _, h := range d.Hits {
		if len(h.ObjectID) > maxHNID {
			continue
		}
		item := "https://news.ycombinator.com/item?id=" + url.QueryEscape(h.ObjectID)
		u := resultURL(h.URL)
		if u == "" {
			u = item
		}
		snip := fmt.Sprintf("%d points, %d comments; discussion: %s", h.Points, h.NumComments, item)
		s.Results = append(s.Results, SearchResult{Title: cleanText(h.Title, maxResultTitle), URL: u, Snippet: snip, Published: ParseDate(h.CreatedAt)})
	}
	return s, nil
}

// ---- Tavily ----

func (c *Client) tavily(ctx context.Context, q SearchReq, key secret.Value, r Rules) (Searched, error) {
	if key.Reveal() == "" {
		return Searched{}, errors.New("web: the search provider has no key")
	}
	body := map[string]any{"query": q.Query, "max_results": q.Limit, "topic": "general"}
	if q.Freshness != "" {
		body["time_range"] = q.Freshness
	}
	b, err := json.Marshal(body)
	if err != nil {
		return Searched{}, err
	}
	// The key goes in a header, never in the URL, a log or a result.
	h := http.Header{"Authorization": {"Bearer " + key.Reveal()}}
	var d struct {
		Results []struct {
			Title         string `json:"title"`
			URL           string `json:"url"`
			Content       string `json:"content"`
			PublishedDate string `json:"published_date"`
		} `json:"results"`
	}
	if err := c.getJSON(ctx, strings.TrimRight(c.sources.Tavily, "/")+"/search", h, b, r, "the search provider", &d); err != nil {
		return Searched{}, redactErr(err, key)
	}
	var s Searched
	for _, x := range d.Results {
		u := resultURL(x.URL)
		if u == "" {
			continue
		}
		s.Results = append(s.Results, SearchResult{Title: cleanText(x.Title, maxResultTitle), URL: u,
			Snippet: cleanText(x.Content, maxSnippet), Published: ParseDate(x.PublishedDate)})
	}
	return s, nil
}

// redactErr hides key in err's text, should a service or a library ever
// put it there.
func redactErr(err error, key secret.Value) error {
	if err == nil || key.Reveal() == "" || !strings.Contains(err.Error(), key.Reveal()) {
		return err
	}
	return errors.New(key.Redact(err.Error()))
}

// ---- SearXNG ----

func (c *Client) searxng(ctx context.Context, q SearchReq, base string, r Rules) (Searched, error) {
	u, err := CheckURL(base)
	if err != nil {
		return Searched{}, err
	}
	u = u.JoinPath("search")
	v := url.Values{"q": {q.Query}, "format": {"json"}, "categories": {"general"}}
	if q.Freshness != "" {
		v.Set("time_range", q.Freshness)
	}
	u.RawQuery = v.Encode()
	var d struct {
		Results []struct {
			Title         string  `json:"title"`
			URL           string  `json:"url"`
			Content       string  `json:"content"`
			PublishedDate *string `json:"publishedDate"`
		} `json:"results"`
	}
	if err := c.getJSON(ctx, u.String(), nil, nil, r, "the SearXNG instance", &d); err != nil {
		return Searched{}, err
	}
	var s Searched
	for _, x := range d.Results {
		u := resultURL(x.URL)
		if u == "" {
			continue
		}
		res := SearchResult{Title: cleanText(x.Title, maxResultTitle), URL: u, Snippet: cleanText(x.Content, maxSnippet)}
		if x.PublishedDate != nil {
			res.Published = ParseDate(*x.PublishedDate)
		}
		s.Results = append(s.Results, res)
	}
	return s, nil
}

// resultURL is a link from outside, such as a search result's, as the
// model reads it: an absolute http or https URL in plain ASCII, so text
// after a space, or a character that hides or turns text, can't read as
// more of the result; "" for anything else.
func resultURL(s string) string {
	u, err := url.Parse(escapeRaw(strings.TrimSpace(s)))
	if err != nil {
		return ""
	}
	return outsideURL(u)
}

// outsideURL is u, parsed from an escapeRaw text, as resultURL gives it:
// "" unless http or https with a host and at most maxLinkURL bytes; the host in ASCII (punycode), the
// name host approval uses too; without user info, which a link has no use
// for and could carry words.
func outsideURL(u *url.URL) string {
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ""
	}
	v := *u
	v.User = nil
	if h := v.Hostname(); strings.ContainsFunc(h, func(r rune) bool { return r > unicode.MaxASCII }) {
		a, ok := webcheck.ASCIIHost(h)
		if !ok {
			return ""
		}
		v.Host = a
		if p := u.Port(); p != "" {
			v.Host += ":" + p
		}
	}
	if escapeRaw(v.Host) != v.Host {
		return "" // url.Parse lets quotes and angle brackets into a host
	}
	if s := v.String(); len(s) <= maxLinkURL {
		return s
	}
	return ""
}

// escapeRaw percent-encodes what a URL can't hold as it is: spaces,
// control characters, everything outside ASCII (format characters such as
// U+202E included), quotes, angle brackets and the few signs that make
// url.URL encode a path again, which would turn its %2F into a slash.
// What is encoded already stays as it is.
func escapeRaw(s string) string {
	var b strings.Builder
	for i := range len(s) {
		if c := s[i]; c <= ' ' || c >= 0x7f || strings.IndexByte("\"<>\\^`{|}", c) >= 0 {
			fmt.Fprintf(&b, "%%%02X", c)
		} else {
			b.WriteByte(c)
		}
	}
	return b.String()
}

// httpURL reports whether s is an absolute http or https URL.
func httpURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}
