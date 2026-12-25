package tool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/store"
	"github.com/amir-saatchi/jenab/internal/view"
	"github.com/amir-saatchi/jenab/internal/web"
	"go.yaml.in/yaml/v4"
)

// The config tools (SPEC 8.1, P3-03, P4-02): save_view, save_page,
// save_pipeline, validate, read_config, open_page and delete_config. A
// save validates first (10) and saves only a config without errors; the
// result has every issue, so the model can fix them all in one try. They
// are in block 1 with the data tools, as views and pipelines (Areas).

// RepairAttempts is how many more saves of one config a turn may try
// after the first failed (SPEC 10): the fifth failure in a row tells the
// model to stop and show the user the remaining errors, and a sixth save
// is refused without being checked.
const RepairAttempts = 4

const saveViewDescription = `Save a view: a table, chart, stat or form that pages show. Pass the whole view as YAML in config; its id names it, and saving an id that exists replaces that view. The view is validated first and saved only when it has no errors; the result lists every error with its line, so fix them all and save again. The user is asked to allow new hosts that a form writes out for its pipeline's URLs. To change a view you read, pass the revision read_config showed. Load the config-guide skill before your first view or page.`

const savePageDescription = `Save a page: rows of views, headings, text, filters and buttons the user opens from the sidebar. Pass the whole page as YAML in config; its id names it, and saving an id that exists replaces that page. Every view a page shows must be saved first. The page is validated first and saved only when it has no errors; the result lists every error with its line. To change a page you read, pass the revision read_config showed.`

const savePipelineDescription = `Save a pipeline: steps from the step catalog that fetch, transform, store and notify, run on a schedule or by hand. Pass the whole pipeline as YAML in config; its id names it, and saving an id that exists replaces that pipeline. The pipeline is validated first and saved only when it has no errors; the result lists every error with its line, and the hosts its steps call. The user is asked to allow new hosts before the save. To change a pipeline you read, pass the revision read_config showed. Load the pipelines skill before your first pipeline, and try each new one with dry_run before you save it.`

// validate has no repair limit of its own: it changes nothing, and the
// request cap bounds it: llm.turn_max_requests a turn (25 by default) and
// subMaxRequests (15) a subagent run, in internal/agent.
const validateDescription = `Check a view, a page or a pipeline without saving it: the same checks as save_view, save_page and save_pipeline, with every error and warning and its line.`

const readConfigDescription = `Read a saved view, page or pipeline by its id: its YAML as stored, with its revision. Read one before you change it, then save the whole changed config.`

const openPageDescription = `Open a saved page for the user, with filter values if you give them (filters: the page's filter params and their values). It opens next to this chat when the user has this chat in front; otherwise the chat shows a chip with Open. The result says which.`

const deleteConfigDescription = `Delete a saved view, page or pipeline by its id. Only when the user asked to remove it: taking a view off a page doesn't need a delete. A view still on a page, or opened by a page's button or a table's row action, is not deleted, nor is a pipeline a form, button or action runs; the result names what uses it. Undo turn brings it back.`

type configArgs struct {
	Config   string `json:"config"`
	Revision int    `json:"revision"`
}

// validateArgs are validate's: a config, nothing to compare.
type validateArgs struct {
	Config string `json:"config"`
}

type idArgs struct {
	ID string `json:"id"`
}

type openPageArgs struct {
	ID      string         `json:"id"`
	Filters map[string]any `json:"filters"`
}

var configSchema = json.RawMessage(`{
	"type": "object",
	"properties": {
		"config": {"type": "string", "description": "the whole config as YAML"},
		"revision": {"type": "integer", "description": "the revision read_config showed; leave out for a new config"}
	},
	"required": ["config"],
	"additionalProperties": false
}`)

var validateSchema = json.RawMessage(`{
	"type": "object",
	"properties": {
		"config": {"type": "string", "description": "the whole config as YAML"}
	},
	"required": ["config"],
	"additionalProperties": false
}`)

var idSchema = json.RawMessage(`{
	"type": "object",
	"properties": {
		"id": {"type": "string", "description": "the view's, page's or pipeline's id, as the project card lists it"}
	},
	"required": ["id"],
	"additionalProperties": false
}`)

