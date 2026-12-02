package agent

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/store"
	"github.com/amir-saatchi/jenab/internal/view"
)

// The open page (SPEC 5.9): the app tells the agent which page the user
// opened next to its chat, and with which filter values, so questions
// like "why did this chart drop?" work. The notice waits for the chat's
// next request, where the memory-changed notices go (3.1), and only the
// latest one for a chat is kept until then.

// PageView is a page the user opened next to a chat, or whose filters
// the user changed.
type PageView struct {
	Page string
	// Changed: the user changed the page's filters; false for an open.
	Changed bool
	// Filters are the page's filters with the values they bound, in the
	// page's order.
	Filters []PageFilter
}

// PageFilter is one filter of an open page and its value: nil for none,
// a string (text, a select's text, a date as 2026-07-01), a number or a
// bool.
type PageFilter struct {
	Param string
	Value any
}

// The notice's bounds: one value shows at most filterValueMax characters
// (a text filter can hold a long search), a notice at most noticeFilters
// filters and pageNoticeMax characters in all.
const (
	filterValueMax = 100
	noticeFilters  = 10
	pageNoticeMax  = 600
)

// Text is the notice the model reads: "[user opened page bitcoin:
// from_date = 2026-07-01]", or "[user changed the filters of page
// bitcoin: …]". The values are the user's, so they can't close the
// bracket or turn text around: [ and ] become ( and ), and control and
// invisible format characters go. A filter whose param isn't a parameter
// name is left out, and a page whose ID isn't a config ID gives "": no
// notice.
func (v PageView) Text() string {
	if !pageID(v.Page) {
		return ""
	}
	head := "user opened page " + v.Page
	if v.Changed {
		head = "user changed the filters of page " + v.Page
	}
	var parts []string
	more := false
	for _, f := range v.Filters {
		if !paramID(f.Param) {
			continue
		}
		if len(parts) == noticeFilters {
			more = true
			break
		}
		parts = append(parts, f.Param+" = "+filterValue(f.Value))
	}
	text := "[" + head
	if len(parts) > 0 {
		text += ": " + strings.Join(parts, ", ")
	}
	if more {
		text += ", …"
	}
	if r := []rune(text); len(r) > pageNoticeMax-1 {
		text = cutNotice(r, pageNoticeMax-2)
	}
	return text + "]"
}

// pageID and paramID: the page's ID is a config ID, and a filter's param
// a parameter name, as the validator checks them, with no character a
// value would lose.
func pageID(s string) bool  { return store.CheckConfigID(s) == nil && clean(s) == s }
func paramID(s string) bool { return view.ParamName(s) && clean(s) == s }

// clean is s on one line, safe inside the notice's brackets: [ and ]
// become ( and ), and control characters and the invisible format
// characters (Cf: the bidi controls, zero-width spaces, word joiners, the
// tag characters) go; ZWNJ and ZWJ, which Persian words need, stay.
func clean(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '[':
			return '('
		case r == ']':
			return ')'
		case r == '\n' || r == '\r' || r == '\t':
			return ' '
		case joiner(r):
			return r
		case unicode.IsControl(r), unicode.Is(unicode.Cf, r), r >= 0xE0000 && r <= 0xE007F:
			return -1
		}
		return r
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

// joiner reports ZWNJ and ZWJ.
func joiner(r rune) bool { return r == 0x200C || r == 0x200D }

// mark reports a combining mark, which belongs to the letter before it.
func mark(r rune) bool { return unicode.In(r, unicode.Mn, unicode.Mc, unicode.Me) }

// cutNotice is the first n runes of r and "…", cut back to before the letter
// the cut falls in, so neither a ZWNJ or ZWJ nor a combining mark is left
// without what it joins or marks.
func cutNotice(r []rune, n int) string {
	k := n
	for k > 0 && (mark(r[k]) || mark(r[k-1]) || joiner(r[k-1])) {
		k--
	}
	return string(r[:k]) + "…"
}

