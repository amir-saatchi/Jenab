package state

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/amir-saatchi/jenab/internal/app"
	"github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/store"
)

// SystemAPI is what Stores sends to the system; *app.SystemService has
// it.
type SystemAPI interface {
	Notify(ctx context.Context, n app.Notification) error
}

// ChatAPI is the chat service as the stores use it.
type ChatAPI interface {
	ChatsAPI
	ThreadAPI
}

// API is the services the stores read; app.Bound's services have it.
type API struct {
	Projects ProjectsAPI
	Chats    ChatAPI
	Settings SettingsAPI
	System   SystemAPI
	// Actions is what the chat screen asks of the chat service; nil when
	// Chats has it too, as *app.ChatService does.
	Actions ActionsAPI
	// Bucket is the project's files (TASK-056); nil shows none.
	Bucket BucketAPI
	// Status is what the bottom bar reads every 2 s; nil reads nothing.
	Status StatusAPI
	// Hosts and Exports are what project settings and the exports ask;
	// nil when Projects has them, and ChatExport when Chats has it, as
	// the services do.
	Hosts      HostsAPI
	Exports    ExportsAPI
	ChatExport ChatExportAPI
	// Workspace is the projects' linked folders (8.5); nil when Projects
	// has it, as the project service does.
	Workspace WorkspaceAPI
	// Pages and Version are what Settings' pages read (TASK-055); nil when
	// Settings and System have them, as the app's services do.
	Pages   SettingsPagesAPI
	Version VersionAPI
	// Memory is a project's memory, for its settings; nil when Projects
	// has it, as the project service does.
	Memory ProjectMemoryAPI
	// Links is the Links tab's saved links (P3-11); nil shows none.
	Links LinksAPI
	// Views, Configs and Forms are what the page screen runs, reads and
	// writes through (P3-09); nil shows no page.
	Views   ViewsAPI
	Configs PageConfigAPI
	Forms   FormsAPI
	// Layouts keeps the chats' layouts (P3-10), and PageList lists the
	// Pages tab's pages; nil when Chats and Configs have them, as the
	// services do.
	Layouts  LayoutsAPI
	PageList PageListAPI
	// MCP is the writes from other apps that wait for the user and their
	// changes (SPEC 8.12); nil shows none.
	MCP MCPAPI
	// Pipelines is the rail's schedules and the bottom bar's runs
	// (P4-11); nil shows none. Login is Start at login; nil when Settings
	// has it, as the settings service does.
	Pipelines PipelinesAPI
	Login     LoginAPI
}

// Toast is a message for the window's toasts: a project notice, or an
// error no screen shows.
type Toast struct {
	Text    string
	Warning bool
	Error   bool
	Sticky  bool // until closed
	// Detail is a second line; Action labels a button that runs OnAction
	// on the UI thread, as Undo after a delete.
	Detail   string
	Action   string
	OnAction func()
}

// reloadWait is how long a chat list waits before it is read again, so a
// burst of statuses reads it once.
var reloadWait = 300 * time.Millisecond

// Stores is every store, and what applies the Go events to them
// (state/events.ts) and opens projects and chats (shell/open.ts).
type Stores struct {
	Nav      *Nav
	Projects *Projects
	Chats    *Chats
	Threads  *Threads
	Settings *Settings
	Shell    *Shell
	Quotes   Quotes
	Actions  *Actions
	Files    *Files
	Links    *Links
	Bar      *Bar
	// Schedules is the rail's schedules and the bottom bar's runs, and
	// Login is Start at login (P4-11).
	Schedules *Schedules
	Login     *StartAtLogin
	Hosts     *Hosts
	Exports   *Exports
	// Workspaces is each project's linked folder and blocked list (8.5).
	Workspaces *Workspaces
	Pages      *Pages
	// OpenPages are the saved pages open next to the chats (P3-09), and
	// PageList the Pages tab's list (P3-10).
	OpenPages *OpenPages
	PageList  *PageList
	// Updates is the update status (TASK-059); main gives its API.
	Updates *Updates
	// MCP is the writes from other apps that wait for the user, and the
	// projects' changes from other apps (SPEC 8.12).
	MCP *MCP
	// Toasts wait for the window to show them; the kit takes them with
	// TakeToasts as it builds.
	Toasts []Toast
	// WindowActive tells whether the window is shown and has the focus. A
	// chat that starts to wait gets a notification unless it is shown in
	// an active window.
	WindowActive func() bool
	// OnPrune gets, after each fresh chat list, the project and the chats
	// to keep (Nav.Keep): those it lists, the chat shown, and those made
	// since the list was read. A screen drops what it keeps for the
	// project's other chats, which were deleted.
	OnPrune []func(p id.Project, keep []id.Chat)

	post    Post
	system  SystemAPI
	bucket  BucketAPI
	links   LinksAPI
	states  map[id.Chat]chat.State // each busy chat's last state, to see when it starts to wait
	reloads chan id.Project
	serial  *serialQueue // calls that keep their order, as the layout saves and page notices
	lay     layouts
	stop    chan struct{}
	closing sync.Once
	opening int // counts the OpenProject calls, so only the latest one moves
	// loginAsk is the Start at login ask: waiting while the window is
	// hidden, shown once it showed.
	loginAsk struct{ waiting, shown bool }
}

