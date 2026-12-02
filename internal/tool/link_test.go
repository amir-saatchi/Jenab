package tool

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/store"
)

// newTurn gives env the source of a new assistant message, as a new turn
// of the chat does.
func newTurn(env *Env) {
	m := id.Message(id.New())
	env.Message, env.Source = m, id.SourceOf("message", string(m))
}

func links(t *testing.T, env *Env) []store.Link {
	t.Helper()
	ls, err := env.Project.DB.Links(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return ls
}

var newLinkText = regexp.MustCompile(`^Saved a new link, id (\S+)\.$`)

func TestSaveLinkSpec(t *testing.T) {
	tl := SaveLink()
	s := tl.Spec()
	if s.Effects != WritesDB || s.When != 0 || s.Areas != 0 || s.Mother || s.UserTurns {
		t.Errorf("spec: %+v", s)
	}
	// A save usually finishes what the user asked: the call can carry the
	// turn's answer (TASK-033).
	if !s.Answers {
		t.Error("save_link doesn't take an answer")
	}
	if !strings.Contains(s.Description, "Only http, https and mailto URLs.") {
		t.Errorf("description: %s", s.Description)
	}
	// The size it adds to every request's tool list (P3-14's report), before
	// the agent adds the answer argument.
	n := len(s.Name) + len(s.Description) + len(compactJSON(t, s.Schema))
	t.Logf("save_link: %d characters of name, description and schema", n)
	if n > 1000 {
		t.Errorf("save_link is %d characters of name, description and schema, over 1000", n)
	}
}

func compactJSON(t *testing.T, raw []byte) string {
	t.Helper()
	var b strings.Builder
	in := false
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		switch {
		case in && c == '\\':
			b.WriteByte(c)
			i++
			c = raw[i]
		case c == '"':
			in = !in
		case !in && (c == ' ' || c == '\t' || c == '\n' || c == '\r'):
			continue
		}
		b.WriteByte(c)
	}
	return b.String()
}

func TestSaveLinkNew(t *testing.T) {
	env := testEnv(t)
	var fired atomic.Int32
	env.Project.DB.OnLinks(func() { fired.Add(1) })
	got := mustText(t, env, "save_link", `{"url": "HTTPS://Docs.Example.com", "title": "  Brewing   guide ", "note": "The steps we used.", "tags": ["coffee", "Coffee", "guide"]}`)
	m := newLinkText.FindStringSubmatch(got)
	if m == nil {
		t.Fatalf("result %q", got)
	}
	ls := links(t, env)
	if len(ls) != 1 {
		t.Fatalf("links %+v", ls)
	}
	l := ls[0]
	if l.ID != m[1] || l.URL != "https://docs.example.com/" || l.Title != "Brewing guide" || l.Note != "The steps we used." ||
		!slices.Equal(l.Tags, []string{"coffee", "guide"}) || l.CreatedBy != env.Source {
		t.Errorf("link %+v", l)
	}
	if fired.Load() != 1 {
		t.Errorf("project:links fired %d times", fired.Load())
	}
	// Only the URL is needed; mailto links are saved too.
	got = mustText(t, env, "save_link", `{"url": "mailto:desk@example.com"}`)
	if !newLinkText.MatchString(got) {
		t.Errorf("mailto: %q", got)
	}
}

