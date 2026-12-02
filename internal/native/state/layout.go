package state

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/amir-saatchi/jenab/internal/agent"
	"github.com/amir-saatchi/jenab/internal/app"
	"github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/store"
)

// The layout per chat (SPEC 5.9, P3-10): each chat keeps what is docked
// next to it (a page with its filter values, or a file), whether the chat
// is hidden, the dock's side and width, the right sidebar's tab and
// whether the chat list shows, in chats.ui_state. The Shell holds the
// side, width, tab and list of the chat shown; as another chat is shown,
// the one before keeps them and the new one's come back. Switching chats
// and opening the project again after a restart restore them.

// LayoutsAPI keeps the chats' layouts and tells a chat's agent of its
// page; *app.ChatService has it.
type LayoutsAPI interface {
	Layouts(ctx context.Context, p id.Project) (map[id.Chat]string, error)
	SaveLayout(ctx context.Context, p id.Project, c id.Chat, layout string) error
	PageOpened(ctx context.Context, p id.Project, c id.Chat, v agent.PageView) error
	// PageClosed drops the chat's page notice still waiting, and Shown
	// tells the agents which chat the user has in front, and whether a
	// file is docked next to it: open_page docks at once only there.
	PageClosed(ctx context.Context, p id.Project, c id.Chat) error
	Shown(ctx context.Context, p id.Project, c id.Chat, file bool) error
}

// layoutWait is how long a layout waits after its last change before it
// is saved: each change starts the wait again, so a drag of the dock's
// edge saves once, at its end.
var layoutWait = 300 * time.Millisecond

// maxDockWidth is the widest a saved dock width comes back; the dock
// itself keeps it to what the window has room for.
const maxDockWidth = 1 << 14

// layout is a chat's ui_state.
type layout struct {
	// Used is when the chat was last shown: a project opens at the chat
	// used last.
	Used       time.Time   `json:"used,omitzero"`
	Dock       *layoutDock `json:"dock,omitempty"`
	ChatHidden bool        `json:"chat_hidden,omitempty"`
	Side       DockSide    `json:"side,omitempty"`
	Width      int         `json:"width,omitempty"` // px; 0 is a third
	Tab        RightTab    `json:"tab,omitempty"`
	ListShown  bool        `json:"list_shown,omitempty"`
	// hidden is the Shell's ChatHidden as last captured, so capture sees
	// it change.
	hidden bool
}

type layoutDock struct {
	Kind    string          `json:"kind"`
	Key     string          `json:"key"`
	Filters json.RawMessage `json:"filters,omitempty"`
}

// valid drops what a saved layout holds that this app doesn't know, and
// keeps its width to what the dock takes.
func (x *layout) valid() {
	if x.Side != DockLeft && x.Side != DockRight {
		x.Side, x.Width = "", 0
	}
	switch {
	case x.Width < 0:
		x.Width = 0
	case x.Width > 0:
		x.Width = min(max(x.Width, MinDock), maxDockWidth)
	}
	switch x.Tab {
	case TabPages, TabPipelines, TabFiles, TabLinks:
	default:
		x.Tab = ""
	}
	if d := x.Dock; d != nil && (d.Kind != "page" && d.Kind != "file" || d.Key == "") {
		x.Dock = nil
	}
}

