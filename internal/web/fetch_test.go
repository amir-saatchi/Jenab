package web

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"

	"golang.org/x/text/encoding/charmap"
)

// fakeResolver maps names to addresses; other names don't resolve.
type fakeResolver map[string][]netip.Addr

func (f fakeResolver) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	if a, ok := f[host]; ok {
		return a, nil
	}
	return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
}

var zwnj = string(rune(0x200C))

const article = `<!doctype html><html><head><meta charset="utf-8">
<title>Laptop X review | Example News</title>
<meta property="og:title" content="Laptop X review">
</head><body>
<nav><a href="/">Home</a> <a href="/news">News</a> <a href="/about">About us</a></nav>
<article><h1>Laptop X review</h1>
<p>The Laptop X is a thin machine with a bright screen. We used it for two weeks of travel and daily work, and the battery lasted a full day of writing and browsing.</p>
<p>Its keyboard is quiet and firm. The trackpad is large and precise, and the speakers are better than most at this price. The fan stays silent under light load.</p>
<table><tr><th>Model</th><th>Price</th></tr><tr><td>Laptop X 13</td><td>999 EUR</td></tr><tr><td>Laptop X 15</td><td>1,299 EUR</td></tr></table>
<p>See the <a href="/specs">full specs</a> for details.</p>
</article>
<footer>Cookie settings · Imprint · Newsletter signup</footer>
</body></html>`

// server serves a few pages; its address is 127.0.0.1, reached as site.test.
func server(t *testing.T) (*httptest.Server, *Client, string) {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/article", func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.UserAgent(), "Jenab") {
			http.Error(w, "no agent", http.StatusBadRequest)
			return
		}
		fmt.Fprint(w, article)
	})
	mux.HandleFunc("/js", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `<html><head><title>App</title><script src="app.js"></script></head><body><div id="root">Loading…</div></body></html>`)
	})
	mux.HandleFunc("/fa", func(w http.ResponseWriter, r *http.Request) {
		// windows-1256, named only in <meta>. It has no Persian yeh, so
		// such pages use the Arabic one.
		page := `<html><head><meta http-equiv="Content-Type" content="text/html; charset=windows-1256"><title>قيمت بيت` + zwnj + `کوين</title></head><body><article><p>` +
			strings.Repeat("قيمت بيت"+zwnj+"کوين امروز بالا رفت و بازار ارز ديجيتال آرام بود. ", 8) + `</p></article></body></html>`
		b, err := charmap.Windows1256.NewEncoder().Bytes([]byte(page))
		if err != nil {
			t.Error(err)
		}
		w.Header().Set("Content-Type", "text/html")
		w.Write(b)
	})
	mux.HandleFunc("/text", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		fmt.Fprint(w, "plain words")
	})
	mux.HandleFunc("/big", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		chunk := strings.Repeat("x", 1<<16)
		for range (6 << 20) / len(chunk) {
			fmt.Fprint(w, chunk)
		}
	})
	mux.HandleFunc("/pdf", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/pdf")
		fmt.Fprint(w, "%PDF-1.7")
	})
	mux.HandleFunc("/missing", http.NotFound)
	mux.HandleFunc("/loop", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/loop", http.StatusFound) })
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	loop := netip.MustParseAddr("127.0.0.1")
	c := NewClient(Options{Resolver: fakeResolver{
		"site.test":    {loop},
		"private.test": {netip.MustParseAddr("10.1.2.3")},
		"local.test":   {loop},
	}})
	return srv, c, port
}

// onlySite is the project exception for the test server's name.
func onlySite(host string) bool { return host == "site.test" }

func TestFetchArticle(t *testing.T) {
	_, c, port := server(t)
	p, err := c.Fetch(t.Context(), "http://site.test:"+port+"/article", Rules{Private: onlySite})
	if err != nil {
		t.Fatal(err)
	}
	if p.Title != "Laptop X review" {
		t.Errorf("title %q", p.Title)
	}
	for _, want := range []string{"bright screen", "keyboard is quiet", "| Laptop X 15 | 1,299 EUR |", "(http://site.test:" + port + "/specs)"} {
		if !strings.Contains(p.Text, want) {
			t.Errorf("text lacks %q:\n%s", want, p.Text)
		}
	}
	for _, leak := range []string{"Cookie settings", "About us"} {
		if strings.Contains(p.Text, leak) {
			t.Errorf("text has %q:\n%s", leak, p.Text)
		}
	}
	if p.NeedsJavaScript || p.Truncated || p.MIME != "text/html" {
		t.Errorf("page %+v", p)
	}
}

