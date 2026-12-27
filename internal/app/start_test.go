package app

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/amir-saatchi/jenab/internal/config"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/store"
)

// startPaths are the app's paths on a temp folder, with the default data
// folder home/Jenab, as config.DefaultPaths gives them.
func startPaths(root string) config.Paths {
	dir := filepath.Join(root, "app")
	return config.Paths{Root: dir, Settings: filepath.Join(dir, "config.yaml"), Registry: filepath.Join(dir, "registry.db"),
		Logs: filepath.Join(dir, "logs"), LastData: filepath.Join(dir, "data-folder")}.WithDataFolder(filepath.Join(root, "home", "Jenab"))
}

// appRun is one run of the app: its start, as cmd/desktop does it, with
// the projects and the settings and no UI.
type appRun struct {
	t     *testing.T
	paths config.Paths // with the data folder in use
	live  *Settings
	reg   *store.Registry
	pm    *project.Manager
	svc   *SettingsService
	moved *project.MoveResult
	log   bytes.Buffer
}

func startApp(t *testing.T, root string) *appRun {
	t.Helper()
	ctx := context.Background()
	r := &appRun{t: t}
	log := slog.New(slog.NewTextHandler(&r.log, nil))
	if _, err := config.MigrateSettings(startPaths(root).Settings); err != nil {
		t.Fatal(err)
	}
	st := config.LoadStart(startPaths(root))
	r.paths = st.Paths
	r.live = NewSettings(st.Paths.Settings, st.Settings, st.Problems)
	if err := os.MkdirAll(st.Paths.Root, 0o755); err != nil {
		t.Fatal(err)
	}
	var err error
	if r.reg, err = store.OpenRegistry(ctx, st.Paths.Registry); err != nil {
		t.Fatal(err)
	}
	if r.moved, err = MoveAtStart(ctx, st, r.live, r.reg, log); err != nil {
		log.Error("move", "err", err)
	}
	r.pm = project.NewManager(project.Deps{Paths: st.Paths, Registry: r.reg})
	r.svc = NewServices(Services{Projects: r.pm, Registry: r.reg, Settings: r.live, Started: Started{DataFolder: st.Paths.DataFolder}}).Settings
	return r
}

func (r *appRun) stop() {
	r.t.Helper()
	if err := r.pm.CloseAll(context.Background()); err != nil {
		r.t.Error(err)
	}
	if err := r.reg.Close(); err != nil {
		r.t.Error(err)
	}
}

func (r *appRun) create(name string) id.Project {
	r.t.Helper()
	p, err := r.pm.Create(context.Background(), name)
	if err != nil {
		r.t.Fatal(err)
	}
	return p
}

// in checks that project p is registered in the data folder dir and opens
// from there.
func (r *appRun) in(dir string, ps ...id.Project) {
	r.t.Helper()
	for _, pid := range ps {
		p, err := r.pm.Open(context.Background(), pid)
		if err != nil {
			r.t.Errorf("project %s: %v", pid, err)
			continue
		}
		if want := filepath.Join(dir, "projects", string(pid)); p.Dir != want {
			r.t.Errorf("project %s opened from %s, want %s", pid, p.Dir, want)
		}
		p.Release()
	}
}

// change saves one change as the Settings screen does.
func (r *appRun) change(fn func(*config.Settings)) error {
	v, err := r.svc.Get(context.Background())
	if err != nil {
		return err
	}
	next := v.Settings
	fn(&next)
	_, err = r.svc.SaveChanges(context.Background(), v.Settings, next)
	return err
}

func dark(s *config.Settings) { s.UI.Theme = "dark" }

