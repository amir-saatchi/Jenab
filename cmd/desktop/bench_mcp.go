//go:build bench

package main

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/amir-saatchi/jenab/internal/app"
	"github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/config"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/native/state"
	"github.com/amir-saatchi/jenab/internal/store"
)

// The MCP routes (TASK-086): what waits for the user from other apps,
// and the answers and undos a person gives with the card's buttons and
// the project settings' list. They go through the UI's own store, as the
// buttons do; a click on the buttons themselves goes through /click.

func init() {
	benchRoutes = append(benchRoutes, func(b *bench, mux *http.ServeMux) {
		mux.HandleFunc("GET /mcp", b.mcpState)
		mux.HandleFunc("POST /mcp/answer", b.mcpAnswer)
		mux.HandleFunc("POST /mcp/changes", b.mcpChanges)
		mux.HandleFunc("POST /mcp/undo", b.mcpUndo)
		mux.HandleFunc("POST /mcp/setting", b.mcpSetting)
	})
}

type benchCard struct {
	ID      string   `json:"id"`
	Client  string   `json:"client"`
	Project string   `json:"project"`
	Ask     string   `json:"ask"`
	Options []string `json:"options"`
	// Detached: no call waits for the card now.
	Detached bool `json:"detached"`
}

type benchMCP struct {
	Waiting []benchCard `json:"waiting"`
	// Changes are the shown project's changes from other apps, once read.
	Changes []app.MCPChange `json:"changes,omitempty"`
	// Place is the view shown, as "project-settings".
	Place string `json:"place"`
}

// mcpState lists the cards that wait and, when project settings are
// shown, that project's changes from other apps.
func (b *bench) mcpState(w http.ResponseWriter, r *http.Request) {
	var s benchMCP
	b.ui(func() {
		for _, x := range b.st.MCP.Waiting {
			c := benchCard{ID: x.ID, Client: x.Client, Project: x.ProjectName, Ask: x.Card.Ask, Detached: x.Detached}
			for _, o := range x.Card.Options {
				c.Options = append(c.Options, string(o.Grant)+": "+o.Label)
			}
			s.Waiting = append(s.Waiting, c)
		}
		if pl := b.st.Nav.Current(); pl != nil {
			s.Place = string(pl.View)
			if pl.View == state.ViewProjectSettings {
				s.Changes = b.st.MCP.Changes[pl.Project]
			}
		}
	})
	json.NewEncoder(w).Encode(s)
}

// mcpAnswer answers the first card that waits with grant (once, always
// or deny), as its button does; note goes with a Deny.
func (b *bench) mcpAnswer(w http.ResponseWriter, r *http.Request) {
	g, note := chat.Grant(r.URL.Query().Get("grant")), r.URL.Query().Get("note")
	var wid string
	b.ui(func() {
		if len(b.st.MCP.Waiting) == 0 {
			return
		}
		x := b.st.MCP.Waiting[0]
		for _, o := range x.Card.Options {
			if o.Grant == g {
				wid = x.ID
			}
		}
		if wid != "" {
			mark("mcp answer %s %s", wid, g)
			*b.st.MCP.Note(wid) = note
			b.st.MCP.Answer(wid, g)
		}
	})
	if wid == "" {
		http.Error(w, "no card waits with the option "+string(g), http.StatusNotFound)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// mcpSetting sets Other apps (MCP) to mode (off, read or change) and,
// with ask, Ask before changes (never, always or every), as Settings ›
// General does (TASK-087). It answers once the setting is saved.
func (b *bench) mcpSetting(w http.ResponseWriter, r *http.Request) {
	mode, ask := r.URL.Query().Get("mode"), r.URL.Query().Get("ask")
	var done <-chan error
	b.ui(func() {
		mark("mcp setting %s %s", mode, ask)
		done = b.st.Settings.Edit(func(c *config.Settings) {
			if mode != "" {
				c.MCP = mode
			}
			if ask != "" {
				c.MCPAsk = ask
			}
		})
	})
	select {
	case err := <-done:
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	case <-time.After(10 * time.Second):
		http.Error(w, "the setting wasn't saved in 10 s", http.StatusGatewayTimeout)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// mcpChanges opens the settings of the project named name at "Changes
// from other apps", and answers once its list is read.
func (b *bench) mcpChanges(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	var p id.Project
	b.ui(func() {
		for _, it := range b.st.Projects.List {
			if it.Name == name {
				p = it.ID
			}
		}
		if p != "" {
			mark("mcp changes %s", name)
			delete(b.st.MCP.Changes, p)
			b.st.Nav.Go(state.Place{View: state.ViewProjectSettings, Project: p, Section: "Changes from other apps"})
		}
	})
	if p == "" {
		http.Error(w, "no project "+name, http.StatusNotFound)
		return
	}
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		var cs []app.MCPChange
		loaded := false
		b.ui(func() { cs, loaded = b.st.MCP.Changes[p] })
		if loaded {
			json.NewEncoder(w).Encode(cs)
			return
		}
	}
	http.Error(w, "the list wasn't read in 10 s", http.StatusGatewayTimeout)
}

// mcpUndo undoes the shown project's change (redo=1 makes it again), as
// the list's button does, and answers with the list read after it.
func (b *bench) mcpUndo(w http.ResponseWriter, r *http.Request) {
	c, redo := id.Change(r.URL.Query().Get("change")), r.URL.Query().Get("redo") == "1"
	res := make(chan error, 1)
	var p id.Project
	b.ui(func() {
		pl := b.st.Nav.Current()
		if pl == nil || pl.View != state.ViewProjectSettings {
			return
		}
		p = pl.Project
		mark("mcp undo %s redo=%v", c, redo)
		b.st.MCP.Undo(p, c, redo, func(_ store.UndoResult, err error) { res <- err })
	})
	if p == "" {
		http.Error(w, "project settings aren't shown", http.StatusConflict)
		return
	}
	select {
	case err := <-res:
		if err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
	case <-time.After(10 * time.Second):
		http.Error(w, "the undo didn't end in 10 s", http.StatusGatewayTimeout)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
