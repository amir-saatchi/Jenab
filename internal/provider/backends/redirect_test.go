package backends

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/config"
	"github.com/amir-saatchi/jenab/internal/limit"
	"github.com/amir-saatchi/jenab/internal/provider"
	"github.com/amir-saatchi/jenab/internal/secret"
)

// What must never reach another host, nor an error's text.
const (
	redirectKey    = "test-key-0123456789"
	redirectChat   = "words-of-the-chat"
	redirectSecret = "query-of-the-location" // in the query of every Location
)

// modelList is a model list every kind can read.
const modelList = `{"data":[{"id":"m1","type":"model"}],"models":[{"name":"m1","supportedGenerationMethods":["generateContent"]}]}`

// redirectRequest is one request a backend sends.
type redirectRequest struct {
	sk     schemaKind
	name   string
	path   string // the path it goes to
	post   bool
	run    func(b provider.Provider) error
	silent bool // the backend goes on without its answer
}

func runChat(b provider.Provider) error {
	req := provider.Request{Model: "m1", MaxTokens: 100, Messages: []chat.Message{{Role: chat.RoleUser,
		Parts: []chat.Part{{Kind: chat.PartText, Text: &chat.Text{Text: redirectChat}}}}}}
	for _, err := range b.Stream(context.Background(), req) {
		if err != nil {
			return err
		}
	}
	return nil
}

func runModels(b provider.Provider) error {
	_, err := b.Models(context.Background())
	return err
}

// redirectRequests are all the requests of every backend.
func redirectRequests(t *testing.T) []redirectRequest {
	paths := map[provider.Kind][2]string{ // chat, model list
		provider.KindAnthropic:  {"/v1/messages", "/v1/models"},
		provider.KindOpenAI:     {"/v1/responses", "/v1/models"},
		provider.KindCompatible: {"/v1/chat/completions", "/v1/models"},
		provider.KindGemini:     {"/v1beta/interactions", "/v1beta/models"},
		provider.KindOllama:     {"/api/chat", "/api/tags"},
	}
	var out []redirectRequest
	for _, sk := range schemaKinds {
		p, ok := paths[sk.kind]
		if !ok {
			t.Fatalf("no paths for %s", sk.kind)
		}
		out = append(out,
			redirectRequest{sk: sk, name: string(sk.kind) + " chat", path: p[0], post: true, run: runChat},
			redirectRequest{sk: sk, name: string(sk.kind) + " models", path: p[1], run: runModels})
		if sk.kind == provider.KindOllama {
			out = append(out, redirectRequest{sk: sk, name: "ollama show", path: "/api/show", post: true, run: runModels, silent: true})
		}
	}
	if len(schemaKinds) != len(provider.Kinds) {
		t.Fatalf("%d kinds tested of %d", len(schemaKinds), len(provider.Kinds))
	}
	return out
}

// seen is a request a test server got.
type seen struct {
	method, path, body string
	header             http.Header
}

func (s seen) hasKey() bool {
	for _, vs := range s.header {
		if strings.Contains(strings.Join(vs, " "), redirectKey) {
			return true
		}
	}
	return false
}

// site keeps the requests its handler got.
type site struct {
	mu   sync.Mutex
	reqs []seen
}

func (s *site) add(r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reqs = append(s.reqs, seen{method: r.Method, path: r.URL.Path, body: string(b), header: r.Header.Clone()})
}

func (s *site) at(paths ...string) []seen {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []seen
	for _, r := range s.reqs {
		if len(paths) == 0 || slices.Contains(paths, r.path) {
			out = append(out, r)
		}
	}
	return out
}

// provides answers rr's backend like the real API, but redirects rr's own
// request to loc with status. /moved answers as rr's path would.
func (s *site) provides(rr redirectRequest, status int, loc func() string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.add(r)
		p := r.URL.Path
		if p == rr.path {
			w.Header().Set("Location", loc())
			w.WriteHeader(status)
			return
		}
		if p == "/moved" {
			p = rr.path
		}
		switch {
		case p == "/api/show":
			io.WriteString(w, `{"capabilities":["completion"]}`)
		case strings.HasSuffix(p, "/models"), p == "/api/tags":
			w.Header().Set("content-type", "application/json")
			io.WriteString(w, modelList)
		default:
			w.Header().Set("content-type", "text/event-stream")
			io.WriteString(w, rr.sk.answer)
		}
	}
}

