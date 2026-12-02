package statetest

import (
	"context"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/amir-saatchi/jenab/internal/agent"
	"github.com/amir-saatchi/jenab/internal/app"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/store"
	"github.com/amir-saatchi/jenab/internal/view"
	"github.com/amir-saatchi/jenab/internal/viewrun"
)

// The projects' saved pages, the chats' layouts and the page notices,
// for the shell's tests (P3-10).

// FakePages is the Fake's saved pages, the same in every project, by ID:
// their YAML. Their views answer with the page's filters bound and no
// blocks, at once.
type FakePages struct {
	YAML map[string]string
	// Hold, when not nil, holds each read of a page until it is closed.
	Hold chan struct{}
	rev  int
	runs int
}

// Told is a page notice the stores gave the chat's agent.
type Told struct {
	Project id.Project
	Chat    id.Chat
	Text    string
}

// SavePage saves page id with its YAML.
func (f *Fake) SavePage(pid, yaml string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Pages.YAML == nil {
		f.Pages.YAML = map[string]string{}
	}
	f.Pages.YAML[pid] = yaml
}

// DeletePage deletes page id.
func (f *Fake) DeletePage(pid string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.Pages.YAML, pid)
}

// PageRuns counts the page runs started.
func (f *Fake) PageRuns() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.Pages.runs
}

// SetDefaultPage gives chat c of project p its default_page (8.6).
func (f *Fake) SetDefaultPage(p id.Project, c id.Chat, page string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.Chats[p] {
		if f.Chats[p][i].Chat.ID == c {
			f.Chats[p][i].Chat.DefaultPage = page
		}
	}
}

// Layout is chat c's saved layout, "{}" for none.
func (f *Fake) Layout(c id.Chat) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if l, ok := f.layouts[c]; ok {
		return l
	}
	return "{}"
}

// SetLayout saves chat c's layout, as an earlier run of the app did.
func (f *Fake) SetLayout(c id.Chat, layout string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.layouts == nil {
		f.layouts = map[id.Chat]string{}
	}
	f.layouts[c] = layout
}

// LayoutSaves counts the layouts saved.
func (f *Fake) LayoutSaves() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.layoutSaves
}

// TakeTold returns the page notices given so far, and forgets them.
func (f *Fake) TakeTold() []Told {
	f.mu.Lock()
	defer f.mu.Unlock()
	t := f.told
	f.told = nil
	return t
}

// Layouts is LayoutsAPI's.
func (f *Fake) Layouts(_ context.Context, p id.Project) (map[id.Chat]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[id.Chat]string{}
	for _, it := range f.Chats[p] {
		l, ok := f.layouts[it.Chat.ID]
		if !ok {
			l = "{}"
		}
		out[it.Chat.ID] = l
	}
	return out, nil
}

// SaveLayout is LayoutsAPI's.
func (f *Fake) SaveLayout(_ context.Context, p id.Project, c id.Chat, layout string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !slices.ContainsFunc(f.Chats[p], func(it app.ChatItem) bool { return it.Chat.ID == c }) {
		return &app.UIError{Kind: app.KindNotFound, Message: "There is no such chat."}
	}
	if f.layouts == nil {
		f.layouts = map[id.Chat]string{}
	}
	if f.failSaves > 0 {
		f.failSaves--
		return errors.New("the disk is full")
	}
	f.layouts[c] = layout
	f.layoutSaves++
	return nil
}

// PageOpened is LayoutsAPI's.
func (f *Fake) PageOpened(_ context.Context, p id.Project, c id.Chat, v agent.PageView) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.told = append(f.told, Told{Project: p, Chat: c, Text: v.Text()})
	return nil
}

// PageClosed is LayoutsAPI's.
func (f *Fake) PageClosed(_ context.Context, p id.Project, c id.Chat) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = append(f.closed, c)
	return nil
}

// ShownChat is the chat the agents were told the user has in front, and
// whether a file is docked next to it.
type ShownChat struct {
	Project id.Project
	Chat    id.Chat
	File    bool
}

// Shown is LayoutsAPI's.
func (f *Fake) Shown(_ context.Context, p id.Project, c id.Chat, file bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.shown = ShownChat{p, c, file}
	return nil
}

// LastShown is what Shown was told last.
func (f *Fake) LastShown() ShownChat {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.shown
}

// TakeClosed returns the chats whose page notice was dropped so far, and
// forgets them.
func (f *Fake) TakeClosed() []id.Chat {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := f.closed
	f.closed = nil
	return c
}

// FailLayoutSaves makes the next n layout saves fail.
func (f *Fake) FailLayoutSaves(n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failSaves = n
}

// pageConfigs is the Fake as the page screen's PageConfigAPI and the
// Pages tab's PageListAPI.
type pageConfigs struct{ f *Fake }

func (c pageConfigs) Read(_ context.Context, _ id.Project, kind store.ConfigKind, cid string) (store.Config, error) {
	c.f.mu.Lock()
	hold := c.f.Pages.Hold
	c.f.mu.Unlock()
	if hold != nil {
		<-hold
	}
	c.f.mu.Lock()
	defer c.f.mu.Unlock()
	y, ok := c.f.Pages.YAML[cid]
	if kind != store.KindPage || !ok {
		return store.Config{}, store.ErrNotFound
	}
	c.f.Pages.rev++
	return store.Config{Kind: kind, ID: cid, YAML: y, Revision: c.f.Pages.rev}, nil
}

func (c pageConfigs) List(_ context.Context, _ id.Project, kind store.ConfigKind) ([]app.ConfigItem, error) {
	c.f.mu.Lock()
	defer c.f.mu.Unlock()
	out := []app.ConfigItem{}
	if kind != store.KindPage && kind != "" {
		return out, nil
	}
	for _, pid := range slices.Sorted(maps.Keys(c.f.Pages.YAML)) {
		it := app.ConfigItem{Kind: store.KindPage, ID: pid, Type: "page", Title: pid, UpdatedAt: time.Unix(0, 0)}
		if p, err := view.ParsePage(view.Default, []byte(c.f.Pages.YAML[pid])); err == nil {
			it.Title, it.Description = p.Title, p.Description
		}
		out = append(out, it)
	}
	return out, nil
}

// pageViews runs a page: it binds the page's filters to the values given,
// or nil, and answers with no blocks.
type pageViews struct{ f *Fake }

func (v pageViews) Start(_ string, _ id.Project, pid string, req viewrun.PageRequest, out func(viewrun.Answer), done func(error)) {
	v.f.mu.Lock()
	v.f.Pages.runs++
	y, ok := v.f.Pages.YAML[pid]
	v.f.mu.Unlock()
	if !ok {
		done(store.ErrNotFound)
		return
	}
	p, err := view.ParsePage(view.Default, []byte(y))
	if err != nil {
		done(err)
		return
	}
	var fs []viewrun.Filter
	for _, f := range p.Filters {
		val, ok := req.Values[f.Param]
		if !ok {
			val = f.Default
		}
		fs = append(fs, viewrun.Filter{Param: f.Param, Control: f.Control, Label: f.Label, Value: val})
	}
	out(viewrun.Answer{Filters: fs})
	done(nil)
}

func (pageViews) Stop(string) {}
