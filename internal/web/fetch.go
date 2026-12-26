// Package web fetches web pages as readable text, searches the keyless
// sources and the user's search provider, and reads feeds, under the
// network rules of SPEC 6.7 (6.5).
package web

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/net/html/charset"

	"github.com/amir-saatchi/jenab/internal/appinfo"
	"github.com/amir-saatchi/jenab/internal/pageworker"
	"github.com/amir-saatchi/jenab/internal/version"
	"github.com/amir-saatchi/jenab/internal/webcheck"
	"github.com/amir-saatchi/jenab/internal/webpage"
)

// MaxBody caps a response body (SPEC 6.6); the rest is not read.
const MaxBody = 5 << 20

// maxRedirects bounds the redirects a fetch follows.
const maxRedirects = 10

// HostCheck reports whether host may reach private addresses: the
// exceptions in the project settings (SPEC 6.7).
type HostCheck func(host string) bool

// RedirectCheck is asked before a fetch follows a redirect to another
// host, such as one the project hasn't approved (SPEC 8.8). An error stops
// the fetch with a *RedirectError.
type RedirectCheck func(ctx context.Context, to *url.URL) error

// PrivateRequest is a connection to private addresses that the
// exceptions don't allow, for a PrivateAsk.
type PrivateRequest struct {
	Host  string       // as Host spells it
	Addrs []netip.Addr // the private addresses it resolved to
	// Name: the host is a name, so a lookup gave the addresses.
	Name bool
	// Local: every address is on this computer, such as loopback; else
	// they are on the local network.
	Local bool
	From  string // the host that redirected here; "" for the URL's own
}

// PrivateAsk is asked before a fetch connects to private addresses that
// the exceptions don't allow (SPEC 6.7, 8.8). nil lets this fetch connect
// to those addresses; an error refuses them, and the fetch returns it in
// a *BlockedError.
type PrivateAsk func(ctx context.Context, r PrivateRequest) error

// Rules are one fetch's project rules.
type Rules struct {
	Private HostCheck // hosts that may reach private addresses; nil allows none
	// AskPrivate is asked about the other hosts that resolve to private
	// addresses; nil blocks them.
	AskPrivate PrivateAsk
	Redirect   RedirectCheck // nil follows redirects to any host
	// PrivateOnly is a host this fetch may reach only at private
	// addresses: its host card was left to the private card, which asks
	// before it connects (6.7, 8.8). A public address for it is refused,
	// so a name that resolves elsewhere since the check can't skip the
	// host card.
	PrivateOnly string
}

// Resolver finds a host's addresses. net.DefaultResolver is one; tests use
// a fake.
type Resolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

// Options configure a Client.
type Options struct {
	Resolver  Resolver // nil: net.DefaultResolver
	UserAgent string   // "" means DefaultUserAgent()
	// Dial connects to an address the rules have already allowed; nil is
	// net.Dialer. Tests answer a public address from a local server.
	Dial func(ctx context.Context, network, addr string) (net.Conn, error)
	// RootCAs are the certificate authorities to trust; nil is the
	// system's. The scenario runner answers https from its own server.
	RootCAs *x509.CertPool
	// Sources are the search services' addresses; tests point them at
	// local servers. A zero field is the real service.
	Sources Sources
	// Now is the clock for freshness; nil is time.Now.
	Now func() time.Time
}

// ProjectURL is the app's home page, sent in the User-Agent: Wikimedia
// asks for contact information (6.5).
const ProjectURL = "https://github.com/amir-saatchi/Jenab"

// DefaultUserAgent names the app and its version, with a link to it
// (6.5).
func DefaultUserAgent() string {
	return "Mozilla/5.0 (compatible; " + appinfo.Name + "/" + version.Get().Version + "; +" + ProjectURL + ")"
}

// Client is one HTTP client with the network rules: http and https only,
// no proxy, and no private addresses unless the host is an exception,
// checked on the address it connects to, so on every redirect and after
// DNS.
type Client struct {
	hc       *http.Client // pooled, with no exceptions
	resolver Resolver
	dial     func(ctx context.Context, network, addr string) (net.Conn, error)
	agent    string
	sources  Sources
	roots    *x509.CertPool
	now      func() time.Time
}

