package logic

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/amir-saatchi/jenab/internal/app"
	"github.com/amir-saatchi/jenab/internal/config"
)

// SearchIntro is Settings › Search's description (SPEC 6.5). A provider
// is optional: without one, agents use the keyless sources, feeds and
// pages, and your browser when desktop control is on.
const SearchIntro = "Optional. If you have a key for Tavily, or run a SearXNG instance, agents can search the whole web with it, also in pipelines. " +
	"Without one, they search Wikipedia and Hacker News, read feeds and pages, and use your browser when desktop control is on."

// SearXNGHint is under SearXNG's address.
const SearXNGHint = "The instance you run, with the json format turned on in its settings.yml. SearXNG reads other search engines' result pages for you."

// SearchProviderLine says which provider is set up.
func SearchProviderLine(s app.SearchSetup) string {
	switch s.Provider {
	case config.SearchTavily:
		if s.HasKey {
			return "Tavily, with its key in the OS keychain"
		}
		return "Tavily"
	case config.SearchSearXNG:
		return "SearXNG at " + s.URL
	}
	return "None"
}

// SearchFormReady tells whether the Search form can be tested or saved:
// Tavily needs a key, typed or saved; SearXNG an http or https address.
func SearchFormReady(provider, key, rawURL string, savedKey bool) bool {
	switch provider {
	case config.SearchTavily:
		return strings.TrimSpace(key) != "" || savedKey
	case config.SearchSearXNG:
		u, err := url.Parse(strings.TrimSpace(rawURL))
		return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
	}
	return false
}

// SearchTestText is a test search's result.
func SearchTestText(results int) string {
	if results == 1 {
		return "It works: a test search found 1 result."
	}
	return fmt.Sprintf("It works: a test search found %d results.", results)
}
