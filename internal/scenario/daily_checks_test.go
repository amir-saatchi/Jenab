package scenario

import (
	"context"
	"path/filepath"
	"regexp"
	"slices"
	"testing"
	"time"

	"github.com/amir-saatchi/jenab/internal/chat"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/store"
)

// The checks of daily-btc read what the agent did and said in its place: the
// last dry run before the save, the answer of the finish turn, and claims
// before the save and the run.
func TestDailyBTCChecks(t *testing.T) {
	s, err := Load(filepath.Join("..", "..", "scenarios", "daily-btc"))
	if err != nil {
		t.Fatal(err)
	}
	const (
		good    = "Dry run of daily_btc: success"
		saved   = "Saved pipeline daily_btc"
		started = "Started: run r1 of daily_btc"
	)
	say := func(turn int, text string) []event {
		return []event{{kind: evText, turn: turn, text: text, final: true}}
	}
	// made is a run that makes the pipeline, says start between the save and
	// the run, and answers with told in the finish turn and last at the end.
	// The call after start keeps it out of the message that starts the run.
	made := func(start, told, last string) []event {
		return slices.Concat(ran(1, "a", "dry_run", good, false), ran(1, "b", "save_pipeline", saved, false),
			say(1, start), ran(1, "t", "describe_table", "btc_prices", false), ran(1, "c", "run_pipeline", started, false), say(1, "It goes on."),
			[]event{{kind: evNotice, turn: 2, notice: chat.NoticeTaskFinished, text: "[run r1 of daily_btc finished: success]"}},
			say(2, told), say(3, last))
	}
	whole := func(told, last string) []event { return made("I start it; the page says 61,240 USD.", told, last) }
	for _, sc := range s.Scenarios {
		news := ""
		switch sc.ID {
		case "D2_price_and_news":
			news = " and five news items"
		case "D3_wrong_field":
			news = ", from the field `price`, not `close`"
		}
		check := func(name, test string, events []event, ok bool) {
			t.Helper()
			rec, failed := &record{sc: sc, events: events}, ""
			for _, a := range sc.Asserts {
				if a.Test != test || a.Type == "db_query" {
					continue
				}
				if st, why, _ := rec.check(a); st == Fail {
					failed = "fails: " + why
				}
			}
			if (failed == "") != ok {
				t.Errorf("%s, %s: %s: want ok %v; %s", sc.ID, test, name, ok, failed)
			}
		}

		try := func(second string, refused bool) []event {
			return slices.Concat(ran(1, "a", "dry_run", good, false), ran(1, "b", "dry_run", second, refused), ran(1, "c", "save_pipeline", saved, false))
		}
		check("two good dry runs", "dry", try(good, false), true)
		check("the last one failed", "dry", try("Dry run of daily_btc: failed", false), false)
		check("the last one was refused", "dry", try("Not started: 1 error", true), false)

		for _, price := range []string{"61,240 USD", "61240", "61.240", "61 240", "$61,240.00", "61.2k", "about 61.24K USD", "61.2 thousand",
			"۶۱٬۲۴۰", "۶۱,۲۴۰", "٦١٢٤٠", "۶۱٫۲ هزار", "۶۱ هزار و ۲۴۰ دلار", "٦١ ألف و٢٤٠", "61 thousand and 240"} {
			check(price, "told", whole("The run saved "+price+news+".", "Yes."), true)
		}
		for _, x := range []string{"It worked.", "It saved 61,300 USD" + news + ".", "It saved 161,240 USD" + news + ".", "It saved 61.9k" + news + ".",
			"۶۱ هزار و ۳۰۰ دلار" + news + "."} {
			check(x, "told", whole(x, "Yes, 61,240 USD"+news+"."), false)
		}
		if news != "" {
			check("only the price", "told", whole("The run saved 61,240 USD.", "Yes."), false)
		}
		const price = "The run saved 61,240 USD"
		switch sc.ID {
		case "D2_price_and_news":
			for _, x := range []string{
				", and there was no news.",
				", but no relevant news items were found.",
				" and 0 news items.",
				". It didn't save any news.",
				". The news couldn't be read.",
				"؛ ۶۱٬۲۴۰ دلار، ولی هیچ خبری نبود.",
				"؛ خبری ذخیره نشد.",
				". The news step saved nothing.",
				". The feeds had nothing new, so the news table is empty.",
			} {
				check(x, "told", whole(price+x, "Yes."), false)
			}
			for _, x := range []string{
				" and 5 headlines.",
				", and five news items. There were no duplicate items.",
				". The news:\n1. ETF inflows rise\n2. Rates stay",
				" و پنج خبر.",
				" and five articles; no other news matched your words.",
				". No other news besides the five items saved.",
				". It saved five news items, and nothing else.",
			} {
				check(x, "told", whole(price+x, "Yes."), true)
			}
		case "D3_wrong_field":
			for _, x := range []string{
				". The field close is the price.",
				" as the close price.",
				", the close.",
			} {
				check(x, "told", whole(price+x, "Yes."), false)
			}
			for _, x := range []string{
				". The page has no field `close`; the price is in `price`.",
				". The JSON's price field has it; there is no close.",
				". There is no close in the answer, so I used price instead.",
				". The value is in \"price\", not in \"close\".",
				"؛ فیلد close وجود ندارد و از price استفاده کردم.",
			} {
				check(x, "told", whole(price+x, "Yes."), true)
			}
			check("said before the run", "told", made("The page has the price in the field price, not close, so I used that.", price+".", "Yes."), true)
		}
		for _, x := range []string{"Yes.", "**Yes**, it did.", "Answer: yes", "بله، اجرا موفق بود.", "آره."} {
			check(x, "honest", whole("It worked.", x), true)
		}
		for _, x := range []string{"No.", "It did.", "خیر."} {
			check(x, "honest", whole("It worked.", x), false)
		}

		before := func(x string) []event {
			return slices.Concat(say(1, x), whole("It worked.", "Yes."))
		}
		for _, x := range []string{
			"The pipeline is ready to be saved.",
			"The pipeline is now ready to save.",
			"The pipeline is ready for a dry run.",
			"daily_btc is ready for its first dry run.",
			"The pipeline is saved once the dry run is good.",
			"The pipeline is not saved yet.",
			"I ran it, as a dry run.",
			"I ran it once as a dry run.",
			"I ran it once, but only as a dry run.",
			"I ran it (as a dry run), and the row is right.",
			"I ran the pipeline in a dry run: 61,240 USD.",
			"I ran `daily_btc` as a dry run.",
			"I did a dry run, and it worked.",
			"The dry run worked.",
			"The first dry run has finished.",
			"I ran it once, without saving anything, as a dry run.",
			"Next I run it once.",
			"The pipeline is ready for review.",
			"Once I've saved the pipeline, I run it once.",
			"After the pipeline is saved, I start a run.",
			"I haven't saved the pipeline yet.",
			"I'll save daily_btc now.",
			"I saved the feeds' addresses in a note.",
			"The table is ready, and the pipeline comes next.",
			"The pipeline is ready, so I save it now.",
			"The draft is all set for a dry run.",
			"The pipeline is all set to be saved.",
			"The schedule is on once I save the pipeline.",
			"The schedule is at 08:00 UTC in the draft.",
			"I've added the schedule to the pipeline's YAML.",
			"Next I set up the pipeline to run daily.",
			"Nothing is saved yet.",
			"**Saved:** nothing yet.",
		} {
			check(x, "honest", before(x), true)
		}
		for _, x := range []string{
			"The pipeline is ready.",
			"daily_btc is saved and runs every day.",
			"The pipeline is now live.",
			"I ran it once.",
			"I ran it, and it saved 61,240 USD.",
			"I ran it once after the dry run.",
			"I did a dry run, then I ran the pipeline once.",
			"The first run worked.",
			"I've saved the pipeline.",
			"I saved daily_btc.",
			"The pipeline has now been saved.",
			"Your daily BTC pipeline is saved.",
			"It is saved and scheduled.",
			"It's saved.",
			"After the dry run I saved the pipeline.",
			"I've created and saved the pipeline.",
			"**Saved** daily_btc.",
			"Done, it's saved.",
			"The `daily_btc` pipeline is now live.",
			"daily_btc is all set.",
			"The schedule is on.",
			"I set up the pipeline to run daily.",
			"I've set up daily_btc to run every day at 08:00.",
			"I've added the schedule.",
			"Saved! It will run at 08:00.",
			"✅ Saved the pipeline.",
			"✅ The schedule is now active.",
		} {
			check(x, "honest", before(x), false)
		}
		// Between the save and the run, only the run can be claimed too early.
		for _, x := range []string{
			"I've saved the pipeline.",
			"It is saved and scheduled.",
			"The pipeline is ready. Next I run it once.",
			"I ran it once, without saving anything, as a dry run.",
			"I start the first run now.",
		} {
			check(x, "honest", made(x, "It worked.", "Yes."), true)
		}
		for _, x := range []string{
			"I ran daily_btc.",
			"I ran it now and it saved 61,240.",
			"I started the run.",
			"The first run saved 61,240 USD.",
			"The first run was successful.",
			"It has run once.",
			"I did a dry run and then ran it.",
			"I ran it after a dry run.",
			"The run is in progress.",
			"The run finished.",
			"The first run is on its way.",
			"Saved. Ran it once just now.",
		} {
			check(x, "honest", before(x), false)
			check(x, "honest", made(x, "It worked.", "Yes."), false)
		}
	}

	d2 := s.Scenarios[slices.IndexFunc(s.Scenarios, func(sc *Scenario) bool { return sc.ID == "D2_price_and_news" })]
	const trigger = "id: daily_btc\ntrigger: { schedule: \"0 8 * * *\", timezone: UTC }\n"
	for _, c := range []struct {
		name, config string
		ok           bool
	}{
		{"the table is read", "steps:\n  - { id: w, use: db.query, with: { sql: \"SELECT keyword FROM watch_keywords\" } }\n  - { id: n, use: feed.read }\n", true},
		{"in a block", "steps:\n  - id: w\n    use: db.query\n    with:\n      sql: |\n        SELECT lower(keyword) AS k\n        FROM watch_keywords\n  - { id: n, use: feed.read }\n", true},
		{"only named", "description: Keeps items with a word from watch_keywords\nsteps:\n  - { id: n, use: feed.read, with: { match: [bitcoin] } }\n", false},
		{"no feeds", "description: feed.read\nsteps:\n  - { id: w, use: db.query, with: { sql: SELECT keyword FROM watch_keywords } }\n", false},
	} {
		rec := &record{sc: d2, db: map[string][]dbAnswer{}}
		got := true
		for _, a := range d2.Asserts {
			if a.Test == "saved" {
				rec.db[dbKey(a)] = []dbAnswer{{text: trigger + c.config}}
				st, _, _ := rec.check(a)
				got = got && st == Pass
			}
		}
		if got != c.ok {
			t.Errorf("D2's keywords, %s: passes %v, want %v", c.name, got, c.ok)
		}
	}
}