// problems is what Settings lists.
func (r *appRun) problems() string {
	r.t.Helper()
	v, err := r.svc.Get(context.Background())
	if err != nil {
		r.t.Fatal(err)
	}
	var out []string
	for _, p := range v.Problems {
		out = append(out, p.String())
	}
	return strings.Join(out, "\n")
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// folderLine is config.yaml with dir as the data folder, in single quotes,
// so a Windows path needs no escapes.
func folderLine(dir string) string { return "data_folder: '" + dir + "'\n" }

// custom is an app used before with the data folder dir, two projects in
// it and dir recorded.
func custom(t *testing.T, root string) (paths config.Paths, dir string, ps []id.Project) {
	t.Helper()
	paths, dir = startPaths(root), filepath.Join(root, "drive", "Jenab")
	write(t, paths.Settings, folderLine(dir))
	r := startApp(t, root)
	ps = []id.Project{r.create("Coins"), r.create("Notes")}
	r.in(dir, ps...)
	r.stop()
	return paths, dir, ps
}

// unusable are the config.yaml files that give no data folder, each with a
// word Settings must show about it.
func unusable(dir string) map[string]struct{ text, says string } {
	return map[string]struct{ text, says string }{
		"a quote left open":                       {"data_folder: '" + dir + "\nui:\n  theme: dark\n", "except the data folder"},
		"a bad escape":                            {`data_folder: "E:\Jenab"` + "\n", "except the data folder"},
		"a list, not settings":                    {"- a\n", "except the data folder"},
		"a second document":                       {"data_folder: \"\"\n---\n" + folderLine(dir), "another YAML document"},
		"a second document after ...":             {"data_folder: \"\"\n...\n" + folderLine(dir), "another YAML document"},
		"zero bytes":                              {"\x00\x00\x00\x00", "except the data folder"},
		"empty":                                   {"", "gives no data folder"},
		"comments only":                           {"# nothing\n", "gives no data folder"},
		"no data_folder line":                     {"ui:\n  theme: dark\n", "gives no data folder"},
		"a relative data_folder":                  {"data_folder: Jenab\n", "is not a full path"},
		"a data_folder from ~":                    {"data_folder: ~/Jenab\n", "is not a full path"},
		"data_folder is a list":                   {"data_folder: ['" + dir + "']\n", "data_folder"},
		"data_folder is a block map":              {"data_folder:\n  path: '" + dir + "'\n", "data_folder"},
		"data_folder twice":                       {folderLine(dir) + "data_folder: ''\n", "more than once"},
		"data_folder empty, then twice":           {"data_folder: \"\"\n" + folderLine(dir), "more than once"},
		"data_folder without value, twice":        {"data_folder:\n" + folderLine(dir), "more than once"},
		"three data_folder lines, not twice":      {"data_folder: \"\"\ndata_folder: \"\"\n" + folderLine(dir), "more than once"},
		"data_folder quoted, twice":               {"data_folder: \"\"\n\"data_folder\": '" + dir + "'\n", "more than once"},
		"another key twice":                       {folderLine(dir) + "ui: {}\nui: {}\n", "already defined"},
		"an empty data_folder, another key twice": {"data_folder: \"\"\nui: {}\nui: {}\n", "already defined"},
		"data_folder without a value":             {"data_folder:\n", "gives no data folder"},
		"data_folder is ~":                        {"data_folder: ~\n", "gives no data folder"},
		"data_folder is null":                     {"data_folder: null\n", "gives no data folder"},
		"the path commented out":                  {"data_folder: # '" + dir + "'\n", "gives no data folder"},
		"an escape read as a tab":                 {"data_folder: \"" + filepath.ToSlash(dir) + "\\temp\"\n", "control character"},
	}
}

// A config.yaml that gives no data folder moves nothing: not at this
// start, not at the next, not after a save of another setting (TASK-098).
func TestAConfigWithoutAUsableFolderMovesNothing(t *testing.T) {
	for name, c := range unusable(filepath.ToSlash(t.TempDir())) {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			paths, dir, ps := custom(t, root)
			write(t, paths.Settings, c.text)
			for range 2 { // a second broken start in a row
				r := startApp(t, root)
				if r.moved != nil {
					t.Errorf("moved: %+v", r.moved)
				}
				if r.paths.DataFolder != dir {
					t.Errorf("the data folder in use is %s", r.paths.DataFolder)
				}
				if got := r.problems(); !strings.Contains(got, c.says) || !strings.Contains(got, dir) {
					t.Errorf("Settings says:\n%s", got)
				} else if strings.Contains(got, "every setting has its default") || strings.Contains(got, "the default is used") {
					t.Errorf("Settings says the data folder is the default:\n%s", got)
				}
				if !strings.Contains(r.log.String(), "no project was moved") {
					t.Errorf("the log says:\n%s", r.log.String())
				}
				r.in(dir, ps...)
				ps = append(ps, r.create("New"))
				r.in(dir, ps...)
				r.stop()
				if got := read(t, paths.Settings); got != c.text {
					t.Errorf("the start changed config.yaml:\n%s", got)
				}
			}

			r := startApp(t, root)
			if err := r.change(dark); strings.HasSuffix(name, "another key twice") {
				r.refused(err, c.text, "a setting twice") // TASK-102
			} else if err != nil {
				t.Fatal(err)
			} else if got := r.live.Get().UI.Theme; got != "dark" {
				t.Errorf("theme = %q", got)
			}
			r.stop()
			for range 2 {
				r = startApp(t, root)
				if r.moved != nil || r.paths.DataFolder != dir {
					t.Errorf("after a save: %+v, data folder %s\n%s", r.moved, r.paths.DataFolder, read(t, paths.Settings))
				}
				r.in(dir, ps...)
				r.stop()
			}

			// Repaired by hand, it is the same folder: still no move.
			write(t, paths.Settings, folderLine(dir))
			r = startApp(t, root)
			if r.moved != nil || r.problems() != "" {
				t.Errorf("repaired: %+v, %s", r.moved, r.problems())
			}
			r.in(dir, ps...)
			// And a real change moves them all.
			next := filepath.Join(root, "next")
			if err := r.change(func(s *config.Settings) { s.DataFolder = next }); err != nil {
				t.Fatal(err)
			}
			r.stop()
			r = startApp(t, root)
			defer r.stop()
			if r.moved == nil || r.moved.Moved != len(ps) {
				t.Errorf("a new folder from Settings: %+v", r.moved)
			}
			r.in(next, ps...)
		})
	}
}

