package provider

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"

	"golang.org/x/net/idna"

	"github.com/amir-saatchi/jenab/internal/secret"
)

// Kind is the API a connection speaks (SPEC 3.9).
type Kind string

const (
	KindAnthropic  Kind = "anthropic"
	KindOpenAI     Kind = "openai"
	KindGemini     Kind = "gemini"
	KindCompatible Kind = "openai_compatible" // any base URL: Z.ai, Groq…
	KindOllama     Kind = "ollama"            // Ollama's native API, local or Ollama Cloud
)

// Kinds lists every kind.
var Kinds = []Kind{KindAnthropic, KindOpenAI, KindGemini, KindCompatible, KindOllama}

// DefaultBaseURL is the kind's official base URL, or "" if the user must
// give one.
func DefaultBaseURL(k Kind) string {
	switch k {
	case KindAnthropic:
		return "https://api.anthropic.com/"
	case KindOpenAI:
		return "https://api.openai.com/v1/"
	case KindGemini:
		return "https://generativelanguage.googleapis.com/v1beta/"
	case KindOllama:
		return "http://localhost:11434/"
	}
	return ""
}

// Connection is what a backend is built from.
type Connection struct {
	Name    string // the user's name for it, e.g. "gemini" or "zai"
	Kind    Kind
	BaseURL string       // never empty when a backend gets it
	Key     secret.Value // empty for a provider on this computer
	// Redact removes every known secret from a text (secret.Store.Redact).
	Redact func(string) string
	// HTTP is the client to use; nil means one with the backends' shared
	// transport (sharedTransport).
	// Tests pass a test server's client. Backends send with Guard.HTTP, a
	// copy of it, never with this one.
	HTTP *http.Client
}

// Factory builds a backend for a connection.
type Factory func(Connection) (Provider, error)

// CheckBaseURL accepts an https URL, or http for this machine only, so a
// key never travels in clear text over a network. Its errors show the URL
// without its user, query and fragment, which may hold a key.
func CheckBaseURL(raw string) (*url.URL, error) { return checkBaseURL(raw, nil) }

// checkBaseURL is CheckBaseURL with hide also removing secrets from the
// URL shown in its errors.
func checkBaseURL(raw string, hide func(string) string) (*url.URL, error) {
	show := showURL(raw)
	if hide != nil {
		show = hide(show)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("provider: %w: %q is not a URL", ErrBadBaseURL, show)
	}
	switch {
	case u.Scheme == "https":
	case u.Scheme == "http" && isLoopback(u.Hostname()):
	default:
		return nil, fmt.Errorf("provider: %w: %q must use https (http only for this machine)", ErrBadBaseURL, show)
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("provider: %w: %q must not hold a user, query or fragment", ErrBadBaseURL, show)
	}
	return u, nil
}

// showURL is raw for an error message: without its user, query and
// fragment. It works on text, so a URL that doesn't parse is cut too.
func showURL(raw string) string {
	s, _, _ := strings.Cut(raw, "#")
	s, _, _ = strings.Cut(s, "?")
	scheme, rest, ok := strings.Cut(s, "://")
	if !ok {
		rest = s
	}
	if i := strings.LastIndex(rest, "@"); i >= 0 {
		rest = rest[i+1:]
	}
	if ok {
		return scheme + "://" + rest
	}
	return rest
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// Guard is the HTTP check every backend runs on each request (SPEC 3.8,
// 6.7):
//   - a request goes only to the connection's own scheme, host and port,
//     and so does every redirect of it (checkRedirect);
//   - only allowed headers leave, so the SDKs' OPENAI_* environment
//     variables and anything else never reach another host;
//   - an error answer's body is kept, redacted, for Classify.
type Guard struct {
	Scheme, Host string
	Allow        []string // more allowed header names, lower case (e.g. "x-api-key")
	Redact       func(string) string
	// HTTP is the client every request of the backend is sent with: Do sees
	// only a request's first hop, and this client checks the redirects.
	HTTP *http.Client
}

// NewGuard returns the guard for c's base URL.
func NewGuard(c Connection, allow ...string) (*Guard, error) {
	u, err := CheckBaseURL(c.BaseURL)
	if err != nil {
		return nil, err
	}
	r := c.Redact
	if r == nil {
		r = func(s string) string { return s }
	}
	inner, key := r, c.Key
	r = func(s string) string { return key.Redact(inner(s)) }
	g := &Guard{Scheme: u.Scheme, Host: u.Host, Allow: allow, Redact: r}
	if c.HTTP != nil {
		hc := *c.HTTP // a copy: the caller's client may have other users
		g.HTTP = &hc
	} else {
		g.HTTP = &http.Client{Transport: sharedTransport()}
	}
	theirs := g.HTTP.CheckRedirect
	g.HTTP.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if err := g.checkRedirect(req, via); err != nil {
			return err
		}
		if theirs != nil {
			return theirs(req, via)
		}
		return nil
	}
	return g, nil
}

