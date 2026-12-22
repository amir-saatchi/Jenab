package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/amir-saatchi/jenab/internal/config"
	"github.com/amir-saatchi/jenab/internal/secret"
	"github.com/amir-saatchi/jenab/internal/tool"
	"github.com/amir-saatchi/jenab/internal/web"
)

// SearchKeyName is Tavily's key in the keychain, jenab:provider:<id>
// (SPEC 6.7). An LLM provider's name holds no "/", so no provider's key
// or base-URL field shares it.
const SearchKeyName = "provider:search/tavily"

// searchTestQuery is the query Settings → Search tests a provider with.
const searchTestQuery = "open source software"

// SearchSetup is Settings → Search (SPEC 6.5): the provider set up, if
// any.
type SearchSetup struct {
	Provider string `json:"provider"` // "", tavily or searxng
	URL      string `json:"url"`      // SearXNG's
	HasKey   bool   `json:"has_key"`  // Tavily: its key is in the keychain
}

// SearchForm is the Search form: a provider to test or set up.
type SearchForm struct {
	Provider string `json:"provider"`
	URL      string `json:"url"`
	// Key is Tavily's key. Empty uses the stored one, so the URL or the
	// test can be redone without typing it again.
	Key string `json:"key"`
}

// SearchTest is what a test search found.
type SearchTest struct {
	Results int `json:"results"`
}

// SearchFor is the search provider for web_search (tool.Deps.Search):
// the one in the settings now, with Tavily's key read from the keychain
// for each search (SPEC 6.7). secrets nil has no keys.
func SearchFor(settings func() config.Settings, secrets *secret.Store) tool.Search {
	return tool.Search{
		Kind: func() string { return settings().Search.Provider },
		Provider: func(context.Context) (*web.Provider, error) {
			sr := settings().Search
			switch sr.Provider {
			case "":
				return nil, nil
			case config.SearchSearXNG:
				return &web.Provider{Kind: web.ProviderSearXNG, URL: sr.URL}, nil
			}
			if secrets == nil {
				return nil, errors.New("the search provider's key isn't in the keychain")
			}
			key, err := secrets.Get(SearchKeyName)
			if err != nil {
				return nil, fmt.Errorf("the search provider's key can't be read from the keychain: %w", err)
			}
			return &web.Provider{Kind: web.ProviderTavily, Key: key}, nil
		},
	}
}

// SearchProvider is the search provider set up now.
func (s *SettingsService) SearchProvider(ctx context.Context) (st SearchSetup, err error) {
	defer s.guard("settings.search", &err)
	return s.searchSetup(), nil
}

func (s *SettingsService) searchSetup() SearchSetup {
	sr := s.settings.Get().Search
	st := SearchSetup{Provider: sr.Provider, URL: sr.URL}
	if sr.Provider == config.SearchTavily && s.secrets != nil {
		_, err := s.secrets.Get(SearchKeyName)
		st.HasKey = err == nil
	}
	return st
}

// TestSearchProvider runs one search with the provider in r, without saving it.
// It connects to a SearXNG on this computer or the local network without
// asking: the user is setting it up (SPEC 6.7).
func (s *SettingsService) TestSearchProvider(ctx context.Context, r SearchForm) (t SearchTest, err error) {
	defer s.guard("settings.test_search", &err)
	p, err := s.checkSearchForm(r)
	if err != nil {
		return t, err
	}
	return s.testSearch(ctx, p)
}

// SetSearchProvider tests the provider in r and, if it answers, stores Tavily's
// key in the keychain and saves the provider. Another provider set up
// before is replaced, and a Tavily key no longer used is deleted.
func (s *SettingsService) SetSearchProvider(ctx context.Context, r SearchForm) (st SearchSetup, err error) {
	defer s.guard("settings.set_search", &err)
	p, err := s.checkSearchForm(r)
	if err != nil {
		return st, err
	}
	if _, err := s.testSearch(ctx, p); err != nil {
		return st, err
	}
	// The test ran without the lock; the key and the setting change under
	// it, together.
	s.searchMu.Lock()
	defer s.searchMu.Unlock()
	typed := strings.TrimSpace(r.Key)
	var undo func()
	switch {
	case p.Kind == web.ProviderTavily && typed != "":
		if s.secrets == nil {
			return st, invalid("Keys can't be stored here.")
		}
		if undo, err = s.setSearchKey(typed); err != nil {
			return st, err
		}
	case p.Kind == web.ProviderTavily:
		// The stored key was tested, but a removal may have run since.
		if s.secrets == nil {
			return st, invalid("Paste Tavily's key.")
		}
		if _, err := s.secrets.Get(SearchKeyName); err != nil {
			return st, invalid("Tavily's key is no longer in the keychain. Paste it again.")
		}
	}
	if _, _, err := s.settings.update(func(next *config.Settings) error {
		next.Search = config.SearchSettings{Provider: p.Kind, URL: p.URL}
		return nil
	}); err != nil {
		// Once the file is written it names the provider, so the key stays,
		// also when reading the file back failed.
		if undo != nil && !errors.Is(err, errReadBack) {
			undo()
		}
		return st, err
	}
	if p.Kind != web.ProviderTavily {
		if err := s.deleteSearchKey(); err != nil {
			return s.searchSetup(), err
		}
	}
	return s.searchSetup(), nil
}

