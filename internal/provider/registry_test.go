package provider_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/config"
	"github.com/amir-saatchi/jenab/internal/limit"
	"github.com/amir-saatchi/jenab/internal/provider"
	"github.com/amir-saatchi/jenab/internal/provider/fake"
	"github.com/amir-saatchi/jenab/internal/secret"
)

// memKeyring is a keychain in memory.
type memKeyring struct {
	mu sync.Mutex
	m  map[string]string
}

func (k *memKeyring) Get(name string) (string, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	v, ok := k.m[name]
	if !ok {
		return "", secret.ErrNotFound
	}
	return v, nil
}

func (k *memKeyring) Set(name, v string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.m[name] = v
	return nil
}

func (k *memKeyring) Delete(name string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	delete(k.m, name)
	return nil
}

const testKey = "sk-test-0123456789abcdef"

type setup struct {
	reg  *provider.Registry
	fp   *fake.Provider
	gate *limit.Gate
}

// newSetup makes a Registry with one fake provider "p" of kind kind and a
// background limit of perProvider.
func newSetup(t *testing.T, kind provider.Kind, perProvider int, replies ...fake.Reply) setup {
	t.Helper()
	fp := fake.New(replies...)
	sec := secret.New(&memKeyring{m: map[string]string{provider.KeyName("p"): testKey}})
	gate := limit.NewGate(4)
	reg := provider.NewRegistry(provider.Deps{
		Settings: config.LLMSettings{
			MaxParallelCalls:         4,
			ProviderMaxParallelCalls: map[string]int{"p": perProvider},
			Models:                   map[string]string{"default": "p/m1"},
			Providers: map[string]config.ProviderSettings{
				"p": {Kind: string(kind), BaseURL: "https://example.test/v1/", Models: []config.ModelSettings{{ID: "m1", Context: 32000}}},
			},
		},
		Secrets:  sec,
		Gate:     gate,
		Backends: map[provider.Kind]provider.Factory{kind: fp.Factory()},
	})
	return setup{reg: reg, fp: fp, gate: gate}
}

// collect reads a whole stream.
func collect(reg *provider.Registry, p limit.Priority, req provider.Request) ([]provider.Event, error) {
	var evs []provider.Event
	for ev, err := range reg.Stream(context.Background(), p, req) {
		if err != nil {
			return evs, err
		}
		evs = append(evs, ev)
	}
	return evs, nil
}

func kindOf(err error) provider.ErrorKind {
	var pe *provider.Error
	if errors.As(err, &pe) {
		return pe.Kind
	}
	return ""
}

func status(t *testing.T, reg *provider.Registry) provider.Status {
	t.Helper()
	st := reg.Status()
	if len(st) != 1 {
		t.Fatalf("Status: %d providers, want 1", len(st))
	}
	return st[0]
}

func rateLimited(wait time.Duration) error {
	return &provider.Error{Kind: provider.RateLimited, Status: 429, RetryAfter: wait, Message: "too many requests"}
}

func TestStreamComplete(t *testing.T) {
	s := newSetup(t, provider.KindCompatible, 2, fake.Text("hello"))
	evs, err := collect(s.reg, limit.Interactive, provider.Request{Model: "default"})
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 3 || evs[2].Kind != provider.EventDone || evs[1].Part.Text.Text != "hello" {
		t.Fatalf("events = %+v", evs)
	}
	calls := s.fp.Calls()
	if calls[0].Model != "m1" || calls[0].Context != 32000 {
		t.Errorf("backend got model %q context %d, want m1 and 32000", calls[0].Model, calls[0].Context)
	}
	for _, bad := range []string{"m1", "q/m1", "", "p/"} {
		if _, err := collect(s.reg, limit.Interactive, provider.Request{Model: bad}); err == nil {
			t.Errorf("model %q: no error", bad)
		}
	}
}

