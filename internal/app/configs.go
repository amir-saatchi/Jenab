package app

import (
	"context"
	"fmt"
	"time"

	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/store"
	"github.com/amir-saatchi/jenab/internal/view"
)

// ConfigService reads a project's views and pages (SPEC 5) for the native
// stores: the Pages tab lists the pages, and a page reads its config and
// those of its views. Changes come as the project:configs event
// (EventConfigs), for saves, deletes and undos alike. The agent saves and
// deletes them with its tools (P3-03); this service only reads.
type ConfigService struct {
	base
	projects *project.Manager
}

// ConfigItem is a view or a page in a list, without its YAML.
type ConfigItem struct {
	Kind  store.ConfigKind `json:"kind"`
	ID    string           `json:"id"`
	Type  string           `json:"type"` // table, chart, stat, form; page for a page
	Title string           `json:"title"`
	// Description is a page's description, for the Pages tab (5.9); ""
	// for a view, and for a page that doesn't parse.
	Description string    `json:"description,omitempty"`
	Revision    int       `json:"revision"`
	UpdatedAt   time.Time `json:"updated_at"`
	UpdatedBy   id.Source `json:"updated_by"`
}

// configItem is c in a list: a page with its description, read from its
// YAML, whichever kinds were asked for (a view has none).
func configItem(c store.Config) ConfigItem {
	it := ConfigItem{Kind: c.Kind, ID: c.ID, Type: c.Type, Title: c.Title, Revision: c.Revision, UpdatedAt: c.UpdatedAt, UpdatedBy: c.UpdatedBy}
	if c.Kind == store.KindPage {
		if p, err := view.ParsePage(view.Default, []byte(c.YAML)); err == nil {
			it.Description = p.Description
		}
	}
	return it
}

// checkKind refuses a kind other than view and page; "" means both when
// allowed.
func checkKind(kind store.ConfigKind, any bool) error {
	if kind == store.KindView || kind == store.KindPage || (any && kind == "") {
		return nil
	}
	return &UIError{Kind: KindInvalid, Message: "Choose views or pages.", Details: "unknown config kind " + string(kind)}
}

// List lists the project's views or pages by ID; kind "" lists both,
// views first.
func (s *ConfigService) List(ctx context.Context, p id.Project, kind store.ConfigKind) (out []ConfigItem, err error) {
	defer s.guard("config.list", &err)
	if err := checkKind(kind, true); err != nil {
		return nil, err
	}
	// Pipelines share the configs' IDs but aren't views or pages.
	kinds := []store.ConfigKind{store.KindView, store.KindPage}
	if kind != "" {
		kinds = []store.ConfigKind{kind}
	}
	out = []ConfigItem{}
	err = open(ctx, s.projects, p, func(proj *project.Project) error {
		for _, k := range kinds {
			cs, err := proj.DB.Configs(ctx, k)
			if err != nil {
				return err
			}
			for _, c := range cs {
				out = append(out, configItem(c))
			}
		}
		return nil
	})
	return out, err
}

// Read reads one view or page with its YAML; kind "" finds either. One
// that isn't there, or was deleted, is a not-found error.
func (s *ConfigService) Read(ctx context.Context, p id.Project, kind store.ConfigKind, cid string) (c store.Config, err error) {
	defer s.guard("config.read", &err)
	if err := checkKind(kind, true); err != nil {
		return c, err
	}
	err = open(ctx, s.projects, p, func(proj *project.Project) error {
		c, err = proj.DB.Config(ctx, kind, cid)
		if err == nil && kind == "" && c.Kind != store.KindView && c.Kind != store.KindPage {
			c, err = store.Config{}, fmt.Errorf("%w: %s is a %s, not a view or page", store.ErrNotFound, c.ID, c.Kind)
		}
		return err
	})
	return c, err
}