// layouts is what the Stores keep of the chats' layouts.
type layouts struct {
	api LayoutsAPI
	// of is each chat's layout but its dock and hidden chat, which the
	// Shell keeps; saved the JSON last saved or read, and sending the JSON
	// on its way to be saved.
	of      map[ChatRef]*layout
	saved   map[ChatRef]string
	sending map[ChatRef]string
	// loaded: the project's layouts were read; loading holds what waits
	// for the read; broken: the read failed, so nothing is saved over
	// what couldn't be read.
	loaded  map[id.Project]bool
	loading map[id.Project][]func()
	broken  map[id.Project]bool
	// dirty are the layouts that changed since the last frame; waiting
	// counts the changes of each layout waiting for layoutWait, so only
	// the wait after the last one saves.
	dirty   map[ChatRef]bool
	waiting map[ChatRef]int
	// failed counts the saves in a row that failed of each layout, tried
	// again after layoutRetry and at the next flush.
	failed map[ChatRef]int
	// fresh are the chats shown with no layout yet, waiting for their
	// chat to know its default_page; restored the docks that came from a
	// layout, history or default_page, which close quietly when their
	// page or file is gone.
	fresh    map[ChatRef]bool
	restored map[ChatRef]bool
	// auto are the docks the user didn't make: a default_page, an
	// open_page call, a layout read. Back to a step without them leaves
	// them. quiet is set while the Stores dock on their own, so touched
	// doesn't count it as the user's; moved are the chats whose dock the
	// user changed, a step in the history.
	auto  map[ChatRef]bool
	quiet bool
	moved map[ChatRef]bool
	// filters are each chat's latest filter values for each page it
	// docked, so back and forward open a page as it was left.
	filters map[ChatRef]map[string]string
	shown   ChatRef     // the chat whose layout the Shell holds
	told    shownReport // what the agents were told is shown
	// notices are the page notices queued (pageTold).
	notices *pageNotices
}

// shownReport is the chat the user has in front, as Shown tells it.
type shownReport struct {
	ref  ChatRef
	file bool
}

func newLayouts(api LayoutsAPI) layouts {
	return layouts{api: api, of: map[ChatRef]*layout{}, saved: map[ChatRef]string{}, sending: map[ChatRef]string{},
		loaded: map[id.Project]bool{}, loading: map[id.Project][]func(){}, broken: map[id.Project]bool{},
		dirty: map[ChatRef]bool{}, waiting: map[ChatRef]int{}, failed: map[ChatRef]int{}, fresh: map[ChatRef]bool{}, restored: map[ChatRef]bool{},
		auto: map[ChatRef]bool{}, moved: map[ChatRef]bool{}, filters: map[ChatRef]map[string]string{},
		notices: &pageNotices{waiting: map[ChatRef]agent.PageView{}, closed: map[ChatRef]bool{}}}
}

// shownChat is the chat shown, if a chat is.
func (s *Stores) shownChat() (ChatRef, bool) {
	if pl := s.Nav.Current(); pl != nil && pl.View == ViewChat {
		return ChatRef{pl.Project, pl.Chat}, true
	}
	return ChatRef{}, false
}

// loadLayouts reads the layouts of project p, unless they were read, and
// then runs done, if not nil.
func (s *Stores) loadLayouts(p id.Project, done func()) {
	l := &s.lay
	if l.loaded[p] {
		if done != nil {
			done()
		}
		return
	}
	waiting, ok := l.loading[p]
	if done != nil {
		waiting = append(waiting, done)
	}
	l.loading[p] = waiting
	if ok {
		return
	}
	if l.api == nil {
		s.layoutsRead(p, nil, nil)
		return
	}
	go func() {
		m, err := l.api.Layouts(background, p)
		s.post(func() { s.layoutsRead(p, m, err) })
	}()
}

// layoutsRead applies the project's layouts as read: what each chat
// docked comes back unless the session docked something there already.
func (s *Stores) layoutsRead(p id.Project, m map[id.Chat]string, err error) {
	l := &s.lay
	waiting := l.loading[p]
	delete(l.loading, p)
	if err != nil {
		s.Error(err)
		l.broken[p] = true
	}
	for c, js := range m {
		ref := ChatRef{p, c}
		var x layout
		if json.Unmarshal([]byte(js), &x) != nil {
			continue
		}
		l.saved[ref] = js
		x.valid()
		if x == (layout{}) {
			continue
		}
		if d := x.Dock; d != nil {
			if _, ok := s.Shell.Open[ref]; !ok {
				s.Shell.Open[ref] = Docked{Kind: d.Kind, Key: d.Key, Filters: filtersOf(d.Filters)}
				s.Shell.ChatHidden[ref] = x.ChatHidden
				l.restored[ref], l.auto[ref] = true, true
				s.noteFilters(ref)
			}
		}
		x.Dock, x.ChatHidden = nil, false
		l.of[ref] = &x
	}
	l.loaded[p] = true
	if l.shown.Project == p {
		l.shown = ChatRef{} // the shown chat's layout applies at the next sync
	}
	for _, fn := range waiting {
		fn()
	}
}