func TestModelIDWithSlash(t *testing.T) {
	s := newSetup(t, provider.KindCompatible, 2)
	if _, err := collect(s.reg, limit.Interactive, provider.Request{Model: "p/openai/gpt-oss-120b"}); err != nil {
		t.Fatal(err)
	}
	if got := s.fp.Calls()[0].Model; got != "openai/gpt-oss-120b" {
		t.Errorf("model = %q", got)
	}
}

func TestCutOffStream(t *testing.T) {
	s := newSetup(t, provider.KindCompatible, 2, fake.Reply{Events: []provider.Event{{Kind: provider.EventDelta, Text: "par"}}})
	_, err := collect(s.reg, limit.Interactive, provider.Request{Model: "p/m1"})
	if kindOf(err) != provider.Transport || !errors.Is(err, provider.ErrCutOff) {
		t.Fatalf("err = %v, want a transport cut-off", err)
	}
}

func TestRateLimitPausesProvider(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newSetup(t, provider.KindCompatible, 4, fake.Fail(rateLimited(30*time.Second)))
		start := time.Now()
		_, err := collect(s.reg, limit.Background, provider.Request{Model: "p/m1"})
		var pe *provider.Error
		if !errors.As(err, &pe) || pe.Kind != provider.RateLimited || pe.RetryAfter != 30*time.Second {
			t.Fatalf("err = %v, want rate_limited with a 30 s wait", err)
		}
		if got := status(t, s.reg).PausedFor; got != 30*time.Second {
			t.Errorf("PausedFor = %s", got)
		}

		// Every call to the provider waits, chat calls too, and is told so.
		var wg sync.WaitGroup
		for _, p := range []limit.Priority{limit.Interactive, limit.Background} {
			wg.Go(func() {
				evs, err := collect(s.reg, p, provider.Request{Model: "p/m1"})
				if err != nil {
					t.Errorf("after the pause: %v", err)
					return
				}
				if len(evs) < 2 || evs[0].Kind != provider.EventWait || evs[0].Wait != 30*time.Second || evs[0].Paused != provider.RateLimited {
					t.Fatalf("events %+v, want a 30 s wait for a rate limit first", evs)
				}
				if evs[1].Kind != provider.EventWait || evs[1].Wait != 0 {
					t.Errorf("second event = %+v, want the end of the wait", evs[1])
				}
				if d := time.Since(start); d < 30*time.Second {
					t.Errorf("sent after %s, before the pause ended", d)
				}
			})
		}
		synctest.Wait()
		if n := len(s.fp.Calls()); n != 1 {
			t.Errorf("%d calls reached the provider during the pause, want only the first", n-1)
		}
		wg.Wait()
		if n := len(s.fp.Calls()); n != 3 {
			t.Errorf("%d calls, want 3", n)
		}
	})
}

func TestResumeEndsThePause(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newSetup(t, provider.KindCompatible, 4, fake.Fail(rateLimited(30*time.Second)))
		start := time.Now()
		collect(s.reg, limit.Interactive, provider.Request{Model: "p/m1"})
		s.reg.Resume("p")
		s.reg.Resume("unknown") // no such provider: nothing happens
		if got := status(t, s.reg).PausedFor; got != 0 {
			t.Errorf("PausedFor = %s after Resume", got)
		}
		evs, err := collect(s.reg, limit.Interactive, provider.Request{Model: "p/m1"})
		if err != nil || len(evs) == 0 || evs[0].Kind == provider.EventWait || time.Since(start) != 0 {
			t.Errorf("after Resume: %+v, %v, %s later; want sent at once", evs, err, time.Since(start))
		}
	})
}

