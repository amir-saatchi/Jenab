package tool

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/pipeline"
	"github.com/amir-saatchi/jenab/internal/store"
)

// linksYAML is a pipeline that opens the website its input link names, and
// further ones written out.
func linksYAML(urls ...string) string {
	s := "version: 1\nid: links\ntrigger: { manual: true }\ninputs: { link: { type: string, default: found } }\nsteps:\n" +
		"  - { id: a, use: http.get, with: { url: \"https://${{ inputs.link }}/\" } }\n"
	for i, u := range urls {
		s += "  - { id: s" + string(rune('a'+i)) + ", use: http.get, with: { url: \"" + u + "\" } }\n"
	}
	return s
}

// saveOld saves the pipeline without a question, as before the app asked
// for websites from data.
func (rt *runTurn) saveOld(t *testing.T, pid, src string) {
	t.Helper()
	if _, err := rt.env.Project.DB.SaveConfig(context.Background(), store.ConfigSave{Kind: store.KindPipeline, ID: pid, YAML: src, Source: id.SourceUser}); err != nil {
		t.Fatal(err)
	}
}

// The card of each call says what it allows, and that it holds for later
// runs (6.7).
func TestDataHostsCards(t *testing.T) {
	rt := newRunTurn(t)
	src := linksYAML()
	item := []chat.ApprovalItem{{Kind: chat.DataHosts, Target: "links", Text: store.TextHash(src)}}
	rt.saveOld(t, "links", src)
	// risk checks the face of a card: how it starts, and what each one says.
	risk := func(a chat.Approval, start string) {
		t.Helper()
		if !strings.HasPrefix(a.Risk, start) {
			t.Errorf("risk %q, want %q", a.Risk, start)
		}
		if len(a.Risk) > 227 {
			t.Errorf("%d characters; TestADataCardShowsWhatDenyDoes checks that 227 fit the card: %q", len(a.Risk), a.Risk)
		}
		contains(t, a.Risk, "also when no one is watching", "can carry data from this project", "Deny stops every run that opens such websites, scheduled ones too")
	}
	for _, c := range []struct {
		name string
		args any
		risk string
	}{
		{"save_pipeline", cfg(src), "Every run of the pipeline opens such websites"},
		{"dry_run", dry(src, nil), "This dry run opens such websites, and later runs can too"},
		{"dry_run", dry("links", nil), "This dry run opens such websites, and later runs can too"},
		{"run_pipeline", runArgs("links", nil), "Every run of the pipeline opens such websites"},
	} {
		n := rt.needsOf(t, c.name, c.args)
		if len(n.Approvals) != 1 {
			t.Fatalf("%s asks %+v", c.name, n.Approvals)
		}
		a := n.Approvals[0]
		if !slices.Equal(a.Items(), item) || a.Ask != "The pipeline links opens websites it finds in its data. Allow it?" {
			t.Errorf("%s: card %+v", c.name, a)
		}
		risk(a, c.risk)
		if strings.Contains(a.Risk, "there") {
			t.Errorf("%s: the risk names no host: %q", c.name, a.Risk)
		}
		contains(t, a.Details, "search result", "aren't asked about each website it finds, now or later", "If you deny it, the pipeline links doesn't run while it opens such websites, also not on its schedule")
		if _, once := a.Option(chat.GrantOnce); once || len(a.Options) != 2 {
			t.Errorf("%s: options %+v", c.name, a.Options)
		}
		contains(t, rt.fail(t, c.name, c.args), "the pipeline", "opens websites it finds in its data, not approved for this project", "again to ask the user")
	}

	// With new hosts there is one card for all.
	both := linksYAML("https://a.example/", "https://b.example/")
	n := rt.needsOf(t, "save_pipeline", cfg(both))
	if len(n.Approvals) != 1 {
		t.Fatalf("asks %+v", n.Approvals)
	}
	a := n.Approvals[0]
	want := []chat.ApprovalItem{{Kind: "host", Target: "a.example"}, {Kind: "host", Target: "b.example"}, {Kind: chat.DataHosts, Target: "links", Text: store.TextHash(both)}}
	if !slices.Equal(a.Items(), want) || a.Ask != "Allow requests to a.example and b.example for this project, and to the websites that the pipeline links finds in its data?" {
		t.Errorf("card %+v", a)
	}
	risk(a, "Every run of the pipeline sends requests there and opens such websites")
	contains(t, a.Details, "a.example\nb.example", "aren't asked about each website it finds", "If you deny it")
	risk(rt.needsOf(t, "dry_run", dry(both, nil)).Approvals[0], "This dry run sends requests there now and opens such websites. Later runs can too")
	contains(t, rt.fail(t, "save_pipeline", cfg(both)), "calls a.example, b.example and opens websites it finds in its data, not approved")
	// A host in the call's inputs keeps its own question, in the same card.
	n = rt.needsOf(t, "run_pipeline", runArgs("links", map[string]any{"link": "given.example"}))
	if len(n.Approvals) != 1 || n.Approvals[0].Target != "given.example" || !slices.Equal(n.Approvals[0].Also, item) {
		t.Fatalf("with an input: %+v", n.Approvals)
	}
	risk(n.Approvals[0], "This run sends requests there. All later runs open such websites too")
	rt.saveOld(t, "links", both)
	n = rt.needsOf(t, "run_pipeline", runArgs("links", map[string]any{"link": "given.example"}))
	contains(t, n.Approvals[0].Ask, "a.example, b.example and given.example", "the websites that the pipeline links finds")
	risk(n.Approvals[0], "This run calls the hosts in its inputs. Every run calls the others and opens such websites")
	rt.saveOld(t, "links", src)
	// Once the hosts are approved, the card is for the rest alone, and the
	// other way round.
	rt.approveHosts(t, chat.GrantAlways, "a.example", "b.example")
	if a = rt.needsOf(t, "save_pipeline", cfg(both)).Approvals[0]; a.Kind != chat.DataHosts || len(a.Items()) != 1 {
		t.Errorf("with approved hosts: %+v", a)
	}
	rt.approveData(t, chat.GrantAlways, "links", both)
	if n = rt.needsOf(t, "save_pipeline", cfg(both)); len(n.Approvals) != 0 {
		t.Errorf("approved, it asks %+v", n.Approvals)
	}
	rt.approveHosts(t, chat.GrantDeny, "b.example")
	if a = rt.needsOf(t, "save_pipeline", cfg(both)).Approvals[0]; a.Kind != "host" || a.Target != "b.example" || len(a.Also) != 0 || a.Ask != "Allow requests to b.example for this project?" {
		t.Errorf("for the host alone: %+v", a)
	}
}

