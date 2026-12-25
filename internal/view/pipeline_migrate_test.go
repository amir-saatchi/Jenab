package view

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/chat"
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

// A migration asks for no hosts, so an update can't bring in one that is
// neither in the pipeline nor approved.
func TestMigrationBringsNoHost(t *testing.T) {
	ctx := context.Background()
	p := pipelineProject(t)
	src := id.SourceOf("message", "m1")
	yaml := strings.Replace(renamed(dailyBTC), "steps:\n", "steps:\n  - {id: extra, use: http.get, with: {url: \"https://new.example/x\"}}\n", 1)
	up := migration(renameReason, update(DependentPipeline, "daily_btc", yaml))
	_, err := p.Migrate(ctx, src, up, store.MigrateOptions{})
	if ps := problems(t, err); len(ps) != 1 || !strings.Contains(ps[0], "would call new.example, not approved") || !strings.Contains(ps[0], "save_pipeline") {
		t.Errorf("problems %q", ps)
	}
	if c := pipelineConfig(t, p, "daily_btc"); c.Revision != 1 || !slices.Contains(columns(t, p, "btc_news"), "reason") {
		t.Fatalf("the refused migration changed something: revision %d", c.Revision)
	}
	if err := p.RecordApproval(ctx, store.Approval{ID: "a1", Kind: "host", Target: "new.example", Answer: chat.GrantAlways, Source: id.SourceUser}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Migrate(ctx, src, up, store.MigrateOptions{}); err != nil {
		t.Error(err)
	}
}

// Nor can it make a pipeline take websites from its data, unless the user
// allowed that before. One that does so already can change, but once
// outside data was read only to a text the user was asked for (6.7).
func TestMigrationBringsNoDataHosts(t *testing.T) {
	ctx := context.Background()
	fetch := func(url string) string {
		return strings.Replace(pl("  u: { type: string }\n", "  - { id: g, use: http.get, with: { url: \""+url+"\" } }\n"), "id: p\n", "id: fetch\n", 1)
	}
	const open, fixed = "${{ inputs.u }}", "https://b.example/${{ inputs.u }}"
	const starts, changes = "would open websites it finds in its data, not approved", "a migration can't change it once outside data was read"
	always, denied := []chat.Grant{chat.GrantAlways}, []chat.Grant{chat.GrantAlways, chat.GrantDeny}
	for _, c := range []struct {
		name, from, to string
		answers        []chat.Grant
		// What is wrong in a turn that read no outside data, and in one that
		// did, which a caller that says nothing counts as.
		trusted, outside string
	}{
		{"never asked", fixed, open, nil, starts, starts},
		{"denied", fixed, open, denied, starts, starts},
		{"approved", fixed, open, always, "", changes},
		{"approved, changed", open, open + "?x=1", always, "", changes},
		{"approved, the same text", open, open, always, "", ""},
		{"from before the rule", open, open + "?x=1", nil, "", changes},
		{"from before the rule, the same text", open, open, nil, "", ""},
		{"had them, denied", open, open + "?x=1", denied, "", changes},
		{"stops", open, fixed, nil, "", ""},
	} {
		for _, trusted := range []bool{true, false} {
			for _, try := range []bool{true, false} {
				t.Run(fmt.Sprintf("%s, trusted %v, try %v", c.name, trusted, try), func(t *testing.T) {
					p := pipelineProject(t)
					save(t, p, store.KindPipeline, "fetch", "", fetch(c.from))
					answer(t, p, "b.example", chat.GrantAlways)
					for _, g := range c.answers {
						answerFor(t, p, chat.DataHosts, "fetch", g)
					}
					_, err := p.Migrate(ctx, id.SourceOf("message", "m1"), migration(renameReason, update(DependentPipeline, "daily_btc", renamed(dailyBTC)), update(DependentPipeline, "fetch", fetch(c.to))),
						store.MigrateOptions{Try: try, Trusted: trusted})
					want, rev := c.outside, 1
					if trusted {
						want = c.trusted
					}
					if want == "" && !try {
						rev = 2
					}
					if want == "" && err != nil {
						t.Error(err)
					}
					if want != "" {
						if ps := problems(t, err); len(ps) != 1 || !strings.HasPrefix(ps[0], "updates[1].config: the pipeline ") || !strings.Contains(ps[0], want) || !strings.Contains(ps[0], "save_pipeline") {
							t.Errorf("problems %q", ps)
						}
					}
					if got := pipelineConfig(t, p, "fetch"); got.Revision != rev {
						t.Errorf("revision %d, want %d", got.Revision, rev)
					}
					// The approval holds for the new text, as after a save.
					s, err := p.Standing(ctx, chat.DataHosts, "fetch")
					if covers := s.Covers(store.TextHash(fetch(c.to))); err != nil || covers != (s.Approved && rev == 2 && c.to == open+"?x=1" || c.name == "approved" && rev == 2) {
						t.Errorf("covered %v, %v", covers, err)
					}
				})
			}
		}
	}
}

// Nor can a migration bring one in through a form that runs a pipeline: the
// form keeps the hosts it has, also when an approval was taken back.
func TestMigrationBringsNoFormHost(t *testing.T) {
	ctx := context.Background()
	src := id.SourceOf("message", "m1")
	fetch := func(url string) string {
		return strings.Replace(pl("  u: { type: string }\n", "  - { id: g, use: http.get, with: { url: \""+url+"\" } }\n"), "id: p\n", "id: fetch\n", 1)
	}
	const open, fixed = "${{ inputs.u }}", "https://b.example/${{ inputs.u }}"
	form := func(host string) string {
		return "version: 1\nid: run_it\ntitle: Run\ntype: form\nfields:\n  - { field: u, control: select, options: { query: \"SELECT 'https://" + host + "/' || reason FROM btc_news\" } }\n" +
			"submit: { action: run_pipeline, pipeline: fetch }\n"
	}
	// The same for a second pipeline, other.
	other := func(url string) string { return strings.Replace(fetch(url), "id: fetch\n", "id: other\n", 1) }
	moved := func(host string) store.DependentUpdate {
		return update(DependentForm, "run_it", strings.Replace(renamed(form(host)), "pipeline: fetch", "pipeline: other", 1))
	}
	// b.example and a.example were approved, and a.example no longer is.
	start := func(t *testing.T, url string) *store.ProjectDB {
		p := pipelineProject(t)
		save(t, p, store.KindPipeline, "fetch", "", fetch(url))
		save(t, p, store.KindPipeline, "other", "", other(url))
		save(t, p, store.KindView, "run_it", "form", form("a.example"))
		answer(t, p, "b.example", chat.GrantAlways)
		answer(t, p, "a.example", chat.GrantAlways)
		answer(t, p, "a.example", chat.GrantDeny)
		answerFor(t, p, chat.DataHosts, "fetch", chat.GrantAlways)
		answerFor(t, p, chat.DataHosts, "other", chat.GrantAlways)
		return p
	}
	btc := update(DependentPipeline, "daily_btc", renamed(dailyBTC))
	for _, c := range []struct {
		name, url string
		updates   []store.DependentUpdate
		want      []string // of the one problem; none when it applies
	}{
		{"its host stays", open, []store.DependentUpdate{update(DependentForm, "run_it", renamed(form("a.example")))}, nil},
		{"a new host", open, []store.DependentUpdate{update(DependentForm, "run_it", renamed(form("new.example")))},
			[]string{"view:run_it: ", "the form run_it would make its pipeline call new.example, not approved", "keep the form's addresses", "save_view"}},
		{"a new host, sent as a view", open, []store.DependentUpdate{update(DependentView, "run_it", renamed(form("new.example")))},
			[]string{"view:run_it: ", "new.example", "save_view"}},
		{"a new host that is approved", open, []store.DependentUpdate{update(DependentForm, "run_it", renamed(form("b.example")))}, nil},
		{"no URL's host is from the input", fixed, []store.DependentUpdate{update(DependentForm, "run_it", renamed(form("new.example")))}, nil},
		{"the pipeline starts to take it", fixed, []store.DependentUpdate{update(DependentForm, "run_it", renamed(form("a.example"))), update(DependentPipeline, "fetch", fetch(open))},
			[]string{"view:run_it: ", "the form run_it would make its pipeline call a.example, not approved", "and the URLs of the pipeline fetch", "save_pipeline"}},
		{"the pipeline starts to take it first", fixed, []store.DependentUpdate{update(DependentPipeline, "fetch", fetch(open)), update(DependentForm, "run_it", renamed(form("a.example")))},
			[]string{"view:run_it: ", "a.example", "and the URLs of the pipeline fetch", "save_pipeline"}},
		{"the pipeline starts to take an approved one", fixed, []store.DependentUpdate{update(DependentForm, "run_it", renamed(form("b.example"))), update(DependentPipeline, "fetch", fetch(open))}, nil},
		{"the pipeline starts to take an approved one first", fixed, []store.DependentUpdate{update(DependentPipeline, "fetch", fetch(open)), update(DependentForm, "run_it", renamed(form("b.example")))}, nil},
		{"the pipeline stops taking the new one", open, []store.DependentUpdate{update(DependentForm, "run_it", renamed(form("new.example"))), update(DependentPipeline, "fetch", fetch(fixed))}, nil},
		{"the pipeline stops taking it first", open, []store.DependentUpdate{update(DependentPipeline, "fetch", fetch(fixed)), update(DependentForm, "run_it", renamed(form("new.example")))}, nil},
		{"a new host, twice", open, []store.DependentUpdate{update(DependentForm, "run_it", renamed(form("new.example"))), update(DependentForm, "run_it", renamed(form("new.example"))+"# again\n")},
			[]string{"view:run_it: ", "new.example"}},
		{"a new host, and the pipeline changes too", open, []store.DependentUpdate{update(DependentForm, "run_it", renamed(form("new.example"))), update(DependentPipeline, "fetch", fetch(open+"?x=1"))},
			[]string{"new.example", "run_it"}},
		{"the pipeline changes first, and a new host", open, []store.DependentUpdate{update(DependentPipeline, "fetch", fetch(open+"?x=1")), update(DependentForm, "run_it", renamed(form("new.example")))},
			[]string{"new.example", "run_it"}},
		{"moved to a pipeline that starts to take it", fixed, []store.DependentUpdate{moved("a.example"), update(DependentPipeline, "other", other(open))},
			[]string{"view:run_it: ", "a.example, not approved", "keep the form's addresses and pipeline and the URLs of the pipeline other", "save_pipeline"}},
		{"moved to a pipeline that takes it", open, []store.DependentUpdate{moved("a.example")},
			[]string{"view:run_it: ", "a.example, not approved", "keep the form's addresses and pipeline as they are", "save_view"}},
		{"moved to a pipeline that takes it and changes", open, []store.DependentUpdate{moved("a.example"), update(DependentPipeline, "other", other(open+"?x=1"))},
			[]string{"view:run_it: ", "a.example, not approved"}},
		{"moved to a pipeline that takes it and changed first", open, []store.DependentUpdate{update(DependentPipeline, "other", other(open+"?x=1")), moved("a.example")},
			[]string{"view:run_it: ", "a.example, not approved"}},
		{"moved, with an approved host", open, []store.DependentUpdate{moved("b.example")}, nil},
		{"moved to a pipeline that takes none", fixed, []store.DependentUpdate{moved("a.example")}, nil},
		{"moved and back", open, []store.DependentUpdate{moved("a.example"), update(DependentForm, "run_it", renamed(form("a.example")))}, nil},
		{"the pipeline took it before", open, []store.DependentUpdate{update(DependentForm, "run_it", renamed(form("a.example"))), update(DependentPipeline, "fetch", fetch(open+"?x=1"))}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := start(t, c.url)
			_, err := p.Migrate(ctx, src, migration(renameReason, append([]store.DependentUpdate{btc}, c.updates...)...), store.MigrateOptions{Trusted: true})
			got, cerr := p.Config(ctx, store.KindView, "run_it")
			if cerr != nil {
				t.Fatal(cerr)
			}
			if c.want == nil {
				if err != nil || got.Revision < 2 {
					t.Errorf("revision %d, %v", got.Revision, err)
				}
				return
			}
			ps := problems(t, err)
			if len(ps) != 1 {
				t.Fatalf("problems %q", ps)
			}
			for _, w := range c.want {
				if !strings.Contains(ps[0], w) {
					t.Errorf("problem %q lacks %q", ps[0], w)
				}
			}
			if got.Revision != 1 || !slices.Contains(columns(t, p, "btc_news"), "reason") {
				t.Errorf("the refused migration changed something: revision %d", got.Revision)
			}
		})
	}
}

