package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/amir-saatchi/jenab/internal/agent"
	"github.com/amir-saatchi/jenab/internal/app"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/store"
	"github.com/amir-saatchi/jenab/internal/view"
	"github.com/amir-saatchi/jenab/internal/viewrun"
	"github.com/amir-saatchi/jenab/internal/viewwrite"
)

// The page screen's store (P3-09, SPEC 5.9): the pages open next to the
// chats, their filter values and their blocks' results. It is plain Go,
// touched on the UI thread only; the services answer from other
// goroutines and post back.

// ViewsAPI runs a page's blocks in the background; *app.ViewService has
// it. A Start under a key stops the run before it under that key, so its
// blocks that hadn't answered never do.
type ViewsAPI interface {
	Start(key string, p id.Project, pid string, req viewrun.PageRequest, out func(viewrun.Answer), done func(error))
	Stop(key string)
}

// PageConfigAPI reads a saved page; *app.ConfigService has it.
type PageConfigAPI interface {
	Read(ctx context.Context, p id.Project, kind store.ConfigKind, cid string) (store.Config, error)
}

// FormsAPI is what a page writes through: its forms, its tables' row
// actions and their Undo; *app.FormService has it.
type FormsAPI interface {
	Open(ctx context.Context, p id.Project, fid string, key any) (viewwrite.Form, error)
	Submit(ctx context.Context, p id.Project, fid string, key any, values map[string]viewwrite.Value) (viewwrite.Submitted, error)
	Upload(ctx context.Context, p id.Project, fid, field, path string, progress func(float64)) (app.FormUpload, error)
	RowAction(ctx context.Context, p id.Project, vid string, action int, keys []any, confirmed bool) (viewwrite.Acted, error)
	Undo(ctx context.Context, p id.Project, change id.Change) error
}

// NoPipelines is what a run_pipeline button says until pipelines run
// (Phase 4); validation refuses one until then, so it shows only on a
// page saved by hand.
const NoPipelines = "Pipelines can't run yet."

// NotRun is what a block shows that has no answer when its run failed as
// a whole: the page says why (OpenPage.RunErr).
const NotRun = "The page didn't run."

// PageChanged is what a confirmed row action says when its block changed
// while the question was open: it does nothing then.
const PageChanged = "The page changed; nothing was done."

// OpenPage is a page open next to a chat.
type OpenPage struct {
	Ref ChatRef
	ID  string
	// Filters are its filter values as a JSON object, or "" for the
	// defaults: those it was opened with, then those the user set, as the
	// chat's dock has them. Show compares them to see a new open.
	Filters string
	// Page is the page as last read; nil while it is read the first time,
	// or when it can't be.
	Page     *view.Page
	Revision int
	Reading  bool   // the page's config is being read
	Err      string // why the page can't be read, in place of its rows
	// RunErr is why the last run failed as a whole (the database locked,
	// say): the screen shows it over the blocks, with Refresh. A new run
	// clears it, and so does an answer.
	RunErr string
	// Bound are the page's filters as the last run bound them, with
	// their options; Values the values the user gave them, by parameter.
	Bound  []viewrun.Filter
	Values viewrun.Values
	// Blocks are the page's data blocks, by place (viewrun.Places).
	Blocks map[string]*PageBlock
	// Dialog is the form open over the page, from open_form or a row
	// action; nil for none.
	Dialog *PageForm
	// Ask is a question to answer before an action runs; nil for none.
	Ask *PageAsk

	run  int // counts the runs; answers of an older one are dropped
	read int // counts the reads of the page's config
	// tell is what the chat's agent is to be told once a run bound the
	// filters: the user opened the page, or changed its filters (5.9).
	tell tellKind
}

// tellKind is a page notice waiting for the filters' values.
type tellKind int

const (
	tellNone tellKind = iota
	tellOpen
	tellChanged
)

