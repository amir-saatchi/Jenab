package view

import (
	"context"
	"database/sql"
	"regexp"
	"strings"
	"testing"

	"github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/limit"
	"github.com/amir-saatchi/jenab/internal/skill"
	"github.com/amir-saatchi/jenab/internal/store"
)

// guideTables are the tables the config-guide skill's examples use.
var guideTables = []string{
	`CREATE TABLE cities(id INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE)`,
	`CREATE TABLE weather(date TEXT NOT NULL, city TEXT NOT NULL, temp REAL, PRIMARY KEY (date, city)) WITHOUT ROWID`,
	`CREATE TABLE tasks(id INTEGER PRIMARY KEY, title TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'open', due TEXT)`,
}

var yamlBlock = regexp.MustCompile("(?s)```yaml\n(.*?)```")

// TestConfigGuideExamples validates every YAML example of the
// config-guide skill (P3-03) in order, on a project with the tables they
// use, and saves each, so a later example can use an earlier one. An
// example that fails would teach the model a config the app refuses.
func TestConfigGuideExamples(t *testing.T) {
	skillExamples(t, "config-guide", 5, guideTables, nil)
}

// pipelineTables are the tables the pipelines skill's examples use: the
// row of a day and coin, and news with one row per page.
var pipelineTables = []string{
	`CREATE TABLE coins(symbol TEXT NOT NULL PRIMARY KEY) WITHOUT ROWID`,
	`CREATE TABLE prices(date TEXT NOT NULL, coin TEXT NOT NULL, price REAL NOT NULL, PRIMARY KEY (date, coin)) WITHOUT ROWID`,
	`CREATE TABLE news(id INTEGER PRIMARY KEY, url TEXT NOT NULL UNIQUE, title TEXT NOT NULL, published TEXT)`,
}

// TestPipelinesSkillExamples does the same for the pipelines skill
// (P4-09), as saves without a search provider. It must show an expression
// with its $ and quotes (TASK-094) and name every step there is.
func TestPipelinesSkillExamples(t *testing.T) {
	body := skillExamples(t, "pipelines", 3, pipelineTables, func() bool { return false })
	if want := `price: "${{ steps.get.json.price }}"`; !strings.Contains(body, want) {
		t.Errorf("the skill doesn't show %s", want)
	}
	for _, s := range builtinSteps() {
		if named := strings.Contains(body, "`"+s.Name+"`"); named != (s.Later == "") {
			t.Errorf("%s: named %v in the skill, in this version %v", s.Name, named, s.Later == "")
		}
	}
	if noDollar := regexp.MustCompile(`(?:^|[^$])\{\{`).FindString(body); noDollar != "" {
		t.Errorf("an expression without its $: %q", noDollar)
	}
}

// skillExamples checks and saves the YAML examples of a built-in skill,
// at least min, and returns the skill's text.
func skillExamples(t *testing.T, name string, min int, tables []string, search func() bool) string {
	t.Helper()
	ctx := context.Background()
	s, err := skill.Builtin()
	if err != nil {
		t.Fatal(err)
	}
	g, ok := s.Get(chat.KindChat, name)
	if !ok {
		t.Fatalf("no %s skill", name)
	}
	examples := yamlBlock.FindAllStringSubmatch(g.Body, -1)
	if len(examples) < min {
		t.Fatalf("%d examples, want %d or more", len(examples), min)
	}
	p, err := store.OpenProject(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(ctx)
	_, err = store.Do(ctx, p.DB, limit.Interactive, func(tx *sql.Tx) (struct{}, error) {
		for _, q := range tables {
			if _, err := tx.Exec(q); err != nil {
				return struct{}{}, err
			}
		}
		return struct{}{}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	v := &Validator{Env: ProjectEnv{DB: p}, SearchProvider: search}
	for i, m := range examples {
		src := m[1]
		kind, parsed, res, err := v.Config(ctx, []byte(src))
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Issues) > 0 {
			t.Errorf("example %d:\n%s\n%s", i+1, src, res)
			continue
		}
		save := store.ConfigSave{Kind: kind, YAML: src, Source: id.SourceUser}
		switch c := parsed.(type) {
		case *View:
			save.ID, save.Type, save.Title = c.ID, c.Type, c.Title
		case *Page:
			save.ID, save.Title = c.ID, c.Title
		case *Pipeline:
			save.ID, save.Title = c.ID, c.Description
		}
		if _, err := p.SaveConfig(ctx, save); err != nil {
			t.Fatalf("example %d: %v", i+1, err)
		}
	}
	return g.Body
}
