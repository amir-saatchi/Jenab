package tool

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/store"
)

const pipelineYAML = `version: 1
id: daily_btc
description: Daily BTC price
trigger: { schedule: "0 8 * * *", manual: true }
steps:
  - { id: price, use: http.get, with: { url: "https://api.example.com/btc" } }
  - id: save
    use: db.insert
    with:
      table: btc_prices
      on_conflict: update
      row: { date: "${{ today() }}", price: "${{ steps.price.json.close }}" }
`

// badPipeline has three errors: an unknown field, a schedule out of
// range and a table that isn't there.
var badPipeline = strings.NewReplacer(
	"description:", "colour: red\ndescription:",
	`"0 8 * * *"`, `"0 25 * * *"`,
	"table: btc_prices", "table: btc_price",
).Replace(pipelineYAML)

const runPageYAML = `version: 1
id: run_btc
title: Run
rows:
  - [ { button: Run now, run_pipeline: daily_btc } ]
`

// save_pipeline validates and saves as save_view does, lists the hosts
// the steps call, and shares the turn's repair counts and early-stop
// notice; validate, read_config and delete_config take pipelines (P4-02).
func TestSavePipeline(t *testing.T) {
	ctx := context.Background()
	ct := newConfigTurn(t)
	ct.approveHosts(t, chat.GrantAlways, "api.example.com")

	msg := ct.fail(t, "save_pipeline", cfg(badPipeline))
	contains(t, msg, "Not saved: 3 errors:", "colour", "trigger.schedule", "btc_price")
	k, s := ct.answer()
	if k != chat.NoticeEarlyStop || s != "save_pipeline daily_btc failed validation (3 errors) and was not saved. Fix and save it, or tell the user why not." {
		t.Errorf("notice: %s %q", k, s)
	}
	if _, err := ct.env.Project.DB.Config(ctx, store.KindPipeline, "daily_btc"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("a failed save saved: %v", err)
	}

	r := ct.ok(t, "validate", cfg(pipelineYAML))
	if r.Text != "The pipeline daily_btc is valid. Nothing was saved. Its steps call: api.example.com." {
		t.Errorf("validate: %q", r.Text)
	}
	r = ct.ok(t, "save_pipeline", cfg(pipelineYAML))
	if r.Text != "Saved pipeline daily_btc, revision 1.\nIts steps call: api.example.com." {
		t.Errorf("save: %q", r.Text)
	}
	if len(r.Notices) != 1 || r.Notices[0].Kind != chat.NoticeConfigSaved || r.Notices[0].Text != "Pipeline saved: daily_btc" || r.Notices[0].Target != "pipeline:daily_btc" {
		t.Errorf("notices %+v", r.Notices)
	}
	c, err := ct.env.Project.DB.Config(ctx, store.KindPipeline, "daily_btc")
	if err != nil || c.Title != "Daily BTC price" || c.YAML != pipelineYAML {
		t.Fatalf("saved %+v %v", c, err)
	}

	r = ct.ok(t, "read_config", cid("daily_btc"))
	if r.Text != "pipeline daily_btc, revision 1:\n"+pipelineYAML {
		t.Errorf("read_config: %q", r.Text)
	}
	if _, err := ct.env.Project.DB.SetPipelinePaused(ctx, store.PipelinePause{ID: "daily_btc", Paused: true, Source: ct.env.Source}); err != nil {
		t.Fatal(err)
	}
	r = ct.ok(t, "read_config", cid("daily_btc"))
	contains(t, r.Text, "pipeline daily_btc, revision 2; the user paused its schedule:\n")

	// Views share the ID; a page's button runs the pipeline, so it isn't
	// deleted.
	msg = ct.fail(t, "save_view", cfg(strings.Replace(chartYAML, "id: btc_price_chart", "id: daily_btc", 1)))
	contains(t, msg, "daily_btc", "pipeline")
	ct.ok(t, "save_page", cfg(runPageYAML))
	msg = ct.fail(t, "delete_config", cid("daily_btc"))
	contains(t, msg, "Not deleted: the pipeline daily_btc is used by page run_btc.")
	ct.ok(t, "delete_config", cid("run_btc"))
	r = ct.ok(t, "delete_config", cid("daily_btc"))
	contains(t, r.Text, "Deleted pipeline daily_btc.")
	if len(r.Notices) != 1 || r.Notices[0].Text != "Pipeline deleted: daily_btc" {
		t.Errorf("notices %+v", r.Notices)
	}
	msg = ct.fail(t, "read_config", cid("daily_btc"))
	contains(t, msg, `No view, page or pipeline "daily_btc"`)

	// A page saved for a pipeline that is gone fails.
	msg = ct.fail(t, "save_page", cfg(runPageYAML))
	contains(t, msg, "no pipeline daily_btc")
}

// A save or a validate of a pipeline checks the pages, views and forms
// that run it against the new version, and warns naming the ones it
// breaks (review item 5).
func TestSavePipelineChecksUsers(t *testing.T) {
	ct := newConfigTurn(t)
	ct.approveHosts(t, chat.GrantAlways, "api.example.com")
	withInput := func(def string) string {
		return strings.Replace(pipelineYAML, "steps:\n", "inputs:\n  coin: { type: string"+def+" }\nsteps:\n", 1)
	}
	ct.ok(t, "save_pipeline", cfg(withInput(", default: btc")))
	ct.ok(t, "save_page", cfg(runPageYAML))

	// The default goes: the page's button can't give coin.
	r := ct.ok(t, "validate", cfg(withInput("")))
	contains(t, r.Text, "The pipeline daily_btc is valid, with warnings.",
		"warning: the page run_btc runs it and fails with it: ", "rows[0][0].run_pipeline", "coin")
	r = ct.ok(t, "save_pipeline", cfg(withInput("")))
	contains(t, r.Text, "Saved pipeline daily_btc, revision 2.", "warning: the page run_btc runs it and fails with it: ", "coin",
		"Fix them, or the pipeline, so they work again.")

	// Saving it back fixes the page, and nothing is said of it then.
	r = ct.ok(t, "save_pipeline", cfg(withInput(", default: btc")))
	if strings.Contains(r.Text, "run_btc") {
		t.Errorf("save: %q", r.Text)
	}
	r = ct.ok(t, "save_pipeline", cfg(withInput(", default: eth")))
	if strings.Contains(r.Text, "warning") {
		t.Errorf("save: %q", r.Text)
	}
}

// A {{ … }} without the $ is refused by save_pipeline and by validate,
// each with the place and what to write; the text written so saves in the
// next try (TASK-094).
func TestSavePipelineNoDollar(t *testing.T) {
	ct := newConfigTurn(t)
	ct.approveHosts(t, chat.GrantAlways, "api.example.com")
	bad := strings.Replace(pipelineYAML, "${{ steps.price", "{{ steps.price", 1)
	const want = "line 12:46 steps[1].with.row.price: {{ steps.price.json.close }} has no $ before it, so it is only text; write ${{ steps.price.json.close }}"
	contains(t, ct.fail(t, "save_pipeline", cfg(bad)), "Not saved: 1 error:", want)
	if _, err := ct.env.Project.DB.Config(context.Background(), store.KindPipeline, "daily_btc"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("a failed save saved: %v", err)
	}
	contains(t, ct.ok(t, "validate", cfg(bad)).Text, want)
	ct.ok(t, "save_pipeline", cfg(pipelineYAML))
}