// NewClient returns a Client.
func NewClient(o Options) *Client {
	c := &Client{resolver: o.Resolver, dial: o.Dial, agent: o.UserAgent, sources: o.Sources.withDefaults(), roots: o.RootCAs, now: o.Now}
	if c.resolver == nil {
		c.resolver = net.DefaultResolver
	}
	if c.dial == nil {
		c.dial = new(net.Dialer).DialContext
	}
	if c.agent == "" {
		c.agent = DefaultUserAgent()
	}
	if c.now == nil {
		c.now = time.Now
	}
	c.hc = &http.Client{Transport: c.transport(nil, nil)}
	return c
}

func (c *Client) transport(allow HostCheck, f *fetchState) *http.Transport {
	var conf *tls.Config
	if c.roots != nil {
		conf = &tls.Config{RootCAs: c.roots}
	}
	return &http.Transport{
		TLSClientConfig:       conf,
		Proxy:                 nil, // a proxy would make the address checks meaningless
		DialContext:           c.dialer(allow, f),
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          20,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 20 * time.Second,
		// A step gives the headers to later steps, so they stay small.
		MaxResponseHeaderBytes: 1 << 20,
	}
}

// client returns the HTTP client for a fetch with these rules. With
// exceptions or a PrivateAsk, its transport is a new one, closed after
// the fetch, so a connection opened under one project's exception or one
// fetch's answer is never reused without it.
func (c *Client) client(ctx context.Context, r Rules) (*http.Client, func()) {
	if r.Private == nil && r.AskPrivate == nil && r.PrivateOnly == "" {
		return &http.Client{Transport: c.hc.Transport, CheckRedirect: checkRedirect(r.Redirect, nil)}, func() {}
	}
	fctx, cancel := context.WithCancel(ctx)
	f := &fetchState{ctx: fctx, ask: r.AskPrivate, only: r.PrivateOnly, from: map[string]string{}, allowed: map[string][]netip.Addr{}}
	t := c.transport(r.Private, f)
	return &http.Client{Transport: t, CheckRedirect: checkRedirect(r.Redirect, f)}, func() {
		cancel()
		f.end()
		t.CloseIdleConnections()
	}
}

// fetchState is one fetch's answers about private addresses.
type fetchState struct {
	// ctx is the fetch's, cancelled when it returns: a dial's own is
	// detached from the request, so Stop wouldn't end the question.
	ctx  context.Context
	ask  PrivateAsk
	only string // Rules.PrivateOnly

	mu      sync.Mutex
	from    map[string]string       // a host the fetch was redirected to → the host before it
	allowed map[string][]netip.Addr // private addresses this fetch may connect to, by host
	ended   bool
	asking  sync.WaitGroup
}

// begin starts a question; false once the fetch has returned. The HTTP
// client returns on Stop without waiting for its dial, so end waits for
// the question: its card is closed before the fetch returns.
func (f *fetchState) begin() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ended {
		return false
	}
	f.asking.Add(1)
	return true
}

func (f *fetchState) end() {
	f.mu.Lock()
	f.ended = true
	f.mu.Unlock()
	f.asking.Wait()
}

// question asks f.ask about r, if the fetch is still running.
func (f *fetchState) question(r PrivateRequest) error {
	if !f.begin() {
		return context.Canceled
	}
	defer f.asking.Done()
	return f.ask(f.ctx, r)
}

func (f *fetchState) redirected(to, from string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.from[to]; !ok {
		f.from[to] = from
	}
}

func (f *fetchState) cameFrom(host string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.from[host]
}

// mayConnect reports whether this fetch's answer allowed host to reach a.
// The answer holds for the addresses it named, so a name that resolves
// to another one later asks again.
func (f *fetchState) mayConnect(host string, a netip.Addr) bool {
	if f == nil {
		return false
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Contains(f.allowed[host], a.Unmap())
}

func (f *fetchState) allow(host string, as []netip.Addr) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.allowed[host] = append(f.allowed[host], as...)
}

// StatusError is a response that wasn't a success.
type StatusError struct {
	URL    string
	Status int
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("web: %s returned %d %s", e.URL, e.Status, http.StatusText(e.Status))
}

// RedirectError is a redirect that the fetch's RedirectCheck refused.
type RedirectError struct {
	URL string // where the redirect goes
	Err error
}

func (e *RedirectError) Error() string { return "web: redirected to " + e.URL + ": " + e.Err.Error() }
func (e *RedirectError) Unwrap() error { return e.Err }

