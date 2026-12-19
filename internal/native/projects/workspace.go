package projects

import (
	"errors"
	"strings"

	"github.com/amir-saatchi/jenab/internal/app"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/native/kit"
	"github.com/amir-saatchi/jenab/internal/native/state"
)

// pageWorkspace is the workspace's section (SPEC 5.12, 8.5).
const pageWorkspace = "Workspace folder"

// Texts of the workspace section.
const (
	workspaceText = "A folder on this computer, such as a code repository, that the agent can read but not change. " +
		"Its path stays on this computer: it isn't kept in the project or its exports. " +
		"Files ignored by .gitignore, the .git folder, binary files and the blocked files below are left out."
	blockedText = "Files the agent never reads, as .gitignore patterns: .env* is every name that starts with .env, " +
		"secrets/ a folder. A line with ! lets a file through again."
	patternAdvice = "One pattern, such as *.secret or config/local.json."
)

// workspace is the project's linked folder and its blocked list.
func (s *Screens) workspace(c *kit.Context, p id.Project) {
	st := s.Stores
	w, loaded := st.Workspaces.ByProject[p]
	busy := st.Workspaces.Busy[p]
	kit.SettingsSection(c, pageWorkspace, workspaceText, func() {
		kit.FactRow(c, "Folder", func() {
			switch {
			case !loaded:
			case w.Folder == "":
				kit.Text(c, "None linked").FontSize(14).TextColor(kit.TokensOf(c).MutedForeground)
			default:
				kit.Path(c, w.Folder).SingleLine().Shrink(1)
			}
		}, func() {
			if pick := st.Pages.PickFolder; pick != nil {
				label := "Link a folder…"
				if w.Folder != "" {
					label = "Change…"
				}
				b := kit.ActionButton(c, kit.IconFolder, label, kit.Outline, false)
				if kit.Disable(b, busy || !loaded).Clicked() && loaded && !busy {
					if dir := pick("Choose the folder to link", w.Folder); dir != "" {
						s.linkProblem = ""
						st.Workspaces.Link(p, dir, s.workspaceDone(&s.linkProblem, nil))
					}
				}
			}
			if w.Folder != "" && kit.Disable(kit.Button(c, "Unlink", kit.Outline), busy).Clicked() && !busy {
				s.linkProblem = ""
				st.Workspaces.Link(p, "", s.workspaceDone(&s.linkProblem, nil))
			}
		})
		if s.linkProblem != "" {
			kit.Alert(c, kit.Amber, s.linkProblem, "")
		}
		if loaded {
			s.blocked(c, p, w, busy)
		}
	})
}

// blocked is the blocked list: each pattern with Remove, a field to add
// one, and going back to the default list.
func (s *Screens) blocked(c *kit.Context, p id.Project, w app.WorkspaceInfo, busy bool) {
	st := s.Stores
	kit.Subheading(c, "Blocked files")
	kit.Hint(c, blockedText)
	if len(w.Blocked) > 0 {
		// Short patterns, many of them: chips in a wrapping row keep the
		// page short.
		kit.Row(c).Gap(6).Wrap().AlignItems(kit.Center).Children(func() {
			for _, b := range w.Blocked {
				kc := c.Key("blocked:" + b)
				kit.ItemChip(kc, b, func() {
					kit.Path(kc, b)
					remove := kit.IconButton(kc, kit.IconX, "Remove "+b, kit.Ghost).Size(22, 22)
					if kit.Disable(remove, busy).Clicked() && !busy {
						st.Workspaces.SetBlocked(p, state.WithoutPattern(w.Blocked, b), s.workspaceDone(&s.patternProblem, nil))
					}
				})
			}
		})
	} else {
		kit.Hint(c, "Nothing is blocked: the agent can read every file the rules above leave in.")
	}
	kit.Field(c, "Add a pattern", patternAdvice, s.patternProblem, func() {
		kit.Row(c).Gap(8).AlignItems(kit.Center).Children(func() {
			in := kit.PathInput(c, &s.pattern, "Add a pattern").Placeholder("*.secret").Grow(1)
			if in.Changed() {
				s.patternProblem = ""
			}
			add := kit.ActionButton(c, kit.IconPlus, "Block", kit.Outline, false)
			clicked := kit.Disable(add, busy || strings.TrimSpace(s.pattern) == "").Clicked()
			if (clicked || in.Submitted()) && !busy && strings.TrimSpace(s.pattern) != "" {
				text := s.pattern
				st.Workspaces.SetBlocked(p, state.WithPattern(w.Blocked, text), s.workspaceDone(&s.patternProblem, func() {
					if s.pattern == text {
						s.pattern = ""
					}
				}))
			}
		})
	})
	if !w.Default {
		reset := kit.Button(c, "Use the default list", kit.Outline).AlignSelf(kit.Start)
		if kit.Disable(reset, busy).Clicked() && !busy {
			st.Workspaces.SetBlocked(p, nil, s.workspaceDone(&s.patternProblem, nil))
		}
	}
}

// workspaceDone takes a change's end: a refusal the user can fix shows in
// problem, other errors in a toast; ok runs after a success.
func (s *Screens) workspaceDone(problem *string, ok func()) func(error) {
	return func(err error) {
		if err == nil {
			if ok != nil {
				ok()
			}
			return
		}
		if ue, isUI := errors.AsType[*app.UIError](err); isUI && ue.Kind == app.KindInvalid {
			*problem = ue.Message
			return
		}
		s.Stores.Error(err)
	}
}
