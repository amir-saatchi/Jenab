package crash

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"
	"time"
)

// MyGo v0.11's App.Run sends the crash output to crash.log in the logs
// folder, as its logCrashes does, after the app's Start (TASK-084).
func takeAsMyGo(dir string) {
	f, err := os.OpenFile(filepath.Join(dir, MyGoLog), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
	if err != nil {
		panic(err)
	}
	defer f.Close()
	if err := debug.SetCrashOutput(f, debug.CrashOptions{}); err != nil {
		panic(err)
	}
}

// mygoChild starts the crash output, lets MyGo take it, takes it back
// with Resume unless told not to, and panics with a key in the message.
func mygoChild(dir string, resume bool) {
	path, _, err := Start(dir)
	if err != nil {
		os.Exit(3)
	}
	takeAsMyGo(dir)
	if resume {
		if err := Resume(path); err != nil {
			os.Exit(4)
		}
	}
	panic("the call to " + fakeKey + " broke")
}

// runMyGoChild runs mygoChild in a new process and checks it crashed.
func runMyGoChild(t *testing.T, test string, resume bool) string {
	t.Helper()
	dir := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^"+test+"$")
	env := "JENAB_MYGO_CHILD=" + dir
	if resume {
		env = "JENAB_MYGO_RESUME=" + dir
	}
	cmd.Env = append(os.Environ(), env)
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 2 {
		t.Fatalf("the child ended with %v; want exit status 2\n%s", err, out)
	}
	return dir
}

// collectOne makes the crash log of dir's output and checks it has the
// panic without the key, and that no crash output is left.
func collectOne(t *testing.T, dir string) {
	t.Helper()
	res, err := Collect(dir, "", redact)
	if err != nil || len(res.Logs) != 1 {
		t.Fatalf("Collect: %+v, %v; want one log", res, err)
	}
	b, err := os.ReadFile(res.Logs[0])
	if err != nil {
		t.Fatal(err)
	}
	if text := string(b); !strings.Contains(text, "panic: the call to [secret:provider:test] broke") || strings.Contains(text, fakeKey) {
		t.Errorf("the crash log:\n%s", text)
	}
	for _, glob := range []string{"*.raw", MyGoLog} {
		if left, _ := filepath.Glob(filepath.Join(dir, glob)); len(left) != 0 {
			t.Errorf("left: %v", left)
		}
	}
}

// With Resume, a crash goes to the app's file, and MyGo's crash.log stays
// empty.
func TestResumeTakesTheCrashBackFromMyGo(t *testing.T) {
	if dir := os.Getenv("JENAB_MYGO_RESUME"); dir != "" {
		mygoChild(dir, true)
		return
	}
	dir := runMyGoChild(t, "TestResumeTakesTheCrashBackFromMyGo", true)
	if b, err := os.ReadFile(filepath.Join(dir, MyGoLog)); err != nil || len(b) != 0 {
		t.Fatalf("MyGo's crash.log: %q, %v; want it empty", b, err)
	}
	raws, _ := filepath.Glob(filepath.Join(dir, "crash-*.raw"))
	if len(raws) != 1 {
		t.Fatalf("crash files %v; want one", raws)
	}
	if b, _ := os.ReadFile(raws[0]); !strings.Contains(string(b), "panic: the call to") {
		t.Fatalf("the crash file has no panic:\n%s", b)
	}
	collectOne(t, dir)
}

// A crash while MyGo has the output, before Resume, is in crash.log, which
// the next start makes a crash log without the key, as the app's own.
func TestCollectTakesMyGosCrashLog(t *testing.T) {
	if dir := os.Getenv("JENAB_MYGO_CHILD"); dir != "" {
		mygoChild(dir, false)
		return
	}
	dir := runMyGoChild(t, "TestCollectTakesMyGosCrashLog", false)
	if b, _ := os.ReadFile(filepath.Join(dir, MyGoLog)); !strings.Contains(string(b), fakeKey) {
		t.Fatalf("MyGo's crash.log has no panic:\n%s", b)
	}
	collectOne(t, dir)
	if logs, _ := filepath.Glob(filepath.Join(dir, "crash-*-mygo.log")); len(logs) != 1 {
		t.Errorf("logs %v; want one named for MyGo", logs)
	}
}

// A normal quit removes MyGo's empty crash.log, and Collect an empty one
// left by a run killed before.
func TestMyGosEmptyCrashLogGoes(t *testing.T) {
	dir := t.TempDir()
	path, stop, err := Start(dir)
	if err != nil {
		t.Fatal(err)
	}
	takeAsMyGo(dir)
	if err := Resume(path); err != nil {
		t.Fatal(err)
	}
	stop()
	if _, err := os.Stat(filepath.Join(dir, MyGoLog)); !os.IsNotExist(err) {
		t.Errorf("crash.log after a normal quit: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, MyGoLog), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if res, err := Collect(dir, "", redact); err != nil || len(res.Logs)+len(res.Lost) != 0 {
		t.Fatalf("Collect: %+v, %v", res, err)
	}
	if _, err := os.Stat(filepath.Join(dir, MyGoLog)); !os.IsNotExist(err) {
		t.Errorf("an empty crash.log is left: %v", err)
	}
}

// Two of MyGo's crash logs written in the same second keep both.
func TestMyGosCrashLogKeepsAnEarlierOne(t *testing.T) {
	dir := t.TempDir()
	at := time.Date(2026, 12, 4, 10, 0, 0, 0, time.Local)
	earlier := filepath.Join(dir, "crash-20261204-100000-mygo.raw")
	for _, p := range []string{earlier, filepath.Join(dir, MyGoLog)} {
		if err := os.WriteFile(p, []byte("panic: "+fakeKey), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, at, at); err != nil {
			t.Fatal(err)
		}
	}
	res, err := Collect(dir, "", redact)
	if err != nil || len(res.Logs) != 2 {
		t.Fatalf("Collect: %+v, %v; want two logs", res, err)
	}
}