// ConfigTools are the config tools. The saves share the turn's repair
// counts. save_pipeline is offered without tables too: a pipeline may
// only fetch and notify. validate, read_config and delete_config come
// with tables or with a saved config, so a project with only a pipeline
// has them.
func ConfigTools() []Tool {
	r := &repairs{turns: map[repairKey]*turnRepairs{}}
	spec := func(name, desc string, schema json.RawMessage, e Effects) Spec {
		return Spec{Name: name, Description: desc, Schema: schema, Effects: e, Areas: Views, When: WhenTables}
	}
	withConfigs := func(s Spec) Spec {
		s.When |= WhenConfigs
		return s
	}
	return []Tool{
		newHostSave(r, store.KindView, spec("save_view", saveViewDescription, configSchema, WritesDB)),
		Func(spec("save_page", savePageDescription, configSchema, WritesDB), func(ctx context.Context, env *Env, a configArgs) (Result, error) {
			return r.save(ctx, env, "save_page", store.KindPage, a)
		}),
		newHostSave(r, store.KindPipeline, Spec{Name: "save_pipeline", Description: savePipelineDescription, Schema: configSchema, Effects: WritesDB, Areas: Pipelines}),
		Func(withConfigs(spec("validate", validateDescription, validateSchema, ReadsDB)), runValidate),
		Func(withConfigs(spec("read_config", readConfigDescription, idSchema, ReadsDB)), runReadConfig),
		Func(spec("open_page", openPageDescription, json.RawMessage(`{
			"type": "object",
			"properties": {
				"id": {"type": "string", "description": "the page's id"},
				"filters": {"type": "object", "description": "filter values by param, such as {\"from_date\": \"2026-01-01\"}; leave out for the page's defaults"}
			},
			"required": ["id"],
			"additionalProperties": false
		}`), ReadsDB), runOpenPage),
		Func(withConfigs(spec("delete_config", deleteConfigDescription, idSchema, WritesDB)), runDeleteConfig),
	}
}

// validator is the project's, as the card's broken marks use it.
func validator(env *Env) *view.Validator { return view.ForProject(env.Project.DB) }

// repairs counts each turn's failed saves of each config (SPEC 10).
type repairs struct {
	mu    sync.Mutex
	turns map[repairKey]*turnRepairs
}

type repairKey struct {
	chat id.Chat
	turn int
	sub  string // a subagent run's Env.Run; "" for the chat's turn
}

// turnRepairs are one turn's saves that failed: by tool and config,
// the failures in a row and the last one's error count. A save that
// succeeds starts the config's count again.
type turnRepairs struct {
	failed  map[string]*failure // by "save_view daily_btc"
	order   []string
	checked bool // the early-stop check is set up
	told    bool // the early-stop notice was given
}

type failure struct {
	n, errors int
}

// turn is the state of env's turn, set up on its first save: the chat's
// turn, or a subagent run's, each counted on its own. Nil where there is
// no turn to end it, which then has no limit.
func (r *repairs) turn(env *Env) *turnRepairs {
	if env.AtTurnEnd == nil {
		return nil
	}
	k := repairKey{env.Chat, env.Turn, env.Run}
	r.mu.Lock()
	defer r.mu.Unlock()
	t := r.turns[k]
	if t == nil {
		t = &turnRepairs{failed: map[string]*failure{}}
		r.turns[k] = t
		env.AtTurnEnd(func() {
			r.mu.Lock()
			delete(r.turns, k)
			r.mu.Unlock()
		})
	}
	return t
}