func redirectBackend(t *testing.T, rr redirectRequest, origin string, hc *http.Client) provider.Provider {
	t.Helper()
	b, err := All()[rr.sk.kind](provider.Connection{Name: "p", Kind: rr.sk.kind, BaseURL: origin + rr.sk.path,
		Key: secret.NewValue("provider:p", redirectKey), HTTP: hc})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// checkRefused checks the error of a refused redirect: not tried again,
// with the wanted texts, and with nothing secret in it.
func checkRefused(t *testing.T, err error, texts ...string) {
	t.Helper()
	var pe *provider.Error
	if !errors.As(err, &pe) {
		t.Errorf("error %v, want a *provider.Error", err)
		return
	}
	if pe.Retryable() || pe.Kind != provider.BadRequest {
		t.Errorf("kind %s, retryable %v; want %s, not retried", pe.Kind, pe.Retryable(), provider.BadRequest)
	}
	for _, s := range texts {
		if !strings.Contains(pe.Message, s) {
			t.Errorf("the error doesn't name %q: %s", s, pe.Message)
		}
	}
	// A turn shows 300 characters of it, so all of our words must fit.
	if n := len(pe.Message); n > 300 || strings.ContainsFunc(pe.Message, func(r rune) bool { return r < ' ' || r > '~' }) {
		t.Errorf("%d bytes, want at most 300 in plain ASCII: %q", n, pe.Message)
	}
	for _, e := range []error{pe, pe.Err} { // the cause is logged by some callers
		if e == nil {
			continue
		}
		for _, s := range []string{redirectKey, redirectChat, redirectSecret, "pa55word"} {
			if strings.Contains(e.Error(), s) {
				t.Errorf("the error holds %q: %v", s, e)
			}
		}
	}
}

// TestRedirectToAnotherHost: a redirect to another host is refused for
// every request of every backend, and that host gets nothing (TASK-097).
// The other host sends the request back, so one that leaves and returns
// is no way out either.
func TestRedirectToAnotherHost(t *testing.T) {
	for _, rr := range redirectRequests(t) {
		for _, status := range []int{301, 302, 303, 307, 308} {
			t.Run(rr.name+" "+http.StatusText(status), func(t *testing.T) {
				var near, far site
				var back string
				other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					far.add(r)
					http.Redirect(w, r, back+"/moved", http.StatusTemporaryRedirect)
				}))
				defer other.Close()
				srv := httptest.NewServer(near.provides(rr, status, func() string { return other.URL + "/x?s=" + redirectSecret }))
				defer srv.Close()
				back = srv.URL

				err := rr.run(redirectBackend(t, rr, srv.URL, nil))
				for _, r := range far.at() {
					t.Errorf("the other host got %s %s: key %v, chat %v", r.method, r.path, r.hasKey(), strings.Contains(r.body, redirectChat))
				}
				if n := len(near.at(rr.path, "/moved")); n != 1 {
					t.Errorf("%d requests, want 1", n)
				}
				if !rr.silent {
					checkRefused(t, err, srv.URL, other.URL, "only if the provider itself says that it has moved")
				}
			})
		}
	}
}

// exampleClient is a client for https://example.com, the name in
// httptest's certificate. Every connection goes to srv, or to plain on
// port 80; one to another name fails and is counted in stray.
func exampleClient(srv, plain *httptest.Server, stray *[]string) *http.Client {
	tr := srv.Client().Transport.(*http.Transport).Clone()
	tr.Proxy = nil
	var mu sync.Mutex
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, _ := net.SplitHostPort(addr)
		if !strings.EqualFold(strings.TrimSuffix(host, "."), "example.com") {
			mu.Lock()
			*stray = append(*stray, addr)
			mu.Unlock()
			return nil, errors.New("no network in this test")
		}
		to := srv
		if port == "80" {
			to = plain
		}
		return (&net.Dialer{}).DialContext(ctx, network, to.Listener.Addr().String())
	}
	return &http.Client{Transport: tr}
}