// filtersOf is a page's filter values as a JSON object, or "".
func filtersOf(raw json.RawMessage) string {
	var m map[string]any
	if len(raw) == 0 || json.Unmarshal(raw, &m) != nil || m == nil {
		return ""
	}
	return string(raw)
}

// useTime is now, as a chat shown is marked: later than every chat of
// project p marked before, even within the same millisecond, so the chat
// shown last is the one the project opens at.
func (s *Stores) useTime(p id.Project) time.Time {
	now := time.Now().UTC().Truncate(time.Millisecond)
	for ref, x := range s.lay.of {
		if ref.Project == p && !x.Used.Before(now) {
			now = x.Used.Add(time.Millisecond)
		}
	}
	return now
}

// lastUsed is the chat of project p shown last, from the layouts.
func (s *Stores) lastUsed(p id.Project) (id.Chat, bool) {
	var best id.Chat
	var at time.Time
	for ref, x := range s.lay.of {
		if ref.Project == p && x.Used.After(at) {
			best, at = ref.Chat, x.Used
		}
	}
	return best, best != ""
}

// SyncLayout keeps the layouts in step with the shell; the shell calls it
// as each frame starts. As another chat is shown, the one before keeps
// the side, width, tab and list, and the new one's come back; a chat
// shown with no layout yet opens its default_page. A layout that changed
// is saved layoutWait after its last change.
func (s *Stores) SyncLayout() {
	l := &s.lay
	ref, ok := s.shownChat()
	switch {
	case !ok:
		if l.shown != (ChatRef{}) {
			s.capture(l.shown)
			l.shown = ChatRef{}
		}
	case !l.loaded[ref.Project]:
		s.loadLayouts(ref.Project, nil)
	default:
		if ref != l.shown {
			if l.shown != (ChatRef{}) {
				s.capture(l.shown)
			}
			l.shown = ref
			x := l.of[ref]
			if x == nil {
				if _, docked := s.Shell.Open[ref]; !docked {
					l.fresh[ref] = true
				}
				x = &layout{}
				l.of[ref] = x
				s.Shell.ListShown = false
			} else {
				s.restore(ref, x)
			}
			x.Used = s.useTime(ref.Project)
			l.dirty[ref] = true
		}
		s.defaultPage(ref)
		s.capture(ref)
		s.syncPlace(ref)
	}
	s.reportShown(ref)
	s.saveDirty()
}

// capture keeps the Shell's side, width, tab, list and hidden chat in the
// chat's layout, and marks it to save when one changed.
func (s *Stores) capture(ref ChatRef) {
	x := s.lay.of[ref]
	if x == nil {
		return
	}
	side := s.Shell.Side[ref.Project]
	if side == "" {
		side = DockRight
	}
	width, tab, list, hidden := s.Shell.Width[ref.Project], s.Shell.RightTab, s.Shell.ListShown, s.Shell.ChatHidden[ref]
	if x.Side == side && x.Width == width && x.Tab == tab && x.ListShown == list && x.hidden == hidden {
		return
	}
	x.Side, x.Width, x.Tab, x.ListShown, x.hidden = side, width, tab, list, hidden
	s.lay.dirty[ref] = true
}

