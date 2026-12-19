package store

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/amir-saatchi/jenab/internal/id"
)

// A pipeline as the agent saves it; the store keeps its YAML as it is.
const dailyPipeline = `version: 1
id: daily_btc
description: Daily BTC price
trigger: { schedule: "0 8 * * *", manual: true }
steps:
  - { id: price, use: http.get, with: { url: "https://api.example.com/btc" } }
`

func savePipeline(t *testing.T, p *ProjectDB, s ConfigSave) ConfigWrite {
	t.Helper()
	s.Kind = KindPipeline
	if s.ID == "" {
		s.ID = "daily_btc"
	}
	if s.YAML == "" {
		s.YAML = dailyPipeline
	}
	w, err := p.SaveConfig(context.Background(), s)
	if err != nil {
		t.Fatalf("save pipeline: %v", err)
	}
	return w
}

// Pipelines are configs of their own table: a save and a delete are in
// the change log, Undo turn takes back the save and brings back the
// deleted one, and views, pages and pipelines share their IDs (P4-02).
func TestPipelineSaveUndoDelete(t *testing.T) {
	ctx := context.Background()
	p, _ := openTestProject(t)
	w := savePipeline(t, p, ConfigSave{Title: "Daily BTC price", Source: msg("t1")})
	if w.Op != "save" || w.Config.Kind != KindPipeline || w.Config.Type != "pipeline" || w.Config.Revision != 1 || w.Config.Paused {
		t.Fatalf("save: %+v", w)
	}
	if c := lastChangeOf(t, p, w.Change); c.Target != "pipeline:daily_btc" || c.Op != "save" {
		t.Fatalf("change %+v", c)
	}
	if got, err := p.Config(ctx, "", "daily_btc"); err != nil || got.Kind != KindPipeline || got.YAML != dailyPipeline {
		t.Fatalf("read: %+v %v", got, err)
	}

	// The ID is taken for views and pages.
	if _, err := p.SaveConfig(ctx, ConfigSave{Kind: KindView, ID: "daily_btc", Type: "table", YAML: "x: 1", Source: msg("t1")}); !errors.Is(err, ErrConfigIDTaken) {
		t.Errorf("a view with the pipeline's ID: %v", err)
	}

	st, err := p.UndoState(ctx, []id.Source{msg("t1")})
	if err != nil || st.Undo.Summary() != "1 pipeline" {
		t.Fatalf("state %+v, %v", st, err)
	}
	undoOK(t, p, []id.Source{msg("t1")}, UndoOptions{})
	if _, err := p.Config(ctx, KindPipeline, "daily_btc"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("after undo: %v", err)
	}
	undoOK(t, p, []id.Source{msg("t1")}, UndoOptions{Redo: true})
	c, err := p.Config(ctx, KindPipeline, "daily_btc")
	if err != nil || c.YAML != dailyPipeline {
		t.Fatalf("after redo: %+v %v", c, err)
	}

	d, err := p.DeleteConfig(ctx, ConfigDelete{Kind: KindPipeline, ID: "daily_btc", Source: msg("t2")})
	if err != nil || d.Op != "delete" {
		t.Fatalf("delete: %+v %v", d, err)
	}
	if cs, err := p.Configs(ctx, KindPipeline); err != nil || len(cs) != 0 {
		t.Fatalf("live after delete: %v %v", cs, err)
	}
	undoOK(t, p, []id.Source{msg("t2")}, UndoOptions{})
	if c, err := p.Config(ctx, KindPipeline, "daily_btc"); err != nil || c.YAML != dailyPipeline || c.Revision != d.Config.Revision+1 {
		t.Fatalf("after undoing the delete: %+v %v", c, err)
	}
}

