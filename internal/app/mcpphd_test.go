package app

import (
	"context"
	"encoding/json"
	"html"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/config"
	"github.com/amir-saatchi/jenab/internal/id"
)

// opportunity is one item of the listing page.
type opportunity struct {
	Title, Institution, Country, Field, Degree, Funding, Deadline, Link string
}

var (
	articleRE = regexp.MustCompile(`(?s)<article class="opportunity">(.*?)</article>`)
	titleRE   = regexp.MustCompile(`(?s)<h2><a href="([^"]+)">(.*?)</a></h2>`)
	factRE    = regexp.MustCompile(`<li><strong>([^:<]+):</strong>\s*(.*?)</li>`)
)

// parseListing reads the items of a local copy of a listing page, as a
// client such as Claude Code would before it writes them. A fact the
// page doesn't give stays empty.
func parseListing(t *testing.T, name string) []opportunity {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "phd", name))
	if err != nil {
		t.Fatal(err)
	}
	var out []opportunity
	for _, m := range articleRE.FindAllStringSubmatch(string(b), -1) {
		var o opportunity
		if h := titleRE.FindStringSubmatch(m[1]); h != nil {
			o.Link, o.Title = html.UnescapeString(h[1]), html.UnescapeString(h[2])
		}
		for _, f := range factRE.FindAllStringSubmatch(m[1], -1) {
			v := html.UnescapeString(strings.TrimSpace(f[2]))
			switch f[1] {
			case "Institution":
				o.Institution = v
			case "Country":
				o.Country = v
			case "Field":
				o.Field = v
			case "Degree":
				o.Degree = v
			case "Funding":
				o.Funding = v
			case "Deadline":
				if d, err := time.Parse("January 2, 2006", v); err == nil {
					o.Deadline = d.Format(time.DateOnly)
				}
			}
		}
		out = append(out, o)
	}
	return out
}

// key is the item's key in the table: its title and institution,
// lowered, with punctuation and spaces folded, so a link that changes
// (a tracking parameter, say) or a title written another way doesn't add
// the item twice.
func (o opportunity) key() string {
	return fold(o.Title) + " at " + fold(o.Institution)
}

var notWord = regexp.MustCompile(`[^\p{L}\p{N}]+`)

func fold(s string) string {
	return strings.TrimSpace(notWord.ReplaceAllString(strings.ToLower(s), " "))
}

// row is the item as insert takes it: a fact the page didn't give is
// NULL.
func (o opportunity) row(seen string) map[string]any {
	r := map[string]any{"key": o.key(), "title": o.Title, "institution": o.Institution, "country": o.Country, "field": o.Field,
		"degree": o.Degree, "first_seen": seen}
	for k, v := range map[string]string{"funding": o.Funding, "deadline": o.Deadline, "link": o.Link} {
		if v != "" {
			r[k] = v
		}
	}
	return r
}

// approver answers every card Once, as the user at the scenario's run,
// and keeps what each asked.
type approver struct {
	mu   sync.Mutex
	asks []string
	stop chan struct{}
	done chan struct{}
}

func approveAll(t *testing.T, e *env) *approver {
	a := &approver{stop: make(chan struct{}), done: make(chan struct{})}
	go func() {
		defer close(a.done)
		for {
			select {
			case <-a.stop:
				return
			case <-time.After(5 * time.Millisecond):
			}
			ws, err := e.svc.MCP.Waiting(context.Background())
			if err != nil {
				t.Error(err)
				return
			}
			for _, w := range ws {
				a.mu.Lock()
				a.asks = append(a.asks, w.Card.Ask)
				a.mu.Unlock()
				if err := e.svc.MCP.Answer(context.Background(), w.ID, 0, chat.GrantOnce, ""); err != nil {
					t.Error(err)
				}
			}
		}
	}()
	t.Cleanup(func() {
		close(a.stop)
		<-a.done
	})
	return a
}

func (a *approver) seen() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.asks)
}

