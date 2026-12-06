package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// shortName is p's 8.3 short name, or "" when the volume makes none.
func shortName(t *testing.T, p string) string {
	n, err := windows.UTF16PtrFromString(p)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]uint16, windows.MAX_PATH)
	m, err := windows.GetShortPathName(n, &buf[0], uint32(len(buf)))
	if err != nil || m == 0 || int(m) >= len(buf) {
		t.Logf("no short name for the data root: %v", err)
		return ""
	}
	short := windows.UTF16ToString(buf[:m])
	if strings.EqualFold(short, p) {
		t.Log("the volume makes no short names; that case is skipped")
		return ""
	}
	return short
}

// claimHome takes only a new, empty or marked folder that stays clear of
// the real data and of the profile's top.
func TestClaimHome(t *testing.T) {
	base := t.TempDir()
	profile := filepath.Join(base, "profile")
	p := protected{
		data:    []string{filepath.Join(profile, "AppData", "Local", "Jenab"), filepath.Join(profile, "Jenab")},
		profile: profile,
	}
	if err := os.MkdirAll(p.data[0], 0o755); err != nil {
		t.Fatal(err)
	}
	refused := map[string]string{
		"relative":             "scratch",
		"the profile":          profile,
		"a profile child":      filepath.Join(profile, "Documents"),
		"above the profile":    base,
		"the data root":        p.data[0],
		"the data root, cased": strings.ToUpper(p.data[0]),
		"inside the data root": filepath.Join(p.data[0], "scratch"),
		"the data folder":      p.data[1],
		"holds the data root":  filepath.Join(profile, "AppData"),
	}
	for what, dir := range refused {
		if err := claimHome(dir, p); err == nil {
			t.Errorf("%s (%s) was taken", what, dir)
		}
	}

	// Junctions to the data root and the profile, and 8.3 short names,
	// are resolved before the paths are compared.
	links := filepath.Join(base, "links")
	if err := os.MkdirAll(links, 0o755); err != nil {
		t.Fatal(err)
	}
	toData, toProfile := filepath.Join(links, "data"), filepath.Join(links, "me")
	for link, target := range map[string]string{toData: p.data[0], toProfile: profile} {
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
			t.Fatalf("mklink /J: %v %s", err, out)
		}
	}
	viaLinks := map[string]string{
		"a junction to the data root":    toData,
		"inside a junction to the data":  filepath.Join(toData, "scratch"),
		"a junction to the profile":      toProfile,
		"a profile child via a junction": filepath.Join(toProfile, "Documents"),
		"holds a junction's data root":   filepath.Join(toProfile, "AppData"),
	}
	if short := shortName(t, p.data[0]); short != "" {
		viaLinks["the data root's short name"] = short
		viaLinks["inside the data root's short name"] = filepath.Join(short, "scratch")
	}
	for what, dir := range viaLinks {
		if err := claimHome(dir, p); err == nil {
			t.Errorf("%s (%s) was taken", what, dir)
		}
	}

	fresh := filepath.Join(profile, "work", "probe-home")
	if err := claimHome(fresh, p); err != nil {
		t.Fatalf("a new folder: %v", err)
	}
	if _, err := os.Stat(filepath.Join(fresh, marker)); err != nil {
		t.Fatal("no marker in the new folder")
	}
	if err := os.WriteFile(filepath.Join(fresh, "data"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := claimHome(fresh, p); err != nil {
		t.Fatalf("a marked folder with data: %v", err)
	}

	full := filepath.Join(profile, "work", "full")
	if err := os.MkdirAll(full, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(full, "notes.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := claimHome(full, p); err == nil {
		t.Fatal("a folder with files and no marker was taken")
	}
	empty := filepath.Join(profile, "work", "empty")
	if err := os.MkdirAll(empty, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := claimHome(empty, p); err != nil {
		t.Fatalf("an empty folder: %v", err)
	}
}