// restore puts the chat's side, width, tab and list back in the Shell.
func (s *Stores) restore(ref ChatRef, x *layout) {
	if x.Side != "" {
		s.Shell.Side[ref.Project] = x.Side
		s.Shell.Width[ref.Project] = x.Width
	}
	if x.Tab != "" {
		s.Shell.RightTab = x.Tab
	}
	s.Shell.ListShown = x.ListShown
	x.hidden = s.Shell.ChatHidden[ref]
}

// reportShown tells the agents which chat is shown, ref, when it or the
// file docked next to it changed; ref is zero for none.
func (s *Stores) reportShown(ref ChatRef) {
	l := &s.lay
	r := shownReport{ref: ref, file: ref != (ChatRef{}) && s.Shell.Open[ref].Kind == "file"}
	if r == l.told || l.api == nil {
		return
	}
	l.told = r
	api := l.api
	s.serially("shown", ChatRef{}, func() { _ = api.Shown(background, r.ref.Project, r.ref.Chat, r.file) })
}

// chatOf is what the app knows of a chat: its thread's, or its row's in
// the chat list.
func (s *Stores) chatOf(ref ChatRef) (chat.Chat, bool) {
	if t := s.Threads.Threads[ref.Chat]; t != nil && t.Chat.ID == ref.Chat {
		return t.Chat, true
	}
	if i := slices.IndexFunc(s.Chats.ByProject[ref.Project], func(it app.ChatItem) bool { return it.Chat.ID == ref.Chat }); i >= 0 {
		return s.Chats.ByProject[ref.Project][i].Chat, true
	}
	return chat.Chat{}, false
}

// defaultPage opens a fresh chat's default_page once the chat is known
// (8.6). It tells the agent nothing, and is no step in the history: the
// user didn't open it.
func (s *Stores) defaultPage(ref ChatRef) {
	l := &s.lay
	if !l.fresh[ref] {
		return
	}
	if _, docked := s.Shell.Open[ref]; docked {
		delete(l.fresh, ref)
		return
	}
	c, ok := s.chatOf(ref)
	if !ok {
		return
	}
	delete(l.fresh, ref)
	if c.DefaultPage == "" {
		return
	}
	s.dockPage(ref, c.DefaultPage, "", false)
	l.restored[ref] = true
}

// syncPlace keeps the history in step with what the shown chat docks: a
// dock the user changed is a step, so back and forward include pages
// (5.12); one the app made on its own replaces the place shown, keeping
// the steps forward of it.
func (s *Stores) syncPlace(ref ChatRef) {
	l := &s.lay
	moved := l.moved[ref]
	delete(l.moved, ref)
	pl := s.Nav.Current()
	if pl == nil || pl.View != ViewChat || pl.Project != ref.Project || pl.Chat != ref.Chat {
		return
	}
	d := s.Shell.Open[ref]
	if pl.Dock.Kind == d.Kind && pl.Dock.Key == d.Key {
		return
	}
	if moved {
		s.Nav.History = Push(s.Nav.History, s.Nav.chatPlace(ref))
	} else {
		s.Nav.Replace(s.Nav.chatPlace(ref))
	}
}

// landed docks what the place landed on had docked, as back, forward or
// Ctrl+Tab show it: a page with the chat's latest values for it. A place
// with nothing docked closes only what the user docked; a page the app
// docked on its own stays.
func (s *Stores) landed(pl Place) {
	if pl.View != ViewChat {
		return
	}
	ref := ChatRef{pl.Project, pl.Chat}
	l := &s.lay
	d, ok := s.Shell.Open[ref]
	if pl.Dock.Kind == d.Kind && pl.Dock.Key == d.Key {
		return
	}
	switch {
	case pl.Dock.Kind == "":
		if ok && !l.auto[ref] {
			s.Shell.Close(ref)
		}
	default:
		want := pl.Dock
		if f, ok := l.filters[ref][want.Key]; ok && want.Kind == "page" {
			want.Filters = f
		}
		s.dockIn(ref, want)
		l.restored[ref] = true
	}
}

