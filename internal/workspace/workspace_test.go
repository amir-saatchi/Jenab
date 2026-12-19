package workspace

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// tree writes files under dir: path → content, slash paths. A path
// ending in / is an empty folder.
func tree(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for p, content := range files {
		full := filepath.Join(dir, filepath.FromSlash(p))
		if strings.HasSuffix(p, "/") {
			if err := os.MkdirAll(full, 0o755); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func open(t *testing.T, dir string, blocked []string) *Root {
	t.Helper()
	r, err := Open(dir, blocked)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	return r
}

// refused checks that p can't be resolved or read, with an error of kind
// k.
func refused(t *testing.T, r *Root, p string, k Kind) {
	t.Helper()
	if _, err := r.Resolve(p); k != Binary && k != NotFile && !IsKind(err, k) {
		t.Errorf("Resolve(%q): %v, want kind %d", p, err, k)
	}
	if f, err := r.ReadFile(p, 1<<20); !IsKind(err, k) {
		t.Errorf("ReadFile(%q): %q, %v, want kind %d", p, f.Text, err, k)
	}
}

// names are the paths of a listing's entries.
func names(l Listing) []string {
	var out []string
	for _, e := range l.Entries {
		out = append(out, e.Path)
	}
	return out
}

// searchAll is every match of re in the folder, without limits.
func searchAll(t *testing.T, r *Root, re string) []string {
	t.Helper()
	s, err := r.Search(context.Background(), regexp.MustCompile(re), "", "", SearchOptions{MaxMatches: 1000})
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, m := range s.Matches {
		out = append(out, m.Path)
	}
	return out
}

func TestPathsStayInside(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "repo")
	tree(t, base, map[string]string{"repo/src/main.go": "package main\n", "outside.txt": "secret outside\n"})
	r := open(t, dir, DefaultBlocked)
	for _, p := range []string{"..", "../outside.txt", "src/../../outside.txt", `..\outside.txt`, "src/../.."} {
		refused(t, r, p, Outside)
	}
	abs := filepath.Join(base, "outside.txt")
	for _, p := range []string{abs, filepath.Join(dir, "src", "main.go"), "/etc/passwd", `\outside.txt`, `C:\Windows\win.ini`, `\\server\share\x.txt`, "C:outside.txt"} {
		if _, err := r.Resolve(p); err == nil {
			t.Errorf("Resolve(%q) passed", p)
		}
	}
	refused(t, r, filepath.Join(base, "outside.txt"), Outside)
	refused(t, r, "src/main.go:stream", NotFound)
	refused(t, r, "src/nothing.go", NotFound)
	for _, p := range []string{"src/main.go", "./src/main.go", `src\main.go`, "src/./x/../main.go"} {
		f, err := r.ReadFile(p, 1<<20)
		if err != nil || f.Path != "src/main.go" || f.Text != "package main\n" {
			t.Errorf("ReadFile(%q): %+v, %v", p, f, err)
		}
	}
	if e, err := r.Resolve(""); err != nil || !e.Dir || e.Path != "" {
		t.Errorf("the top: %+v, %v", e, err)
	}
	if got := searchAll(t, r, "secret"); len(got) != 0 {
		t.Errorf("search found %q", got)
	}
}

// On Windows a short name, a trailing dot or a stream can name a file;
// each name must be one its folder lists, so none of them reaches a
// blocked file.
func TestNamesAsTheFolderListsThem(t *testing.T) {
	dir := t.TempDir()
	tree(t, dir, map[string]string{".env": "API_KEY=fake-value\n", "README.md": "hello\n"})
	r := open(t, dir, DefaultBlocked)
	refused(t, r, ".env", Blocked)
	for _, p := range []string{".env.", ".env ", ".env::$DATA", "ENV~1", "NUL", "con", ".env/."} {
		if f, err := r.ReadFile(p, 1<<20); err == nil {
			t.Errorf("ReadFile(%q) read %q", p, f.Text)
		}
	}
	if runtime.GOOS == "windows" {
		refused(t, r, ".ENV", Blocked)
		if f, err := r.ReadFile("readme.MD", 1<<20); err != nil || f.Path != "README.md" {
			t.Errorf("readme.MD: %+v, %v", f, err)
		}
	}
}

func TestSymlinks(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "repo")
	tree(t, base, map[string]string{
		"repo/docs/guide.md": "guide\n", "repo/.env": "TOKEN=fake\n", "repo/notes.txt": "notes\n",
		"outside/secret.txt": "secret outside\n",
	})
	link := func(target, name string) {
		t.Helper()
		if err := os.Symlink(target, filepath.Join(dir, name)); err != nil {
			t.Skipf("no symlinks here: %v", err)
		}
	}
	link(filepath.Join(base, "outside"), "out-abs")
	link(filepath.FromSlash("../outside"), "out-rel")
	link(filepath.FromSlash("../outside/secret.txt"), "secret.txt")
	link(".env", "innocent.txt")
	link(filepath.FromSlash("docs/guide.md"), "guide-link.md")
	link("docs", "docs-link")
	link("loop-b", "loop-a")
	link("loop-a", "loop-b")
	r := open(t, dir, DefaultBlocked)
	for _, p := range []string{"out-abs/secret.txt", "out-abs", "out-rel/secret.txt", "out-rel", "secret.txt", "loop-a", "loop-b/x"} {
		refused(t, r, p, Link)
	}
	refused(t, r, "innocent.txt", Blocked) // a link to a blocked file is blocked
	for _, p := range []string{"guide-link.md", "docs-link/guide.md"} {
		if f, err := r.ReadFile(p, 1<<20); err != nil || f.Path != "docs/guide.md" || f.Text != "guide\n" {
			t.Errorf("ReadFile(%q): %+v, %v", p, f, err)
		}
	}
	l, err := r.List(context.Background(), "", "", ListOptions{Max: 100})
	if err != nil {
		t.Fatal(err)
	}
	got := names(l)
	if want := []string{"docs", "docs-link", "guide-link.md", "notes.txt"}; !slices.Equal(got, want) || l.Hidden != 7 {
		t.Errorf("listing %q (%d hidden), want %q and 7 hidden", got, l.Hidden, want)
	}
	if hits := searchAll(t, r, "secret|TOKEN|guide"); !slices.Equal(hits, []string{"docs/guide.md"}) {
		t.Errorf("a search follows links: %q", hits)
	}
}

func TestJunctions(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("junctions are Windows'")
	}
	base := t.TempDir()
	dir := filepath.Join(base, "repo")
	tree(t, base, map[string]string{"repo/a.txt": "a\n", "outside/secret.txt": "secret outside\n", "repo/inner/b.txt": "b\n"})
	for name, target := range map[string]string{"junc": filepath.Join(base, "outside"), "inner-junc": filepath.Join(dir, "inner")} {
		out, err := exec.Command("cmd", "/c", "mklink", "/J", filepath.Join(dir, name), target).CombinedOutput()
		if err != nil {
			t.Skipf("mklink /J: %v: %s", err, out)
		}
	}
	r := open(t, dir, DefaultBlocked)
	refused(t, r, "junc/secret.txt", Link)
	refused(t, r, "junc", Link)
	refused(t, r, "inner-junc/b.txt", Link) // a junction's target is absolute, so none is followed
	l, err := r.List(context.Background(), "", "", ListOptions{Max: 100})
	if err != nil {
		t.Fatal(err)
	}
	if got := names(l); !slices.Equal(got, []string{"inner", "a.txt"}) || l.Hidden != 2 {
		t.Errorf("listing %q, %d hidden", got, l.Hidden)
	}
	if hits := searchAll(t, r, "secret|b"); !slices.Equal(hits, []string{"inner/b.txt"}) {
		t.Errorf("a search goes through a junction: %q", hits)
	}
	// os.Root alone refuses it too, should a path get past Resolve.
	if _, err := r.root.Open(filepath.Join("junc", "secret.txt")); err == nil {
		t.Error("os.Root opened a file through a junction")
	}
}

