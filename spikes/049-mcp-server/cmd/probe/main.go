// Command probe drives SPIKE-049 with real processes: it seeds a scratch
// home, starts the spike build of the app in it (-tags mcpspike), and
// runs `jenab mcp` as an MCP client starts it, over stdio. It never
// touches the user's own app data: every process gets LOCALAPPDATA,
// USERPROFILE, APPDATA and TEMP inside -home.
//
//	go run ./spikes/049-mcp-server/cmd/probe -exe <spike build> -home <scratch dir> [-step all]
//
// Superseded by internal/mcpserver and cmd/jenab-mcp-probe (TASK-085):
// the app's mcpspike hook is gone, so no spike build can be made now, and
// this probe no longer runs as written.
package main

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/windows"

	"github.com/amir-saatchi/jenab/internal/appinfo"
	"github.com/amir-saatchi/jenab/internal/config"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/sqlworker"
	"github.com/amir-saatchi/jenab/internal/store"
	mcpserver "github.com/amir-saatchi/jenab/spikes/049-mcp-server"
)

var (
	exe     = flag.String("exe", "", "the spike build of the app")
	home    = flag.String("home", "", "a scratch folder for the app's data")
	channel = flag.String("channel", "pipe", "pipe or tcp")
	step    = flag.String("step", "all", "seed, empty, session, appgone, stay, http, all")
)

func main() {
	sqlworker.IfWorker()
	flag.Parse()
	if *exe == "" || *home == "" {
		log.Fatal("-exe and -home are needed")
	}
	abs, err := filepath.Abs(*home)
	if err != nil {
		log.Fatal(err)
	}
	*home = abs
	prot, err := realProtected()
	if err != nil {
		log.Fatal(err)
	}
	if err := claimHome(*home, prot); err != nil {
		log.Fatal(err)
	}
	steps := map[string]func() error{"seed": seed, "empty": empty, "session": session, "appgone": appGone, "stay": stay, "http": httpCheck}
	order := []string{"empty", "seed", "session", "appgone", "stay", "http"}
	if *step != "all" {
		order = strings.Split(*step, ",")
	}
	for _, s := range order {
		fmt.Printf("\n== %s (%s)\n", s, *channel)
		if err := steps[s](); err != nil {
			fmt.Printf("FAIL %s: %v\n", s, err)
			os.Exit(1)
		}
	}
}

// marker is the file that says a folder is the probe's scratch home.
const marker = ".jenab-mcp-probe"

// protected are the real folders the probe's home must stay clear of.
type protected struct {
	// data are the real data root and data folder: the home may not be
	// one, lie inside one, or hold one.
	data []string
	// profile is the user's profile: the home may not be it, one of its
	// direct children (Documents, Desktop, …), or hold it.
	profile string
}

// realProtected is the user's real folders, as the app finds them
// without the probe's environment.
func realProtected() (protected, error) {
	p, err := config.DefaultPaths(appinfo.Name)
	if err != nil {
		return protected{}, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return protected{}, err
	}
	return protected{data: []string{p.Root, p.DataFolder}, profile: home}, nil
}

// samePath and within compare cleaned paths, ignoring case (Windows).
func samePath(a, b string) bool {
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}

