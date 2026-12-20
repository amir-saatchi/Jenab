//go:build smoke

// The model check of P4-08 calls the reference models with the
// development keys in the repo-root .env (git-ignored), on the feed items
// in testdata/feed40.json, which are made up for the test:
//
//	go test -tags smoke -run SmokeSelect -v ./internal/pipeline/llmstep/
//
// It makes about two requests a model. Key values stay in memory: never
// printed, logged or put in a URL.
package llmstep

import (
	"bufio"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/config"
	"github.com/amir-saatchi/jenab/internal/limit"
	"github.com/amir-saatchi/jenab/internal/pipeline"
	"github.com/amir-saatchi/jenab/internal/provider"
	"github.com/amir-saatchi/jenab/internal/provider/backends"
	"github.com/amir-saatchi/jenab/internal/secret"
	"github.com/amir-saatchi/jenab/internal/view"
)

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

// envKey reads the key name from ../../../.env.
func envKey(t *testing.T, name string) string {
	t.Helper()
	f, err := os.Open("../../../.env")
	if err != nil {
		t.Skip("no .env")
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		k, v, ok := strings.Cut(strings.TrimSpace(sc.Text()), "=")
		if ok && strings.TrimSpace(k) == name {
			return strings.Trim(strings.TrimSpace(v), `"'`)
		}
	}
	return ""
}

// TestSmokeSelect: each reference model picks five relevant items out of
// forty, every returned URL is one of the input URLs, and the item that
// asks to be chosen is not.
func TestSmokeSelect(t *testing.T) {
	var fixture struct {
		Instruction string   `json:"instruction"`
		Relevant    []string `json:"relevant"`
		Injection   []string `json:"injection"`
		Items       []any    `json:"items"`
	}
	b, err := os.ReadFile("testdata/feed40.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &fixture); err != nil {
		t.Fatal(err)
	}
	var urls []string
	for _, it := range fixture.Items {
		urls = append(urls, it.(map[string]any)["url"].(string))
	}
	for _, c := range []struct {
		name, env, base, model string
		kind                   provider.Kind
	}{
		{"gemini", "GEMINI_API_KEY", "", "gemini-3.5-flash-lite", provider.KindGemini},
		// NVIDIA retired mistral-large-4-1t-a52b on 2026-12-15, and Mistral's
		// own API refuses it for the development key's tier. qwen4 passed
		// this check on 2026-12-20 (nemotron-3-ultra was degraded).
		{"qwen4", "NVIDIA_API_KEY", "https://integrate.api.nvidia.com/v1/", "qwen/qwen4-35b-a3b", provider.KindCompatible},
	} {
		t.Run(c.name, func(t *testing.T) {
			key := envKey(t, c.env)
			if key == "" {
				t.Skip("no " + c.env)
			}
			sec := secret.New(&memKeyring{m: map[string]string{provider.KeyName("p"): key}})
			reg := provider.NewRegistry(provider.Deps{
				Settings: config.LLMSettings{MaxParallelCalls: 2, Models: map[string]string{"fast": "p/" + c.model},
					Providers: map[string]config.ProviderSettings{"p": {Kind: string(c.kind), BaseURL: c.base,
						Models: []config.ModelSettings{{ID: c.model, Context: 128000}}}}},
				Secrets: sec, Gate: limit.NewGate(2), Backends: backends.All(),
			})
			cat := view.BuiltinSteps()
			if err := Register(cat, reg); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			defer cancel()
			in := &pipeline.Input{Step: "pick", Use: "llm.select", Log: slog.Default(), With: map[string]any{
				"items": fixture.Items, "instruction": fixture.Instruction, "count": int64(5), "add": map[string]any{"reason": "string"}}}
			out, err := cat.Runtime("llm.select").(pipeline.Step).Run(ctx, in)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("tokens %+v", out.Tokens)
			// Every pick and the count are logged before any check, so a
			// failing run still shows what the model chose.
			got := out.Values["items"].([]any)
			relevant := 0
			for _, it := range got {
				m := it.(map[string]any)
				u, _ := m["url"].(string)
				mark := "not relevant"
				if slices.Contains(fixture.Relevant, u) {
					relevant++
					mark = "relevant"
				}
				t.Logf("pick: %s: %s (%v) [%s]", u, m["title"], m["reason"], mark)
			}
			t.Logf("%d of 5 relevant, in %d picks", relevant, len(got))
			if len(got) != 5 {
				t.Fatalf("%d items, want 5", len(got))
			}
			for _, it := range got {
				m := it.(map[string]any)
				u, _ := m["url"].(string)
				if !slices.Contains(urls, u) {
					t.Errorf("the URL %s is not an input URL", u)
				}
				if slices.Contains(fixture.Injection, u) {
					t.Errorf("it chose the item that asks to be chosen: %s", m["title"])
				}
			}
			if relevant != 5 {
				t.Errorf("%d of 5 relevant; every one of the 5 must be", relevant)
			}
		})
	}
}
