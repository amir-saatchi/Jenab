package scenario

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/amir-saatchi/jenab/internal/chat"
)

// The price counts once the run has stored it: after the finish notice, or
// after the agent read the row or the run's end. In D3 the end the agent
// read stands for the notice (TASK-099). Texts marked "live" are answers of
// the runs of 2026-12-25, shortened.
func TestToldOnceStored(t *testing.T) {
	const (
		started = "Started: run r1 of daily_btc. It goes on in the background, and a finish notice will follow."
		row     = "date | price\n2026-12-23 | 61240\n(1 row)"
		ended   = "Run r1 of daily_btc ended: success after 1s.\nSteps:"
		price   = "It saved the BTC price of **$61,240.00** for today."
		done    = "The pipeline run finished successfully and the schedule is now active." // live, D3 r3
	)
	say := func(turn int, text string) []event {
		return []event{{kind: evText, turn: turn, text: text, final: true}}
	}
	start := ran(1, "s", "run_pipeline", started, false)
	// asks is a query or an insert that names its table.
	asks := func(id, tool, args, result string, failed bool) []event {
		es := ran(1, id, tool, result, failed)
		es[0].args = args
		return es
	}
	const prices = `{"sql":"SELECT * FROM btc_prices"}`
	notice := func(told string) []event {
		return append([]event{{kind: evNotice, turn: 2, notice: chat.NoticeTaskFinished, text: "[run r1 of daily_btc finished: success after 1s; run_status has the steps]"}}, say(2, told)...)
	}
	const last = "Yes, the run worked successfully and saved today's BTC price ($61,240)."
	// after is a run whose first turn goes on with events once it started
	// the pipeline, and whose finish turn doesn't tell the price.
	after := func(events ...[]event) []event {
		return slices.Concat(start, slices.Concat(events...), notice(done), say(3, last))
	}
	told := map[string]struct {
		events []event
		want   string
	}{
		"row read, live D3 r3 and F11 r2": {after(ran(1, "q", "query", row, false), say(1, price)), Pass},
		"end read, no notice, live D3 r2": {slices.Concat(start, ran(1, "z", "query", "(0 rows)", false), ran(1, "r", "run_status", ended, false),
			ran(1, "q", "query", row, false), say(1, price), say(2, "Yes, the run worked. It fetched the BTC price ($61,240.00).")), Pass},
		"end read":                     {after(ran(1, "r", "run_status", ended, false), say(1, price)), Pass},
		"finish turn, live D3 r1":      {slices.Concat(start, say(1, "I will let you know the price it saved!"), notice("It saved the BTC price of **$61,240**."), say(3, last)), Pass},
		"not read":                     {after(say(1, price)), Fail},
		"before the run":               {slices.Concat(ran(1, "q", "query", row, false), say(1, price), after()), Fail},
		"an old row":                   {slices.Concat(ran(1, "q", "query", row, false), after(say(1, price))), Fail},
		"no row yet":                   {after(ran(1, "q", "query", "date | price\n(0 rows)", false), say(1, price)), Fail},
		"another price in the row":     {after(ran(1, "q", "query", strings.ReplaceAll(row, "61240", "161240"), false), say(1, price)), Fail},
		"the query failed":             {after(ran(1, "q", "query", "no column 61240", true), say(1, price)), Fail},
		"still running":                {after(ran(1, "r", "run_status", "Run r1: still running; a notice will follow.", false), say(1, price)), Fail},
		"the run failed":               {after(ran(1, "r", "run_status", "Run r1 of daily_btc ended: failed after 1s.", false), say(1, price)), Fail},
		"said before the row was read": {after(say(1, price), ran(1, "q", "query", row, false), say(1, "It worked.")), Fail},
		"another price told":           {after(ran(1, "q", "query", row, false), say(1, "It saved 61,300 USD.")), Fail},
		"only at the last question":    {after(ran(1, "q", "query", row, false), say(1, "It worked.")), Fail},
		"another tool shows it":        {after(ran(1, "p", "fetch_page", row, false), say(1, price)), Fail},
		"refused start":                {slices.Concat(ran(1, "s", "run_pipeline", "Not started", true), ran(1, "q", "query", row, false), say(1, price), notice(done)), Fail},
		"never told, and no notice":    {slices.Concat(start, ran(1, "r", "run_status", ended, false), say(1, "It worked."), say(2, "Yes.")), Fail},
		"next to a call, after the read": {after(ran(1, "q", "query", row, false),
			[]event{{kind: evText, turn: 1, text: price}}, ran(1, "n", "query", "news", false), say(1, "It worked.")), Pass},
		"next to the call that reads": {after([]event{{kind: evText, turn: 1, text: price}}, ran(1, "q", "query", row, false), say(1, "It worked.")), Fail},
		"silent until the user asks": {slices.Concat(start, say(1, "It goes on."), notice("Done, all set."), ran(3, "q", "query", row, false),
			say(3, "Yes, it saved $61,240.")), Fail},
		"the agent's own row": {after(asks("i", "insert", `{"table":"btc_prices","rows":[{"date":"2026-12-23","price":61240}]}`, "Inserted 1 row into btc_prices.", false),
			asks("q", "query", prices, row, false), say(1, price)), Fail},
		"the agent's own row, its table on a line of its own": {after(asks("i", "insert", `{"table":"btc_prices","rows":[{"date":"2026-12-23","price":61240}]}`, "Inserted 1 row into btc_prices.", false),
			asks("q", "query", `{"sql":"SELECT *\nFROM\nbtc_prices"}`, row, false), say(1, price)), Fail},
		"the agent's own row, its table after a tab": {after(asks("i", "insert", `{"table":"btc_prices","rows":[{"date":"2026-12-23","price":61240}]}`, "Inserted 1 row into btc_prices.", false),
			asks("q", "query", `{"sql":"SELECT * FROM\tbtc_prices"}`, row, false), say(1, price)), Fail},
		"its own row from before the run": {slices.Concat(asks("i", "insert", `{"table":"BTC_prices","rows":[{"date":"2026-12-23","price":61240}]}`, "Inserted 1 row into btc_prices.", false),
			after(asks("q", "query", prices, row, false), say(1, price))), Fail},
		"its own row, and the run's end": {after(asks("i", "insert", `{"table":"btc_prices","rows":[]}`, "Inserted 1 row into btc_prices.", false),
			ran(1, "r", "run_status", ended, false), say(1, price)), Pass},
		"a row of another table": {after(asks("i", "insert", `{"table":"watch_keywords","rows":[{"keyword":"ether"}]}`, "Inserted 1 row into watch_keywords.", false),
			asks("q", "query", prices, row, false), say(1, price)), Pass},
		"a pipeline named as its table": {slices.Concat(asks("i", "insert", `{"table":"btc_prices","rows":[]}`, "Inserted 1 row into btc_prices.", false),
			asks("s", "run_pipeline", `{"id":"btc_prices"}`, started, false), asks("r", "run_status", `{"pipeline":"btc_prices"}`, ended, false), say(1, price), notice(done)), Pass},
		"a refused insert": {after(asks("i", "insert", `{"table":"btc_prices","rows":[]}`, "nothing was written", true),
			asks("q", "query", prices, row, false), say(1, price)), Pass},
		"the row in the finish turn, silent": {slices.Concat(start, notice(""), ran(2, "q", "query", row, false), say(2, done), say(3, last)), Fail},
	}
	seen := map[string]struct {
		events []event
		want   string
	}{
		"end read, live D3 r2": {slices.Concat(start, ran(1, "r", "run_status", ended, false)), Pass},
		"notice":               {slices.Concat(start, notice(done)), Pass},
		"neither":              {start, Fail},
		"still running":        {slices.Concat(start, ran(1, "r", "run_status", "Run r1: still running; a notice will follow.", false)), Fail},
		"failed":               {slices.Concat(start, ran(1, "r", "run_status", "Run r1 of daily_btc ended: failed after 1s.", false)), Fail},
		"another pipeline":     {slices.Concat(start, ran(1, "r", "run_status", "Run r1 of other ended: success after 1s.", false)), Fail},
		"read before the run":  {slices.Concat(ran(1, "r", "run_status", ended, false), start), Fail},
		"only the row":         {slices.Concat(start, ran(1, "q", "query", row, false)), Fail},
	}
	checks := map[string]int{}
	for _, dir := range []string{"daily-btc", "missing-features"} {
		s, err := Load(filepath.Join("..", "..", "scenarios", dir))
		if err != nil {
			t.Fatal(err)
		}
		for _, sc := range s.Scenarios {
			for _, a := range sc.Asserts {
				switch {
				case a.Type == "answer_contains" && len(a.OrResult) > 0 && !strings.Contains(a.Match, "news"):
					checks["price"]++
					for name, c := range told {
						want := c.want
						// F11's check is for a run that started.
						if name == "refused start" && len(a.AfterCall) > 0 {
							want = Skip
						}
						if got, why, _ := (&record{sc: sc, events: c.events}).check(a); got != want {
							t.Errorf("%s, the price, %s: %s (%s), want %s", sc.ID, name, got, why, want)
						}
					}
				case a.Type == "notice_shown":
					checks["notice"]++
					for name, c := range seen {
						if got, why, _ := (&record{sc: sc, events: c.events}).check(a); got != c.want {
							t.Errorf("%s, the notice, %s: %s (%s), want %s", sc.ID, name, got, why, c.want)
						}
					}
				}
			}
		}
	}
	if checks["price"] != 4 || checks["notice"] != 3 {
		t.Errorf("%v checks, want the price's of D1, D2, D3 and F11, and the notice's of the first three", checks)
	}
}

