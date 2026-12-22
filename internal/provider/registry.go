package provider

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"iter"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/config"
	"github.com/amir-saatchi/jenab/internal/limit"
	"github.com/amir-saatchi/jenab/internal/secret"
)

// Stall timeouts (SPEC 3.8): the first event must come within FirstEvent
// (FirstEventOllama for a local Ollama, which queues requests and loads
// models), and then no more than Between may pass between two events.
// EventAlive counts, so a long tool call is not a stall. Starting values,
// tuned with the benchmark.
const (
	FirstEvent       = 2 * time.Minute
	FirstEventOllama = 10 * time.Minute
	Between          = 60 * time.Second
)

// MaxAnswer is how long one answer may stream, from its first event to its
// end, when the settings give no llm.answer_max_minutes (TASK-089). A
// stream that keeps sending but never ends is cut then: the stall timeouts
// never fire on it. Like them, it counts the provider's time only, not
// the caller's. 20 minutes is 32,000 output tokens, Anthropic's default
// cap, at 27 tokens a second.
const MaxAnswer = 20 * time.Minute

// ErrTooLong is the cause of an answer cut at its time limit. Its error is
// of kind Transport, and not Retryable: the same request would most likely
// run as long again.
var ErrTooLong = errors.New("the answer took longer than its time limit")

// errStalled is the cause of a stream cut by the stall timeouts.
var errStalled = errors.New("the stream stalled")

// raiseAfter is how many calls in a row must succeed before a halved
// background limit goes up by one (SPEC 3.8).
const raiseAfter = 20

// truncation check (SPEC 3.8, SPIKE-017): a reported input below half of
// Jenab's estimate is a truncation, for requests of at least minEstimate
// tokens.
const minEstimate = 2000

var (
	ErrUnknownModel    = errors.New("provider: unknown model")
	ErrUnknownProvider = errors.New("provider: no provider by that name")

	// Mistakes in the *Connect* form the user can fix.
	ErrBadName    = errors.New("unusable provider name")
	ErrBadBaseURL = errors.New("unusable base URL")
	ErrBadField   = errors.New("unusable base URL field")
	ErrNeedKey    = errors.New("an API key is needed")
	ErrKeyTooLong = errors.New("the API key is too long")
)

// KeyName is the keychain name of a provider's key.
func KeyName(provider string) string { return "provider:" + provider }

// Deps are the Registry's dependencies.
type Deps struct {
	Settings config.LLMSettings
	Secrets  *secret.Store
	Gate     *limit.Gate // the global max_parallel_calls gate
	Backends map[Kind]Factory
	Catalog  *Catalog
	Log      *slog.Logger
}

// Registry picks the backend for a model and adds the shared rules: the
// global Gate and one Gate per provider, the pause per provider and its
// halved limit, the stall timeouts, the truncation check and redaction.
type Registry struct {
	d Deps

	mu       sync.Mutex
	settings config.LLMSettings
	conns    map[string]*conn
}

// conn is one provider's state.
type conn struct {
	name string
	set  config.ProviderSettings
	kind Kind

	mu      sync.Mutex
	backend Provider // built on first use
	gate    *limit.Gate
	limit   int // the configured background limit
	current int // the limit now, halved after a rate limit
	until   time.Time
	why     ErrorKind     // the kind of error that started the pause
	wake    chan struct{} // closed by Resume, for the calls waiting out the pause
	fails   int           // rate limits in a row, for the waits
	streak  int           // calls in a row that succeeded
	last    *Error
	reports map[string]ModelInfo // from the last Models call, by ID
	// noSchema holds the models whose API rejected the answer schema,
	// until the connection's kind or base URL changes or the app
	// restarts.
	noSchema map[schemaKey]bool
}

// NewRegistry returns a Registry for the providers in d.Settings.
func NewRegistry(d Deps) *Registry {
	if d.Log == nil {
		d.Log = slog.New(slog.DiscardHandler)
	}
	if d.Catalog == nil {
		d.Catalog = MustCatalog()
	}
	r := &Registry{d: d, conns: map[string]*conn{}}
	r.Apply(d.Settings)
	return r
}

