package state

import (
	"context"
	"errors"
	"slices"

	"github.com/amir-saatchi/jenab/internal/app"
	"github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/store"
)

// MCPAPI is what MCP reads and asks; *app.MCPService has it. Nothing of
// it is offered over MCP: only the app's own UI answers a write, lists
// the changes and undoes them (SPEC 8.12).
type MCPAPI interface {
	Waiting(ctx context.Context) ([]app.MCPApproval, error)
	Answer(ctx context.Context, wid string, version int, g chat.Grant, note string) error
	Changes(ctx context.Context, p id.Project) ([]app.MCPChange, error)
	Undo(ctx context.Context, p id.Project, change id.Change, redo bool) (store.UndoResult, error)
}

// MCP is the writes from other apps that wait for the user, and each
// project's changes from other apps (SPEC 8.12).
type MCP struct {
	// Waiting are the writes whose cards wait, the oldest first.
	Waiting []app.MCPApproval
	// Answering is set for a card while its answer goes in.
	Answering map[string]bool
	// Notes are the Deny notes typed on the cards.
	Notes map[string]*string
	// Changes are each project's changes from other apps as last read,
	// the newest first; a project not read yet is missing.
	Changes map[id.Project][]app.MCPChange
	// Undoing is set for a change while its undo or redo runs.
	Undoing map[id.Change]bool

	api     MCPAPI
	post    Post
	onError func(error)
	seen    map[string]bool // cards already listed, so each is notified once
	loads   map[id.Project]int
	setAt   int // counts the lists set, so an older read doesn't win
}

// NewMCP makes the store; api may be nil, which shows nothing.
func NewMCP(api MCPAPI, post Post, onError func(error)) *MCP {
	return &MCP{Answering: map[string]bool{}, Notes: map[string]*string{}, Changes: map[id.Project][]app.MCPChange{},
		Undoing: map[id.Change]bool{}, api: api, post: post, onError: onError, seen: map[string]bool{}, loads: map[id.Project]int{}}
}

// Load reads the cards that wait, as at the start; new ones go to onNew.
func (m *MCP) Load(onNew func([]app.MCPApproval)) {
	if m.api == nil {
		return
	}
	seq := m.setAt
	go func() {
		ws, err := m.api.Waiting(background)
		m.post(func() {
			if err != nil {
				m.onError(err)
				return
			}
			if seq == m.setAt { // no event came meanwhile
				if n := m.Set(ws); len(n) > 0 && onNew != nil {
					onNew(n)
				}
			}
		})
	}()
}

// Set takes the list the app sent (app.EventMCPWaiting) and returns the
// cards that are new to it.
func (m *MCP) Set(ws []app.MCPApproval) []app.MCPApproval {
	m.setAt++
	m.Waiting = slices.Clone(ws)
	var fresh []app.MCPApproval
	live := map[string]bool{}
	for _, w := range ws {
		live[w.ID] = true
		if !m.seen[w.ID] {
			m.seen[w.ID] = true
			fresh = append(fresh, w)
		}
	}
	// A card that went keeps nothing behind.
	for k := range m.Notes {
		if !live[k] {
			delete(m.Notes, k)
			delete(m.Answering, k)
		}
	}
	for k := range m.seen {
		if !live[k] {
			delete(m.seen, k)
		}
	}
	return fresh
}

// Note is the Deny note typed on a card.
func (m *MCP) Note(wid string) *string {
	n := m.Notes[wid]
	if n == nil {
		n = new(string)
		m.Notes[wid] = n
	}
	return n
}

// errNotShown is an answer to a card the list doesn't show.
var errNotShown = &app.UIError{Kind: app.KindInvalid, Message: "This card isn't shown as it is now; choose again."}

// Answer answers a card. The app then sends the list without it.
func (m *MCP) Answer(wid string, g chat.Grant) {
	if m.api == nil || m.Answering[wid] {
		return
	}
	m.Answering[wid] = true
	note := ""
	if g == chat.GrantDeny && m.Notes[wid] != nil {
		note = *m.Notes[wid]
	}
	// The version of the card as drawn: options that changed since the
	// user saw them make the app refuse, and the card is drawn again. A
	// card the list doesn't have isn't answered at all: the list is read
	// again, and the user chooses on the card as it is.
	i := slices.IndexFunc(m.Waiting, func(w app.MCPApproval) bool { return w.ID == wid })
	if i < 0 {
		delete(m.Answering, wid)
		m.onError(errNotShown)
		m.Load(nil)
		return
	}
	version := m.Waiting[i].Version
	go func() {
		err := m.api.Answer(background, wid, version, g, note)
		m.post(func() {
			delete(m.Answering, wid)
			if err == nil {
				return
			}
			m.onError(err)
			if ue, ok := errors.AsType[*app.UIError](err); ok && ue.Kind == app.KindNotFound {
				// A card that is gone already leaves the list.
				m.Waiting = slices.DeleteFunc(m.Waiting, func(w app.MCPApproval) bool { return w.ID == wid })
				return
			}
			// The card still waits, maybe with other options: the permission
			// or an Always changed since it was drawn. It stays, as the app
			// draws it now, so the user can choose again.
			m.Load(nil)
		})
	}()
}

// LoadChanges reads the project's changes from other apps.
func (m *MCP) LoadChanges(p id.Project) {
	if m.api == nil {
		return
	}
	m.loads[p]++
	seq := m.loads[p]
	go func() {
		cs, err := m.api.Changes(background, p)
		m.post(func() {
			if err != nil {
				m.onError(err)
				return
			}
			if seq == m.loads[p] {
				m.Changes[p] = cs
			}
		})
	}()
}

// Changed reads the project's changes again if they are shown, after a
// write to its tables or configs.
func (m *MCP) Changed(p id.Project) {
	if _, ok := m.Changes[p]; ok {
		m.LoadChanges(p)
	}
}

// Undo undoes a change from another app, or with redo puts it back, then
// reads the list again; done gets the result.
func (m *MCP) Undo(p id.Project, c id.Change, redo bool, done func(store.UndoResult, error)) {
	if m.api == nil || m.Undoing[c] {
		return
	}
	m.Undoing[c] = true
	go func() {
		res, err := m.api.Undo(background, p, c, redo)
		m.post(func() {
			delete(m.Undoing, c)
			m.LoadChanges(p)
			if done != nil {
				done(res, err)
			} else if err != nil {
				m.onError(err)
			}
		})
	}()
}

// WaitingIn are the cards that wait for project p.
func (m *MCP) WaitingIn(p id.Project) []app.MCPApproval {
	var out []app.MCPApproval
	for _, w := range m.Waiting {
		if w.Project == p {
			out = append(out, w)
		}
	}
	return out
}