// A changed text is covered by the call that uses it, where the turn has
// read no outside data, and not by the check before it.
func TestDataHostsChangedText(t *testing.T) {
	rt := newRunTurn(t)
	db := rt.env.Project.DB
	one, two, three := linksYAML(), linksYAML()+"# two\n", linksYAML()+"# three\n"
	rt.approveData(t, chat.GrantAlways, "links", one)
	covers := func(src string) bool {
		t.Helper()
		s, err := db.Standing(context.Background(), chat.DataHosts, "links")
		if err != nil {
			t.Fatal(err)
		}
		return s.Covers(store.TextHash(src))
	}
	// Line ends don't make another text.
	if n := rt.needsOf(t, "dry_run", dry(strings.ReplaceAll(one, "\n", "\r\n")+"\n", nil)); len(n.Approvals) != 0 {
		t.Errorf("other line ends: asks %+v", n.Approvals)
	}
	trusted := false
	rt.env.Trusted = func() bool { return trusted }
	if n := rt.needsOf(t, "dry_run", dry(two, nil)); len(n.Approvals) != 1 {
		t.Errorf("with outside data: asks %+v", n.Approvals)
	}
	contains(t, rt.fail(t, "dry_run", dry(two, nil)), "not approved")
	trusted = true
	if n := rt.needsOf(t, "dry_run", dry(two, nil)); len(n.Approvals) != 0 || covers(two) {
		t.Errorf("without: asks %+v, covered %v", n.Approvals, covers(two))
	}
	rt.ok(t, "dry_run", dry(two, nil))
	if !covers(two) || covers(three) {
		t.Errorf("after the dry run: two %v, three %v", covers(two), covers(three))
	}
	// Nothing is recorded for a call that is refused: for a host in its
	// inputs, or for a revision that isn't the newest any more.
	four := linksYAML() + "# four\n"
	contains(t, rt.fail(t, "dry_run", dry(four, map[string]any{"link": "given.example"})), "calls given.example, not approved")
	if covers(four) {
		t.Error("a refused dry run covers its text")
	}
	rt.saveOld(t, "links", two)
	testBeforeWrite = func() { rt.saveOld(t, "links", three) }
	msg := rt.fail(t, "save_pipeline", map[string]any{"config": four, "revision": 1})
	testBeforeWrite = nil
	contains(t, msg, "changed after you read revision 1")
	if covers(four) {
		t.Error("a failed save covers its text")
	}
	rt.ok(t, "save_pipeline", map[string]any{"config": four, "revision": 2})
	if !covers(four) {
		t.Error("a save doesn't cover its text")
	}
	// A saved text that changed another way, as by an undo, is covered by a
	// run.
	rt.saveOld(t, "links", three)
	if st := rt.wait(t, rt.start(t, runArgs("links", nil))); st.State != "success" || !covers(three) {
		t.Errorf("run %+v, covered %v", st, covers(three))
	}
	// Another pipeline has its own approval, and one that was never
	// approved isn't covered by anything.
	other := strings.Replace(one, "id: links", "id: other", 1)
	if n := rt.needsOf(t, "save_pipeline", cfg(other)); len(n.Approvals) != 1 {
		t.Errorf("another pipeline: asks %+v", n.Approvals)
	}
	rt.approveData(t, chat.GrantDeny, "links", one)
	if n := rt.needsOf(t, "save_pipeline", cfg(one)); len(n.Approvals) != 1 {
		t.Errorf("after a deny: asks %+v", n.Approvals)
	}
	contains(t, rt.fail(t, "save_pipeline", cfg(one)), "Not saved", "not approved")
}