// within reports whether child lies inside parent.
func within(child, parent string) bool {
	rel, err := filepath.Rel(strings.ToLower(filepath.Clean(parent)), strings.ToLower(filepath.Clean(child)))
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// resolve is p as Windows finds it, with junctions, symlinks and 8.3
// short names resolved: the deepest part of p that exists goes through
// GetFinalPathNameByHandle, and the rest is joined on. If nothing
// resolves, p comes back cleaned.
func resolve(p string) string {
	p = filepath.Clean(p)
	rest := ""
	for cur := p; ; {
		if fin, err := finalPath(cur); err == nil {
			return filepath.Join(fin, rest)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return p
		}
		rest = filepath.Join(filepath.Base(cur), rest)
		cur = parent
	}
}

// finalPath is the final path of an existing file or folder.
func finalPath(p string) (string, error) {
	n, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return "", err
	}
	h, err := windows.CreateFile(n, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, 512)
	for {
		m, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), 0)
		if err != nil {
			return "", err
		}
		if int(m) < len(buf) {
			s := windows.UTF16ToString(buf[:m])
			if rest, ok := strings.CutPrefix(s, `\\?\UNC\`); ok {
				return `\\` + rest, nil
			}
			return strings.TrimPrefix(s, `\\?\`), nil
		}
		buf = make([]uint16, m+1)
	}
}

// claimHome refuses any -home the probe didn't make. dir must be
// absolute. It must stay clear of the real folders (p), compared both as
// given and resolved, so a junction, symlink or short name to one is
// refused too; and it must not exist, or be empty (the probe then marks
// it), or already hold the marker. So a mistyped -home, such as a real
// profile or data folder, or a fresh install's still-empty data folder,
// is never used.
func claimHome(dir string, p protected) error {
	if !filepath.IsAbs(dir) {
		return fmt.Errorf("refused: %s isn't an absolute path", dir)
	}
	both := func(x string) []string { return []string{x, resolve(x)} }
	for _, x := range both(dir) {
		for _, d := range p.data {
			if d == "" {
				continue
			}
			for _, y := range both(d) {
				if samePath(x, y) || within(x, y) || within(y, x) {
					return fmt.Errorf("refused: %s is, holds or lies in the real app data (%s)", dir, d)
				}
			}
		}
		if p.profile == "" {
			continue
		}
		for _, y := range both(p.profile) {
			if samePath(x, y) || samePath(filepath.Dir(x), y) || within(y, x) {
				return fmt.Errorf("refused: %s is, holds, or sits directly in the user's profile; give a folder deeper down", dir)
			}
		}
	}
	if _, err := os.Stat(filepath.Join(dir, marker)); err == nil {
		return nil
	}
	entries, err := os.ReadDir(dir)
	switch {
	case errors.Is(err, os.ErrNotExist):
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	case err != nil:
		return err
	case len(entries) > 0:
		return fmt.Errorf("refused: %s isn't empty and has no %s; give a new or empty folder", dir, marker)
	}
	return os.WriteFile(filepath.Join(dir, marker), []byte("SPIKE-049 probe scratch home\n"), 0o644)
}

// homeEnv points the app's folders into dir.
func homeEnv(dir string) []string {
	return []string{
		"LOCALAPPDATA=" + filepath.Join(dir, "local"),
		"USERPROFILE=" + filepath.Join(dir, "user"),
		"APPDATA=" + filepath.Join(dir, "roaming"),
		"TEMP=" + filepath.Join(dir, "temp"),
		"TMP=" + filepath.Join(dir, "temp"),
	}
}

func paths(dir string) config.Paths {
	root := filepath.Join(dir, "local", appinfo.Name)
	return config.Paths{Root: root, Settings: filepath.Join(root, "config.yaml"), Registry: filepath.Join(root, "registry.db"),
		Logs: filepath.Join(root, "logs")}.WithDataFolder(filepath.Join(dir, "user", appinfo.Name))
}

// seed makes the scratch home with one project, Coins.
func seed() error {
	for _, d := range []string{"local", "user", "roaming", "temp"} {
		if err := os.MkdirAll(filepath.Join(*home, d), 0o755); err != nil {
			return err
		}
	}
	ctx := context.Background()
	p := paths(*home)
	if err := os.MkdirAll(p.Root, 0o755); err != nil {
		return err
	}
	reg, err := store.OpenRegistry(ctx, p.Registry)
	if err != nil {
		return err
	}
	defer reg.Close()
	pm := project.NewManager(project.Deps{Paths: p, Registry: reg})
	defer pm.CloseAll(ctx)
	if ps, _ := pm.List(ctx); len(ps) > 0 {
		fmt.Println("already seeded:", ps[0].Name)
		return nil
	}
	pid, err := pm.Create(ctx, "Coins")
	if err != nil {
		return err
	}
	if err := mcpserver.SeedProject(ctx, pm, pid); err != nil {
		return err
	}
	fmt.Println("seeded project Coins", pid)
	return nil
}

// bridge is `jenab mcp` with its stdio.
type bridge struct {
	cmd     *exec.Cmd
	in      io.WriteCloser
	out     *bufio.Reader
	stderr  *strings.Builder
	next    int
	nonJSON []string
	exited  chan error
	started time.Time
}

func startBridge(dir string, extra ...string) (*bridge, error) {
	cmd := exec.Command(*exe, "mcp")
	cmd.Env = append(append(os.Environ(), homeEnv(dir)...), "JENAB_MCP_CHANNEL="+*channel)
	cmd.Env = append(cmd.Env, extra...)
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	b := &bridge{cmd: cmd, in: in, out: bufio.NewReaderSize(out, 1<<20), stderr: &strings.Builder{}, exited: make(chan error, 1)}
	cmd.Stderr = &lockedWriter{w: b.stderr}
	b.started = time.Now()
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	go func() { b.exited <- cmd.Wait() }()
	return b, nil
}

type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

func (b *bridge) send(method string, params any) (map[string]any, error) {
	b.next++
	msg, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": b.next, "method": method, "params": params})
	if _, err := b.in.Write(append(msg, '\n')); err != nil {
		return nil, err
	}
	for {
		line, err := b.out.ReadBytes('\n')
		if err != nil {
			return nil, fmt.Errorf("stdout ended: %w (stderr: %s)", err, b.stderr)
		}
		var m map[string]any
		if err := json.Unmarshal(line, &m); err != nil {
			b.nonJSON = append(b.nonJSON, string(line))
			continue
		}
		return m, nil
	}
}

func (b *bridge) notify(method string) {
	msg, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": method})
	b.in.Write(append(msg, '\n'))
}

func (b *bridge) initialize() (time.Duration, error) {
	m, err := b.send("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "spike-probe", "version": "1"}})
	if err != nil {
		return 0, err
	}
	if _, ok := m["result"]; !ok {
		return 0, fmt.Errorf("initialize: %v", m)
	}
	took := time.Since(b.started)
	b.notify("notifications/initialized")
	return took, nil
}

func (b *bridge) call(tool string, args any) (string, bool, error) {
	m, err := b.send("tools/call", map[string]any{"name": tool, "arguments": args})
	if err != nil {
		return "", false, err
	}
	res, _ := m["result"].(map[string]any)
	if res == nil {
		return "", false, fmt.Errorf("no result: %v", m)
	}
	c := res["content"].([]any)[0].(map[string]any)
	isErr, _ := res["isError"].(bool)
	return c["text"].(string), isErr, nil
}

func (b *bridge) close() (time.Duration, error) {
	start := time.Now()
	b.in.Close()
	select {
	case err := <-b.exited:
		return time.Since(start), err
	case <-time.After(10 * time.Second):
		b.cmd.Process.Kill()
		return 0, errors.New("the bridge didn't exit 10 s after stdin closed")
	}
}

// windowsOf counts the top-level windows of pid.
func windowsOf(pid int) int {
	n := 0
	cb := windows.NewCallback(func(h windows.HWND, _ uintptr) uintptr {
		var p uint32
		windows.GetWindowThreadProcessId(h, &p)
		if int(p) == pid {
			n++
		}
		return 1
	})
	windows.EnumWindows(cb, nil)
	return n
}

// empty runs the bridge against a home with nothing in it: it must
// answer initialize and tools/list, say the app isn't running, and leave
// the folder empty (no lock, no database, no settings).
func empty() error {
	dir := filepath.Join(*home, "empty-home")
	os.MkdirAll(dir, 0o755)
	b, err := startBridge(dir)
	if err != nil {
		return err
	}
	took, err := b.initialize()
	if err != nil {
		return err
	}
	fmt.Printf("initialize answered %v after the process started\n", took.Round(time.Millisecond))
	m, err := b.send("tools/list", map[string]any{})
	if err != nil {
		return err
	}
	fmt.Printf("tools/list: %d tools\n", len(m["result"].(map[string]any)["tools"].([]any)))
	txt, isErr, err := b.call("list_projects", map[string]any{})
	fmt.Printf("call without the app: isError=%v %q %v\n", isErr, txt, err)
	fmt.Printf("windows of the bridge: %d\n", windowsOf(b.cmd.Process.Pid))
	d, err := b.close()
	fmt.Printf("exit after stdin closed: %v (%v)\n", d.Round(time.Millisecond), err)
	var files []string
	filepath.Walk(dir, func(p string, _ os.FileInfo, _ error) error {
		if p != dir {
			files = append(files, strings.TrimPrefix(p, dir))
		}
		return nil
	})
	fmt.Printf("files the bridge made in its home: %d %v\n", len(files), files)
	fmt.Printf("non-JSON lines on stdout: %d\n", len(b.nonJSON))
	fmt.Printf("stderr:\n%s", b.stderr)
	return nil
}

// app is the spike build of the app in the scratch home.
type app struct {
	cmd    *exec.Cmd
	exited chan error
}

func startApp(extra ...string) (*app, error) {
	cmd := exec.Command(*exe)
	cmd.Env = append(append(os.Environ(), homeEnv(*home)...), "JENAB_MCP_SPIKE=pipe,tcp,http")
	cmd.Env = append(cmd.Env, extra...)
	start := time.Now()
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	a := &app{cmd: cmd, exited: make(chan error, 1)}
	go func() { a.exited <- cmd.Wait() }()
	// Ready once both channels answer.
	root := paths(*home).Root
	for _, d := range []mcpserver.Dialer{&mcpserver.PipeDialer{Root: root}, &mcpserver.TCPDialer{Root: root}} {
		for {
			_, err := mcpserver.Roundtrip(context.Background(), d, mcpserver.Envelope{Op: "list"})
			if err == nil {
				break
			}
			select {
			case err := <-a.exited:
				return nil, fmt.Errorf("the app ended: %v", err)
			case <-time.After(50 * time.Millisecond):
			}
			if time.Since(start) > 60*time.Second {
				a.kill()
				return nil, fmt.Errorf("the app's %s channel didn't answer in 60 s: %v", d.Name(), err)
			}
		}
	}
	fmt.Printf("app pid %d ready in %v\n", cmd.Process.Pid, time.Since(start).Round(time.Millisecond))
	return a, nil
}

// kill ends the app this probe started (only that process).
func (a *app) kill() time.Time {
	at := time.Now()
	a.cmd.Process.Kill()
	<-a.exited
	return at
}

// session runs the read tools through the bridge on the running app, and
// times calls.
func session() error {
	a, err := startApp()
	if err != nil {
		return err
	}
	defer a.kill()
	b, err := startBridge(*home)
	if err != nil {
		return err
	}
	took, err := b.initialize()
	if err != nil {
		return err
	}
	fmt.Printf("bridge: initialize answered %v after start\n", took.Round(time.Millisecond))
	m, _ := b.send("tools/list", map[string]any{})
	var names []string
	for _, t := range m["result"].(map[string]any)["tools"].([]any) {
		names = append(names, t.(map[string]any)["name"].(string))
	}
	fmt.Printf("tools/list (from the app): %v\n", names)
	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"list_projects", nil},
		{"project_card", map[string]any{"project": "Coins"}},
		{"query", map[string]any{"sql": "SELECT coin, max(price) AS top FROM prices GROUP BY coin"}},
		{"query", map[string]any{"sql": "UPDATE prices SET price = 0"}},
		{"describe_table", map[string]any{"name": "prices"}},
		{"read_memory", nil},
		{"list_views", nil},
		{"list_pages", nil},
		{"read_config", map[string]any{"id": "trend"}},
		{"read_page", map[string]any{"id": "coins", "filters": map[string]any{"coin": "BTC"}}},
		{"search_history", map[string]any{"query": "price"}},
		{"insert", map[string]any{"table": "prices", "rows": []any{map[string]any{"day": "2026-11-21", "coin": "BTC", "price": 1}}}},
		{"query", map[string]any{"project": "Nope", "sql": "SELECT 1"}},
	} {
		if c.args == nil {
			c.args = map[string]any{}
		}
		start := time.Now()
		txt, isErr, err := b.call(c.tool, c.args)
		if err != nil {
			return err
		}
		fmt.Printf("-- %s (%v, isError=%v)\n%s\n", c.tool, time.Since(start).Round(time.Microsecond), isErr, clip(txt, 600))
	}
	for _, c := range []struct {
		tool string
		args map[string]any
	}{{"list_projects", map[string]any{}}, {"query", map[string]any{"sql": "SELECT * FROM prices"}}, {"read_page", map[string]any{"id": "coins"}}} {
		const n = 100
		ts := make([]time.Duration, n)
		for i := range ts {
			start := time.Now()
			if _, isErr, err := b.call(c.tool, c.args); err != nil || isErr {
				return fmt.Errorf("%s: %v", c.tool, err)
			}
			ts[i] = time.Since(start)
		}
		slices.Sort(ts)
		fmt.Printf("latency through the bridge, %s: median %v, p95 %v, max %v (%d calls)\n", c.tool,
			ts[n/2].Round(time.Microsecond), ts[n*95/100].Round(time.Microsecond), ts[n-1].Round(time.Microsecond), n)
	}
	fmt.Printf("windows of the bridge: %d (the app's: %d)\n", windowsOf(b.cmd.Process.Pid), windowsOf(a.cmd.Process.Pid))
	fmt.Printf("non-JSON lines on stdout: %d\n", len(b.nonJSON))
	d, err := b.close()
	fmt.Printf("exit after stdin closed: %v (%v)\n", d.Round(time.Millisecond), err)
	fmt.Printf("bridge stderr lines: %d; first: %s\n", strings.Count(b.stderr.String(), "\n"), firstLine(b.stderr.String()))
	return nil
}

// appGone: the bridge exits when the app it reached goes.
func appGone() error {
	a, err := startApp()
	if err != nil {
		return err
	}
	b, err := startBridge(*home)
	if err != nil {
		a.kill()
		return err
	}
	if _, err := b.initialize(); err != nil {
		return err
	}
	if _, isErr, err := b.call("list_projects", map[string]any{}); err != nil || isErr {
		return fmt.Errorf("first call: %v", err)
	}
	time.Sleep(200 * time.Millisecond) // the watch connects after the call
	at := a.kill()
	select {
	case err := <-b.exited:
		fmt.Printf("the bridge exited %v after the app was killed (%v)\n", time.Since(at).Round(time.Millisecond), err)
	case <-time.After(10 * time.Second):
		b.cmd.Process.Kill()
		return errors.New("the bridge didn't exit 10 s after the app went")
	}
	fmt.Printf("bridge stderr: %s", b.stderr)
	return nil
}

// stay: with JENAB_MCP_STAY=1 the bridge outlives an app restart.
func stay() error {
	a, err := startApp()
	if err != nil {
		return err
	}
	b, err := startBridge(*home, "JENAB_MCP_STAY=1")
	if err != nil {
		a.kill()
		return err
	}
	if _, err := b.initialize(); err != nil {
		return err
	}
	txt, isErr, _ := b.call("query", map[string]any{"sql": "SELECT count(*) AS n FROM prices"})
	fmt.Printf("before: %v %s\n", isErr, clip(txt, 80))
	a.kill()
	txt, isErr, _ = b.call("query", map[string]any{"sql": "SELECT count(*) AS n FROM prices"})
	fmt.Printf("app gone: isError=%v %q\n", isErr, txt)
	start := time.Now()
	a, err = startApp()
	if err != nil {
		return err
	}
	defer a.kill()
	txt, isErr, _ = b.call("query", map[string]any{"sql": "SELECT count(*) AS n FROM prices"})
	fmt.Printf("app back (%v after the restart began): isError=%v %s\n", time.Since(start).Round(time.Millisecond), isErr, clip(txt, 80))
	d, err := b.close()
	fmt.Printf("exit after stdin closed: %v (%v)\n", d.Round(time.Millisecond), err)
	if isErr {
		fmt.Printf("bridge stderr:\n%s", b.stderr)
		if log, err := os.ReadFile(filepath.Join(paths(*home).Logs, "jenab.log")); err == nil {
			fmt.Printf("app log:\n%s", log)
		}
		return fmt.Errorf("the call after the restart failed: %s", txt)
	}
	return nil
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + fmt.Sprintf("… [%d bytes]", len(s))
}

func firstLine(s string) string {
	l, _, _ := strings.Cut(s, "\n")
	return l
}

// httpCheck: option B in the running app, and a change made in the app
// while a bridge client reads. Writes are on here, to see the source the
// change log records.
func httpCheck() error {
	a, err := startApp("JENAB_MCP_SPIKE_WRITES=1")
	if err != nil {
		return err
	}
	killed := false
	defer func() {
		if !killed {
			a.kill()
		}
	}()
	raw, err := os.ReadFile(filepath.Join(paths(*home).Root, mcpserver.HTTPFile))
	if err != nil {
		return err
	}
	var info struct{ URL, Token string }
	json.Unmarshal(raw, &info)
	h := &httpClient{url: info.URL, token: info.Token}
	for _, c := range []struct {
		name string
		hdr  map[string]string
	}{
		{"no token", map[string]string{"Authorization": ""}},
		{"DNS-rebinding Host", map[string]string{"Host": "attacker.example"}},
		{"browser Origin", map[string]string{"Origin": "http://attacker.example"}},
		{"text/plain body", map[string]string{"Content-Type": "text/plain"}},
	} {
		code, _, _ := h.post(initMsg, c.hdr)
		fmt.Printf("option B, %s: HTTP %d\n", c.name, code)
	}
	code, body, sid := h.post(initMsg, nil)
	fmt.Printf("option B initialize: HTTP %d session=%v %s\n", code, sid != "", clip(body, 120))
	h.sid = sid
	h.post(`{"jsonrpc":"2.0","method":"notifications/initialized"}`, nil)

	b, err := startBridge(*home)
	if err != nil {
		return err
	}
	b.initialize()
	count := func() string {
		txt, _, _ := b.call("query", map[string]any{"sql": "SELECT count(*) AS n FROM prices"})
		return strings.ReplaceAll(txt, "\n", " ")
	}
	fmt.Printf("bridge reads before: %s\n", count())
	code, body, _ = h.post(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"insert","arguments":{"table":"prices","rows":[{"day":"2026-11-22","coin":"ETH","price":3200}]}}}`, nil)
	fmt.Printf("option B insert: HTTP %d %s\n", code, clip(body, 200))
	fmt.Printf("bridge reads after: %s\n", count())
	const n = 100
	ts := make([]time.Duration, n)
	call := `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"query","arguments":{"sql":"SELECT * FROM prices"}}}`
	for i := range ts {
		start := time.Now()
		if code, _, _ := h.post(call, nil); code != 200 {
			return fmt.Errorf("HTTP %d", code)
		}
		ts[i] = time.Since(start)
	}
	slices.Sort(ts)
	fmt.Printf("latency over option B, query: median %v, p95 %v (%d calls, keep-alive)\n", ts[n/2].Round(time.Microsecond), ts[n*95/100].Round(time.Microsecond), n)
	b.close()
	a.kill()
	killed = true
	code, _, _ = h.post(call, nil)
	fmt.Printf("option B with the app closed: HTTP %d (connection refused shows as 0)\n", code)
	return changeLog()
}

