package projects_test

import (
	"slices"
	"testing"

	"github.com/amir-saatchi/jenab/internal/app"
	"github.com/amir-saatchi/jenab/internal/native/kit"
	"github.com/amir-saatchi/jenab/internal/native/state"
	"github.com/amir-saatchi/jenab/internal/native/state/statetest"
	"github.com/amir-saatchi/jenab/internal/workspace"
)

// The workspace section (SPEC 5.12, 8.5): link a folder from the folder
// dialog, change the blocked list, go back to the default one, unlink.
func TestWorkspaceSettings(t *testing.T) {
	both(t, statetest.ProjectAdmin{}, func(t *testing.T, x *fixture) {
		var asked []string
		picked := `D:\Code\app`
		x.st.Pages.PickFolder = func(title, start string) string {
			asked = append(asked, title+"|"+start)
			return picked
		}
		x.openDemo()
		x.choose("Project menu", "Project settings")
		x.settle(func() bool { _, ok := x.st.Workspaces.ByProject[x.p]; return ok })
		x.shows("Workspace folder", "None linked", "Link a folder…", "Blocked files", ".env*", "id_*", "Remove .env*", "Add a pattern")
		x.hides("Unlink", "Use the default list")
		x.shot("project-settings-workspace")

		x.click("Link a folder…")
		x.settle(func() bool { return x.st.Workspaces.ByProject[x.p].Folder == picked })
		x.shows(picked, "Change…", "Unlink")
		if !slices.Equal(asked, []string{"Choose the folder to link|"}) {
			t.Errorf("asked %q", asked)
		}
		x.shot("project-settings-workspace-linked")

		// A pattern adds, and the list is the project's own from then on.
		x.section("Workspace folder")
		x.settle(func() bool { _, ok := x.st.Workspaces.ByProject[x.p]; return ok })
		x.click("Add a pattern")
		x.tt.Type("*.secret")
		x.settle(nil)
		x.click("Block")
		x.settle(func() bool { return slices.Contains(x.st.Workspaces.ByProject[x.p].Blocked, "*.secret") })
		x.shows("Remove *.secret", "Use the default list")
		x.click("Remove .env*")
		x.settle(func() bool { return !slices.Contains(x.st.Workspaces.ByProject[x.p].Blocked, ".env*") })
		x.hides("Remove .env*")
		got := x.f.Admin().Workspace[x.p].Blocked
		if want := append(slices.DeleteFunc(slices.Clone(workspace.DefaultBlocked), func(s string) bool { return s == ".env*" }), "*.secret"); !slices.Equal(got, want) {
			t.Errorf("stored %q,\nwant %q", got, want)
		}
		x.click("Use the default list")
		x.settle(func() bool { return x.st.Workspaces.ByProject[x.p].Default })
		x.shows("Remove .env*")
		x.hides("Remove *.secret", "Use the default list")

		x.click("Unlink")
		x.settle(func() bool { return x.st.Workspaces.ByProject[x.p].Folder == "" })
		x.shows("None linked")
		x.hides(picked)

		// A cancelled dialog changes nothing.
		picked = ""
		x.click("Link a folder…")
		x.settle(nil)
		x.shows("None linked")
	})
}

// A refusal the user can fix shows under the section; a pattern's under
// its field.
func TestARefusedFolderShowsInTheSection(t *testing.T) {
	x := start(t, false, statetest.ProjectAdmin{WorkspaceErr: &app.UIError{Kind: app.KindInvalid, Message: "The folder holds Jenab's own data."}})
	x.st.Pages.PickFolder = func(string, string) string { return `C:\Jenab` }
	x.openDemo()
	x.choose("Project menu", "Project settings")
	x.settle(func() bool { _, ok := x.st.Workspaces.ByProject[x.p]; return ok })
	x.click("Link a folder…")
	x.until("holds Jenab's own data")
	x.shows("The folder holds Jenab's own data.", "None linked")
	x.section("Workspace folder")
	x.settle(func() bool { _, ok := x.st.Workspaces.ByProject[x.p]; return ok })
	x.click("Add a pattern")
	x.tt.Type("[z-a]")
	x.tt.Key(0, kit.KeyEnter)
	x.settle(nil)
	x.shows("The folder holds Jenab's own data.")
	if p := x.st.Workspaces.ByProject[x.p]; !p.Default {
		t.Errorf("a refused pattern changed the list: %+v", p)
	}
}

func TestPatternLists(t *testing.T) {
	if got := state.WithPattern([]string{"a"}, " b "); !slices.Equal(got, []string{"a", "b"}) {
		t.Errorf("WithPattern %q", got)
	}
	if got := state.WithPattern([]string{"a"}, "a"); !slices.Equal(got, []string{"a"}) {
		t.Errorf("WithPattern again %q", got)
	}
	if got := state.WithoutPattern([]string{"a"}, "a"); got == nil || len(got) != 0 {
		t.Errorf("WithoutPattern %#v: the empty list must not be nil, which is the default", got)
	}
}