func TestFetchCharset(t *testing.T) {
	_, c, port := server(t)
	p, err := c.Fetch(t.Context(), "http://site.test:"+port+"/fa", Rules{Private: onlySite})
	if err != nil {
		t.Fatal(err)
	}
	if want := "قيمت بيت" + zwnj + "کوين"; p.Title != want {
		t.Errorf("title %q, want %q", p.Title, want)
	}
	if !strings.Contains(p.Text, "بيت"+zwnj+"کوين امروز بالا رفت") || strings.ContainsRune(p.Text, 0xFFFD) {
		t.Errorf("text %q", p.Text)
	}
}

func TestFetchKinds(t *testing.T) {
	_, c, port := server(t)
	base := "http://site.test:" + port
	p, err := c.Fetch(t.Context(), base+"/js", Rules{Private: onlySite})
	if err != nil || !p.NeedsJavaScript {
		t.Errorf("js page: %+v, %v", p, err)
	}
	p, err = c.Fetch(t.Context(), base+"/text", Rules{Private: onlySite})
	if err != nil || p.Text != "plain words" || p.NeedsJavaScript || p.MIME != "text/plain" {
		t.Errorf("text: %+v, %v", p, err)
	}
	p, err = c.Fetch(t.Context(), base+"/big", Rules{Private: onlySite})
	if err != nil || !p.Truncated || len(p.Text) != MaxBody {
		t.Errorf("big: %d bytes, truncated %v, %v", len(p.Text), p.Truncated, err)
	}
	if _, err := c.Fetch(t.Context(), base+"/pdf", Rules{Private: onlySite}); !errors.Is(err, ErrNotPage) {
		t.Errorf("pdf: %v", err)
	}
	var se *StatusError
	if _, err := c.Fetch(t.Context(), base+"/missing", Rules{Private: onlySite}); !errors.As(err, &se) || se.Status != 404 {
		t.Errorf("missing: %v", err)
	}
	if _, err := c.Fetch(t.Context(), base+"/loop", Rules{Private: onlySite}); err == nil || !strings.Contains(err.Error(), "redirects") {
		t.Errorf("loop: %v", err)
	}
}

func TestFetchBlocked(t *testing.T) {
	srv, c, port := server(t)
	mux := srv.Config.Handler.(*http.ServeMux)
	mux.HandleFunc("/to-loopback", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://127.0.0.1:"+port+"/article", http.StatusFound)
	})
	mux.HandleFunc("/to-local", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://local.test:"+port+"/article", http.StatusMovedPermanently)
	})
	mux.HandleFunc("/to-file", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "file:///C:/Windows/win.ini", http.StatusFound)
	})
	base := "http://site.test:" + port
	for _, tc := range []struct{ name, url string }{
		{"redirect to 127.0.0.1", base + "/to-loopback"},
		{"redirect to a name for 127.0.0.1", base + "/to-local"},
		{"redirect to file", base + "/to-file"},
		{"name for a private address", "http://private.test:" + port + "/article"},
		{"name for loopback", "http://local.test:" + port + "/article"},
		{"loopback address", "http://127.0.0.1:" + port + "/article"},
		{"IPv6 loopback", "http://[::1]:" + port + "/article"},
		{"mapped loopback", "http://[::ffff:127.0.0.1]:" + port + "/article"},
		{"file URL", "file:///C:/Windows/win.ini"},
		{"ftp URL", "ftp://site.test/x"},
		{"user in URL", "http://user:pw@site.test:" + port + "/article"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := c.Fetch(t.Context(), tc.url, Rules{Private: onlySite})
			var b *BlockedError
			if !errors.As(err, &b) {
				t.Fatalf("got %v, want a BlockedError", err)
			}
		})
	}
	// Without the exception the test server itself is blocked.
	if _, err := c.Fetch(t.Context(), base+"/article", Rules{}); err == nil {
		t.Error("site.test without an exception was fetched")
	}
}