// save validates src as a view, a page or a pipeline and saves it when it
// has no errors.
func (r *repairs) save(ctx context.Context, env *Env, tool string, kind store.ConfigKind, a configArgs) (Result, error) {
	src := a.Config
	if a.Revision < 0 {
		return Result{}, Errorf("revision is the number read_config showed, 1 or more; leave it out for a new %s", kind)
	}
	t := r.turn(env)
	key := tool + " " + yamlID(src)
	if n := r.failures(t, key); n > RepairAttempts {
		return Result{}, Errorf("%s: %d saves of this config failed this turn, which is the limit; don't try again. Show the user the remaining errors and ask how to go on.", key, n)
	}
	res, cid, typ, tt, err := check(ctx, env, kind, src)
	if err != nil {
		return Result{}, err
	}
	if !res.OK() {
		return Result{}, r.failed(env, t, key, len(res.Errors())+res.MoreErrors, res.String())
	}
	// The forms, buttons and actions that run a pipeline are checked
	// against it before the write, while the saved one is still there to
	// compare with. The orchestrator asked for the hosts before this call
	// (Preflight); a caller that can't ask, or an approval taken back
	// meanwhile, ends here.
	u, err := usesOf(ctx, env, kind, cid, src, res)
	if err != nil {
		return Result{}, err
	}
	if u.asks() {
		return Result{}, Errorf("Not saved: %s, not approved for this project. Save it again to ask the user.", u.calls())
	}
	if testBeforeWrite != nil {
		testBeforeWrite()
	}
	// What the config refers to is checked again in the write: a view or
	// page it uses may have been deleted since it was validated.
	check := func(all []store.Config) error {
		if ms := view.MissingRefs(nil, store.Config{Kind: kind, ID: cid, YAML: src}, all); len(ms) > 0 {
			return &refsGone{issues: ms}
		}
		return nil
	}
	w, err := env.Project.DB.SaveConfig(ctx, store.ConfigSave{Kind: kind, ID: cid, Type: typ, Title: tt, YAML: src, Expected: a.Revision, Source: env.Source, Check: check})
	if err != nil {
		var gone *refsGone
		var conflict *store.ConfigConflictError
		switch {
		case errors.As(err, &gone):
			issues := fmt.Sprintf("%s:\n%s\n", plural(len(gone.issues), "error"), strings.Join(gone.issues, "\n"))
			return Result{}, r.failed(env, t, key, len(gone.issues), issues)
		case errors.As(err, &conflict):
			return Result{}, staleSave(kind, cid, a.Revision, conflict.Current)
		}
		if errors.Is(err, store.ErrInvalid) {
			return Result{}, r.failed(env, t, key, 1, "1 error:\n"+strings.TrimPrefix(err.Error(), "store: ")+"\n")
		}
		return Result{}, err
	}
	// It is saved now, so the result says so, also when the call is stopped
	// or the approval can't follow. A Deny given meanwhile stands.
	ctx = context.WithoutCancel(ctx)
	covered, coverErr := u.cover(ctx, env)
	if t != nil {
		r.mu.Lock()
		delete(t.failed, key)
		r.mu.Unlock()
	}
	name := string(kind) + " " + w.Config.ID
	var text string
	if w.Op == "" {
		text = fmt.Sprintf("No change: %s is already saved like this (revision %d).", name, w.Config.Revision)
	} else {
		text = fmt.Sprintf("Saved %s, revision %d.", name, w.Config.Revision)
	}
	if kind == store.KindPipeline && (covered || coverErr != nil) {
		text += timingLine(env, w.Config, false)
	}
	switch {
	case coverErr != nil:
		text += "\nThe approval for websites from its data couldn't be extended to this text, so the user may be asked again: " + coverErr.Error()
	case !covered:
		text += "\nThe user denied the websites it finds in its data meanwhile, so it doesn't run, also not on its schedule, until they allow it. Tell them so."
	}
	if ls := u.lines(); len(ls) > 0 {
		text += "\n" + strings.Join(ls, "\n")
		note, err := privateNote(ctx, env, u.all())
		if err != nil {
			return Result{}, err
		}
		if note != "" {
			text += "\n" + note
		}
	}
	if ws := res.Warnings(); len(ws) > 0 {
		text += "\n" + res.String()
	}
	if len(u.issues) > 0 {
		text += "\n" + strings.Join(u.issues, "\n") + "\nFix them, or the pipeline, so they work again."
	}
	out := Result{Text: strings.TrimRight(text, "\n")}
	if w.Op != "" {
		out.Notices = []chat.Notice{ConfigChip(w)}
	}
	return out, nil
}

// failures is how many saves of key failed in a row in the turn t.
func (r *repairs) failures(t *turnRepairs, key string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	if t == nil || t.failed[key] == nil {
		return 0
	}
	return t.failed[key].n
}

// hostUses are the hosts that a config about to be saved makes a pipeline
// call, and what else the save checks of a pipeline's users.
type hostUses struct {
	kind   store.ConfigKind
	own    []string // the pipeline's or the form's own (view.Result.Hosts)
	forms  []string // for a pipeline, those that the forms that run it give it
	ask    []string // of both, the ones not approved for the project
	issues []string // PipelineUsers' lines

	// For a pipeline that takes websites from its data (6.7): what needs
	// approval, whether it isn't approved, and whether only its text
	// changed since, in a turn that may change it without asking (cover).
	data    chat.ApprovalItem
	askData bool
	changed bool
}

// usesOf finds them for the config src with the ID cid.
func usesOf(ctx context.Context, env *Env, kind store.ConfigKind, cid, src string, res view.Result) (hostUses, error) {
	u := hostUses{kind: kind, own: res.Hosts}
	var err error
	if kind == store.KindPipeline {
		var forms map[string][]string
		if u.issues, forms, err = validator(env).PipelineUsers(ctx, src); err != nil {
			return u, err
		}
		u.forms = slices.DeleteFunc(slices.Sorted(maps.Keys(forms)), func(h string) bool { return slices.Contains(u.own, h) })
	}
	if u.ask, err = env.Project.DB.Unapproved(ctx, "host", u.all()); err != nil || !res.DataHosts {
		return u, err
	}
	u.data = chat.ApprovalItem{Kind: chat.DataHosts, Target: store.NormConfigID(cid), Text: store.TextHash(src)}
	s, err := env.Project.DB.Standing(ctx, u.data.Kind, u.data.Target)
	covers := s.Covers(u.data.Text)
	u.changed = s.Approved && !covers && env.Trusted != nil && env.Trusted()
	u.askData = !covers && !u.changed
	return u, err
}

// cover extends the pipeline's approval to its changed text, once nothing
// else refuses the call. No outside data came since the user's last
// message, so the user isn't asked, now or in a later turn that has read
// some. It reports false when the approval was taken back meanwhile.
func (u hostUses) cover(ctx context.Context, env *Env) (bool, error) {
	if !u.changed {
		return true, nil
	}
	return env.Project.DB.CoverText(ctx, env.Source, u.data.Kind, u.data.Target, u.data.Text)
}