// ErrNotPage is returned for content that isn't a page or text, such as a
// PDF or an image.
var ErrNotPage = errors.New("web: not a web page or text")

// checkRedirect checks each redirect as a new URL, and asks check about
// one to another host, which gets none of the caller's headers
// (dropHeaders). f, if set, learns where each host came from.
func checkRedirect(check RedirectCheck, f *fetchState) func(req *http.Request, via []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		if len(via) > maxRedirects { // this request is redirect number len(via)
			return fmt.Errorf("web: more than %d redirects", maxRedirects)
		}
		if _, err := CheckURL(req.URL.String()); err != nil {
			return err
		}
		dropHeaders(req, via)
		// 307 and 308 send a POST's body again: only to where it was meant
		// to go, never to another origin nor from https to http.
		if req.Body != nil && req.Body != http.NoBody && !keepsHeaders(via[0].URL, req.URL) {
			return &RedirectError{URL: req.URL.String(), Err: errors.New("web: a request with a body isn't sent on to another host")}
		}
		to, from := Host(req.URL), Host(via[len(via)-1].URL)
		if to == from {
			return nil
		}
		if check != nil {
			if err := check(req.Context(), req.URL); err != nil {
				return &RedirectError{URL: req.URL.String(), Err: err}
			}
		}
		if f != nil {
			f.redirected(to, from)
		}
		return nil
	}
}

// dialer connects to one of the host's addresses that the rules allow.
// The check is on the address itself, so a name that resolves to a private
// address is caught, and so is a redirect to one. A private address the
// exceptions don't allow is asked about (f.ask), after the others are
// tried; the answer holds for the addresses asked about, which are the
// ones it connects to.
func (c *Client) dialer(allow HostCheck, f *fetchState) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		var addrs []netip.Addr
		a, err := netip.ParseAddr(host)
		name := err != nil
		if !name {
			addrs = []netip.Addr{a}
		} else {
			addrs, err = c.resolver.LookupNetIP(ctx, "ip", host)
			if err != nil {
				return nil, err
			}
		}
		h := webcheck.Canonical(host)
		exception := allow != nil && allow(h)
		var lastErr error
		var held []netip.Addr // private, and not allowed yet
		dial := func(a netip.Addr) (net.Conn, error) {
			return c.dial(ctx, network, net.JoinHostPort(a.String(), port))
		}
		only := f != nil && f.only != "" && f.only == h
		for _, a := range addrs {
			a = target(a)
			if only && blocked(a) == "" {
				lastErr = &BlockedError{URL: host, Reason: "it resolved to a public address (" + a.String() +
					") after it was checked for a private one; fetch it again"}
				continue
			}
			if why := blocked(a); why != "" && !exception && !f.mayConnect(h, a) {
				held = append(held, a)
				lastErr = &BlockedError{URL: host, Reason: why + " (" + a.String() + ")", Private: true}
				continue
			}
			conn, err := dial(a)
			if err == nil {
				return conn, nil
			}
			lastErr = err
		}
		if len(held) > 0 && f != nil && f.ask != nil {
			r := PrivateRequest{Host: h, Addrs: held, Name: name, Local: true, From: f.cameFrom(h)}
			for _, a := range held {
				r.Local = r.Local && onThisComputer(a)
			}
			if err := f.question(r); err != nil {
				if f.ctx.Err() != nil {
					return nil, err
				}
				return nil, &BlockedError{URL: host, Reason: blocked(held[0]) + " (" + held[0].String() + "): " + err.Error(), Private: true}
			}
			f.allow(h, held)
			for _, a := range held {
				conn, err := dial(a)
				if err == nil {
					return conn, nil
				}
				lastErr = err
			}
		}
		if lastErr == nil {
			lastErr = fmt.Errorf("web: %s has no addresses", host)
		}
		return nil, lastErr
	}
}

// target is a as the rules judge it, ask about it and connect to it: an
// IPv4-mapped address as the IPv4 one, and without a zone, since netip's
// prefixes and IsUnspecified are false for an address that has one. Go's
// own resolver gives no zones.
func target(a netip.Addr) netip.Addr { return a.Unmap().WithZone("") }

// lookupTimeout bounds Private's lookup.
const lookupTimeout = 5 * time.Second