func TestBlockedAddresses(t *testing.T) {
	for _, tc := range []struct {
		addr    string
		blocked bool
	}{
		{"127.0.0.1", true}, {"127.8.9.10", true}, {"::1", true}, {"::ffff:127.0.0.1", true},
		{"10.0.0.1", true}, {"172.16.5.4", true}, {"172.31.255.255", true}, {"192.168.1.1", true},
		{"169.254.169.254", true}, {"fe80::1", true}, {"fc00::1", true}, {"fd12:3456::1", true},
		{"0.0.0.0", true}, {"::", true}, {"::ffff:0.0.0.0", true}, {"224.0.0.1", true}, {"ff02::1", true},
		{"100.64.0.1", true}, {"100.127.255.255", true}, {"0.1.2.3", true}, {"64:ff9b::10.0.0.1", true},
		{"64:ff9b::7f00:1", true}, {"64:ff9b:1::1", true}, {"2002:c0a8:101::1", true}, {"2002:7f00:1::", true},
		{"::10.0.0.1", true}, {"::192.168.1.1", true}, {"::ffff:100.64.0.1", true},
		{"8.8.8.8", false}, {"172.32.0.1", false}, {"2001:4860:4860::8888", false}, {"::ffff:8.8.8.8", false},
		{"100.63.255.255", false}, {"100.128.0.1", false}, {"64:ff9b::8.8.8.8", false}, {"2002:808:808::1", false},
		{"::8.8.8.8", false},
		// With a zone, as the address without it.
		{"::%1", true}, {"::1%1", true}, {"fe80::1%eth0", true}, {"fd12:3456::1%1", true}, {"ff02::1%1", true},
		{"::ffff:127.0.0.1%1", true}, {"::ffff:0.0.0.0%1", true}, {"64:ff9b::7f00:1%1", true}, {"64:ff9b:1::1%1", true},
		{"2002:7f00:1::%1", true}, {"2002:c0a8:101::1%1", true}, {"::10.0.0.1%1", true}, {"::127.0.0.1%1", true},
		{"2001:4860:4860::8888%1", false}, {"64:ff9b::8.8.8.8%1", false},
		// Site-local, reserved and broadcast, and the addresses next to them.
		{"fec0::1", true}, {"feff:ffff::1", true}, {"fec0::1%1", true},
		{"240.0.0.1", true}, {"255.255.255.254", true}, {"255.255.255.255", true}, {"::ffff:240.0.0.1", true}, {"64:ff9b::240.0.0.1", true},
		{"192.0.0.1", true}, {"192.0.0.171", true}, {"192.0.0.255", true}, {"192.0.1.1", false}, {"191.255.255.255", false},
		// The addresses "fake IP" DNS gives public names stay allowed.
		{"198.18.0.1", false}, {"198.19.255.255", false}, {"64:ff9b::198.18.0.1", false},
		// IPv4-translated.
		{"::ffff:0:127.0.0.1", true}, {"::ffff:0:10.0.0.1", true}, {"::ffff:0:10.0.0.1%1", true}, {"::ffff:0:8.8.8.8", false},
		{"::fffe:0:10.0.0.1", false}, {"::ffff:1:10.0.0.1", false},
		// Teredo: the server 65.54.227.120, then the client inverted, here
		// 192.0.2.45, 10.0.0.1 and 127.0.0.1; the last has a server of
		// 10.0.0.1. Its prefix is a small part of 2001::/16.
		{"2001:0:4136:e378:8000:63bf:3fff:fdd2", false}, {"2001:0:4136:e378:8000:63bf:f5ff:fffe", true},
		{"2001:0:4136:e378:8000:63bf:80ff:fffe", true}, {"2001:0:a00:1:8000:63bf:3fff:fdd2", true},
		{"2001:1::f5ff:fffe", false}, {"2001:470::f5ff:fffe", false}, {"2001:4860:4860::f5ff:fffe", false},
		// ISATAP, under any prefix.
		{"2001:4860::5efe:10.0.0.1", true}, {"2001:4860::200:5efe:192.168.1.1", true}, {"2001:4860:1:2:0:5efe:127.0.0.1", true},
		{"2002:808:808::5efe:10.0.0.1", true}, {"2001:0:4136:e378:0:5efe:3fff:fdd2", false}, {"2001:4860::5efe:10.0.0.1%1", true},
		{"2001:4860::5efe:8.8.8.8", false}, {"2001:4860::200:5efe:8.8.8.8", false}, {"2001:4860::100:5efe:10.0.0.1", false},
		{"2001:4860::5eff:10.0.0.1", false}, {"2001:4860:0:5efe:a00:1::", false},
	} {
		if got := blocked(netip.MustParseAddr(tc.addr)) != ""; got != tc.blocked {
			t.Errorf("%s: blocked %v, want %v", tc.addr, got, tc.blocked)
		}
	}
}

