package config

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"go.yaml.in/yaml/v4"
)

// SaveSettings writes s to path, over the file that is there now.
func SaveSettings(path string, s Settings) error {
	f, err := ReadFile(path)
	if err != nil {
		return err
	}
	return f.Save(s)
}

// File is a settings file as it was read, for a save that changes only
// what the user changed in the app (app.Settings).
type File struct {
	path  string
	src   []byte
	there bool
	root  *yaml.Node // of the settings; nil if it has none that can be used
	err   error      // why the file can't be used
	// Copy is the name of the copy Save kept of a file that can't be used.
	Copy string
}

// ReadFile reads the settings file at path. Only one that is there and can't
// be read is an error.
func ReadFile(path string) (*File, error) {
	f := &File{path: path, there: true}
	var err error
	if f.src, err = os.ReadFile(path); errors.Is(err, os.ErrNotExist) {
		f.there = false
		return f, nil
	} else if err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	f.root, f.err = parseRoot(f.src)
	return f, nil
}

// Settings returns the settings in the file. ok is off when it has none: it
// isn't there, is empty, or can't be used (Unusable). A key twice is a
// TwiceError.
func (f *File) Settings() (s Settings, ok bool, err error) {
	if f.root == nil {
		return Settings{}, false, nil
	}
	if err := findTwice(f.root); err != nil {
		return Settings{}, false, err
	}
	if s, _, err = decode(f.root); err != nil {
		return Settings{}, false, fmt.Errorf("config: %w", err)
	}
	return s, true, nil
}

// Unusable says why the file can't be used, or is nil.
func (f *File) Unusable() *Problem {
	if f.err == nil {
		return nil
	}
	p := whyUnusable(f.path, f.err)
	return &p
}

// Heed gives s, the settings in use, what a file that can't be used asks for
// that is stricter, as far as its lines can be read: the user may just have
// been adding it. It returns the paths of what changed. An mcp_off or a
// paused that can't be read stays in doubt in the file Save writes.
func (f *File) Heed(s *Settings) (changed []string) {
	if f.err == nil {
		return nil
	}
	changed = s.heed(f.src)
	if s.MCPOffUnread {
		s.MCP = MCPModeOff
	}
	return changed
}

// Has reports whether the file gives the setting at a dotted path, also
// one that can't be used.
func (f *File) Has(path string) bool {
	if f.root == nil {
		return false
	}
	v, ok := value(f.root, path)
	return v != nil || !ok
}

// Replaceable tells, before anything else is changed for a save, whether
// the file can be replaced: not while another program holds it.
func (f *File) Replaceable() error {
	if !f.there {
		return nil
	}
	if err := os.Rename(f.path, f.path); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	return nil
}

// HasFolder reports whether the file has a data_folder line, one that can
// be used or not.
func (f *File) HasFolder() bool { return len(folderKeys(f.root)) > 0 }

// ErrChanged is a save of a file that changed since it was read. Nothing was
// saved.
var ErrChanged = errors.New("config: config.yaml changed during the save")

