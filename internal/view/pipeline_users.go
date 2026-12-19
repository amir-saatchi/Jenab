package view

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/amir-saatchi/jenab/internal/store"
)

// PipelineUsers checks the views, forms and pages that run the pipeline
// src against it, as if it were saved: a save that adds an input without
// a default, or takes away one a form gives, breaks them (step 3). It
// gives a line for each issue the new pipeline brings to one of them,
// naming it; none when they all still work. The issues they have with
// the saved pipeline, or without it, aren't counted.
func (v *Validator) PipelineUsers(ctx context.Context, src string) ([]string, error) {
	p, _ := ParsePipeline([]byte(src))
	if p == nil || p.ID == "" || v.Env == nil {
		return nil, nil
	}
	var all []store.Config
	for _, k := range []store.ConfigKind{store.KindView, store.KindPage} {
		ids, err := v.Env.IDs(ctx, k)
		if err != nil {
			return nil, err
		}
		for _, cid := range ids {
			c, ok, err := v.Env.Config(ctx, k, cid)
			if err != nil {
				return nil, err
			}
			// Only a config whose text names the pipeline can run it, so
			// only those are parsed. IDs are compared in NFC, as stored.
			if ok && strings.Contains(store.NormConfigID(c.YAML), p.ID) {
				all = append(all, c)
			}
		}
	}
	u := UsersOf(v.Reg, all, store.KindPipeline, p.ID)
	if !u.Any() {
		return nil, nil
	}
	with := *v
	with.Env = pipelineEnv{Env: v.Env, cfg: store.Config{Kind: store.KindPipeline, ID: p.ID, Type: string(store.KindPipeline), Title: p.Description, YAML: src}}
	var out []string
	for _, c := range all {
		if !slices.Contains(u.Views, c.ID) && !slices.Contains(u.Pages, c.ID) {
			continue
		}
		before, err := userIssues(ctx, v, c)
		if err != nil {
			return nil, err
		}
		after, err := userIssues(ctx, &with, c)
		if err != nil {
			return nil, err
		}
		what := string(c.Kind)
		if c.Type == "form" {
			what = "form"
		}
		for _, is := range after {
			if !slices.Contains(before, is) {
				out = append(out, fmt.Sprintf("warning: the %s %s runs it and fails with it: %s", what, c.ID, is))
			}
		}
	}
	return out, nil
}

// userIssues are the errors of the saved view or page c, as text.
func userIssues(ctx context.Context, v *Validator, c store.Config) ([]string, error) {
	var res Result
	var err error
	if c.Kind == store.KindPage {
		_, res, err = v.Page(ctx, []byte(c.YAML))
	} else {
		_, res, err = v.View(ctx, []byte(c.YAML))
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, is := range res.Errors() {
		out = append(out, is.String())
	}
	return out, nil
}

// pipelineEnv is an Env with the pipeline cfg saved, over what Env has.
type pipelineEnv struct {
	Env
	cfg store.Config
}

func (e pipelineEnv) Config(ctx context.Context, kind store.ConfigKind, cid string) (store.Config, bool, error) {
	if (kind == store.KindPipeline || kind == "") && store.NormConfigID(cid) == e.cfg.ID {
		return e.cfg, true, nil
	}
	return e.Env.Config(ctx, kind, cid)
}

func (e pipelineEnv) IDs(ctx context.Context, kind store.ConfigKind) ([]string, error) {
	ids, err := e.Env.IDs(ctx, kind)
	if err == nil && kind == store.KindPipeline && !slices.Contains(ids, e.cfg.ID) {
		ids = append(ids, e.cfg.ID)
	}
	return ids, err
}

func (e pipelineEnv) PrepareWrite(ctx context.Context, q string) error {
	if w, ok := e.Env.(WritePreparer); ok {
		return w.PrepareWrite(ctx, q)
	}
	return nil
}