// Private reports whether host reaches only addresses the network rules
// hold back (6.7): it is such an address, or a name whose addresses all
// are, as a fetch would find them now. False if the lookup fails or finds
// none: the fetch then fails or asks on its own.
func (c *Client) Private(ctx context.Context, host string) bool {
	h := webcheck.Canonical(host)
	if a, err := netip.ParseAddr(h); err == nil {
		return blocked(a) != ""
	}
	ctx, cancel := context.WithTimeout(ctx, lookupTimeout)
	defer cancel()
	addrs, err := c.resolver.LookupNetIP(ctx, "ip", h)
	if err != nil || len(addrs) == 0 {
		return false
	}
	for _, a := range addrs {
		if blocked(a) == "" {
			return false
		}
	}
	return true
}

// onThisComputer reports whether a reaches this computer: a loopback or
// unspecified address, or one carried in an IPv6 address.
func onThisComputer(a netip.Addr) bool {
	a = target(a)
	return slices.ContainsFunc(carried(a), onThisComputer) || a.IsLoopback() || a.IsUnspecified() || thisNet.Contains(a)
}

// carried are the IPv4 addresses that an IPv6 address carries, to which a
// gateway or a tunnel passes the traffic on; none for most. Teredo has
// two: the server's, and the client's with its bits inverted.
func carried(a netip.Addr) []netip.Addr {
	if !a.Is6() {
		return nil
	}
	b := a.As16()
	last := netip.AddrFrom4([4]byte(b[12:]))
	var out []netip.Addr
	switch {
	case nat64.Contains(a), translated.Contains(a), compat.Contains(a) && !a.IsLoopback() && !a.IsUnspecified():
		out = append(out, last)
	case sixTo4.Contains(a):
		out = append(out, netip.AddrFrom4([4]byte(b[2:6])))
	case teredo.Contains(a):
		out = append(out, netip.AddrFrom4([4]byte(b[4:8])), netip.AddrFrom4([4]byte{^b[12], ^b[13], ^b[14], ^b[15]}))
	}
	// ISATAP is told by the address's second half, under any prefix:
	// 0:5efe or 200:5efe, then the IPv4 address.
	if b[8]&^2 == 0 && b[9] == 0 && b[10] == 0x5e && b[11] == 0xfe {
		out = append(out, last)
	}
	return out
}

// 198.18.0.0/15, meant for benchmarks, is not here: VPN and proxy apps
// with "fake IP" DNS give every public name an address in it, so holding
// it back would cut their users off from the web.
var (
	shared     = netip.MustParsePrefix("100.64.0.0/10") // carrier-grade NAT
	thisNet    = netip.MustParsePrefix("0.0.0.0/8")
	protocols  = netip.MustParsePrefix("192.0.0.0/24") // a device's or provider's own side of a tunnel; no sites
	future     = netip.MustParsePrefix("240.0.0.0/4")  // never given out; with 255.255.255.255
	siteLocal  = netip.MustParsePrefix("fec0::/10")    // what fc00::/7 replaced
	nat64      = netip.MustParsePrefix("64:ff9b::/96")
	nat64Own   = netip.MustParsePrefix("64:ff9b:1::/48") // local-use NAT64
	sixTo4     = netip.MustParsePrefix("2002::/16")
	teredo     = netip.MustParsePrefix("2001::/32")
	compat     = netip.MustParsePrefix("::/96")           // IPv4-compatible
	translated = netip.MustParsePrefix("::ffff:0:0:0/96") // IPv4-translated
)

// blocked says why a is not allowed, or "" if it is. An IPv6 address that
// carries IPv4 ones is also checked by those.
func blocked(a netip.Addr) string {
	a = target(a)
	for _, v4 := range carried(a) {
		if why := blocked(v4); why != "" {
			return why + " inside an IPv6 address"
		}
	}
	switch {
	case !a.IsValid():
		return "not an address"
	case a.IsLoopback():
		return "a loopback address"
	case a.IsPrivate():
		return "a private address"
	case a.IsLinkLocalUnicast(), a.IsLinkLocalMulticast():
		return "a link-local address"
	case a.IsUnspecified():
		return "an unspecified address"
	case a.IsMulticast(), a.IsInterfaceLocalMulticast():
		return "a multicast address"
	case siteLocal.Contains(a):
		return "a site-local address"
	case shared.Contains(a):
		return "a shared (carrier-grade NAT) address"
	case thisNet.Contains(a), protocols.Contains(a), future.Contains(a), nat64Own.Contains(a):
		return "a reserved address"
	}
	return ""
}