// A migration that updates only the pipeline is checked with the forms as
// they are saved.
func TestMigrationOfPipelineAlone(t *testing.T) {
	ctx := context.Background()
	fetch := func(url string) string {
		return strings.Replace(pl("  u: { type: string }\n", "  - { id: g, use: http.get, with: { url: \""+url+"\" } }\n"), "id: p\n", "id: fetch\n", 1)
	}
	const open, fixed = "${{ inputs.u }}", "https://b.example/${{ inputs.u }}"
	for _, c := range []struct{ name, from, to, want string }{
		{"starts to take it", fixed, open, "pipeline:fetch: the pipeline would call a.example (from the form run_a and the form run_b), not approved for this project, and a migration can't ask for it; keep its URLs as they are here and change them with save_pipeline, which asks the user"},
		{"took it before", open, open + "?x=1", ""},
		{"stops taking it", open, fixed, ""},
	} {
		p := pipelineProject(t)
		save(t, p, store.KindPipeline, "fetch", "", fetch(c.from))
		for _, f := range []string{"run_a", "run_b"} {
			save(t, p, store.KindView, f, "form", "version: 1\nid: "+f+"\ntitle: Run\ntype: form\nfields:\n  - { field: u, control: text, default: \"https://a.example/\" }\nsubmit: { action: run_pipeline, pipeline: fetch }\n")
		}
		answer(t, p, "b.example", chat.GrantAlways)
		answerFor(t, p, chat.DataHosts, "fetch", chat.GrantAlways)
		_, err := p.Migrate(ctx, id.SourceOf("message", "m1"), migration(renameReason, update(DependentPipeline, "daily_btc", renamed(dailyBTC)), update(DependentPipeline, "fetch", fetch(c.to))), store.MigrateOptions{Trusted: true})
		if c.want == "" {
			if err != nil {
				t.Errorf("%s: %v", c.name, err)
			}
			continue
		}
		if ps := problems(t, err); !slices.Equal(ps, []string{c.want}) {
			t.Errorf("%s: problems %q", c.name, ps)
		}
	}
}

