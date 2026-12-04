package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestCheckHome: -home takes only a folder the bench made and marked, and
// never one that is, holds or lies inside the user's own folders, unless
// it is in the temp folder (P3-13 review). The folders are fakes in a
// test folder, never the real ones.
func TestCheckHome(t *testing.T) {
	root := t.TempDir()
	mk := func(parts ...string) string {
		d := filepath.Join(append([]string{root}, parts...)...)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		return d
	}
	t.Chdir(root) // so a relative -home names a folder in the test's
	profile := mk("Users", "someone")
	local, roaming := mk("Users", "someone", "AppData", "Local"), mk("Users", "someone", "AppData", "Roaming")
	temp := mk("Users", "someone", "AppData", "Local", "Temp")
	real := []string{local, roaming, profile}

	marked := func(d string) string {
		if err := markHome(d); err != nil {
			t.Fatal(err)
		}
		return d
	}
	// A folder the bench made, in temp: taken.
	scratch := marked(mk("Users", "someone", "AppData", "Local", "Temp", "jenab-bench-1"))
	if err := checkHome(scratch, real, temp); err != nil {
		t.Errorf("the bench's own folder: %v", err)
	}
	// Elsewhere, outside the user's folders: taken too.
	if err := checkHome(marked(mk("scratch", "home")), real, temp); err != nil {
		t.Errorf("a marked folder outside the user's: %v", err)
	}

	for name, c := range map[string]struct {
		dir  string
		want string
	}{
		"AppData":               {filepath.Join(profile, "AppData"), "is inside your own folder"},
		"LOCALAPPDATA":          {local, "is your own folder"},
		"LOCALAPPDATA, by case": {strings.ToUpper(local), "your own folder"},
		"APPDATA":               {roaming, "is your own folder"},
		"inside APPDATA":        {mk("Users", "someone", "AppData", "Roaming", "Jenab"), "is inside your own folder"},
		"the profile":           {profile, "is your own folder"},
		"inside the profile":    {mk("Users", "someone", "Documents"), "is inside your own folder"},
		"the drive above":       {filepath.Join(root, "Users"), "holds your own folder"},
		"temp itself":           {temp, "is inside your own folder"},
		"no marker":             {mk("scratch", "other"), "has no " + homeMarker},
		"no marker, in temp":    {mk("Users", "someone", "AppData", "Local", "Temp", "x"), "has no " + homeMarker},
		"marked inside AppData": {marked(mk("Users", "someone", "AppData", "Local", "Jenab")), "is inside your own folder"},
		"a relative path":       {filepath.Join("Users", "someone", "AppData"), "is inside your own folder"},
	} {
		t.Run(name, func(t *testing.T) {
			if name != "no marker" && name != "no marker, in temp" && !strings.HasPrefix(name, "marked") {
				markHome(c.dir) // a marker doesn't make the user's own folder a home
			}
			err := checkHome(c.dir, real, temp)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("checkHome(%s) = %v, want %q", c.dir, err, c.want)
			}
		})
	}
}