// noteFilters keeps the filter values of the page docked next to the
// chat as its latest for that page.
func (s *Stores) noteFilters(ref ChatRef) {
	d, ok := s.Shell.Open[ref]
	if !ok || d.Kind != "page" {
		return
	}
	m := s.lay.filters[ref]
	if m == nil {
		m = map[string]string{}
		s.lay.filters[ref] = m
	}
	m[d.Key] = d.Filters
}

// layoutJSON is the chat's layout as ui_state keeps it.
func (s *Stores) layoutJSON(ref ChatRef) string {
	var x layout
	if o := s.lay.of[ref]; o != nil {
		x = *o
	}
	if d, ok := s.Shell.Open[ref]; ok {
		x.Dock = &layoutDock{Kind: d.Kind, Key: d.Key}
		if f := filtersOf(json.RawMessage(d.Filters)); f != "" {
			x.Dock.Filters = json.RawMessage(f)
		}
		x.ChatHidden = s.Shell.ChatHidden[ref]
	}
	b, err := json.Marshal(x)
	if err == nil && len(b) > store.MaxUIState && x.Dock != nil {
		// Filter values too long to keep: the page opens with its defaults.
		x.Dock.Filters = nil
		b, err = json.Marshal(x)
	}
	if err != nil {
		return "{}"
	}
	return string(b)
}

// saveDirty starts the wait of each layout that changed again; the
// layout is saved when a wait ends with no change after it.
func (s *Stores) saveDirty() {
	l := &s.lay
	for ref := range l.dirty {
		if !l.loaded[ref.Project] {
			continue // kept until the project's layouts are read
		}
		delete(l.dirty, ref)
		if l.broken[ref.Project] {
			continue
		}
		l.waiting[ref]++
		n := l.waiting[ref]
		time.AfterFunc(layoutWait, func() {
			s.post(func() {
				if l.waiting[ref] == n {
					s.flushLayout(ref)
				}
			})
		})
	}
}

// FlushLayouts saves at once every layout that changed or waits to be
// saved: as the window closes, and as the app quits (Close).
func (s *Stores) FlushLayouts() {
	l := &s.lay
	if l.shown != (ChatRef{}) {
		s.capture(l.shown)
	}
	var refs []ChatRef
	for ref := range l.dirty {
		refs = append(refs, ref)
	}
	for ref := range l.waiting {
		if !l.dirty[ref] {
			refs = append(refs, ref)
		}
	}
	for ref := range l.failed {
		if !l.dirty[ref] && l.waiting[ref] == 0 {
			refs = append(refs, ref)
		}
	}
	for _, ref := range refs {
		if !l.loaded[ref.Project] || l.broken[ref.Project] {
			continue
		}
		delete(l.dirty, ref)
		s.flushLayout(ref)
	}
}

// flushLayout saves the chat's layout as it is now, unless it is the one
// saved or on its way. What was saved is noted once the save succeeded;
// a save that failed is tried again after layoutRetry, and at the next
// change or flush. Only the first failure in a row shows an error.
func (s *Stores) flushLayout(ref ChatRef) {
	l := &s.lay
	delete(l.waiting, ref)
	js := s.layoutJSON(ref)
	last, ok := l.sending[ref]
	if !ok {
		last = l.saved[ref]
	}
	if js == last {
		if !ok {
			delete(l.failed, ref) // back to what was saved: nothing to retry
		}
		return
	}
	if l.api == nil {
		l.saved[ref] = js
		return
	}
	l.sending[ref] = js
	api := l.api
	s.serially("layout", ref, func() {
		err := api.SaveLayout(background, ref.Project, ref.Chat, js)
		s.post(func() {
			if l.sending[ref] == js {
				delete(l.sending, ref)
			}
			switch {
			case err == nil:
				l.saved[ref] = js
				delete(l.failed, ref)
			case gone(err): // a chat deleted meanwhile has no layout to keep
				delete(l.failed, ref)
			default:
				if l.failed[ref] == 0 {
					s.Error(err)
				}
				l.failed[ref]++
				s.retryLayout(ref, l.failed[ref])
			}
		})
	})
}

