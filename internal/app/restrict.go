package app

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/amir-saatchi/jenab/internal/appinfo"
	"github.com/amir-saatchi/jenab/internal/config"
)

// What makes the app safer, such as Pause all or turning other apps off,
// doesn't wait for config.yaml: when the file can't be saved it is in force
// at once, for this run, and the next save that works writes it (TASK-102).

// restriction is a guarding setting in force that isn't saved yet: the one
// at path, as s has it.
type restriction struct {
	path string
	s    config.Settings
}

// restrict puts in force what fn makes stricter, after its save failed with
// err. What else fn changes is refused with the save. It returns whether
// anything changed, and the error for the user, which says what is in
// force.
func (s *Settings) restrict(fn func(*config.Settings) error, chosen [][]string, err error) (changed bool, _ error) {
	next, live := cloned(s.s), s.s
	if fn(&next) != nil {
		return false, err
	}
	// The doubts are the file's, not the user's choice. Pause all is one also
	// while every schedule is paused for a doubt.
	next.MCPOffUnread = false
	next.Scheduler.PausedUnread = live.Scheduler.PausedUnread && !has(chosen, "scheduler", "paused")
	paths := live.Tighten(next)
	if len(paths) == 0 {
		return false, err
	}
	was := s.s
	s.s = live
	if errors.Is(err, errReadBack) {
		return true, err // the file has it
	}
	var what []string
	for _, p := range paths {
		r := restriction{path: p, s: next}
		// Only the projects added: the file's own list may change by hand.
		r.s.MCPOff = slices.DeleteFunc(slices.Clone(next.MCPOff), func(p string) bool { return slices.Contains(was.MCPOff, p) })
		s.waiting = append(s.waiting, r)
		what = append(what, inForce(p, live))
	}
	ue, ok := errors.AsType[*UIError](err)
	if !ok {
		ue = &UIError{Kind: KindInternal, Message: "Nothing was saved.", Details: err.Error()}
	}
	said := *ue
	text := strings.Join(what, ", ")
	said.Message = strings.ToUpper(text[:1]) + text[1:] + ", but only until " + appinfo.Name + " closes. " + ue.Message
	return true, &said
}

// allProblems are the problems with a note for each restriction that isn't
// saved.
func (s *Settings) allProblems() []config.Problem {
	ps := slices.Clone(s.problems)
	var noted []string
	for _, r := range s.waiting {
		if slices.Contains(noted, r.path) {
			continue
		}
		noted = append(noted, r.path)
		ps = append(ps, config.Problem{Path: r.path, Msg: inForce(r.path, s.s) + ", but only until " + appinfo.Name +
			" closes, since config.yaml couldn't be saved. The next save that works writes it"})
	}
	return ps
}

// inForce says what the guarding setting at path does in s.
func inForce(path string, s config.Settings) string {
	switch path {
	case "scheduler.paused":
		return "every schedule is paused"
	case "mcp":
		if s.MCPOn() {
			return "other apps (MCP) can only read"
		}
		return "other apps (MCP) are off"
	case "mcp_ask":
		if s.MCPAsk == config.MCPAskEvery {
			return "every change by another app is asked about"
		}
		return "changes by other apps are asked about"
	case "mcp_off":
		return "the project is kept from other apps"
	case "approvals.default_level":
		return "new projects get the approval level " + s.Approvals.DefaultLevel
	case "scheduler.run_preview_days":
		return fmt.Sprintf("the previews of runs are kept for %d days", s.Scheduler.RunPreviewDays)
	case "scheduler.run_keep_days":
		return fmt.Sprintf("runs are kept for %d days", s.Scheduler.RunKeepDays)
	default: // downloads.allowed_mime
		return "pipelines download fewer types of files"
	}
}
