package config

import (
	"cmp"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// An empty string as data_folder means ~/Jenab, so it is one. A file
// without the line, or with no value on it, gives none, and neither do a
// value that can't be used and more than one line.
func TestDataFolderUnset(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "Data")
	for _, c := range []struct {
		text, folder string
		unset        bool
		probs        int
	}{
		{"data_folder: ''\n", "", false, 0},
		{"data_folder: \"\" # mine\n", "", false, 0},
		{"data_folder:\n", "", true, 0},
		{"data_folder: # '" + dir + "'\n", "", true, 0},
		{"data_folder: ~\n", "", true, 0},
		{"data_folder: null\n", "", true, 0},
		{"data_folder: !!null ''\n", "", true, 0},
		{"data_folder: !!str\n", "", true, 0},
		{"data_folder: >\n", "", true, 0},
		{"x: &d\ndata_folder: *d\n", "", true, 1}, // x is unknown
		{"\"data_folder\": '" + dir + "'\n", dir, false, 0},
		// Twice or more, in any order.
		{"data_folder: ''\ndata_folder: '" + dir + "'\n", "", true, 1},
		{"data_folder: '" + dir + "'\ndata_folder: ''\n", "", true, 1},
		{"data_folder:\ndata_folder: '" + dir + "'\n", "", true, 1},
		{"data_folder: ''\ndata_folder: ''\n", "", true, 1},
		{"data_folder: ''\ndata_folder: ''\ndata_folder: '" + dir + "'\n", "", true, 1},
		{"data_folder: ''\n'data_folder': '" + dir + "'\n", "", true, 1},
		{"x: &k data_folder\ndata_folder: ''\n*k : '" + dir + "'\n", "", true, 3}, // x and *k are unknown
		// Another key twice: at the top the decoder reads no setting at
		// all, further in it still reads the folder.
		{"data_folder: ''\nui: {}\nui: {}\n", "", true, 2},
		{"data_folder: '" + dir + "'\nui: {}\nui: {}\n", "", true, 2},
		{"data_folder: ''\nui:\n  theme: dark\n  theme: light\n", "", false, 1},
		{"data_folder: '" + dir + "'\nui:\n  theme: dark\n  theme: light\n", dir, false, 1},
		// Merge keys: the file's own line wins, and x and << are unknown.
		{"x: &m {data_folder: '" + dir + "'}\n<<: *m\n", dir, false, 2},
		{"x: &m {data_folder: '" + dir + "'}\n<<: *m\ndata_folder: ''\n", "", false, 2},
		{"x: &m {data_folder: ''}\n<<: *m\ndata_folder: '" + dir + "'\n", dir, false, 2},
		{"x: &m {data_folder: }\n<<: *m\n", "", true, 2},
		{"x: &m {data_folder: '" + dir + "'}\n<<: *m\ndata_folder:\n", "", true, 2},
		{"data_folder: '" + dir + "' # mine\n", dir, false, 0},
		{"x: &d '" + dir + "'\ndata_folder: *d\n", dir, false, 1}, // x is unknown
		{"ui: {}\n", "", true, 0},
		{"data_folder: 5\n", "", true, 1},
		{"data_folder: '  '\n", "", true, 1},
		{"data_folder: [a]\n", "", true, 1},
		{"data_folder:\n  - a\n", "", true, 1},
	} {
		s, probs, err := LoadSettings(writeConfig(t, c.text))
		if err != nil || s.DataFolder != c.folder || s.DataFolderUnset != c.unset || len(probs) != c.probs {
			t.Errorf("%q: %q, unset %v, %v, %v", c.text, s.DataFolder, s.DataFolderUnset, probs, err)
		}
	}
}

func TestLastFolder(t *testing.T) {
	root := t.TempDir()
	p := Paths{LastData: filepath.Join(root, "data-folder")}
	for _, c := range []struct{ text, want string }{
		{root + "\n", root}, {"", ""}, {"Jenab\n", ""}, {"\x00\x00", ""}, {root + "\x00", ""},
	} {
		if err := os.WriteFile(p.LastData, []byte(c.text), 0o600); err != nil {
			t.Fatal(err)
		}
		if got, err := p.LastFolder(); got != c.want || err != nil {
			t.Errorf("%q: %q, %v", c.text, got, err)
		}
	}
	p.LastData = filepath.Join(root, "none")
	if got, err := p.LastFolder(); got != "" || err != nil {
		t.Errorf("no record: %q, %v", got, err)
	}
	p.LastData = root
	if got, err := p.LastFolder(); got != "" || err == nil {
		t.Errorf("a record that can't be read: %q, %v", got, err)
	}
}

