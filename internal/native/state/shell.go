package state

import (
	"math"
	"slices"
	"strings"

	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/uistate"
)

// Docked is what the main area shows next to the chat. Files come first;
// pages and pipelines add their kinds (SPEC 5.9).
type Docked struct {
	Kind string // "file" or "page"
	Key  string // a file's key or a page's ID
	// Filters are a page's filter values as a JSON object, as open_page
	// gave them; "" for its defaults.
	Filters string
}

// DockSide is the side the dock is on, as a chat's layout keeps it.
type DockSide = uistate.Side

const (
	DockLeft  = uistate.SideLeft
	DockRight = uistate.SideRight
)

// MinDock is the narrowest the dock gets, and the narrowest the main area
// next to it gets (SPEC 5.12).
const MinDock = 320

// ClampWidth keeps the dock at least MinDock wide and leaves the main area
// as much; a box too narrow for both gives the dock MinDock.
func ClampWidth(px, box float64) float64 {
	return math.Max(MinDock, math.Min(px, box-MinDock))
}

// RightTab is the right sidebar's tab (SPEC 5.9), as a chat's layout
// keeps it.
type RightTab = uistate.Tab

const (
	TabPages     = uistate.TabPages
	TabPipelines = uistate.TabPipelines
	TabFiles     = uistate.TabFiles
	TabLinks     = uistate.TabLinks
)

// MemoryFocus is a memory section to open for editing in the settings, the
// [edit] of a chat's chip (SPEC 3.3): its project and target,
// memory:<scope>/<section>. The settings page that shows it clears it.
type MemoryFocus struct {
	Project id.Project
	Target  string
}

// Shell is what is open in the shell besides the main area: the dock
// (state/dock.ts), the overlays and tabs (ui.ts) and the Files panel's
// place (files.ts). What is docked, and whether the chat is hidden,
// belong to each chat; the dock's side and width to the project, its last
// choice (SPEC 5.9, 5.12). It lives for the session.
type Shell struct {
	Open       map[ChatRef]Docked
	ChatHidden map[ChatRef]bool
	Drawer     map[ChatRef]bool // the chat's drawer below 900 px
	Side       map[id.Project]DockSide
	Width      map[id.Project]int // px; none is a third
	// ListShown is the user's choice to show the chat list while something
	// is docked; it hides by default then (SPEC 5.12).
	ListShown bool

	NewProject bool
	// The overlays below 900 px (SPEC 5.12): the rail with the chats, and
	// the right sidebar.
	LeftOverlay, RightOverlay bool
	MemoryFocus               *MemoryFocus
	// RightTab is the right sidebar's tab, and RightHidden the user's
	// choice to hide the sidebar, from its open tab's icon in the bar
	// (TASK-063).
	RightTab    RightTab
	RightHidden bool

	// Folder is the Files panel's folder by project: "" for the top, else
	// ending in "/". Rev counts the changes made from the app, by project,
	// so the panel lists the folder again.
	Folder map[id.Project]string
	Rev    map[id.Project]int

	// Undocked is called after something docked was closed or replaced,
	// so what was open there can close too; nil for nothing. The Stores
	// close the pages no chat docks any more (OpenPages.Keep).
	Undocked func()
	// Touched is called with each chat whose dock changed, so its layout
	// is saved (P3-10); nil for none.
	Touched func(ChatRef)
}

// undocked calls Undocked.
func (s *Shell) undocked() {
	if s.Undocked != nil {
		s.Undocked()
	}
}

func (s *Shell) touched(c ChatRef) {
	if s.Touched != nil {
		s.Touched(c)
	}
}

// NewShell is the shell as the app starts.
func NewShell() *Shell {
	return &Shell{
		Open: map[ChatRef]Docked{}, ChatHidden: map[ChatRef]bool{}, Drawer: map[ChatRef]bool{},
		Side: map[id.Project]DockSide{}, Width: map[id.Project]int{},
		RightTab: TabPages, Folder: map[id.Project]string{}, Rev: map[id.Project]int{},
	}
}