// asks reports whether anything isn't approved.
func (u hostUses) asks() bool { return len(u.ask) > 0 || u.askData }

func (u hostUses) all() []string { return slices.Sorted(slices.Values(slices.Concat(u.own, u.forms))) }

// calls says what calls the hosts to ask for.
func (u hostUses) calls() string {
	switch {
	case u.kind == store.KindView:
		return "the form makes its pipeline call " + strings.Join(u.ask, ", ")
	case u.byForms():
		return "the pipeline, with what its forms give it, " + callsWhat(u.ask, u.askData)
	}
	return "the pipeline " + callsWhat(u.ask, u.askData)
}

// callsWhat says that a pipeline calls hosts, and with data also websites
// from its data.
func callsWhat(hosts []string, data bool) string {
	s := "calls " + strings.Join(hosts, ", ")
	switch {
	case data && len(hosts) == 0:
		return "opens websites it finds in its data"
	case data:
		s += " and opens websites it finds in its data"
	}
	return s
}

// byForms reports whether a host to ask for comes from a form that runs
// the pipeline.
func (u hostUses) byForms() bool {
	return slices.ContainsFunc(u.ask, func(h string) bool { return slices.Contains(u.forms, h) })
}

// lines tell the model the hosts, and that a save will ask for websites
// from data.
func (u hostUses) lines() []string {
	var out []string
	if len(u.own) > 0 {
		what := "Its steps call: "
		if u.kind == store.KindView {
			what = "It makes its pipeline call: "
		}
		out = append(out, what+strings.Join(u.own, ", ")+".")
	}
	if len(u.forms) > 0 {
		out = append(out, "The forms that run it make it call: "+strings.Join(u.forms, ", ")+".")
	}
	if u.askData {
		out = append(out, "It opens websites it finds in its data, which isn't approved for this project: saving it in a chat asks the user.")
	}
	return out
}

// hostSave is save_pipeline and save_view. The hosts a pipeline writes
// out, or a form for its pipeline, need approval (6.7), which Preflight
// finds.
type hostSave struct {
	*funcTool[configArgs]
	r    *repairs
	kind store.ConfigKind
}

func newHostSave(r *repairs, kind store.ConfigKind, s Spec) Tool {
	return &hostSave{r: r, kind: kind, funcTool: Func(s, func(ctx context.Context, env *Env, a configArgs) (Result, error) {
		return r.save(ctx, env, s.Name, kind, a)
	}).(*funcTool[configArgs])}
}

// Preflight asks for the hosts that aren't approved for the project yet,
// and for a pipeline that takes others from its data, all in one card. A
// save that would fail anyway asks nothing: Run gives its error.
func (t *hostSave) Preflight(ctx context.Context, call Call) (Needs, error) {
	n := Needs{Effects: t.Spec().Effects}
	a, err := decodeArgs[configArgs](t.schema, call.Args)
	if err != nil {
		return n, err
	}
	env := call.Env
	if env == nil || env.Project == nil || a.Revision < 0 || t.r.failures(t.r.turn(env), t.Spec().Name+" "+yamlID(a.Config)) > RepairAttempts {
		return n, nil
	}
	res, cid, _, _, err := check(ctx, env, t.kind, a.Config)
	if err != nil {
		return n, err
	}
	if !res.OK() {
		return n, nil
	}
	if a.Revision > 0 {
		cur, err := env.Project.DB.Config(ctx, t.kind, cid)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return n, err
		}
		if err != nil || cur.Revision != a.Revision {
			return n, nil // a stale save
		}
	}
	// What runs the pipeline is checked here too: one that can't be checked
	// fails the save, before the user is asked.
	u, err := usesOf(ctx, env, t.kind, cid, a.Config, res)
	if err != nil || !u.asks() {
		return n, err
	}
	by := "The pipeline " + cid
	switch {
	case t.kind == store.KindView:
		by = "The form " + cid
	case u.byForms():
		by += ", with what its forms give it,"
	}
	n.Approvals = []chat.Approval{u.card(by, forRuns, u.ask)}
	return n, nil
}

// callFor is the call that a card for a pipeline's hosts is for: a save or a
// run of what is saved, a dry run, or a run for whose inputs' hosts it asks,
// alone or with the pipeline's own.
type callFor int

const (
	forRuns callFor = iota
	forDry
	forGiven
	forMixed
)

// hostRisk is the risk line of a card for hosts alone. The approval is the
// project's in each case, so those for one run say that it stays.
func hostRisk(w callFor, hosts int) string {
	const data = " They can carry data from this project."
	stay := " The host stays allowed for this project afterwards."
	if hosts > 1 {
		stay = " The hosts stay allowed for this project afterwards."
	}
	switch w {
	case forDry:
		return "The dry run sends real requests there now." + data + stay
	case forGiven:
		return "This run sends requests there, with the inputs the agent gives it." + data + stay
	case forMixed:
		return "The pipeline sends requests to its own hosts each time it runs, also when no one is watching, and this run to those in the inputs the agent gives it." + data + stay
	}
	return "The pipeline sends requests there each time it runs, also when no one is watching." + data
}

