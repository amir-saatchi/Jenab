package state

import (
	"context"
	"slices"
	"strings"

	"github.com/amir-saatchi/jenab/internal/app"
	"github.com/amir-saatchi/jenab/internal/id"
)

// WorkspaceAPI is what Workspaces reads and writes; *app.ProjectService
// has it.
type WorkspaceAPI interface {
	Workspace(ctx context.Context, p id.Project) (app.WorkspaceInfo, error)
	LinkWorkspace(ctx context.Context, p id.Project, dir string) (app.WorkspaceInfo, error)
	SetWorkspaceBlocked(ctx context.Context, p id.Project, patterns []string) (app.WorkspaceInfo, error)
}

// Workspaces is each project's workspace settings (SPEC 5.12, 8.5), as
// project settings shows them: the linked folder and the blocked list.
type Workspaces struct {
	// ByProject is each project's settings as last read or saved; a
	// project not read yet is missing.
	ByProject map[id.Project]app.WorkspaceInfo
	// Busy is set while a project's change runs; the page takes no other
	// change meanwhile.
	Busy map[id.Project]bool

	api     WorkspaceAPI
	post    Post
	onError func(error)
	// seq counts each project's reads and changes started: an answer
	// shows only if nothing started after it, so an older read never
	// hides a newer save.
	seq map[id.Project]int
}

// NewWorkspaces makes the store. A nil api reads and changes nothing.
func NewWorkspaces(api WorkspaceAPI, post Post, onError func(error)) *Workspaces {
	return &Workspaces{ByProject: map[id.Project]app.WorkspaceInfo{}, Busy: map[id.Project]bool{},
		api: api, post: post, onError: onError, seq: map[id.Project]int{}}
}

// Load reads the project's settings.
func (w *Workspaces) Load(p id.Project) {
	if w.api == nil {
		return
	}
	w.seq[p]++
	n := w.seq[p]
	go func() {
		info, err := w.api.Workspace(background, p)
		w.post(func() {
			if err != nil {
				w.onError(err)
				return
			}
			if n == w.seq[p] {
				w.ByProject[p] = info
			}
		})
	}()
}

// Link links folder dir to the project, or unlinks it when dir is "",
// and gives then the error, if any.
func (w *Workspaces) Link(p id.Project, dir string, then func(error)) {
	w.change(p, func() (app.WorkspaceInfo, error) { return w.api.LinkWorkspace(background, p, dir) }, then)
}

// SetBlocked saves the blocked list; nil goes back to the default one.
func (w *Workspaces) SetBlocked(p id.Project, patterns []string, then func(error)) {
	w.change(p, func() (app.WorkspaceInfo, error) { return w.api.SetWorkspaceBlocked(background, p, patterns) }, then)
}

func (w *Workspaces) change(p id.Project, run func() (app.WorkspaceInfo, error), then func(error)) {
	if w.api == nil || w.Busy[p] {
		return
	}
	w.Busy[p] = true
	w.seq[p]++
	n := w.seq[p]
	go func() {
		info, err := run()
		w.post(func() {
			delete(w.Busy, p)
			if err == nil && n == w.seq[p] {
				w.ByProject[p] = info
			}
			if then != nil {
				then(err)
			}
		})
	}()
}

// WithPattern is the blocked list after adding a pattern, trimmed; the Go
// side checks it.
func WithPattern(list []string, pattern string) []string {
	s := strings.TrimSpace(pattern)
	if s == "" || slices.Contains(list, s) {
		return list
	}
	return append(slices.Clone(list), s)
}

// WithoutPattern is the blocked list after removing pattern. The result
// is never nil, as nil would go back to the default list.
func WithoutPattern(list []string, pattern string) []string {
	out := slices.DeleteFunc(slices.Clone(list), func(s string) bool { return s == pattern })
	if out == nil {
		out = []string{}
	}
	return out
}
