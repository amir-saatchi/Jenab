package app

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/config"
	"github.com/amir-saatchi/jenab/internal/web"
)

const tavilyKey = "tvly-app-test-key-42"

// searchResolver resolves the test names to 127.0.0.1; no real DNS.
type searchResolver struct{}

func (searchResolver) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	if strings.HasSuffix(host, ".test") {
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
	}
	return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
}

// searchServices serves Tavily (POST /search) and SearXNG (GET
// /searx/search, and /plain/search with JSON off), and counts requests.
func searchServices(t *testing.T, e *env) (port string, urls func() []string) {
	t.Helper()
	var mu sync.Mutex
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.URL.String())
		mu.Unlock()
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/search":
			if r.Header.Get("Authorization") != "Bearer "+tavilyKey {
				http.Error(w, `{"detail":"bad key"}`, http.StatusUnauthorized)
				return
			}
			fmt.Fprint(w, `{"results":[{"title":"A","url":"https://example.com/a","content":"x"}]}`)
		case r.URL.Path == "/searx/search" && r.URL.Query().Get("format") == "json":
			fmt.Fprint(w, `{"results":[{"title":"A","url":"https://example.com/a","content":"x"},{"title":"B","url":"https://example.com/b","content":"y"}]}`)
		case r.URL.Path == "/plain/search":
			fmt.Fprint(w, "<html>search</html>")
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	_, port, _ = net.SplitHostPort(srv.Listener.Addr().String())
	e.svc.Settings.web = web.NewClient(web.Options{Resolver: searchResolver{}, Sources: web.Sources{Tavily: "http://tavily.test:" + port}})
	return port, func() []string { mu.Lock(); defer mu.Unlock(); return append([]string(nil), seen...) }
}

