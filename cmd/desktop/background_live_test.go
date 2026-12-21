package main

import (
	"context"
	"crypto/rand"
	"debug/buildinfo"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/appinfo"
	"github.com/amir-saatchi/jenab/internal/config"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/logfile"
	"github.com/amir-saatchi/jenab/internal/login"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/store"
)

// livePipeline runs every minute and fails at run time, with no network:
// its input is text that starts like JSON and isn't.
const livePipeline = `version: 1
id: live_fail
description: fails every minute, for the background live check
trigger: {schedule: "* * * * *"}
steps:
  - {id: parse, use: json.extract, with: {input: "{broken", path: "$.x"}}
`

// isBenchBuild refuses an exe that isn't a bench build of the app, read
// from its Go build info without running it: a normal build would use the
// real keyring and the real Run key, and would never answer the bench
// port, so the check would only wait out its deadline.
func isBenchBuild(exe string) error {
	info, err := buildinfo.ReadFile(exe)
	if err != nil {
		return fmt.Errorf("%s: no Go build info: %w", exe, err)
	}
	if info.Path != "github.com/amir-saatchi/jenab/cmd/desktop" {
		return fmt.Errorf("%s is %q, not the desktop app", exe, info.Path)
	}
	for _, st := range info.Settings {
		if st.Key == "-tags" && slices.Contains(strings.Split(st.Value, ","), "bench") {
			return nil
		}
	}
	return fmt.Errorf("%s isn't a bench build (go build -tags bench); a normal build would use the real keyring and Run key", exe)
}

// TestBackgroundLive is P4-11's live check, opt-in: a bench build of the
// app (go build -tags bench) started with --background on a scratch home,
// where a pipeline fails every minute. It passes when the window stays
// hidden, the failure is stored in _jenab_notifications, and the log says
// the run was told and its desktop notification shown. The scratch home
// takes LOCALAPPDATA, APPDATA, USERPROFILE, TEMP and TMP, so the copy
// reads no data of the user's and can't reach a running app (its lock
// and single-instance socket are in the scratch TEMP). The bench build
// keeps secrets and Start at login in memory.
//
//	$env:GOPROXY='off'
//	$env:JENAB_BACKGROUND_LIVE='<scratch folder>'
//	$env:JENAB_BACKGROUND_EXE='<the bench build>'
//	go test ./cmd/desktop -run TestBackgroundLive -v -timeout 10m
func TestBackgroundLive(t *testing.T) {
	root, exe := os.Getenv("JENAB_BACKGROUND_LIVE"), os.Getenv("JENAB_BACKGROUND_EXE")
	if root == "" || exe == "" {
		t.Skip("set JENAB_BACKGROUND_LIVE to a scratch folder and JENAB_BACKGROUND_EXE to a bench build")
	}
	if err := isBenchBuild(exe); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(root); err == nil {
		t.Fatalf("%s exists already; give a new folder", root)
	}
	home := map[string]string{
		"LOCALAPPDATA": filepath.Join(root, "local"),
		"APPDATA":      filepath.Join(root, "roaming"),
		"USERPROFILE":  filepath.Join(root, "home"),
		"TEMP":         filepath.Join(root, "temp"),
		"TMP":          filepath.Join(root, "temp"),
	}
	for k, v := range home {
		if err := os.MkdirAll(v, 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv(k, v)
	}
	paths, err := config.DefaultPaths(appinfo.Name)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(paths.Root, root) || !strings.HasPrefix(paths.DataFolder, root) {
		t.Fatalf("the paths aren't in the scratch folder: %+v", paths)
	}
	if err := os.MkdirAll(paths.Root, 0o755); err != nil {
		t.Fatal(err)
	}
	pid := seedLive(t, paths)

	port := freePort(t)
	token := randomToken(t)
	cmd := exec.Command(exe, login.Flag)
	cmd.Env = append(os.Environ(), "JENAB_BENCH_PORT="+fmt.Sprint(port), "JENAB_BENCH_TOKEN="+token)
	started := time.Now()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Logf("started pid %d at %s", cmd.Process.Pid, started.Format(time.TimeOnly))
	exited := make(chan struct{}) // closed when the process has ended
	go func() {
		_ = cmd.Wait()
		close(exited)
	}()
	quit := func() {
		_ = benchCall(port, token, "POST", "/quit", nil)
		select {
		case <-exited:
		case <-time.After(30 * time.Second):
		}
	}
	defer func() {
		// Only the process this test started: quit it, then kill it if it
		// doesn't go.
		quit()
		select {
		case <-exited:
		default:
			t.Errorf("pid %d didn't quit; killed", cmd.Process.Pid)
			_ = cmd.Process.Kill()
			<-exited
		}
	}()

	logs := filepath.Join(paths.Logs, logfile.Name)
	var hidden, sawShown int
	deadline := time.Now().Add(4 * time.Minute)
	for time.Now().Before(deadline) {
		time.Sleep(5 * time.Second)
		var st struct {
			Loaded bool `json:"loaded"`
			Shown  bool `json:"shown"`
		}
		if err := benchCall(port, token, "GET", "/state", &st); err != nil {
			continue // not listening yet
		}
		if st.Shown {
			sawShown++
		} else {
			hidden++
		}
		if b, _ := os.ReadFile(logs); strings.Contains(string(b), "app: desktop notification shown") {
			break
		}
	}
	t.Logf("the window: hidden in %d reads, shown in %d", hidden, sawShown)
	if sawShown > 0 || hidden == 0 {
		t.Errorf("the window showed in %d reads, hidden in %d", sawShown, hidden)
	}
	b, err := os.ReadFile(logs)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"background=true", "pipeline: scheduled run told", "app: desktop notification shown"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("the log has no %q", want)
		}
	}
	for _, line := range strings.Split(string(b), "\n") {
		if strings.Contains(line, "scheduled run told") || strings.Contains(line, "notification shown") {
			t.Log(strings.TrimSpace(line))
		}
	}
	// The rows are read once the app is gone.
	quit()
	checkLiveRows(t, paths, pid)
}