func TestResumeWakesWaitingCalls(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newSetup(t, provider.KindCompatible, 4, fake.Fail(&provider.Error{Kind: provider.Overloaded, Status: 529, RetryAfter: time.Minute}))
		collect(s.reg, limit.Interactive, provider.Request{Model: "p/m1"})
		start := time.Now()
		done := make(chan []provider.Event)
		go func() {
			evs, _ := collect(s.reg, limit.Background, provider.Request{Model: "p/m1"})
			done <- evs
		}()
		synctest.Wait() // the call waits out the pause
		s.reg.Resume("p")
		evs := <-done
		if time.Since(start) != 0 {
			t.Errorf("the waiting call went after %s, want at once", time.Since(start))
		}
		if len(evs) < 2 || evs[0].Paused != provider.Overloaded || evs[1].Kind != provider.EventWait || evs[1].Wait != 0 {
			t.Errorf("events %+v, want a wait for an overload, then its end", evs)
		}
	})
}

func TestQuotaIsNotPaused(t *testing.T) {
	s := newSetup(t, provider.KindCompatible, 4, fake.Fail(provider.Classify("x", 429, nil, `{"error":{"message":"Quota exceeded for metric: GenerateRequestsPerDayPerProjectPerModel-FreeTier"}}`)))
	_, err := collect(s.reg, limit.Background, provider.Request{Model: "p/m1"})
	var pe *provider.Error
	if !errors.As(err, &pe) || pe.Kind != provider.Quota || pe.Retryable() {
		t.Fatalf("err = %v, want a quota error that is not retryable", err)
	}
	if pe.Provider != "p" {
		t.Errorf("Provider = %q, want p", pe.Provider)
	}
	st := status(t, s.reg)
	if st.PausedFor != 0 || st.Current != 4 || !strings.Contains(st.LastProblem, "quota") {
		t.Errorf("status = %+v, want no pause and the quota shown", st)
	}
	if len(s.fp.Calls()) != 1 {
		t.Errorf("the provider got %d calls, want 1: the registry never retries", len(s.fp.Calls()))
	}
}

func TestLimitHalvesAndComesBack(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// Two calls in flight both get a 429: one pause, halved once.
		inFlight := fake.Reply{Wait: time.Second, Events: []provider.Event{{Kind: provider.EventDelta, Text: "x"}}, Err: rateLimited(time.Second)}
		s := newSetup(t, provider.KindCompatible, 8, inFlight, inFlight)
		var wg sync.WaitGroup
		for range 2 {
			wg.Go(func() { collect(s.reg, limit.Background, provider.Request{Model: "p/m1"}) })
		}
		wg.Wait()
		if st := status(t, s.reg); st.Current != 4 || st.Calls.Size != 4 {
			t.Fatalf("after one pause: %+v, want 4", st)
		}
		time.Sleep(2 * time.Second)
		s.fp.Push(fake.Fail(rateLimited(time.Second)))
		collect(s.reg, limit.Background, provider.Request{Model: "p/m1"})
		if st := status(t, s.reg); st.Current != 2 {
			t.Fatalf("after a second pause: Current = %d, want 2", st.Current)
		}
		time.Sleep(2 * time.Second)
		for want := 3; want <= 8; want++ {
			for range 19 {
				collect(s.reg, limit.Background, provider.Request{Model: "p/m1"})
			}
			if st := status(t, s.reg); st.Current != want-1 {
				t.Fatalf("after 19 more: Current = %d, want %d", st.Current, want-1)
			}
			collect(s.reg, limit.Background, provider.Request{Model: "p/m1"})
			if st := status(t, s.reg); st.Current != want || st.Calls.Size != want {
				t.Fatalf("after 20 in a row: %+v, want %d", st, want)
			}
			if want == 4 {
				break // the rest is the same
			}
		}
	})
}

