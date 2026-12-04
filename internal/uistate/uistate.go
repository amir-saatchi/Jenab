// Package uistate is a chat's layout as chats.ui_state keeps it (SPEC
// 5.9, P3-10): what is docked next to the chat, a page with its filter
// values or a file, whether the chat is hidden, the dock's side and
// width, the right sidebar's tab and whether the chat list shows. The
// shell (internal/native/state) saves and restores it; the scenario
// runner's page steps read and write the same JSON (P3-13 review).
package uistate

import (
	"encoding/json"
	"time"
)

// Side is the side the dock is on.
type Side string

const (
	SideLeft  Side = "left"
	SideRight Side = "right"
)

// Tab is the right sidebar's tab.
type Tab string

const (
	TabPages     Tab = "pages"
	TabPipelines Tab = "pipelines"
	TabFiles     Tab = "files"
	TabLinks     Tab = "links"
)

// Layout is a chat's ui_state.
type Layout struct {
	// Used is when the chat was last shown: a project opens at the chat
	// used last.
	Used       time.Time `json:"used,omitzero"`
	Dock       *Dock     `json:"dock,omitempty"`
	ChatHidden bool      `json:"chat_hidden,omitempty"`
	Side       Side      `json:"side,omitempty"`
	Width      int       `json:"width,omitempty"` // px; 0 is a third
	Tab        Tab       `json:"tab,omitempty"`
	ListShown  bool      `json:"list_shown,omitempty"`
}

// Dock is what is docked next to the chat: Kind "page" with the page's ID
// as Key and its filter values as a JSON object, or "file" with the
// file's key.
type Dock struct {
	Kind    string          `json:"kind"`
	Key     string          `json:"key"`
	Filters json.RawMessage `json:"filters,omitempty"`
}

// Decode reads a layout from ui_state. "" is no layout: an error, as for
// any text that isn't one.
func Decode(js string) (Layout, error) {
	var x Layout
	err := json.Unmarshal([]byte(js), &x)
	return x, err
}

// Encode is the layout as ui_state keeps it.
func (x Layout) Encode() (string, error) {
	b, err := json.Marshal(x)
	return string(b), err
}

// Page is the page docked, with its filter values; ok is false when no
// page is.
func (x Layout) Page() (page string, filters json.RawMessage, ok bool) {
	if x.Dock == nil || x.Dock.Kind != "page" || x.Dock.Key == "" {
		return "", nil, false
	}
	return x.Dock.Key, x.Dock.Filters, true
}

// DockPage docks page with its filter values (nil: its defaults) and
// shows the Pages tab, as the shell does when the user opens a page.
func (x *Layout) DockPage(page string, filters json.RawMessage) {
	x.Dock = &Dock{Kind: "page", Key: page, Filters: filters}
	x.Tab = TabPages
}
