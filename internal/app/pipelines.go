package app

import (
	"context"
	"errors"

	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/pipeline"
	"github.com/amir-saatchi/jenab/internal/store"
	"github.com/amir-saatchi/jenab/internal/viewwrite"
)

// FormPipelines is the runner behind run_pipeline in forms, page buttons
// and row actions (SPEC 5.5, 5.6, P3-06): the viewwrite.Pipelines seam. A
// run from a form's write source is a form run, any other a manual one;
// a pipeline that runs already is refused with "already running since".
type FormPipelines struct{ Runner *pipeline.Runner }

func (f FormPipelines) Run(ctx context.Context, p id.Project, pl string, inputs map[string]any, src id.Source) (id.Run, error) {
	t := pipeline.TriggerManual
	if src.Kind() == "form" {
		t = pipeline.TriggerForm
	}
	rid, err := f.Runner.Start(ctx, pipeline.Request{Project: p, Pipeline: pl, Trigger: t, Inputs: inputs, Source: src,
		Outside: store.Outside(ctx)})
	if re, ok := errors.AsType[*pipeline.RunningError](err); ok {
		return "", &viewwrite.RunningError{Pipeline: re.Pipeline, Run: re.Run, Since: re.Since}
	}
	return rid, err
}