// dataRisk is the risk line of a card for a pipeline that takes websites
// from its data, with hosts or alone. The card shows four lines of it, so
// it is short, and says what a Deny does. That is worded for a draft too: a
// saved version that opens no such websites runs on.
func dataRisk(w callFor, hosts int) string {
	s := "Every run of the pipeline opens such websites"
	switch {
	case w == forDry && hosts == 0:
		s = "This dry run opens such websites, and later runs can too"
	case w == forDry:
		s = "This dry run sends requests there now and opens such websites. Later runs can too"
	case w == forGiven:
		s = "This run sends requests there. All later runs open such websites too"
	case w == forMixed:
		s = "This run calls the hosts in its inputs. Every run calls the others and opens such websites"
	case hosts > 0:
		s = "Every run of the pipeline sends requests there and opens such websites"
	}
	return s + ", also when no one is watching. They can carry data from this project. Deny stops every run that opens such websites, scheduled ones too."
}

// card is the one card for hosts and, where it isn't approved, for a
// pipeline that takes websites from its data; by names the pipeline or the
// form.
func (u hostUses) card(by string, w callFor, hosts []string) chat.Approval {
	if !u.askData {
		return hostsApproval(by, hostRisk(w, len(hosts)), hosts)
	}
	name, risk := "the pipeline "+u.data.Target, dataRisk(w, len(hosts))
	details := "It reads their addresses while it runs, for example in a search result, a feed, a table or its inputs. You aren't asked about each website it finds, now or later. If you deny it, " +
		name + " doesn't run while it opens such websites, also not on its schedule, until you allow it."
	if len(hosts) == 0 {
		a := HostApproval(u.data.Target, by)
		a.Kind, a.Text = u.data.Kind, u.data.Text
		a.Ask = "The pipeline " + u.data.Target + " opens websites it finds in its data. Allow it?"
		a.Risk, a.Details = risk, details
		return a
	}
	a := hostsApproval(by, risk, hosts)
	a.Also = []chat.ApprovalItem{u.data}
	a.Ask = strings.TrimSuffix(a.Ask, "?") + ", and to the websites that " + name + " finds in its data?"
	a.Details += "\nThe pipeline also opens websites it finds in its data. " + details
	return a
}

// hostsApproval is the one card for the new hosts of a pipeline, or of a
// form for its pipeline (6.7, 8.8); by names it, and risk says when the
// requests go out.
func hostsApproval(by, risk string, hosts []string) chat.Approval {
	a := HostApproval(hosts[0], by)
	a.Risk = risk
	if len(hosts) == 1 {
		return a
	}
	a.Targets = hosts
	named := strings.Join(hosts[:len(hosts)-1], ", ") + " and " + hosts[len(hosts)-1]
	if len(a.Listed()) > 0 {
		named = fmt.Sprintf("%d hosts", len(hosts)) // the card lists them
	}
	a.Ask = "Allow requests to " + named + " for this project?"
	a.Details = by + " needs these hosts:\n" + strings.Join(hosts, "\n")
	return a
}

// privateNote tells which of hosts, a saved config's, are written as an
// address on this computer or the local network and aren't exceptions: a
// run can't ask, so it is blocked there (6.7). A name that resolves to one
// is only found when it runs.
func privateNote(ctx context.Context, env *Env, hosts []string) (string, error) {
	except, err := env.Project.PrivateHosts(ctx)
	if err != nil {
		return "", err
	}
	var out []string
	for _, h := range hosts {
		if web.PrivateName(h) && !slices.Contains(except, h) {
			out = append(out, h)
		}
	}
	if len(out) == 0 {
		return "", nil
	}
	return fmt.Sprintf("Runs can't reach %s yet: a run may not call this computer or the local network until the user adds the host to the private-network exceptions in the project settings. Tell the user.",
		strings.Join(out, ", ")), nil
}

// check validates src as a config of kind and gives its ID, type and
// title: a pipeline's title is its description.
func check(ctx context.Context, env *Env, kind store.ConfigKind, src string) (res view.Result, cid, typ, title string, err error) {
	v := validator(env)
	switch kind {
	case store.KindView:
		var pv *view.View
		pv, res, err = v.View(ctx, []byte(src))
		if pv != nil {
			cid, typ, title = pv.ID, pv.Type, pv.Title
		}
	case store.KindPipeline:
		var pp *view.Pipeline
		pp, res, err = v.Pipeline(ctx, []byte(src))
		if pp != nil {
			cid, title = pp.ID, pp.Description
		}
	default:
		var pp *view.Page
		pp, res, err = v.Page(ctx, []byte(src))
		if pp != nil {
			cid, title = pp.ID, pp.Title
		}
	}
	return res, cid, typ, title, err
}