// An address on this computer is one in any spelling, with a zone too.
func TestOnThisComputer(t *testing.T) {
	for addr, want := range map[string]bool{
		"127.0.0.1": true, "0.0.0.0": true, "0.1.2.3": true, "::": true, "::1": true, "::ffff:127.0.0.1": true,
		"64:ff9b::7f00:1": true, "2002:7f00:1::": true, "::127.0.0.1": true,
		"::%1": true, "::1%1": true, "::ffff:127.0.0.1%1": true, "64:ff9b::7f00:1%1": true, "2002:7f00:1::%1": true, "::127.0.0.1%1": true,
		"::ffff:0:127.0.0.1": true, "2001:0:4136:e378:8000:63bf:80ff:fffe": true, "2001:4860::5efe:127.0.0.1": true,
		"::ffff:0:10.0.0.1": false, "2001:0:4136:e378:8000:63bf:f5ff:fffe": false, "2001:4860::5efe:10.0.0.1": false,
		"fec0::1": false, "240.0.0.1": false, "255.255.255.255": false, "192.0.0.1": false,
		"10.0.0.1": false, "fe80::1": false, "fe80::1%1": false, "64:ff9b::10.0.0.1%1": false, "2001:4860:4860::8888%1": false,
	} {
		if got := onThisComputer(netip.MustParseAddr(addr)); got != want {
			t.Errorf("%s: %v, want %v", addr, got, want)
		}
	}
}

func TestFetchRedirectsAndKinds(t *testing.T) {
	srv, c, port := server(t)
	mux := srv.Config.Handler.(*http.ServeMux)
	// /hops/n redirects n more times, then serves text.
	mux.HandleFunc("/hops/{n}", func(w http.ResponseWriter, r *http.Request) {
		n, _ := strconv.Atoi(r.PathValue("n"))
		if n == 0 {
			fmt.Fprint(w, "arrived")
			return
		}
		http.Redirect(w, r, "/hops/"+strconv.Itoa(n-1), http.StatusFound)
	})
	serve := func(path, ctype, body string) {
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", ctype)
			fmt.Fprint(w, body)
		})
	}
	article := `<html><head><title>Coins</title></head><body><article>` +
		strings.Repeat("<p>Bitcoin and Ether prices moved little this week, and trading was quiet on most exchanges.</p>", 5) + `</article></body></html>`
	serve("/xhtml", "application/xhtml+xml; charset=utf-8", article)
	serve("/feed", "application/atom+xml", "<feed><title>Coins</title></feed>")
	serve("/data", "application/ld+json", `{"name": "Coins"}`)
	base := "http://site.test:" + port

	p, err := c.Fetch(t.Context(), base+"/hops/10", Rules{Private: onlySite})
	if err != nil || p.Text != "arrived" || p.URL != base+"/hops/0" {
		t.Errorf("10 redirects: %+v, %v", p, err)
	}
	if _, err := c.Fetch(t.Context(), base+"/hops/11", Rules{Private: onlySite}); err == nil || !strings.Contains(err.Error(), "more than 10 redirects") {
		t.Errorf("11 redirects: %v", err)
	}
	p, err = c.Fetch(t.Context(), base+"/xhtml", Rules{Private: onlySite})
	if err != nil || p.Title != "Coins" || !strings.Contains(p.Text, "trading was quiet") || strings.Contains(p.Text, "<p>") {
		t.Errorf("xhtml: %+v, %v", p, err)
	}
	for _, path := range []string{"/feed", "/data"} {
		p, err := c.Fetch(t.Context(), base+path, Rules{Private: onlySite})
		if err != nil || p.Title != "" || !strings.Contains(p.Text, "Coins") {
			t.Errorf("%s: %+v, %v", path, p, err)
		}
	}
}