// Save writes s to the file, or gives ErrChanged if that isn't as it was
// read. Values are updated in place, so the user's comments and keys this
// version doesn't know stay. A new file starts from default.yaml, with its
// comments. A value s has as the file gives it isn't touched: one that can't
// be used stays as the user wrote it, until they fix it or change that
// setting in the app. chosen are the paths of what the user changed: those
// are always written, since the value in force can be the one they chose
// while the file's own, which can't be used, says something else. A file
// that can't be parsed is copied to config.yaml.broken first; one with a
// key twice is a TwiceError. The file is replaced in one step, so a crash
// leaves the old or the new file.
//
// With s.DataFolderUnset the file's data_folder lines stay as they are, and
// a new file gets none: an empty one would mean ~/Jenab, and move the
// projects there. Otherwise one line stays, with s.DataFolder. With
// s.MCPOffUnread or s.Scheduler.PausedUnread that line stays too, and a new
// file says that it isn't known.
func (f *File) Save(s Settings, chosen ...[]string) error {
	base := f.src
	fresh := f.root == nil // the new file starts from default.yaml
	if fresh {
		// A broken file isn't merged: keep a copy, then start again from
		// the defaults.
		if len(bytes.TrimSpace(f.src)) > 0 {
			var err error
			if f.Copy, err = backup(f.path, f.src); err != nil {
				return err
			}
		}
		base = defaultYAML
	}
	doc, err := parse(base)
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	root := docRoot(doc)
	if err := findTwice(root); err != nil {
		return err
	}
	ownOff, _ := lookup(root, "mcp_off")
	// The old MCP settings go; mcp takes the place of the first.
	dropLegacy(root)
	// loaded is what LoadSettings makes of the file. An entry the file has
	// but loaded doesn't was rejected at load, not removed by the user.
	cur, _, err := decode(root)
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	var loaded, next yaml.Node
	if err := loaded.Encode(cur); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	if err := next.Encode(s); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	for _, path := range chosen {
		choose(&loaded, path)
	}
	if s.DataFolderUnset {
		_, line := lookup(root, "data_folder")
		if k, v := lookup(&next, "data_folder"); line != nil && !fresh {
			*v = *line
		} else {
			next.Content = without(&next, []*yaml.Node{k})
		}
	} else if keys := folderKeys(root); len(keys) > 1 {
		// The folder saved settles which one it is: one line stays.
		first, _ := lookup(root, "data_folder")
		root.Content = without(root, slices.DeleteFunc(keys, func(k *yaml.Node) bool { return k == first }))
	}
	// leave keeps the file's own line, or none, out of the merge.
	leave := func(path ...string) {
		for _, n := range []*yaml.Node{&next, &loaded} {
			for _, key := range path[:len(path)-1] {
				_, n = lookup(n, key)
			}
			if k, _ := lookup(n, path[len(path)-1]); k != nil {
				n.Content = without(n, []*yaml.Node{k})
			}
		}
	}
	unknown := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "unknown"}
	if s.MCPOffUnread {
		k, v := lookup(root, "mcp_off")
		switch {
		case fresh && len(s.MCPOff) == 0:
			// Which projects are kept from other apps isn't known, so the
			// new file says so: an empty list would open them.
			setValue(v, unknown)
		case fresh:
			// Nor whether these are all of them.
			setValue(v, &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Style: yaml.FlowStyle})
			for _, p := range s.MCPOff {
				v.Content = append(v.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: p})
			}
			v.Content = append(v.Content, unknown)
		case ownOff == nil && k != nil:
			// It comes from another line, a merge or a misspelt key, which
			// stays. An empty list here would replace it.
			root.Content = without(root, []*yaml.Node{k})
		}
		leave("mcp_off")
	}
	if s.Scheduler.PausedUnread {
		if fresh {
			_, v := lookup(root, "scheduler")
			_, v = lookup(v, "paused")
			setValue(v, unknown)
		}
		leave("scheduler", "paused")
	}
	merge(root, &next, &loaded, settingsType)
	if err := keepOthers(root, &next, &loaded); err != nil {
		return err
	}
	if err := findUsed(root); err != nil {
		return err
	}

	var b bytes.Buffer
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	if err := enc.Close(); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	if _, err := parse(b.Bytes()); err != nil {
		return fmt.Errorf("%w: %w", &UsedError{}, err)
	}
	return writeFile(f.path, b.Bytes(), f.unchanged)
}

// chosenTag marks a value in loaded, the settings as the file gives them,
// that the user chose: it equals no other, so merge writes the new one.
const chosenTag = "!chosen"

// choose marks the value at path in loaded, with all that is in it. An entry
// on the way that loaded doesn't have was rejected at load, so none of its
// fields count: all of it is marked.
func choose(loaded *yaml.Node, path []string) {
	n := loaded
	for _, key := range path {
		k, v := lookup(n, key)
		if k == nil {
			v = &yaml.Node{Kind: yaml.MappingNode}
			n.Content = append(n.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, v)
			n = v
			break
		}
		n = v
	}
	markChosen(n)
}

