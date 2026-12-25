package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/store"
)

// needsOf is what the call name(args) asks for before it runs.
func (ct *configTurn) needsOf(t *testing.T, name string, args any) Needs {
	t.Helper()
	b, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	n, err := ct.tools[name].(Preflighter).Preflight(context.Background(), Call{ID: "c1", Args: b, Env: ct.env})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// approveHosts records the user's answer g for hosts.
func (ct *configTurn) approveHosts(t *testing.T, g chat.Grant, hosts ...string) {
	t.Helper()
	for _, h := range hosts {
		if err := ct.env.Project.DB.RecordApproval(context.Background(), store.Approval{ID: id.Approval(id.New()), Kind: "host",
			Target: h, Answer: g, Source: id.SourceUser}); err != nil {
			t.Fatal(err)
		}
	}
}

// approveData records the user's answer g for the pipeline pid with the
// text src, which takes websites from its data.
func (ct *configTurn) approveData(t *testing.T, g chat.Grant, pid, src string) {
	t.Helper()
	if err := ct.env.Project.DB.RecordApproval(context.Background(), store.Approval{ID: id.Approval(id.New()), Kind: chat.DataHosts,
		Target: pid, Text: store.TextHash(src), Answer: g, Source: id.SourceUser}); err != nil {
		t.Fatal(err)
	}
}

// hostsYAML is a pipeline that reads the feeds at urls.
func hostsYAML(urls ...string) string {
	return "version: 1\nid: feeds\ntrigger: { manual: true }\nsteps:\n  - { id: news, use: feed.read, with: { urls: [\"" +
		strings.Join(urls, "\", \"") + "\"] } }\n"
}

// A save asks for all of a pipeline's new hosts in one card, and for
// none that is approved (6.7, 8.8).
func TestSavePipelineAsksForHosts(t *testing.T) {
	ct := newConfigTurn(t)
	src := hostsYAML("https://News.example.com/a", "https://news.example.com/b", "http://markets.example.org/feed.xml", "https://${{ inputs.host }}/feed")
	src = strings.Replace(src, "steps:\n", "inputs:\n  host: { type: string, default: x }\nsteps:\n", 1)
	ct.approveData(t, chat.GrantAlways, "feeds", src)
	n := ct.needsOf(t, "save_pipeline", cfg(src))
	if len(n.Approvals) != 1 || n.Private != "" || n.Effects != WritesDB {
		t.Fatalf("needs %+v", n)
	}
	a := n.Approvals[0]
	want := []string{"markets.example.org", "news.example.com"}
	if got := slices.Sorted(slices.Values(a.All())); a.Kind != "host" || !slices.Equal(got, want) || a.Target != a.Targets[0] {
		t.Errorf("card for %q, target %q", got, a.Target)
	}
	contains(t, a.Ask, "Allow requests to ", " and ", "news.example.com", "markets.example.org", " for this project?")
	contains(t, a.Details, "feeds", "news.example.com", "markets.example.org")
	if _, once := a.Option(chat.GrantOnce); once {
		t.Error("the card offers Once, which a run later wouldn't have")
	}

	// Without the approvals the save itself refuses: a caller that can't
	// ask saves nothing. It isn't a failed validation to repair.
	msg := ct.fail(t, "save_pipeline", cfg(src))
	contains(t, msg, "Not saved", "news.example.com", "markets.example.org", "not approved for this project")
	if _, s := ct.answer(); s != "" {
		t.Errorf("an early-stop notice: %q", s)
	}

	// One is approved: the card names the other alone.
	ct.approveHosts(t, chat.GrantAlways, "news.example.com")
	a = ct.needsOf(t, "save_pipeline", cfg(src)).Approvals[0]
	if a.Target != "markets.example.org" || len(a.Targets) != 0 || a.Ask != "Allow requests to markets.example.org for this project?" {
		t.Errorf("card %+v", a)
	}
	ct.approveHosts(t, chat.GrantAlways, "markets.example.org")
	if n = ct.needsOf(t, "save_pipeline", cfg(src)); len(n.Approvals) != 0 {
		t.Errorf("asks for approved hosts: %+v", n.Approvals)
	}
	ct.ok(t, "save_pipeline", cfg(src))

	// The newest answer counts.
	ct.approveHosts(t, chat.GrantDeny, "news.example.com")
	if n = ct.needsOf(t, "save_pipeline", cfg(src)); len(n.Approvals) != 1 || n.Approvals[0].Target != "news.example.com" {
		t.Errorf("after a deny: %+v", n.Approvals)
	}
}

// A save that would fail anyway asks for nothing: invalid, stale, or past
// the turn's repair limit.
func TestSavePipelineAsksOnlyForAGoodConfig(t *testing.T) {
	ct := newConfigTurn(t)
	good := hostsYAML("https://news.example.com/a")
	bad := strings.Replace(good, "feed.read", "feed.reed", 1)
	for i := range RepairAttempts + 1 {
		if n := ct.needsOf(t, "save_pipeline", cfg(bad)); len(n.Approvals) != 0 {
			t.Fatalf("try %d asks for %+v", i, n.Approvals)
		}
		ct.fail(t, "save_pipeline", cfg(bad))
	}
	if n := ct.needsOf(t, "save_pipeline", cfg(good)); len(n.Approvals) != 0 {
		t.Errorf("past the limit: %+v", n.Approvals)
	}
	ct.begin(2)
	if n := ct.needsOf(t, "save_pipeline", cfg(good)); len(n.Approvals) != 1 {
		t.Errorf("the next turn: %+v", n.Approvals)
	}
	if n := ct.needsOf(t, "save_pipeline", map[string]any{"config": good, "revision": 3}); len(n.Approvals) != 0 {
		t.Errorf("a stale save: %+v", n.Approvals)
	}
}

// Up to AskTargets hosts are named in what the card asks. With more it
// gives their number, and the card lists them all (Listed).
func TestHostsApprovalNamesAll(t *testing.T) {
	var hosts []string
	for i := range chat.AskTargets {
		hosts = append(hosts, fmt.Sprintf("h%d.example", i))
	}
	a := hostsApproval("The pipeline p", hostRisk(forRuns, len(hosts)), hosts)
	contains(t, a.Ask, hosts...)
	if a.Listed() != nil {
		t.Errorf("lists %q, which it names", a.Listed())
	}
	hosts = append(hosts, "h8.example")
	a = hostsApproval("The pipeline p", hostRisk(forRuns, len(hosts)), hosts)
	if a.Ask != "Allow requests to 9 hosts for this project?" || !slices.Equal(a.Listed(), hosts) {
		t.Errorf("ask %q, lists %q", a.Ask, a.Listed())
	}
	contains(t, a.Details, hosts...)
	if !slices.Equal(a.All(), hosts) {
		t.Errorf("targets %q", a.All())
	}
}

// A host written as an address of this computer or the local network is
// approved and saved like any other, and the result says that runs can't
// reach it until it is an exception (6.7).
func TestSavePipelinePrivateHostNote(t *testing.T) {
	ct := newConfigTurn(t)
	hosts := []string{"127.0.0.1", "192.168.1.5", "localhost"}
	ct.approveHosts(t, chat.GrantAlways, append(hosts, "news.example.com")...)
	src := hostsYAML("http://127.0.0.1:8080/a", "http://192.168.1.5/f", "http://localhost/x", "https://news.example.com/f")
	r := ct.ok(t, "save_pipeline", cfg(src))
	contains(t, r.Text, "Runs can't reach 127.0.0.1, 192.168.1.5, localhost yet", "private-network exceptions", "project settings")
	if _, err := ct.env.Project.SetPrivateHosts(context.Background(), hosts); err != nil {
		t.Fatal(err)
	}
	if r = ct.ok(t, "save_pipeline", cfg(src)); strings.Contains(r.Text, "can't reach") {
		t.Errorf("with the exceptions: %q", r.Text)
	}
}

// What is saved is the text whose hosts were asked about: a save that
// lands while another is about to write brings in no host of its own, and
// one with a stale revision isn't written.
func TestSavePipelineAtOnce(t *testing.T) {
	ct := newConfigTurn(t)
	ct.approveHosts(t, chat.GrantAlways, "a.example")
	var during error
	testBeforeWrite = func() {
		testBeforeWrite = nil
		_, during = ct.run(t, "save_pipeline", cfg(hostsYAML("https://b.example/feed")))
	}
	defer func() { testBeforeWrite = nil }()
	if _, err := ct.run(t, "save_pipeline", cfg(hostsYAML("https://a.example/feed"))); err != nil {
		t.Fatal(err)
	}
	if during == nil || !strings.Contains(during.Error(), "calls b.example, not approved") {
		t.Errorf("the save meanwhile: %v", during)
	}
	c, err := ct.env.Project.DB.Config(context.Background(), store.KindPipeline, "feeds")
	if err != nil || c.Revision != 1 || !strings.Contains(c.YAML, "a.example") {
		t.Errorf("saved %+v, %v", c, err)
	}
}

// What runs the pipeline is checked before the user is asked: when a page
// can't be read the save fails, so nothing is asked.
func TestSavePipelineChecksUsersFirst(t *testing.T) {
	ct := newConfigTurn(t)
	src := hostsYAML("https://news.example.com/a")
	if n := ct.needsOf(t, "save_pipeline", cfg(src)); len(n.Approvals) != 1 {
		t.Fatalf("asks for %+v", n.Approvals)
	}
	execAll(t, ct.env, `INSERT INTO _jenab_pages (id, type, title, config, revision, updated_at, updated_by) VALUES ('damaged', 'page', 'D', 'id: damaged', 1, 'no time', 'user')`)
	b, err := json.Marshal(cfg(src))
	if err != nil {
		t.Fatal(err)
	}
	n, err := ct.tools["save_pipeline"].(Preflighter).Preflight(context.Background(), Call{ID: "c1", Args: b, Env: ct.env})
	if err == nil || len(n.Approvals) != 0 {
		t.Errorf("asks for %+v, %v", n.Approvals, err)
	}
	// The save fails for the same reason once the host is allowed.
	ct.approveHosts(t, chat.GrantAlways, "news.example.com")
	if _, serr := ct.run(t, "save_pipeline", cfg(src)); serr == nil || err == nil || serr.Error() != err.Error() {
		t.Errorf("the save fails with %v, the check with %v", serr, err)
	}
}

// formPipeline is a pipeline whose feed is at url, and feedForm the form
// that runs it with the feed def.
func formPipeline(url string) string {
	return strings.Replace(hostsYAML(url), "steps:\n", "inputs:\n  feed: { type: string }\nsteps:\n", 1)
}

func feedForm(def string) string {
	return "version: 1\nid: read_feed\ntitle: Read\ntype: form\nfields:\n  - { field: feed, control: text, default: \"" + def +
		"\" }\nsubmit: { action: run_pipeline, pipeline: feeds }\n"
}

// A host that a form writes out for its pipeline's URL is asked for as the
// pipeline's own, at the form's save (6.7).
func TestSaveFormAsksForHosts(t *testing.T) {
	ct := newConfigTurn(t)
	ct.approveData(t, chat.GrantAlways, "feeds", formPipeline("${{ inputs.feed }}"))
	ct.ok(t, "save_pipeline", cfg(formPipeline("${{ inputs.feed }}")))
	src := feedForm("https://news.example.com/a")
	n := ct.needsOf(t, "save_view", cfg(src))
	if len(n.Approvals) != 1 || n.Effects != WritesDB {
		t.Fatalf("needs %+v", n)
	}
	a := n.Approvals[0]
	if a.Kind != "host" || a.Target != "news.example.com" || a.Ask != "Allow requests to news.example.com for this project?" || a.Details != "The form read_feed needs news.example.com" {
		t.Errorf("card %+v", a)
	}
	if _, once := a.Option(chat.GrantOnce); once {
		t.Error("the card offers Once, which a run later wouldn't have")
	}
	msg := ct.fail(t, "save_view", cfg(src))
	contains(t, msg, "Not saved: the form makes its pipeline call news.example.com, not approved for this project")
	if _, s := ct.answer(); s != "" {
		t.Errorf("an early-stop notice: %q", s)
	}
	// Another app's save has no such card.
	_, _, _, err := CheckConfig(context.Background(), ct.env, store.KindView, src)
	if err == nil {
		t.Fatal("CheckConfig passes")
	}
	contains(t, err.Error(), "news.example.com, not approved for this project", "a chat in Jenab")

	contains(t, ct.ok(t, "validate", cfg(src)).Text, "The view read_feed is valid. Nothing was saved. It makes its pipeline call: news.example.com.")
	if n := ct.needsOf(t, "save_view", map[string]any{"config": src, "revision": 3}); len(n.Approvals) != 0 {
		t.Errorf("a stale save asks for %+v", n.Approvals)
	}
	ct.approveHosts(t, chat.GrantAlways, "news.example.com")
	if n := ct.needsOf(t, "save_view", cfg(src)); len(n.Approvals) != 0 {
		t.Errorf("asks for an approved host: %+v", n.Approvals)
	}
	contains(t, ct.ok(t, "save_view", cfg(src)).Text, "Saved view read_feed, revision 1.\nIt makes its pipeline call: news.example.com.")
	if _, _, _, err := CheckConfig(context.Background(), ct.env, store.KindView, src); err != nil {
		t.Errorf("approved: %v", err)
	}
	// Only a save that can go through asks, not one with a stale revision.
	for rev, want := range map[int]int{1: 1, 3: 0} {
		if n := ct.needsOf(t, "save_view", map[string]any{"config": feedForm("https://other.example.com/a"), "revision": rev}); len(n.Approvals) != want {
			t.Errorf("a save at revision %d asks for %+v", rev, n.Approvals)
		}
	}

	// Nothing to ask for: what the user types, and other views.
	for _, src := range []string{feedForm("a feed"), chartYAML} {
		if n := ct.needsOf(t, "save_view", cfg(src)); len(n.Approvals) != 0 {
			t.Errorf("asks for %+v", n.Approvals)
		}
		if _, _, _, err := CheckConfig(context.Background(), ct.env, store.KindView, src); err != nil {
			t.Errorf("from another app: %v", err)
		}
	}
}

// A form saved while its pipeline used the input for something else is
// asked about when the pipeline puts the input in a URL.
func TestSavePipelineAsksForItsForms(t *testing.T) {
	ct := newConfigTurn(t)
	ct.approveHosts(t, chat.GrantAlways, "a.example")
	ct.ok(t, "save_pipeline", cfg(formPipeline("https://a.example/${{ inputs.feed }}")))
	form := feedForm("https://news.example.com/a")
	if n := ct.needsOf(t, "save_view", cfg(form)); len(n.Approvals) != 0 {
		t.Fatalf("the form asks for %+v", n.Approvals)
	}
	ct.ok(t, "save_view", cfg(form))

	src := formPipeline("${{ inputs.feed }}")
	ct.approveData(t, chat.GrantAlways, "feeds", src)
	n := ct.needsOf(t, "save_pipeline", cfg(src))
	if len(n.Approvals) != 1 || n.Approvals[0].Target != "news.example.com" || n.Approvals[0].Details != "The pipeline feeds, with what its forms give it, needs news.example.com" {
		t.Fatalf("needs %+v", n)
	}
	contains(t, ct.fail(t, "save_pipeline", cfg(src)), "Not saved: the pipeline, with what its forms give it, calls news.example.com, not approved for this project")
	ct.approveHosts(t, chat.GrantAlways, "news.example.com")
	contains(t, ct.ok(t, "save_pipeline", cfg(src)).Text, "Saved pipeline feeds, revision 2.\nThe forms that run it make it call: news.example.com.")
}