// headerTimeout is how long a server that took a request may be silent
// before its answer's headers. A model list has no other limit. It is the
// registry's longest wait for a first event, which starts before the
// request is sent, so a slow local model is never cut by this one first.
const headerTimeout = FirstEventOllama

var shared struct {
	mu       sync.Mutex
	from, tr *http.Transport
}

// sharedTransport is http.DefaultTransport with headerTimeout: one copy for
// all backends, so they use connections again. A default that isn't an
// *http.Transport, such as a wrapper, is used as it is.
func sharedTransport() http.RoundTripper {
	d, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return http.DefaultTransport
	}
	shared.mu.Lock()
	defer shared.mu.Unlock()
	if shared.from != d {
		tr := d.Clone()
		tr.ResponseHeaderTimeout = headerTimeout
		shared.from, shared.tr = d, tr
	}
	return shared.tr
}

// maxRedirects is how many redirects one request follows, as many as
// fetch_page does.
const maxRedirects = 10

// redirectError is a redirect that was not followed. Its text is for the
// user, and holds no key and no more of an address than its scheme, host
// and port.
type redirectError string

func (e redirectError) Error() string { return string(e) }

// checkRedirect lets a redirect go on only to the connection's own scheme,
// host and port, as the same request (SPEC 3.8). net/http sends the key's
// header and, on 307 and 308, the chat again to wherever it leads.
func (g *Guard) checkRedirect(req *http.Request, via []*http.Request) error {
	from, to := g.addr(g.base()), g.addr(req.URL)
	switch {
	case !g.own(req.URL):
		// The target may be a captive portal or worse, so the text doesn't
		// suggest it as the new base URL.
		return redirectError(from + " redirects to " + to + ", so the request was not sent on. This can also be a login page of your network. Connect again with another base URL only if the provider itself says that it has moved")
	case req.URL.User != nil:
		return redirectError(from + " redirects to " + to + " with a user name in the address, so the request was not sent on")
	case req.Method != via[0].Method: // 301, 302 and 303 make a POST a GET
		return redirectError(from + " redirects to " + to + " in a way that drops the request's content, so it was not sent on. The base URL may be wrong")
	case len(via) > maxRedirects:
		return redirectError(fmt.Sprintf("%s redirects to %s more than %d times in a row", from, to, maxRedirects))
	}
	g.dropHeaders(req.Header) // net/http adds a Referer
	return nil
}

func (g *Guard) base() *url.URL { return &url.URL{Scheme: g.Scheme, Host: g.Host} }

// own reports whether u has the connection's scheme, host and port. The
// case of A to Z and a written-out default port make no difference. Any
// other spelling, such as a dot at the end of the name, counts as another
// host.
func (g *Guard) own(u *url.URL) bool {
	base := g.base()
	return u.Scheme == base.Scheme && lowerASCII(u.Hostname()) == lowerASCII(base.Hostname()) && portOf(u) == portOf(base)
}

// lowerASCII leaves other letters alone: strings.EqualFold takes ſ for s
// and the Kelvin sign for k.
func lowerASCII(s string) string {
	return strings.Map(func(r rune) rune {
		if 'A' <= r && r <= 'Z' {
			r += 'a' - 'A'
		}
		return r
	}, s)
}

func portOf(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	return map[string]string{"http": "80", "https": "443"}[u.Scheme]
}

// The most of an address's scheme and host that addr shows, so that a text
// with two of them stays below the 300 characters a turn shows.
const (
	maxScheme = 10
	maxHost   = 45
)