const initMsg = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"Claude Code","version":"probe"}}}`

// changeLog prints the newest change-log entries of the scratch project.
func changeLog() error {
	ctx := context.Background()
	p := paths(*home)
	reg, err := store.OpenRegistry(ctx, p.Registry)
	if err != nil {
		return err
	}
	defer reg.Close()
	pm := project.NewManager(project.Deps{Paths: p, Registry: reg})
	defer pm.CloseAll(ctx)
	ps, err := pm.List(ctx)
	if err != nil || len(ps) == 0 {
		return fmt.Errorf("no project: %v", err)
	}
	pr, err := pm.Open(ctx, ps[0].ID)
	if err != nil {
		return err
	}
	defer pr.Release()
	rows, err := store.Do(ctx, pr.DB.DB, 0, func(tx *sql.Tx) ([]string, error) {
		r, err := tx.Query(`SELECT source, target, op FROM _jenab_changes ORDER BY rowid DESC LIMIT 3`)
		if err != nil {
			return nil, err
		}
		defer r.Close()
		var out []string
		for r.Next() {
			var s, t, o string
			r.Scan(&s, &t, &o)
			out = append(out, s+" "+t+" "+o)
		}
		return out, r.Err()
	})
	fmt.Printf("newest change-log entries: %v (%v)\n", rows, err)
	return err
}

type httpClient struct {
	url, token, sid string
}

func (h *httpClient) post(body string, hdr map[string]string) (int, string, string) {
	req, _ := http.NewRequest("POST", h.url, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+h.token)
	if h.sid != "" {
		req.Header.Set("Mcp-Session-Id", h.sid)
	}
	for k, v := range hdr {
		switch {
		case k == "Host":
			req.Host = v
		case v == "":
			req.Header.Del(k)
		default:
			req.Header.Set(k, v)
		}
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err.Error(), ""
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, strings.TrimSpace(string(b)), resp.Header.Get("Mcp-Session-Id")
}
