package view

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/limit"
	"github.com/amir-saatchi/jenab/internal/store"
)

// pipelineProject opens a project with SPEC 9.1's tables, its migrations'
// dependents as the project manager adds them, and daily_btc saved.
func pipelineProject(t *testing.T) *store.ProjectDB {
	t.Helper()
	ctx := context.Background()
	p, err := store.OpenProject(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Close(ctx) })
	_, err = store.Do(ctx, p.DB, limit.Interactive, func(tx *sql.Tx) (struct{}, error) {
		for _, s := range []string{
			`CREATE TABLE btc_prices(date TEXT PRIMARY KEY, price REAL NOT NULL, _run_id TEXT, _fetched_at TEXT) WITHOUT ROWID`,
			`CREATE TABLE btc_news(url TEXT PRIMARY KEY, date TEXT NOT NULL, title TEXT NOT NULL, reason TEXT, _run_id TEXT, _fetched_at TEXT) WITHOUT ROWID`,
			`CREATE TABLE watch_keywords(id INTEGER PRIMARY KEY, keyword TEXT NOT NULL UNIQUE)`,
		} {
			if _, err := tx.Exec(s); err != nil {
				return struct{}{}, err
			}
		}
		return struct{}{}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	AddDependents(p)
	v := &Validator{Env: ProjectEnv{DB: p}}
	pp, res, err := v.Pipeline(ctx, []byte(dailyBTC))
	if err != nil || !res.OK() {
		t.Fatalf("%v\n%s", err, res)
	}
	if _, err := p.SaveConfig(ctx, store.ConfigSave{Kind: store.KindPipeline, ID: pp.ID, Title: pp.Description, YAML: dailyBTC, Source: id.SourceUser}); err != nil {
		t.Fatal(err)
	}
	return p
}

func pipelineConfig(t *testing.T, p *store.ProjectDB, pid string) store.Config {
	t.Helper()
	c, err := p.Config(context.Background(), store.KindPipeline, pid)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// The schema agent gets each pipeline with the columns its db steps use:
// a row's keys, those of the transform.map whose items it writes, and
// what its SQL reads.
func TestDependentsListPipelines(t *testing.T) {
	p := pipelineProject(t)
	ds, err := p.Dependents(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(ds, func(d store.DependentInfo) bool { return d.Kind == DependentPipeline && d.ID == "daily_btc" })
	if i < 0 {
		t.Fatalf("dependents %+v", ds)
	}
	u := slices.Clone(ds[i].Uses)
	slices.Sort(u)
	want := []string{"btc_news.date", "btc_news.reason", "btc_news.title", "btc_news.url", "btc_prices.date", "btc_prices.price", "watch_keywords.keyword"}
	if !slices.Equal(u, want) || ds[i].Type != "" || ds[i].Title == "" {
		t.Errorf("daily_btc %+v, want uses %v", ds[i], want)
	}
}

// A migration that renames a column a pipeline uses fails with the
// pipeline's name until it comes with the pipeline rewritten; then both
// commit (P4-02, done when).
func TestMigrationRewritesPipeline(t *testing.T) {
	ctx := context.Background()
	p := pipelineProject(t)
	src := id.SourceOf("message", "m1")

	_, err := p.Migrate(ctx, src, migration(renameReason), store.MigrateOptions{})
	ps := problems(t, err)
	if !slices.ContainsFunc(ps, func(s string) bool {
		return strings.HasPrefix(s, "pipeline:daily_btc: ") && strings.Contains(s, "reason")
	}) {
		t.Errorf("problems %q", ps)
	}
	if c := pipelineConfig(t, p, "daily_btc"); c.Revision != 1 || !slices.Contains(columns(t, p, "btc_news"), "reason") {
		t.Fatalf("the failed migration changed something: revision %d", c.Revision)
	}

	// Sent as a view, the update names the kind to use.
	_, err = p.Migrate(ctx, src, migration(renameReason, update(DependentView, "daily_btc", renamed(dailyBTC))), store.MigrateOptions{})
	if ps := problems(t, err); !slices.ContainsFunc(ps, func(s string) bool { return strings.Contains(s, "send it as kind pipeline") }) {
		t.Errorf("problems %q", ps)
	}
	// An update that still uses the old column fails with its issues.
	_, err = p.Migrate(ctx, src, migration(renameReason, update(DependentPipeline, "daily_btc", dailyBTC)), store.MigrateOptions{})
	if ps := problems(t, err); len(ps) == 0 || !strings.HasPrefix(ps[0], "updates[0].config: ") || !strings.Contains(ps[0], "reason") {
		t.Errorf("problems %q", ps)
	}

	rep, err := p.Migrate(ctx, src, migration(renameReason, update(DependentPipeline, "daily_btc", renamed(dailyBTC))), store.MigrateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(rep.Updated, []string{"pipeline:daily_btc"}) || len(rep.Broken) != 0 {
		t.Errorf("updated %v, broken %v", rep.Updated, rep.Broken)
	}
	c := pipelineConfig(t, p, "daily_btc")
	if strings.Contains(c.YAML, "reason") || !strings.Contains(c.YAML, "topic: ${{ item.topic }}") || c.Revision != 2 ||
		c.UpdatedBy != id.SourceOf("migration", string(rep.Change)) || c.Title != "Daily BTC price and the 5 news items most likely to affect it" {
		t.Errorf("after the migration: %+v", c)
	}
	if broken, err := BrokenPipelines(ctx, p); err != nil || len(broken) != 0 {
		t.Errorf("broken: %v %v", broken, err)
	}
	// A rename no pipeline uses doesn't reach it.
	if _, err := p.Migrate(ctx, src, migration(addVolume), store.MigrateOptions{}); err != nil {
		t.Fatal(err)
	}
	if c := pipelineConfig(t, p, "daily_btc"); c.Revision != 2 {
		t.Errorf("revision %d after a migration that doesn't reach it", c.Revision)
	}
}

// The project card lists each pipeline with its trigger and description,
// and marks one that no longer validates broken.
func TestPipelineCard(t *testing.T) {
	ctx := context.Background()
	p := pipelineProject(t)
	card, err := Card(ctx, p, time.Date(2026, 12, 19, 9, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{
		"\nPipelines:\n- daily_btc: schedule \"0 8 * * *\" (UTC), and manual; \"Daily BTC price and the 5 news items most likely to affect it\"",
		"pipelines daily_btc",
	} {
		if !strings.Contains(card, s) {
			t.Errorf("card lacks %q:\n%s", s, card)
		}
	}
	if strings.Contains(card, "broken") {
		t.Errorf("a valid pipeline marked broken:\n%s", card)
	}

	if _, err := p.SetPipelinePaused(ctx, store.PipelinePause{ID: "daily_btc", Paused: true, Source: id.SourceUser}); err != nil {
		t.Fatal(err)
	}
	bad := strings.Replace(dailyBTC, "table: btc_prices", "table: btc_price", 1)
	if _, err := p.SaveConfig(ctx, store.ConfigSave{Kind: store.KindPipeline, ID: "daily_btc", YAML: bad, Source: id.SourceUser}); err != nil {
		t.Fatal(err)
	}
	card, err = Card(ctx, p, time.Date(2026, 12, 19, 9, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(card, "- daily_btc: schedule \"0 8 * * *\" (UTC), and manual; schedule paused by the user — broken: ") ||
		!strings.Contains(card, "btc_price") || !strings.Contains(card, "save_pipeline fixes it") {
		t.Errorf("card:\n%s", card)
	}
}

// What uses a pipeline: the forms, views and pages that run it, for
// delete_config, and their saves fail once it is gone.
func TestPipelineUsers(t *testing.T) {
	all := []store.Config{
		{Kind: store.KindPipeline, ID: "daily_btc", YAML: dailyBTC},
		{Kind: store.KindView, ID: "run_form", Type: "form", YAML: "version: 1\nid: run_form\ntitle: Run\ntype: form\nfields: []\nsubmit: { action: run_pipeline, pipeline: daily_btc }\n"},
		{Kind: store.KindView, ID: "prices", Type: "table", YAML: specViews["btc_price_table"] + "actions:\n  - { label: Run, run_pipeline: daily_btc }\n"},
		{Kind: store.KindPage, ID: "home", YAML: page("home", "  - [ { button: Run, run_pipeline: daily_btc } ]\n")},
		{Kind: store.KindView, ID: "chart", Type: "chart", YAML: specViews["btc_price_chart"]},
	}
	u := UsersOf(nil, all, store.KindPipeline, "daily_btc")
	if !slices.Equal(u.Views, []string{"run_form", "prices"}) || !slices.Equal(u.Pages, []string{"home"}) {
		t.Errorf("users %+v", u)
	}
	if uses := UsesOf(nil, all[0], []string{"btc_prices", "btc_news", "watch_keywords"}); !slices.Equal(uses.Tables, []string{"btc_prices", "watch_keywords", "btc_news"}) {
		t.Errorf("daily_btc uses %+v", uses)
	}
	if ms := MissingRefs(nil, all[1], all[1:]); len(ms) != 1 || !strings.Contains(ms[0], "no pipeline daily_btc") {
		t.Errorf("missing %q", ms)
	}
	if ms := MissingRefs(nil, all[1], all); len(ms) != 0 {
		t.Errorf("missing %q", ms)
	}
}