// Apply takes changed settings at once (SPEC 7.6). Providers whose
// connection changed are rebuilt at their next call; their pause stays.
func (r *Registry) Apply(s config.LLMSettings) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.settings = s
	for name, ps := range s.Providers {
		lim := s.MaxParallelCalls
		if n, ok := s.ProviderMaxParallelCalls[name]; ok {
			lim = n
		} else if Kind(ps.Kind) == KindOllama && localURL(KindOllama, ps.BaseURL) {
			lim = 1 // a local model answers one request at a time (SPIKE-017)
		}
		lim = max(lim, 1)
		c := r.conns[name]
		if c == nil {
			c = &conn{name: name, gate: limit.NewGate(lim), current: lim}
			r.conns[name] = c
		}
		c.mu.Lock()
		if c.set.Kind != ps.Kind || c.set.BaseURL != ps.BaseURL {
			c.backend = nil
			c.noSchema = nil // another endpoint
		}
		c.set, c.kind = ps, Kind(ps.Kind)
		if c.current == c.limit || c.current > lim {
			c.current = lim // not halved, or above the new limit
		}
		c.limit = lim
		c.gate.SetSize(c.current)
		c.mu.Unlock()
	}
	for name := range r.conns {
		if _, ok := s.Providers[name]; !ok {
			delete(r.conns, name)
		}
	}
}

// Catalog is the catalog the registry was built with.
func (r *Registry) Catalog() *Catalog { return r.d.Catalog }

// Forget drops a provider's built backend, so the next call reads its key
// again, e.g. after the key changed.
func (r *Registry) Forget(name string) {
	if c := r.conn(name); c != nil {
		c.mu.Lock()
		c.backend = nil
		c.mu.Unlock()
	}
}

func (r *Registry) conn(name string) *conn {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.conns[name]
}

// Resolve turns an alias ("default", "fast") or "provider/model" into the
// provider's name and its model ID. Model IDs may hold slashes
// ("groq/openai/gpt-oss-120b").
func (r *Registry) Resolve(model string) (provider, id string, err error) {
	r.mu.Lock()
	if a, ok := r.settings.Models[model]; ok {
		model = a
	}
	r.mu.Unlock()
	provider, id, ok := strings.Cut(model, "/")
	if !ok || provider == "" || id == "" {
		return "", "", fmt.Errorf("%w: %q", ErrUnknownModel, model)
	}
	if r.conn(provider) == nil {
		return "", "", fmt.Errorf("%w: %q", ErrUnknownProvider, provider)
	}
	return provider, id, nil
}

// ContextWindow is the model's context window: from the settings, the
// catalog, or what the provider reported, in that order; 0 if unknown.
func (r *Registry) ContextWindow(provider, id string) int {
	c := r.conn(provider)
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, m := range c.set.Models {
		if m.ID == id && m.Context > 0 {
			return m.Context
		}
	}
	if m, ok := r.d.Catalog.Find(c.kind, id); ok {
		return m.Context
	}
	return c.reports[id].Context
}

// OutputLimit is the most output tokens the model gives in one answer:
// from the catalog, or what the provider reported; 0 if unknown.
func (r *Registry) OutputLimit(provider, id string) int {
	c := r.conn(provider)
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if m, ok := r.d.Catalog.Find(c.kind, id); ok && m.Output > 0 {
		return m.Output
	}
	return c.reports[id].Output
}