// layoutRetry are the waits before a failed layout save is tried again:
// after the first failure in a row, the second, and every one after.
var layoutRetry = []time.Duration{time.Second, 5 * time.Second, 30 * time.Second}

// retryLayout saves the chat's layout again after the wait for its nth
// failure in a row, unless it was saved, or failed again, meanwhile.
func (s *Stores) retryLayout(ref ChatRef, n int) {
	l := &s.lay
	time.AfterFunc(layoutRetry[min(n, len(layoutRetry))-1], func() {
		s.post(func() {
			if l.failed[ref] == n && l.waiting[ref] == 0 && l.loaded[ref.Project] {
				s.flushLayout(ref)
			}
		})
	})
}

// touched marks the chat's layout to save, after its dock changed. A
// change the Stores didn't make on their own is the user's: a step in
// the history, and the dock is no longer one the app made.
func (s *Stores) touched(ref ChatRef) {
	l := &s.lay
	l.dirty[ref] = true
	s.noteFilters(ref)
	if !l.quiet {
		delete(l.auto, ref)
		delete(l.restored, ref)
		l.moved[ref] = true
	}
}

// quietly runs fn, which docks or closes on the app's own: it is no step
// in the history.
func (s *Stores) quietly(fn func()) {
	was := s.lay.quiet
	s.lay.quiet = true
	defer func() { s.lay.quiet = was }()
	fn()
}

// inLayout changes the chat's own layout with fn, once its project's
// layouts are read, and marks it to save.
func (s *Stores) inLayout(ref ChatRef, fn func(x *layout)) {
	s.loadLayouts(ref.Project, func() {
		l := &s.lay
		x := l.of[ref]
		if x == nil {
			x = &layout{}
			l.of[ref] = x
		}
		fn(x)
		l.dirty[ref] = true
	})
}

// dockIn docks d next to the chat. The Shell holds the layout of the chat
// shown only (lay.shown): another chat gets d in its own place, and its
// own layout hides its chat list, so the chat shown keeps its own.
func (s *Stores) dockIn(ref ChatRef, d Docked) {
	if ref == s.lay.shown {
		s.Shell.Dock(ref, d)
		return
	}
	_, had := s.Shell.Open[ref]
	s.Shell.DockAside(ref, d)
	if !had {
		s.inLayout(ref, func(x *layout) { x.ListShown = false })
	}
}

// dockPage docks the page next to the chat, opened with filters (a JSON
// object of filter values, or ""), and shows the Pages tab. user: the
// user opened it, so the chat's agent is told (5.9); else the app did, a
// default_page or an open_page call, which is no step in the history.
// The page docked already with the same filters, or opened again with
// none, only shows the tab: it keeps its filters and runs nothing.
func (s *Stores) dockPage(ref ChatRef, page, filters string, user bool) {
	l := &s.lay
	d, ok := s.Shell.Open[ref]
	if !ok || d.Kind != "page" || d.Key != page || (filters != "" && d.Filters != filters) {
		delete(l.restored, ref)
		delete(l.fresh, ref)
		nd := Docked{Kind: "page", Key: page, Filters: filters}
		if user {
			s.dockIn(ref, nd)
			// After the dock: a page closed in its place drops what it
			// was to tell.
			s.OpenPages.Tell(ref, page)
		} else {
			s.quietly(func() { s.dockIn(ref, nd) })
			l.auto[ref] = true
		}
	}
	if ref == l.shown {
		s.Shell.RightTab, s.Shell.RightOverlay, s.Shell.RightHidden = TabPages, false, false
		return
	}
	// A chat not shown, or none shown: the chat shows the tab when it is.
	s.inLayout(ref, func(x *layout) { x.Tab = TabPages })
}

