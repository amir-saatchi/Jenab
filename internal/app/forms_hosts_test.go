package app

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/store"
	"github.com/amir-saatchi/jenab/internal/viewwrite"
)

// formRuns keeps the inputs of the runs that forms start.
type formRuns struct{ inputs []map[string]any }

func (r *formRuns) Run(_ context.Context, _ id.Project, _ string, inputs map[string]any, _ id.Source) (id.Run, error) {
	r.inputs = append(r.inputs, maps.Clone(inputs))
	return "01JRUN", nil
}

// hostForms is a project with a form run_it over a pipeline fetch.
type hostForms struct {
	*env
	t    *testing.T
	p    id.Project
	runs formRuns
}

func newHostForms(t *testing.T) *hostForms {
	h := &hostForms{env: newEnv(t, t.TempDir()), t: t}
	h.p = formsProject(t, h.env)
	h.svc.Forms.pipelines = &h.runs
	return h
}

func (h *hostForms) db(f func(ctx context.Context, db *store.ProjectDB) error) {
	h.t.Helper()
	if err := open(context.Background(), h.pm, h.p, func(p *project.Project) error { return f(context.Background(), p.DB) }); err != nil {
		h.t.Fatal(err)
	}
}

// pipeline saves fetch, whose request goes to url.
func (h *hostForms) pipeline(url string) id.Change {
	h.t.Helper()
	return h.save(store.KindPipeline, "fetch", "", "version: 1\nid: fetch\ntrigger: { manual: true }\ninputs:\n  u: { type: string }\n  doc: { type: string, default: x }\nsteps:\n"+
		"  - { id: g, use: http.get, with: { url: \""+url+"\" } }\n")
}

// form saves run_it, with field as the rest of its field u and more as
// further fields.
func (h *hostForms) form(field, more string) id.Change {
	h.t.Helper()
	return h.save(store.KindView, "run_it", "form", "version: 1\nid: run_it\ntitle: Run\ntype: form\nfields:\n  - { field: u, "+field+" }\n"+more+
		"submit: { action: run_pipeline, pipeline: fetch }\n")
}

func (h *hostForms) save(kind store.ConfigKind, cid, typ, yaml string) (c id.Change) {
	h.t.Helper()
	h.db(func(ctx context.Context, db *store.ProjectDB) error {
		w, err := db.SaveConfig(ctx, store.ConfigSave{Kind: kind, ID: cid, Type: typ, Title: cid, YAML: yaml, Source: id.SourceUser})
		c = w.Change
		return err
	})
	return c
}

func (h *hostForms) answer(host string, g chat.Grant) {
	h.t.Helper()
	h.db(func(ctx context.Context, db *store.ProjectDB) error {
		return db.RecordApproval(ctx, store.Approval{ID: id.Approval(id.New()), Kind: "host", Target: host, Answer: g, Source: id.SourceUser})
	})
}

func (h *hostForms) undo(c id.Change) {
	h.t.Helper()
	h.db(func(ctx context.Context, db *store.ProjectDB) error {
		_, err := db.UndoChange(ctx, c, store.UndoOptions{})
		return err
	})
}

// submit submits run_it with u, and checks that it ran with u, or was
// refused for host and started nothing.
func (h *hostForms) submit(u, host string) {
	h.t.Helper()
	before := len(h.runs.inputs)
	sub, err := h.svc.Forms.Submit(context.Background(), h.p, "run_it", nil, map[string]viewwrite.Value{"u": {Text: u}})
	if err != nil {
		h.t.Fatal(err)
	}
	started := h.runs.inputs[before:]
	if host == "" {
		if !sub.OK() || sub.Run == "" || len(started) != 1 || started[0]["u"] != u {
			h.t.Errorf("submit %s: %+v, started %v", u, sub, started)
		}
		return
	}
	if want := "The form run_it makes its pipeline call " + host + ", not approved for this project. Ask the agent to save the form again: you can allow it then."; sub.Problem != want {
		h.t.Errorf("problem %q, want %q", sub.Problem, want)
	}
	if len(started) != 0 || sub.Run != "" || sub.Notice != "" {
		h.t.Errorf("a refused submit started %v: %+v", started, sub)
	}
}

const inputURL = "${{ inputs.u }}"