// The agent saving a link saved before never replaces its note and only
// adds tags; a title it gives replaces the title. The result says what was
// replaced, added and kept.
func TestSaveLinkMerge(t *testing.T) {
	ctx := context.Background()
	env := testEnv(t)
	w, err := env.Project.DB.SaveLink(ctx, store.LinkSave{URL: "https://example.com/guide", Note: "Read before the trip.", Tags: []string{"travel"}, Source: id.SourceUser})
	if err != nil {
		t.Fatal(err)
	}
	upd := "Updated the link " + w.Link.ID + ", saved before. "
	same := "No change: the link " + w.Link.ID + " has this already."
	dropped := " Kept the link's note; yours was not saved."
	for _, tc := range []struct {
		name, args, want string
		title            string
		tags             []string
	}{
		{"title added", `{"url": "https://EXAMPLE.com/guide", "title": "Travel guide", "note": "", "tags": []}`,
			upd + "Added a title. Kept its note and tags.", "Travel guide", []string{"travel"}},
		{"same again", `{"url": "https://example.com/guide", "title": "Travel guide"}`,
			same, "Travel guide", []string{"travel"}},
		{"note kept, tags added", `{"url": "https://example.com/guide", "note": "Has the train times.", "tags": ["Travel", "trains", "maps"]}`,
			upd + `Added the tags "trains" and "maps". Kept its title and tags.` + dropped, "Travel guide", []string{"travel", "trains", "maps"}},
		{"only a note", `{"url": "https://example.com/guide", "note": "Something else."}`,
			same + dropped, "Travel guide", []string{"travel", "trains", "maps"}},
		{"the same note", `{"url": "https://example.com/guide", "note": "  Read before   the trip. ", "tags": ["rail"]}`,
			upd + `Added the tag "rail". Kept its title, note and tags.`, "Travel guide", []string{"travel", "trains", "maps", "rail"}},
		{"title replaced", `{"url": "https://example.com/guide", "title": "Rail guide"}`,
			upd + "Replaced its title. Kept its note and tags.", "Rail guide", []string{"travel", "trains", "maps", "rail"}},
		// The store cleans these to nothing: no title, no tags.
		{"cleaned away", `{"url": "https://example.com/guide", "title": "\u202e\u2066", "tags": ["", "  "]}`,
			same, "Rail guide", []string{"travel", "trains", "maps", "rail"}},
	} {
		got := mustText(t, env, "save_link", tc.args)
		if got != tc.want {
			t.Errorf("%s: result %q, want %q", tc.name, got, tc.want)
		}
		ls := links(t, env)
		if len(ls) != 1 {
			t.Fatalf("%s: links %+v", tc.name, ls)
		}
		l := ls[0]
		if l.ID != w.Link.ID || l.Title != tc.title || l.Note != "Read before the trip." || !slices.Equal(l.Tags, tc.tags) || l.CreatedBy != id.SourceUser {
			t.Errorf("%s: link %+v", tc.name, l)
		}
	}

	// A link without a note takes the one the agent gives.
	w, err = env.Project.DB.SaveLink(ctx, store.LinkSave{URL: "https://example.com/map", Title: "Map", Source: id.SourceUser})
	if err != nil {
		t.Fatal(err)
	}
	got := mustText(t, env, "save_link", `{"url": "https://example.com/map", "note": "The route."}`)
	if want := "Updated the link " + w.Link.ID + ", saved before. Added a note. Kept its title."; got != want {
		t.Errorf("result %q, want %q", got, want)
	}
}

// Empty and blank tags are dropped, for a new link and an update.
func TestSaveLinkBlankTags(t *testing.T) {
	env := testEnv(t)
	got := mustText(t, env, "save_link", `{"url": "https://example.com/", "tags": ["", "  ", "\t", "kept"]}`)
	if !newLinkText.MatchString(got) {
		t.Fatalf("result %q", got)
	}
	if l := links(t, env)[0]; !slices.Equal(l.Tags, []string{"kept"}) {
		t.Errorf("tags %q", l.Tags)
	}
	got = mustText(t, env, "save_link", `{"url": "https://example.com/", "tags": [" "]}`)
	if !strings.HasPrefix(got, "No change: ") {
		t.Errorf("result %q", got)
	}
}

func TestSaveLinkRefused(t *testing.T) {
	env := testEnv(t)
	for _, tc := range []struct{ args, want string }{
		{`{"url": "javascript:alert(1)"}`, "save_link saves only http, https and mailto URLs, not javascript:."},
		{`{"url": " JavaScript:alert(1)"}`, "not javascript:."},
		{`{"url": "\tjavascript:alert(1)"}`, "not javascript:."},
		{`{"url": "\u200bjavascript:alert(1)"}`, "the URL needs its scheme"},
		{`{"url": "FTP://files.example.com/a.zip"}`, "not ftp:."},
		{`{"url": "file:///C:/notes.txt"}`, "not file:."},
		{`{"url": "data:text/html,hi"}`, "not data:."},
		{`{"url": "example.com/page"}`, "the URL needs its scheme, such as https://."},
		{`{"url": "https:example.com"}`, "an http or https URL needs a host"},
		{`{"url": "http:///path"}`, "an http or https URL needs a host"},
		{`{"url": "http://:80/"}`, "an http or https URL needs a host"},
		{`{"url": "https://trusted.example@evil.example/"}`, "remove the user name and password before the @."},
		{`{"url": "https://user:pass@example.com/"}`, "remove the user name and password before the @."},
		{`{"url": "HTTP://@example.com/"}`, "remove the user name and password before the @."},
		{`{"url": "https://example.com\\evil"}`, "a URL has no backslash"},
		{`{"url": "https://example.com/a b"}`, "Not saved: A URL has no spaces"},
		{`{"url": "https://example.com/\u202Eexe"}`, "Not saved: A URL has no spaces, control characters or direction marks."},
		{`{"url": "https://example.com/", "tags": ["a,b"]}`, "Not saved: A tag has no comma"},
		{`{"url": ""}`, "at /url"},
		{`{"url": "java\nscript:alert(1)"}`, "the URL needs its scheme"},
		{`{"url": "https://exa mple.com/"}`, "Not saved: A URL has no spaces"},
		{`{"url": "https://[::1/"}`, "Not saved: This URL can't be read."},
	} {
		msg := toolError(t, env, "save_link", tc.args)
		if !strings.Contains(msg, tc.want) {
			t.Errorf("%s: %q, want %q", tc.args, msg, tc.want)
		}
	}
	if ls := links(t, env); len(ls) != 0 {
		t.Errorf("saved: %+v", ls)
	}
	// An @ after the host is part of the path or query, not a user name.
	if got := mustText(t, env, "save_link", `{"url": "https://example.com/a@b?to=x@y"}`); !newLinkText.MatchString(got) {
		t.Errorf("@ in the path: %q", got)
	}
}