func TestStallTimeouts(t *testing.T) {
	tests := []struct {
		name  string
		kind  provider.Kind
		reply fake.Reply
		want  time.Duration
	}{
		{"no first event", provider.KindCompatible, fake.Reply{Hang: true}, provider.FirstEvent},
		{"no first event, Ollama", provider.KindOllama, fake.Reply{Hang: true}, provider.FirstEventOllama},
		{"silent mid-stream", provider.KindCompatible, fake.Reply{Wait: 50 * time.Second, Events: []provider.Event{
			{Kind: provider.EventDelta, Text: "a"}, {Kind: provider.EventDelta, Text: "b"}}, Hang: true}, 100*time.Second + provider.Between},
		{"silent after heartbeats", provider.KindCompatible, fake.Reply{Wait: 50 * time.Second, Events: []provider.Event{
			{Kind: provider.EventAlive}, {Kind: provider.EventAlive}}, Hang: true}, 100*time.Second + provider.Between},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := newSetup(t, tt.kind, 1, tt.reply)
				start := time.Now()
				_, err := collect(s.reg, limit.Interactive, provider.Request{Model: "p/m1"})
				if kindOf(err) != provider.Transport || !strings.Contains(err.Error(), "stalled") {
					t.Fatalf("err = %v, want a stall", err)
				}
				if d := time.Since(start); d != tt.want {
					t.Errorf("failed after %s, want %s", d, tt.want)
				}
			})
		})
	}
}

// TestLongToolCallIsNotAStall: a call whose arguments take longer than
// Between in all, with heartbeats less than Between apart, ends with the
// call (TASK-006).
func TestLongToolCallIsNotAStall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		call := fake.ToolCall("c1", "save_view", map[string]string{"spec": "..."})
		alive := provider.Event{Kind: provider.EventAlive}
		reply := fake.Reply{Wait: provider.Between * 2 / 3, Events: append([]provider.Event{alive, alive, alive, alive}, call.Events...)}
		s := newSetup(t, provider.KindCompatible, 1, reply)
		start := time.Now()
		evs, err := collect(s.reg, limit.Interactive, provider.Request{Model: "p/m1"})
		if err != nil {
			t.Fatal(err)
		}
		if d := time.Since(start); d <= 2*provider.Between {
			t.Fatalf("took %s, want more than %s", d, 2*provider.Between)
		}
		if n := len(evs); n != 6 || evs[0].Kind != provider.EventAlive || evs[4].Part.ToolCall.ID != "c1" || evs[5].Stop != provider.StopToolUse {
			t.Fatalf("events = %+v", evs)
		}
	})
}

func TestSlowCallerIsNotAStall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newSetup(t, provider.KindCompatible, 1, fake.Text("hi"))
		var err error
		for _, e := range s.reg.Stream(context.Background(), limit.Interactive, provider.Request{Model: "p/m1"}) {
			if e != nil {
				err = e
			}
			time.Sleep(5 * time.Minute) // e.g. a slow disk
		}
		if err != nil {
			t.Fatal(err)
		}
	})
}

func TestCallerCancelIsNotAProviderError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newSetup(t, provider.KindCompatible, 1, fake.Reply{Hang: true})
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var err error
		for _, e := range s.reg.Stream(ctx, limit.Interactive, provider.Request{Model: "p/m1"}) {
			err = e
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v, want the caller's deadline", err)
		}
		if st := status(t, s.reg); st.PausedFor != 0 {
			t.Errorf("paused after the caller's cancel: %+v", st)
		}
	})
}

func TestSilentTruncation(t *testing.T) {
	big := strings.Repeat("BTC closed higher today. ", 2000) // 50,000 bytes: about 12,500 tokens
	req := provider.Request{Model: "p/m1", Messages: []chat.Message{{Role: chat.RoleUser, Parts: []chat.Part{{Kind: chat.PartText, Text: &chat.Text{Text: big}}}}}}
	for _, tt := range []struct {
		usage chat.Usage
		ok    bool
	}{
		{chat.Usage{Input: 4096}, false},                  // Ollama's default context
		{chat.Usage{Input: 1000, CacheRead: 10000}, true}, // cached tokens count
		{chat.Usage{Input: 7000}, true},
	} {
		s := newSetup(t, provider.KindCompatible, 1, fake.Reply{Events: []provider.Event{fake.Done(provider.StopEnd, tt.usage)}})
		_, err := collect(s.reg, limit.Interactive, req)
		if tt.ok != (err == nil) || (!tt.ok && kindOf(err) != provider.TooLarge) {
			t.Errorf("usage %+v: err = %v", tt.usage, err)
		}
	}
}