// seedLive makes the scratch home's project with livePipeline.
func seedLive(t *testing.T, paths config.Paths) id.Project {
	t.Helper()
	ctx := context.Background()
	reg, err := store.OpenRegistry(ctx, paths.Registry)
	if err != nil {
		t.Fatal(err)
	}
	defer reg.Close()
	pm := project.NewManager(project.Deps{Paths: paths, Registry: reg})
	defer pm.CloseAll(ctx)
	pid, err := pm.Create(ctx, "Live check")
	if err != nil {
		t.Fatal(err)
	}
	p, err := pm.Open(ctx, pid)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Release()
	if _, err := p.DB.SaveConfig(ctx, store.ConfigSave{Kind: store.KindPipeline, ID: "live_fail", YAML: livePipeline, Source: id.SourceUser}); err != nil {
		t.Fatal(err)
	}
	return pid
}

// checkLiveRows wants a failed scheduled run and its notification.
func checkLiveRows(t *testing.T, paths config.Paths, pid id.Project) {
	t.Helper()
	ctx := context.Background()
	reg, err := store.OpenRegistry(ctx, paths.Registry)
	if err != nil {
		t.Fatal(err)
	}
	defer reg.Close()
	pm := project.NewManager(project.Deps{Paths: paths, Registry: reg})
	defer pm.CloseAll(ctx)
	p, err := pm.Open(ctx, pid)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Release()
	runs, err := p.DB.Runs(ctx, "live_fail", 10)
	if err != nil || len(runs) == 0 || runs[0].Status != store.RunFailed || runs[0].Trigger != "schedule" {
		t.Fatalf("runs %+v, %v", runs, err)
	}
	for _, r := range runs {
		t.Logf("run %s %s %s: %s", r.ID, r.Trigger, r.Status, r.Error)
	}
	ns, err := p.DB.Notifications(ctx, 10)
	if err != nil || len(ns) == 0 {
		t.Fatalf("notifications %+v, %v", ns, err)
	}
	for _, n := range ns {
		t.Logf("notification %s %s %q: %q", n.Source, n.Level, n.Title, n.Message)
	}
	if ns[0].Pipeline != "live_fail" || ns[0].Level != store.NotifyError {
		t.Errorf("the notification %+v", ns[0])
	}
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

func randomToken(t *testing.T) string {
	t.Helper()
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(b)
}

// benchCall calls the bench build's control; out, if not nil, takes the
// JSON answer.
func benchCall(port int, token, method, path string, out any) error {
	req, err := http.NewRequest(method, fmt.Sprintf("http://127.0.0.1:%d%s", port, path), nil)
	if err != nil {
		return err
	}
	req.Header.Set(benchTokenHeaderName, token)
	c := &http.Client{Timeout: 5 * time.Second}
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("%s %s: %s", method, path, resp.Status)
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}

// benchTokenHeaderName is bench.go's benchTokenHeader, which only the
// bench build has.
const benchTokenHeaderName = "X-Jenab-Bench-Token"

// The live check refuses an exe that isn't a bench build: this test's
// own binary is a Go program without the bench tag.
func TestIsBenchBuild(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := isBenchBuild(self); err == nil {
		t.Error("the test binary passed as a bench build")
	}
	if err := isBenchBuild(filepath.Join(t.TempDir(), "none.exe")); err == nil {
		t.Error("a missing file passed")
	}
}
