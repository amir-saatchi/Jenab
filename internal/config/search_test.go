package config

import (
	"strings"
	"testing"
)

// The search provider is optional and checked like any setting (SPEC 6.5).
func TestSearchSettings(t *testing.T) {
	if d := Defaults(); d.Search != (SearchSettings{}) {
		t.Errorf("default %+v, want none", d.Search)
	}
	for _, tc := range []struct {
		yaml string
		want SearchSettings
		prob string
	}{
		{"search: {provider: tavily}", SearchSettings{Provider: SearchTavily}, ""},
		{"search: {provider: searxng, url: 'http://127.0.0.1:8888'}", SearchSettings{Provider: SearchSearXNG, URL: "http://127.0.0.1:8888"}, ""},
		{"search: {provider: tavily, url: 'http://x.example'}", SearchSettings{Provider: SearchTavily}, ""},
		{"search: {provider: brave}", SearchSettings{}, `search.provider: "brave" is not one of , tavily, searxng`},
		{"search: {provider: searxng}", SearchSettings{}, "search.url: \"\" is not an http or https URL"},
		{"search: {provider: searxng, url: 'ftp://x'}", SearchSettings{}, "search.url"},
		// Credentials would reach the model in errors (P4-05 review M3).
		{"search: {provider: searxng, url: 'http://admin:hunter2@127.0.0.1:8888'}", SearchSettings{}, "search.url: the URL has a user name or password"},
		{"search: {provider: searxng, url: 'http://admin@127.0.0.1:8888'}", SearchSettings{}, "user name or password"},
		// It doesn't parse, or parses wrongly: nothing of it is shown (N9).
		{"search: {provider: searxng, url: 'http://admin:hunter2#x@127.0.0.1:8888'}", SearchSettings{}, "user name or password"},
		{"search: {provider: searxng, url: 'http://admin:12/hunter2@127.0.0.1'}", SearchSettings{}, "user name or password"},
	} {
		s, probs, err := ParseSettings([]byte(tc.yaml))
		if err != nil {
			t.Fatal(err)
		}
		if s.Search != tc.want {
			t.Errorf("%s: %+v, want %+v", tc.yaml, s.Search, tc.want)
		}
		var got []string
		for _, p := range probs {
			got = append(got, p.Path+": "+p.Msg)
		}
		if tc.prob == "" && len(got) > 0 || tc.prob != "" && (len(got) != 1 || !strings.Contains(got[0], tc.prob) || strings.Contains(got[0], "hunter2")) {
			t.Errorf("%s: problems %q, want %q", tc.yaml, got, tc.prob)
		}
	}
}