// PageBlock is one data block of an open page.
type PageBlock struct {
	Place, View string
	// Loading: the block has no answer yet; the screen shows a spinner.
	// Refreshing: it is running again, and its last answer stays shown.
	Loading, Refreshing bool
	Block               *viewrun.Block // the last answer
	// Values are the block's own filters' values, by parameter, and Table
	// its sort and page.
	Values viewrun.Values
	Table  viewrun.TableRequest
	// Form is a form block's form, loaded after its first answer.
	Form *PageForm
	// Cleared counts the writes of its row actions, so the screen clears
	// the rows chosen when it changes.
	Cleared int
	// Acting while a row action of the block is on its way: another does
	// nothing until it answers.
	Acting bool
	// written are the tables written while the block's first run was on
	// its way: that run may have read before the write, and what it reads
	// is known only from its answer, so ended runs it again if it reads
	// one of them (tablesWritten).
	written []string
}

// PageForm is a form on a page: a form block's, or the dialog's.
type PageForm struct {
	View  string // the form view's ID
	Key   any    // the row an update form edits; nil for an insert
	Place string // the form block's place; "" for the dialog
	// Form is the form as Open gave it; Loading while it is read, and Err
	// why it can't be.
	Form    viewwrite.Form
	Loading bool
	Err     string
	// Values are what the fields show now, as the screen fills the form
	// with them; Fill counts the times they were set from here, so the
	// screen refills the form when it changes.
	Values map[string]viewwrite.Value
	Fill   int
	// Busy while a submit is on its way; Errors, Problem and Missing are
	// what the last one found.
	Busy    bool
	Errors  map[string]string
	Problem string
	Missing bool
}

// PageAsk is the question an action with confirm asks first.
type PageAsk struct {
	Title, Text, Yes string
	yes              func()
}

// OpenPages is every page open next to a chat (SPEC 5.9).
type OpenPages struct {
	Open map[ChatRef]*OpenPage
	// Registry parses the pages; view.Default when nil.
	Registry *view.Registry

	views   ViewsAPI
	configs PageConfigAPI
	forms   FormsAPI
	post    Post
	// toast shows a toast, and openPage docks a page in a chat: the
	// Stores' own.
	toast    func(Toast)
	openPage func(ref ChatRef, page string)
	// docked tells whether a chat still docks the page; nil for every
	// page. The Stores' reads the Shell. Changed closes the pages it
	// doesn't, should one stay open; a write to the tables runs nothing
	// for them.
	docked func(ref ChatRef, page string) bool

	// tables are the tables written in each project since the run they
	// will cause, while it waits TablesDelay (TablesChanged); "*" stands
	// for every table.
	tables map[id.Project][]string
	// TablesDelay is how long a page waits after a write to its project's
	// tables before it runs again, so a burst of writes, such as an insert
	// sent in chunks, runs it once; 0 is tablesDelay.
	TablesDelay time.Duration

	// Told gets what to tell a chat's agent of its page: the user opened
	// it, or changed its filters, with the values they bound (SPEC 5.9);
	// nil tells nothing. tells are the opens the user asked for, by chat,
	// that Show starts with a notice.
	Told  func(ref ChatRef, v agent.PageView)
	tells map[ChatRef]string
	// Filtered gets a page's filter values as a JSON object after the
	// user changed one, so the chat's layout keeps them (P3-10); Gone is
	// asked about a page that isn't there as it is read, and closes it
	// when it returns true. The Stores set them; nil for none.
	Filtered func(ref ChatRef, page, filters string)
	Gone     func(ref ChatRef, page string) bool
	// Closed is told a page closed next to the chat, so a notice of it
	// still waiting goes (P3-10 review); nil for none.
	Closed func(ref ChatRef)
}

// Tell makes the next Show of page next to ref tell the chat's agent the
// user opened it (SPEC 5.9).
func (s *OpenPages) Tell(ref ChatRef, page string) {
	if s.tells == nil {
		s.tells = map[ChatRef]string{}
	}
	s.tells[ref] = page
}

// told tells the chat's agent what p.tell says, with the values the
// filters bound, the user's own in place of what a run bound before. With
// no values bound, as when the first run failed, they are the user's or
// the page's defaults.
func (s *OpenPages) told(p *OpenPage, own bool) {
	if p.tell == tellNone {
		return
	}
	v := agent.PageView{Page: p.ID, Changed: p.tell == tellChanged}
	add := func(param string, val any) {
		if x, ok := p.Values[param]; own && ok {
			val = x
		}
		v.Filters = append(v.Filters, agent.PageFilter{Param: param, Value: val})
	}
	switch {
	case len(p.Bound) > 0:
		for _, f := range p.Bound {
			add(f.Param, f.Value)
		}
	case p.Page != nil:
		// No run bound them: the page's filters with their defaults.
		for _, f := range p.Page.Filters {
			add(f.Param, f.Default)
		}
	}
	p.tell = tellNone
	if s.Told != nil {
		s.Told(p.Ref, v)
	}
}