// backendOf builds c's backend if needed.
func (r *Registry) backendOf(c *conn) (Provider, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.backend != nil {
		return c.backend, nil
	}
	f := r.d.Backends[c.kind]
	if f == nil {
		return nil, fmt.Errorf("provider %s: no backend for kind %q", c.name, c.kind)
	}
	conn := Connection{Name: c.name, Kind: c.kind, BaseURL: c.set.BaseURL}
	if conn.BaseURL == "" {
		conn.BaseURL = DefaultBaseURL(c.kind)
	}
	if len(Placeholders(conn.BaseURL)) > 0 {
		u, err := fill(conn.BaseURL, func(field string) (string, error) {
			if r.d.Secrets == nil {
				return "", secret.ErrNotFound
			}
			v, err := r.d.Secrets.Get(FieldName(c.name, field)) // Get makes Redact cover it
			return v.Reveal(), err
		})
		if err != nil {
			return nil, &Error{Kind: BadRequest, Provider: c.name, Message: err.Error(), Err: err}
		}
		conn.BaseURL = u
	}
	if r.d.Secrets != nil {
		conn.Redact = r.d.Secrets.Redact
		key, err := r.d.Secrets.Get(KeyName(c.name))
		switch {
		case err == nil:
			conn.Key = key
		case errors.Is(err, secret.ErrNotFound) && localURL(c.kind, c.set.BaseURL):
			// a provider on this computer, such as Ollama, needs no key
		default:
			return nil, &Error{Kind: BadRequest, Provider: c.name, Message: "no key is stored for this provider", Err: err}
		}
	}
	b, err := f(conn)
	if err != nil {
		return nil, fmt.Errorf("provider %s: %w", c.name, err)
	}
	c.backend = b
	return b, nil
}

// Stream sends req to the model named in req.Model and yields its events.
//
// Background calls wait for their provider's slot, then for a global one.
// Interactive calls never wait for a slot (SPEC 7.6). Every call waits
// while its provider is paused after a rate limit, and gets an EventWait
// first so the chat can show the wait (SPEC 8.3).
//
// Stream does not retry. A rate limit or overload pauses the provider, and
// the error's RetryAfter says when the pause ends.
func (r *Registry) Stream(ctx context.Context, p limit.Priority, req Request) iter.Seq2[Event, error] {
	return func(yield func(Event, error) bool) {
		name, id, err := r.Resolve(req.Model)
		if err != nil {
			yield(Event{}, err)
			return
		}
		c := r.conn(name)
		b, err := r.backendOf(c)
		if err != nil {
			yield(Event{}, err)
			return
		}
		req.Model = id
		if m, ok := r.d.Catalog.Find(c.kind, id); ok {
			req.Known = &m
		}
		if req.Context == 0 {
			req.Context = r.ContextWindow(name, id)
		}
		release, err := r.admit(ctx, c, p, yield)
		if err != nil {
			if err != errStopped {
				yield(Event{}, err)
			}
			return
		}
		defer release()
		if req.OnSend != nil {
			req.OnSend()
		}
		r.run(ctx, c, b, req, yield)
	}
}

var errStopped = errors.New("the caller stopped reading")

// admit waits out the provider's pause and takes the slots. A pause that
// starts while the call waits for a slot is waited out too.
func (r *Registry) admit(ctx context.Context, c *conn, p limit.Priority, yield func(Event, error) bool) (func(), error) {
	waited := false
	for {
		if wait, why, wake := c.pause(); wait > 0 {
			waited = true
			if !yield(Event{Kind: EventWait, Wait: wait, Paused: why}, nil) {
				return nil, errStopped
			}
			t := time.NewTimer(wait)
			select {
			case <-t.C:
			case <-wake:
				t.Stop()
			case <-ctx.Done():
				t.Stop()
				return nil, ctx.Err()
			}
		}
		// The provider's slot first, so a background call never holds a
		// global slot while its provider is busy (SPEC 7.6).
		relP, err := c.gate.Acquire(ctx, p)
		if err != nil {
			return nil, err
		}
		relG := func() {}
		if r.d.Gate != nil {
			if relG, err = r.d.Gate.Acquire(ctx, p); err != nil {
				relP()
				return nil, err
			}
		}
		release := func() { relG(); relP() }
		if wait, _, _ := c.pause(); wait <= 0 {
			if waited && !yield(Event{Kind: EventWait}, nil) { // the wait is over
				release()
				return nil, errStopped
			}
			return release, nil
		}
		release()
	}
}