// TestRedirectRule: a redirect is followed only on the connection's own
// scheme, host and port, however they are spelled. The client is one that
// is passed in.
func TestRedirectRule(t *testing.T) {
	for _, c := range []struct {
		name, loc string
		follow    bool
		text      string // in the error
	}{
		{"path", "/moved?s=" + redirectSecret, true, ""},
		{"same URL", "https://example.com/moved", true, ""},
		{"no scheme", "//example.com/moved", true, ""},
		{"upper case", "HTTPS://EXAMPLE.COM/moved", true, ""},
		{"default port", "https://example.com:443/moved", true, ""},
		{"https to http", "http://example.com/moved?s=" + redirectSecret, false, "http://example.com"},
		{"https to http, same port", "http://example.com:443/moved", false, "http://example.com:443"},
		{"another port", "https://example.com:8443/moved", false, "https://example.com:8443"},
		{"trailing dot", "https://example.com./moved", false, "https://example.com."},
		{"subdomain", "https://a.example.com/moved?s=" + redirectSecret, false, "https://a.example.com"},
		{"user", "https://bob:pa55word@example.com/moved", false, "https://example.com"},
		{"key in the host", "https://" + redirectKey + ".test/moved", false, ".test"},
		{"hidden character", "https://evil%E2%80%AE.test/moved", false, "https://evil%E2%80%AE.test"},
		{"international name", "https://b%C3%BCcher.test/moved", false, "https://xn--bcher-kva.test"},
		{"long host", "https://" + strings.Repeat("example.com.", 400) + "evil.test/moved", false, "evil.test"},
		{"long scheme", strings.Repeat("x", 4000) + "://evil.test/moved", false, "evil.test"},
		{"another scheme", "file:///moved", false, "file://"},
		{"broken", "https://exa mple.com/moved?s=" + redirectSecret, false, "https://example.com"},
	} {
		for _, rr := range redirectRequests(t) {
			t.Run(c.name+" "+rr.name, func(t *testing.T) {
				var near, clear site
				srv := httptest.NewTLSServer(near.provides(rr, http.StatusTemporaryRedirect, func() string { return c.loc }))
				defer srv.Close()
				plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { clear.add(r) }))
				defer plain.Close()
				var stray []string

				err := rr.run(redirectBackend(t, rr, "https://example.com", exampleClient(srv, plain, &stray)))
				for _, r := range clear.at() {
					t.Errorf("sent in clear text: %s %s, key %v, chat %v", r.method, r.path, r.hasKey(), strings.Contains(r.body, redirectChat))
				}
				if len(stray) > 0 {
					t.Errorf("connected to %v", stray)
				}
				first, moved := near.at(rr.path), near.at("/moved")
				if !c.follow {
					if len(first) != 1 || len(moved) != 0 {
						t.Errorf("%d requests, %d redirected; want 1 and 0", len(first), len(moved))
					}
					if !rr.silent {
						checkRefused(t, err, "https://example.com", c.text)
					}
					return
				}
				if err != nil {
					t.Error(err)
				}
				if len(first) != 1 || len(moved) != 1 {
					t.Fatalf("%d requests, %d redirected; want 1 and 1", len(first), len(moved))
				}
				if m := moved[0]; m.method != first[0].method || m.body != first[0].body || !m.hasKey() || m.header.Get("Referer") != "" {
					t.Errorf("redirected as %s, key %v, Referer %q, body %q; want it as it was sent first", m.method, m.hasKey(), m.header.Get("Referer"), m.body)
				}
			})
		}
	}
}

// TestRedirectDropsBody: 301, 302 and 303 turn a POST into a GET with no
// body, which can't be the request that was meant, so it isn't sent. A
// GET goes on.
func TestRedirectDropsBody(t *testing.T) {
	for _, rr := range redirectRequests(t) {
		for _, status := range []int{301, 302, 303} {
			t.Run(rr.name+" "+http.StatusText(status), func(t *testing.T) {
				var near site
				srv := httptest.NewServer(near.provides(rr, status, func() string { return "/moved?s=" + redirectSecret }))
				defer srv.Close()
				err := rr.run(redirectBackend(t, rr, srv.URL, nil))
				moved := len(near.at("/moved"))
				if !rr.post {
					if err != nil || moved != 1 {
						t.Errorf("err %v, %d redirected; want the GET to go on", err, moved)
					}
					return
				}
				if moved != 0 {
					t.Errorf("sent on without its body")
				}
				if !rr.silent {
					checkRefused(t, err, srv.URL)
				}
			})
		}
	}
}