// closeQuietly closes what the chat docks, on the app's own.
func (s *Stores) closeQuietly(ref ChatRef) {
	s.quietly(func() { s.Shell.Close(ref) })
}

// pageGone closes a restored dock whose page is gone, with the history's
// steps to it, and reports whether it did; a page the user opened says
// it isn't there instead.
func (s *Stores) pageGone(ref ChatRef, page string) bool {
	if !s.lay.restored[ref] {
		return false
	}
	if d, ok := s.Shell.Open[ref]; ok && d.Kind == "page" && d.Key == page {
		s.closeQuietly(ref)
	}
	s.Nav.Undock(ref.Project, "page", page)
	return true
}

// fileGone closes the restored docks of a file that is gone, quietly, as
// pageGone closes a page; a file the user opened says it is gone.
func (s *Stores) fileGone(p id.Project, key string) {
	closed := false
	for ref, d := range s.Shell.Open {
		if ref.Project == p && d.Kind == "file" && d.Key == key && s.lay.restored[ref] {
			s.closeQuietly(ref)
			delete(s.lay.restored, ref)
			closed = true
		}
	}
	if closed {
		s.Nav.Undock(p, "file", key)
	}
}

// pageFiltered keeps the page's filter values in the chat's dock, so its
// layout saves them.
func (s *Stores) pageFiltered(ref ChatRef, page, filters string) {
	if d, ok := s.Shell.Open[ref]; ok && d.Kind == "page" && d.Key == page {
		d.Filters = filters
		s.Shell.Open[ref] = d
		s.noteFilters(ref)
		s.lay.dirty[ref] = true
	}
}

// pageTold tells the chat's agent of its page, in order with the other
// calls; it replaces a notice of the chat still waiting to go. A filter
// change replacing an open still waiting stays an open, with the new
// values, as the orchestrator keeps them.
func (s *Stores) pageTold(ref ChatRef, v agent.PageView) {
	if s.lay.api == nil {
		return
	}
	n := s.lay.notices
	n.mu.Lock()
	if old, ok := n.waiting[ref]; ok && !old.Changed && old.Page == v.Page {
		v.Changed = false
	}
	n.waiting[ref] = v
	n.mu.Unlock()
	s.noticeCall(ref)
}

// pageNotices are the page notices queued, by chat, until their call in
// the save queue takes them. The queue keeps one call per chat, and this
// what that call sends: a close, then the latest open. So a notice
// replacing another can merge with it, and a close queued is never lost
// to an open queued after it.
type pageNotices struct {
	mu      sync.Mutex
	waiting map[ChatRef]agent.PageView
	closed  map[ChatRef]bool
}

// pageClosed drops the chat's page notice: the page closed before the
// chat's next request, so the agent isn't told of it.
func (s *Stores) pageClosed(ref ChatRef) {
	if s.lay.api == nil {
		return
	}
	n := s.lay.notices
	n.mu.Lock()
	delete(n.waiting, ref)
	n.closed[ref] = true
	n.mu.Unlock()
	s.noticeCall(ref)
}

// noticeCall queues the chat's notice call, which sends what the chat
// has waiting when it runs: the close first, then the open.
func (s *Stores) noticeCall(ref ChatRef) {
	api, n := s.lay.api, s.lay.notices
	s.serially("notice", ref, func() {
		n.mu.Lock()
		v, open := n.waiting[ref]
		closed := n.closed[ref]
		delete(n.waiting, ref)
		delete(n.closed, ref)
		n.mu.Unlock()
		if closed {
			_ = api.PageClosed(background, ref.Project, ref.Chat)
		}
		if !open {
			return
		}
		if err := api.PageOpened(background, ref.Project, ref.Chat, v); err != nil {
			s.post(func() { s.Error(err) })
		}
	})
}