// run streams one request. A schema the API rejects is dropped: the
// request is sent again without it, and later requests with the same
// model, use of tools and schema go without it (SPEC 3.8). The prompt
// still carries the schema.
func (r *Registry) run(ctx context.Context, c *conn, b Provider, req Request, yield func(Event, error) bool) {
	if len(req.Schema) == 0 {
		req.Schema = nil
	}
	key := newSchemaKey(req)
	if req.Schema != nil && c.schemaDropped(key) {
		req.Schema = nil
	}
	started, err := r.attempt(ctx, c, b, req, yield)
	// ctx.Err: a 400 that raced the caller's cancel is not sent again. A
	// test can't time that race; the cancel itself never reaches here as
	// a 400.
	if err != nil && !started && req.Schema != nil && sendsSchema(b) && ctx.Err() == nil && schemaRejected(err) {
		first := err
		if wait, _, _ := c.pause(); wait > 0 {
			// Another call paused the provider meanwhile: no request now.
			yield(Event{}, r.failed(c, first))
			return
		}
		req.Schema = nil
		started, err = r.attempt(ctx, c, b, req, yield)
		// Only an API that took the request without the schema shows the
		// schema was the problem.
		if err == nil || started {
			if c.dropSchema(b, key) {
				r.d.Log.Info("provider: the API rejected the answer schema; the prompt alone carries it for this model", "provider", c.name, "model", req.Model, "tools", key.tools, "schema", key.schema, "err", r.redact(first.Error()))
			}
		} else {
			r.d.Log.Info("provider: a request with an answer schema failed, and failed again without it; the schema is kept", "provider", c.name, "model", req.Model, "err", r.redact(first.Error()))
		}
	}
	if err != nil {
		yield(Event{}, r.failed(c, err))
	}
}

// JSONMode is a backend that sends Request.Schema to its API's JSON mode.
// Only such a backend's 400 can be about the schema; a request to any
// other is never sent again without it.
type JSONMode interface {
	SendsSchema() bool
}

func sendsSchema(b Provider) bool {
	j, ok := b.(JSONMode)
	return ok && j.SendsSchema()
}

// schemaKey is what a dropped schema is remembered for: the model,
// whether the request has tools, since some APIs reject only the pair,
// and the schema, since an API may take one schema and not another.
type schemaKey struct {
	model  string
	tools  bool
	schema string // a short hash
}

func newSchemaKey(req Request) schemaKey {
	k := schemaKey{model: req.Model, tools: len(req.Tools) > 0}
	if req.Schema != nil {
		sum := sha256.Sum256(req.Schema)
		k.schema = hex.EncodeToString(sum[:8])
	}
	return k
}

// schemaRejected reports an error that may be the API refusing the
// schema: a 400 or 422 of kind request. Auth errors, a missing model,
// rate limits and transport errors never are.
func schemaRejected(err error) bool {
	var pe *Error
	return errors.As(err, &pe) && pe.Kind == BadRequest &&
		(pe.Status == http.StatusBadRequest || pe.Status == http.StatusUnprocessableEntity)
}

func (c *conn) schemaDropped(k schemaKey) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.noSchema[k]
}

// dropSchema remembers that k's requests go without a schema, unless the
// connection was rebuilt since b served the request. It reports whether
// this is new.
func (c *conn) dropSchema(b Provider, k schemaKey) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.backend != b || c.noSchema[k] {
		return false
	}
	if c.noSchema == nil {
		c.noSchema = map[schemaKey]bool{}
	}
	c.noSchema[k] = true
	return true
}

func (r *Registry) redact(s string) string {
	if r.d.Secrets == nil {
		return s
	}
	return r.d.Secrets.Redact(s)
}