func TestSearchProviderSettings(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, t.TempDir())
	port, urls := searchServices(t, e)
	s := e.svc.Settings

	if st, err := s.SearchProvider(ctx); err != nil || st != (SearchSetup{}) {
		t.Fatalf("none: %+v, %v", st, err)
	}
	// Tavily: a wrong key is refused and nothing is stored.
	_, err := s.SetSearchProvider(ctx, SearchForm{Provider: "tavily", Key: "tvly-wrong"})
	uiErr(t, err, KindInvalid)
	if !strings.Contains(err.Error(), "Tavily refused the key") || strings.Contains(err.Error(), "tvly-") {
		t.Errorf("wrong key: %v", err)
	}
	if _, err := e.secrets.Get(SearchKeyName); err == nil || e.settings.Get().Search.Provider != "" {
		t.Error("a refused key was stored")
	}
	// The right key: tested, stored in the keychain, never in config.yaml.
	got, err := s.TestSearchProvider(ctx, SearchForm{Provider: "tavily", Key: " " + tavilyKey + " "})
	if err != nil || got.Results != 1 {
		t.Fatalf("test: %+v, %v", got, err)
	}
	if e.settings.Get().Search.Provider != "" {
		t.Error("a test saved the provider")
	}
	st, err := s.SetSearchProvider(ctx, SearchForm{Provider: "tavily", Key: tavilyKey})
	if err != nil || st != (SearchSetup{Provider: "tavily", HasKey: true}) {
		t.Fatalf("set: %+v, %v", st, err)
	}
	if v, err := e.secrets.Get(SearchKeyName); err != nil || v.Reveal() != tavilyKey {
		t.Errorf("keychain: %v", err)
	}
	if raw := readFile(t, e.paths.Settings); strings.Contains(raw, tavilyKey) || !strings.Contains(raw, "provider: tavily") {
		t.Errorf("config.yaml:\n%s", raw)
	}
	for _, u := range urls() {
		if strings.Contains(u, "tvly-") {
			t.Errorf("a key in a URL: %s", u)
		}
	}
	// A test without a key uses the stored one.
	if got, err := s.TestSearchProvider(ctx, SearchForm{Provider: "tavily"}); err != nil || got.Results != 1 {
		t.Errorf("stored key: %+v, %v", got, err)
	}
	// web_search reads it from the keychain for each search.
	p, err := SearchFor(e.settings.Get, e.secrets).Provider(ctx)
	if err != nil || p.Kind != web.ProviderTavily || p.Key.Reveal() != tavilyKey {
		t.Errorf("SearchFor: %+v, %v", p, err)
	}

	// SearXNG on this computer: tested without a card; Tavily's key goes.
	_, err = s.SetSearchProvider(ctx, SearchForm{Provider: "searxng", URL: "http://searx.test:" + port + "/plain"})
	uiErr(t, err, KindInvalid)
	if !strings.Contains(err.Error(), "didn't answer in JSON") {
		t.Errorf("JSON off: %v", err)
	}
	st, err = s.SetSearchProvider(ctx, SearchForm{Provider: "searxng", URL: "http://searx.test:" + port + "/searx/"})
	if err != nil || st != (SearchSetup{Provider: "searxng", URL: "http://searx.test:" + port + "/searx"}) {
		t.Fatalf("searxng: %+v, %v", st, err)
	}
	if _, err := e.secrets.Get(SearchKeyName); err == nil {
		t.Error("Tavily's key stayed")
	}
	if p, err := SearchFor(e.settings.Get, e.secrets).Provider(ctx); err != nil || p.Kind != web.ProviderSearXNG || p.URL != "http://searx.test:"+port+"/searx" {
		t.Errorf("SearchFor searxng: %+v, %v", p, err)
	}
	for _, f := range []SearchForm{
		{Provider: "searxng", URL: "searx.test"},
		{Provider: "searxng", URL: "ftp://searx.test/"},
		{Provider: "searxng", URL: "http://user:pw@searx.test/"},
		{Provider: "searxng", URL: "http://searx.test/?q=x"},
		{Provider: "searxng", URL: "http://[fe80::1%25eth0]:8888"},
		{Provider: "tavily"},
		{Provider: "brave", Key: "x"},
	} {
		_, err := s.TestSearchProvider(ctx, f)
		uiErr(t, err, KindInvalid)
	}

	// An address no search could use isn't saved, and says why.
	_, err = s.SetSearchProvider(ctx, SearchForm{Provider: "searxng", URL: "http://[::1%251]:" + port + "/searx"})
	uiErr(t, err, KindInvalid)
	if !strings.Contains(err.Error(), "an address with a zone") || !strings.Contains(e.settings.Get().Search.URL, "searx.test") {
		t.Errorf("a zone: %v, saved %q", err, e.settings.Get().Search.URL)
	}

	// Remove: nothing set up, so web_search has no web form.
	st, err = s.RemoveSearchProvider(ctx)
	if err != nil || st != (SearchSetup{}) || e.settings.Get().Search != (config.SearchSettings{}) {
		t.Fatalf("remove: %+v, %v", st, err)
	}
	if k := SearchFor(e.settings.Get, e.secrets).Kind(); k != "" {
		t.Errorf("kind after remove %q", k)
	}
	if p, err := SearchFor(e.settings.Get, e.secrets).Provider(ctx); p != nil || err != nil {
		t.Errorf("provider after remove: %+v, %v", p, err)
	}
	// Tavily with its key gone from the keychain: an error, no key asked.
	if _, err := s.SetSearchProvider(ctx, SearchForm{Provider: "tavily", Key: tavilyKey}); err != nil {
		t.Fatal(err)
	}
	if err := e.secrets.Delete(SearchKeyName); err != nil {
		t.Fatal(err)
	}
	if _, err := SearchFor(e.settings.Get, e.secrets).Provider(ctx); err == nil {
		t.Error("a missing key gave no error")
	}
	if st, _ := s.SearchProvider(ctx); st.HasKey {
		t.Error("HasKey without a key")
	}
	// A rate limit and an unreachable host say so in plain words.
	if _, err := s.TestSearchProvider(ctx, SearchForm{Provider: "searxng", URL: "http://nowhere.invalid/"}); err == nil ||
		!strings.Contains(err.Error(), "couldn't be reached") {
		t.Errorf("unreachable: %v", err)
	}
	var ue *UIError
	if errors.As(err, &ue) && strings.Contains(ue.Message, tavilyKey) {
		t.Error("the key is in an error")
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Saving is atomic: when the setting can't be saved, the key stored
// before is put back; saves and removals that overlap leave the key and
// the setting in agreement (P4-05 review L6).
func TestSearchProviderSaveAtomic(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, t.TempDir())
	_, _ = searchServices(t, e)
	s := e.svc.Settings
	const oldKey = "tvly-old-key-7"
	if err := e.secrets.Set(SearchKeyName, oldKey); err != nil {
		t.Fatal(err)
	}
	// The settings file can't be written: a directory in its place.
	path := e.paths.Settings
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetSearchProvider(ctx, SearchForm{Provider: "tavily", Key: tavilyKey}); err == nil {
		t.Fatal("saved over a directory")
	}
	if v, err := e.secrets.Get(SearchKeyName); err != nil || v.Reveal() != oldKey {
		t.Errorf("the old key wasn't put back: %v", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, saved, 0o644); err != nil {
		t.Fatal(err)
	}

	// The file is written but can't be read back: it names Tavily, so the
	// new key stays (review round 2, N10).
	e.settings.load = func(string) (config.Settings, []config.Problem, error) {
		return config.Settings{}, nil, errors.New("locked")
	}
	if _, err := s.SetSearchProvider(ctx, SearchForm{Provider: "tavily", Key: tavilyKey}); err == nil {
		t.Fatal("no error for a file that can't be read back")
	}
	e.settings.load = config.LoadSettings
	if file := readFile(t, path); !strings.Contains(file, "provider: tavily") {
		t.Errorf("the file wasn't written: %s", file)
	}
	if v, err := e.secrets.Get(SearchKeyName); err != nil || v.Reveal() != tavilyKey {
		t.Errorf("the new key was undone: %v", err)
	}

	// Overlapping saves and removals.
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if i%2 == 0 {
				s.SetSearchProvider(ctx, SearchForm{Provider: "tavily", Key: tavilyKey})
			} else {
				s.RemoveSearchProvider(ctx)
			}
		}()
	}
	wg.Wait()
	_, keyErr := e.secrets.Get(SearchKeyName)
	if tavily := e.settings.Get().Search.Provider == config.SearchTavily; tavily != (keyErr == nil) {
		t.Errorf("setting tavily %v, key stored %v", tavily, keyErr == nil)
	}
}

// A test that hangs ends at the timeout, with an error in plain words
// (P4-05 review L4).
func TestSearchProviderTestTimeout(t *testing.T) {
	old := searchTestTimeout
	searchTestTimeout = 300 * time.Millisecond
	t.Cleanup(func() { searchTestTimeout = old })
	e := newEnv(t, t.TempDir())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done() // never answers
	}))
	t.Cleanup(srv.Close)
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	e.svc.Settings.web = web.NewClient(web.Options{Resolver: searchResolver{}})
	start := time.Now()
	_, err := e.svc.Settings.TestSearchProvider(context.Background(), SearchForm{Provider: "searxng", URL: "http://hang.test:" + port})
	if err == nil || !strings.Contains(err.Error(), "couldn't be reached") {
		t.Errorf("hung: %v", err)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("took %v", d)
	}
}