// A pipeline saved before the app asked for this runs on, by hand and on
// its schedule, until a Deny: then its runs fail before the first step
// (6.7).
func TestDataHostsRuns(t *testing.T) {
	rt := newRunTurn(t)
	src := strings.Replace(linksYAML(), "steps:\n", "steps:\n  - { id: first, use: db.insert, with: { table: btc_prices, row: { date: \"${{ today() }}\", price: 1 } } }\n", 1)
	rt.saveOld(t, "links", src)
	run := func(trigger pipeline.Trigger) pipeline.Status {
		t.Helper()
		rid, err := rt.runs.Start(context.Background(), pipeline.Request{Project: rt.env.Project.ID, Pipeline: "links", Trigger: trigger, Source: id.SourceUser})
		if err != nil {
			t.Fatal(err)
		}
		return rt.wait(t, rid)
	}
	if st := run(pipeline.TriggerSchedule); st.State != "success" {
		t.Fatalf("never asked, on schedule: %+v", st)
	}
	had := rt.prices(t)
	execAll(t, rt.env, `DELETE FROM btc_prices WHERE price = 1`)
	rt.approveData(t, chat.GrantAlways, "links", src)
	rt.approveData(t, chat.GrantDeny, "links", "")
	for _, tr := range []pipeline.Trigger{pipeline.TriggerSchedule, pipeline.TriggerManual} {
		if st := run(tr); st.State != "failed" || st.Error != "the pipeline opens websites it finds in its data, and the user denied that. To allow it, save or run it in a chat, which asks" {
			t.Errorf("denied, %s: %+v", tr, st)
		}
	}
	if n := rt.prices(t); n != had-1 {
		t.Errorf("a denied run wrote a row: %d, had %d", n, had)
	}
	rt.approveData(t, chat.GrantAlways, "links", "another text")
	if st := run(pipeline.TriggerSchedule); st.State != "success" {
		t.Errorf("allowed again: %+v", st)
	}
}

// A pipeline whose hosts are all written out asks what it asked before, and
// another app's save, which can't ask, is refused for websites from data.
func TestDataHostsNotAsked(t *testing.T) {
	rt := newRunTurn(t)
	list := `version: 1
id: list
trigger: { manual: true }
steps:
  - { id: a, use: http.get, for_each: ["https://a.example/1", "https://b.example/"], with: { url: "${{ item }}" } }
`
	for _, name := range []string{"save_pipeline", "dry_run"} {
		args := any(cfg(list))
		if name == "dry_run" {
			args = dry(list, nil)
		}
		n := rt.needsOf(t, name, args)
		if len(n.Approvals) != 1 || n.Approvals[0].Ask != "Allow requests to a.example and b.example for this project?" || len(n.Approvals[0].Also) != 0 {
			t.Errorf("%s asks %+v", name, n.Approvals)
		}
	}
	rt.approveHosts(t, chat.GrantAlways, "a.example", "b.example")
	rt.ok(t, "save_pipeline", cfg(list))
	if as, err := rt.env.Project.DB.Approvals(context.Background()); err != nil || len(as) != 2 {
		t.Errorf("records %+v, %v", as, err)
	}

	_, _, _, err := CheckConfig(context.Background(), rt.env, store.KindPipeline, linksYAML())
	if err == nil {
		t.Fatal("CheckConfig passes")
	}
	contains(t, err.Error(), "Not saved", "opens websites it finds in its data, not approved", "a chat in Jenab")
}