// TestRedirectLoop: a host that redirects to itself for ever gets a few
// requests, and the call isn't tried again.
func TestRedirectLoop(t *testing.T) {
	for _, rr := range redirectRequests(t) {
		t.Run(rr.name, func(t *testing.T) {
			var near site
			srv := httptest.NewServer(near.provides(rr, http.StatusTemporaryRedirect, func() string { return rr.path + "?s=" + redirectSecret }))
			defer srv.Close()
			err := rr.run(redirectBackend(t, rr, srv.URL, nil))
			if n := len(near.at(rr.path)); n != 11 {
				t.Errorf("%d requests, want the first and 10 redirects", n)
			}
			if !rr.silent {
				checkRefused(t, err, srv.URL)
			}
		})
	}
}

// TestRedirectOnConnect: the check on Connect and the registry's model
// list and chat keep to the rule. Connect stores no key, and the provider
// is not paused. Ollama's /api/show is part of the model list, which goes
// on without its answer.
func TestRedirectOnConnect(t *testing.T) {
	for _, rr := range redirectRequests(t) {
		t.Run(rr.name, func(t *testing.T) {
			var near, far site
			other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { far.add(r) }))
			defer other.Close()
			srv := httptest.NewServer(near.provides(rr, http.StatusPermanentRedirect, func() string { return other.URL + "/?s=" + redirectSecret }))
			defer srv.Close()
			reg := schemaRegistry(rr.sk, &schemaServer{Server: srv})
			check := func(err error) {
				t.Helper()
				if !rr.silent {
					checkRefused(t, err, srv.URL, other.URL)
				} else if err != nil {
					t.Error(err)
				}
			}
			if rr.post && !rr.silent {
				err := errors.New("no event")
				for _, err = range reg.Stream(context.Background(), limit.Interactive, provider.Request{Model: "p/m1", MaxTokens: 100}) {
				}
				check(err)
			} else {
				_, err := reg.Models(context.Background(), "p")
				check(err)
				keys := keyring{}
				reg := provider.NewRegistry(provider.Deps{Secrets: secret.New(keys), Backends: All()})
				_, err = reg.Connect(context.Background(), "new", rr.sk.kind, srv.URL+rr.sk.path, redirectKey, nil)
				check(err)
				if (len(keys) > 0) != rr.silent {
					t.Errorf("%d keys stored", len(keys))
				}
			}
			if len(near.at(rr.path)) == 0 {
				t.Error("the request was not sent")
			}
			if n := len(far.at()); n != 0 {
				t.Errorf("the other host got %d requests", n)
			}
			for _, s := range reg.Status() {
				if s.PausedFor > 0 {
					t.Errorf("paused for %s", s.PausedFor)
				}
			}
		})
	}
}

// TestRedirectLeavesClientAlone: a client that is passed in is copied, so
// its other users keep its redirects, and its own check still counts.
func TestRedirectLeavesClientAlone(t *testing.T) {
	for _, rr := range redirectRequests(t) {
		t.Run(rr.name, func(t *testing.T) {
			var near site
			srv := httptest.NewServer(near.provides(rr, http.StatusTemporaryRedirect, func() string { return "/moved" }))
			defer srv.Close()
			hc := &http.Client{}
			if err := rr.run(redirectBackend(t, rr, srv.URL, hc)); err != nil {
				t.Error(err)
			}
			if hc.CheckRedirect != nil || hc.Transport != nil {
				t.Error("the client was changed")
			}
			asked := 0
			hc.CheckRedirect = func(*http.Request, []*http.Request) error { asked++; return errors.New("none here") }
			err := rr.run(redirectBackend(t, rr, srv.URL, hc))
			if (err == nil) != rr.silent || asked != 1 || len(near.at("/moved")) != 1 {
				t.Errorf("err %v, the client's own check asked %d times, %d redirected", err, asked, len(near.at("/moved")))
			}
		})
	}
	if http.DefaultClient.CheckRedirect != nil {
		t.Error("http.DefaultClient was changed")
	}
}