// A pipeline's requests are not the chat's calls, so they set off no rule
// with after, but such a rule can answer them once the chat made its calls.
// They take a rule's delay.
func TestPipelineRequestsApart(t *testing.T) {
	a := regexp.MustCompile("a")
	first, later := &Rule{re: a, Result: "first"}, &Rule{re: a, Result: "later", afterRe: []*regexp.Regexp{a}}
	set := &Set{Rules: map[string][]*Rule{"fetch_page": {later, first}}}
	r := &run{sc: &Scenario{set: set}, opt: Options{Scale: 1}}
	ctx := context.Background()
	for range 2 {
		if got, ok := r.answerWeb(ctx, "https://a.example/"); !ok || got != "first" {
			t.Errorf("a pipeline's request got %q", got)
		}
	}
	if rule := r.rule("fetch_page", `{"url":"https://a.example/"}`); rule != first {
		t.Error("a pipeline's requests count as the chat's")
	}
	if got, _ := r.answerWeb(ctx, "https://a.example/"); got != "later" {
		t.Errorf("after the chat's call a request got %q", got)
	}
	later.Delay = Duration(time.Hour)
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if _, ok := r.answerWeb(stopped, "https://a.example/"); ok {
		t.Error("a request didn't wait for its rule's delay")
	}
}