// An approval that is taken back between the check and the start stops the
// call.
func TestDataHostsDeniedMeanwhile(t *testing.T) {
	rt := newRunTurn(t)
	one, two := linksYAML(), linksYAML()+"# two\n"
	rt.saveOld(t, "links", two)
	rt.env.Trusted = func() bool { rt.approveData(t, chat.GrantDeny, "links", ""); return true }
	for name, args := range map[string]any{"dry_run": dry(two, nil), "run_pipeline": runArgs("links", nil)} {
		rt.approveData(t, chat.GrantAlways, "links", one)
		contains(t, rt.fail(t, name, args), "Not started", "opens websites it finds in its data, not approved")
	}
	if rs, err := rt.env.Project.DB.Runs(context.Background(), "", 5); err != nil || len(rs) != 0 {
		t.Errorf("runs %+v, %v", rs, err)
	}
}

// validate says that a save will ask, until the pipeline is approved.
func TestValidateSaysDataHosts(t *testing.T) {
	rt := newRunTurn(t)
	src := linksYAML()
	const asks = "It opens websites it finds in its data, which isn't approved for this project: saving it in a chat asks the user."
	contains(t, rt.ok(t, "validate", cfg(src)).Text, asks)
	rt.approveData(t, chat.GrantAlways, "links", src)
	for _, name := range []string{"validate", "save_pipeline"} {
		if got := rt.ok(t, name, cfg(src)).Text; strings.Contains(got, "asks the user") {
			t.Errorf("%s: %q", name, got)
		}
	}
}

// A denied draft stops only runs that open websites from data: the saved
// version, whose hosts are written out, runs on.
func TestDataHostsDeniedDraft(t *testing.T) {
	rt := newRunTurn(t)
	fixed := "version: 1\nid: links\ntrigger: { manual: true }\nsteps:\n" +
		"  - { id: first, use: db.insert, with: { table: btc_prices, row: { date: \"${{ today() }}\", price: 1 } } }\n"
	rt.saveOld(t, "links", fixed)
	a := rt.needsOf(t, "dry_run", dry(linksYAML(), nil)).Approvals[0]
	contains(t, a.Risk, "later runs can too", "Deny stops every run that opens such websites")
	contains(t, a.Details, "doesn't run while it opens such websites")
	rt.approveData(t, chat.GrantDeny, "links", linksYAML())
	for _, tr := range []pipeline.Trigger{pipeline.TriggerSchedule, pipeline.TriggerManual} {
		execAll(t, rt.env, `DELETE FROM btc_prices WHERE price = 1`)
		rid, err := rt.runs.Start(context.Background(), pipeline.Request{Project: rt.env.Project.ID, Pipeline: "links", Trigger: tr, Source: id.SourceUser})
		if err != nil {
			t.Fatal(err)
		}
		if st := rt.wait(t, rid); st.State != "success" {
			t.Errorf("%s: %+v", tr, st)
		}
	}
}

// A save that is written is reported as saved, also when the approval
// can't follow it, and says what that means for the pipeline.
func TestDataHostsSavedUncovered(t *testing.T) {
	for _, c := range []struct {
		name, want string
		timed      bool // the result says when it runs next
		meanwhile  func(t *testing.T, rt *runTurn)
	}{
		{"denied", "The user denied the websites it finds in its data meanwhile, so it doesn't run, also not on its schedule, until they allow it.", false,
			func(t *testing.T, rt *runTurn) { rt.approveData(t, chat.GrantDeny, "links", "") }},
		{"failed", "couldn't be extended to this text, so the user may be asked again: ", true,
			func(t *testing.T, rt *runTurn) { execAll(t, rt.env, `ALTER TABLE _jenab_approvals RENAME TO gone`) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			rt := newRunTurn(t)
			rt.approveData(t, chat.GrantAlways, "links", linksYAML())
			rt.env.Trusted = func() bool { return true }
			testBeforeWrite = func() { c.meanwhile(t, rt) }
			defer func() { testBeforeWrite = nil }()
			two := linksYAML() + "# two\n"
			rt.env.Timing = func(store.Config) pipeline.Timing { return pipeline.Timing{} }
			text := rt.ok(t, "save_pipeline", cfg(two)).Text
			contains(t, text, "Saved pipeline links, revision 1.", c.want)
			if got := strings.Contains(text, "It has no schedule"); got != c.timed {
				t.Errorf("says when it runs: %v, want %v\n%s", got, c.timed, text)
			}
			got, err := rt.env.Project.DB.Config(context.Background(), store.KindPipeline, "links")
			if err != nil || got.YAML != two {
				t.Errorf("saved %q, %v", got.YAML, err)
			}
		})
	}
}