// NewStores makes the stores. post is how work gets back to the UI
// thread. Close stops the goroutine that reads chat lists again.
func NewStores(api API, post Post) *Stores {
	s := &Stores{
		Nav: NewNav(), Shell: NewShell(), Quotes: Quotes{}, Updates: &Updates{},
		WindowActive: func() bool { return false },
		post:         post, system: api.System,
		states:  map[id.Chat]chat.State{},
		reloads: make(chan id.Project, 64),
		serial:  newSerialQueue(),
		stop:    make(chan struct{}),
	}
	lays := api.Layouts
	if lays == nil {
		lays, _ = api.Chats.(LayoutsAPI)
	}
	s.lay = newLayouts(lays)
	list := api.PageList
	if list == nil {
		list, _ = api.Configs.(PageListAPI)
	}
	s.PageList = NewPageList(list, post)
	s.Projects = NewProjects(api.Projects, post)
	s.Threads = NewThreads(api.Chats, post, s.Error)
	s.Chats = NewChats(api.Chats, post, s.Threads)
	s.Chats.OnList, s.Chats.Stamp = s.listed, s.Nav.Stamp
	s.Settings = NewSettings(api.Settings, post, s.Error)
	actions := api.Actions
	if actions == nil {
		actions, _ = api.Chats.(ActionsAPI)
	}
	s.Actions = NewActions(actions, post, s.Error)
	// A file stored from the app shows in the Files panel at once.
	s.Actions.OnStored = s.Shell.Changed
	s.Files = NewFiles(api.Bucket, post)
	s.bucket = api.Bucket
	s.Links = NewLinks(api.Links, post, s.Error)
	s.links = api.Links
	s.Bar = NewBar(api.Status, post)
	s.Schedules = NewSchedules(api.Pipelines, post, s.Error)
	s.Schedules.onShown = s.windowShown
	login := api.Login
	if login == nil {
		login, _ = api.Settings.(LoginAPI)
	}
	s.Login = NewStartAtLogin(login, post, s.Error)
	hosts, exports, chatExport := api.Hosts, api.Exports, api.ChatExport
	if hosts == nil {
		hosts, _ = api.Projects.(HostsAPI)
	}
	if exports == nil {
		exports, _ = api.Projects.(ExportsAPI)
	}
	if chatExport == nil {
		chatExport, _ = api.Chats.(ChatExportAPI)
	}
	s.Hosts = NewHosts(hosts, post, s.Error)
	ws := api.Workspace
	if ws == nil {
		ws, _ = api.Projects.(WorkspaceAPI)
	}
	s.Workspaces = NewWorkspaces(ws, post, s.Error)
	s.Exports = NewExports(exports, chatExport, post, s.Error)
	pages, ver := api.Pages, api.Version
	if pages == nil {
		pages, _ = api.Settings.(SettingsPagesAPI)
	}
	if ver == nil {
		ver, _ = api.System.(VersionAPI)
	}
	s.Pages = NewPages(pages, ver, post, s.Error)
	s.MCP = NewMCP(api.MCP, post, s.Error)
	s.Pages.memory = api.Memory
	if s.Pages.memory == nil {
		s.Pages.memory, _ = api.Projects.(ProjectMemoryAPI)
	}
	s.OpenPages = NewOpenPages(api.Views, api.Configs, api.Forms, post,
		func(t Toast) { s.Toasts = append(s.Toasts, t) },
		func(ref ChatRef, page string) { s.OpenPage(ref.Project, ref.Chat, page, "") })
	// A page closes with its dock: closing it, docking another thing in its
	// place, a deleted page or chat (P3-09 review).
	s.OpenPages.docked = func(ref ChatRef, page string) bool {
		d, ok := s.Shell.Open[ref]
		return ok && d.Kind == "page" && d.Key == page
	}
	s.Shell.Undocked = func() { s.OpenPages.Keep(s.Shell.Open) }
	// The layout per chat (P3-10).
	s.Shell.Touched = s.touched
	s.OpenPages.Told, s.OpenPages.Filtered, s.OpenPages.Gone = s.pageTold, s.pageFiltered, s.pageGone
	s.OpenPages.Closed, s.Files.Missing, s.Actions.Sending = s.pageClosed, s.fileGone, s.sending
	s.Nav.DockOf = func(r ChatRef) Docked { return s.Shell.Open[r] }
	s.Nav.Landed = s.landed
	go s.runReloads()
	go s.serial.loop(s.stop)
	return s
}