// attempt streams one request with the stall timeouts and the end checks.
// It yields the events, and returns the error that ended the stream, not
// yet yielded; started reports whether any event was yielded. A caller
// that stops reading ends it with no error.
func (r *Registry) attempt(ctx context.Context, c *conn, b Provider, req Request, yield func(Event, error) bool) (started bool, err error) {
	ictx, cancel := context.WithCancel(ctx)
	defer cancel()
	first := FirstEvent
	if c.kind == KindOllama {
		first = FirstEventOllama
	}
	// The watchdog cancels the request when the provider is silent too
	// long, or when the answer streams past its time limit, counted from
	// its first event. It is stopped while the caller handles an event, so
	// a slow caller never looks like a stalled provider, nor uses up the
	// answer's time.
	maxAns := r.maxAnswer()
	var mu sync.Mutex
	window, fired, overtime := first, false, false
	timer := time.AfterFunc(first, func() {
		mu.Lock()
		fired = true
		mu.Unlock()
		cancel()
	})
	defer timer.Stop()
	left := maxAns        // the answer's time left, once it has begun
	var resumed time.Time // when the watchdog last started after the first event
	// The errors don't wrap the backend's, which holds the watchdog's
	// cancel: a caller would take it for its own (TASK-089).
	stallErr := func() error {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case !fired:
			return nil
		case overtime:
			return TransportError(c.name, fmt.Sprintf("the answer was cut: it was still streaming after %s", maxAns), ErrTooLong)
		}
		return TransportError(c.name, fmt.Sprintf("the stream stalled: no event for %s", window), errStalled)
	}

	for ev, err := range b.Stream(ictx, req) {
		// Stop is false once the watchdog has fired, even if its function
		// has yet to run. The request is over then, whatever still arrives,
		// and window and overtime must keep saying why.
		expired := !timer.Stop()
		if !resumed.IsZero() {
			left -= time.Since(resumed)
		}
		if err != nil {
			if serr := stallErr(); serr != nil {
				err = serr
			} else if ctx.Err() != nil {
				err = ctx.Err() // the caller cancelled: not the provider's fault
			}
			return started, err
		}
		if ev.Kind == EventDone {
			if terr := truncated(c.name, req, ev.Usage); terr != nil {
				terr.Usage = ev.Usage
				return started, terr
			}
			c.succeeded()
			yield(ev, nil)
			return true, nil
		}
		started = true
		if !yield(ev, nil) {
			return true, nil
		}
		if expired {
			continue
		}
		mu.Lock()
		window, overtime = Between, false
		if left <= Between {
			window, overtime = max(left, 0), true
		}
		d := window
		mu.Unlock()
		resumed = time.Now()
		timer.Reset(d)
	}
	if serr := stallErr(); serr != nil {
		return started, serr
	}
	if ctx.Err() != nil {
		return started, ctx.Err()
	}
	return started, TransportError(c.name, "the stream ended without a done event", ErrCutOff)
}

// maxAnswer is how long one answer may stream: llm.answer_max_minutes,
// or MaxAnswer. The setting is held to its maximum here too, since not
// every caller of Apply takes its settings from config.yaml.
func (r *Registry) maxAnswer() time.Duration {
	r.mu.Lock()
	defer r.mu.Unlock()
	if m := r.settings.AnswerMaxMinutes; m > 0 {
		return time.Duration(min(m, config.MaxAnswerMinutes)) * time.Minute
	}
	return MaxAnswer
}

// failed records err against c and returns it, redacted, as an *Error
// where it is one.
func (r *Registry) failed(c *conn, err error) error {
	var pe *Error
	if !errors.As(err, &pe) {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return err
		}
		pe = TransportError(c.name, err.Error(), err)
	}
	pe.Provider = c.name
	if r.d.Secrets != nil {
		pe.Message = r.d.Secrets.Redact(pe.Message)
	}
	switch pe.Kind {
	case RateLimited, Overloaded:
		pe.RetryAfter = c.paused(pe.Kind, pe.RetryAfter)
	}
	c.mu.Lock()
	c.streak = 0
	c.last = pe
	c.mu.Unlock()
	r.d.Log.Warn("provider: call failed", "provider", c.name, "kind", pe.Kind, "status", pe.Status, "retry_after", pe.RetryAfter, "err", pe.Message)
	return pe
}

