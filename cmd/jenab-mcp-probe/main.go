//go:build windows

// Command jenab-mcp-probe checks TASK-085's MCP server with real
// processes: it seeds a scratch home, starts the bench build of the app
// in it, and runs `Jenab.exe mcp` as an MCP client starts it, over stdio.
// It never touches the user's own app data: every process gets
// LOCALAPPDATA, USERPROFILE, APPDATA, TEMP and TMP inside -home, and the
// bench build keeps keys in memory, never in the keychain.
//
//	go build -tags bench -o <scratch>/Jenab.exe ./cmd/desktop
//	go run ./cmd/jenab-mcp-probe -exe <scratch>/Jenab.exe -home <scratch>/h [-step all] [-n 25]
//
// -home must lie in the temp folder (os.TempDir), with no folder above it
// holding the app's files. Keep it short: MyGo's single-instance socket
// lives in its TEMP, and Windows refuses a socket path over about 100
// characters.
package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"debug/buildinfo"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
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
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/limit"
	"github.com/amir-saatchi/jenab/internal/mcpserver"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/sqlworker"
	"github.com/amir-saatchi/jenab/internal/store"
)

var (
	exe   = flag.String("exe", "", "the bench build of the app (go build -tags bench ./cmd/desktop)")
	home  = flag.String("home", "", "a new or empty scratch folder for the app's data")
	step  = flag.String("step", "all", "comma-separated: empty, seed, off, session, quit, restart, update, hold, writes, retry, all")
	runs  = flag.Int("n", 25, "runs of the restart step")
	kill  = flag.Bool("kill", false, "restart: kill the app, as a crash, instead of quitting it")
	feed  = flag.String("feed", "", "update: the local feed folder, holding the next version")
	newer = flag.String("want", "", "update: the version the update brings")
	hold  = flag.Duration("hold", 2*time.Minute, "hold: how long to keep the app up; a file named stop in -home ends it sooner")
	mcpOn = flag.Bool("on", true, "hold: the MCP setting")
	allow = flag.Bool("writes", false, "hold: let other apps change projects (Other apps (MCP): Read and change), asking as -ask says")
	ask   = flag.String("ask", "never", "hold -writes: Ask before changes: never, always or every")
)

func main() {
	sqlworker.IfWorker()
	flag.Parse()
	if *exe == "" || *home == "" {
		log.Fatal("-exe and -home are needed")
	}
	var err error
	if *home, err = filepath.Abs(*home); err != nil {
		log.Fatal(err)
	}
	if *exe, err = filepath.Abs(*exe); err != nil {
		log.Fatal(err)
	}
	if err := benchBuild(*exe); err != nil {
		log.Fatal(err)
	}
	prot, err := realProtected()
	if err != nil {
		log.Fatal(err)
	}
	if err := claimHome(*home, prot); err != nil {
		log.Fatal(err)
	}
	steps := map[string]func() error{"empty": empty, "seed": seed, "off": settingOff, "session": session,
		"quit": quitDuringCall, "restart": restart, "update": update, "hold": holdApp, "writes": writes, "retry": retry}
	order := []string{"empty", "seed", "off", "session", "quit", "restart"}
	if *step != "all" {
		order = strings.Split(*step, ",")
	}
	for _, s := range order {
		f, ok := steps[s]
		if !ok {
			log.Fatalf("no step %s", s)
		}
		fmt.Printf("\n== %s\n", s)
		if err := f(); err != nil {
			fmt.Printf("FAIL %s: %v\n", s, err)
			os.Exit(1)
		}
	}
}

// appPackage is the app's main package.
const appPackage = "github.com/amir-saatchi/jenab/cmd/desktop"

// benchBuild refuses an exe that isn't the app built with the bench tag:
// another build keeps keys in the user's keychain, and the update step
// would run the real updater on it. It reads the build info Go writes
// into the exe, and doesn't start it.
func benchBuild(exe string) error {
	bi, err := buildinfo.ReadFile(exe)
	if err != nil {
		return fmt.Errorf("refused: %s has no Go build info: %w", exe, err)
	}
	if bi.Path != appPackage {
		return fmt.Errorf("refused: %s is %q, not the app (%s)", exe, bi.Path, appPackage)
	}
	for _, s := range bi.Settings {
		if s.Key == "-tags" && slices.Contains(strings.Split(s.Value, ","), "bench") {
			return nil
		}
	}
	return fmt.Errorf("refused: %s isn't a bench build (go build -tags bench ./cmd/desktop)", exe)
}

// marker is the file that says a folder is the probe's scratch home.
const marker = ".jenab-mcp-probe"

// protected are the real folders the probe's home must stay clear of,
// and the temp folder it must lie in.
type protected struct {
	data    []string // the real data root and default data folder
	profile string   // the user's profile
	temp    string   // the folder every home lies in
}

// realProtected is the user's real folders, as the app finds them
// without the probe's environment, and the temp folder. It reads no file:
// a data folder the user chose elsewhere is kept clear of by the temp
// rule and by dataSigns.
func realProtected() (protected, error) {
	p, err := config.DefaultPaths(appinfo.Name)
	if err != nil {
		return protected{}, err
	}
	h, err := os.UserHomeDir()
	if err != nil {
		return protected{}, err
	}
	return protected{data: []string{p.Root, p.DataFolder}, profile: h, temp: os.TempDir()}, nil
}