// A host the pipeline called before stays its own when another form gives
// it now, though the form that gave it changed.
func TestMigrationKeepsAPipelinesHost(t *testing.T) {
	ctx := context.Background()
	fetch := func(url string) string {
		return strings.Replace(pl("  u: { type: string, default: \"\" }\n  v: { type: string, default: \"\" }\n", "  - { id: g, use: http.get, with: { url: \""+url+"\" } }\n"), "id: p\n", "id: fetch\n", 1)
	}
	form := func(id, field, host string) string {
		return "version: 1\nid: " + id + "\ntitle: Run\ntype: form\nfields:\n  - { field: " + field + ", control: text, default: " + host + " }\nsubmit: { action: run_pipeline, pipeline: fetch }\n"
	}
	p := pipelineProject(t)
	save(t, p, store.KindPipeline, "fetch", "", fetch("https://${{ inputs.u }}/"))
	save(t, p, store.KindView, "run_u", "form", form("run_u", "u", "a.example"))
	save(t, p, store.KindView, "run_v", "form", form("run_v", "v", "a.example"))
	answer(t, p, "b.example", chat.GrantAlways)
	if _, err := p.Migrate(ctx, id.SourceOf("message", "m1"), migration(renameReason, update(DependentPipeline, "daily_btc", renamed(dailyBTC)),
		update(DependentForm, "run_u", form("run_u", "u", "b.example")), update(DependentPipeline, "fetch", fetch("https://${{ inputs.v }}/"))), store.MigrateOptions{Trusted: true}); err != nil {
		t.Error(err)
	}
}

func save(t *testing.T, p *store.ProjectDB, kind store.ConfigKind, cid, typ, yaml string) {
	t.Helper()
	if _, err := p.SaveConfig(context.Background(), store.ConfigSave{Kind: kind, ID: cid, Type: typ, Title: cid, YAML: yaml, Source: id.SourceUser}); err != nil {
		t.Fatal(err)
	}
}

func answer(t *testing.T, p *store.ProjectDB, host string, g chat.Grant) {
	t.Helper()
	answerFor(t, p, "host", host, g)
}

func answerFor(t *testing.T, p *store.ProjectDB, kind, target string, g chat.Grant) {
	t.Helper()
	if err := p.RecordApproval(context.Background(), store.Approval{ID: id.Approval(kind + " " + target + " " + string(g)), Kind: kind, Target: target, Answer: g, Source: id.SourceUser}); err != nil {
		t.Fatal(err)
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