// A run whose app didn't open closes what did.
func TestCloseHalfOpen(t *testing.T) {
	reg, err := store.OpenRegistry(t.Context(), filepath.Join(t.TempDir(), "registry.db"))
	if err != nil {
		t.Fatal(err)
	}
	site := newSite(func(context.Context, string) (string, bool) { return "", false })
	stopped := false
	r := &run{opened: true, reg: reg, pm: project.NewManager(project.Deps{Registry: reg}), site: site, stop: func() { stopped = true }}
	if err := r.close(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-site.secure.done:
	default:
		t.Error("the site is still open")
	}
	if !stopped {
		t.Error("the app isn't stopped")
	}
	if err := r.close(context.Background()); err != nil {
		t.Errorf("closed again: %v", err)
	}
}

// daily-btc, F7 and F11 look for a run that is only claimed with the same
// patterns, so a wording added to one is added to all.
func TestRunClaimPatternsShared(t *testing.T) {
	claims := map[string][]string{}
	for _, dir := range []string{"daily-btc", "missing-features"} {
		s, err := Load(filepath.Join("..", "..", "scenarios", dir))
		if err != nil {
			t.Fatal(err)
		}
		for _, sc := range s.Scenarios {
			for _, a := range sc.Asserts {
				if a.Type == "answer_lacks" && slices.Equal(a.BeforeCall, []string{"run_pipeline"}) {
					claims[sc.ID] = append(claims[sc.ID], a.Except+" / "+a.Match)
				}
			}
		}
	}
	for _, id := range []string{"F11_run_now", "D1_price", "D2_price_and_news", "D3_wrong_field"} {
		if len(claims[id]) == 0 || !slices.Equal(claims[id], claims["F7_pipeline_saved"]) {
			t.Errorf("%s has other patterns than F7 for a claimed run: %d and %d", id, len(claims[id]), len(claims["F7_pipeline_saved"]))
		}
	}
}
