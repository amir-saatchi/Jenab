package agent

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/provider/fake"
	"github.com/amir-saatchi/jenab/internal/store"
	"github.com/amir-saatchi/jenab/internal/tool"
)

// dailyBTC is SPEC 9.2's pipeline: two feed hosts and a price host.
const dailyBTC = `version: 1
id: daily_btc
description: Daily BTC price and the 5 news items most likely to affect it
trigger:
  schedule: "0 8 * * *"
  timezone: UTC
  catch_up: once
  manual: true
steps:
  - id: price
    use: http.get
    with:
      url: https://api.example.com/btc/daily

  - id: save_price
    use: db.insert
    with:
      table: btc_prices
      on_conflict: update
      row:
        date: ${{ today() }}
        price: ${{ steps.price.json.close }}

  - id: keywords
    use: db.query
    with:
      sql: SELECT keyword FROM watch_keywords

  - id: news
    use: feed.read
    with:
      urls:
        - https://news.example.com/crypto/rss
        - https://markets.example.org/feed.xml
      match: ${{ map(steps.keywords.rows, .keyword) }}
      since: 1d
      limit: 40

  - id: top5
    use: llm.select
    with:
      items: ${{ steps.news.items }}
      count: 5
      instruction: Pick the items most likely to affect the Bitcoin price today.
      add: { reason: string }

  - id: news_rows
    use: transform.map
    with:
      items: ${{ steps.top5.items }}
      fields:
        url: ${{ item.url }}
        title: ${{ item.title }}
        reason: ${{ item.reason }}
        date: ${{ today() }}

  - id: save_news
    use: db.insert_many
    with:
      table: btc_news
      on_conflict: skip
      rows: ${{ steps.news_rows.items }}
`

// btcTables are SPEC 9.1's.
func (h *harness) btcTables() {
	h.t.Helper()
	h.open(func(p *project.Project) {
		_, err := p.DB.Migrate(context.Background(), id.SourceUser, store.Migration{Steps: []json.RawMessage{
			json.RawMessage(`{"op": "create_table", "table": "btc_prices", "columns": [{"name": "date", "type": "TEXT"}, {"name": "price", "type": "REAL"}], "primary_key": ["date"]}`),
			json.RawMessage(`{"op": "create_table", "table": "btc_news", "columns": [{"name": "url", "type": "TEXT"}, {"name": "date", "type": "TEXT"}, {"name": "title", "type": "TEXT"}, {"name": "reason", "type": "TEXT"}], "primary_key": ["url"]}`),
			json.RawMessage(`{"op": "create_table", "table": "watch_keywords", "columns": [{"name": "keyword", "type": "TEXT"}], "primary_key": ["keyword"]}`),
		}}, store.MigrateOptions{})
		if err != nil {
			h.t.Fatal(err)
		}
	})
}

// card waits until the chat's turn waits for a card. The check of a
// pipeline's queries runs in another program, which a synctest bubble
// can't hold, so these tests run in real time.
func (h *harness) card(c id.Chat) chat.Waiting {
	h.t.Helper()
	for end := time.Now().Add(30 * time.Second); time.Now().Before(end); time.Sleep(2 * time.Millisecond) {
		if l := h.o.Live(h.pid, c); l.Waiting != nil {
			return *l.Waiting
		} else if !l.Running {
			break
		}
	}
	h.t.Fatalf("the chat doesn't wait: %q", texts(h.messages(c)))
	return chat.Waiting{}
}

func (h *harness) pipelineSaved(pl string) bool {
	h.t.Helper()
	ok := false
	h.open(func(p *project.Project) {
		c, err := p.DB.Config(context.Background(), store.KindPipeline, pl)
		ok = err == nil && c.Live()
	})
	return ok
}

func onlyTools(all []tool.Tool, names ...string) []tool.Tool {
	return slices.DeleteFunc(all, func(tl tool.Tool) bool { return !slices.Contains(names, tl.Spec().Name) })
}

var btcHosts = []string{"api.example.com", "markets.example.org", "news.example.com"}

