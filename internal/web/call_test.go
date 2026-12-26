package web

import (
	"net/http"
	"net/url"
	"testing"
)

func TestWithQuery(t *testing.T) {
	q := url.Values{"b": {"x y", "&"}}
	for raw, want := range map[string]string{
		"https://a.example/p":             "https://a.example/p?b=x+y&b=%26",
		"https://a.example/p?a=1":         "https://a.example/p?a=1&b=x+y&b=%26",
		"https://a.example/p?a=1&":        "https://a.example/p?a=1&b=x+y&b=%26",
		"https://a.example/p?a=x%20y":     "https://a.example/p?a=x%20y&b=x+y&b=%26",
		"https://a.example/p?q=caf\u00e9": "https://a.example/p?q=caf%C3%A9&b=x+y&b=%26",
	} {
		if got, err := WithQuery(raw, q); err != nil || got != want {
			t.Errorf("%s: %s, %v; want %s", raw, got, err, want)
		}
	}
	if got, err := WithQuery("https://a.example/p?a=x y", nil); err != nil || got != "https://a.example/p?a=x%20y" {
		t.Errorf("a space: %s, %v", got, err)
	}
	if _, err := WithQuery("ftp://a.example/", q); err == nil {
		t.Error("ftp passes")
	}
}

func TestResponseText(t *testing.T) {
	for _, c := range []struct {
		ct, body, want string
		ok             bool
	}{
		{"application/json", `{"a": 1}`, `{"a": 1}`, true},
		{"", "\ufeffcaf\u00e9", "caf\u00e9", true},
		{"text/plain; charset=windows-1252", "caf\xe9", "caf\u00e9", true},
		{"text/html", "<p>" + "caf\u00e9", "<p>caf\u00e9", true},
		{"text/plain; charset=nope", "caf\u00e9", "caf\u00e9", true},
		{"text/plain", "\x89PNG\r\n\x1a\n\x00", "", false},
		{"text/plain", "", "", true},
	} {
		r := Response{Header: http.Header{"Content-Type": {c.ct}}, Body: []byte(c.body)}
		if got, ok := r.Text(); got != c.want || ok != c.ok {
			t.Errorf("%s %q: %q %v", c.ct, c.body, got, ok)
		}
	}
}

func TestPrivateName(t *testing.T) {
	for h, want := range map[string]bool{"127.0.0.1": true, "::1": true, "10.0.0.1": true, "169.254.1.1": true, "localhost": true,
		"app.localhost": true, "8.8.8.8": false, "example.com": false, "notlocalhost": false,
		"::%1": true, "64:ff9b::7f00:1%1": true, "fe80::1%eth0": true, "2001:4860:4860::8888%1": false} {
		if got := PrivateName(h); got != want {
			t.Errorf("%s: %v", h, got)
		}
	}
}
