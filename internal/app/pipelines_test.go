package app

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/config"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/pipeline"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/store"
	"github.com/amir-saatchi/jenab/internal/view"
	"github.com/amir-saatchi/jenab/internal/viewwrite"
)

// run_pipeline from a form goes to the runner as a form run; a second one
// while it runs is viewwrite's "already running since", and a pipeline
// that isn't there is store.ErrNotFound, which the form names (P3-06).
func TestFormPipelines(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	paths := config.Paths{Root: root, Registry: filepath.Join(root, "registry.db"), LastData: filepath.Join(root, "data-folder")}.WithDataFolder(filepath.Join(root, "data"))
	reg, err := store.OpenRegistry(ctx, paths.Registry)
	if err != nil {
		t.Fatal(err)
	}
	defer reg.Close()
	pm := project.NewManager(project.Deps{Paths: paths, Registry: reg})
	defer pm.CloseAll(ctx)
	pid, err := pm.Create(ctx, "P")
	if err != nil {
		t.Fatal(err)
	}
	p, err := pm.Open(ctx, pid)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Release()

	// web.search stands in for a step that takes a while.
	cat := view.BuiltinSteps()
	release := make(chan struct{})
	entered := make(chan struct{}, 1)
	if err := pipeline.Register(cat, "web.search", pipeline.Step{Run: func(ctx context.Context, in *pipeline.Input) (pipeline.Output, error) {
		entered <- struct{}{}
		select {
		case <-release:
			return pipeline.Output{Values: map[string]any{"results": []any{}}}, nil
		case <-ctx.Done():
			return pipeline.Output{}, ctx.Err()
		}
	}}); err != nil {
		t.Fatal(err)
	}
	src := "version: 1\nid: fetch\ntrigger: {manual: true}\nsteps:\n  - {id: s, use: web.search, with: {query: btc}}\n"
	if _, err := p.DB.SaveConfig(ctx, store.ConfigSave{Kind: store.KindPipeline, ID: "fetch", YAML: src, Source: id.SourceUser}); err != nil {
		t.Fatal(err)
	}
	appCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	runs := pipeline.New(pipeline.Deps{Context: appCtx, Projects: pm, Steps: cat, MaxParallel: 2})
	fp := FormPipelines{Runner: runs}

	rid, err := fp.Run(ctx, pid, "fetch", nil, viewwrite.Source("prices"))
	if err != nil {
		t.Fatal(err)
	}
	<-entered
	_, err = fp.Run(ctx, pid, "fetch", nil, id.SourceUser)
	var re *viewwrite.RunningError
	if !errors.As(err, &re) || re.Run != rid || re.Pipeline != "fetch" {
		t.Fatalf("second run: %v", err)
	}
	// The form shows when the running one started, in the user's zone.
	st, err := runs.Status(ctx, pid, rid)
	if err != nil || !re.Since.Equal(st.StartedAt) {
		t.Errorf("since %v, the run started %v (%v)", re.Since, st.StartedAt, err)
	}
	if m, want := re.Message(re.Since), "already running since "+re.Since.Format("15:04"); m != want {
		t.Errorf("message %q, want %q", m, want)
	}
	if _, err := fp.Run(ctx, pid, "nope", nil, id.SourceUser); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown pipeline: %v", err)
	}
	close(release)
	wctx, wcancel := context.WithTimeout(ctx, 20*time.Second)
	defer wcancel()
	st, err = runs.WaitRun(wctx, pid, rid)
	if err != nil || st.State != "success" || st.Trigger != pipeline.TriggerForm || st.StartedBy != "form:prices" {
		t.Fatalf("status %+v, %v", st, err)
	}
	row, err := p.DB.Run(ctx, rid)
	if err != nil || row.Trigger != "form" || row.StartedBy != "form:prices" {
		t.Errorf("run %+v, %v", row, err)
	}
	runs.Refuse()
	if err := runs.Wait(wctx); err != nil {
		t.Error(err)
	}
}