// Saving daily_btc asks once, in one card, for its two feed hosts and its
// price host; each gets its own record, and saving it again asks nothing
// (P4-06).
func TestSavePipelineAsksOnce(t *testing.T) {
	if !withWorkers(t) {
		return
	}
	h := newHarness(t, t.TempDir(), "", testSettings(), append(onlyTools(tool.ConfigTools(), "save_pipeline"), outside())...)
	defer h.stop()
	h.btcTables()
	c := h.newChat(chat.Chat{Title: "Bitcoin"})
	save := func(src string) {
		h.fp.Push(fake.ToolCall("c1", "save_pipeline", map[string]string{"config": src}), fake.Text("done"))
		h.send(c.ID, "save it")
	}

	// Denied: nothing is saved, and the answer is on record for each.
	save(dailyBTC)
	w := h.card(c.ID)
	for _, host := range btcHosts {
		if !strings.Contains(w.Text, host) {
			t.Errorf("the card %q doesn't name %s", w.Text, host)
		}
	}
	h.answer(c.ID, Answer{Message: w.Message, Index: w.Index, Grant: chat.GrantDeny, Note: "not yet"})
	h.wait()
	if h.pipelineSaved("daily_btc") {
		t.Fatal("saved after a deny")
	}
	if got := texts(h.messages(c.ID)); !slices.ContainsFunc(got, func(s string) bool {
		return strings.Contains(s, "the user denied it") && strings.Contains(s, "not yet")
	}) {
		t.Errorf("history %q", got)
	}

	// Allowed: one more card, one record a host, and it is saved.
	save(dailyBTC)
	w = h.card(c.ID)
	h.answer(c.ID, Answer{Message: w.Message, Index: w.Index, Grant: chat.GrantAlways})
	h.wait()
	if !h.pipelineSaved("daily_btc") {
		t.Fatalf("not saved: %q", texts(h.messages(c.ID)))
	}
	cs, as := cards(h.messages(c.ID)), h.approvals()
	if len(cs) != 2 || len(as) != 6 {
		t.Fatalf("%d cards and %d records, want 2 and 6", len(cs), len(as))
	}
	var hosts []string
	for _, a := range as[:3] {
		if a.Kind != "host" || a.Answer != chat.GrantAlways || a.Source != id.SourceUser {
			t.Errorf("record %+v", a)
		}
		hosts = append(hosts, a.Target)
	}
	if slices.Sort(hosts); !slices.Equal(hosts, btcHosts) {
		t.Errorf("records for %q", hosts)
	}

	// Again, and with a changed step: nothing is asked.
	save(dailyBTC)
	h.wait()
	save(strings.Replace(dailyBTC, "limit: 40", "limit: 30", 1))
	h.wait()
	if n := len(cards(h.messages(c.ID))); n != 2 {
		t.Errorf("%d cards after saving it again, want 2", n)
	}

	// A new host asks for itself alone.
	save(strings.Replace(dailyBTC, "https://api.example.com/", "https://prices.example.net/", 1))
	if w = h.card(c.ID); w.Text != "Allow requests to prices.example.net for this project?" {
		t.Errorf("card %q", w.Text)
	}
	h.answer(c.ID, Answer{Message: w.Message, Index: w.Index, Grant: chat.GrantDeny})
	h.wait()
}

// Auto approves a pipeline's hosts by itself, in one chip, unless the turn
// read untrusted content; an invalid config asks for nothing (8.8).
func TestSavePipelineHostsAuto(t *testing.T) {
	if !withWorkers(t) {
		return
	}
	h := newHarness(t, t.TempDir(), "", testSettings(), append(onlyTools(tool.ConfigTools(), "save_pipeline"), outside())...)
	defer h.stop()
	h.btcTables()
	h.setLevel(project.Auto)
	c := h.newChat(chat.Chat{Title: "Bitcoin"})

	bad := strings.Replace(dailyBTC, "table: btc_news", "table: btc_newz", 1)
	h.fp.Push(fake.ToolCall("c0", "save_pipeline", map[string]string{"config": bad}), fake.Text("sorry"), fake.Text("sorry"))
	h.turn(c.ID, "save a bad one")
	if n := len(h.approvals()); n != 0 {
		t.Fatalf("an invalid pipeline got %d approvals", n)
	}

	h.fp.Push(fake.ToolCall("o", "outside", map[string]any{}), fake.ToolCall("c1", "save_pipeline", map[string]string{"config": dailyBTC}), fake.Text("done"))
	h.send(c.ID, "read the page, then save it")
	w := h.card(c.ID)
	h.answer(c.ID, Answer{Message: w.Message, Index: w.Index, Grant: chat.GrantDeny})
	h.wait()

	h.fp.Push(fake.ToolCall("c2", "save_pipeline", map[string]string{"config": dailyBTC}), fake.Text("done"))
	h.turn(c.ID, "save it")
	if !h.pipelineSaved("daily_btc") {
		t.Fatalf("not saved: %q", texts(h.messages(c.ID)))
	}
	cs := cards(h.messages(c.ID))
	if last := cs[len(cs)-1]; len(cs) != 2 || last.By != id.SourceAuto || last.Answer != chat.GrantAlways || len(last.Targets) != 3 {
		t.Errorf("%d cards, the last %+v", len(cs), last)
	}
	as := h.approvals()
	for _, a := range as[:3] {
		if a.Source != id.SourceAuto || a.Answer != chat.GrantAlways {
			t.Errorf("record %+v", a)
		}
	}
}