// TellNow tells the chat's agent of its page now, if a notice waits for
// the page's run, with the values known: the user sends a message, and the
// notice goes with it (5.9).
func (s *OpenPages) TellNow(ref ChatRef) {
	if p := s.Open[ref]; p != nil {
		s.told(p, true)
	}
}

// NewOpenPages makes the store. Without views it runs nothing, and every
// page says why.
func NewOpenPages(views ViewsAPI, configs PageConfigAPI, forms FormsAPI, post Post, toast func(Toast), openPage func(ChatRef, string)) *OpenPages {
	if toast == nil {
		toast = func(Toast) {}
	}
	if openPage == nil {
		openPage = func(ChatRef, string) {}
	}
	return &OpenPages{Open: map[ChatRef]*OpenPage{}, views: views, configs: configs, forms: forms, post: post, toast: toast, openPage: openPage}
}

// gone reports an error for a config that isn't there.
func gone(err error) bool { return isNotFound(err) || errors.Is(err, store.ErrNotFound) }

func runKey(ref ChatRef) string { return string(ref.Project) + "/" + string(ref.Chat) }

// shown reports whether the page p is open and docked next to its chat.
func (s *OpenPages) shown(p *OpenPage) bool {
	return s.Open[p.Ref] == p && (s.docked == nil || s.docked(p.Ref, p.ID))
}

func (s *OpenPages) registry() *view.Registry {
	if s.Registry != nil {
		return s.Registry
	}
	return view.Default
}

// Show makes the page pid, opened with filters (a JSON object of filter
// values, or ""), the one open next to the chat ref, and reads it when it
// wasn't. The screen calls it as it draws what is docked; it does nothing
// when the page is open already.
func (s *OpenPages) Show(ref ChatRef, pid, filters string) *OpenPage {
	if p := s.Open[ref]; p != nil && p.ID == pid && p.Filters == filters {
		return p
	}
	s.Close(ref)
	p := &OpenPage{Ref: ref, ID: pid, Filters: filters, Values: viewrun.Values{}, Blocks: map[string]*PageBlock{}}
	if t, ok := s.tells[ref]; ok {
		delete(s.tells, ref)
		if t == pid {
			p.tell = tellOpen
		}
	}
	if filters != "" {
		if err := json.Unmarshal([]byte(filters), &p.Values); err != nil || p.Values == nil {
			p.Values = viewrun.Values{}
		}
	}
	s.Open[ref] = p
	s.load(p)
	return p
}

// Close closes the page next to ref, and stops its run.
func (s *OpenPages) Close(ref ChatRef) {
	if _, ok := s.Open[ref]; !ok {
		return
	}
	delete(s.Open, ref)
	if s.views != nil {
		s.views.Stop(runKey(ref))
	}
	if s.Closed != nil {
		s.Closed(ref)
	}
}

// Forget drops what the chat's agent was still to be told of its page:
// the chat was archived (P3-10 review).
func (s *OpenPages) Forget(ref ChatRef) {
	delete(s.tells, ref)
	if p := s.Open[ref]; p != nil {
		p.tell = tellNone
	}
}

// Keep closes the pages no longer docked: those open next to a chat that
// docks no page, or another one. An open still to tell for a page
// no longer docked goes too, so a later restore isn't told as the user's.
func (s *OpenPages) Keep(docked map[ChatRef]Docked) {
	for ref, page := range s.tells {
		if d, ok := docked[ref]; !ok || d.Kind != "page" || d.Key != page {
			delete(s.tells, ref)
		}
	}
	for ref, p := range s.Open {
		if d, ok := docked[ref]; !ok || d.Kind != "page" || d.Key != p.ID {
			s.Close(ref)
		}
	}
}