// TestTransportErrorText: a request that can't connect, at once or after a
// redirect on its own host, gives an error that keeps the cause but no
// more of the address than scheme, host and port.
func TestTransportErrorText(t *testing.T) {
	refused := errors.New("connection refused in this test")
	for _, rr := range redirectRequests(t) {
		if rr.silent {
			continue
		}
		for _, dials := range []int{0, 1} { // how many connections work
			t.Run(fmt.Sprint(rr.name, " ", dials), func(t *testing.T) {
				var near site
				srv := httptest.NewTLSServer(near.provides(rr, http.StatusTemporaryRedirect, func() string { return "/moved?s=" + redirectSecret }))
				defer srv.Close()
				hc := exampleClient(srv, srv, new([]string))
				tr := hc.Transport.(*http.Transport)
				tr.DisableKeepAlives = true
				dial := tr.DialContext
				left := dials
				if rr.sk.kind == provider.KindOllama && rr.post {
					left++ // for /api/show
				}
				tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
					if left--; left < 0 {
						return nil, refused
					}
					return dial(ctx, network, addr)
				}
				err := rr.run(redirectBackend(t, rr, "https://example.com", hc))
				if n := len(near.at(rr.path)); n != dials {
					t.Fatalf("%d requests arrived, want %d", n, dials)
				}
				var pe *provider.Error
				var ue *url.Error
				if !errors.As(err, &pe) || !pe.Retryable() || !errors.Is(err, refused) || !errors.As(err, &ue) {
					t.Fatalf("error %v, want a transport error with its cause", err)
				}
				for _, s := range []string{pe.Message, pe.Err.Error()} {
					if !strings.Contains(s, `"https://example.com"`) || !strings.Contains(s, refused.Error()) || strings.Contains(s, redirectSecret) {
						t.Errorf("text %q", s)
					}
				}
			})
		}
	}
}

// silentServer makes every connection of the default transport go to a
// server that reads requests and never answers them, except for Ollama's
// /api/show, which takes a second.
func silentServer(t *testing.T) {
	was := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = was })
	http.DefaultTransport = &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
		c, srv := net.Pipe()
		go func() {
			defer srv.Close()
			br := bufio.NewReader(srv)
			for {
				r, err := http.ReadRequest(br)
				if err != nil {
					return
				}
				io.Copy(io.Discard, r.Body)
				if r.URL.Path == "/api/show" {
					time.Sleep(time.Second)
					io.WriteString(srv, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\n{}")
				}
			}
		}()
		return c, nil
	}}
}

// TestSilentServer: a server that takes the model list's request and never
// answers doesn't hold Connect for ever, whatever the backend. The time is
// the test's own (synctest).
func TestSilentServer(t *testing.T) {
	for _, sk := range schemaKinds {
		t.Run(string(sk.kind), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				silentServer(t)
				b := redirectBackend(t, redirectRequest{sk: sk}, "http://127.0.0.1:9", nil)
				ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
				defer cancel()
				begin := time.Now()
				_, err := b.Models(ctx)
				var pe *provider.Error
				if d := time.Since(begin); d != 10*time.Minute || !errors.As(err, &pe) || !pe.Retryable() {
					t.Errorf("after %s: %v; want a transport error after 10 minutes", d, err)
				}
			})
		})
	}
}

// TestSlowLocalModel: the client's limit doesn't cut a slow local model
// before the registry's own first-event limit does.
func TestSlowLocalModel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		silentServer(t)
		reg := provider.NewRegistry(provider.Deps{Backends: All(), Settings: config.LLMSettings{MaxParallelCalls: 1,
			Providers: map[string]config.ProviderSettings{"p": {Kind: string(provider.KindOllama), BaseURL: "http://127.0.0.1:9/"}}}})
		begin := time.Now()
		var err error
		for _, err = range reg.Stream(context.Background(), limit.Interactive, provider.Request{Model: "p/m1", MaxTokens: 100}) {
		}
		if d := time.Since(begin); d != provider.FirstEventOllama || err == nil || !strings.Contains(err.Error(), "stalled") {
			t.Errorf("after %s: %v; want the registry's stall error after %s", d, err, provider.FirstEventOllama)
		}
	})
}