// The PhD views and the dashboard page (TASK-086, scope 7).
var phdViews = []string{
	`version: 1
id: open_count
title: Open opportunities
type: stat
query: SELECT count(*) AS n FROM opportunities WHERE deadline IS NULL OR deadline >= date('now')
value: { field: n, format: number }
`,
	`version: 1
id: closing_soon
title: Closing within 14 days
type: table
query: |
  SELECT deadline, title, institution, country, link FROM opportunities
  WHERE deadline >= date('now') AND deadline <= date('now', '+14 days')
default_sort: { field: deadline, direction: asc }
columns:
  - { field: deadline, label: "Deadline", format: date }
  - { field: title, label: "Title", format: text }
  - { field: institution, label: "Institution", format: text }
  - { field: country, label: "Country", format: text }
  - { field: link, label: "Link", format: url }
`,
	`version: 1
id: open_by_country
title: Open by country
type: chart
chart_type: bar
query: |
  SELECT country, count(*) AS n FROM opportunities
  WHERE deadline IS NULL OR deadline >= date('now')
  GROUP BY country ORDER BY n DESC, country
x: { field: country, label: "Country" }
y:
  - { field: n, label: "Open" }
`,
	`version: 1
id: open_by_field
title: Open by field
type: chart
chart_type: bar
query: |
  SELECT field, count(*) AS n FROM opportunities
  WHERE deadline IS NULL OR deadline >= date('now')
  GROUP BY field ORDER BY n DESC, field
x: { field: field, label: "Field" }
y:
  - { field: n, label: "Open" }
`,
	`version: 1
id: opportunities_table
title: All opportunities
type: table
query: |
  SELECT deadline, title, institution, country, field, degree, funding, link FROM opportunities
  WHERE (:field IS NULL OR :field = '' OR field = :field)
    AND (:deadline_by IS NULL OR :deadline_by = '' OR deadline <= :deadline_by)
filters:
  - { param: field, control: select, label: "Field", options: { query: "SELECT DISTINCT field FROM opportunities ORDER BY field" } }
  - { param: deadline_by, control: date, label: "Deadline by" }
default_sort: { field: deadline, direction: asc }
columns:
  - { field: deadline, label: "Deadline", format: date }
  - { field: title, label: "Title", format: text }
  - { field: institution, label: "Institution", format: text }
  - { field: country, label: "Country", format: text }
  - { field: field, label: "Field", format: text }
  - { field: degree, label: "Degree", format: text }
  - { field: funding, label: "Funding", format: text }
  - { field: link, label: "Link", format: url }
`,
}

const phdPage = `version: 1
id: phd
title: PhD opportunities
description: Open positions from the listing, what closes soon, and where they are
filters:
  - { param: field, control: select, label: "Field", options: { query: "SELECT DISTINCT field FROM opportunities ORDER BY field" } }
  - { param: deadline_by, control: date, label: "Deadline by" }
rows:
  - [ { view: open_count, span: 4 }, { view: closing_soon, span: 8 } ]
  - [ { view: open_by_country, span: 6 }, { view: open_by_field, span: 6 } ]
  - [ { view: opportunities_table } ]
`

// The PhD tracker (TASK-086, scope 7) on a local copy of a listing page,
// through the bridge as Claude Code calls it: create the project and its
// table, insert the items, save the views and the dashboard; a re-run
// with one item added inserts only that one, though another item's link
// and title changed: the table's key is the folded title and institution,
// not the link. Under Don't ask no write asks (TASK-087); under Ask,
// allow Always every write asks, and the user approves it Once.
func TestMCPPhDTracker(t *testing.T) {
	for _, ask := range []string{config.MCPAskNever, config.MCPAskAlways} {
		t.Run(ask, func(t *testing.T) { phdTracker(t, ask) })
	}
}

