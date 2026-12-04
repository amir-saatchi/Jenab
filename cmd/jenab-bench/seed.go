package main

import (
	"context"
	"database/sql"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"time"

	"go.yaml.in/yaml/v4"

	"github.com/amir-saatchi/jenab/internal/appinfo"
	"github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/config"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/limit"
	"github.com/amir-saatchi/jenab/internal/pagespeed"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/store"
)

// Chats the seed makes, by title.
const (
	historyChat = "History 200" // 200 messages, for N-02 and N-01
	busyChat    = "Busy"        // the second busy chat of N-54
	otherChats  = 8             // "Call 1" to "Call 8": the 8 other calls of N-54
)

// home is a fresh user folder for the app: LOCALAPPDATA, APPDATA,
// USERPROFILE and the temp folder point into it, so the app has its own
// settings and projects, and never sees the user's.
type home struct {
	dir    string
	gemini string // a Gemini model the settings connect (-gemini), or ""
	// devTools turns the developer tools on (-dev-tools).
	devTools bool
	// surface is what the window draws while a page is docked
	// (JENAB_BENCH_SURFACE): "page" for the page screen alone, or "" for
	// the shell.
	surface string
}

func (h home) env() []string {
	return []string{
		"LOCALAPPDATA=" + filepath.Join(h.dir, "local"),
		"USERPROFILE=" + filepath.Join(h.dir, "user"),
		"APPDATA=" + filepath.Join(h.dir, "roaming"),
		"TEMP=" + filepath.Join(h.dir, "temp"),
		"TMP=" + filepath.Join(h.dir, "temp"),
		"JENAB_BENCH_SURFACE=" + h.surface,
	}
}

func (h home) paths() config.Paths {
	root := filepath.Join(h.dir, "local", appinfo.Name)
	return config.Paths{Root: root, Settings: filepath.Join(root, "config.yaml"), Registry: filepath.Join(root, "registry.db"),
		Logs: filepath.Join(root, "logs")}.WithDataFolder(filepath.Join(h.dir, "user", appinfo.Name))
}

// writeSettings connects the fake model as a local Ollama and makes it the
// default and fast model. Background calls to it may run 8 at a time.
func (h home) writeSettings(modelURL string) error {
	p := h.paths()
	if err := os.MkdirAll(p.Root, 0o755); err != nil {
		return err
	}
	providers := map[string]any{"bench": map[string]any{"kind": "ollama", "base_url": modelURL,
		"models": []map[string]any{{"id": modelName, "context": 262144}}}}
	models := map[string]string{"default": "bench/" + modelName, "fast": "bench/" + modelName}
	if h.gemini != "" {
		providers["gemini"] = map[string]any{"kind": "gemini", "models": []map[string]any{{"id": h.gemini}}}
		models["default"] = "gemini/" + h.gemini
	}
	s := map[string]any{
		"llm": map[string]any{
			"providers":                   providers,
			"models":                      models,
			"provider_max_parallel_calls": map[string]int{"bench": 8},
		},
	}
	if h.devTools {
		s["dev_tools"] = true
	}
	b, err := yaml.Marshal(s)
	if err != nil {
		return err
	}
	return os.WriteFile(p.Settings, b, 0o644)
}

// seed makes the project "Bench" with its chats, before the app starts.
// kind is what the 200-message chat holds (historyKinds). withPage adds
// the page-speed page and its data (internal/pagespeed). data, when not
// "", is SQL run on the project's database first, as a fixture.
func (h home) seed(ctx context.Context, kind string, withSamples, withPage bool, data string) error {
	p := h.paths()
	if err := os.MkdirAll(p.Root, 0o755); err != nil {
		return err
	}
	reg, err := store.OpenRegistry(ctx, p.Registry)
	if err != nil {
		return err
	}
	defer reg.Close()
	pm := project.NewManager(project.Deps{Paths: p, Registry: reg})
	defer pm.CloseAll(context.WithoutCancel(ctx))
	pid, err := pm.Create(ctx, "Bench")
	if err != nil {
		return err
	}
	pr, err := pm.Open(ctx, pid)
	if err != nil {
		return err
	}
	defer pr.Release()
	if data != "" {
		_, err := store.Do(ctx, pr.DB.DB, limit.Interactive, func(tx *sql.Tx) (sql.Result, error) { return tx.ExecContext(ctx, data) })
		if err != nil {
			return fmt.Errorf("the data: %w", err)
		}
	}
	if withPage {
		if err := pagespeed.Fill(ctx, pr.DB.DB); err != nil {
			return fmt.Errorf("the page: %w", err)
		}
	}
	titles := []string{busyChat}
	for i := range otherChats {
		titles = append(titles, fmt.Sprint("Call ", i+1))
	}
	for _, t := range titles {
		if _, err := pr.Chats.CreateChat(ctx, id.SourceUser, chat.Chat{Title: t}); err != nil {
			return err
		}
	}
	if withSamples {
		for i, text := range samples {
			ch, err := pr.Chats.CreateChat(ctx, id.SourceUser, chat.Chat{Title: sampleTitle(i)})
			if err != nil {
				return err
			}
			at := time.Now().Add(-time.Hour)
			for _, m := range []chat.Message{
				{Chat: ch.ID, Turn: 1, Role: chat.RoleUser, CreatedAt: at, Parts: []chat.Part{{Kind: chat.PartText, Text: &chat.Text{Text: sampleTitle(i)}}}},
				{Chat: ch.ID, Turn: 1, Role: chat.RoleAssistant, Model: "bench/" + modelName, CreatedAt: at.Add(time.Second), Parts: []chat.Part{{Kind: chat.PartText, Text: &chat.Text{Text: text}}}},
			} {
				if _, _, err := pr.Chats.AppendMessage(ctx, m); err != nil {
					return fmt.Errorf("%s: %w", sampleTitle(i), err)
				}
			}
		}
	}
	// The history chat last, so it is the newest.
	ch, err := pr.Chats.CreateChat(ctx, id.SourceUser, chat.Chat{Title: historyChat})
	if err != nil {
		return err
	}
	r := rand.New(rand.NewPCG(7, 7))
	at := time.Now().Add(-200 * time.Minute)
	for i := range 200 {
		role := chat.RoleUser
		m := chat.Message{Chat: ch.ID, Turn: i/2 + 1, Role: role, CreatedAt: at.Add(time.Duration(i) * time.Minute),
			Parts: []chat.Part{{Kind: chat.PartText, Text: &chat.Text{Text: historyMessage(r, i, kind)}}}}
		if i%2 == 1 {
			m.Role, m.Model = chat.RoleAssistant, "bench/"+modelName
		}
		if _, _, err := pr.Chats.AppendMessage(ctx, m); err != nil {
			return fmt.Errorf("message %d: %w", i, err)
		}
	}
	return nil
}