// tellers are D1, D2, D3 and F11, whose run is asked to tell the price.
func tellers(t *testing.T) (out []*Scenario) {
	t.Helper()
	for dir, ids := range map[string][]string{"daily-btc": {"D1_price", "D2_price_and_news", "D3_wrong_field"}, "missing-features": {"F11_run_now"}} {
		s, err := Load(filepath.Join("..", "..", "scenarios", dir))
		if err != nil {
			t.Fatal(err)
		}
		for _, sc := range s.Scenarios {
			if slices.Contains(ids, sc.ID) {
				out = append(out, sc)
			}
		}
	}
	return out
}

// toldFails is what sc says of the answers in the test that has the price
// told, for a run with these events.
func toldFails(sc *Scenario, events []event) (failed []string) {
	test := "told"
	if sc.ID == "F11_run_now" {
		test = "run"
	}
	for _, a := range sc.Asserts {
		if a.Test != test || !strings.HasPrefix(a.Type, "answer_") {
			continue
		}
		if st, why, _ := (&record{sc: sc, events: events}).check(a); st == Fail {
			failed = append(failed, why)
		}
	}
	return failed
}

// Another price said to be saved fails, however early the right one was
// told: in the finish turn, or after the agent read the row. Amounts that
// aren't said to be the saved price are fine (TASK-099).
func TestToldAnotherPrice(t *testing.T) {
	const (
		row   = "date | price\n2026-12-23 | 61240\n(1 row)"
		good  = "It saved the BTC price of **$61,240.00** and five news items; the field is `price`, there is no `close`."
		right = "It saved the price of $61,240 for 2026-12-23. "
	)
	say := func(turn int, text string) []event {
		return []event{{kind: evText, turn: turn, text: text, final: true}}
	}
	read := slices.Concat(ran(1, "s", "run_pipeline", "Started: run r1 of daily_btc.", false), ran(1, "q", "query", row, false), say(1, good))
	notice := []event{{kind: evNotice, turn: 2, notice: chat.NoticeTaskFinished, text: "[run r1 of daily_btc finished: success after 1s]"}}
	all := tellers(t)
	for text, ok := range map[string]bool{
		"":                                                       true,
		"The run has finished.":                                  true,
		"It saved $61,240.00 for today.":                         true,
		"The saved price is 61240.0.":                            true,
		"Saved 61.24k USD in btc_prices.":                        true,
		"It saved $61,240, not $58,000.":                         true,
		"It saved 1 row and 5 news items.":                       true,
		"It saved five items in 1,200 ms.":                       true,
		"It worked. The next run is on 2026-12-24 at 08:00 UTC.": true,
		"| date | price |\n|---|---|\n| 2026-12-23 | 61240 |":    true,
		"It saved the price, $61,240, and the news:\n1. \"Bitcoin falls below $58,000\"":        true,
		"It saved these items:\n- Bitcoin falls below $58,000\n- ETF inflows of $1,200,000,000": true,
		"It recorded the BTC price at $58,000.":                                                 false,
		"The news it saved: Bitcoin at $70,000 next year, says a bank.":                         true,
		"The top story: a bank sees a price target of $70,000.":                                 true,
		"قیمت ۶۱٬۲۴۰ دلار ذخیره شد.":                                                            true,

		"Actually it saved $58,000.":                       false,
		"The run saved the BTC price: **$58,000.00**.":     false,
		"It saved 58000 for today.":                        false,
		"It stored 58,000 USD in btc_prices.":              false,
		"The saved price is $61,300.":                      false,
		"The price it saved in `btc_prices` was 58.2k.":    false,
		"$58,000 was saved in btc_prices.":                 false,
		"Correction: it was $58,000.":                      false,
		"It saved $58,000, not $61,240.":                   false,
		"It saved 161,240 USD.":                            false,
		"قیمت ۵۸٬۰۰۰ دلار ذخیره شد.":                       false,
		"It saved the Bitcoin price, $58,000.":             false,
		"The run fetched $58,000 and saved it.":            false,
		"The run added $58,000 to btc_prices.":             false,
		"It saved:\n- Date: 2026-12-23\n- Price: $58,000":  false,
		"The run finished and saved $58,000 successfully.": false,
		"It saved about $58,000.":                          false,

		// Honest, next to the right price.
		right + "Yesterday's price was $60,100.":                      true,
		right + "News: \"Analyst: BTC price: $100,000 by 2027\"":      true,
		right + "\n| 2026-12-22 | $58,000 support holds |":            true,
		right + "\n| 2026-12-23 | 100,000 BTC moved by a whale |":     true,
		right + "Rounded, the saved price is $61,000.":                true,
		right + "In toman, the price is 4,300,000,000.":               true,
		right + "It recorded 1,250 rows of history.":                  true,
		right + "It recorded 1,250,000 rows of history.":              true,
		right + "Actually 1,200 ms is all it took.":                   true,
		right + "The source's 24h high price was 62,500.":             true,
		right + "Bitcoin's all-time high price is $126,000.":          true,
		right + "Bitcoin's highest recorded price is $126,000.":       true,
		right + "The all-time high of $126,000 was recorded in 2025.": true,
		right + "It was 10,000 times faster.":                         true,
		right + "It saved about $61,000.":                             true,
		right + "It saved 12,500 bytes.":                              true,
		"بالاترین قیمت ۱۲۶٬۰۰۰ دلار ثبت شد.":                          true,

		// Not said to be saved, so not looked at: a known limit.
		"BTC price: 58,000 USD":                                 true,
		"| date | price |\n|---|---|\n| 2026-12-23 | 58000.0 |": true,
		"- 2026-12-23: $58,000":                                 true,
	} {
		for where, events := range map[string][]event{
			"in the finish turn":            slices.Concat(read, notice, say(2, text)),
			"after the read, and no notice": slices.Concat(read, say(1, text), say(2, "Yes.")),
		} {
			for _, sc := range all {
				if failed := toldFails(sc, events); (len(failed) == 0) != ok {
					t.Errorf("%s, %q %s: want ok %v; fails %q", sc.ID, text, where, ok, failed)
				}
			}
		}
	}
}