// Thinking is not counted: Chat Completions drops it, so a long
// reasoning_content before the request is no truncation (SPIKE-031: "the
// provider read 1730 input tokens of about 20205").
func TestThinkingIsNotATruncation(t *testing.T) {
	long := strings.Repeat("Let me weigh each option in turn. ", 2400) // about 20,000 tokens
	req := provider.Request{Model: "p/m1", Thinking: true, Messages: []chat.Message{
		{Role: chat.RoleUser, Parts: []chat.Part{{Kind: chat.PartText, Text: &chat.Text{Text: "Pick one."}}}},
		{Role: chat.RoleAssistant, Parts: []chat.Part{
			{Kind: chat.PartThinking, Thinking: &chat.Thinking{Text: long}},
			{Kind: chat.PartText, Text: &chat.Text{Text: "The second."}},
		}},
		{Role: chat.RoleUser, Parts: []chat.Part{{Kind: chat.PartText, Text: &chat.Text{Text: "Why?"}}}},
	}}
	if n := provider.EstimateTokens(req); n < 20000 {
		t.Fatalf("EstimateTokens = %d, want the thinking counted", n)
	}
	s := newSetup(t, provider.KindCompatible, 1, fake.Reply{Events: []provider.Event{fake.Done(provider.StopEnd, chat.Usage{Input: 1730})}})
	if _, err := collect(s.reg, limit.Interactive, req); err != nil {
		t.Fatalf("err = %v, want none", err)
	}
}

// Tool definitions are not counted: llama3.2:3b's Ollama template sends
// them only when the last message is the user's, so after a tool result
// Ollama read about 600 tokens of an estimated 3,400 (SPIKE-038,
// TASK-032). Messages cut from the same request are still a truncation.
func TestToolsAreNotATruncation(t *testing.T) {
	schema := `{"type":"object","properties":{"q":{"type":"string","description":"` + strings.Repeat("what to look for ", 150) + `"}}}`
	var tools []provider.ToolDef
	for _, name := range []string{"search", "read", "write", "query", "remember"} {
		tools = append(tools, provider.ToolDef{Name: name, Description: strings.Repeat("Does one thing well. ", 40), Schema: json.RawMessage(schema)})
	}
	call := []chat.Part{{Kind: chat.PartToolCall, ToolCall: &chat.ToolCall{ID: "c1", Name: "search", Args: json.RawMessage(`{"q":"x"}`)}}}
	result := []chat.Part{{Kind: chat.PartToolResult, ToolResult: &chat.ToolResult{CallID: "c1", Text: "Found it."}}}
	short := provider.Request{Model: "p/m1", Tools: tools, Messages: []chat.Message{
		{Role: chat.RoleUser, Parts: []chat.Part{{Kind: chat.PartText, Text: &chat.Text{Text: strings.Repeat("Find the report. ", 100)}}}},
		{Role: chat.RoleAssistant, Parts: call},
		{Role: chat.RoleUser, Parts: result},
	}}
	if n := provider.EstimateTokens(short); n < 3000 {
		t.Fatalf("EstimateTokens = %d, want the tools counted", n)
	}
	s := newSetup(t, provider.KindOllama, 1, fake.Reply{Events: []provider.Event{fake.Done(provider.StopEnd, chat.Usage{Input: 600})}})
	if _, err := collect(s.reg, limit.Interactive, short); err != nil {
		t.Fatalf("err = %v, want none", err)
	}

	long := short
	long.Messages = append([]chat.Message{{Role: chat.RoleUser, Parts: []chat.Part{{Kind: chat.PartText, Text: &chat.Text{Text: strings.Repeat("BTC closed higher today. ", 2000)}}}}}, short.Messages...)
	s = newSetup(t, provider.KindOllama, 1, fake.Reply{Events: []provider.Event{fake.Done(provider.StopEnd, chat.Usage{Input: 4096})}})
	if _, err := collect(s.reg, limit.Interactive, long); kindOf(err) != provider.TooLarge {
		t.Fatalf("err = %v, want too_large", err)
	}
}

