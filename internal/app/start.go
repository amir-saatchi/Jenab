package app

import (
	"context"
	"log/slog"

	"github.com/amir-saatchi/jenab/internal/config"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/store"
)

// MoveAtStart moves the projects to the data folder of st when it changed
// (project.MoveProjects), before any project opens. When config.yaml gives
// no data folder, nothing moves and no folder is recorded: the projects
// open from where they are, and live and the log say so (SPEC 2.1).
func MoveAtStart(ctx context.Context, st config.Start, live *Settings, reg *store.Registry, log *slog.Logger) (*project.MoveResult, error) {
	dir := st.Paths.DataFolder
	if !st.Settings.DataFolderUnset {
		live.started(dir, false, st.Unread)
		return project.MoveProjects(ctx, st.Paths, reg, log)
	}
	away, err := project.Elsewhere(ctx, st.Paths, reg, log)
	if err != nil {
		log.Warn("app: the projects outside the data folder couldn't be counted", "err", err)
	}
	all := err == nil && away == 0 // every registered project is in dir
	if all && !st.Wrong && dir == st.Default {
		// No config.yaml, as before the first save in Settings, or one
		// that leaves the data folder out, and the default is the only
		// folder there is: this records it.
		live.started("", true, false)
		project.RecordFolder(st.Paths, log)
		return nil, nil
	}
	live.started(dir, all && st.Recorded, st.Unread)
	log.Warn("app: "+folderNote(dir), "folder", dir, "recorded", st.Recorded, "elsewhere", away)
	return nil, nil
}

// folderNote says what the app does when config.yaml gives no data folder,
// and what to do.
func folderNote(dir string) string {
	return "config.yaml gives no data folder that can be used, so no project was moved: each opens from where it is, and new ones go to " + dir +
		". Correct config.yaml and start the app again, or choose the folder in Settings → General; the projects outside it move there at the next start"
}