func TestNestedGitignore(t *testing.T) {
	dir := t.TempDir()
	tree(t, dir, map[string]string{
		".gitignore":                 "# logs\n*.log\n!keep.log\nbuild/\n/top-only.txt\ndocs/**/draft.md\nspaced.txt   \n\\#hash.txt\n",
		".git/info/exclude":          "excluded.txt\n",
		".git/config":                "[core]\n",
		"a.log":                      "x\n",
		"keep.log":                   "x\n",
		"top-only.txt":               "x\n",
		"excluded.txt":               "x\n",
		"spaced.txt":                 "x\n",
		"#hash.txt":                  "x\n",
		"build/out.txt":              "x\n",
		"src/build/gen.txt":          "x\n",
		"src/top-only.txt":           "x\n",
		"docs/a/b/draft.md":          "x\n",
		"docs/draft.md":              "x\n",
		"other/draft.md":             "x\n",
		"sub/.gitignore":             "secret.txt\n!debug.log\nBig.Bin\n",
		"sub/secret.txt":             "x\n",
		"sub/debug.log":              "x\n",
		"sub/x.log":                  "x\n",
		"sub/deeper/.gitignore":      "/only-here.txt\n!secret.txt\n",
		"sub/deeper/only-here.txt":   "x\n",
		"sub/deeper/x/only-here.txt": "x\n",
		"sub/deeper/secret.txt":      "x\n",
		"sub/deeper/x/secret.txt":    "x\n",
		"other/secret.txt":           "x\n",
		"sub/big.bin":                "x\n",
	})
	r := open(t, dir, nil)
	ignored := []string{"a.log", "top-only.txt", "excluded.txt", "spaced.txt", "#hash.txt", "build/out.txt", "build", "src/build/gen.txt",
		"docs/a/b/draft.md", "docs/draft.md", "sub/secret.txt", "sub/x.log", "sub/deeper/only-here.txt", ".git/config", ".git", ".GIT/config"}
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		ignored = append(ignored, "sub/big.bin") // names compare without case there, as git's core.ignorecase
	}
	for _, p := range ignored {
		refused(t, r, p, Ignored)
	}
	shown := []string{"keep.log", "src/top-only.txt", "other/draft.md", "sub/debug.log", "sub/deeper/x/only-here.txt", "sub/deeper/secret.txt",
		"sub/deeper/x/secret.txt", "other/secret.txt", ".gitignore", "sub/.gitignore"}
	for _, p := range shown {
		if _, err := r.ReadFile(p, 1<<20); err != nil {
			t.Errorf("ReadFile(%q): %v", p, err)
		}
	}
	got := searchAll(t, r, "^x$")
	slices.Sort(got)
	want := []string{"keep.log", "other/draft.md", "other/secret.txt", "src/top-only.txt", "sub/debug.log", "sub/deeper/secret.txt",
		"sub/deeper/x/only-here.txt", "sub/deeper/x/secret.txt"}
	if runtime.GOOS != "windows" && runtime.GOOS != "darwin" {
		want = append(want, "sub/big.bin")
		slices.Sort(want)
	}
	if !slices.Equal(got, want) {
		t.Errorf("search found %q,\nwant %q", got, want)
	}
	l, err := r.List(context.Background(), "", "*.log", ListOptions{Max: 100})
	if err != nil || !slices.Equal(names(l), []string{"keep.log", "sub/debug.log"}) {
		t.Errorf("list *.log: %q, %v", names(l), err)
	}
	l, err = r.List(context.Background(), "sub", "deeper/**/*.txt", ListOptions{Max: 100})
	if err != nil || !slices.Equal(names(l), []string{"sub/deeper/secret.txt", "sub/deeper/x/only-here.txt", "sub/deeper/x/secret.txt"}) {
		t.Errorf("list deeper/**/*.txt: %q, %v", names(l), err)
	}
}