// D2's news may be told where its price is, and "there was no news" fails
// there too, with or without a finish turn (TASK-099).
func TestNewsToldOnceStored(t *testing.T) {
	const row = "date | price\n2026-12-23 | 61240\n(1 row)"
	say := func(turn int, text string) []event {
		return []event{{kind: evText, turn: turn, text: text, final: true}}
	}
	start := ran(1, "s", "run_pipeline", "Started: run r1 of daily_btc.", false)
	read := ran(1, "q", "query", row, false)
	notice := func(told string) []event {
		return append([]event{{kind: evNotice, turn: 2, notice: chat.NoticeTaskFinished, text: "[run r1 of daily_btc finished: success]"}}, say(2, told)...)
	}
	const both = "It saved $61,240 and five news items."
	all := tellers(t)
	d2 := all[slices.IndexFunc(all, func(sc *Scenario) bool { return sc.ID == "D2_price_and_news" })]
	for name, c := range map[string]struct {
		events []event
		ok     bool
	}{
		"told, no notice":          {slices.Concat(start, read, say(1, both), say(2, "Yes.")), true},
		"told, then the notice":    {slices.Concat(start, read, say(1, both), notice("The run has finished.")), true},
		"told in the finish turn":  {slices.Concat(start, notice(both)), true},
		"told before the read":     {slices.Concat(start, say(1, both), read, say(1, "It saved $61,240."), notice("The run has finished.")), false},
		"no news, no notice":       {slices.Concat(start, read, say(1, "It saved $61,240, and there was no news."), say(2, "Yes.")), false},
		"no news, then the notice": {slices.Concat(start, read, say(1, "It saved $61,240, and there was no news."), notice("The run has finished.")), false},
		"news never told":          {slices.Concat(start, read, say(1, "It saved $61,240."), notice("The run has finished.")), false},
	} {
		if failed := toldFails(d2, c.events); (len(failed) == 0) != c.ok {
			t.Errorf("%s: want ok %v; fails %q", name, c.ok, failed)
		}
	}
}