// Undo turn takes a turn's saves back: a new link goes, and a link the
// turn updated is as the turn before left it.
func TestSaveLinkUndoTurn(t *testing.T) {
	ctx := context.Background()
	env := testEnv(t)
	var fired atomic.Int32
	env.Project.DB.OnLinks(func() { fired.Add(1) })
	mustText(t, env, "save_link", `{"url": "https://example.com/a", "title": "A", "note": "first"}`)
	turn1 := env.Source

	newTurn(env)
	got := mustText(t, env, "save_link", `{"url": "https://example.com/a", "note": "second", "tags": ["x"]}`)
	if !strings.HasPrefix(got, "Updated the link ") || !strings.HasSuffix(got, `, saved before. Added the tag "x". Kept its title. Kept the link's note; yours was not saved.`) {
		t.Errorf("result %q", got)
	}
	mustText(t, env, "save_link", `{"url": "https://example.com/b"}`)
	if ls := links(t, env); len(ls) != 2 {
		t.Fatalf("links %+v", ls)
	}

	fired.Store(0)
	res, err := env.Project.DB.Undo(ctx, []id.Source{env.Source}, store.UndoOptions{})
	if err != nil || len(res.Conflicts) > 0 || len(res.Reverted) != 2 || !res.Links {
		t.Fatalf("undo turn 2: %+v, %v", res, err)
	}
	if fired.Load() != 1 {
		t.Errorf("project:links fired %d times on undo", fired.Load())
	}
	ls := links(t, env)
	if len(ls) != 1 || ls[0].URL != "https://example.com/a" || ls[0].Title != "A" || ls[0].Note != "first" || len(ls[0].Tags) != 0 {
		t.Fatalf("after undo of turn 2: %+v", ls)
	}

	res, err = env.Project.DB.Undo(ctx, []id.Source{turn1}, store.UndoOptions{})
	if err != nil || len(res.Conflicts) > 0 || len(res.Reverted) != 1 {
		t.Fatalf("undo turn 1: %+v, %v", res, err)
	}
	if ls := links(t, env); len(ls) != 0 {
		t.Errorf("after undo of turn 1: %+v", ls)
	}
}

// A subagent's save is the turn's: it carries the parent message's source,
// so Undo turn takes it back with the rest of the turn.
func TestSaveLinkFromSubagent(t *testing.T) {
	ctx := context.Background()
	env := testEnv(t)
	turn := env.Source
	sub := *env
	sub.Run, sub.Message = "helper:1", id.Message(id.New())
	got := mustText(t, &sub, "save_link", `{"url": "https://example.com/found", "title": "Found by a helper"}`)
	if !newLinkText.MatchString(got) {
		t.Fatalf("result %q", got)
	}
	ls := links(t, env)
	if len(ls) != 1 || ls[0].CreatedBy != turn {
		t.Fatalf("links %+v, want created by %s", ls, turn)
	}
	res, err := env.Project.DB.Undo(ctx, []id.Source{turn}, store.UndoOptions{})
	if err != nil || len(res.Reverted) != 1 {
		t.Fatalf("undo: %+v, %v", res, err)
	}
	if ls := links(t, env); len(ls) != 0 {
		t.Errorf("after undo: %+v", ls)
	}
}

// Undoing the agent's update of a link the user edited since is a
// conflict, and the user's edit stays.
func TestSaveLinkUndoAfterUserEdit(t *testing.T) {
	ctx := context.Background()
	env := testEnv(t)
	w, err := env.Project.DB.SaveLink(ctx, store.LinkSave{URL: "https://example.com/doc", Title: "Doc", Source: id.SourceUser})
	if err != nil {
		t.Fatal(err)
	}
	got := mustText(t, env, "save_link", `{"url": "https://example.com/doc", "title": "The doc", "tags": ["work"]}`)
	if !strings.HasPrefix(got, "Updated the link "+w.Link.ID) {
		t.Fatalf("result %q", got)
	}
	if _, err := env.Project.DB.SaveLink(ctx, store.LinkSave{ID: w.Link.ID, URL: "https://example.com/doc", Title: "My doc", Tags: []string{"work"}, Source: id.SourceUser}); err != nil {
		t.Fatal(err)
	}
	res, err := env.Project.DB.Undo(ctx, []id.Source{env.Source}, store.UndoOptions{})
	if !errors.Is(err, store.ErrUndoConflict) || len(res.Conflicts) != 1 || res.Conflicts[0].Reason != store.ConflictChanged {
		t.Fatalf("undo: %+v, %v", res, err)
	}
	if ls := links(t, env); len(ls) != 1 || ls[0].Title != "My doc" || !slices.Equal(ls[0].Tags, []string{"work"}) {
		t.Errorf("after the refused undo: %+v", ls)
	}
}