// CheckConfig validates a view, a page or a pipeline as the saves do,
// without saving and without counting a failure, for a caller that asks
// the user first, such as a write from another app (SPEC 8.12). It gives
// the config's ID, type and title; a config with errors is an *Error with
// all of them, as the save's, and so is one that needs a new host, which
// such a caller doesn't ask for.
func CheckConfig(ctx context.Context, env *Env, kind store.ConfigKind, src string) (cid, typ, title string, err error) {
	var res view.Result
	res, cid, typ, title, err = check(ctx, env, kind, src)
	if err != nil {
		return "", "", "", err
	}
	if !res.OK() {
		return cid, typ, title, &Error{Msg: "Not saved: " + strings.TrimRight(res.String(), "\n")}
	}
	u, err := usesOf(ctx, env, kind, cid, src, res)
	if err != nil {
		return "", "", "", err
	}
	if u.asks() {
		return cid, typ, title, Errorf("Not saved: %s, not approved for this project, which only a chat in Jenab can ask for. Leave the address out, or tell the user to have it saved in a chat there.", u.calls())
	}
	return cid, typ, title, nil
}

// testBeforeWrite, set by tests, runs between a save's or a delete's
// checks and its write, where another chat's write may land.
var testBeforeWrite func()

// refsGone is a save refused in its write: views, forms, pages or
// pipelines it uses were deleted after it was validated.
type refsGone struct{ issues []string }

func (e *refsGone) Error() string { return strings.Join(e.issues, "; ") }

// inUse is a delete refused in its write: other configs use the config.
type inUse struct{ users view.Users }

func (e *inUse) Error() string { return "in use" }

// staleSave is the error for a save whose revision isn't the current one.
func staleSave(kind store.ConfigKind, cid string, read int, cur store.Config) error {
	if !cur.Live() {
		return Errorf("Not saved: the %s %s was deleted after you read revision %d. Ask the user before saving it again.", kind, cid, read)
	}
	return Errorf("Not saved: the %s %s changed after you read revision %d; it is at revision %d now. Read it again with read_config and make your change on that.", kind, cid, read, cur.Revision)
}

// failed counts a failed save of key and returns its error: the issues,
// and at the limit that it was the last try.
func (r *repairs) failed(env *Env, t *turnRepairs, key string, errs int, issues string) error {
	n := 1
	if t != nil {
		r.mu.Lock()
		f := t.failed[key]
		if f == nil {
			f = &failure{}
			t.failed[key] = f
		}
		t.order = append(slices.DeleteFunc(t.order, func(k string) bool { return k == key }), key)
		f.n++
		f.errors = errs
		n = f.n
		check := !t.checked
		t.checked = true
		r.mu.Unlock()
		if check && env.BeforeAnswer != nil {
			env.BeforeAnswer(chat.NoticeEarlyStop, func() string { return r.earlyStop(t) })
		}
	}
	msg := "Not saved: " + strings.TrimRight(issues, "\n")
	if n > RepairAttempts {
		msg += fmt.Sprintf("\nThat was the last try: %d saves of this config failed this turn. Don't save it again; show the user the remaining errors and ask how to go on.", n)
	}
	return &Error{Msg: msg}
}

// earlyStop is the notice for a turn about to end right after a failed
// save it didn't try again (SPEC 10), once a turn. A config at the limit
// was already told to stop. The same for every model.
func (r *repairs) earlyStop(t *turnRepairs) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if t.told {
		return ""
	}
	var parts []string
	for _, k := range t.order {
		f := t.failed[k]
		if f == nil || f.n > RepairAttempts {
			continue
		}
		parts = append(parts, fmt.Sprintf("%s failed validation (%s) and was not saved.", k, plural(f.errors, "error")))
	}
	if len(parts) == 0 {
		return ""
	}
	t.told = true
	return strings.Join(parts, " ") + " Fix and save it, or tell the user why not."
}

// yamlIDLine is a config's top-level id line.
var yamlIDLine = regexp.MustCompile(`(?m)^id:[ \t]*["']?([^"'\s#]+)`)

// yamlID is a config's id for its repair count: the top-level id of the
// YAML when it parses, in any style, else the id line; "(no id)" when
// there is none.
func yamlID(src string) string {
	var doc map[string]any
	if yaml.Unmarshal([]byte(src), &doc) == nil {
		if s, ok := doc["id"].(string); ok && strings.TrimSpace(s) != "" {
			return store.NormConfigID(strings.TrimSpace(s))
		}
		return "(no id)"
	}
	if m := yamlIDLine.FindStringSubmatch(src); m != nil {
		return store.NormConfigID(m[1])
	}
	return "(no id)"
}

// ConfigChip is the chat's chip for a saved or deleted view, page or
// pipeline: its undo is Undo turn's, and a page's chip has Open (P3-03).
func ConfigChip(w store.ConfigWrite) chat.Notice {
	what := "View"
	switch w.Config.Kind {
	case store.KindPage:
		what = "Page"
	case store.KindPipeline:
		what = "Pipeline"
	}
	n := chat.Notice{Kind: chat.NoticeConfigSaved, Text: what + " saved: " + w.Config.ID, Target: w.Config.Target(), Change: string(w.Change)}
	if w.Op == "delete" {
		n.Kind, n.Text = chat.NoticeConfigDeleted, what+" deleted: "+w.Config.ID
	}
	return n
}