// serially runs fn off the UI thread after the calls given before it,
// in place of the call still waiting under the same kind and chat.
func (s *Stores) serially(kind string, ref ChatRef, fn func()) {
	s.serial.put(serialKey{kind, ref}, fn)
}

// Close saves the layouts that changed and the page notices still
// waiting, at once, then stops the stores' goroutines. The app calls it
// as it quits, when nothing runs on the UI thread any more. A second
// call does nothing.
func (s *Stores) Close() {
	s.closing.Do(func() {
		s.FlushLayouts()
		close(s.stop)
		s.serial.drain()
		s.Bar.Stop()
		s.Schedules.Stop()
	})
}

// listed prunes what Threads, Nav, Shell and the OnPrune hooks keep for
// the chats of p that its new chat list no longer has, which were
// deleted. The chat shown and the chats that came into Nav after the read
// started, at stamp, stay, since the list may predate them (Nav.Keep).
func (s *Stores) listed(p id.Project, chats []id.Chat, stamp int) {
	var shown id.Chat
	if at := s.Nav.Current(); at != nil && at.View == ViewChat && at.Project == p {
		shown = at.Chat
	}
	keep := s.Nav.Keep(p, chats, shown, stamp)
	s.Threads.Gone(p, keep)
	s.Nav.Prune(p, keep)
	s.Shell.Prune(p, keep) // closes the pages of the chats gone too
	s.pruneLayouts(p, keep)
	s.archived(p)
	for _, fn := range s.OnPrune {
		fn(p, keep)
	}
}

// Error shows err in a toast.
func (s *Stores) Error(err error) {
	if err != nil {
		s.Toasts = append(s.Toasts, Toast{Text: errorText(err), Error: true})
	}
}

// TellOnce shows text, unless it waits to be shown already. The window
// shows a text once at a time.
func (s *Stores) TellOnce(text string) {
	if !slices.ContainsFunc(s.Toasts, func(t Toast) bool { return t.Text == text }) {
		s.Toasts = append(s.Toasts, Toast{Text: text})
	}
}

// TakeToasts returns the toasts waiting and clears them.
func (s *Stores) TakeToasts() []Toast {
	t := s.Toasts
	s.Toasts = nil
	return t
}

// report shows the error done gets, if any.
func (s *Stores) report(done <-chan error) {
	go func() {
		if err := <-done; err != nil {
			s.post(func() { s.Error(err) })
		}
	}()
}

