package tool

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strings"

	"github.com/amir-saatchi/jenab/internal/store"
)

// save_link (SPEC 4.6, 8.1, P3-14): the agent keeps a link in the
// project's Links tab. A URL saved already is updated (store.LinkSave's
// Merge): a title given replaces its title, tags are added to its tags,
// and a note is taken only when the link has none, so the user's note
// stays. The save is a change by the turn's message, so Undo turn takes
// it back; it has no approval card. The tool makes no network call. A
// save usually finishes what the user asked, so the call can carry the
// turn's answer (Answers, TASK-033).
//
// It belongs to the Web tool group (SPEC 8.6) with fetch_page. Spec has no
// group field yet: the groups aren't enforced in the app.

const saveLinkDescription = "Save a link in the project's Links tab, where the user keeps sources: use it when the user asks to save or keep a page or a link. " +
	"A URL saved already is updated: a title you give replaces its title, tags are added to its tags, " +
	"and a note is saved only when the link has none, so the user's note stays. " +
	"Only http, https and mailto URLs. Undo turn takes the save back."

type saveLinkArgs struct {
	URL   string   `json:"url"`
	Title string   `json:"title"`
	Note  string   `json:"note"`
	Tags  []string `json:"tags"`
}

// SaveLink is the save_link tool.
func SaveLink() Tool {
	return Func(Spec{
		Name:        "save_link",
		Description: saveLinkDescription,
		Schema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"url": {"type": "string", "minLength": 1, "description": "an http, https or mailto URL"},
				"title": {"type": "string", "description": "a short title, such as the page's"},
				"note": {"type": "string", "description": "why it is worth keeping, in a line or two"},
				"tags": {"type": "array", "items": {"type": "string"}, "description": "words to find it by, without commas"}
			},
			"required": ["url"],
			"additionalProperties": false
		}`),
		Effects: WritesDB,
		Answers: true,
	}, runSaveLink)
}

func runSaveLink(ctx context.Context, env *Env, a saveLinkArgs) (Result, error) {
	if msg := linkScheme(a.URL); msg != "" {
		return Result{}, &Error{Msg: msg}
	}
	asked, err := store.CleanLink(store.LinkSave{URL: a.URL, Title: a.Title, Note: a.Note, Tags: a.Tags})
	if err != nil {
		return Result{}, linkError(err)
	}
	w, err := env.Project.DB.SaveLink(ctx, store.LinkSave{URL: a.URL, Title: a.Title, Note: a.Note, Tags: a.Tags, Merge: true, Source: env.Source})
	if err != nil {
		return Result{}, linkError(err)
	}
	return Result{Text: linkResult(w, asked)}, nil
}

// linkResult says what a save did: a new link, or for a link saved before
// what it replaced, added and kept, worked out from the link before and
// after the save; and when the link's note stayed over a different one the
// call gave (asked, as CleanLink cleaned it), that it wasn't saved.
func linkResult(w store.LinkWrite, asked store.LinkSave) string {
	l := w.Link
	if w.Added || w.Before == nil {
		return "Saved a new link, id " + l.ID + "."
	}
	b := *w.Before
	// Notes keep their spacing; one that differs only in it is the same.
	dropped := asked.Note != "" && b.Note != "" && strings.Join(strings.Fields(asked.Note), " ") != strings.Join(strings.Fields(b.Note), " ")
	var out []string
	if w.Op == "" {
		out = append(out, "No change: the link "+l.ID+" has this already.")
	} else {
		out = append(out, "Updated the link "+l.ID+", saved before.")
		if b.Title != "" && l.Title != b.Title {
			out = append(out, "Replaced its title.")
		}
		var added, kept []string
		switch {
		case b.Title == "" && l.Title != "":
			added = append(added, "a title")
		case b.Title != "" && l.Title == b.Title:
			kept = append(kept, "title")
		}
		switch {
		case b.Note == "" && l.Note != "":
			added = append(added, "a note")
		case b.Note != "" && !dropped:
			kept = append(kept, "note")
		}
		var tags []string
		for _, t := range l.Tags {
			if !slices.Contains(b.Tags, t) {
				tags = append(tags, t)
			}
		}
		switch len(tags) {
		case 0:
		case 1:
			added = append(added, "the tag "+quoted(tags[0]))
		default:
			q := make([]string, len(tags))
			for i, t := range tags {
				q[i] = quoted(t)
			}
			added = append(added, "the tags "+joinAnd(q))
		}
		if len(b.Tags) > 0 {
			kept = append(kept, "tags")
		}
		if len(added) > 0 {
			out = append(out, "Added "+joinAnd(added)+".")
		}
		if len(kept) > 0 {
			out = append(out, "Kept its "+joinAnd(kept)+".")
		}
	}
	if dropped {
		out = append(out, "Kept the link's note; yours was not saved.")
	}
	return strings.Join(out, " ")
}

// linkScheme is why the agent may not save raw, or "": only http, https
// and mailto links open in the Links tab (SafeLink, 4.5), so they are all
// it saves. An http or https URL needs a host, and no URL may hold a
// backslash, which SafeLink refuses too. The store checks the rest.
func linkScheme(raw string) string {
	raw = strings.TrimSpace(raw)
	if strings.Contains(raw, `\`) {
		return "Not saved: a URL has no backslash; use / instead."
	}
	scheme, rest, ok := strings.Cut(raw, ":")
	if !ok || !validScheme(scheme) {
		return "Not saved: the URL needs its scheme, such as https://. save_link saves http, https and mailto URLs."
	}
	switch strings.ToLower(scheme) {
	case "http", "https":
		// A URL that doesn't parse is the store's to refuse, with its message.
		u, err := url.Parse(raw)
		switch {
		case err != nil:
		case u.User != nil:
			// https://trusted.example@evil.example/ goes to evil.example.
			return "Not saved: the URL has a user name or password before its host; remove the user name and password before the @."
		case u.Hostname() == "" || !strings.HasPrefix(rest, "//"):
			return "Not saved: an http or https URL needs a host, such as https://example.com/page."
		}
	case "mailto":
	default:
		return "Not saved: save_link saves only http, https and mailto URLs, not " + strings.ToLower(scheme) + ":. Save the http or https address of the page instead, or tell the user it can't be saved."
	}
	return ""
}

// validScheme reports whether s is a URL scheme: a letter, then letters,
// digits, "+", "-" or "." (RFC 3986).
func validScheme(s string) bool {
	for i, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || i > 0 && (r >= '0' && r <= '9' || r == '+' || r == '-' || r == '.')) {
			return false
		}
	}
	return s != ""
}

// linkError turns a refused save into an *Error with the store's message,
// which says what to fix.
func linkError(err error) error {
	var le *store.LinkError
	switch {
	case errors.As(err, &le):
		return &Error{Msg: "Not saved: " + le.Msg, Err: err}
	case errors.Is(err, store.ErrReadOnly):
		return &Error{Msg: "the project is open read-only after damage, so nothing can be changed; tell the user", Err: err}
	}
	return err
}

// joinAnd joins words as "a", "a and b", "a, b and c".
func joinAnd(w []string) string {
	if len(w) < 2 {
		return strings.Join(w, "")
	}
	return strings.Join(w[:len(w)-1], ", ") + " and " + w[len(w)-1]
}
