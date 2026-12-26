package provider_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/amir-saatchi/jenab/internal/provider"
)

func newGuard(t *testing.T, baseURL string, hc *http.Client) *provider.Guard {
	t.Helper()
	g, err := provider.NewGuard(provider.Connection{BaseURL: baseURL, HTTP: hc})
	if err != nil {
		t.Fatal(err)
	}
	return g
}

type roundTripper struct{ http.RoundTripper }

// TestGuardTransport: guards share one transport, so connections are used
// again. A client that is passed in keeps its own, and so does a program
// that replaced the default one.
func TestGuardTransport(t *testing.T) {
	a, b := newGuard(t, "https://a.test/", nil), newGuard(t, "https://b.test/", nil)
	tr, ok := a.HTTP.Transport.(*http.Transport)
	if !ok || a.HTTP.Transport != b.HTTP.Transport {
		t.Fatalf("transports %T and %T, want one shared *http.Transport", a.HTTP.Transport, b.HTTP.Transport)
	}
	if tr == http.DefaultTransport || http.DefaultTransport.(*http.Transport).ResponseHeaderTimeout != 0 {
		t.Error("the default transport was changed")
	}
	if tr.ResponseHeaderTimeout < max(provider.FirstEvent, provider.FirstEventOllama) {
		t.Errorf("the client gives up after %s, before the registry does", tr.ResponseHeaderTimeout)
	}
	own := &http.Transport{}
	if g := newGuard(t, "https://a.test/", &http.Client{Transport: own}); g.HTTP.Transport != own {
		t.Error("a passed-in client lost its transport")
	}
	was := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = was })
	wrapped := &roundTripper{was}
	http.DefaultTransport = wrapped
	if g := newGuard(t, "https://a.test/", nil); g.HTTP.Transport != wrapped {
		t.Errorf("transport %T, want the replaced default", g.HTTP.Transport)
	}
}

// TestGuardHostCase: only A to Z are the same in both cases. Unicode also
// folds ſ to s and the Kelvin sign to k.
func TestGuardHostCase(t *testing.T) {
	g := newGuard(t, "https://ask.test/", nil)
	first, _ := http.NewRequest("GET", "https://ask.test/", nil)
	for u, ok := range map[string]bool{"https://ASK.test/x": true, "https://a\u017fk.test/x": false, "https://as\u212a.test/x": false} {
		r, err := http.NewRequest("GET", u, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := g.HTTP.CheckRedirect(r, []*http.Request{first}); (err == nil) != ok {
			t.Errorf("%+q: %v, want followed: %v", u, err, ok)
		}
	}
}

// TestGuardRedirectText: with the longest addresses the text still ends
// with our own words, within the 300 characters a turn shows.
func TestGuardRedirectText(t *testing.T) {
	base := "https://" + strings.Repeat("base.", 50) + "test/"
	g := newGuard(t, base, nil)
	first, _ := http.NewRequest("GET", base, nil)
	for _, to := range []string{
		strings.Repeat("s", 500) + "://" + strings.Repeat("a", 5000) + ".test/",
		"https://" + strings.Repeat("%C3%BC", 5000) + ".test/",
	} {
		r, err := http.NewRequest("GET", to, nil)
		if err != nil {
			t.Fatal(err)
		}
		err = g.HTTP.CheckRedirect(r, []*http.Request{first})
		if err == nil || len(err.Error()) > 300 || !strings.HasSuffix(err.Error(), "says that it has moved") {
			t.Errorf("text %q", err)
		}
	}
}