// Apply applies a Go event to the stores, on the UI thread. The native
// Publisher posts every event here.
func (s *Stores) Apply(name string, data any) {
	switch name {
	case app.EventStatus:
		if st, ok := data.(chat.Status); ok {
			s.onStatus(st)
		}
	case app.EventDelta:
		if d, ok := data.(chat.Delta); ok {
			s.Threads.Delta(d)
		}
	case app.EventPart:
		if e, ok := data.(chat.PartDone); ok {
			s.Threads.Part(e)
			s.openPageNotice(e)
		}
	case app.EventOpen:
		// A write from another app that creates a project has none: its
		// card shows over every screen, and the window is shown. A
		// pipeline's notification opens its project's Pipelines tab.
		if o, ok := data.(app.Open); ok && o.Project != "" {
			if o.Pipeline != "" {
				s.OpenPipelines(o.Project)
			} else {
				s.OpenProject(o.Project, o.Chat)
			}
		}
	case app.EventLoginAsk:
		s.askLogin()
	case app.EventExport:
		if pr, ok := data.(project.ExportProgress); ok {
			s.Exports.Event(pr)
		}
	case app.EventConfigs:
		// A deleted page closes in every chat (5.9); an open page that
		// changed is read again, and the blocks whose views changed run
		// again (P3-09).
		if c, ok := data.(project.ConfigsChanged); ok {
			for _, ch := range c.Changes {
				if ch.Kind == store.KindPage && ch.Op == "delete" {
					s.Shell.ClosePage(c.Project, ch.ID)
					s.Nav.Undock(c.Project, "page", ch.ID)
				}
			}
			s.OpenPages.Changed(c)
			s.PageList.Changed(c)
			s.MCP.Changed(c.Project)
		}
	case app.EventLinks:
		if c, ok := data.(project.LinksChanged); ok {
			s.Links.Changed(c.Project)
		}
	case app.EventTables:
		// Rows written by anyone, an undo or a migration: open pages run
		// their data blocks again (SPEC 8.12).
		if c, ok := data.(project.TablesChanged); ok {
			s.OpenPages.TablesChanged(c)
			s.MCP.Changed(c.Project)
		}
	case app.EventMCPWaiting:
		if ws, ok := data.([]app.MCPApproval); ok {
			s.mcpWaiting(s.MCP.Set(ws))
		}
	case app.EventProjects:
		// A project made outside the UI, such as over MCP, which also
		// turned its writes switch on in the settings.
		s.report(s.Projects.Load())
		if s.Settings.api != nil {
			s.report(s.Settings.Load())
		}
	case app.EventNotice:
		if n, ok := data.(project.Notice); ok {
			s.Toasts = append(s.Toasts, Toast{Text: n.Text, Warning: n.Kind == project.NoticeDamaged, Sticky: n.Kind == project.NoticeDamaged})
		}
	}
}

func (s *Stores) onStatus(st chat.Status) {
	items, listed := s.Chats.ByProject[st.Project]
	before := s.states[st.Chat]
	if st.State == chat.StateIdle {
		delete(s.states, st.Chat)
	} else {
		s.states[st.Chat] = st.State
	}
	s.Chats.Status(st)
	s.Threads.Status(st)
	// A turn that ended may have saved or changed files, so the Files
	// panel lists its folder again and an open file is read again.
	if st.State == chat.StateIdle && before != "" {
		s.Shell.Changed(st.Project)
	}
	// A chat:status event carries no title, so a new chat or a generated
	// title shows after the list is read again.
	if listed && (st.State == chat.StateIdle || !slices.ContainsFunc(items, func(it app.ChatItem) bool { return it.Chat.ID == st.Chat })) {
		select {
		case s.reloads <- st.Project:
		default: // a burst: the reads already due cover it
		}
	}
	if st.State == chat.StateWaiting && before != chat.StateWaiting && st.Waiting != nil && !s.onScreen(st) {
		s.notify(st)
	}
}

// runReloads reads the chat lists asked for, each once reloadWait after
// the first ask.
func (s *Stores) runReloads() {
	due := map[id.Project]time.Time{}
	timer := time.NewTimer(time.Hour)
	timer.Stop()
	for {
		select {
		case p := <-s.reloads:
			if _, ok := due[p]; !ok {
				due[p] = time.Now().Add(reloadWait)
			}
		case <-timer.C:
			now := time.Now()
			for p, at := range due {
				if !at.After(now) {
					delete(due, p)
					s.post(func() { s.report(s.Chats.Load(p)) })
				}
			}
		case <-s.stop:
			timer.Stop()
			return
		}
		var next time.Time
		for _, at := range due {
			if next.IsZero() || at.Before(next) {
				next = at
			}
		}
		if !next.IsZero() {
			timer.Reset(time.Until(next))
		}
	}
}

