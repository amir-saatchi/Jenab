package provider_test

import (
	"context"
	"errors"
	"iter"
	"math"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/config"
	"github.com/amir-saatchi/jenab/internal/limit"
	"github.com/amir-saatchi/jenab/internal/provider"
	"github.com/amir-saatchi/jenab/internal/provider/fake"
)

// deltas is n text deltas, one every wait.
func deltas(n int) []provider.Event {
	evs := make([]provider.Event, n)
	for i := range evs {
		evs[i] = provider.Event{Kind: provider.EventDelta, PartKind: chat.PartText, Text: "x"}
	}
	return evs
}

// endless is a stream that sends an event every wait and never ends, as
// qwen4's schema-agent requests did (TASK-089).
func endless(wait time.Duration, ev provider.Event) fake.Reply {
	evs := make([]provider.Event, 10000)
	for i := range evs {
		evs[i] = ev
	}
	return fake.Reply{Wait: wait, Events: evs, Hang: true}
}

// TestAnswerTimeLimit: a stream whose events keep coming within Between
// but never ends is cut MaxAnswer after its first event, with an error of
// kind transport that is not retryable (TASK-089).
func TestAnswerTimeLimit(t *testing.T) {
	tests := []struct {
		name string
		ev   provider.Event
	}{
		{"text deltas", provider.Event{Kind: provider.EventDelta, PartKind: chat.PartText, Text: "x"}},
		{"thinking deltas", provider.Event{Kind: provider.EventDelta, PartKind: chat.PartThinking, Text: "x"}},
		{"tool-call heartbeats", provider.Event{Kind: provider.EventAlive}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				const wait = 45 * time.Second // no event lands on the cut
				s := newSetup(t, provider.KindCompatible, 1, endless(wait, tt.ev))
				start := time.Now()
				_, err := collect(s.reg, limit.Interactive, provider.Request{Model: "p/m1"})
				if d, want := time.Since(start), wait+provider.MaxAnswer; d != want {
					t.Errorf("cut after %s, want %s", d, want)
				}
				checkTooLong(t, err)
				if !strings.Contains(err.Error(), "still streaming after 20m0s") {
					t.Errorf("err = %v, want the limit in it", err)
				}
				if st := status(t, s.reg); !strings.Contains(st.LastProblem, "still streaming") {
					t.Errorf("LastProblem = %q", st.LastProblem)
				}
			})
		})
	}
}

func checkTooLong(t *testing.T, err error) {
	t.Helper()
	var pe *provider.Error
	if !errors.As(err, &pe) || pe.Kind != provider.Transport {
		t.Fatalf("err = %v, want a transport error", err)
	}
	if !provider.TooLong(err) || pe.Retryable() {
		t.Fatalf("err = %v: TooLong %v, Retryable %v; want true, false", err, provider.TooLong(err), pe.Retryable())
	}
	if strings.Contains(err.Error(), "stalled") {
		t.Errorf("err = %v, not a stall", err)
	}
}

// TestAnswerTimeLimitSetting: llm.answer_max_minutes sets the limit, and a
// change applies to the next request.
func TestAnswerTimeLimitSetting(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const wait = 45 * time.Second
		s := newSetup(t, provider.KindCompatible, 1, endless(wait, provider.Event{Kind: provider.EventAlive}))
		set := config.LLMSettings{
			MaxParallelCalls:         4,
			ProviderMaxParallelCalls: map[string]int{"p": 1},
			AnswerMaxMinutes:         5,
			Providers: map[string]config.ProviderSettings{
				"p": {Kind: string(provider.KindCompatible), BaseURL: "https://example.test/v1/", Models: []config.ModelSettings{{ID: "m1", Context: 32000}}},
			},
		}
		s.reg.Apply(set)
		start := time.Now()
		_, err := collect(s.reg, limit.Interactive, provider.Request{Model: "p/m1"})
		if d, want := time.Since(start), wait+5*time.Minute; d != want {
			t.Errorf("cut after %s, want %s", d, want)
		}
		checkTooLong(t, err)
		if !strings.Contains(err.Error(), "after 5m0s") {
			t.Errorf("err = %v, want the set limit in it", err)
		}
	})
}

// TestLongAnswerUnderTheLimit: an answer that streams for just under the
// limit is complete.
func TestLongAnswerUnderTheLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// 22 deltas, the part and the done event, 50 s apart: the first
		// at 50 s, the done event 23 × 50 s = 19m10s later.
		evs := append(deltas(22), fake.Text("x").Events[1:]...)
		s := newSetup(t, provider.KindCompatible, 1, fake.Reply{Wait: 50 * time.Second, Events: evs})
		start := time.Now()
		got, err := collect(s.reg, limit.Interactive, provider.Request{Model: "p/m1"})
		if err != nil {
			t.Fatalf("err = %v after %s", err, time.Since(start))
		}
		if last := got[len(got)-1]; last.Kind != provider.EventDone {
			t.Fatalf("last event = %+v", last)
		}
		if d, want := time.Since(start)-50*time.Second, 23*50*time.Second; d != want {
			t.Fatalf("the answer took %s, want %s", d, want)
		}
	})
}