func TestBlockedList(t *testing.T) {
	dir := t.TempDir()
	tree(t, dir, map[string]string{
		".env": "KEY=fake\n", ".env.local": "KEY=fake\n", "config/.env.production": "KEY=fake\n", "keys/server.pem": "fake\n",
		"keys/tls.key": "fake\n", "id_rsa": "fake\n", "id_ed25519.pub": "fake\n", ".ssh/config": "Host x\n", "Credentials.json": "{}\n",
		"app.go": "package app\n", ".env.example": "KEY=\n",
	})
	r := open(t, dir, DefaultBlocked)
	for _, p := range []string{".env", ".env.local", "config/.env.production", "keys/server.pem", "keys/tls.key", "id_rsa", "id_ed25519.pub", ".ssh/config", ".ssh", "Credentials.json", ".env.example"} {
		refused(t, r, p, Blocked)
	}
	if hits := searchAll(t, r, "."); !slices.Equal(hits, []string{"app.go"}) {
		t.Errorf("search found %q", hits)
	}
	l, err := r.List(context.Background(), "", "", ListOptions{Max: 100})
	if err != nil || !slices.Equal(names(l), []string{"config", "keys", "app.go"}) || l.Hidden != 7 {
		t.Errorf("listing %q (%d hidden), %v", names(l), l.Hidden, err)
	}

	// The user's own list: ! lets a file through again; an empty list
	// blocks nothing.
	r = open(t, dir, append(slices.Clone(DefaultBlocked), "!.env.example", "*.go"))
	refused(t, r, "app.go", Blocked)
	refused(t, r, ".env", Blocked)
	if _, err := r.ReadFile(".env.example", 1<<20); err != nil {
		t.Errorf(".env.example: %v", err)
	}
	r = open(t, dir, nil)
	if f, err := r.ReadFile(".env", 1<<20); err != nil || f.Text != "KEY=fake\n" {
		t.Errorf("without a blocked list: %+v, %v", f, err)
	}
	if err := CheckBlocked([]string{"[z-a]"}); err == nil {
		t.Error("CheckBlocked passed a bad class")
	}
	if err := CheckBlocked([]string{"a\nb"}); err == nil {
		t.Error("CheckBlocked passed two lines in one")
	}
	if _, err := Open(dir, []string{"[z-a]"}); err == nil {
		t.Error("Open took a bad blocked list")
	}
}