// onScreen tells whether the user sees the chat now.
func (s *Stores) onScreen(st chat.Status) bool {
	p := s.Nav.Current()
	return p != nil && p.View == ViewChat && p.Project == st.Project && p.Chat == st.Chat && s.WindowActive()
}

// notify shows a desktop notification for a chat that waits (SPEC 8.8).
func (s *Stores) notify(st chat.Status) {
	title := ""
	if i := slices.IndexFunc(s.Chats.ByProject[st.Project], func(it app.ChatItem) bool { return it.Chat.ID == st.Chat }); i >= 0 {
		title = s.Chats.ByProject[st.Project][i].Chat.Title
	}
	if t := s.Threads.Threads[st.Chat]; title == "" && t != nil {
		title = t.Chat.Title
	}
	if title == "" {
		title = "A chat"
	}
	name := s.Projects.Opened[st.Project].Name
	if i := slices.IndexFunc(s.Projects.List, func(p app.ProjectItem) bool { return p.ID == st.Project }); name == "" && i >= 0 {
		name = s.Projects.List[i].Name
	}
	what := "approval"
	if st.Waiting.Kind == chat.PartQuestion {
		what = "answer"
	}
	body := st.Waiting.Text
	if name != "" {
		body = name + " · " + body
	}
	n := app.Notification{Project: st.Project, Chat: st.Chat, Title: fmt.Sprintf("%s is waiting for your %s", title, what), Body: body}
	go func() {
		if err := s.system.Notify(background, n); err != nil {
			s.post(func() { s.Error(err) })
		}
	}()
}

// LoadMCP reads the writes from other apps that wait, at the start.
func (s *Stores) LoadMCP() { s.MCP.Load(s.mcpWaiting) }

// mcpWaiting shows a desktop notification for each write from another
// app that starts to wait, unless the window is active (SPEC 8.12, 8.8):
// its card shows over every screen, so an active window shows it.
func (s *Stores) mcpWaiting(fresh []app.MCPApproval) {
	if s.WindowActive() {
		return
	}
	for _, w := range fresh {
		n := app.Notification{Project: w.Project, Title: MCPCardTitle(w) + " is waiting for your approval", Body: w.Card.Ask}
		go func() {
			if err := s.system.Notify(background, n); err != nil {
				s.post(func() { s.Error(err) })
			}
		}()
	}
}

// MCPCardTitle names a waiting write's app, such as "Claude Code".
func MCPCardTitle(w app.MCPApproval) string {
	words := strings.Split(w.Client, "-")
	for i, x := range words {
		if x != "" {
			words[i] = strings.ToUpper(x[:1]) + x[1:]
		}
	}
	return strings.Join(words, " ")
}

// OpenProject opens a project at chat, or else at the chat used last in
// it, this session or before (its layouts say), or its Mother chat. The
// chats' layouts are read first, so the chat opens as it was left. It
// stays put when another project was asked for or the place changed while
// the project was opening.
func (s *Stores) OpenProject(p id.Project, c id.Chat) {
	s.opening++
	seq := s.opening
	from := s.Nav.Current()
	var fromPlace Place
	if from != nil {
		fromPlace = *from
	}
	// What the chat docks may change meanwhile, as its layout is read: only
	// another view, project or chat counts.
	moved := func() bool {
		now := s.Nav.Current()
		if seq != s.opening || (from != nil) != (now != nil) {
			return true
		}
		return from != nil && (now.View != fromPlace.View || now.Project != fromPlace.Project || now.Chat != fromPlace.Chat || now.Section != fromPlace.Section)
	}
	s.Projects.Open(p, func(op app.OpenedProject, err error) {
		if err != nil {
			s.Error(err)
			return
		}
		if moved() {
			return
		}
		s.Links.Keep(p)
		s.loadLayouts(p, func() {
			if moved() {
				return
			}
			if c == "" {
				c = op.Mother
				if i := slices.IndexFunc(s.Nav.MRU, func(m ChatRef) bool { return m.Project == p }); i >= 0 {
					c = s.Nav.MRU[i].Chat
				} else if last, ok := s.lastUsed(p); ok {
					c = last
				}
			}
			s.OpenChat(p, c)
			if _, ok := s.Chats.ByProject[p]; !ok {
				s.report(s.Chats.Load(p))
			}
		})
	})
}