func runValidate(ctx context.Context, env *Env, a validateArgs) (Result, error) {
	kind, parsed, res, err := validator(env).Config(ctx, []byte(a.Config))
	if err != nil {
		return Result{}, err
	}
	what := "config"
	switch p := parsed.(type) {
	case *view.View:
		what = "view " + p.ID
	case *view.Page:
		what = "page " + p.ID
	case *view.Pipeline:
		what = "pipeline " + p.ID
	default:
		if kind != "" {
			what = string(kind)
		}
	}
	// The forms, buttons and actions that run a pipeline, checked against
	// it, as save_pipeline checks them.
	u := hostUses{kind: kind, own: res.Hosts}
	if res.OK() {
		if u, err = usesOf(ctx, env, kind, yamlID(a.Config), a.Config, res); err != nil {
			return Result{}, err
		}
	}
	hosts, tail := "", ""
	if ls := u.lines(); len(ls) > 0 {
		hosts = " " + strings.Join(ls, " ")
	}
	if len(u.issues) > 0 {
		tail = "\n" + strings.Join(u.issues, "\n")
	}
	if len(res.Issues) == 0 && len(u.issues) == 0 {
		return Result{Text: "The " + what + " is valid. Nothing was saved." + hosts}, nil
	}
	head := "The " + what + " is valid, with warnings. Nothing was saved." + hosts
	if len(res.Issues) > 0 {
		head += "\n" + strings.TrimRight(res.String(), "\n")
	}
	if !res.OK() {
		head = "The " + what + " has errors. Nothing was saved.\n" + strings.TrimRight(res.String(), "\n")
	}
	return Result{Text: head + tail}, nil
}

// liveConfig is the view, page or pipeline id, or the tool error for one
// that isn't there, with the IDs there are.
func liveConfig(ctx context.Context, env *Env, cid string) (store.Config, error) {
	c, err := env.Project.DB.Config(ctx, "", cid)
	if errors.Is(err, store.ErrNotFound) {
		return c, notFound(ctx, env, cid)
	}
	return c, err
}

func notFound(ctx context.Context, env *Env, cid string) error {
	var ids []string
	for _, k := range store.ConfigKinds {
		cs, err := env.Project.DB.Configs(ctx, k)
		if err != nil {
			return err
		}
		for _, c := range cs {
			ids = append(ids, c.ID)
		}
	}
	if len(ids) == 0 {
		return Errorf("No view, page or pipeline %q: the project has none saved.", cid)
	}
	return Errorf("No view, page or pipeline %q. Saved: %s.", cid, strings.Join(ids, ", "))
}

func runReadConfig(ctx context.Context, env *Env, a idArgs) (Result, error) {
	c, err := liveConfig(ctx, env, a.ID)
	if err != nil {
		return Result{}, err
	}
	head := fmt.Sprintf("view %s (%s), revision %d:\n", c.ID, c.Type, c.Revision)
	switch c.Kind {
	case store.KindPage:
		head = fmt.Sprintf("page %s, revision %d:\n", c.ID, c.Revision)
	case store.KindPipeline:
		head = fmt.Sprintf("pipeline %s, revision %d:\n", c.ID, c.Revision)
		if c.Paused {
			head = fmt.Sprintf("pipeline %s, revision %d; the user paused its schedule:\n", c.ID, c.Revision)
		}
	}
	return Result{Text: head + c.YAML}, nil
}