// load reads the page's config, and runs it.
func (s *OpenPages) load(p *OpenPage) {
	if s.configs == nil || s.views == nil {
		p.Err = "Pages can't be shown here."
		return
	}
	p.read++
	read := p.read
	p.Reading = true
	ref, pid := p.Ref, p.ID
	go func() {
		c, err := s.configs.Read(background, ref.Project, store.KindPage, pid)
		s.post(func() {
			if s.Open[ref] != p || p.read != read {
				return
			}
			p.Reading = false
			var page *view.Page
			if err == nil {
				page, err = view.ParsePage(s.registry(), []byte(c.YAML))
				if err != nil {
					err = fmt.Errorf("The page %s can't be read: %v.", pid, err)
				}
			}
			switch {
			case gone(err) && s.Gone != nil && s.Gone(ref, pid):
				s.Close(ref)
				return
			case gone(err):
				p.Err = fmt.Sprintf("There is no page %s.", pid)
				return
			case err != nil:
				p.Err = errorText(err)
				return
			}
			p.Err, p.Page, p.Revision = "", page, c.Revision
			s.place(p)
			s.run(p, nil)
		})
	}()
}

// place sets the page's blocks from its rows: a block at a place that
// shows the same view as before keeps its answer, its filters and its
// form, and runs again; the others load.
func (s *OpenPages) place(p *OpenPage) {
	blocks := map[string]*PageBlock{}
	for _, pv := range viewrun.Places(p.Page) {
		if b := p.Blocks[pv.Place]; b != nil && b.View == pv.View {
			blocks[pv.Place] = b
			continue
		}
		blocks[pv.Place] = &PageBlock{Place: pv.Place, View: pv.View, Loading: true, Values: viewrun.Values{}}
	}
	p.Blocks = blocks
}

// waiting are the places of the blocks with no answer of the latest run,
// which a new run must run again, as it stops the one before.
func (p *OpenPage) waiting() []string {
	var out []string
	for place, b := range p.Blocks {
		if b.Loading || b.Refreshing {
			out = append(out, place)
		}
	}
	return out
}

// run runs the page's blocks: those at only and those still waiting, or
// all of them when only is nil.
func (s *OpenPages) run(p *OpenPage, only []string) {
	if p.Page == nil {
		return
	}
	req := viewrun.PageRequest{Values: maps.Clone(p.Values), Blocks: map[string]viewrun.ViewRequest{}}
	if only != nil {
		req.Only = append(slices.Clone(only), p.waiting()...)
		slices.Sort(req.Only)
		req.Only = slices.Compact(req.Only)
	}
	for place, b := range p.Blocks {
		req.Blocks[place] = viewrun.ViewRequest{Values: maps.Clone(b.Values), Table: b.Table}
		if only == nil || slices.Contains(req.Only, place) {
			if b.Block == nil {
				b.Loading = true
			} else {
				b.Refreshing = true
			}
		}
	}
	p.run++
	p.RunErr = ""
	run, ref := p.run, p.Ref
	s.views.Start(runKey(ref), ref.Project, p.ID, req, func(a viewrun.Answer) {
		s.post(func() { s.answer(p, run, a) })
	}, func(err error) {
		s.post(func() { s.ended(p, run, err) })
	})
}

// current reports whether p is still open and run is its latest run.
func (s *OpenPages) current(p *OpenPage, run int) bool {
	return s.Open[p.Ref] == p && p.run == run
}

func (s *OpenPages) answer(p *OpenPage, run int, a viewrun.Answer) {
	if !s.current(p, run) {
		return
	}
	if a.Block == nil {
		p.Bound = a.Filters
		s.told(p, false)
		return
	}
	// A block that isn't there, or shows another view, is of the page as
	// the run read it, which changed since: the run after the read answers.
	b := p.Blocks[a.Block.Place]
	if b == nil || a.Block.View != b.View {
		return
	}
	p.RunErr = ""
	b.Block, b.Loading, b.Refreshing = a.Block, false, false
	if a.Block.Type == "form" && a.Block.Error == "" && b.Form == nil {
		b.Form = &PageForm{View: b.View, Place: b.Place}
		s.openForm(p, b.Form)
	}
}