func markChosen(n *yaml.Node) {
	n.Tag = chosenTag
	if n.Kind == yaml.MappingNode {
		for i := 1; i < len(n.Content); i += 2 {
			markChosen(n.Content[i])
		}
	}
}

// unchanged gives ErrChanged when the file isn't as it was read.
func (f *File) unchanged() error {
	src, err := os.ReadFile(f.path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("config: %w", err)
	}
	if there := err == nil; there != f.there || !bytes.Equal(src, f.src) {
		return ErrChanged
	}
	return nil
}

// keepOthers writes out what merge changed without being asked: a value
// another setting shares, as &u and *u or <<, changes there too, so a
// provider could get the address, and its key go to the host, of another.
// Such a setting gets the value next has for it, in its own place.
func keepOthers(root, next, loaded *yaml.Node) error {
	got, _, err := decode(root)
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	var now yaml.Node
	if err := now.Encode(got); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	paths := slices.DeleteFunc(differ(next, &now, nil), func(p []string) bool {
		return p[0] == "data_folder" // its line is settled already (Save)
	})
	for _, path := range paths {
		choose(loaded, path)
	}
	if len(paths) > 0 {
		merge(root, next, loaded, settingsType)
	}
	return nil
}

// differ returns the paths, below at, of the values of a that b doesn't have
// or has otherwise, and of what b has in a provider (llm.providers.name) and
// a doesn't. Elsewhere that is a line Save leaves as it is.
func differ(a, b *yaml.Node, at []string) (paths [][]string) {
	if equal(a, b) {
		return nil
	}
	if a.Kind != yaml.MappingNode || b == nil || b.Kind != yaml.MappingNode {
		return [][]string{at}
	}
	for i := 0; i+1 < len(a.Content); i += 2 {
		key := a.Content[i].Value
		_, bv := lookup(b, key)
		paths = append(paths, differ(a.Content[i+1], bv, append(slices.Clone(at), key))...)
	}
	if len(at) != 3 {
		return paths
	}
	for i := 0; i+1 < len(b.Content); i += 2 {
		if k, _ := lookup(a, b.Content[i].Value); k == nil {
			paths = append(paths, append(slices.Clone(at), b.Content[i].Value))
		}
	}
	return paths
}

// UsedError is a save that would take out a value another place in the file
// uses, as *Name on Line. Name is "" if the file couldn't be read afterwards
// for a reason that isn't known. Nothing was saved.
type UsedError struct {
	Name string
	Line int
}

func (e *UsedError) Error() string {
	if e.Name == "" {
		return "nothing was saved, since config.yaml couldn't be read afterwards. A value in it may be used in another place too, with & and *: write it out there, then try again"
	}
	return fmt.Sprintf("nothing was saved, since this would take out a value that line %d of config.yaml uses too, as *%s. Write the value out there in place of *%s, then try again",
		e.Line, e.Name, e.Name)
}

// findUsed returns a UsedError if an alias under root is for a value that
// isn't there any more. The file couldn't be read then, or the alias would
// get another value with that name.
func findUsed(root *yaml.Node) error {
	there := map[*yaml.Node]bool{}
	var aliases []*yaml.Node
	var walk func(*yaml.Node)
	walk = func(n *yaml.Node) {
		there[n] = true
		if n.Kind == yaml.AliasNode {
			aliases = append(aliases, n)
		}
		for _, c := range n.Content {
			walk(c)
		}
	}
	walk(root)
	for _, a := range aliases {
		if !there[a.Alias] {
			return &UsedError{Name: a.Value, Line: a.Line}
		}
	}
	return nil
}

// backup copies a broken config.yaml to config.yaml.broken, or to a name
// with the time if that is taken by another text, so a save never loses the
// user's file. It returns the copy's name.
func backup(path string, data []byte) (string, error) {
	name := path + ".broken"
	if old, err := os.ReadFile(name); err == nil && bytes.Equal(old, data) {
		return filepath.Base(name), nil
	}
	if _, err := os.Stat(name); err == nil {
		name += "-" + time.Now().Format("20060102-150405")
	}
	return filepath.Base(name), writeFile(name, data, nil)
}