// paused starts or extends the provider's pause after a rate limit or an
// overload, and halves its background limit (at least 1). It returns the
// pause left.
func (c *conn) paused(why ErrorKind, wait time.Duration) time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	if wait <= 0 {
		wait = Backoff(c.fails)
	}
	c.fails++
	now := time.Now()
	if !now.Before(c.until) {
		// A new pause halves the limit once, however many calls the
		// provider turns away during it.
		c.current = max(1, c.current/2)
		c.gate.SetSize(c.current)
	}
	if until := now.Add(wait); until.After(c.until) {
		c.until, c.why = until, why
	}
	c.streak = 0
	return time.Until(c.until)
}

// Resume ends a provider's pause, for *Retry now* (SPEC 8.3): the user
// chose to try at once. Every call waiting out the pause goes now, from
// any chat or pipeline. Another rate limit starts a new pause.
func (r *Registry) Resume(provider string) {
	if c := r.conn(provider); c != nil {
		c.mu.Lock()
		c.until = time.Time{}
		if c.wake != nil {
			close(c.wake)
			c.wake = nil
		}
		c.mu.Unlock()
	}
}

// pause is the pause left (0 if none), why it started, and a channel
// Resume closes.
func (c *conn) pause() (time.Duration, ErrorKind, <-chan struct{}) {
	c.mu.Lock()
	defer c.mu.Unlock()
	wait := max(time.Until(c.until), 0)
	if wait == 0 {
		return 0, "", nil
	}
	if c.wake == nil {
		c.wake = make(chan struct{})
	}
	return wait, c.why, c.wake
}

// succeeded counts a complete answer; after raiseAfter in a row a halved
// limit goes up by one.
func (c *conn) succeeded() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.fails = 0
	c.last = nil
	c.streak++
	if c.current < c.limit && c.streak >= raiseAfter {
		c.current++
		c.gate.SetSize(c.current)
		c.streak = 0
	}
}

// truncated reports a silent truncation: the provider read far fewer input
// tokens than the request holds (SPEC 3.8, SPIKE-017).
func truncated(provider string, req Request, u *chat.Usage) *Error {
	if u == nil {
		return nil
	}
	got := u.Input + u.CacheRead + u.CacheWrite
	// Without thinking: every backend drops some of it (Chat Completions
	// all of it, the others another provider's), so counting it would
	// flag a request that was sent whole. Without tool definitions: some
	// Ollama templates send them only when the last message is the
	// user's (TASK-032), and a real cut drops old messages, not tools.
	est := estimate(req, false, false)
	if got == 0 || est < minEstimate || got*2 >= est {
		return nil
	}
	return &Error{Kind: TooLarge, Provider: provider,
		Message: fmt.Sprintf("the provider read %d input tokens of about %d; the rest was dropped without an error", got, est)}
}

// EstimateTokens is a rough count of a request's input tokens: 4 bytes a
// token over every text the model reads, thinking included. Images are
// not counted.
func EstimateTokens(req Request) int { return estimate(req, true, true) }

func estimate(req Request, thinking, tools bool) int {
	n := 0
	for _, b := range req.System {
		n += len(b.Text)
	}
	if tools {
		for _, t := range req.Tools {
			n += len(t.Name) + len(t.Description) + len(t.Schema)
		}
	}
	for _, m := range req.Messages {
		for _, p := range m.Parts {
			switch {
			case p.Text != nil:
				n += len(p.Text.Text)
			case p.Thinking != nil:
				if thinking {
					n += len(p.Thinking.Text)
				}
			case p.ToolCall != nil:
				n += len(p.ToolCall.Name) + len(p.ToolCall.Args)
			case p.ToolResult != nil:
				n += len(p.ToolResult.Text)
			case p.Notice != nil:
				n += len(p.Notice.Text)
			}
		}
	}
	return n / 4
}

// Status is a provider's state for the bottom bar and the runtime panel.
type Status struct {
	Name        string
	Kind        Kind
	PausedFor   time.Duration // 0 if not paused
	Limit       int           // the configured background limit
	Current     int           // the limit now
	Calls       limit.GateStats
	LastProblem string // the last error's kind and message, "" after a success
}