// ended is the end of a run: a page gone says so in place of its rows; a
// run that failed otherwise says why over the blocks (RunErr), which keep
// what they showed. The blocks that never answered stop loading.
func (s *OpenPages) ended(p *OpenPage, run int, err error) {
	if !s.current(p, run) || errors.Is(err, context.Canceled) {
		return
	}
	// A run that ended without binding the filters, as when it failed,
	// still tells, with the values known.
	s.told(p, true)
	if err != nil {
		if gone(err) {
			p.Err = fmt.Sprintf("There is no page %s.", p.ID)
		} else {
			p.RunErr = errorText(err)
		}
	}
	for _, b := range p.Blocks {
		if b.Loading || b.Refreshing {
			b.Loading, b.Refreshing = false, false
			if b.Block == nil && err != nil {
				// Why shows once, over the blocks.
				b.Block = &viewrun.Block{Place: b.Place, View: b.View, Error: NotRun}
			}
		}
	}
	// The blocks whose first run may have read before a write to a table
	// they read, or that failed, run again (tablesWritten).
	var again []string
	for place, b := range p.Blocks {
		written := b.written
		b.written = nil
		// One that failed may have read a table as it was just before the
		// write, such as one made or changed then: its Reads may be empty.
		if err == nil && len(written) > 0 && b.Block != nil && b.Block.Type != "form" && (b.Block.Error != "" || readsAny(b.Block.Reads, written)) {
			again = append(again, place)
		}
	}
	if len(again) > 0 && s.shown(p) {
		slices.Sort(again)
		s.run(p, again)
	}
}

// SetFilter gives the page filter param a value, and runs again only the
// blocks whose queries bind it, their tables from the first page, as
// SetBlockFilter does: fewer rows may not reach the page shown (P3-12).
func (s *OpenPages) SetFilter(ref ChatRef, param string, value any) {
	p := s.Open[ref]
	if p == nil || p.Page == nil {
		return
	}
	p.Values[param] = value
	// The chat's layout keeps the values, and Show sees the page it has.
	if b, err := json.Marshal(p.Values); err == nil {
		p.Filters = string(b)
		if s.Filtered != nil {
			s.Filtered(ref, p.ID, p.Filters)
		}
	}
	if p.tell == tellNone {
		p.tell = tellChanged
	}
	only := []string{}
	for place, b := range p.Blocks {
		if b.Block != nil && slices.Contains(b.Block.Params, param) {
			only = append(only, place)
			b.Table.Page = 0
		}
	}
	// None binds it and none waits: a run would only stop the one on its
	// way, so the agent is told now.
	if len(only) == 0 && len(p.waiting()) == 0 {
		s.told(p, true)
		return
	}
	s.run(p, only)
}

// SetBlockFilter gives a block's own filter param a value, and runs that
// block again.
func (s *OpenPages) SetBlockFilter(ref ChatRef, place, param string, value any) {
	p := s.Open[ref]
	if p == nil || p.Blocks[place] == nil {
		return
	}
	b := p.Blocks[place]
	b.Values[param] = value
	b.Table.Page = 0 // a new filter starts at the first page
	s.run(p, []string{place})
}

// SetTable sets a table block's sort and page, and runs it again.
func (s *OpenPages) SetTable(ref ChatRef, place string, t viewrun.TableRequest) {
	p := s.Open[ref]
	if p == nil || p.Blocks[place] == nil {
		return
	}
	p.Blocks[place].Table = t
	s.run(p, []string{place})
}

// Refresh runs every block of the page again.
func (s *OpenPages) Refresh(ref ChatRef) {
	if p := s.Open[ref]; p != nil {
		s.run(p, nil)
	}
}