// filterValue writes a filter's value on one line, cleaned and cut at
// filterValueMax characters.
func filterValue(v any) string {
	var s string
	switch x := v.(type) {
	case nil:
		return "none"
	case string:
		s = x
	case bool:
		s = strconv.FormatBool(x)
	case int64:
		s = strconv.FormatInt(x, 10)
	case int:
		s = strconv.Itoa(x)
	case float64:
		s = strconv.FormatFloat(x, 'g', -1, 64)
	default:
		s = fmt.Sprint(x)
	}
	s = clean(s)
	if s == "" {
		return `""`
	}
	if utf8.RuneCountInString(s) > filterValueMax {
		s = cutNotice([]rune(s), filterValueMax)
	}
	return s
}

// PageOpened keeps v as the chat's page notice, for its next request. A
// notice still waiting is replaced; an open stays an open when the user
// then changes its filters.
func (o *Orchestrator) PageOpened(p id.Project, c id.Chat, v PageView) {
	if v.Text() == "" {
		return // not a page's ID
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.pages == nil {
		o.pages = map[key]PageView{}
	}
	k := key{p, c}
	if old, ok := o.pages[k]; ok && !old.Changed && old.Page == v.Page {
		v.Changed = false
	}
	o.pages[k] = v
}

// PageClosed drops the chat's page notice still waiting: the user closed
// the page, or docked something else, before the chat's next request.
// Archiving the chat drops it too.
func (o *Orchestrator) PageClosed(p id.Project, c id.Chat) {
	o.mu.Lock()
	defer o.mu.Unlock()
	delete(o.pages, key{p, c})
}

// Shown tells the orchestrator which chat the user has in front, and
// whether a file the user opened is docked next to it; c "" for none. An
// open_page call docks its page at once only next to that chat
// (autoDock).
func (o *Orchestrator) Shown(p id.Project, c id.Chat, file bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.shown = shownChat{key{p, c}, file}
}

// shownChat is the chat the user has in front.
type shownChat struct {
	k    key
	file bool
}

// autoDock is Env.DockPage for the chat's own turn: open_page may dock its
// page at once when the chat is the one shown with no file of the
// user's docked, the turn read no outside data (the mark approvals use,
// 8.8), and no call of the turn docked one yet. Otherwise its chip opens
// it (SPEC 5.9).
func (r *runner) autoDock(t *turn) bool {
	r.o.mu.Lock()
	s := r.o.shown
	r.o.mu.Unlock()
	if s.k != r.cs.key || s.file {
		return false
	}
	// The turn's calls can run side by side: one docks.
	r.cs.mu.Lock()
	defer r.cs.mu.Unlock()
	if r.cs.untrusted || t.docked {
		return false
	}
	t.docked = true
	return true
}

// dockPage is Env.DockPage for turn t: autoDock for a turn the user started
// in the chat, nil for any other, whose open_page never docks.
func (r *runner) dockPage(t *turn) func() bool {
	if !t.byUser {
		return nil
	}
	return func() bool { return r.autoDock(t) }
}

// takePage returns the chat's page notice waiting, and forgets it.
func (o *Orchestrator) takePage(k key) (PageView, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	v, ok := o.pages[k]
	delete(o.pages, k)
	return v, ok
}

// pageNotice writes the chat's page notice waiting into turn t, as a
// user message, as the memory-changed notices are. It is best effort.
func (r *runner) pageNotice(ctx context.Context, t *turn) {
	v, ok := r.o.takePage(r.cs.key)
	if !ok {
		return
	}
	text := v.Text()
	if text == "" {
		return
	}
	n := chat.Notice{Kind: chat.NoticePageOpened, Text: text, Target: "page:" + v.Page}
	m := chat.Message{Chat: t.ch.ID, Turn: t.n, Role: chat.RoleUser, Parts: []chat.Part{{Kind: chat.PartNotice, Notice: &n}}}
	if _, err := r.o.write(ctx, r.cs, r.p, m); err != nil {
		r.o.d.Log.Error("agent: writing the page notice", "project", r.cs.key.p, "chat", r.cs.key.c, "err", err)
	}
}