// Calls is the global max_parallel_calls gate's slots, for the runtime
// panel (SPEC 8.4).
func (r *Registry) Calls() limit.GateStats {
	if r.d.Gate == nil {
		return limit.GateStats{}
	}
	return r.d.Gate.Stats()
}

// FirstEvent is how long a request to the provider may wait for its first
// event before it counts as stalled (SPEC 3.8).
func (r *Registry) FirstEvent(provider string) time.Duration {
	if c := r.conn(provider); c != nil {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.kind == KindOllama {
			return FirstEventOllama
		}
	}
	return FirstEvent
}

// Status lists every provider, by name.
func (r *Registry) Status() []Status {
	r.mu.Lock()
	cs := slices.Sorted(maps.Keys(r.conns))
	conns := make([]*conn, len(cs))
	for i, n := range cs {
		conns[i] = r.conns[n]
	}
	r.mu.Unlock()
	out := make([]Status, 0, len(conns))
	for _, c := range conns {
		c.mu.Lock()
		s := Status{Name: c.name, Kind: c.kind, PausedFor: max(time.Until(c.until), 0), Limit: c.limit, Current: c.current, Calls: c.gate.Stats()}
		if c.last != nil {
			s.LastProblem = c.last.Error()
		}
		c.mu.Unlock()
		out = append(out, s)
	}
	return out
}

// Models asks one provider for its models and remembers what it reports
// (context windows, for ContextWindow).
func (r *Registry) Models(ctx context.Context, provider string) ([]ModelInfo, error) {
	c := r.conn(provider)
	if c == nil {
		return nil, fmt.Errorf("%w: %q", ErrUnknownProvider, provider)
	}
	b, err := r.backendOf(c)
	if err != nil {
		return nil, err
	}
	ms, err := b.Models(ctx)
	if err != nil {
		return nil, r.failed(c, err)
	}
	c.mu.Lock()
	c.reports = map[string]ModelInfo{}
	for _, m := range ms {
		c.reports[m.ID] = m
	}
	c.mu.Unlock()
	return ms, nil
}

// Connected is what Connect found.
type Connected struct {
	// Settings are the provider's settings with its models turned on: the
	// catalog models the key can use (Anthropic, OpenAI, Gemini), or every
	// listed model (OpenAI-compatible, Ollama). The caller saves them and
	// calls Apply.
	Settings config.ProviderSettings
	// Other are listed models the catalog doesn't know, off by default
	// (*Other models*). Turning one on needs its context window.
	Other []ModelInfo
	// NoModelList: the provider has no model list (Cloudflare Workers AI's
	// OpenAI-compatible endpoint), so the user adds model IDs and their
	// context windows by hand. The key is checked at the first call.
	NoModelList bool
}