// A form doesn't run its pipeline while a host it writes out isn't
// approved (6.7), wherever the form has it and however that came about.
func TestSubmitNeedsApprovedHosts(t *testing.T) {
	for name, field := range map[string]string{
		"a default":        `control: text, default: "https://a.example/x"`,
		"an option":        `control: select, options: ["https://a.example/x", "https://b.example/y"]`,
		"an options query": `control: select, options: { query: "SELECT 'https://a.example/x' UNION SELECT 'https://b.example/y'" }`,
	} {
		t.Run(name, func(t *testing.T) {
			h := newHostForms(t)
			h.pipeline(inputURL)
			h.form(field, "")
			h.answer("b.example", chat.GrantAlways)
			h.submit("https://a.example/x", "a.example")
			h.answer("a.example", chat.GrantAlways)
			h.submit("https://a.example/x", "")
			h.answer("a.example", chat.GrantDeny) // taken back
			h.submit("https://a.example/x", "a.example")
		})
	}
}

func TestSubmitAfterUndo(t *testing.T) {
	h := newHostForms(t)
	h.answer("b.example", chat.GrantAlways)
	h.pipeline(inputURL)
	h.form(`control: text, default: "https://a.example/x"`, "")
	c := h.form(`control: text, default: "https://b.example/x"`, "")
	h.submit("https://b.example/x", "")
	h.undo(c)
	h.submit("https://a.example/x", "a.example")

	// The pipeline's old version may be the one that reads the input.
	c = h.pipeline("https://b.example/${{ inputs.u }}")
	h.submit("https://a.example/x", "")
	h.undo(c)
	h.submit("https://a.example/x", "a.example")
}

// What the user types needs no approval, and a form whose pipeline takes
// no host from an input isn't checked.
func TestSubmitOfOtherHosts(t *testing.T) {
	h := newHostForms(t)
	h.pipeline(inputURL)
	h.form(`control: text`, "")
	h.submit("https://typed.example/x", "")
	h.answer("a.example", chat.GrantAlways)
	h.form(`control: text, default: "https://a.example/x"`, "")
	h.submit("https://typed.example/x", "")

	h.pipeline("https://b.example/${{ inputs.u }}")
	h.form(`control: text, default: "https://new.example/x"`, "")
	h.submit("https://new.example/x", "")
}

// A refused submit keeps nothing: the file uploaded for it goes.
func TestRefusedSubmitRemovesItsUpload(t *testing.T) {
	ctx := context.Background()
	h := newHostForms(t)
	h.pipeline(inputURL)
	h.form(`control: text, default: "https://a.example/x"`, "  - { field: doc, control: file, prefix: invoices.2026/ }\n")
	file := filepath.Join(t.TempDir(), "note.txt")
	if err := os.WriteFile(file, []byte("a note"), 0o600); err != nil {
		t.Fatal(err)
	}
	up, err := h.svc.Forms.Upload(ctx, h.p, "run_it", "doc", file, nil)
	if err != nil {
		t.Fatal(err)
	}
	sub, err := h.svc.Forms.Submit(ctx, h.p, "run_it", nil, map[string]viewwrite.Value{"u": {Text: "https://a.example/x"}, "doc": {Text: up.Key}})
	if err != nil || sub.OK() || len(sub.Removed) != 1 || sub.Removed[0] != "doc" || len(h.runs.inputs) != 0 {
		t.Errorf("%+v, %v, started %v", sub, err, h.runs.inputs)
	}
	h.db(func(ctx context.Context, db *store.ProjectDB) error {
		if _, err := db.HeadObject(ctx, up.Key); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("the upload stays: %v", err)
		}
		return nil
	})
}

// A file field whose prefix would be a URL's host is found when the form
// is opened and when it is submitted, as after an undo.
func TestFilePrefixAsHostIsRefused(t *testing.T) {
	ctx := context.Background()
	h := newHostForms(t)
	h.pipeline("https://${{ inputs.u }}")
	h.form(`control: file, prefix: a.example/`, "")
	h.answer("a.example", chat.GrantAlways)
	_, oerr := h.svc.Forms.Open(ctx, h.p, "run_it", nil)
	_, serr := h.svc.Forms.Submit(ctx, h.p, "run_it", nil, map[string]viewwrite.Value{"u": {Text: "a.example/report.pdf"}})
	for what, err := range map[string]error{"open": oerr, "submit": serr} {
		var ue *UIError
		if !errors.As(err, &ue) || ue.Kind != KindInvalid || !strings.Contains(ue.Message, "a file field can't give") {
			t.Errorf("%s: %v", what, err)
		}
	}
	if len(h.runs.inputs) != 0 {
		t.Errorf("started %v", h.runs.inputs)
	}
}