// Changed applies a change to the project's configs (app.EventConfigs): an
// open page that was saved is read again; one that was deleted closes;
// the blocks whose views changed or were deleted run again, and a deleted
// view's block says it is gone. A page no chat docks any more closes
// instead of running.
func (s *OpenPages) Changed(c project.ConfigsChanged) {
	for _, ref := range slices.SortedFunc(maps.Keys(s.Open), compareRefs) {
		p := s.Open[ref]
		if ref.Project != c.Project {
			continue
		}
		if !s.shown(p) {
			s.Close(ref)
			continue
		}
		var views []string
		reread := false
		for _, ch := range c.Changes {
			switch {
			case ch.Kind == store.KindPage && ch.ID == p.ID && ch.Op == "delete":
				s.Close(ref)
			case ch.Kind == store.KindPage && ch.ID == p.ID:
				reread = true
			case ch.Kind == store.KindView:
				views = append(views, ch.ID)
			}
		}
		if s.Open[ref] != p {
			continue
		}
		if reread {
			s.load(p)
			continue
		}
		var only []string
		for place, b := range p.Blocks {
			if slices.Contains(views, b.View) {
				only = append(only, place)
				b.Form = nil // read again on its answer
			}
		}
		if p.Dialog != nil && slices.Contains(views, p.Dialog.View) {
			s.openForm(p, p.Dialog)
		}
		if len(only) > 0 {
			s.run(p, only)
		}
	}
}

func compareRefs(a, b ChatRef) int {
	if a.Project != b.Project {
		if a.Project < b.Project {
			return -1
		}
		return 1
	}
	switch {
	case a.Chat < b.Chat:
		return -1
	case a.Chat > b.Chat:
		return 1
	}
	return 0
}

// tablesDelay is TablesDelay's default.
const tablesDelay = 250 * time.Millisecond

// TablesChanged applies a write to the project's tables by anyone (the
// agent, a form, another app over MCP), an undo or a migration
// (app.EventTables, SPEC 8.12). After TablesDelay, the project's open
// pages run again the blocks whose queries name a table written meanwhile,
// and those that failed; the writes in that time run them once. A form's
// own write also runs its page at once, as before (written).
func (s *OpenPages) TablesChanged(c project.TablesChanged) {
	if s.tables == nil {
		s.tables = map[id.Project][]string{}
	}
	pending, waiting := s.tables[c.Project]
	tables := c.Tables
	if len(tables) == 0 {
		tables = []string{"*"} // which ones isn't known
	}
	for _, t := range tables {
		if t = strings.ToLower(t); !slices.Contains(pending, t) {
			pending = append(pending, t)
		}
	}
	s.tables[c.Project] = pending
	if waiting {
		return
	}
	d := s.TablesDelay
	if d <= 0 {
		d = tablesDelay
	}
	time.AfterFunc(d, func() { s.post(func() { s.tablesWritten(c.Project) }) })
}

// tablesWritten runs the blocks of the project's open pages that read the
// tables written since TablesChanged started waiting.
func (s *OpenPages) tablesWritten(pr id.Project) {
	tables := s.tables[pr]
	delete(s.tables, pr)
	for _, ref := range slices.SortedFunc(maps.Keys(s.Open), compareRefs) {
		p := s.Open[ref]
		if ref.Project != pr || !s.shown(p) || p.Page == nil {
			continue
		}
		var only []string
		for place, b := range p.Blocks {
			if b.Block == nil {
				// Its first run is on its way, and may have read before the
				// write: ended runs it again if it reads a table written.
				for _, t := range tables {
					if !slices.Contains(b.written, t) {
						b.written = append(b.written, t)
					}
				}
				continue
			}
			// A form keeps what is typed.
			if b.Block.Type == "form" {
				continue
			}
			if b.Block.Error != "" || readsAny(b.Block.Reads, tables) {
				only = append(only, place)
			}
		}
		if len(only) > 0 {
			s.run(p, only)
		}
	}
}

// readsAny reports whether a block that reads names reads one of tables.
func readsAny(names, tables []string) bool {
	for _, t := range tables {
		if t == "*" || slices.Contains(names, t) {
			return true
		}
	}
	return false
}

// written runs the data blocks of the project's open pages again after a
// write to a table from one of them, so they show it. Form blocks keep
// what is typed. A page no chat docks any more runs nothing.
func (s *OpenPages) written(pr id.Project) {
	for _, ref := range slices.SortedFunc(maps.Keys(s.Open), compareRefs) {
		p := s.Open[ref]
		if ref.Project != pr || !s.shown(p) || p.Page == nil {
			continue
		}
		only := []string{}
		for place, b := range p.Blocks {
			if b.Block == nil || b.Block.Type != "form" {
				only = append(only, place)
			}
		}
		s.run(p, only)
	}
}