// Pause schedule is a change of the pipeline: its revision goes up, it is
// in the change log as pause and resume, a save keeps it, and Undo turn
// takes it back.
func TestPipelinePause(t *testing.T) {
	ctx := context.Background()
	p, _ := openTestProject(t)
	savePipeline(t, p, ConfigSave{Source: msg("t1")})

	w, err := p.SetPipelinePaused(ctx, PipelinePause{ID: "daily_btc", Paused: true, Expected: 1, Source: msg("t2")})
	if err != nil || w.Op != "pause" || !w.Config.Paused || w.Config.Revision != 2 {
		t.Fatalf("pause: %+v %v", w, err)
	}
	if c := lastChangeOf(t, p, w.Change); c.Target != "pipeline:daily_btc" || c.Op != "pause" {
		t.Fatalf("change %+v", c)
	}
	// Pausing a paused pipeline writes nothing; a stale revision is a
	// conflict; a view has no pause.
	if again, err := p.SetPipelinePaused(ctx, PipelinePause{ID: "daily_btc", Paused: true, Source: msg("t2")}); err != nil || again.Op != "" || again.Config.Revision != 2 {
		t.Errorf("pause again: %+v %v", again, err)
	}
	var conflict *ConfigConflictError
	if _, err := p.SetPipelinePaused(ctx, PipelinePause{ID: "daily_btc", Expected: 1, Source: msg("t2")}); !errors.As(err, &conflict) {
		t.Errorf("stale resume: %v", err)
	}
	saveView(t, p, msg("t1"), "btc_prices", priceView, 0)
	if _, err := p.SetPipelinePaused(ctx, PipelinePause{ID: "btc_prices", Paused: true, Source: msg("t2")}); !errors.Is(err, ErrNotFound) {
		t.Errorf("pause a view: %v", err)
	}

	// A save keeps the flag.
	revised := strings.Replace(dailyPipeline, "0 8", "0 9", 1)
	s := savePipeline(t, p, ConfigSave{YAML: revised, Expected: 2, Source: msg("t3")})
	if !s.Config.Paused || s.Config.Revision != 3 {
		t.Fatalf("save of a paused pipeline: %+v", s.Config)
	}
	undoOK(t, p, []id.Source{msg("t3")}, UndoOptions{})
	undoOK(t, p, []id.Source{msg("t2")}, UndoOptions{})
	c := configRow(t, p, KindPipeline, "daily_btc")
	if c.Paused || c.YAML != dailyPipeline || c.Revision != 5 {
		t.Fatalf("after undoing the save and the pause: %+v", c)
	}

	r, err := p.SetPipelinePaused(ctx, PipelinePause{ID: "daily_btc", Paused: false, Source: msg("t4")})
	if err != nil || r.Op != "" {
		t.Errorf("resume a running pipeline: %+v %v", r, err)
	}
	if _, err := p.SetPipelinePaused(ctx, PipelinePause{ID: "nope", Paused: true, Source: msg("t4")}); !errors.Is(err, ErrNotFound) {
		t.Errorf("pause a pipeline that isn't there: %v", err)
	}
}

// A pipeline deleted while paused and saved again starts with its
// schedule on; Undo turn of the delete brings it back paused.
func TestPipelinePauseAfterDelete(t *testing.T) {
	ctx := context.Background()
	p, _ := openTestProject(t)
	savePipeline(t, p, ConfigSave{Source: msg("t1")})
	if _, err := p.SetPipelinePaused(ctx, PipelinePause{ID: "daily_btc", Paused: true, Source: msg("t1")}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.DeleteConfig(ctx, ConfigDelete{Kind: KindPipeline, ID: "daily_btc", Source: msg("t2")}); err != nil {
		t.Fatal(err)
	}
	if c := configRow(t, p, KindPipeline, "daily_btc"); c.Paused {
		t.Errorf("the deleted pipeline's row is paused: %+v", c)
	}
	undoOK(t, p, []id.Source{msg("t2")}, UndoOptions{})
	if c, err := p.Config(ctx, KindPipeline, "daily_btc"); err != nil || !c.Paused {
		t.Fatalf("after undoing the delete: %+v %v", c, err)
	}
	if _, err := p.DeleteConfig(ctx, ConfigDelete{Kind: KindPipeline, ID: "daily_btc", Source: msg("t3")}); err != nil {
		t.Fatal(err)
	}
	w := savePipeline(t, p, ConfigSave{Source: msg("t4")})
	if w.Config.Paused {
		t.Fatalf("a pipeline saved again after its delete is paused: %+v", w.Config)
	}
	// Undo of the new save leaves the row deleted and not paused, and
	// undo of the second delete brings back the paused one.
	undoOK(t, p, []id.Source{msg("t4")}, UndoOptions{})
	if c := configRow(t, p, KindPipeline, "daily_btc"); c.Live() || c.Paused {
		t.Errorf("after undoing the new save: %+v", c)
	}
	undoOK(t, p, []id.Source{msg("t3")}, UndoOptions{})
	if c, err := p.Config(ctx, KindPipeline, "daily_btc"); err != nil || !c.Paused {
		t.Errorf("after undoing the second delete: %+v %v", c, err)
	}
}