func TestFetchRedirectCheck(t *testing.T) {
	srv, c, port := server(t)
	mux := srv.Config.Handler.(*http.ServeMux)
	mux.HandleFunc("/to-other", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://local.test:"+port+"/article", http.StatusFound)
	})
	mux.HandleFunc("/to-self", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://site.test:"+port+"/text", http.StatusFound)
	})
	both := func(h string) bool { return h == "site.test" || h == "local.test" }
	var asked []string
	refuse := errors.New("not approved")
	r := Rules{Private: both, Redirect: func(_ context.Context, to *url.URL) error {
		asked = append(asked, to.String())
		return refuse
	}}
	base := "http://site.test:" + port
	_, err := c.Fetch(t.Context(), base+"/to-other", r)
	var re *RedirectError
	want := "http://local.test:" + port + "/article"
	if !errors.As(err, &re) || re.URL != want || !errors.Is(err, refuse) || len(asked) != 1 {
		t.Errorf("to another host: %v, asked %q", err, asked)
	}
	// A redirect within the host isn't asked about.
	asked = nil
	p, err := c.Fetch(t.Context(), base+"/to-self", r)
	if err != nil || p.Text != "plain words" || len(asked) != 0 {
		t.Errorf("same host: %+v, %v, asked %q", p.URL, err, asked)
	}
	// Allowed, it is followed.
	r.Redirect = func(context.Context, *url.URL) error { return nil }
	if p, err := c.Fetch(t.Context(), base+"/to-other", r); err != nil || p.URL != want {
		t.Errorf("allowed: %+v, %v", p.URL, err)
	}
}

func TestHost(t *testing.T) {
	for raw, want := range map[string]string{
		"http://EXAMPLE.com./":       "example.com",
		"http://example.com../":      "example.com",
		"http://bücher.de/":          "xn--bcher-kva.de",
		"http://[0:0::1]:8080/":      "::1",
		"http://[::1]/":              "::1",
		"http://[2001:DB8:0::1]/":    "2001:db8::1",
		"http://[::ffff:1.2.3.4]/":   "1.2.3.4",
		"http://1.1.1.1./":           "1.1.1.1",
		"http://a_b.example.org/x/y": "a_b.example.org",
	} {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		if got := Host(u); got != want {
			t.Errorf("Host(%s) = %q, want %q", raw, got, want)
		}
	}
}

func TestCheckURLNumericHosts(t *testing.T) {
	for _, raw := range []string{
		"http://16843009/", "http://0x01010101/", "http://1.1/", "http://1.1.1/", "http://010.0.0.1/",
		"http://1.1.1.1.1/", "http://0x7f.1/", "http://a.0x/", "http://example.123/", "http://16843009./",
	} {
		var b *BlockedError
		if _, err := CheckURL(raw); !errors.As(err, &b) {
			t.Errorf("%s: %v, want a BlockedError", raw, err)
		}
	}
	for _, raw := range []string{"http://1.1.1.1/", "http://[::1]/", "http://123.example.com/", "http://0xdead.example/", "http://example.com./"} {
		if _, err := CheckURL(raw); err != nil {
			t.Errorf("%s: %v", raw, err)
		}
	}
	if _, err := CheckURL("http://./"); err == nil {
		t.Error("a host of dots passed")
	}
}

// zonedHosts are addresses with a zone as a URL writes them. Most reach
// this computer; no spelling of one is a host a request may have.
var zonedHosts = []string{
	"[::%251]", "[::%25%31]", "[0:0::0%251]", "[::1%251]", "[::1%251.]", "[fe80::1%25eth0]", "[FE80::1%25ETH0]",
	"[::ffff:127.0.0.1%251]", "[::FFFF:7F00:1%251]", "[64:ff9b::7f00:1%251]", "[2002:7f00:1::%251]", "[::127.0.0.1%251]",
	"[2001:4860:4860::8888%251]", "127.0.0.1%251",
}

func TestCheckURLZones(t *testing.T) {
	for _, h := range zonedHosts {
		var b *BlockedError
		if _, err := CheckURL("http://" + h + ":11434/x"); !errors.As(err, &b) || !strings.Contains(b.Reason, "zone") {
			t.Errorf("%s: %v, want a BlockedError about the zone", h, err)
		}
	}
	// A % elsewhere in the URL is no zone.
	if _, err := CheckURL("http://[2001:4860:4860::8888]/a%25b?c=%251"); err != nil {
		t.Error(err)
	}
}

