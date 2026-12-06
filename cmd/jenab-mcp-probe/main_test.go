//go:build windows

package main

import (
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The probe starts only the app's bench build. JENAB_PROBE_BENCH_EXE may
// name one, built with -tags bench, to check that it is taken.
func TestBenchBuild(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := benchBuild(self); err == nil || !strings.Contains(err.Error(), "not the app") {
		t.Fatalf("the test binary: %v", err)
	}
	notGo := filepath.Join(t.TempDir(), "x.exe")
	os.WriteFile(notGo, []byte("MZ not a program"), 0o644)
	if err := benchBuild(notGo); err == nil {
		t.Fatal("a file that isn't a Go program was taken")
	}
	if exe := os.Getenv("JENAB_PROBE_BENCH_EXE"); exe != "" {
		if err := benchBuild(exe); err != nil {
			t.Fatalf("the bench build: %v", err)
		}
	}
	if exe := os.Getenv("JENAB_PROBE_PLAIN_EXE"); exe != "" {
		if err := benchBuild(exe); err == nil || !strings.Contains(err.Error(), "isn't a bench build") {
			t.Fatalf("a build without the bench tag: %v", err)
		}
	}
}

// A home lies in the temp folder, and under no folder that holds the
// app's files: a new subfolder of a real data root, data folder or project
// is refused. Nothing is read to tell.
func TestClaimHome(t *testing.T) {
	temp := t.TempDir()
	prot := protected{profile: filepath.Join(temp, "profile"), temp: temp}
	mk := func(parts ...string) string {
		p := filepath.Join(append([]string{temp}, parts...)...)
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	file := func(dir, name string) {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mk("folder", "projects")          // a data folder
	file(mk("root"), "registry.db")   // a data root
	file(mk("root2"), "config.yaml")  // a data root with settings only
	file(mk("project"), "jenab.lock") // an open project
	file(mk("lockroot"), "app.lock")  // a running app's root
	for _, home := range []string{
		filepath.Join(temp, "folder", "new"),
		filepath.Join(temp, "folder", "a", "b"),
		filepath.Join(temp, "root", "h"),
		filepath.Join(temp, "root2", "h"),
		filepath.Join(temp, "project", "h"),
		filepath.Join(temp, "lockroot", "x", "h"),
	} {
		if err := claimHome(home, prot); err == nil || !strings.Contains(err.Error(), "may be real app data") {
			t.Errorf("claimHome(%s): %v", home, err)
		}
		if _, err := os.Stat(home); err == nil {
			t.Errorf("%s was made", home)
		}
	}
	outside := filepath.Join(filepath.Dir(temp), "elsewhere-"+filepath.Base(temp))
	if err := claimHome(outside, prot); err == nil || !strings.Contains(err.Error(), "temp folder") {
		t.Errorf("a home outside the temp folder: %v", err)
	}
	if err := claimHome(filepath.Join(temp, "x"), protected{profile: prot.profile}); err == nil {
		t.Error("taken with no temp folder")
	}
	full := mk("full")
	file(full, "notes.txt")
	if err := claimHome(full, prot); err == nil || !strings.Contains(err.Error(), "isn't empty") {
		t.Errorf("a full folder: %v", err)
	}
	home := filepath.Join(temp, "h")
	if err := claimHome(home, prot); err != nil {
		t.Fatalf("a scratch home: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, marker)); err != nil {
		t.Fatal("no marker in the new home")
	}
	if err := claimHome(home, prot); err != nil {
		t.Fatalf("the marked home again: %v", err)
	}
}

// A junction in the temp folder that leads out of it doesn't make a home:
// the path as Windows finds it must lie in the temp folder.
func TestClaimHomeJunction(t *testing.T) {
	dir := t.TempDir()
	temp := filepath.Join(dir, "temp")
	outside := filepath.Join(dir, "outside")
	for _, d := range []string{temp, outside} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(temp, "j")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, outside).CombinedOutput(); err != nil {
		t.Skipf("no junction: %v %s", err, out)
	}
	prot := protected{profile: filepath.Join(dir, "profile"), temp: temp}
	home := filepath.Join(link, "h")
	if err := claimHome(home, prot); err == nil || !strings.Contains(err.Error(), "isn't in the temp folder") {
		t.Fatalf("a home through a junction out of temp: %v", err)
	}
	if _, err := os.Stat(filepath.Join(outside, "h")); err == nil {
		t.Fatal("the home was made outside the temp folder")
	}
}

// quit stops asking once the app has ended, and says so, instead of
// trying its port for 10 s.
func TestQuitAfterEnd(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close() // nothing listens there now
	a := &app{exited: make(chan error, 1), port: port, start: time.Now()}
	a.exited <- errors.New("exit status 1")
	start := time.Now()
	_, err = a.quit()
	if err == nil || !strings.Contains(err.Error(), "ended before") || time.Since(start) > 2*time.Second {
		t.Fatalf("quit after the app ended: %v after %v", err, time.Since(start))
	}
	if !a.ended {
		t.Fatal("not marked ended")
	}
}