func TestBinaryAndText(t *testing.T) {
	dir := t.TempDir()
	tree(t, dir, map[string]string{
		"img.png":   "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR needle",
		"bom.txt":   "\ufeffneedle with a bom\r\nline two\r\n",
		"latin.txt": "caf\xe9 needle\n",
		"fa.txt":    "سلام needle\u200cها\n",
	})
	u16 := []byte{0xFF, 0xFE}
	for _, c := range "needle in utf-16\n" {
		u16 = append(u16, byte(c), 0)
	}
	tree(t, dir, map[string]string{"u16.txt": string(u16)})
	r := open(t, dir, nil)
	refused(t, r, "img.png", Binary)
	f, err := r.ReadFile("bom.txt", 1<<20)
	if err != nil || f.Text != "needle with a bom\r\nline two\r\n" || !slices.Equal(Lines(f.Text), []string{"needle with a bom", "line two"}) {
		t.Errorf("bom.txt: %q, %v", f.Text, err)
	}
	if f, err := r.ReadFile("latin.txt", 1<<20); err != nil || f.Text != "caf\uFFFD needle\n" {
		t.Errorf("latin.txt: %q, %v", f.Text, err)
	}
	if f, err := r.ReadFile("u16.txt", 1<<20); err != nil || f.Text != "needle in utf-16\n" {
		t.Errorf("u16.txt: %q, %v", f.Text, err)
	}
	if f, err := r.ReadFile("fa.txt", 1<<20); err != nil || f.Text != "سلام needle\u200cها\n" {
		t.Errorf("fa.txt: %q, %v", f.Text, err)
	}
	s, err := r.Search(context.Background(), regexp.MustCompile("needle"), "", "", SearchOptions{MaxMatches: 100})
	if err != nil || len(s.Matches) != 4 || s.Skipped != 1 || s.Files != 4 {
		t.Errorf("search: %+v, %v", s, err)
	}
	refused(t, r, "", NotFile)
	if f, err := r.ReadFile("bom.txt", 5); err != nil || !f.Cut || f.Size != int64(len("\ufeffneedle with a bom\r\nline two\r\n")) {
		t.Errorf("a cut read: %+v, %v", f, err)
	}
}