// OpenPipelines opens project p with its Pipelines tab in the right
// sidebar: a pipeline's notification, the rail's schedules and the bottom
// bar's runs go there (P4-11).
func (s *Stores) OpenPipelines(p id.Project) {
	s.Shell.ShowRight(TabPipelines)
	if cur := s.Nav.Current(); cur != nil && cur.Project == p && cur.View == ViewChat {
		return
	}
	s.OpenProject(p, "")
}

// askLogin asks once, as a toast, whether the app starts at login: a
// schedule runs only while the app does. While the window is hidden (a
// start with --background, or closed to the tray) the ask waits until it
// shows (windowShown): it counts as shown only once the user can see it.
// Settings → General keeps the toggle.
func (s *Stores) askLogin() {
	if s.Login.api == nil || s.loginAsk.shown {
		return
	}
	if v := s.Schedules.Visible; v != nil && !v() {
		s.loginAsk.waiting = true
		return
	}
	s.loginAsk.waiting, s.loginAsk.shown = false, true
	s.Toasts = append(s.Toasts, Toast{Text: "Run schedules after a restart?", Sticky: true,
		Detail: "Scheduled pipelines run only while Jenab runs. It can start hidden when you sign in; Settings → General changes this.",
		Action: "Start at login", OnAction: func() { s.Login.Set(true) }})
	s.Login.shown()
}

// windowShown is called on the UI thread while the window shows, every
// BarEvery: an ask that waited shows now.
func (s *Stores) windowShown() {
	if s.loginAsk.waiting {
		s.askLogin()
	}
}

// OpenChat shows a chat, with what it has docked.
func (s *Stores) OpenChat(p id.Project, c id.Chat) {
	s.Nav.Go(s.Nav.chatPlace(ChatRef{p, c}))
	s.Shell.LeftOverlay = false
	s.report(s.Threads.Open(p, c))
}

// NewChat makes a chat in the project and shows it.
func (s *Stores) NewChat(p id.Project) {
	s.Chats.Create(p, func(c id.Chat, err error) {
		if err != nil {
			s.Error(err)
			return
		}
		s.OpenChat(p, c)
	})
}

// OpenMemory opens the settings with a memory section to edit, target
// memory:<scope>/<section>: user memory in Settings, project memory in the
// project's settings (SPEC 3.3).
func (s *Stores) OpenMemory(p id.Project, target string) {
	s.Shell.MemoryFocus = &MemoryFocus{Project: p, Target: target}
	if strings.HasPrefix(target, "memory:user/") {
		s.Nav.Go(Place{View: ViewSettings, Section: "Memory"})
	} else {
		s.Nav.Go(Place{View: ViewProjectSettings, Project: p, Section: "Memory"})
	}
}

// OpenDesktop opens Settings › Desktop, where the macros and recipes are
// (SPEC 8.11).
func (s *Stores) OpenDesktop() {
	s.Nav.Go(Place{View: ViewSettings, Section: "Desktop"})
}

// BackToChats leaves Settings for the chat used last, or the first-run
// screen when there is none.
func (s *Stores) BackToChats() {
	if len(s.Nav.MRU) > 0 {
		m := s.Nav.MRU[0]
		s.OpenChat(m.Project, m.Chat)
		return
	}
	s.Nav.History = NoHistory()
}

// The services have what the stores read.
var (
	_ ProjectsAPI = (*app.ProjectService)(nil)
	_ ChatAPI     = (*app.ChatService)(nil)
	_ SettingsAPI = (*app.SettingsService)(nil)
	_ SystemAPI   = (*app.SystemService)(nil)

	_ HostsAPI      = (*app.ProjectService)(nil)
	_ WorkspaceAPI  = (*app.ProjectService)(nil)
	_ ExportsAPI    = (*app.ProjectService)(nil)
	_ ChatExportAPI = (*app.ChatService)(nil)

	_ LayoutsAPI  = (*app.ChatService)(nil)
	_ PageListAPI = (*app.ConfigService)(nil)
)