// addr is u's scheme, host and port for a text the user reads. A server
// may have chosen them, so secrets are redacted, only visible ASCII is
// kept (punycode, else %XX), and a long host is cut at its start: its end
// says whose it is.
func (g *Guard) addr(u *url.URL) string {
	host, ascii := g.Redact(u.Host), true
	for i := range len(host) {
		ascii = ascii && host[i] < 0x80
	}
	// Punycode takes long for a very long name, which is cut anyway.
	if !ascii && host == u.Host && len(host) < 1000 {
		if name, err := idna.Lookup.ToASCII(u.Hostname()); err == nil {
			host = g.Redact(strings.Replace(host, u.Hostname(), name, 1))
		}
	}
	var b strings.Builder
	for i := range len(host) {
		if c := host[i]; c > ' ' && c <= '~' {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	host = b.String()
	if len(host) > maxHost {
		host = "..." + host[len(host)-maxHost+3:]
	}
	scheme := u.Scheme
	if len(scheme) > maxScheme {
		scheme = scheme[:maxScheme-3] + "..."
	}
	return scheme + "://" + host
}

// baseHeaders are the headers any backend may send.
var baseHeaders = []string{"authorization", "content-type", "accept", "user-agent", "content-length", "idempotency-key", "accept-encoding"}

func (g *Guard) allowed(name string) bool {
	name = strings.ToLower(name)
	for _, a := range baseHeaders {
		if name == a {
			return true
		}
	}
	for _, a := range g.Allow {
		if name == a {
			return true
		}
	}
	return strings.HasPrefix(name, "x-stainless-") // the SDKs' own client info
}

func (g *Guard) dropHeaders(h http.Header) {
	for k := range h {
		if !g.allowed(k) {
			h.Del(k)
		}
	}
}

// Do checks req, sends it with next and keeps an error body. next sends
// with g.HTTP, which checks the redirects.
func (g *Guard) Do(req *http.Request, next func(*http.Request) (*http.Response, error)) (*http.Response, error) {
	if !g.own(req.URL) {
		return nil, fmt.Errorf("provider: refused a request to %s://%s; this connection talks only to %s://%s", req.URL.Scheme, req.URL.Host, g.Scheme, g.Host)
	}
	if req.URL.User != nil {
		return nil, fmt.Errorf("provider: refused a URL with a user")
	}
	g.dropHeaders(req.Header)
	resp, err := next(req)
	if err != nil {
		return resp, err
	}
	if c := captureOf(req.Context()); c != nil {
		c.mu.Lock()
		c.Status = resp.StatusCode
		c.Header = http.Header{}
		for _, k := range []string{"retry-after", "retry-after-ms"} {
			if v := resp.Header.Get(k); v != "" {
				c.Header.Set(k, v)
			}
		}
		if resp.StatusCode >= 400 {
			b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
			resp.Body.Close()
			resp.Body = io.NopCloser(bytes.NewReader(b))
			c.Body = g.Redact(string(b))
		}
		c.mu.Unlock()
	}
	return resp, nil
}

// Fail turns a failed request into an *Error: an error answer the Guard
// saw is classified by its status and body; a redirect that was not
// followed is a request error, since the next try would meet it again;
// anything else is a transport error. The SDK's error is dropped for error
// answers, since it holds the request and its headers.
func (g *Guard) Fail(provider string, c *Capture, err error) *Error {
	if status, h, body := c.Snapshot(); status >= 400 {
		return Classify(provider, status, h, body)
	}
	// Only the redirectError is kept: net/http's error around it holds the
	// whole Location.
	var re redirectError
	var ue *url.Error
	if !errors.As(err, &re) && errors.As(err, &ue) && strings.HasPrefix(ue.Err.Error(), "failed to parse Location header") {
		// net/http has no error value for this one, and followed nothing.
		re = redirectError(g.addr(g.base()) + " redirects to an address that can't be read")
	}
	if re != "" {
		return &Error{Kind: BadRequest, Provider: provider, Message: re.Error(), Err: re}
	}
	text := err.Error()
	if ue != nil || errors.As(err, &ue) {
		// The address may come from a redirect, and holds a path and a
		// query: only its start is kept, the cause as it is.
		cut := *ue
		if u, perr := url.Parse(ue.URL); perr == nil && u.Host != "" {
			cut.URL = g.addr(u)
		} else {
			cut.URL = g.addr(g.base())
		}
		text = strings.Replace(text, ue.Error(), cut.Error(), 1)
		if err == error(ue) {
			err = &cut
		}
	}
	return TransportError(provider, shorten(g.Redact(text), 600), err)
}

// Capture holds what Guard saw of one request's answer.
type Capture struct {
	mu     sync.Mutex
	Status int
	Header http.Header // retry-after headers only
	Body   string      // an error answer's body, redacted
}

type captureKey struct{}

// WithCapture returns a context whose requests record their answer in c.
func WithCapture(ctx context.Context) (context.Context, *Capture) {
	c := &Capture{}
	return context.WithValue(ctx, captureKey{}, c), c
}

func captureOf(ctx context.Context) *Capture {
	c, _ := ctx.Value(captureKey{}).(*Capture)
	return c
}

// Snapshot returns the status, headers and body seen.
func (c *Capture) Snapshot() (int, http.Header, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.Status, c.Header, c.Body
}

// FieldName is the keychain name of the value for a base URL placeholder,
// e.g. "provider:cloudflare:account_id".
func FieldName(provider, field string) string { return "provider:" + provider + ":" + field }

var (
	rePlaceholder = regexp.MustCompile(`\{([a-z_]+)\}`)
	reFieldValue  = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
)

// Placeholders lists the {name} placeholders in a base URL, such as
// Cloudflare's {account_id}. Their values are kept in the keychain, so the
// settings file holds none of them and errors redact them like keys.
func Placeholders(baseURL string) []string {
	var out []string
	for _, m := range rePlaceholder.FindAllStringSubmatch(baseURL, -1) {
		out = append(out, m[1])
	}
	return out
}

// fill replaces each placeholder with its value from get. A value must be
// one plain path segment, so it can't change the host or the path.
func fill(baseURL string, get func(field string) (string, error)) (string, error) {
	var err error
	out := rePlaceholder.ReplaceAllStringFunc(baseURL, func(m string) string {
		field := m[1 : len(m)-1]
		v, e := get(field)
		switch {
		case e != nil:
			err = fmt.Errorf("no %s is stored for this provider: %w", field, e)
		case !reFieldValue.MatchString(v):
			err = fmt.Errorf("the %s must be letters, digits, - or _", field)
		}
		return v
	})
	if err != nil {
		return "", err
	}
	return out, nil
}