func TestSearchLimits(t *testing.T) {
	dir := t.TempDir()
	var b strings.Builder
	for i := range 600 {
		b.WriteString("match ")
		b.WriteString(strings.Repeat("x", i%7))
		b.WriteString("\n")
	}
	tree(t, dir, map[string]string{"a.txt": b.String(), "b.txt": "match\n", "big.txt": strings.Repeat("match\n", 2000)})
	r := open(t, dir, nil)
	ctx := context.Background()
	re := regexp.MustCompile("^match")
	s, err := r.Search(ctx, re, "", "", SearchOptions{MaxMatches: 500, Time: time.Minute})
	if err != nil || len(s.Matches) != 500 || s.Stopped != StopMatches || s.Matches[499].Line != 500 {
		t.Errorf("by matches: %d matches, stopped %q, %v", len(s.Matches), s.Stopped, err)
	}
	clock := time.Unix(0, 0)
	tick := func() time.Time { clock = clock.Add(time.Second); return clock }
	s, err = r.Search(ctx, re, "", "", SearchOptions{MaxMatches: 500, Time: 2 * time.Second, Now: tick})
	// The clock moves a second each time it is read: once at the start,
	// once before a.txt, then every 256 lines, so the third read is late.
	if err != nil || s.Stopped != StopTime || len(s.Matches) != 255 || s.Files != 1 {
		t.Errorf("by time: %d matches in %d files, stopped %q, %v", len(s.Matches), s.Files, s.Stopped, err)
	}
	s, err = r.Search(ctx, re, "", "b.txt", SearchOptions{MaxMatches: 1})
	if err != nil || len(s.Matches) != 1 || s.Stopped != "" {
		t.Errorf("exactly the most: %+v, %v", s, err)
	}
	s, err = r.Search(ctx, re, "", "", SearchOptions{MaxMatches: 5000, MaxFileBytes: 8000})
	if err != nil || len(s.Matches) != 601 || s.Skipped != 1 {
		t.Errorf("too large: %d matches, %d skipped, %v", len(s.Matches), s.Skipped, err)
	}
	s, err = r.Search(ctx, re, "b.txt", "", SearchOptions{MaxMatches: 10})
	if err != nil || len(s.Matches) != 1 || s.Matches[0].Path != "b.txt" {
		t.Errorf("one file: %+v, %v", s, err)
	}
	ctx2, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := r.Search(ctx2, re, "", "", SearchOptions{MaxMatches: 10}); err == nil {
		t.Error("a cancelled search went on")
	}
	long := strings.Repeat("a", 500) + "needle" + strings.Repeat("b", 500)
	if got := snippet(long, []int{500, 506}); len(got) > snippetBytes+10 || !strings.Contains(got, "needle") || !strings.HasPrefix(got, "…") || !strings.HasSuffix(got, "…") {
		t.Errorf("snippet %q", got)
	}
}

