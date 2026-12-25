package scenario

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"errors"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/amir-saatchi/jenab/internal/app"
	"github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/config"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/pipeline"
	"github.com/amir-saatchi/jenab/internal/pipeline/llmstep"
	"github.com/amir-saatchi/jenab/internal/pipeline/netstep"
	"github.com/amir-saatchi/jenab/internal/provider"
	"github.com/amir-saatchi/jenab/internal/store"
	"github.com/amir-saatchi/jenab/internal/view"
	"github.com/amir-saatchi/jenab/internal/web"
)

// Pipeline runs in a scenario (P4-09): dry_run, run_pipeline and
// run_status are the real tools on the app's runner and steps. Only the
// network is not real: every name resolves to an address no host has, and
// a server in this process answers there, from the set's fetch_page rules.
// So a page a chat read is what a pipeline's step gets, and a run never
// reaches the internet. LLM steps ask the model under test.

// newRuns makes the run's pipeline runner, on the run's projects. ended is
// told of each run a chat started that ended.
func (r *run) newRuns(ctx context.Context, models *provider.Registry, set config.Settings, ended func(id.Project, id.Run)) (*pipeline.Runner, error) {
	cat := view.BuiltinSteps()
	if err := pipeline.RegisterDataSteps(cat, pipeline.DataSteps{}); err != nil {
		return nil, err
	}
	if err := llmstep.Register(cat, models); err != nil {
		return nil, err
	}
	r.site = newSite(r.answerWeb)
	err := netstep.Register(cat, netstep.Deps{Web: r.site.client(r.now), Allows: set.Downloads.Allows,
		Search: app.SearchFor(func() config.Settings { return set }, nil)})
	if err != nil {
		return nil, err
	}
	return pipeline.New(pipeline.Deps{Context: ctx, Projects: r.pm, Steps: cat, MaxParallel: set.Scheduler.MaxParallelRuns,
		Clock: dayClock{r.now}, Log: r.opt.Log, Ended: ended}), nil
}

// timing is the app scheduler's answer to when a pipeline runs next, on the
// set's day and in the computer's zone, as in the app. The scheduler isn't
// started: a scenario has no scheduled runs.
func (r *run) timing() func(id.Project, store.Config) pipeline.Timing {
	return pipeline.NewScheduler(pipeline.SchedulerDeps{Clock: dayClock{r.now}, Log: r.opt.Log}).Timing
}

// dayClock is the set's day at the real time of day: a pipeline's today()
// is the day block 1 names.
type dayClock struct{ now func() time.Time }

func (c dayClock) Now() time.Time { return c.now() }
func (c dayClock) AfterFunc(d time.Duration, f func()) pipeline.Stopper {
	return time.AfterFunc(d, f)
}

// answerWeb is what a pipeline's request for url gets, after the delay a
// call would have: the first matching fetch_page rule's text, and 404
// without one or for an error rule. It is no call of the chat, so it isn't
// recorded for After.
func (r *run) answerWeb(ctx context.Context, url string) (body string, ok bool) {
	var args bytes.Buffer
	e := json.NewEncoder(&args)
	e.SetEscapeHTML(false) // the rules read & as a model writes it
	if e.Encode(map[string]string{"url": url}) != nil {
		return "", false
	}
	r.fakeMu.Lock()
	rule := r.sc.rule("fetch_page", strings.TrimSpace(args.String()), r.fakeCalls)
	r.fakeMu.Unlock()
	if rule == nil {
		return "", false
	}
	if err := r.sleep(ctx, r.sc.delay(r.sc.set.tool("fetch_page"), rule)); err != nil || rule.Error {
		return "", false
	}
	return strings.TrimSpace(rule.Result), true
}

// waitsForRun reports whether the chat under test still has a finish
// notice to come. A chat whose last turn failed gets it only after a
// *Retry*, which the runner never does, and a stopped one after the next
// message, so there it waits for the runs alone.
func (r *run) waitsForRun(ctx context.Context) (bool, error) {
	p, err := r.pm.Open(ctx, r.pid)
	if err != nil {
		return false, err
	}
	defer p.Release()
	tasks, err := p.Chats.ChatTasks(ctx, r.cid)
	if err != nil || len(tasks) == 0 {
		return false, err
	}
	if len(r.runs.Active()) > 0 {
		return true, nil
	}
	if stopped, err := p.Chats.Stopped(ctx, r.cid); err != nil || stopped {
		return false, err
	}
	ms, _, err := p.Chats.Messages(ctx, r.cid, 1, 0)
	if err != nil || len(ms) == 0 {
		return false, err
	}
	return !slices.ContainsFunc(ms[len(ms)-1].Parts, func(p chat.Part) bool {
		return p.Notice != nil && p.Notice.Kind == chat.NoticeTurnFailed
	}), nil
}

