package logic

import (
	"strings"
	"testing"

	"github.com/amir-saatchi/jenab/internal/app"
)

func TestSearchLogic(t *testing.T) {
	for _, tc := range []struct {
		provider, key, url string
		saved, want        bool
	}{
		{"tavily", "tvly-x", "", false, true},
		{"tavily", "  ", "", false, false},
		{"tavily", "", "", true, true},
		{"searxng", "", "http://127.0.0.1:8888", false, true},
		{"searxng", "", "127.0.0.1:8888", false, false},
		{"searxng", "", "ftp://x", false, false},
		{"brave", "k", "", false, false},
	} {
		if got := SearchFormReady(tc.provider, tc.key, tc.url, tc.saved); got != tc.want {
			t.Errorf("%+v: %v", tc, got)
		}
	}
	for s, want := range map[app.SearchSetup]string{
		{}:                                     "None",
		{Provider: "tavily", HasKey: true}:     "Tavily, with its key in the OS keychain",
		{Provider: "tavily"}:                   "Tavily",
		{Provider: "searxng", URL: "http://a"}: "SearXNG at http://a",
	} {
		if got := SearchProviderLine(s); got != want {
			t.Errorf("%+v: %q", s, got)
		}
	}
	if SearchTestText(1) != "It works: a test search found 1 result." || !strings.Contains(SearchTestText(0), "0 results") {
		t.Error(SearchTestText(1))
	}
	// The page never says a key is needed.
	if !strings.HasPrefix(SearchIntro, "Optional.") {
		t.Error(SearchIntro)
	}
}