// A file with a second YAML document can't be used, for a load and for a
// save: the save keeps a copy and writes no data folder. An empty last
// document, or one with only comments, is fine.
func TestASecondDocument(t *testing.T) {
	for _, c := range []struct {
		text string
		line int // of the second document; 0 if there is none
	}{
		{"data_folder: ''\n---\ndata_folder: 'E:/Jenab'\n", 3},
		{"data_folder: ''\n...\ndata_folder: 'E:/Jenab'\n", 3},
		{"data_folder: ''\r\n---\r\ndata_folder: 'E:/Jenab'\r\n", 3},
		{"mcp_server: true\ndata_folder: ''\n---\n---\n# mine\nui: {}\n", 6},
		{"---\n---\nui: {}\n", 3},
		{"ui: {}\n---\n- a\n", 3},
		{"ui: {}\n---\nui: 'x\n", 3}, // it doesn't parse
		{"---\nui: {}\n", 0},
		{"# mine\n---\nui: {}\n", 0},
		{"ui: {}\n---\n", 0},
		{"ui: {}\n...\n", 0},
		{"ui: {}\n---\n# mine\n", 0},
		{"ui: {}\n...\n# mine\n", 0},
	} {
		path := writeConfig(t, c.text)
		_, probs, err := LoadSettings(path)
		if (err != nil) != (c.line > 0) || len(probs) != 0 {
			t.Errorf("%q: %v, %v", c.text, probs, err)
		}
		if p := unreadable(path, cmp.Or(err, errors.New(""))); p.Line != c.line {
			t.Errorf("%q: line %d, want %d: %s", c.text, p.Line, c.line, p.Msg)
		}
		if migrated, err := MigrateSettings(path); migrated || err != nil {
			t.Errorf("%q: migrated %v, %v", c.text, migrated, err)
		}
		if err := CopyUnread(path); err != nil {
			t.Fatal(err)
		}
		_, err = os.Stat(path + ".broken")
		if copied := err == nil; copied != (c.line == 0) { // SaveSettings copies the others
			t.Errorf("%q: copied %v", c.text, copied)
		}
		os.Remove(path + ".broken")
		if n := DataFolderLines(path); n != 0 {
			t.Errorf("%q has %d data_folder lines", c.text, n)
		}

		s := noFolder()
		s.UI.Theme = "light"
		if err := SaveSettings(path, s); err != nil {
			t.Fatal(err)
		}
		copied, err := os.ReadFile(path + ".broken")
		if want := map[bool]string{true: c.text}[c.line > 0]; string(copied) != want || (err == nil) != (c.line > 0) {
			t.Errorf("%q: the copy has %q, %v", c.text, copied, err)
		}
		b, _ := os.ReadFile(path)
		if got, probs, err := ParseSettings(b); err != nil || len(probs) != 0 || got.UI.Theme != "light" || !got.DataFolderUnset {
			t.Errorf("%q: %v, %v; saved:\n%s", c.text, probs, err, b)
		}
		if c.line == 0 && strings.Contains(c.text, "# mine") != strings.Contains(string(b), "# mine") {
			t.Errorf("%q: the comment is gone:\n%s", c.text, b)
		}
	}
}

// A save of settings without a data folder keeps the file's line, in the
// file's place and with its comment, and adds none to a file without one.
func TestSaveKeepsTheDataFolderLine(t *testing.T) {
	for _, text := range []string{
		"# where\ndata_folder: Jenab # mine\nui:\n  theme: dark\n",
		"data_folder:\n  - a\n  - b\n",
		"ui:\n  theme: dark\n",
		"data_folder: # 'E:/Jenab'\nui:\n  theme: dark\n",
		"data_folder: ~ # mine\nui:\n  theme: dark\n",
		"data_folder: '' # the first\ndata_folder: 'E:/Jenab' # the second\nui:\n  theme: dark\n",
		"data_folder:\ndata_folder: Jenab\ndata_folder: ''\nui:\n  theme: dark\n",
	} {
		path := writeConfig(t, text)
		s, _, err := LoadSettings(path)
		if err != nil {
			t.Fatal(err)
		}
		s.UI.Theme = "light"
		if err := SaveSettings(path, s); err != nil {
			t.Fatal(err)
		}
		b, _ := os.ReadFile(path)
		line, _, _ := strings.Cut(text, "ui:")
		if got := string(b); !strings.HasPrefix(got, line) || strings.Contains(got, "data_folder") != strings.Contains(text, "data_folder") ||
			!strings.Contains(got, "theme: light") {
			t.Errorf("%q saved as:\n%s", text, got)
		}
		// Picking one replaces it.
		s.DataFolder, s.DataFolderUnset = t.TempDir(), false
		if err := SaveSettings(path, s); err != nil {
			t.Fatal(err)
		}
		if got, probs, err := LoadSettings(path); err != nil || len(probs) != 0 || got.DataFolder != s.DataFolder {
			t.Errorf("%q: picked %q, got %q, %v, %v", text, s.DataFolder, got.DataFolder, probs, err)
		}
	}
}

// A save never writes a file that can't be read back: here the line that
// goes when a folder is picked holds an anchor used further down.
func TestSaveWritesNoFileItCantRead(t *testing.T) {
	text := "data_folder: ''\ndata_folder: &d 'E:/Jenab'\nx: *d\n"
	path := writeConfig(t, text)
	s, _, err := LoadSettings(path)
	if err != nil {
		t.Fatal(err)
	}
	s.DataFolder, s.DataFolderUnset = t.TempDir(), false
	if err := SaveSettings(path, s); err == nil {
		t.Error("saved a file that can't be read")
	}
	if b, _ := os.ReadFile(path); string(b) != text {
		t.Errorf("the file is now:\n%s", b)
	}
}
