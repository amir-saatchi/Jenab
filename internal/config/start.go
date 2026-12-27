package config

import "slices"

// Start is what the start of the app takes from config.yaml.
type Start struct {
	Settings Settings
	Problems []Problem
	Paths    Paths // with the data folder to use
	// Default is the default data folder.
	Default string
	// Recorded is on when Paths.LastData names a data folder.
	Recorded bool
	// Wrong is on when config.yaml, or its data_folder, can't be used; off
	// for a file that is gone or has none.
	Wrong bool
	// Unread is on when config.yaml is there and couldn't be read or
	// parsed.
	Unread bool
}

// LoadStart reads config.yaml for the start of the app and picks the data
// folder. When the file gives none, because it can't be read, is gone, or
// has no data_folder that can be used, that is no wish to move the
// projects: the app keeps the data folder the projects were last all in
// (p.LastData), or the default with no record, and app.MoveAtStart moves
// nothing.
func LoadStart(p Paths) Start {
	s, probs, err := LoadSettings(p.Settings)
	if err != nil {
		probs = []Problem{unreadable(p.Settings, err)}
	}
	st := Start{Settings: s, Problems: probs, Paths: p, Default: p.DataFolder, Unread: err != nil}
	if !s.DataFolderUnset {
		st.Paths = p.WithDataFolder(s.DataFolder)
		return st
	}
	last, _ := p.LastFolder() // one that can't be read counts as none
	st.Recorded = last != ""
	st.Wrong = st.Unread || slices.ContainsFunc(probs, func(q Problem) bool { return q.Path == "data_folder" })
	st.Paths = p.WithDataFolder(last)
	return st
}