// setSearchKey stores Tavily's key, and returns how to put back the key
// stored before, or none, should the setting fail to save.
func (s *SettingsService) setSearchKey(key string) (undo func(), err error) {
	old, err := s.secrets.Get(SearchKeyName)
	had := err == nil
	if err != nil && !errors.Is(err, secret.ErrNotFound) {
		return nil, fmt.Errorf("reading the keychain: %w", err)
	}
	if err := s.secrets.Set(SearchKeyName, key); err != nil {
		return nil, err
	}
	return func() {
		var err error
		if had {
			err = s.secrets.Set(SearchKeyName, old.Reveal())
		} else {
			err = s.secrets.Delete(SearchKeyName)
		}
		if err != nil {
			s.log.Warn("settings: putting back the search key", "err", err)
		}
	}, nil
}

// RemoveSearchProvider removes the provider and deletes Tavily's key.
func (s *SettingsService) RemoveSearchProvider(ctx context.Context) (st SearchSetup, err error) {
	defer s.guard("settings.remove_search", &err)
	s.searchMu.Lock()
	defer s.searchMu.Unlock()
	if _, _, err := s.settings.update(func(next *config.Settings) error {
		next.Search = config.SearchSettings{}
		return nil
	}); err != nil {
		return st, err
	}
	if err := s.deleteSearchKey(); err != nil {
		return s.searchSetup(), err
	}
	return s.searchSetup(), nil
}

func (s *SettingsService) deleteSearchKey() error {
	if s.secrets == nil {
		return nil
	}
	if err := s.secrets.Delete(SearchKeyName); err != nil && !errors.Is(err, secret.ErrNotFound) {
		return fmt.Errorf("the search provider was removed, but its key is still in the keychain: %w", err)
	}
	return nil
}

// checkSearchForm checks the form: a known provider, SearXNG's URL, and a
// key for Tavily, typed or stored.
func (s *SettingsService) checkSearchForm(r SearchForm) (*web.Provider, error) {
	switch r.Provider {
	case config.SearchSearXNG:
		raw := strings.TrimSpace(r.URL)
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || strings.Contains(raw, "@") {
			return nil, invalid("Give the SearXNG instance's address, such as http://127.0.0.1:8888.")
		}
		if u.RawQuery != "" || u.Fragment != "" {
			return nil, invalid("Give the SearXNG instance's address without a query, such as http://127.0.0.1:8888.")
		}
		return &web.Provider{Kind: web.ProviderSearXNG, URL: strings.TrimRight(raw, "/")}, nil
	case config.SearchTavily:
		key := strings.TrimSpace(r.Key)
		if key == "" && s.secrets != nil {
			if v, err := s.secrets.Get(SearchKeyName); err == nil {
				return &web.Provider{Kind: web.ProviderTavily, Key: v}, nil
			}
		}
		if key == "" {
			return nil, invalid("Paste your Tavily key.")
		}
		if len(key) > secret.MaxSize {
			return nil, invalid(fmt.Sprintf("The key has %d bytes, more than the keychain takes (%d).", len(key), secret.MaxSize))
		}
		return &web.Provider{Kind: web.ProviderTavily, Key: secret.NewValue(SearchKeyName, key)}, nil
	}
	return nil, invalid(fmt.Sprintf("%q is not a search provider: choose Tavily or SearXNG.", r.Provider))
}

// searchTestTimeout is how long Settings › Search › Test may take; a
// variable for tests.
var searchTestTimeout = 30 * time.Second

// testSearch runs one search with p. Its host may be private without a
// card; a redirect to another host is refused.
func (s *SettingsService) testSearch(ctx context.Context, p *web.Provider) (SearchTest, error) {
	if s.web == nil {
		return SearchTest{}, invalid("Search can't be tested here.")
	}
	// A hung dial or a body that drips never leaves Settings busy.
	ctx, cancel := context.WithTimeout(ctx, searchTestTimeout)
	defer cancel()
	host := s.web.SourceHost(web.SourceWeb, p)
	rules := web.Rules{
		Private:  func(h string) bool { return h == host },
		Redirect: func(context.Context, *url.URL) error { return errors.New("it redirects to another host") },
	}
	got, err := s.web.Search(ctx, web.SearchReq{Query: searchTestQuery, Source: web.SourceWeb, Limit: 5}, p, rules)
	if err != nil {
		return SearchTest{}, searchTestError(p, err)
	}
	return SearchTest{Results: len(got.Results)}, nil
}

// searchTestError says in plain words why a test search failed, without
// the key.
func searchTestError(p *web.Provider, err error) error {
	name := "Tavily"
	if p.Kind == web.ProviderSearXNG {
		name = "The SearXNG instance"
	}
	var st *web.StatusError
	var fe *web.FormatError
	switch {
	case errors.As(err, &st) && (st.Status == http.StatusUnauthorized || st.Status == http.StatusForbidden) && p.Kind == web.ProviderTavily:
		return invalid("Tavily refused the key. Check it and paste it again.")
	case errors.As(err, &st) && st.Status == http.StatusTooManyRequests:
		return invalid(name + " is rate limited now (429). Try again later.")
	case errors.As(err, &st) && st.Status == http.StatusForbidden && p.Kind == web.ProviderSearXNG:
		return invalid("The SearXNG instance refused the search (403). Turn on the json format in its settings.yml (search: formats: [html, json]) and turn off its limiter for this computer.")
	case errors.As(err, &st):
		return invalid(fmt.Sprintf("%s answered %d %s.", name, st.Status, http.StatusText(st.Status)))
	case errors.As(err, &fe) && p.Kind == web.ProviderSearXNG:
		return invalid("The SearXNG instance didn't answer in JSON. Turn on the json format in its settings.yml (search: formats: [html, json]).")
	}
	msg := strings.TrimPrefix(err.Error(), "web: ")
	if p.Key.Reveal() != "" {
		msg = p.Key.Redact(msg)
	}
	return invalid(name + " couldn't be reached: " + msg)
}