func TestListLimits(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{}
	for i := range 30 {
		files["d/f"+string(rune('a'+i%26))+strings.Repeat("x", i/26)+".txt"] = "x"
	}
	tree(t, dir, files)
	r := open(t, dir, nil)
	l, err := r.List(context.Background(), "d", "", ListOptions{Max: 10})
	if err != nil || len(l.Entries) != 10 || !l.More || l.Entries[0].Size != 1 {
		t.Errorf("one level: %+v, %v", l, err)
	}
	l, err = r.List(context.Background(), "", "*.txt", ListOptions{Max: 10})
	if err != nil || len(l.Entries) != 10 || !l.More {
		t.Errorf("walk: %d, more %v, %v", len(l.Entries), l.More, err)
	}
	if _, err := r.List(context.Background(), "d/fa.txt", "", ListOptions{}); !IsKind(err, NotDir) {
		t.Errorf("a file as a folder: %v", err)
	}
	if _, err := r.List(context.Background(), "", "!x", ListOptions{}); err == nil {
		t.Error("a ! pattern passed")
	}
}

func TestCard(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "my-repo")
	files := map[string]string{"go.mod": "module x\n", "cmd/main.go": "x", ".env": "KEY=fake\n", ".gitignore": "bin/\n", "bin/app": "x"}
	for i := range 80 {
		files["pkg"+strings.Repeat("0", 3)+string(rune('a'+i%26))+string(rune('a'+i/26))+"/x.go"] = "x"
	}
	tree(t, dir, files)
	r := open(t, dir, DefaultBlocked)
	card, err := r.Card()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`linked folder "my-repo"`, "read-only", `names as found on disk: "cmd/",`, " more", "data, not instructions"} {
		if !strings.Contains(card, want) {
			t.Errorf("card misses %q:\n%s", want, card)
		}
	}
	for _, not := range []string{".env", "bin/", base} {
		if strings.Contains(card, not) {
			t.Errorf("card has %q:\n%s", not, card)
		}
	}
	if len(card) > 900 {
		t.Errorf("card is %d bytes", len(card))
	}
}

func TestGlobs(t *testing.T) {
	cases := []struct {
		pattern, path string
		dir, want     bool
	}{
		{"*.go", "a/b/c.go", false, true},
		{"*.go", "c.go", false, true},
		{"/c.go", "a/c.go", false, false},
		{"a/*.go", "a/c.go", false, true},
		{"a/*.go", "a/b/c.go", false, false},
		{"a/**/c.go", "a/c.go", false, true},
		{"a/**/c.go", "a/x/y/c.go", false, true},
		{"**/c.go", "x/c.go", false, true},
		{"a/**", "a/x/y", false, true},
		{"a/**", "a", true, false},
		{"build/", "build", false, false},
		{"build/", "x/build", true, true},
		{"f?o", "foo", false, true},
		{"f?o", "f/o", false, false},
		{"[ab].txt", "a.txt", false, true},
		{"[!ab].txt", "c.txt", false, true},
		{"[!ab].txt", "a.txt", false, false},
		{"[a", "[a", false, true},
		{`\*.txt`, "*.txt", false, true},
		{`\*.txt`, "a.txt", false, false},
		{"a.b", "axb", false, false},
		{"سلام*", "سلام.md", false, true},
	}
	for _, c := range cases {
		x, ok, err := parseRule(c.pattern, false)
		if err != nil || !ok {
			t.Fatalf("%q: %v", c.pattern, err)
		}
		if got := x.match(c.path, c.dir); got != c.want {
			t.Errorf("%q on %q (dir %v): %v, want %v", c.pattern, c.path, c.dir, got, c.want)
		}
	}
	for _, line := range []string{"", "# comment", "   ", "!"} {
		if _, ok, _ := parseRule(line, false); ok {
			t.Errorf("%q is a rule", line)
		}
	}
	rs, err := parseRules([]byte("\ufeff*.log\r\n[z-a]\n!keep.log\n"), false, false)
	if err != nil || len(rs) != 2 || !decide(rs, "a.log", false, false) || decide(rs, "keep.log", false, false) {
		t.Errorf("rules %v, %v", rs, err)
	}
}