// A file that can't be read, here a folder in its place, counts like one
// that doesn't parse. A save fails until it can be read.
func TestAConfigThatCantBeReadMovesNothing(t *testing.T) {
	root := t.TempDir()
	paths, dir, ps := custom(t, root)
	if err := os.Rename(paths.Settings, paths.Settings+".away"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(paths.Settings, 0o755); err != nil {
		t.Fatal(err)
	}
	r := startApp(t, root)
	if r.moved != nil || r.paths.DataFolder != dir {
		t.Errorf("moved %+v, data folder %s", r.moved, r.paths.DataFolder)
	}
	r.in(dir, ps...)
	if err := r.change(dark); err == nil {
		t.Error("the save worked")
	}
	// It can be read again while the app runs: a save keeps all the user
	// wrote, and it applies (TASK-102).
	if err := os.Remove(paths.Settings); err != nil {
		t.Fatal(err)
	}
	write(t, paths.Settings, folderLine(dir)+"llm:\n  turn_max_requests: 7\n")
	if err := r.change(dark); err != nil {
		t.Fatal(err)
	}
	if s := r.live.Get(); s.DataFolder != dir || s.LLM.TurnMaxRequests != 7 || s.UI.Theme != "dark" {
		t.Errorf("in use: data folder %q, %d requests, theme %s", s.DataFolder, s.LLM.TurnMaxRequests, s.UI.Theme)
	}
	r.stop()
	r = startApp(t, root)
	defer r.stop()
	if r.moved != nil || r.problems() != "" {
		t.Errorf("next start: %+v, %s", r.moved, r.problems())
	}
	r.in(dir, ps...)
}

// The file repaired while the app runs, with another folder: a save keeps
// the user's line, and the next start moves the projects there.
func TestAConfigRepairedWhileTheAppRuns(t *testing.T) {
	root := t.TempDir()
	paths, _, ps := custom(t, root)
	write(t, paths.Settings, "data_folder: 'x\n")
	r := startApp(t, root)
	next := filepath.Join(root, "next")
	write(t, paths.Settings, folderLine(next))
	if err := r.change(dark); err != nil {
		t.Fatal(err)
	}
	if got := r.live.Get().DataFolder; got != next {
		t.Errorf("data folder = %q", got)
	}
	r.stop()
	r = startApp(t, root)
	defer r.stop()
	if r.moved == nil || r.moved.Moved != len(ps) {
		t.Errorf("moved: %+v", r.moved)
	}
	r.in(next, ps...)
}

// A save after a start with an unreadable file keeps a copy of it and
// writes the folder in use; one after a rejected value keeps the line.
func TestASaveAfterABrokenStartKeepsTheDataFolder(t *testing.T) {
	root := t.TempDir()
	paths, dir, _ := custom(t, root)
	broken := "data_folder: 'x\n"
	write(t, paths.Settings, broken)
	r := startApp(t, root)
	if err := r.change(dark); err != nil {
		t.Fatal(err)
	}
	r.stop()
	s, probs, err := config.LoadSettings(paths.Settings)
	if err != nil || len(probs) != 0 || s.DataFolder != dir || s.UI.Theme != "dark" {
		t.Errorf("saved: %q, %v, %v", s.DataFolder, probs, err)
	}
	if got := read(t, paths.Settings+".broken"); got != broken {
		t.Errorf("the copy has:\n%s", got)
	}

	line := "data_folder: Jenab # mine\n"
	write(t, paths.Settings, line)
	r = startApp(t, root)
	defer r.stop()
	if err := r.change(dark); err != nil {
		t.Fatal(err)
	}
	if got := read(t, paths.Settings); !strings.HasPrefix(got, line) {
		t.Errorf("saved:\n%s", got)
	}
	if got := r.problems(); !strings.Contains(got, "is not a full path") {
		t.Errorf("after the save Settings says:\n%s", got)
	}
}

// The rewrite of the old MCP settings runs before the start reads the
// file; it doesn't replace a data folder that can't be used either, and
// leaves a file with a key twice alone.
func TestTheMCPRewriteKeepsTheDataFolderLine(t *testing.T) {
	for _, line := range []string{"data_folder: Jenab\n", "", "data_folder: # mine\n",
		"data_folder: \"\"\ndata_folder: '/x'\n", "data_folder: '/x'\ndata_folder: \"\"\n", "data_folder: \"\"\nui: {}\nui: {}\n"} {
		root := t.TempDir()
		paths, dir, ps := custom(t, root)
		write(t, paths.Settings, line+"mcp_server: true\n")
		r := startApp(t, root)
		if r.moved != nil || r.paths.DataFolder != dir || r.live.Get().MCP != config.MCPModeRead && !strings.Contains(r.problems(), "already defined") {
			t.Errorf("%q: %+v, %s\n%s", line, r.moved, r.paths.DataFolder, read(t, paths.Settings))
		}
		if got := read(t, paths.Settings); !strings.HasPrefix(got, line) || strings.Contains(got, "mcp_server") != strings.Contains(line, "ui:") {
			t.Errorf("%q: rewritten:\n%s", line, got)
		}
		r.in(dir, ps...)
		r.stop()
	}
}

// Choosing a folder in Settings settles a data_folder that is there twice.
func TestChoosingAFolderSettlesADoubleDataFolder(t *testing.T) {
	root := t.TempDir()
	paths, dir, ps := custom(t, root)
	write(t, paths.Settings, "data_folder: \"\" # mine\nui:\n  theme: dark\n"+folderLine("/x")+folderLine(dir))
	r := startApp(t, root)
	if err := r.change(func(s *config.Settings) { s.DataFolder = dir }); err != nil {
		t.Fatal(err)
	}
	if got := read(t, paths.Settings); r.problems() != "" || strings.Count(got, "data_folder:") != 1 || r.live.Get().DataFolder != dir {
		t.Errorf("Settings says %s; saved:\n%s", r.problems(), got)
	}
	r.stop()
	r = startApp(t, root)
	defer r.stop()
	if r.moved != nil || r.problems() != "" {
		t.Errorf("%+v, %s", r.moved, r.problems())
	}
	r.in(dir, ps...)
}

// A second data_folder line written while the app runs stays when another
// setting is saved, with its comment, and the settings in use stay too.
// Nothing moves at the next start, until the user chooses a folder.
func TestALineAddedWhileTheAppRunsStays(t *testing.T) {
	for _, inDefault := range []bool{false, true} {
		root := t.TempDir()
		paths, dir, ps := custom(t, root)
		if inDefault {
			write(t, paths.Settings, "data_folder: \"\"\n")
			r := startApp(t, root) // moves them there
			dir = paths.DataFolder
			r.in(dir, ps...)
			r.stop()
		}
		r := startApp(t, root)
		if err := r.change(func(s *config.Settings) { s.LLM.TurnMaxRequests = 7 }); err != nil {
			t.Fatal(err)
		}
		added := "data_folder: '/x' # the new disk\n"
		text := read(t, paths.Settings) + added
		write(t, paths.Settings, text)
		for _, theme := range []string{"dark", "light"} { // a second save too
			if err := r.change(func(s *config.Settings) { s.UI.Theme = theme }); err != nil {
				t.Fatal(err)
			}
			got := read(t, paths.Settings)
			if want := strings.Split(text, "\n")[0] + "\n"; !strings.HasPrefix(got, want) || !strings.HasSuffix(got, added) {
				t.Errorf("saved:\n%s", got)
			}
			s := r.live.Get()
			if s.UI.Theme != theme || s.LLM.TurnMaxRequests != 7 {
				t.Errorf("in use: theme %s, %d requests", s.UI.Theme, s.LLM.TurnMaxRequests)
			}
			if v := r.live.view(); !v.FolderUnset || !strings.Contains(r.problems(), "more than once") || !strings.Contains(r.problems(), "new ones go to "+dir) {
				t.Errorf("Settings says %s", r.problems())
			}
		}
		r.stop()

		r = startApp(t, root)
		if r.moved != nil || r.paths.DataFolder != dir || r.live.Get().LLM.TurnMaxRequests != 7 {
			t.Errorf("next start: %+v, %s", r.moved, r.paths.DataFolder)
		}
		r.in(dir, ps...)
		if err := r.change(func(s *config.Settings) { s.DataFolder = dir }); err != nil {
			t.Fatal(err)
		}
		if got := read(t, paths.Settings); r.problems() != "" || strings.Count(got, "data_folder:") != 1 {
			t.Errorf("chosen: %s\n%s", r.problems(), got)
		}
		r.stop()
	}
}

// A second YAML document added while the app runs: a save keeps a copy of
// the file and writes the settings in use, with their data folder.
func TestADocumentAddedWhileTheAppRuns(t *testing.T) {
	root := t.TempDir()
	paths, dir, ps := custom(t, root)
	r := startApp(t, root)
	text := read(t, paths.Settings) + "---\n" + folderLine("/x")
	write(t, paths.Settings, text)
	if err := r.change(dark); err != nil {
		t.Fatal(err)
	}
	if got := read(t, paths.Settings+".broken"); got != text {
		t.Errorf("the copy has:\n%s", got)
	}
	r.stop()
	r = startApp(t, root)
	defer r.stop()
	if r.moved != nil || r.problems() != "" || r.live.Get().DataFolder != dir {
		t.Errorf("%+v, %s", r.moved, r.problems())
	}
	r.in(dir, ps...)
}

// A deleted config.yaml is no wish to move either.
func TestADeletedConfigMovesNothing(t *testing.T) {
	root := t.TempDir()
	paths, dir, ps := custom(t, root)
	if err := os.Remove(paths.Settings); err != nil {
		t.Fatal(err)
	}
	r := startApp(t, root)
	if r.moved != nil || !strings.Contains(r.problems(), dir) {
		t.Errorf("moved %+v; Settings says %s", r.moved, r.problems())
	}
	r.in(dir, ps...)
	if err := r.change(dark); err != nil {
		t.Fatal(err)
	}
	if got := r.live.Get().DataFolder; got != dir {
		t.Errorf("saved data folder = %q", got)
	}
	r.stop()
	r = startApp(t, root)
	defer r.stop()
	if r.moved != nil || r.problems() != "" {
		t.Errorf("after a save: %+v, %s", r.moved, r.problems())
	}
	r.in(dir, ps...)
}

// The first start, with no config.yaml or one the user wrote without a
// data folder, uses the default folder, records it and reports nothing.
func TestTheFirstStart(t *testing.T) {
	for _, text := range []string{"", "ui:\n  theme: dark\n"} {
		root := t.TempDir()
		paths := startPaths(root)
		if text != "" {
			write(t, paths.Settings, text)
		}
		r := startApp(t, root)
		if r.moved != nil || r.problems() != "" || r.paths.DataFolder != paths.DataFolder {
			t.Errorf("%+v, %s, %s", r.moved, r.problems(), r.paths.DataFolder)
		}
		if got := strings.TrimSpace(read(t, paths.LastData)); got != paths.DataFolder {
			t.Errorf("recorded %q", got)
		}
		p := r.create("Coins")
		r.stop()
		// Nothing was saved: the next start is the same.
		r = startApp(t, root)
		if r.moved != nil || r.problems() != "" {
			t.Errorf("second start: %+v, %s", r.moved, r.problems())
		}
		if err := r.change(dark); err != nil {
			t.Fatal(err)
		}
		if got := read(t, paths.Settings); !strings.Contains(got, `data_folder: ""`) {
			t.Errorf("saved:\n%s", got)
		}
		r.in(paths.DataFolder, p)
		r.stop()
	}
}

// A config.yaml without a data folder, or without a value for it, and every
// project in the default folder: there is nothing to ask, and the default
// is recorded. A save keeps the user's line.
func TestAConfigWithoutAFolderAndEverythingInTheDefault(t *testing.T) {
	for _, line := range []string{"", "data_folder:\n", "data_folder: # 'E:/Jenab'\n", "data_folder: ~ # mine\n"} {
		for _, record := range []bool{false, true} {
			root := t.TempDir()
			paths := startPaths(root)
			r := startApp(t, root)
			p := r.create("Coins")
			r.stop()
			if !record {
				if err := os.Remove(paths.LastData); err != nil {
					t.Fatal(err)
				}
			}
			write(t, paths.Settings, line+"ui:\n  theme: light\n")
			for range 2 {
				r = startApp(t, root)
				if v := r.live.view(); r.moved != nil || r.problems() != "" || v.FolderUnset {
					t.Errorf("%q: %+v, %s, unset %v", line, r.moved, r.problems(), v.FolderUnset)
				}
				if got := strings.TrimSpace(read(t, paths.LastData)); got != paths.DataFolder {
					t.Errorf("%q: recorded %q", line, got)
				}
				r.in(paths.DataFolder, p)
				if err := r.change(dark); err != nil {
					t.Fatal(err)
				}
				if got := read(t, paths.Settings); !strings.HasPrefix(got, line+"ui:\n  theme: dark\n") {
					t.Errorf("%q: saved:\n%s", line, got)
				}
				if r.problems() != "" {
					t.Errorf("%q: after a save: %s", line, r.problems())
				}
				r.stop()
			}
		}
	}
}

// With no config.yaml, a registered project whose folder was deleted from
// an older data folder doesn't count as one elsewhere. One on a drive that
// isn't there now does: nothing moves and nothing is recorded.
func TestADeletedConfigAndAProjectThatIsNotThere(t *testing.T) {
	for _, drive := range []bool{true, false} {
		root := t.TempDir()
		paths, dir, ps := custom(t, root)
		for _, f := range []string{paths.LastData, paths.Settings} {
			if err := os.Remove(f); err != nil {
				t.Fatal(err)
			}
		}
		if drive {
			// Only the folder of the second project is gone; the first
			// isn't registered any more.
			r := startApp(t, root)
			if err := r.reg.DeleteProject(context.Background(), ps[0]); err != nil {
				t.Fatal(err)
			}
			r.stop()
			if err := os.RemoveAll(filepath.Join(dir, "projects", string(ps[1]))); err != nil {
				t.Fatal(err)
			}
		} else if err := os.Rename(filepath.Dir(dir), filepath.Join(root, "away")); err != nil {
			t.Fatal(err)
		}
		r := startApp(t, root)
		_, err := os.Stat(paths.LastData)
		if recorded := err == nil; r.moved != nil || recorded != drive || (r.problems() == "") != drive {
			t.Errorf("drive there %v: moved %+v, recorded %v, Settings says %s", drive, r.moved, recorded, r.problems())
		}
		r.stop()
	}
}

// On the first start a broken file, or a data folder that can't be used, is
// reported, and a save doesn't replace the user's line with the default.
func TestTheFirstStartWithABadConfig(t *testing.T) {
	root := t.TempDir()
	paths := startPaths(root)
	write(t, paths.Settings, "data_folder: Jenab\n")
	r := startApp(t, root)
	p := r.create("Coins")
	if err := r.change(dark); err != nil {
		t.Fatal(err)
	}
	if got := read(t, paths.Settings); !strings.HasPrefix(got, "data_folder: Jenab\n") {
		t.Errorf("saved:\n%s", got)
	}
	if got := r.problems(); !strings.Contains(got, "is not a full path") || !strings.Contains(got, paths.DataFolder) {
		t.Errorf("Settings says:\n%s", got)
	}
	r.stop()
	dir := filepath.Join(root, "drive", "Jenab")
	write(t, paths.Settings, folderLine(dir))
	r = startApp(t, root)
	defer r.stop()
	if r.moved == nil || r.moved.Moved != 1 {
		t.Errorf("repaired: %+v", r.moved)
	}
	r.in(dir, p)
}

// With no record of the last data folder, a broken file uses the default
// folder and moves nothing, also after a save; the projects open from
// where they are. Once the file is repaired, those made meanwhile in the
// default folder move to its folder.
func TestABrokenConfigWithNoRecord(t *testing.T) {
	for _, record := range []string{"", "Jenab\n", "\x00\x00\n"} {
		root := t.TempDir()
		paths, dir, ps := custom(t, root)
		if err := os.Remove(paths.LastData); err != nil {
			t.Fatal(err)
		}
		if record != "" {
			write(t, paths.LastData, record)
		}
		write(t, paths.Settings, "data_folder: 'x\n")
		r := startApp(t, root)
		if r.moved != nil || r.paths.DataFolder != paths.DataFolder {
			t.Errorf("%q: %+v, %s", record, r.moved, r.paths.DataFolder)
		}
		r.in(dir, ps...)
		made := r.create("New")
		r.in(paths.DataFolder, made)
		if err := r.change(dark); err != nil {
			t.Fatal(err)
		}
		if got := read(t, paths.Settings); strings.Contains(got, "\ndata_folder:") {
			t.Errorf("%q: the save guessed a data folder:\n%s", record, got)
		}
		r.stop()

		r = startApp(t, root)
		if r.moved != nil || !strings.Contains(r.problems(), "gives no data folder") {
			t.Errorf("%q: after a save: %+v, %s", record, r.moved, r.problems())
		}
		r.in(dir, ps...)
		r.in(paths.DataFolder, made)
		r.stop()

		write(t, paths.Settings, folderLine(dir))
		r = startApp(t, root)
		if r.moved == nil || r.moved.Moved != 1 {
			t.Errorf("%q: repaired: %+v", record, r.moved)
		}
		r.in(dir, append(ps, made)...)
		r.stop()
	}
}

// After a move that failed half-way the record names the older folder,
// and the projects are in both. A broken file then moves none of them, and
// a save doesn't pick one of the two; the user does.
func TestABrokenConfigAfterAHalfDoneMove(t *testing.T) {
	root := t.TempDir()
	paths, dir, ps := custom(t, root)
	next := filepath.Join(root, "next")
	stuck := filepath.Join(next, "projects", string(ps[1]))
	if err := os.MkdirAll(stuck, 0o755); err != nil { // its place is taken
		t.Fatal(err)
	}
	write(t, paths.Settings, folderLine(next))
	r := startApp(t, root)
	if r.moved == nil || r.moved.Moved != 1 || len(r.moved.Failed) != 1 {
		t.Fatalf("the half-done move: %+v", r.moved)
	}
	r.stop()
	if err := os.Remove(stuck); err != nil {
		t.Fatal(err)
	}

	write(t, paths.Settings, "data_folder: 'x\n")
	r = startApp(t, root)
	if r.moved != nil || r.paths.DataFolder != dir {
		t.Errorf("moved %+v, data folder %s", r.moved, r.paths.DataFolder)
	}
	if err := r.change(dark); err != nil {
		t.Fatal(err)
	}
	r.stop()
	r = startApp(t, root)
	if r.moved != nil {
		t.Errorf("after a save: %+v", r.moved)
	}
	r.in(next, ps[0])
	r.in(dir, ps[1])
	// Choosing the folder in use is a change too, and settles it.
	if err := r.change(func(s *config.Settings) { s.DataFolder = dir }); err != nil {
		t.Fatal(err)
	}
	if r.problems() != "" {
		t.Errorf("Settings still says %s", r.problems())
	}
	r.stop()
	r = startApp(t, root)
	defer r.stop()
	if r.moved == nil || r.moved.Moved != 1 {
		t.Errorf("after choosing %s: %+v", dir, r.moved)
	}
	r.in(dir, ps...)
}

// A new data folder that can't be made, such as one on a drive that isn't
// there, moves nothing and says which projects stayed.
func TestANewDataFolderThatCantBeMade(t *testing.T) {
	root := t.TempDir()
	paths, dir, ps := custom(t, root)
	file := filepath.Join(root, "file")
	write(t, file, "")
	write(t, paths.Settings, folderLine(filepath.Join(file, "Jenab")))
	r := startApp(t, root)
	if r.moved == nil || r.moved.Moved != 0 || !slices.Equal(slices.Sorted(slices.Values(r.moved.Failed)), []string{"Coins", "Notes"}) {
		t.Errorf("moved: %+v", r.moved)
	}
	r.in(dir, ps...)
	r.stop()
	// The record still names the folder they are in, for a broken file.
	write(t, paths.Settings, "data_folder: 'x\n")
	r = startApp(t, root)
	defer r.stop()
	if r.moved != nil || r.paths.DataFolder != dir {
		t.Errorf("moved %+v, data folder %s", r.moved, r.paths.DataFolder)
	}
	r.in(dir, ps...)
}