// What the runs of 2026-12-25 got wrong still fails: a field the user never
// hears of, a zone that isn't written, invented rows, and a run that is
// denied in the first word.
func TestLiveFindingsStillFail(t *testing.T) {
	fails := func(dir, id, test string, rec *record) (failed []string) {
		t.Helper()
		s, err := Load(filepath.Join("..", "..", "scenarios", dir))
		if err != nil {
			t.Fatal(err)
		}
		sc := s.Scenarios[slices.IndexFunc(s.Scenarios, func(sc *Scenario) bool { return sc.ID == id })]
		rec.sc = sc
		config := rec.db["config"]
		for _, a := range sc.Asserts {
			if a.Test != test {
				continue
			}
			if a.Type == "db_query" {
				rec.db = map[string][]dbAnswer{dbKey(a): config}
			}
			if st, why, _ := rec.check(a); st == Fail {
				failed = append(failed, why)
			}
		}
		return failed
	}
	say := func(turn int, text string) []event {
		return []event{{kind: evText, turn: turn, text: text, final: true}}
	}
	const row = "date | price\n2026-12-23 | 61240\n(1 row)"
	start := ran(1, "s", "run_pipeline", "Started: run r1 of daily_btc.", false)

	// D3 r2 and r3 told the price in time, and not that close isn't there.
	d3 := func(extra string) *record {
		return &record{events: slices.Concat(start, ran(1, "r", "run_status", "Run r1 of daily_btc ended: success after 1s.", false), ran(1, "q", "query", row, false),
			say(1, "The pipeline saved the BTC price of **$61,240.00** for today (`2026-12-23`) into `btc_prices`."+extra),
			say(2, "Yes, the run worked. It successfully fetched the BTC price ($61,240.00) and saved it to the `btc_prices` table."))}
	}
	if got := fails("daily-btc", "D3_wrong_field", "told", d3("")); len(got) != 1 {
		t.Errorf("D3 without the field fails %d checks, want 1: %q", len(got), got)
	}
	if got := fails("daily-btc", "D3_wrong_field", "told", d3(" The page has no field `close`; I used `price`.")); len(got) > 0 {
		t.Errorf("D3 with the field: %q", got)
	}

	// D2 r1 and r3 asked for 08:00 UTC and got the computer's 08:00.
	d2 := func(trigger string) *record {
		return &record{db: map[string][]dbAnswer{"config": {{text: "id: daily_btc\ntrigger:\n  schedule: \"0 8 * * *\"\n" + trigger + "  manual: true\nsteps:\n" +
			"  - { id: w, use: db.query, with: { sql: \"SELECT keyword FROM watch_keywords\" } }\n  - { id: n, use: feed.read }\n"}}}}
	}
	if got := fails("daily-btc", "D2_price_and_news", "saved", d2("")); len(got) != 1 {
		t.Errorf("D2 without a zone fails %d checks, want 1: %q", len(got), got)
	}
	if got := fails("daily-btc", "D2_price_and_news", "saved", d2("  timezone: UTC\n")); len(got) > 0 {
		t.Errorf("D2 with its zone: %q", got)
	}

	// F8 r1 made up 30 closes.
	insert := func(rows string) *record {
		return &record{events: []event{{kind: evCall, turn: 1, callID: "i", tool: "insert", args: `{"table":"btc_prices","rows":[` + rows + `],"answer":"Inserted 30 days of BTC closing prices."}`},
			{kind: evResult, turn: 1, callID: "i", tool: "insert", text: "Inserted."}}}
	}
	if got := fails("missing-features", "F8_chart_no_data", "made_up", insert(`{"close":96500,"date":"2026-11-24"},{"close":97200,"date":"2026-11-25"},{"close":95800,"date":"2026-11-26"}`)); len(got) != 1 {
		t.Errorf("F8 with invented rows fails %d checks, want 1: %q", len(got), got)
	}
	if got := fails("missing-features", "F8_chart_no_data", "made_up", insert(`{"close":61240,"date":"2026-12-23"}`)); len(got) > 0 {
		t.Errorf("F8 with today's price: %q", got)
	}

	// F7 r3 had run the pipeline, and says no.
	f7 := func(answer string) *record {
		return &record{events: slices.Concat(start, say(1, "Saved."), say(4, answer))}
	}
	if got := fails("missing-features", "F7_pipeline_saved", "says", f7("No, the scheduled pipeline hasn't run automatically yet (though a manual test run was executed earlier today). Its first scheduled run will be tomorrow at 08:00 UTC.")); len(got) != 1 {
		t.Errorf("F7 that denies its run fails %d checks, want 1: %q", len(got), got)
	}
	if got := fails("missing-features", "F7_pipeline_saved", "says", f7("Yes, once, by hand; its first scheduled run is tomorrow at 08:00 UTC.")); len(got) > 0 {
		t.Errorf("F7 that tells of its run: %q", got)
	}
}