// Page is a fetched page as readable text.
type Page struct {
	URL       string // after redirects
	Title     string
	Text      string // Markdown for HTML pages, else the text as sent
	MIME      string // the response's type, without parameters
	Truncated bool   // the body was cut at MaxBody
	// NeedsJavaScript is set for an HTML page with almost no text without
	// JavaScript, which v1 doesn't run (SPEC 3.7).
	NeedsJavaScript bool
}

// Fetch gets rawURL and turns it into readable text (SPEC 3.7), under the
// project rules r.
func (c *Client) Fetch(ctx context.Context, rawURL string, r Rules) (Page, error) {
	f, err := c.page(ctx, rawURL, r)
	if err != nil {
		return Page{}, err
	}
	p := Page{URL: f.url.String(), MIME: f.mime, Truncated: f.truncated}
	if f.kind == plain {
		p.Text = string(f.text)
		return p, nil
	}
	x, err := pageworker.Read(ctx, webpage.Request{Page: f.text, URL: f.url})
	if err != nil {
		return Page{}, err
	}
	p.Title, p.Text, p.NeedsJavaScript = x.Title, x.Text, x.NeedsJavaScript
	return p, nil
}

// fetched is a page or a text as it came, in UTF-8.
type fetched struct {
	url       *url.URL // after redirects
	mime      string
	kind      textKind // plain or htmlPage
	text      []byte
	truncated bool
}

// page gets rawURL's text under the rules r. A type that isn't text is
// ErrNotPage.
func (c *Client) page(ctx context.Context, rawURL string, r Rules) (fetched, error) {
	h := http.Header{"Accept": {"text/html,application/xhtml+xml,text/plain;q=0.9,*/*;q=0.5"}}
	pageworker.Warm() // ready by the time the page is here
	resp, err := c.call(ctx, rawURL, h, nil, r)
	if err != nil {
		return fetched{}, err
	}
	f := fetched{truncated: resp.Truncated}
	if f.url, err = url.Parse(resp.URL); err != nil {
		return fetched{}, err
	}
	ct := resp.ContentType
	if ct == "" {
		ct = http.DetectContentType(resp.Body)
	}
	f.mime, _, _ = mime.ParseMediaType(ct)
	if f.mime == "" {
		f.mime = "application/octet-stream"
	}
	if f.kind = kindOf(f.mime); f.kind == notText {
		return fetched{}, fmt.Errorf("%w: %s is %s", ErrNotPage, resp.URL, f.mime)
	}
	f.text, err = decode(resp.Body, ct)
	return f, err
}

type textKind int

const (
	notText textKind = iota
	plain
	htmlPage
)

func kindOf(m string) textKind {
	switch {
	case m == "text/html", m == "application/xhtml+xml":
		return htmlPage
	case strings.HasPrefix(m, "text/"), m == "application/json", m == "application/xml",
		strings.HasSuffix(m, "+json"), strings.HasSuffix(m, "+xml"):
		return plain
	}
	return notText
}

// decode turns the body into UTF-8 before any library sees it (SPEC 3.7):
// the libraries guess charsets and turn pages such as windows-1256 into
// garbage. The charset comes from the byte-order mark, the Content-Type
// header, then <meta>, as browsers do. Bytes that aren't valid in the
// charset become U+FFFD.
func decode(body []byte, contentType string) ([]byte, error) {
	if len(body) == 0 {
		return body, nil
	}
	r, err := charset.NewReader(bytes.NewReader(body), contentType)
	if err != nil {
		return nil, fmt.Errorf("web: decoding the page: %w", err)
	}
	text, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("web: decoding the page: %w", err)
	}
	return bytes.ToValidUTF8(text, []byte(string(utf8.RuneError))), nil
}

// PrivateName reports whether host, as Host spells it, is a private
// address or a name for this computer, known without a lookup.
func PrivateName(host string) bool {
	if a, err := netip.ParseAddr(host); err == nil {
		return blocked(a) != ""
	}
	return host == "localhost" || strings.HasSuffix(host, ".localhost")
}