func phdTracker(t *testing.T, ask string) {
	e, _ := mcpEnv(t)
	askBefore(t, e, ask)
	l := startMCPLive(t, e)
	a := approveAll(t, e)
	ctx := context.Background()
	call := func(tool string, args map[string]any) string {
		t.Helper()
		r, err := l.call(ctx, tool, args)
		if err != nil {
			t.Fatalf("%s: %v", tool, err)
		}
		if r.IsError {
			t.Fatalf("%s: %s", tool, resultText(r))
		}
		return resultText(r)
	}
	const name = "PhD opportunities"
	call("create_project", map[string]any{"name": name})
	col := func(n, typ string, notNull bool) map[string]any {
		return map[string]any{"name": n, "type": typ, "not_null": notNull}
	}
	call("create_table", map[string]any{"project": name, "name": "opportunities",
		"columns": []any{col("id", "INTEGER", false), col("key", "TEXT", true), col("title", "TEXT", true), col("institution", "TEXT", false),
			col("country", "TEXT", false), col("field", "TEXT", false), col("degree", "TEXT", false), col("funding", "TEXT", false),
			col("deadline", "TEXT", false), col("link", "TEXT", false), col("first_seen", "TEXT", true)},
		"primary_key": []string{"id"}, "unique": [][]string{{"key"}}})

	// One run: read the keys there, insert the items that are new.
	run := func(page, seen string) int {
		t.Helper()
		// The query's text lists the keys there, one a line.
		text := call("query", map[string]any{"project": name, "sql": "SELECT key FROM opportunities"})
		known := map[string]bool{}
		for _, line := range strings.Split(text, "\n") {
			known[strings.TrimSpace(line)] = true
		}
		var rows []any
		for _, o := range parseListing(t, page) {
			if !known[o.key()] {
				rows = append(rows, o.row(seen))
			}
		}
		if len(rows) > 0 {
			call("insert", map[string]any{"project": name, "table": "opportunities", "rows": rows})
		}
		return len(rows)
	}
	first := parseListing(t, "listing-1.html")
	if n := run("listing-1.html", "2026-12-01"); n != len(first) || n != 10 {
		t.Fatalf("the first run inserted %d of %d", n, len(first))
	}
	for _, v := range phdViews {
		call("save_view", map[string]any{"project": name, "config": v})
	}
	call("save_page", map[string]any{"project": name, "config": phdPage})
	// The re-run with one item added inserts only that one.
	if n := run("listing-2.html", "2026-12-05"); n != 1 {
		t.Fatalf("the re-run inserted %d", n)
	}
	if n := run("listing-2.html", "2026-12-06"); n != 0 {
		t.Fatalf("a third run inserted %d", n)
	}
	all := parseListing(t, "listing-2.html")

	// What the page shows matches the items, as of today by the clock
	// the views use: SQLite's date('now'), in UTC.
	dates := regexp.MustCompile(`(\d{4}-\d{2}-\d{2})/(\d{4}-\d{2}-\d{2})`).FindStringSubmatch(
		call("query", map[string]any{"project": name, "sql": "SELECT date('now') || '/' || date('now', '+14 days') AS d"}))
	if dates == nil {
		t.Fatal("no dates from SQLite")
	}
	today, soon := dates[1], dates[2]
	open, closing := 0, 0
	byCountry, byField := map[string]int{}, map[string]int{}
	for _, o := range all {
		if o.Deadline == "" || o.Deadline >= today {
			open++
			byCountry[o.Country]++
			byField[o.Field]++
		}
		if o.Deadline != "" && o.Deadline >= today && o.Deadline <= soon {
			closing++
		}
	}
	text := call("read_page", map[string]any{"project": name, "id": "phd"})
	got := pageCounts(t, unwrapUntrusted(text))
	if got["open_count"] != open || got["closing_soon"] != closing || got["opportunities_table"] != len(all) ||
		got["open_by_country"] != len(byCountry) || got["open_by_field"] != len(byField) {
		t.Errorf("the page shows %v; want open %d, closing %d, all %d, %d countries, %d fields\n%s",
			got, open, closing, len(all), len(byCountry), len(byField), text)
	}
	// The filters: one field, then a deadline.
	text = call("read_page", map[string]any{"project": name, "id": "phd", "filters": map[string]any{"field": "Engineering"}})
	if got := pageCounts(t, unwrapUntrusted(text)); got["opportunities_table"] != 3 {
		t.Errorf("Engineering: %v\n%s", got, text)
	}
	text = call("read_page", map[string]any{"project": name, "id": "phd", "filters": map[string]any{"deadline_by": "2026-12-31"}})
	if got := pageCounts(t, unwrapUntrusted(text)); got["opportunities_table"] != 4 {
		t.Errorf("deadline by 2026-12-31: %v\n%s", got, text)
	}
	// Each write asked: the project, the table, the two inserts, five
	// views and the page; none under Don't ask.
	asks := a.seen()
	if want := map[string]int{config.MCPAskNever: 0, config.MCPAskAlways: 10}[ask]; len(asks) != want {
		t.Errorf("%d cards: %q", len(asks), asks)
	}
	t.Logf("cards: %q", asks)
	// Every change is in the list from other apps.
	pid := projectID(t, e, name)
	cs, err := e.svc.MCP.Changes(ctx, pid)
	if err != nil || len(cs) != 9 {
		t.Fatalf("changes: %d %v", len(cs), err)
	}
}

// unwrapUntrusted takes a read result's JSON out of its notice that
// the data is untrusted.
func unwrapUntrusted(s string) string {
	if i := strings.Index(s, "\n{"); i >= 0 {
		return s[i+1:]
	}
	return s
}

// pageCounts reads read_page's JSON by view ID: a stat's value, a
// table's total rows, a chart's categories.
func pageCounts(t *testing.T, text string) map[string]int {
	t.Helper()
	var page struct {
		Blocks []struct {
			View string `json:"view"`
			Stat *struct {
				Value float64 `json:"value"`
			} `json:"stat"`
			Table *struct {
				Total int `json:"total"`
			} `json:"table"`
			Chart *struct {
				Categories []string `json:"categories"`
			} `json:"chart"`
		} `json:"blocks"`
	}
	if err := json.Unmarshal([]byte(text), &page); err != nil {
		t.Fatalf("read_page: %v\n%s", err, text)
	}
	out := map[string]int{}
	for _, b := range page.Blocks {
		switch {
		case b.Stat != nil:
			out[b.View] = int(b.Stat.Value)
		case b.Table != nil:
			out[b.View] = b.Table.Total
		case b.Chart != nil:
			out[b.View] = len(b.Chart.Categories)
		}
	}
	return out
}

func projectID(t *testing.T, e *env, name string) (pid id.Project) {
	t.Helper()
	ps, err := e.pm.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range ps {
		if p.Name == name {
			return p.ID
		}
	}
	t.Fatalf("no project %q", name)
	return ""
}