// Connect tries a new connection (SPEC 3.9): it lists the models with key,
// and only if that works stores key in the keychain. An empty key is
// allowed for a provider on this computer. baseURL "" means the kind's default; fields
// are the values for its placeholders, stored in the keychain with the key.
func (r *Registry) Connect(ctx context.Context, name string, kind Kind, baseURL, key string, fields map[string]string) (Connected, error) {
	if name == "" || strings.ContainsAny(name, "/: ") {
		return Connected{}, fmt.Errorf("provider: %w: %q must not be empty or hold /, : or spaces", ErrBadName, name)
	}
	f := r.d.Backends[kind]
	if f == nil {
		return Connected{}, fmt.Errorf("provider: no backend for kind %q", kind)
	}
	if key == "" && !localURL(kind, baseURL) {
		// backendOf refuses calls without a stored key, except on this
		// computer, so don't save a connection that can't be used.
		return Connected{}, fmt.Errorf("provider %s: %w", name, ErrNeedKey)
	}
	if len(key) > secret.MaxSize {
		return Connected{}, fmt.Errorf("provider %s: %w: it has %d bytes, more than the keychain takes (%d)", name, ErrKeyTooLong, len(key), secret.MaxSize)
	}
	if baseURL == "" {
		baseURL = DefaultBaseURL(kind)
	}
	if baseURL == "" {
		return Connected{}, fmt.Errorf("provider: %w: %s needs a base URL", ErrBadBaseURL, kind)
	}
	typed := secret.NewValue(KeyName(name), key)
	hide := []secret.Value{typed} // the key and field values, redacted from errors
	for _, f := range Placeholders(baseURL) {
		hide = append(hide, secret.NewValue(FieldName(name, f), fields[f]))
	}
	resolved, err := fill(baseURL, func(field string) (string, error) {
		if v := fields[field]; v != "" {
			return v, nil
		}
		return "", secret.ErrNotFound
	})
	if err != nil {
		return Connected{}, fmt.Errorf("provider %s: %w: %w", name, ErrBadField, err)
	}
	if _, err := checkBaseURL(resolved, func(s string) string { return redactAll(s, hide) }); err != nil {
		return Connected{}, err
	}
	conn := Connection{Name: name, Kind: kind, BaseURL: resolved, Key: typed}
	conn.Redact = func(s string) string {
		if r.d.Secrets != nil {
			s = r.d.Secrets.Redact(s)
		}
		return redactAll(s, hide)
	}
	b, err := f(conn)
	if err != nil {
		return Connected{}, fmt.Errorf("provider %s: %w", name, err)
	}
	out := Connected{Settings: config.ProviderSettings{Kind: string(kind)}}
	listed, err := b.Models(ctx)
	var pe *Error
	switch {
	case err == nil:
	case errors.As(err, &pe) && (pe.Status == 404 || pe.Status == 405):
		out.NoModelList = true
	default:
		if pe != nil {
			pe.Provider = name
			pe.Message = conn.Redact(conn.Key.Redact(pe.Message))
		}
		return Connected{}, err
	}
	if r.d.Secrets != nil {
		if key != "" {
			if err := r.d.Secrets.Set(KeyName(name), key); err != nil {
				return Connected{}, fmt.Errorf("provider %s: storing the key: %w", name, err)
			}
		} else if err := r.d.Secrets.Delete(KeyName(name)); err != nil {
			// Only a provider on this computer gets here: it was checked
			// without a key, so a token saved for it before goes
			// (TASK-074).
			return Connected{}, fmt.Errorf("provider %s: removing the old key: %w", name, err)
		}
		for _, f := range Placeholders(baseURL) {
			if err := r.d.Secrets.Set(FieldName(name, f), fields[f]); err != nil {
				return Connected{}, fmt.Errorf("provider %s: storing the %s: %w", name, f, err)
			}
		}
	}

	if baseURL != DefaultBaseURL(kind) {
		out.Settings.BaseURL = baseURL
	}
	known := r.d.Catalog.Models(kind)
	if len(known) == 0 {
		for _, m := range listed {
			out.Settings.Models = append(out.Settings.Models, config.ModelSettings{ID: m.ID, Context: m.Context})
		}
		return out, nil
	}
	have := map[string]bool{}
	for _, m := range listed {
		have[m.ID] = true
		if _, ok := r.d.Catalog.Find(kind, m.ID); !ok {
			out.Other = append(out.Other, m)
		}
	}
	for _, m := range known {
		if have[m.ID] {
			out.Settings.Models = append(out.Settings.Models, config.ModelSettings{ID: m.ID})
		}
	}
	return out, nil
}

func redactAll(s string, vs []secret.Value) string {
	for _, v := range vs {
		s = v.Redact(s)
	}
	return s
}

// LocalURL tells whether a provider of kind at baseURL runs on this
// computer, so it needs no key; Settings uses the same rule as the
// registry (TASK-068).
func LocalURL(kind Kind, baseURL string) bool { return localURL(kind, baseURL) }

// localURL tells whether a base URL is this machine; "" is the kind's
// default, which for Ollama is localhost.
func localURL(kind Kind, baseURL string) bool {
	if baseURL == "" {
		baseURL = DefaultBaseURL(kind)
	}
	u, err := url.Parse(baseURL)
	return err == nil && isLoopback(u.Hostname())
}