func TestBackgroundTakesProviderSlotFirst(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newSetup(t, provider.KindCompatible, 1,
			fake.Reply{Wait: time.Minute, Events: []provider.Event{fake.Done(provider.StopEnd, chat.Usage{Input: 1})}})
		var wg sync.WaitGroup
		for range 3 {
			wg.Go(func() {
				if _, err := collect(s.reg, limit.Background, provider.Request{Model: "p/m1"}); err != nil {
					t.Error(err)
				}
			})
		}
		synctest.Wait()
		if g := s.gate.Stats(); g.InUse != 1 || g.Waiting != 0 {
			t.Errorf("global gate = %+v: calls waiting for their provider must not hold or wait for a global slot", g)
		}
		if p := status(t, s.reg).Calls; p.InUse != 1 || p.Waiting != 2 {
			t.Errorf("provider gate = %+v, want 1 in use and 2 waiting", p)
		}
		// A chat call never waits.
		if _, err := collect(s.reg, limit.Interactive, provider.Request{Model: "p/m1"}); err != nil {
			t.Fatal(err)
		}
		wg.Wait()
	})
}

func TestMissingKey(t *testing.T) {
	s := newSetup(t, provider.KindCompatible, 1)
	s.reg.Apply(config.LLMSettings{Providers: map[string]config.ProviderSettings{"other": {Kind: "openai_compatible", BaseURL: "https://example.test/"}}})
	_, err := collect(s.reg, limit.Interactive, provider.Request{Model: "other/m"})
	if kindOf(err) != provider.BadRequest {
		t.Fatalf("err = %v, want a request error for the missing key", err)
	}
}

func TestFirstEvent(t *testing.T) {
	if got := newSetup(t, provider.KindCompatible, 2).reg.FirstEvent("p"); got != provider.FirstEvent {
		t.Errorf("compatible: %v", got)
	}
	reg := newSetup(t, provider.KindOllama, 2).reg
	if got := reg.FirstEvent("p"); got != provider.FirstEventOllama {
		t.Errorf("ollama: %v", got)
	}
	if got := reg.FirstEvent("gone"); got != provider.FirstEvent {
		t.Errorf("unknown provider: %v", got)
	}
}

func TestCalls(t *testing.T) {
	s := newSetup(t, provider.KindCompatible, 2, fake.Text("one"))
	if got := s.reg.Calls(); got != (limit.GateStats{Size: 4}) {
		t.Errorf("idle: %+v", got)
	}
	seen := false
	for ev, err := range s.reg.Stream(context.Background(), limit.Interactive, provider.Request{Model: "p/m1"}) {
		if err != nil {
			t.Fatal(err)
		}
		if !seen && ev.Kind != provider.EventWait {
			seen = true
			if got := s.reg.Calls(); got.InUse != 1 || got.Size != 4 {
				t.Errorf("streaming: %+v", got)
			}
		}
	}
	if got := s.reg.Calls(); got.InUse != 0 {
		t.Errorf("after: %+v", got)
	}
	if got := provider.NewRegistry(provider.Deps{}).Calls(); got != (limit.GateStats{}) {
		t.Errorf("no gate: %+v", got)
	}
}