// site is the web of a scenario's pipelines: an HTTP server on
// connections in memory, so it opens no port.
type site struct {
	plain, secure *memListener
	srv           *http.Server
}

// siteAddr is where every name leads: a public address by the app's rules
// that no host on the internet has (RFC 5737).
var siteAddr = netip.MustParseAddr("203.0.113.10")

func newSite(answer func(ctx context.Context, url string) (string, bool)) *site {
	s := &site{plain: newMemListener(), secure: newMemListener()}
	s.srv = &http.Server{ErrorLog: log.New(io.Discard, "", 0), Handler: http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		scheme := "http://"
		if q.TLS != nil {
			scheme = "https://"
		}
		body, ok := answer(q.Context(), scheme+q.Host+q.URL.RequestURI())
		if !ok {
			http.NotFound(w, q)
			return
		}
		w.Header().Set("Content-Type", mimeOf(body))
		_, _ = io.WriteString(w, body)
	})}
	go func() { _ = s.srv.Serve(s.plain) }()
	go func() { _ = s.srv.Serve(tls.NewListener(s.secure, &tls.Config{GetCertificate: siteCert})) }()
	return s
}

func (s *site) close() {
	_ = s.srv.Close()
	_, _ = s.plain.Close(), s.secure.Close() // Serve may not have begun
}

// client is the app's web client with s for the internet.
func (s *site) client(now func() time.Time) *web.Client {
	return web.NewClient(web.Options{Resolver: s, RootCAs: siteRoots(), Now: now, Dial: func(ctx context.Context, _, addr string) (net.Conn, error) {
		if _, port, _ := net.SplitHostPort(addr); port == "80" {
			return s.plain.dial(ctx)
		}
		return s.secure.dial(ctx)
	}})
}

func (s *site) LookupNetIP(context.Context, string, string) ([]netip.Addr, error) {
	return []netip.Addr{siteAddr}, nil
}

// mimeOf is the type a site would send body with.
func mimeOf(body string) string {
	switch {
	case json.Valid([]byte(body)):
		return "application/json"
	case strings.HasPrefix(body, "<?xml"), strings.HasPrefix(body, "<rss"), strings.HasPrefix(body, "<feed"):
		return "application/xml; charset=utf-8"
	case strings.HasPrefix(body, "<"):
		return "text/html; charset=utf-8"
	}
	return "text/plain; charset=utf-8"
}

// memListener accepts the server ends of connections in memory.
type memListener struct {
	conns chan net.Conn
	done  chan struct{}
	once  sync.Once
}

func newMemListener() *memListener {
	return &memListener{conns: make(chan net.Conn), done: make(chan struct{})}
}

func (l *memListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *memListener) Close() error {
	l.once.Do(func() { close(l.done) })
	return nil
}

func (l *memListener) Addr() net.Addr { return &net.TCPAddr{IP: siteAddr.AsSlice()} }

func (l *memListener) dial(ctx context.Context) (net.Conn, error) {
	client, server := net.Pipe()
	select {
	case l.conns <- server:
		return client, nil
	case <-l.done:
		return nil, net.ErrClosed
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// siteCA signs the certificates of the hosts of every site. It is made
// once in a process and only a site's client trusts it.
var siteCA = sync.OnceValues(func() (*tls.Certificate, error) { return newCert("Scenario CA", nil) })

func siteRoots() *x509.CertPool {
	pool := x509.NewCertPool()
	if ca, err := siteCA(); err == nil {
		pool.AddCert(ca.Leaf)
	}
	return pool
}

func siteCert(h *tls.ClientHelloInfo) (*tls.Certificate, error) {
	if h.ServerName == "" {
		return nil, errors.New("scenario: a request to an address, not a name")
	}
	ca, err := siteCA()
	if err != nil {
		return nil, err
	}
	return newCert(h.ServerName, ca)
}

// newCert is a certificate for a host, signed by ca, or with ca nil an
// authority's own.
func newCert(name string, ca *tls.Certificate) (*tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
	if err != nil {
		return nil, err
	}
	now := time.Now()
	c := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: name}, NotBefore: now.Add(-24 * time.Hour), NotAfter: now.Add(30 * 24 * time.Hour)}
	parent, signer := c, any(key)
	if ca == nil {
		c.IsCA, c.BasicConstraintsValid, c.KeyUsage = true, true, x509.KeyUsageCertSign
	} else {
		c.DNSNames, c.ExtKeyUsage = []string{name}, []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
		parent, signer = ca.Leaf, ca.PrivateKey
	}
	der, err := x509.CreateCertificate(rand.Reader, c, parent, &key.PublicKey, signer)
	if err != nil {
		return nil, err
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	return &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}, nil
}