// Action runs a page action, from the header or a button block: it opens
// a page or a form, or says pipelines can't run yet. One with confirm asks
// first.
func (s *OpenPages) Action(ref ChatRef, a view.Action) {
	p := s.Open[ref]
	if p == nil {
		return
	}
	do := func() {
		switch {
		case a.OpenPage != "":
			s.openPage(ref, a.OpenPage)
		case a.OpenForm != "":
			p.Dialog = &PageForm{View: a.OpenForm}
			s.openForm(p, p.Dialog)
		case a.RunPipeline != "":
			s.toast(Toast{Text: NoPipelines, Warning: true})
		}
	}
	if !a.Confirm {
		do()
		return
	}
	title := a.Label + "?"
	if a.RunPipeline != "" {
		title = "Run " + a.RunPipeline + "?"
	}
	p.Ask = &PageAsk{Title: title, Yes: a.Label, yes: do}
}

// Answer answers the page's question: yes runs the action asked about.
func (s *OpenPages) Answer(ref ChatRef, yes bool) {
	p := s.Open[ref]
	if p == nil || p.Ask == nil {
		return
	}
	ask := p.Ask
	p.Ask = nil
	if yes && ask.yes != nil {
		ask.yes()
	}
}

// RowAction runs the row action index of the table block at place on the
// rows with keys (viewrun.Table.Keys of the rows chosen).
func (s *OpenPages) RowAction(ref ChatRef, place string, index int, keys []any) {
	p := s.Open[ref]
	if p == nil || p.Blocks[place] == nil || s.forms == nil {
		return
	}
	b := p.Blocks[place]
	s.rowAction(p, b, index, keys, false)
}

// rowAction runs it on the block b. While one of b's is on its way (a
// second click, say), it does nothing.
func (s *OpenPages) rowAction(p *OpenPage, b *PageBlock, index int, keys []any, confirmed bool) {
	if b.Acting {
		return
	}
	b.Acting = true
	ref, vid, place := p.Ref, b.View, b.Place
	go func() {
		a, err := s.forms.RowAction(background, ref.Project, vid, index, keys, confirmed)
		s.post(func() {
			b.Acting = false
			if s.Open[ref] != p {
				return
			}
			switch {
			case err != nil:
				s.toast(Toast{Text: errorText(err), Error: true})
			case a.Confirm != "":
				label := "Yes"
				if b.Block != nil && b.Block.Table != nil {
					label = "Confirm"
				}
				p.Ask = &PageAsk{Title: a.Confirm, Yes: label, yes: func() { s.confirmedRow(p, place, vid, index, keys) }}
			case a.OpenForm != "":
				p.Dialog = &PageForm{View: a.OpenForm, Key: a.Key}
				s.openForm(p, p.Dialog)
			case a.OpenPage != "":
				s.openPage(ref, a.OpenPage)
			case a.Problem != "":
				s.toast(Toast{Text: a.Problem, Warning: true})
			default:
				b.Cleared++
				s.done(ref.Project, a.Notice, a.Change)
				if a.Table != "" {
					s.written(ref.Project)
				}
			}
		})
	}()
}

// confirmedRow runs a row action the user confirmed on the block now at
// place. When the page closed, or the block is gone or shows another view
// (the page or a view was saved while the question was open), the rows
// and the action asked about may not be its: it does nothing, and says so.
func (s *OpenPages) confirmedRow(p *OpenPage, place, vid string, index int, keys []any) {
	b := p.Blocks[place]
	if s.Open[p.Ref] != p || b == nil || b.View != vid {
		s.toast(Toast{Text: PageChanged, Warning: true})
		return
	}
	s.rowAction(p, b, index, keys, true)
}

// done shows a write's notice, with Undo when it has a change.
func (s *OpenPages) done(pr id.Project, notice string, change id.Change) {
	if notice == "" {
		return
	}
	t := Toast{Text: notice}
	if change != "" {
		t.Action = "Undo"
		t.OnAction = func() { s.undo(pr, change) }
	}
	s.toast(t)
}