// A URL whose host has a zone makes no connection and asks nothing, as
// the first URL and as a redirect's target, with the client all fetches
// share and with a fetch's own.
func TestFetchZonesBlocked(t *testing.T) {
	srv, _, port := server(t)
	mux := srv.Config.Handler.(*http.ServeMux)
	mux.HandleFunc("/to", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "http://"+r.URL.Query().Get("host")+":"+port+"/text")
		w.WriteHeader(http.StatusFound)
	})
	// Every address leads to the test server, so a fetch that isn't
	// refused succeeds, on any system.
	var mu sync.Mutex
	var dials []string
	dialed := func() []string {
		mu.Lock()
		defer mu.Unlock()
		d := dials
		dials = nil
		return d
	}
	asks := 0
	ask := func(context.Context, PrivateRequest) error { asks++; return nil }
	for _, h := range zonedHosts {
		for name, r := range map[string]Rules{"shared": {}, "own": {AskPrivate: ask}} {
			// A new client, so no connection is left from the last fetch.
			c := NewClient(Options{
				Resolver: fakeResolver{"public.test": {netip.MustParseAddr("203.0.113.7")}},
				Dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
					mu.Lock()
					dials = append(dials, addr)
					mu.Unlock()
					return new(net.Dialer).DialContext(ctx, network, srv.Listener.Addr().String())
				},
			})
			asks = 0
			var b *BlockedError
			_, err := c.Fetch(t.Context(), "http://"+h+":"+port+"/text", r)
			if d := dialed(); !errors.As(err, &b) || len(d) != 0 || asks != 0 {
				t.Errorf("%s, %s client: %v, connected to %q, asked %d", h, name, err, d, asks)
			}
			_, err = c.Fetch(t.Context(), "http://public.test:"+port+"/to?host="+url.QueryEscape(h), r)
			if d := dialed(); !errors.As(err, &b) || len(d) != 1 || d[0] != "203.0.113.7:"+port || asks != 0 {
				t.Errorf("redirect to %s, %s client: %v, connected to %q, asked %d", h, name, err, d, asks)
			}
			c.hc.CloseIdleConnections()
		}
	}
}

// A resolver other than Go's own may give an address with a zone. It is
// judged without the zone, and connected to as it was judged.
func TestDialZones(t *testing.T) {
	for _, tc := range []struct {
		addr, dialed string
		local        bool
	}{
		{"::%1", "[::]:80", true},
		{"::1%1", "[::1]:80", true},
		{"::ffff:127.0.0.1%1", "127.0.0.1:80", true},
		{"64:ff9b::7f00:1%1", "[64:ff9b::7f00:1]:80", true},
		{"fd12:3456::1%1", "[fd12:3456::1]:80", false},
		{"fe80::1%eth0", "[fe80::1]:80", false},
	} {
		dials := make(chan string, 10)
		c := NewClient(Options{
			Resolver: fakeResolver{"zoned.test": {netip.MustParseAddr(tc.addr)}},
			Dial: func(_ context.Context, _, addr string) (net.Conn, error) {
				dials <- addr
				return nil, errors.New("no connection in this test")
			},
		})
		var b *BlockedError
		if _, err := c.Fetch(t.Context(), "http://zoned.test/", Rules{}); !errors.As(err, &b) || !b.Private || len(dials) != 0 {
			t.Errorf("%s: %v, %d connections", tc.addr, err, len(dials))
		}
		next := func() string {
			select {
			case d := <-dials:
				return d
			default:
				return ""
			}
		}
		for next() != "" {
		}
		var asked []PrivateRequest
		allow := func(_ context.Context, r PrivateRequest) error { asked = append(asked, r); return nil }
		c.Fetch(t.Context(), "http://zoned.test/", Rules{AskPrivate: allow})
		if len(asked) != 1 || asked[0].Local != tc.local || net.JoinHostPort(asked[0].Addrs[0].String(), "80") != tc.dialed {
			t.Errorf("%s: asked %+v, want %q", tc.addr, asked, tc.dialed)
		}
		if got := next(); got != tc.dialed || len(dials) != 0 {
			t.Errorf("%s: connected to %q, want %q", tc.addr, got, tc.dialed)
		}
		// The user's exception holds as before.
		c.Fetch(t.Context(), "http://zoned.test/", Rules{Private: func(h string) bool { return h == "zoned.test" }})
		if got := next(); got != tc.dialed || len(dials) != 0 {
			t.Errorf("%s, an exception: connected to %q, want %q", tc.addr, got, tc.dialed)
		}
	}
}