// OnSend is called once the call has its slots and the provider's pause
// is over, before the backend gets the request; a call that ends before
// that never calls it (P4-08: an llm step's timeout is held until then).
func TestOnSend(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newSetup(t, provider.KindCompatible, 1,
			fake.Fail(&provider.Error{Kind: provider.RateLimited, Status: 429, RetryAfter: 30 * time.Second}), fake.Text("ok"))
		if _, err := collect(s.reg, limit.Background, provider.Request{Model: "default"}); kindOf(err) != provider.RateLimited {
			t.Fatalf("first call: %v", err)
		}
		start := time.Now()
		var sentAt time.Time
		sends, before := 0, -1
		req := provider.Request{Model: "default", OnSend: func() {
			sends++
			sentAt = time.Now()
			before = len(s.fp.Calls())
		}}
		if _, err := collect(s.reg, limit.Background, req); err != nil {
			t.Fatal(err)
		}
		if sends != 1 || sentAt.Sub(start) < 30*time.Second || before != 1 {
			t.Errorf("OnSend: %d calls, %s after the start, with %d requests sent before it", sends, sentAt.Sub(start), before)
		}
		called := false
		if _, err := collect(s.reg, limit.Background, provider.Request{Model: "nope", OnSend: func() { called = true }}); err == nil || called {
			t.Errorf("an unknown model: %v, OnSend called %v", err, called)
		}
	})
}

// OnSend isn't called for a call whose ctx ends while it waits for a
// slot, and is called once for a request sent again without its schema.
func TestOnSendCancelAndSchemaDrop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newSetup(t, provider.KindCompatible, 1, fake.Text("ok"))
		var releases []func()
		for range 4 { // every global slot
			release, err := s.gate.Acquire(context.Background(), limit.Interactive)
			if err != nil {
				t.Fatal(err)
			}
			releases = append(releases, release)
		}
		ctx, cancel := context.WithCancel(context.Background())
		called := false
		done := make(chan error)
		go func() {
			var err error
			for _, err = range s.reg.Stream(ctx, limit.Background, provider.Request{Model: "default", OnSend: func() { called = true }}) {
				if err != nil {
					break
				}
			}
			done <- err
		}()
		synctest.Wait()
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) || called || len(s.fp.Calls()) != 0 {
			t.Errorf("cancelled while waiting: %v, OnSend called %v, %d calls", err, called, len(s.fp.Calls()))
		}
		for _, release := range releases {
			release()
		}
	})
	synctest.Test(t, func(t *testing.T) {
		s := newSetup(t, provider.KindCompatible, 1,
			fake.Fail(&provider.Error{Kind: provider.BadRequest, Status: 400, Message: "response_format is not supported"}), fake.Text("ok"))
		sends := 0
		req := provider.Request{Model: "default", Schema: json.RawMessage(`{"type":"object"}`), OnSend: func() { sends++ }}
		if _, err := collect(s.reg, limit.Background, req); err != nil {
			t.Fatal(err)
		}
		if calls := s.fp.Calls(); len(calls) != 2 || calls[1].Schema != nil || sends != 1 {
			t.Errorf("%d calls, OnSend %d times", len(calls), sends)
		}
	})
}

// OutputLimit is what the provider reported when the catalog doesn't know
// the model; 0 when nothing is known.
func TestOutputLimit(t *testing.T) {
	s := newSetup(t, provider.KindCompatible, 1)
	if n := s.reg.OutputLimit("p", "m1"); n != 0 {
		t.Errorf("before the list: %d", n)
	}
	s.fp.Listed = []provider.ModelInfo{{ID: "m1", Output: 3000}}
	if _, err := s.reg.Models(context.Background(), "p"); err != nil {
		t.Fatal(err)
	}
	if n := s.reg.OutputLimit("p", "m1"); n != 3000 {
		t.Errorf("reported: %d", n)
	}
	if s.reg.OutputLimit("p", "m2") != 0 || s.reg.OutputLimit("q", "m1") != 0 {
		t.Error("an unknown model or provider has a limit")
	}
}