func (s *OpenPages) undo(pr id.Project, change id.Change) {
	go func() {
		err := s.forms.Undo(background, pr, change)
		s.post(func() {
			if err != nil {
				s.toast(Toast{Text: errorText(err), Error: true})
				return
			}
			s.toast(Toast{Text: "Undone."})
			s.written(pr)
		})
	}()
}

// openForm reads the form f shows.
func (s *OpenPages) openForm(p *OpenPage, f *PageForm) {
	if s.forms == nil {
		f.Err = "Forms can't be shown here."
		return
	}
	f.Loading, f.Err = true, ""
	ref, vid, key := p.Ref, f.View, f.Key
	go func() {
		form, err := s.forms.Open(background, ref.Project, vid, key)
		s.post(func() {
			f.Loading = false
			if err != nil {
				f.Err = errorText(err)
				return
			}
			f.Form, f.Err, f.Missing = form, form.Error, form.Missing
			f.fill(form.Values)
		})
	}()
}

func (f *PageForm) fill(values map[string]viewwrite.Value) {
	f.Values = maps.Clone(values)
	if f.Values == nil {
		f.Values = map[string]viewwrite.Value{}
	}
	f.Fill++
}

// form is the form at place, or the dialog's for "".
func (s *OpenPages) form(ref ChatRef, place string) (*OpenPage, *PageForm) {
	p := s.Open[ref]
	if p == nil {
		return nil, nil
	}
	if place == "" {
		return p, p.Dialog
	}
	if b := p.Blocks[place]; b != nil {
		return p, b.Form
	}
	return p, nil
}

// CloseDialog closes the form open over the page.
func (s *OpenPages) CloseDialog(ref ChatRef) {
	if p := s.Open[ref]; p != nil {
		p.Dialog = nil
	}
}

// Submit sends the values of the form at place ("" for the dialog). On a
// write it shows the notice with Undo, an insert form empties again to
// its defaults, the dialog closes, and the project's pages show the new
// data.
func (s *OpenPages) Submit(ref ChatRef, place string, values map[string]viewwrite.Value) {
	p, f := s.form(ref, place)
	if f == nil || f.Busy || s.forms == nil {
		return
	}
	f.Busy, f.Values = true, maps.Clone(values)
	vid, key := f.View, f.Key
	go func() {
		sub, err := s.forms.Submit(background, ref.Project, vid, key, values)
		s.post(func() {
			f.Busy = false
			if err != nil {
				f.Problem, f.Errors = errorText(err), nil
				return
			}
			f.Errors, f.Problem, f.Missing = sub.Errors, sub.Problem, sub.Missing
			if len(sub.Removed) > 0 {
				left := maps.Clone(f.Values)
				for _, field := range sub.Removed {
					// Back to the row's own file, if it had one: saving again
					// must not take that away.
					if own, ok := f.Form.Values[field]; ok {
						left[field] = own
					} else {
						delete(left, field)
					}
				}
				f.fill(left)
			}
			if !sub.OK() {
				return
			}
			s.done(ref.Project, sub.Notice, sub.Change)
			switch {
			case place == "" && p.Dialog == f:
				p.Dialog = nil
			case f.Key == nil:
				f.fill(f.Form.Values) // an insert form starts again
			}
			if sub.Table != "" {
				s.written(ref.Project)
			}
		})
	}()
}

// Upload stores the file at path for the file field of the form at place
// ("" for the dialog), as the kit's FormSpec.Upload: progress and done
// are called on the UI thread.
func (s *OpenPages) Upload(ref ChatRef, place, field, path string, progress func(float64), done func(key string, err error)) {
	_, f := s.form(ref, place)
	if f == nil || s.forms == nil {
		done("", errors.New("This form is closed."))
		return
	}
	vid := f.View
	go func() {
		up, err := s.forms.Upload(background, ref.Project, vid, field, path, func(x float64) {
			s.post(func() { progress(x) })
		})
		s.post(func() { done(up.Key, err) })
	}()
}

// The services have what the page store reads.
var (
	_ ViewsAPI      = (*app.ViewService)(nil)
	_ PageConfigAPI = (*app.ConfigService)(nil)
	_ FormsAPI      = (*app.FormService)(nil)
)