// TestFirstEventWaitIsNotAnswerTime: the limit starts at the first event,
// so a local Ollama's queue (FirstEventOllama) doesn't use it up.
func TestFirstEventWaitIsNotAnswerTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// The first event after 9 minutes, then 19 more 59 s apart and the
		// done event: 19m40s of answer, 28m40s in all.
		evs := append(deltas(19), fake.Text("x").Events[1:]...)
		s := newSetup(t, provider.KindOllama, 1, fake.Reply{First: 9 * time.Minute, Wait: 59 * time.Second, Events: evs})
		start := time.Now()
		if _, err := collect(s.reg, limit.Interactive, provider.Request{Model: "p/m1"}); err != nil {
			t.Fatalf("err = %v after %s", err, time.Since(start))
		}
		if d, want := time.Since(start), 9*time.Minute+20*59*time.Second; d != want {
			t.Fatalf("took %s, want %s", d, want)
		}
	})
}

// TestSlowCallerUsesNoAnswerTime: time the caller spends on events is not
// the provider's, so it never cuts an answer. The events take a second
// each, so a watchdog with no time left would fire before the next one.
func TestSlowCallerUsesNoAnswerTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newSetup(t, provider.KindCompatible, 1, fake.Reply{Wait: time.Second, Events: fake.Text("hi").Events})
		var err error
		for _, e := range s.reg.Stream(context.Background(), limit.Interactive, provider.Request{Model: "p/m1"}) {
			if e != nil {
				err = e
			}
			time.Sleep(provider.MaxAnswer) // e.g. a disk that hangs
		}
		if err != nil {
			t.Fatal(err)
		}
	})
}

// lateEvent is a backend that sends an event at once and another one
// late, whatever happens to the request meanwhile, and then ends when the
// request is cancelled: an event the network had already delivered when
// the watchdog fired.
type lateEvent struct{ late time.Duration }

func (b lateEvent) Stream(ctx context.Context, _ provider.Request) iter.Seq2[provider.Event, error] {
	return func(yield func(provider.Event, error) bool) {
		if !yield(provider.Event{Kind: provider.EventAlive}, nil) {
			return
		}
		time.Sleep(b.late)
		if !yield(provider.Event{Kind: provider.EventAlive}, nil) {
			return
		}
		<-ctx.Done()
		yield(provider.Event{}, provider.TransportError("late", "cancelled", ctx.Err()))
	}
}

func (lateEvent) Models(context.Context) ([]provider.ModelInfo, error) { return nil, nil }

// TestStallNearTheLimit: an event that arrives just as the stall timer
// has fired doesn't turn the stall into a cut, though less than Between is
// left of the answer's time by then. A stall is retried, a cut is not.
func TestStallNearTheLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		reg := provider.NewRegistry(provider.Deps{
			Settings: config.LLMSettings{
				MaxParallelCalls: 4,
				AnswerMaxMinutes: 2, // 59 s are left when the late event comes
				Providers: map[string]config.ProviderSettings{
					"p": {Kind: string(provider.KindOllama), BaseURL: "http://localhost:11434"},
				},
			},
			Backends: map[provider.Kind]provider.Factory{
				provider.KindOllama: func(provider.Connection) (provider.Provider, error) {
					return lateEvent{provider.Between + time.Second}, nil
				},
			},
		})
		evs, err := collect(reg, limit.Interactive, provider.Request{Model: "p/m1"})
		if len(evs) != 2 {
			t.Fatalf("got %d events, want both", len(evs))
		}
		var pe *provider.Error
		if !errors.As(err, &pe) || provider.TooLong(err) || !pe.Retryable() {
			t.Fatalf("err = %v, want a stall, which is retryable", err)
		}
		if !strings.Contains(err.Error(), "stalled: no event for 1m0s") {
			t.Errorf("err = %v", err)
		}
	})
}

// TestAnswerMaxHuge: a huge setting, meant as no limit, is held to
// config.MaxAnswerMinutes. It used to overflow and cut every answer right
// after its first event.
func TestAnswerMaxHuge(t *testing.T) {
	for _, minutes := range []int{config.MaxAnswerMinutes + 1, 200_000_000, math.MaxInt} {
		synctest.Test(t, func(t *testing.T) {
			const wait = 45 * time.Second
			s := newSetup(t, provider.KindCompatible, 1, endless(wait, provider.Event{Kind: provider.EventAlive}))
			s.reg.Apply(config.LLMSettings{
				MaxParallelCalls: 4,
				AnswerMaxMinutes: minutes,
				Providers: map[string]config.ProviderSettings{
					"p": {Kind: string(provider.KindCompatible), BaseURL: "https://example.test/v1/"},
				},
			})
			start := time.Now()
			_, err := collect(s.reg, limit.Interactive, provider.Request{Model: "p/m1"})
			if d, want := time.Since(start), wait+config.MaxAnswerMinutes*time.Minute; d != want {
				t.Errorf("%d minutes: cut after %s, want %s", minutes, d, want)
			}
			checkTooLong(t, err)
		})
	}
}

// The app's default setting is MaxAnswer, which a Registry without the
// setting uses.
func TestAnswerMaxDefault(t *testing.T) {
	if d := time.Duration(config.Defaults().LLM.AnswerMaxMinutes) * time.Minute; d != provider.MaxAnswer {
		t.Errorf("llm.answer_max_minutes defaults to %s, MaxAnswer is %s", d, provider.MaxAnswer)
	}
}