// RightOpen reports whether the right sidebar shows tab t: in a narrow
// window, its overlay; else the sidebar beside the chat.
func (s *Shell) RightOpen(t RightTab, narrow bool) bool {
	if narrow {
		return s.RightOverlay && s.RightTab == t
	}
	return !s.RightHidden && s.RightTab == t
}

// ToggleRight is a click on tab t's icon in the bar: it opens the right
// sidebar on t, or hides it when it shows t already. In a narrow window
// the sidebar is the overlay.
func (s *Shell) ToggleRight(t RightTab, narrow bool) {
	open := !s.RightOpen(t, narrow)
	s.RightTab = t
	if narrow {
		s.RightOverlay = open
	} else {
		s.RightHidden = !open
	}
}

// ShowRight opens the right sidebar on tab t, in a wide window; a narrow
// one shows it when the user opens the overlay.
func (s *Shell) ShowRight(t RightTab) {
	s.RightTab, s.RightHidden = t, false
}

// Dock shows d next to the chat shown. Docking into a chat with nothing
// docked hides the chat list again.
func (s *Shell) Dock(c ChatRef, d Docked) {
	if _, ok := s.Open[c]; !ok {
		s.ListShown = false
	}
	s.DockAside(c, d)
}

// DockAside docks d next to a chat not shown (P3-10 review): the chat
// list's choice, which is the chat shown's, stays.
func (s *Shell) DockAside(c ChatRef, d Docked) {
	old, ok := s.Open[c]
	s.Open[c] = d
	s.Drawer[c] = false
	s.touched(c)
	if ok && (old.Kind != d.Kind || old.Key != d.Key) {
		s.undocked()
	}
}

// Close closes what is docked next to the chat.
func (s *Shell) Close(c ChatRef) {
	delete(s.Open, c)
	s.ChatHidden[c] = false
	s.Drawer[c] = false
	s.touched(c)
	s.undocked()
}

// Prune drops what the shell keeps for the chats of project p not in keep
// (Nav.Keep): the chats a new chat list doesn't have, but the chat shown
// and the chats made since the list was read.
func (s *Shell) Prune(p id.Project, keep []id.Chat) {
	gone := func(c ChatRef) bool { return c.Project == p && !slices.Contains(keep, c.Chat) }
	for _, m := range []map[ChatRef]bool{s.ChatHidden, s.Drawer} {
		for c := range m {
			if gone(c) {
				delete(m, c)
			}
		}
	}
	for c := range s.Open {
		if gone(c) {
			delete(s.Open, c)
		}
	}
	s.undocked()
}

// CloseFile closes key wherever it is open in project, as after a delete.
func (s *Shell) CloseFile(p id.Project, key string) { s.closeDocked(p, "file", key) }

// ClosePage closes the page wherever it is open in project, in every
// chat, as after a delete (SPEC 5.9).
func (s *Shell) ClosePage(p id.Project, page string) { s.closeDocked(p, "page", page) }

func (s *Shell) closeDocked(p id.Project, kind, key string) {
	for c, d := range s.Open {
		if d.Kind == kind && d.Key == key && c.Project == p {
			delete(s.Open, c)
			s.ChatHidden[c] = false
			s.touched(c)
		}
	}
	s.undocked()
}

// Swap moves the project's dock to the other side.
func (s *Shell) Swap(p id.Project) {
	if s.Side[p] == DockLeft {
		s.Side[p] = DockRight
	} else {
		s.Side[p] = DockLeft
	}
}

// SetWidth sets the project's dock width, in whole pixels.
func (s *Shell) SetWidth(p id.Project, px float64) { s.Width[p] = int(math.Round(px)) }

// SetFolder sets the Files panel's folder.
func (s *Shell) SetFolder(p id.Project, prefix string) {
	if prefix != "" && !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}
	s.Folder[p] = prefix
}

// Changed tells the Files panel the project's bucket changed from the app.
func (s *Shell) Changed(p id.Project) { s.Rev[p]++ }