// A private address the exceptions don't allow is asked about, with what
// it is; allowed, this fetch connects to it, denied, it is blocked with
// the answer. Without a PrivateAsk it is blocked (6.7, 8.8).
func TestFetchAsksPrivate(t *testing.T) {
	srv, c, port := server(t)
	mux := srv.Config.Handler.(*http.ServeMux)
	mux.HandleFunc("/to-local", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://local.test:"+port+"/text", http.StatusFound)
	})
	var asked []PrivateRequest
	answer := error(nil)
	r := Rules{Private: onlySite, AskPrivate: func(_ context.Context, r PrivateRequest) error {
		asked = append(asked, r)
		return answer
	}}
	loop := netip.MustParseAddr("127.0.0.1")

	p, err := c.Fetch(t.Context(), "http://local.test:"+port+"/text", r)
	if err != nil || p.Text != "plain words" {
		t.Fatalf("allowed: %+v, %v", p, err)
	}
	want := PrivateRequest{Host: "local.test", Addrs: []netip.Addr{loop}, Name: true, Local: true}
	if len(asked) != 1 || fmt.Sprint(asked[0]) != fmt.Sprint(want) {
		t.Errorf("asked %+v, want %+v", asked, want)
	}

	// An address, not a name; and the exception isn't asked about.
	asked = nil
	if _, err := c.Fetch(t.Context(), "http://127.0.0.1:"+port+"/text", r); err != nil || len(asked) != 1 || asked[0].Name || asked[0].Host != "127.0.0.1" {
		t.Errorf("address: %v, asked %+v", err, asked)
	}
	asked = nil
	if _, err := c.Fetch(t.Context(), "http://site.test:"+port+"/text", r); err != nil || len(asked) != 0 {
		t.Errorf("exception: %v, asked %+v", err, asked)
	}

	// A redirect names the host before it.
	asked = nil
	p, err = c.Fetch(t.Context(), "http://site.test:"+port+"/to-local", r)
	if err != nil || p.Text != "plain words" || len(asked) != 1 || asked[0].From != "site.test" || asked[0].Host != "local.test" {
		t.Errorf("redirect: %+v, %v, asked %+v", p.URL, err, asked)
	}

	// The local network, not this computer; denied, it is blocked with
	// the answer, and nothing is connected.
	asked, answer = nil, errors.New("the user denied it")
	_, err = c.Fetch(t.Context(), "http://private.test:"+port+"/text", r)
	var b *BlockedError
	if !errors.As(err, &b) || !b.Private || !strings.Contains(err.Error(), "a private address (10.1.2.3): the user denied it") {
		t.Errorf("denied: %v", err)
	}
	if len(asked) != 1 || asked[0].Local || asked[0].Addrs[0] != netip.MustParseAddr("10.1.2.3") {
		t.Errorf("local network: asked %+v", asked)
	}

	// No one to ask: blocked as before.
	if _, err := c.Fetch(t.Context(), "http://local.test:"+port+"/text", Rules{Private: onlySite}); !errors.As(err, &b) || !b.Private {
		t.Errorf("no ask: %v", err)
	}

	// Stop while it asks ends the fetch with the cancellation.
	ctx, cancel := context.WithCancel(t.Context())
	stop := Rules{AskPrivate: func(ctx context.Context, _ PrivateRequest) error {
		cancel()
		return context.Cause(ctx)
	}}
	if _, err := c.Fetch(ctx, "http://local.test:"+port+"/text", stop); !errors.Is(err, context.Canceled) || errors.As(err, &b) {
		t.Errorf("stopped: %v", err)
	}
}

// flipResolver gives a name a new address on each lookup, as a DNS
// rebinding attack does.
type flipResolver struct{ addrs []netip.Addr }

func (f *flipResolver) LookupNetIP(context.Context, string, string) ([]netip.Addr, error) {
	a := f.addrs[0]
	f.addrs = f.addrs[1:]
	return []netip.Addr{a}, nil
}