// dataSigns are names the app keeps in a data root (registry.db,
// config.yaml, app.lock), a data folder (projects) or a project
// (jenab.lock). A home under a folder holding one may lie in real app
// data, as a new subfolder of a data folder would. Only whether they
// exist is checked; nothing is read.
var dataSigns = []string{"registry.db", "config.yaml", "app.lock", "projects", "jenab.lock"}

// dataAbove is the first folder above dir that holds one of dataSigns,
// and that name; "" when none does.
func dataAbove(dir string) (string, string) {
	for a := filepath.Dir(dir); ; a = filepath.Dir(a) {
		for _, n := range dataSigns {
			if _, err := os.Lstat(filepath.Join(a, n)); err == nil {
				return a, n
			}
		}
		if filepath.Dir(a) == a {
			return "", ""
		}
	}
}

func samePath(a, b string) bool { return strings.EqualFold(filepath.Clean(a), filepath.Clean(b)) }

// within reports whether child lies inside parent.
func within(child, parent string) bool {
	rel, err := filepath.Rel(strings.ToLower(filepath.Clean(parent)), strings.ToLower(filepath.Clean(child)))
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// resolve is p as Windows finds it, with junctions, symlinks and 8.3
// short names resolved: the deepest part of p that exists goes through
// GetFinalPathNameByHandle, and the rest is joined on.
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

// claimHome refuses any -home the probe didn't make: it must lie in the
// temp folder, stay clear of the real folders, with no folder above it
// holding the app's files (dataSigns), all as given and resolved, and be
// new, empty (the probe then marks it) or hold the marker.
func claimHome(dir string, p protected) error {
	both := func(x string) []string { return []string{x, resolve(x)} }
	// The path as Windows finds it decides: a junction in dir may point
	// out of the temp folder while the path as given lies in it.
	if p.temp == "" || !within(resolve(dir), resolve(p.temp)) {
		return fmt.Errorf("refused: %s isn't in the temp folder %s (as Windows finds both, junctions resolved)", dir, p.temp)
	}
	for _, x := range both(dir) {
		if a, n := dataAbove(x); a != "" {
			return fmt.Errorf("refused: %s lies under %s, which holds %s: it may be real app data. "+
				"Any folder of that name above the home refuses it, such as C:\\projects for a home on C:; "+
				"point TEMP and TMP at a folder under none of them to run the probe", dir, a, n)
		}
		for _, d := range p.data {
			for _, y := range both(d) {
				if d != "" && (samePath(x, y) || within(x, y) || within(y, x)) {
					return fmt.Errorf("refused: %s is, holds or lies in the real app data", dir)
				}
			}
		}
		for _, y := range both(p.profile) {
			if samePath(x, y) || samePath(filepath.Dir(x), y) || within(y, x) {
				return fmt.Errorf("refused: %s is, holds, or sits directly in the user's profile", dir)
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
		return fmt.Errorf("refused: %s isn't empty and has no %s", dir, marker)
	}
	return os.WriteFile(filepath.Join(dir, marker), []byte("jenab-mcp-probe scratch home\n"), 0o644)
}

// homeEnv points the app's folders into dir.
func homeEnv(dir string) []string {
	return []string{
		"LOCALAPPDATA=" + filepath.Join(dir, "l"),
		"USERPROFILE=" + filepath.Join(dir, "u"),
		"APPDATA=" + filepath.Join(dir, "r"),
		"TEMP=" + filepath.Join(dir, "t"),
		"TMP=" + filepath.Join(dir, "t"),
	}
}

func paths(dir string) config.Paths {
	root := filepath.Join(dir, "l", appinfo.Name)
	return config.Paths{Root: root, Settings: filepath.Join(root, "config.yaml"), Registry: filepath.Join(root, "registry.db"),
		Logs: filepath.Join(root, "logs")}.WithDataFolder(filepath.Join(dir, "u", appinfo.Name))
}

// setSetting writes the scratch home's settings: the MCP setting, and
// updates off unless the update step runs.
func setSetting(mcp bool, updates string) error {
	p := paths(*home)
	s, _, err := config.LoadSettings(p.Settings)
	if err != nil {
		return err
	}
	s.MCP = config.MCPModeOff
	if mcp {
		s.MCP = config.MCPModeRead
	}
	s.Updates.Mode = updates
	return config.SaveSettings(p.Settings, s)
}

// seed makes the scratch home with one project, Coins: a prices table,
// memory, two views and a page.
func seed() error {
	for _, d := range []string{"l", "u", "r", "t"} {
		if err := os.MkdirAll(filepath.Join(*home, d), 0o755); err != nil {
			return err
		}
	}
	ctx := context.Background()
	p := paths(*home)
	if err := os.MkdirAll(p.Root, 0o755); err != nil {
		return err
	}
	if err := setSetting(true, "off"); err != nil {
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
	pr, err := pm.Open(ctx, pid)
	if err != nil {
		return err
	}
	defer pr.Release()
	_, err = store.Do(ctx, pr.DB.DB, limit.Interactive, func(tx *sql.Tx) (struct{}, error) {
		for _, s := range []string{
			`CREATE TABLE prices(day TEXT NOT NULL, coin TEXT NOT NULL, price REAL, PRIMARY KEY (day, coin)) WITHOUT ROWID`,
			`INSERT INTO prices VALUES ('2026-11-18', 'BTC', 90000), ('2026-11-19', 'BTC', 91000), ('2026-11-18', 'ETH', 3000), ('2026-11-19', 'ETH', 3100)`,
		} {
			if _, err := tx.Exec(s); err != nil {
				return struct{}{}, err
			}
		}
		return struct{}{}, nil
	})
	if err != nil {
		return err
	}
	for _, c := range []store.ConfigSave{
		{Kind: store.KindView, ID: "prices", Type: "table", Title: "Prices", YAML: "version: 1\nid: prices\ntitle: Prices\ntype: table\n" +
			"query: SELECT day, coin, price FROM prices WHERE (:coin IS NULL OR coin = :coin)\n" +
			"filters:\n  - { param: coin, control: select, options: [BTC, ETH] }\n" +
			"default_sort: { field: day, direction: asc }\n" +
			"columns:\n  - { field: day, format: date }\n  - { field: coin }\n  - { field: price, format: currency, format_options: { currency: USD } }\n"},
		{Kind: store.KindView, ID: "trend", Type: "chart", Title: "Trend", YAML: "version: 1\nid: trend\ntitle: Trend\ntype: chart\nchart_type: line\n" +
			"query: SELECT day, price FROM prices WHERE coin = coalesce(:coin, 'BTC') ORDER BY day\nx: { field: day, format: date }\ny:\n  - { field: price }\n"},
		{Kind: store.KindPage, ID: "coins", Title: "Coins", YAML: "version: 1\nid: coins\ntitle: Coins\n" +
			"filters:\n  - { param: coin, control: select, options: [BTC, ETH] }\nrows:\n  - [ { view: prices }, { view: trend } ]\n"},
	} {
		c.Source = id.SourceUser
		if _, err := pr.DB.SaveConfig(ctx, c); err != nil {
			return err
		}
	}
	if _, err := pr.DB.UpdateMemory(ctx, store.MemoryEdit{Section: "goals", Content: "Track BTC and ETH prices every day.", Source: id.SourceUser}); err != nil {
		return err
	}
	fmt.Println("seeded project Coins", pid)
	return nil
}

// bridge is `Jenab.exe mcp` with its stdio.
type bridge struct {
	cmd     *exec.Cmd
	in      io.WriteCloser
	lines   chan []byte // stdout's lines
	stderr  *lockedBuf
	next    int
	nonJSON []string
	exited  chan error
	started time.Time
}

type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func startBridge(dir string) (*bridge, error) {
	cmd := exec.Command(*exe, "mcp")
	cmd.Env = append(os.Environ(), homeEnv(dir)...)
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	b := &bridge{cmd: cmd, in: in, lines: make(chan []byte, 64), stderr: &lockedBuf{}, exited: make(chan error, 1)}
	cmd.Stderr = b.stderr
	b.started = time.Now()
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	go func() {
		r := bufio.NewReaderSize(out, 1<<20)
		for {
			line, err := r.ReadBytes('\n')
			if len(line) > 0 {
				b.lines <- line
			}
			if err != nil {
				close(b.lines)
				return
			}
		}
	}()
	go func() { b.exited <- cmd.Wait() }()
	return b, nil
}

// read waits up to wait for the next JSON message on stdout.
func (b *bridge) read(wait time.Duration) (map[string]any, error) {
	deadline := time.After(wait)
	for {
		select {
		case line, ok := <-b.lines:
			if !ok {
				return nil, fmt.Errorf("stdout ended (stderr: %s)", b.stderr)
			}
			var m map[string]any
			if err := json.Unmarshal(line, &m); err != nil {
				b.nonJSON = append(b.nonJSON, string(line))
				continue
			}
			return m, nil
		case <-deadline:
			return nil, fmt.Errorf("no answer in %v", wait)
		}
	}
}

func (b *bridge) write(msg any) error {
	raw, _ := json.Marshal(msg)
	_, err := b.in.Write(append(raw, '\n'))
	return err
}

func (b *bridge) send(method string, params any) (map[string]any, error) {
	b.next++
	if err := b.write(map[string]any{"jsonrpc": "2.0", "id": b.next, "method": method, "params": params}); err != nil {
		return nil, err
	}
	wait := 120 * time.Second
	if p, ok := params.(map[string]any); ok && method == "tools/call" {
		if name, _ := p["name"].(string); mcpserver.IsWrite(name) {
			wait += mcpserver.ApprovalWait // a write may wait for the user that long
		}
	}
	return b.read(wait)
}

func (b *bridge) initialize() (time.Duration, error) {
	m, err := b.send("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "jenab-mcp-probe", "version": "1"}})
	if err != nil {
		return 0, err
	}
	if _, ok := m["result"]; !ok {
		return 0, fmt.Errorf("initialize: %v", m)
	}
	took := time.Since(b.started)
	b.write(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})
	return took, nil
}

func resultOf(m map[string]any) (string, bool, map[string]any, error) {
	if e, ok := m["error"].(map[string]any); ok {
		// A protocol error, such as the SDK's answer to an unknown tool.
		return fmt.Sprintf("JSON-RPC error %v: %v", e["code"], e["message"]), true, nil, nil
	}
	res, _ := m["result"].(map[string]any)
	if res == nil {
		return "", false, nil, fmt.Errorf("no result: %v", m)
	}
	c := res["content"].([]any)[0].(map[string]any)
	isErr, _ := res["isError"].(bool)
	meta, _ := res["_meta"].(map[string]any)
	return c["text"].(string), isErr, meta, nil
}

func (b *bridge) call(tool string, args any) (string, bool, error) {
	if args == nil {
		args = map[string]any{}
	}
	m, err := b.send("tools/call", map[string]any{"name": tool, "arguments": args})
	if err != nil {
		return "", false, err
	}
	txt, isErr, _, err := resultOf(m)
	return txt, isErr, err
}

// close closes stdin and waits for the bridge to exit.
func (b *bridge) close() (time.Duration, error) {
	start := time.Now()
	b.in.Close()
	return b.waitExit(start, 15*time.Second)
}

func (b *bridge) waitExit(from time.Time, wait time.Duration) (time.Duration, error) {
	select {
	case err := <-b.exited:
		return time.Since(from), err
	case <-time.After(wait):
		b.cmd.Process.Kill()
		<-b.exited
		return 0, fmt.Errorf("the bridge didn't exit in %v", wait)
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

// empty runs the bridge against a home with nothing in it: it answers
// initialize and tools/list, gives the setting-off text (no settings file
// reads as the defaults, where the setting is off; the text says to start
// Jenab too), and leaves the folder empty (no lock, no database, no
// settings).
func empty() error {
	dir := filepath.Join(*home, "e")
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
	txt, isErr, err := b.call("list_projects", nil)
	fmt.Printf("call without the app: isError=%v %q %v\n", isErr, txt, err)
	if txt != mcpserver.SettingOffText {
		return errors.New("not the setting-off text")
	}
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
	fmt.Printf("stderr: %q\n", b.stderr)
	if len(files) > 0 || len(b.nonJSON) > 0 {
		return errors.New("the bridge left files or wrote non-JSON")
	}
	return nil
}

// app is the bench build of the app in the scratch home.
type app struct {
	cmd    *exec.Cmd
	exited chan error
	port   int
	token  string
	start  time.Time
	ended  bool // the probe saw it end
}

func startApp(extra ...string) (*app, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	tok := make([]byte, 16)
	rand.Read(tok)
	a := &app{port: port, token: hex.EncodeToString(tok), exited: make(chan error, 1)}
	a.cmd = exec.Command(*exe)
	a.cmd.Env = append(append(os.Environ(), homeEnv(*home)...), fmt.Sprintf("JENAB_BENCH_PORT=%d", port), "JENAB_BENCH_TOKEN="+a.token)
	a.cmd.Env = append(a.cmd.Env, extra...)
	a.start = time.Now()
	if err := a.cmd.Start(); err != nil {
		return nil, err
	}
	go func() { a.exited <- a.cmd.Wait() }()
	return a, nil
}

// waitPipe waits until the app's channel answers a call.
func (a *app) waitPipe() (time.Duration, error) {
	d := mcpserver.NewDialer(paths(*home).Root)
	for {
		_, err := mcpserver.Roundtrip(context.Background(), d, mcpserver.Envelope{V: 1, Op: "call", Client: "probe", Tool: "list_projects"})
		if err == nil {
			return time.Since(a.start), nil
		}
		select {
		case err := <-a.exited:
			a.exited <- err
			return 0, fmt.Errorf("the app ended: %v", err)
		case <-time.After(20 * time.Millisecond):
		}
		if time.Since(a.start) > 60*time.Second {
			return 0, fmt.Errorf("the app's channel didn't answer in 60 s: %v", err)
		}
	}
}

// bench calls the app's bench port.
func (a *app) bench(method, path string) ([]byte, error) {
	req, _ := http.NewRequest(method, fmt.Sprintf("http://127.0.0.1:%d%s", a.port, path), nil)
	req.Header.Set("X-Jenab-Bench-Token", a.token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return body, fmt.Errorf("%s %s: %s %s", method, path, resp.Status, body)
	}
	return body, nil
}

// waitLoaded waits until the bench port says the projects are loaded.
func (a *app) waitLoaded() error {
	for time.Since(a.start) < 60*time.Second {
		if body, err := a.bench("GET", "/state"); err == nil {
			var s struct{ Loaded bool }
			if json.Unmarshal(body, &s) == nil && s.Loaded {
				return nil
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	return errors.New("the app didn't load its projects in 60 s")
}

// quit asks the app to quit, as its menu does, and waits for it to end.
// The bench port opens after the pipe, so a quit right after the first
// call may find it shut: the request is sent again while the port refuses
// it, for up to 10 s. If the app can't be asked, it is killed, so no copy
// this probe started stays.
func (a *app) quit() (time.Duration, error) {
	var from time.Time
	for deadline := time.Now().Add(10 * time.Second); ; {
		from = time.Now()
		_, err := a.bench("POST", "/quit")
		if err == nil {
			break
		}
		select {
		case xerr := <-a.exited: // no port will open: the app has ended
			a.ended = true
			return 0, fmt.Errorf("the app ended before it could be asked to quit (%v); the request: %w", xerr, err)
		default:
		}
		var oe *net.OpError
		if !errors.As(err, &oe) || oe.Op != "dial" || time.Now().After(deadline) {
			a.kill()
			return 0, err
		}
		time.Sleep(50 * time.Millisecond)
	}
	select {
	case err := <-a.exited:
		a.ended = true
		return time.Since(from), err
	case <-time.After(30 * time.Second):
		a.kill()
		return 0, errors.New("the app didn't quit in 30 s")
	}
}

// kill ends the app this probe started (only that process), unless it
// has ended.
func (a *app) kill() {
	if a.ended {
		return
	}
	a.cmd.Process.Kill()
	<-a.exited
	a.ended = true
}

// appLog is the end of the scratch app's log.
func appLog() string {
	b, err := os.ReadFile(filepath.Join(paths(*home).Logs, "jenab.log"))
	if err != nil {
		return err.Error()
	}
	if len(b) > 6000 {
		b = b[len(b)-6000:]
	}
	return string(b)
}

// settingOff: with the setting off the app makes no pipe, and a call
// says how to turn it on.
func settingOff() error {
	if err := setSetting(false, "off"); err != nil {
		return err
	}
	defer setSetting(true, "off")
	a, err := startApp()
	if err != nil {
		return err
	}
	defer a.kill()
	if err := a.waitLoaded(); err != nil {
		return err
	}
	_, err = mcpserver.Roundtrip(context.Background(), mcpserver.NewDialer(paths(*home).Root), mcpserver.Envelope{V: 1, Op: "call", Tool: "list_projects"})
	fmt.Printf("the pipe with the setting off: %v\n", err)
	if !errors.Is(err, mcpserver.ErrNotRunning) {
		return errors.New("a pipe answers with the setting off")
	}
	b, err := startBridge(*home)
	if err != nil {
		return err
	}
	if _, err := b.initialize(); err != nil {
		return err
	}
	txt, isErr, err := b.call("list_projects", nil)
	fmt.Printf("call: isError=%v %q %v\n", isErr, txt, err)
	b.close()
	if txt != mcpserver.SettingOffText {
		return errors.New("not the setting-off text")
	}
	d, err := a.quit()
	fmt.Printf("the app quit in %v (%v)\n", d.Round(time.Millisecond), err)
	return nil
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + fmt.Sprintf("… [%d bytes]", len(s))
}

// session runs the read tools through the bridge on the running app, and
// times calls.
func session() error {
	a, err := startApp()
	if err != nil {
		return err
	}
	defer a.kill()
	ready, err := a.waitPipe()
	if err != nil {
		return err
	}
	fmt.Printf("the app's pipe answered %v after start\n", ready.Round(time.Millisecond))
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
	fmt.Printf("tools/list: %v\n", names)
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
		start := time.Now()
		txt, isErr, err := b.call(c.tool, c.args)
		if err != nil {
			return err
		}
		fmt.Printf("-- %s (%v, isError=%v)\n%s\n", c.tool, time.Since(start).Round(time.Microsecond), isErr, clip(txt, 500))
	}
	for _, c := range []struct {
		tool string
		args map[string]any
	}{{"list_projects", nil}, {"query", map[string]any{"sql": "SELECT * FROM prices"}}, {"read_page", map[string]any{"id": "coins"}}} {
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
	fmt.Printf("bridge stderr: %q\n", clip(b.stderr.String(), 400))
	if len(b.nonJSON) > 0 {
		return errors.New("non-JSON on stdout")
	}
	q, err := a.quit()
	fmt.Printf("the app quit in %v (%v)\n", q.Round(time.Millisecond), err)
	return nil
}

// slowSQL runs until it is stopped, or the guard's 10 s limit ends it.
const slowSQL = `WITH RECURSIVE c(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM c) SELECT count(*) AS n FROM c`

// quitDuringCall: the app quits gracefully while a call runs. The call
// gets an answer, the bridge exits, and the app ends within its quit
// limits.
func quitDuringCall() error {
	a, err := startApp()
	if err != nil {
		return err
	}
	if _, err := a.waitPipe(); err != nil {
		a.kill()
		return err
	}
	b, err := startBridge(*home)
	if err != nil {
		a.kill()
		return err
	}
	if _, err := b.initialize(); err != nil {
		a.kill()
		return err
	}
	b.next++
	b.write(map[string]any{"jsonrpc": "2.0", "id": b.next, "method": "tools/call",
		"params": map[string]any{"name": "query", "arguments": map[string]any{"sql": slowSQL}}})
	time.Sleep(time.Second) // into the query
	from := time.Now()
	type answer struct {
		m   map[string]any
		err error
		at  time.Time
	}
	ans := make(chan answer, 1)
	go func() {
		m, err := b.read(60 * time.Second)
		ans <- answer{m, err, time.Now()}
	}()
	q, qerr := a.quit()
	fmt.Printf("the app quit %v after /quit (%v)\n", q.Round(time.Millisecond), qerr)
	an := <-ans
	if an.err != nil {
		fmt.Printf("the call got no answer: %v\n", an.err)
	} else {
		txt, isErr, _, _ := resultOf(an.m)
		fmt.Printf("the call's answer, %v after /quit: isError=%v %q\n", an.at.Sub(from).Round(time.Millisecond), isErr, clip(txt, 300))
	}
	d, err := b.waitExit(from, 20*time.Second)
	fmt.Printf("the bridge exited %v after /quit (%v)\n", d.Round(time.Millisecond), err)
	fmt.Printf("bridge stderr: %q\n", clip(b.stderr.String(), 600))
	if qerr != nil || an.err != nil || err != nil {
		fmt.Printf("app log:\n%s\n", appLog())
		return errors.New("see above")
	}
	return nil
}

// restart is SPIKE-049's open failure, run n times: a bridge started
// while the app is down says so; once the app is up, its first call is
// timed; the app quits (or, with -kill, is killed) and the bridge exits.
func restart() error {
	var firsts, exits []time.Duration
	fails := 0
	for i := 1; i <= *runs; i++ {
		b, err := startBridge(*home)
		if err != nil {
			return err
		}
		if _, err := b.initialize(); err != nil {
			return err
		}
		if txt, _, err := b.call("list_projects", nil); err != nil || txt != mcpserver.NotRunningText {
			return fmt.Errorf("run %d, before the app: %q %v", i, txt, err)
		}
		a, err := startApp()
		if err != nil {
			return err
		}
		ready, err := a.waitPipe()
		if err != nil {
			a.kill()
			return fmt.Errorf("run %d: %v", i, err)
		}
		start := time.Now()
		txt, isErr, err := b.call("query", map[string]any{"sql": "SELECT count(*) AS n FROM prices"})
		first := time.Since(start)
		firsts = append(firsts, first)
		bad := err != nil || isErr || first > 5*time.Second
		time.Sleep(100 * time.Millisecond) // the watch opens after the first call
		var q time.Duration
		var qerr error
		if *kill {
			from := time.Now()
			a.kill()
			q = time.Since(from)
		} else {
			q, qerr = a.quit()
		}
		exit, xerr := b.waitExit(time.Now().Add(-q), 20*time.Second)
		exits = append(exits, exit)
		fmt.Printf("run %2d: app ready %v, first call %v (isError=%v), quit %v, bridge exit %v after /quit\n", i,
			ready.Round(time.Millisecond), first.Round(time.Microsecond), isErr, q.Round(time.Millisecond), exit.Round(time.Millisecond))
		if bad || qerr != nil || xerr != nil {
			fails++
			fmt.Printf("FAILED run %d: call %q %v; quit %v; exit %v\nbridge stderr:\n%s\napp log:\n%s\n", i, clip(txt, 200), err, qerr, xerr, b.stderr, appLog())
		}
	}
	slices.Sort(firsts)
	slices.Sort(exits)
	n := len(firsts)
	fmt.Printf("first call after the app came up: median %v, max %v; bridge exit after /quit: median %v, max %v; %d of %d runs failed\n",
		firsts[n/2].Round(time.Microsecond), firsts[n-1].Round(time.Microsecond), exits[n/2].Round(time.Millisecond), exits[n-1].Round(time.Millisecond), fails, n)
	if fails > 0 {
		return fmt.Errorf("%d runs failed", fails)
	}
	return nil
}

// update: the app updates itself from a local feed with a bridge
// running. The bridge exits when the old copy quits, and a new bridge
// reads from the new copy.
func update() error {
	if *feed == "" || *newer == "" {
		return errors.New("update needs -feed and -want")
	}
	if err := setSetting(true, "notify"); err != nil {
		return err
	}
	defer setSetting(true, "off")
	a, err := startApp("JENAB_UPDATE_FEED=" + *feed)
	if err != nil {
		return err
	}
	if _, err := a.waitPipe(); err != nil {
		a.kill()
		return err
	}
	if err := a.waitLoaded(); err != nil { // the bench port opens after the pipe
		a.kill()
		return err
	}
	b, err := startBridge(*home)
	if err != nil {
		a.kill()
		return err
	}
	b.initialize()
	if _, isErr, err := b.call("list_projects", nil); err != nil || isErr {
		a.kill()
		return fmt.Errorf("first call: %v", err)
	}
	state := func(a *app) (string, string) {
		body, _ := a.bench("GET", "/state")
		var s struct {
			Version string
			Update  struct{ State, Version, Err string }
		}
		json.Unmarshal(body, &s)
		return s.Version, s.Update.State + " " + s.Update.Version + " " + s.Update.Err
	}
	v, u := state(a)
	fmt.Printf("running %s, updater: %s\n", v, u)
	for _, do := range []string{"check", "install"} {
		if _, err := a.bench("POST", "/update?do="+do); err != nil {
			a.kill()
			return err
		}
		time.Sleep(3 * time.Second)
		_, u = state(a)
		fmt.Printf("after %s: %s\n", do, u)
	}
	from := time.Now()
	if _, err := a.bench("POST", "/update?do=restart"); err != nil {
		a.kill()
		return err
	}
	var aerr error
	select {
	case aerr = <-a.exited:
		a.ended = true
		fmt.Printf("the old copy ended %v after restart (%v)\n", time.Since(from).Round(time.Millisecond), aerr)
	case <-time.After(30 * time.Second):
		a.kill()
		return errors.New("the old copy didn't end in 30 s")
	}
	d, err := b.waitExit(from, 20*time.Second)
	fmt.Printf("the bridge exited %v after restart (%v); stderr: %q\n", d.Round(time.Millisecond), err, clip(b.stderr.String(), 400))
	// The new copy was started by the updater, not by the probe; it
	// answers on the same pipe.
	d2 := mcpserver.NewDialer(paths(*home).Root)
	var ready time.Duration
	for {
		if _, err := mcpserver.Roundtrip(context.Background(), d2, mcpserver.Envelope{V: 1, Op: "call", Client: "probe", Tool: "list_projects"}); err == nil {
			ready = time.Since(from)
			break
		}
		if time.Since(from) > 60*time.Second {
			return errors.New("no new copy answered in 60 s")
		}
		time.Sleep(50 * time.Millisecond)
	}
	fmt.Printf("the new copy's pipe answered %v after restart\n", ready.Round(time.Millisecond))
	b2, err := startBridge(*home)
	if err != nil {
		return err
	}
	b2.initialize()
	txt, isErr, err := b2.call("query", map[string]any{"sql": "SELECT count(*) AS n FROM prices"})
	fmt.Printf("a new bridge reads from the new copy: isError=%v %q %v\n", isErr, clip(txt, 200), err)
	b2.close()
	fmt.Printf("the new copy is left running; quit it with its bench port or its window (it isn't this probe's child): want %s\n", *newer)
	return nil
}

// holdApp keeps the app up in the scratch home, with the setting -on,
// for checks by hand or with another client such as Claude Code: for
// -hold, or until a file named stop appears in -home. Then it quits.
func holdApp() error {
	if err := setSetting(*mcpOn, "off"); err != nil {
		return err
	}
	defer setSetting(true, "off")
	if *allow {
		if err := setWrites(*ask); err != nil {
			return err
		}
		defer setWrites("")
	}
	stopFile := filepath.Join(*home, "stop")
	os.Remove(stopFile)
	a, err := startApp()
	if err != nil {
		return err
	}
	defer a.kill()
	if err := a.waitLoaded(); err != nil {
		return err
	}
	// The bench port, for checks by hand (a picture, a click) while it
	// holds; the file goes when the app quits.
	port := filepath.Join(*home, "bench.json")
	if raw, err := json.Marshal(map[string]any{"port": a.port, "token": a.token}); err == nil && os.WriteFile(port, raw, 0o600) == nil {
		defer os.Remove(port)
	}
	fmt.Printf("the app is up (MCP setting %v, writes %v, ask %s); holding for %v or until %s exists\n", *mcpOn, *allow, *ask, *hold, filepath.Base(stopFile))
	end := time.Now().Add(*hold)
	for time.Now().Before(end) {
		if _, err := os.Stat(stopFile); err == nil {
			os.Remove(stopFile)
			break
		}
		select {
		case err := <-a.exited:
			a.ended = true
			return fmt.Errorf("the app ended: %v", err)
		case <-time.After(200 * time.Millisecond):
		}
	}
	d, err := a.quit()
	fmt.Printf("the app quit in %v (%v)\n", d.Round(time.Millisecond), err)
	return err
}

// writes checks the writes of TASK-086 and TASK-087 with real
// processes. Under Don't ask, the bridge adds a row to Coins with no card.
// Then Settings is set to Ask every time, as its radio does: the next
// insert shows a card with Once and Deny only (a screenshot is saved in
// -home); Once lets it in, Deny with a note refuses the next. Both
// changes show in the project's list from other apps, and Undo there
// takes the newest row out. The setting, the answers and the undo go
// through the UI's store, as the controls do.
func writes() error {
	if err := setWrites(config.MCPAskNever); err != nil {
		return err
	}
	a, err := startApp()
	if err != nil {
		return err
	}
	defer a.kill()
	if err := a.waitLoaded(); err != nil {
		return err
	}
	if _, err := a.waitPipe(); err != nil {
		return err
	}
	b, err := startBridge(*home)
	if err != nil {
		return err
	}
	defer b.close()
	if _, err := b.initialize(); err != nil {
		return err
	}
	count := func() string {
		txt, _, _ := b.call("query", map[string]any{"sql": "SELECT count(*) AS n FROM prices"})
		return clip(txt, 200)
	}
	fmt.Printf("rows before: %q\n", count())
	type answer struct {
		txt   string
		isErr bool
		err   error
	}
	insert := func(day string) <-chan answer {
		out := make(chan answer, 1)
		go func() {
			txt, isErr, err := b.call("insert", map[string]any{"table": "prices", "rows": []any{map[string]any{"day": day, "coin": "BTC", "price": 92000}}})
			out <- answer{txt, isErr, err}
		}()
		return out
	}
	// card waits for a card in the app and returns it.
	card := func() (map[string]any, error) {
		for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
			body, err := a.bench("GET", "/mcp")
			if err != nil {
				return nil, err
			}
			var s struct{ Waiting []map[string]any }
			if json.Unmarshal(body, &s) == nil && len(s.Waiting) > 0 {
				return s.Waiting[0], nil
			}
		}
		return nil, errors.New("no card showed in the app in 20 s")
	}
	// Don't ask: the write runs with no card.
	r0 := <-insert("2026-11-17")
	fmt.Printf("under Don't ask: isError=%v %q %v\n", r0.isErr, clip(r0.txt, 300), r0.err)
	if r0.err != nil || r0.isErr || !strings.Contains(r0.txt, "Change ") {
		return errors.New("Don't ask didn't write at once")
	}
	body, err := a.bench("GET", "/mcp")
	if err != nil {
		return err
	}
	var none struct{ Waiting []any }
	if json.Unmarshal(body, &none) != nil || len(none.Waiting) != 0 {
		return fmt.Errorf("a card waits under Don't ask: %s", clip(string(body), 300))
	}
	fmt.Printf("rows after Don't ask: %q\n", count())
	if _, err := a.bench("POST", "/mcp/setting?ask="+config.MCPAskEvery); err != nil {
		return err
	}
	res := insert("2026-11-20")
	c, err := card()
	if err != nil {
		return err
	}
	fmt.Printf("the card: %v\n", c)
	if opts := fmt.Sprint(c["options"]); strings.Contains(opts, "always:") || !strings.Contains(opts, "once:") || !strings.Contains(opts, "deny:") {
		return fmt.Errorf("under Ask every time the card offers %s, want Once and Deny only", opts)
	}
	// The picture is taken as the window draws, even covered: the probe
	// doesn't bring it to the front, where a person could answer it. The
	// bridge has one reader, so nothing else is called while the insert
	// waits; the tests check that nothing is written meanwhile.
	time.Sleep(300 * time.Millisecond)
	shot := filepath.Join(*home, "card.png")
	if _, err := a.bench("POST", "/shot?path="+url.QueryEscape(shot)); err != nil {
		return err
	}
	fmt.Printf("a picture of the window with the card: %s\n", shot)
	if _, err := a.bench("POST", "/mcp/answer?grant=once"); err != nil {
		return err
	}
	r := <-res
	fmt.Printf("after Once: isError=%v %q %v\n", r.isErr, clip(r.txt, 300), r.err)
	if r.err != nil || r.isErr || !strings.Contains(r.txt, "Change ") {
		return errors.New("Once didn't let the write in")
	}
	fmt.Printf("rows after Once: %q\n", count())
	res = insert("2026-11-21")
	if _, err := card(); err != nil {
		return err
	}
	if _, err := a.bench("POST", "/mcp/answer?grant=deny&note="+url.QueryEscape("not this one")); err != nil {
		return err
	}
	r = <-res
	fmt.Printf("after Deny: isError=%v %q %v\n", r.isErr, clip(r.txt, 300), r.err)
	if r.err != nil || !r.isErr || !strings.Contains(r.txt, "not this one") {
		return errors.New("Deny didn't refuse with the note")
	}
	body, err = a.bench("POST", "/mcp/changes?name=Coins")
	if err != nil {
		return err
	}
	var cs []struct {
		ID     string
		Client string
		Target string
		Undone bool
	}
	json.Unmarshal(body, &cs)
	fmt.Printf("changes from other apps: %+v\n", cs)
	if len(cs) != 2 {
		return fmt.Errorf("%d changes in the list, want 2 (Don't ask, then Once)", len(cs))
	}
	time.Sleep(300 * time.Millisecond)
	list := filepath.Join(*home, "changes.png")
	if _, err := a.bench("POST", "/shot?path="+url.QueryEscape(list)); err != nil {
		return err
	}
	fmt.Printf("a picture of the list: %s\n", list)
	if _, err := a.bench("POST", "/mcp/undo?change="+url.QueryEscape(cs[0].ID)); err != nil {
		return err
	}
	fmt.Printf("rows after Undo: %q\n", count())
	// The list is read again after the undo; it then says Undone.
	undone := false
	for deadline := time.Now().Add(10 * time.Second); !undone && time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		body, _ = a.bench("GET", "/mcp")
		var s struct{ Changes []struct{ Undone bool } }
		undone = json.Unmarshal(body, &s) == nil && len(s.Changes) == 2 && s.Changes[0].Undone && !s.Changes[1].Undone
	}
	fmt.Printf("the list after Undo: %s\n", clip(string(body), 400))
	if !undone {
		return errors.New("the list doesn't say the change is undone")
	}
	time.Sleep(300 * time.Millisecond)
	if _, err := a.bench("POST", "/shot?path="+url.QueryEscape(filepath.Join(*home, "undone.png"))); err != nil {
		return err
	}
	d, err := a.quit()
	fmt.Printf("the app quit in %v (%v)\n", d.Round(time.Millisecond), err)
	return err
}

// setWrites lets other apps change the projects of the scratch home
// (Read and change), asking as ask says (never, always or every); "" sets
// Read only.
func setWrites(ask string) error {
	p := paths(*home)
	s, _, err := config.LoadSettings(p.Settings)
	if err != nil {
		return err
	}
	s.MCP = config.MCPModeRead
	if ask != "" {
		s.MCP, s.MCPAsk = config.MCPModeChange, ask
	}
	return config.SaveSettings(p.Settings, s)
}