func runOpenPage(ctx context.Context, env *Env, a openPageArgs) (Result, error) {
	c, err := env.Project.DB.Config(ctx, store.KindPage, a.ID)
	if errors.Is(err, store.ErrNotFound) {
		if v, verr := env.Project.DB.Config(ctx, store.KindView, a.ID); verr == nil {
			return Result{}, Errorf("%s is a view, not a page: open the page that shows it, or save a page with it.", v.ID)
		}
		if p, perr := env.Project.DB.Config(ctx, store.KindPipeline, a.ID); perr == nil {
			return Result{}, Errorf("%s is a pipeline, not a page.", p.ID)
		}
		return Result{}, notFound(ctx, env, a.ID)
	}
	if err != nil {
		return Result{}, err
	}
	n := chat.Notice{Kind: chat.NoticeOpenPage, Text: "Page: " + c.ID, Target: c.Target()}
	if len(a.Filters) > 0 {
		p, _ := view.ParsePage(view.Default, []byte(c.YAML))
		var params []string
		if p != nil {
			for _, f := range p.Filters {
				params = append(params, f.Param)
			}
		}
		var bad []string
		for k := range a.Filters {
			if !slices.Contains(params, k) {
				bad = append(bad, k)
			}
		}
		if len(bad) > 0 {
			slices.Sort(bad)
			if len(params) == 0 {
				return Result{}, Errorf("The page %s has no filters; open it without filters.", c.ID)
			}
			return Result{}, Errorf("The page %s has no filter %s. Its filters: %s.", c.ID, strings.Join(bad, ", "), strings.Join(params, ", "))
		}
		if err := filterValues(c.ID, p, a.Filters); err != nil {
			return Result{}, err
		}
		b, err := json.Marshal(a.Filters)
		if err != nil {
			return Result{}, Errorf("filters: %v", err)
		}
		if len(b) > maxFilterBytes {
			return Result{}, Errorf("The filter values are %d bytes, more than %d; give shorter values.", len(b), maxFilterBytes)
		}
		n.Details = string(b)
	}
	// The page docks at once only next to the chat the user has in front,
	// in its own turn, before the turn read outside data, once a turn
	// (5.9); otherwise the chip opens it. The result says which.
	if env.DockPage != nil && env.DockPage() {
		n.Dock = true
		return Result{Text: "Opened the page " + c.ID + " next to this chat.", Notices: []chat.Notice{n}}, nil
	}
	return Result{Text: "The page " + c.ID + " is ready to open from the chip in this chat.", Notices: []chat.Notice{n}}, nil
}

func runDeleteConfig(ctx context.Context, env *Env, a idArgs) (Result, error) {
	c, err := liveConfig(ctx, env, a.ID)
	if err != nil {
		return Result{}, err
	}
	if testBeforeWrite != nil {
		testBeforeWrite()
	}
	// Who uses it is checked in the delete's write, so a page saved with
	// it meanwhile keeps it. Expected keeps a save of the config itself
	// from being lost to the delete.
	check := func(all []store.Config) error {
		if u := view.UsersOf(nil, all, c.Kind, c.ID); u.Any() {
			return &inUse{users: u}
		}
		return nil
	}
	w, err := env.Project.DB.DeleteConfig(ctx, store.ConfigDelete{Kind: c.Kind, ID: c.ID, Expected: c.Revision, Source: env.Source, Check: check})
	if err != nil {
		var used *inUse
		if errors.As(err, &used) {
			u := used.users
			var by []string
			if len(u.Pages) > 0 {
				by = append(by, word(len(u.Pages), "page ", "pages ")+strings.Join(u.Pages, ", "))
			}
			if len(u.Views) > 0 {
				by = append(by, word(len(u.Views), "view ", "views ")+strings.Join(u.Views, ", "))
			}
			return Result{}, Errorf("Not deleted: the %s %s is used by %s. Take it off them first if the user wants it gone, or leave it.", c.Kind, c.ID, strings.Join(by, " and "))
		}
		if errors.Is(err, store.ErrConflict) {
			return Result{}, Errorf("Not deleted: the %s %s changed meanwhile; read it and try again if the user still wants it gone.", c.Kind, c.ID)
		}
		return Result{}, err
	}
	return Result{Text: fmt.Sprintf("Deleted %s %s. Undo turn brings it back.", c.Kind, c.ID), Notices: []chat.Notice{ConfigChip(w)}}, nil
}

// word is one or many by n.
func word(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// maxFilterBytes caps open_page's filter values as JSON: they go into
// the chip and the dock.
const maxFilterBytes = 4096

// filterValues checks open_page's values against the page's filters: a
// string, number, true/false or null each, fitting the filter's control
// where it says what fits. p is nil for a page that doesn't parse.
func filterValues(page string, p *view.Page, values map[string]any) error {
	controls := map[string]string{}
	if p != nil {
		for _, f := range p.Filters {
			controls[f.Param] = f.Control
		}
	}
	for _, k := range slices.Sorted(maps.Keys(values)) {
		v := values[k]
		switch x := v.(type) {
		case nil:
		case string:
			switch controls[k] {
			case "date":
				if _, rel := view.RelativeDate(x, time.Now()); !rel && !isoDate.MatchString(x) {
					return Errorf("The filter %s of %s is a date: give it as YYYY-MM-DD or as today, today-30d, start_of_month and the like, not %q.", k, page, x)
				}
			case "number":
				return Errorf("The filter %s of %s is a number: give it as a JSON number, not %q.", k, page, x)
			case "checkbox":
				return Errorf("The filter %s of %s is a checkbox: give true or false, not %q.", k, page, x)
			}
		case float64:
			if c := controls[k]; c == "date" || c == "checkbox" {
				return Errorf("The filter %s of %s is a %s, not a number.", k, page, c)
			}
		case bool:
			if c := controls[k]; c != "" && c != "checkbox" {
				return Errorf("The filter %s of %s is a %s, not true or false.", k, page, c)
			}
		default:
			return Errorf("The filter %s of %s takes one value: a string, a number, true, false or null, not a list or an object.", k, page)
		}
	}
	return nil
}

var isoDate = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