// An answer holds for the addresses it was asked about: a name that
// resolves to another one asks again.
func TestPrivateAnswerHoldsForItsAddress(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	c := NewClient(Options{Resolver: &flipResolver{addrs: []netip.Addr{netip.MustParseAddr("127.0.0.1"), netip.MustParseAddr("192.168.1.1")}}})
	var asked []PrivateRequest
	f := &fetchState{ctx: t.Context(), from: map[string]string{}, allowed: map[string][]netip.Addr{},
		ask: func(_ context.Context, r PrivateRequest) error {
			asked = append(asked, r)
			if len(asked) > 1 {
				return errors.New("no")
			}
			return nil
		}}
	dial := c.dialer(nil, f)
	conn, err := dial(t.Context(), "tcp", "flip.test:"+port)
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
	if _, err := dial(t.Context(), "tcp", "flip.test:"+port); err == nil || len(asked) != 2 || asked[1].Addrs[0] != netip.MustParseAddr("192.168.1.1") {
		t.Errorf("second address: %v, asked %+v", err, asked)
	}
}

func TestParseHost(t *testing.T) {
	for in, want := range map[string]string{
		" NAS.local ":     "nas.local",
		"localhost.":      "localhost",
		"127.0.0.1":       "127.0.0.1",
		"::1":             "::1",
		"[0:0::1]":        "::1",
		"::ffff:10.0.0.1": "10.0.0.1",
		"رایانه.local":    "xn--mgba2a5ff90f.local",
		"my_box":          "my_box",
	} {
		if got, err := ParseHost(in); err != nil || got != want {
			t.Errorf("ParseHost(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "  ", "http://nas.local", "nas.local/x", "nas.local:8080", "127.0.0.1:8099", "[::1]:80",
		"user@nas.local", "a b", "1.1", "16843009", "*.example.com", "a..b", "fe80::1%eth0", "::%1", "[::%1]", "::ffff:127.0.0.1%1", "127.0.0.1%1", "[nas.local]", "nas.local?x"} {
		if got, err := ParseHost(in); err == nil {
			t.Errorf("ParseHost(%q) = %q, want an error", in, got)
		}
	}
}

// Private finds a host that reaches only held-back addresses: a private
// address, or a name whose addresses all are. A public address, a name
// with one public address, or a lookup that fails is not (6.7).
func TestClientPrivate(t *testing.T) {
	c := NewClient(Options{Resolver: multiResolver{
		"nas.local":   {"192.168.1.20"},
		"both.test":   {"127.0.0.1", "203.0.113.7"},
		"public.test": {"203.0.113.7"},
		"loop.test":   {"127.0.0.1", "::1"},
		"zoned.test":  {"::%1", "fe80::1%2"},
	}})
	for host, want := range map[string]bool{
		"127.0.0.1": true, "10.0.0.1": true, "[::1]": true, "nas.local": true, "loop.test": true, "LOOP.test.": true,
		"203.0.113.7": false, "both.test": false, "public.test": false, "missing.test": false,
		"::%1": true, "fe80::1%eth0": true, "64:ff9b::7f00:1%1": true, "zoned.test": true, "2001:4860:4860::8888%1": false,
	} {
		if got := c.Private(t.Context(), strings.Trim(host, "[]")); got != want {
			t.Errorf("Private(%q) = %v, want %v", host, got, want)
		}
	}
}

type multiResolver map[string][]string

func (m multiResolver) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	var out []netip.Addr
	for _, a := range m[host] {
		out = append(out, netip.MustParseAddr(a))
	}
	if len(out) == 0 {
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	return out, nil
}

// PrivateOnly: a host whose host card was left to the private card may
// reach only private addresses in this fetch. A name that resolves to a
// public address after the check is refused, and nothing is asked; other
// hosts are not affected (6.7, 8.8).
func TestPrivateOnly(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	c := NewClient(Options{Resolver: &flipResolver{addrs: []netip.Addr{netip.MustParseAddr("203.0.113.7")}}})
	asked := 0
	r := Rules{PrivateOnly: "flip.test", AskPrivate: func(context.Context, PrivateRequest) error { asked++; return nil }}
	_, err := c.Fetch(t.Context(), "http://flip.test:"+port+"/", r)
	var b *BlockedError
	if !errors.As(err, &b) || b.Private || !strings.Contains(err.Error(), "resolved to a public address (203.0.113.7) after it was checked") || asked != 0 {
		t.Errorf("public after the check: %v, asked %d", err, asked)
	}

	// Its private address asks as before.
	c = NewClient(Options{Resolver: &flipResolver{addrs: []netip.Addr{netip.MustParseAddr("127.0.0.1")}}})
	if _, err := c.Fetch(t.Context(), "http://flip.test:"+port+"/", r); !errors.As(err, new(*StatusError)) || asked != 1 {
		t.Errorf("private: %v, asked %d", err, asked)
	}
}