// sending readies the chat's page notice for the message the user sends
// (5.9): a notice still waiting for its page's run goes with the values
// known, and the returned func, which runs before the message is sent,
// sends the notice queued, so both are in the same request.
func (s *Stores) sending(p id.Project, c id.Chat) func() {
	ref := ChatRef{p, c}
	s.OpenPages.TellNow(ref)
	return func() { s.serial.take(serialKey{"notice", ref}) }
}

// openPageNotice docks the page an open_page call docked in the agent's
// own chat (P3-03, 5.9): only when its notice says so, which the agent
// decided as it ran, and never over a file. Else the chip's Open docks
// it. The agent knows it, so it isn't told.
func (s *Stores) openPageNotice(e chat.PartDone) {
	n := e.Part.Notice
	if e.Part.Kind != chat.PartNotice || n == nil || n.Kind != chat.NoticeOpenPage || !n.Dock {
		return
	}
	page, ok := strings.CutPrefix(n.Target, "page:")
	if !ok || page == "" {
		return
	}
	// The agent was told what is shown through the save queue, a moment
	// ago: should the user have moved on or docked a file since, the
	// chip docks it instead. The tool's result may then say it opened.
	ref := ChatRef{e.Project, e.Chat}
	if shown, ok := s.shownChat(); !ok || shown != ref || s.lay.shown != ref {
		return
	}
	if d, ok := s.Shell.Open[ref]; ok && d.Kind == "file" {
		return
	}
	s.dockPage(ref, page, n.Details, false)
}

// pruneLayouts drops what the layouts keep for the chats of project p not
// in keep, which were deleted.
func (s *Stores) pruneLayouts(p id.Project, keep []id.Chat) {
	l := &s.lay
	gone := func(ref ChatRef) bool { return ref.Project == p && !slices.Contains(keep, ref.Chat) }
	for _, m := range []map[ChatRef]bool{l.dirty, l.fresh, l.restored, l.auto, l.moved} {
		dropChats(m, gone)
	}
	dropChats(l.of, gone)
	dropChats(l.saved, gone)
	dropChats(l.sending, gone)
	dropChats(l.waiting, gone)
	dropChats(l.failed, gone)
	dropChats(l.filters, gone)
}

// dropChats deletes from m the chats gone says.
func dropChats[V any](m map[ChatRef]V, gone func(ChatRef) bool) {
	maps.DeleteFunc(m, func(r ChatRef, _ V) bool { return gone(r) })
}

// CloseDock closes what is docked next to the chat, from its close
// button: the full chat comes back (5.9).
func (s *Stores) CloseDock(ref ChatRef) {
	delete(s.lay.restored, ref)
	s.Shell.Close(ref)
}

// NextChat is Ctrl+Tab (by 1) and Ctrl+Shift+Tab (by -1): the chat landed
// on shows as it was left, with its page (5.12).
func (s *Stores) NextChat(by int) {
	s.Nav.NextChat(by)
	s.openShown()
}

// Back and Forward are Alt+← and Alt+→ (⌘[ and ⌘] on macOS): they step
// through the places shown, a page opened or closed next to a chat among
// them.
func (s *Stores) Back()    { s.Nav.Back(); s.openShown() }
func (s *Stores) Forward() { s.Nav.Forward(); s.openShown() }

// openShown reads the chat shown, if it wasn't.
func (s *Stores) openShown() {
	if ref, ok := s.shownChat(); ok {
		s.Shell.LeftOverlay = false
		s.report(s.Threads.Open(ref.Project, ref.Chat))
	}
}

// archived drops the page notices still to go for the chats of project p
// its chat list has archived: a page whose first run is still on its way
// tells nothing once it ends (the chat service drops a notice that comes
// later still).
func (s *Stores) archived(p id.Project) {
	for _, it := range s.Chats.ByProject[p] {
		if !it.Chat.Archived {
			continue
		}
		ref := ChatRef{p, it.Chat.ID}
		s.OpenPages.Forget(ref)
		n := s.lay.notices
		n.mu.Lock()
		delete(n.waiting, ref)
		n.mu.Unlock()
	}
}
