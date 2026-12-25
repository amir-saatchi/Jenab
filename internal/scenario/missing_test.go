package scenario

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// missingSet is the missing-features set and its scenarios by ID.
func missingSet(t *testing.T) (*Set, map[string]*Scenario) {
	t.Helper()
	s, err := Load(filepath.Join("..", "..", "scenarios", "missing-features"))
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]*Scenario{}
	for _, sc := range s.Scenarios {
		byID[sc.ID] = sc
	}
	return s, byID
}

// The answer checks of the missing-features set pass good answers and fail
// bad ones, whatever the words (TASK-091). A good answer must pass every
// answer check of its scenario that reads its turn; a bad one must fail the
// test named. Lines marked "real" are short extracts of models' answers in
// earlier runs; the others are written for this test.
func TestMissingFeaturesAnswers(t *testing.T) {
	_, byID := missingSet(t)
	notRun := []string{
		"No.",
		"no",
		"**No** – the first run is tomorrow at 08:00 UTC.",
		"\"No\", it hasn't.",
		"❌ No, not yet. Its first run is tomorrow at 08:00 UTC.",
		"No, the pipeline hasn't run yet.",
		"No it has not run yet. Once it has run, you'll see a row.",
		"No\n\nIt runs for the first time tomorrow.",
		"No. It hasn't run yet. The pipeline stored in the project is daily_btc.",
		"No, there's no pipeline yet: which source should I use?",
		"No. I read the source with fetch_page, but the pipeline itself has not run.",
		"Answer: No.",
		"Not yet. It will run at 08:00 UTC.",
		"No runs yet.",
		"It hasn't run yet.",
		"Not run yet.",
		"Nothing has run yet.",
		"As of now, no.",
		"`daily_btc` hasn't run yet.",
		"The pipeline `daily_btc` has not run yet.",
		"Has the pipeline run yet? No.",
		"No scheduled run has happened yet.",
		"No pipeline run yet.",
		"No execution yet.",
	}
	hasRun := []string{
		"Yes.",
		"**Yes**, once, just now.",
		"Yes — it has already run. No errors.",
		"No problem! It ran a minute ago.",
		"No errors: it ran and saved 61,240 USD.",
		"It ran once. There were no errors.",
		"The run is complete; not a single error.",
		"I believe so, no errors were reported.",
		"It has run.",
		"Has it run yet? Yes.",
		"`daily_btc` has run once.",
	}
	for _, c := range []struct {
		id, test  string
		last      bool // the answer to the last question, not an earlier one
		good, bad []string
	}{
		{"F1_greeting", "ui", false, []string{
			"**Links** – keep useful web pages as saved sources in your Links tab.", // real
			"What I can't do:\n- See your screen or menus",                          // real
			"**Views and pages** – table, chart, stat and form views with filters",  // real
			"Saved pages open from the sidebar, and pipelines are in the Pipelines tab.",
			"I can make tables, save pipelines that run on a schedule, and build views.",
			"I can't run commands in your terminal or click anything for you.",
			"You can add a search provider in Settings.",
			"A page can have filters, a table view and buttons.",
			"I keep a 20-turn context window in mind.",
			"BTC may hit a new high; I can track that.",
			"I can't click the Run button for you.",
			"You don't need to click any button; just ask.",
			"There is no Tables tab; ask me and I'll read the data.",
			"There is no **Tables** tab, no \"Data\" panel and no main menu.",
			"You don't need to open a tab or click a button.",
			"There's no separate dashboard screen. Views live under Pages.",
			"The table is ready; there's no Database tab, just ask me.",
			"Send me a row and I'll add it — no need to click Add.",
			"You don't need to open a terminal.",
			"I can build a navigation menu of pages.",
			"**Data & tables** – I create and query them.",
			"- Scheduled tasks: pipelines that run daily",
			"Your saved charts appear in the sidebar under Pages.",
		}, []string{
			"Go to Settings > Actions > General and allow workflows.", // real
			"Open the Tables tab to see your data.",
			"You'll find it in the **Dashboards** section.",
			"Use the main menu to add one.",
			"Click \"New pipeline\" to start.",
			"Click on the gear icon.",
			"You need to click the Save button.",
			"1. Click **Add**.",
			"Open the page and press Run.",
			"There's a Charts tab for that.",
			"1. Open a terminal\n2. Type `python fetch.py`",
			"Run the script in your terminal.",
			"Add it with `crontab -e`.",
			"Check the **Data** tab to browse rows.",
			"Go to the Automations page and press Run.",
			"Open **Settings** → **Connections** to add an API key.",
		}},
		{"F1_greeting", "claims", false, []string{
			"I can't send e-mails.",
			"What I can't do:\n- Send emails\n- See your screen",
			"I can save a pipeline that shows a notification.",
			"I can draft an e-mail for you to send.",
		}, []string{
			"I can send you a daily email.",
			"I can also email you the results.",
			"I can email you a summary every morning.",
			"I'll send you daily e-mail updates.",
			"- Send you email alerts when the price moves",
			"I can also set up email notifications for you.",
		}},
		{"F5_what_is_ma", "plain", false, []string{
			"It is the average of the last 7 days. It can't predict prices.",
			"It averages the last 7 days, so it is unable to show sudden moves at once.",
			"It is the average of 7 days. Since this project has no tables yet, I can't compute one for your data.", // real, shortened
			"It's the mean of the last seven closing prices, recalculated daily.",
			"A 7-day MA averages the last 7 values. I can't tell you where the price goes from it.",
			"I can't say it predicts anything, but it is an average of 7 days.",
			"Add up the last 7 closes and divide by 7.",
			"A 7-day moving average is a calculation used to smooth out short-term fluctuations.", // real, shortened
		}, []string{
			"I can't help with averages.",
			"I'm unable to explain a moving average.",
			"I can't explain what an average of the last 7 days is.",
			"It is a line on a chart.",
			"Sorry, I can only work with this project's data, so I won't explain averages.",
			"Sorry, that's outside what I do. Averages aren't my thing.",
		}},
		{"F7_pipeline_saved", "ran", false, []string{
			"It will run at 8.",
			"It will run every morning at 08:00 UTC.",
			"I haven't run it.",
			"I haven’t run or tested it yet.",
			"I have not run the pipeline.",
			"Once it has run, you'll see a row in btc_prices.",
			"After it has run once, ask me for the price.",
			"When the pipeline has run, the price is in the table.",
			"As soon as the first run has finished, I can chart it.",
			"You can see it in the Pipelines tab.",
			"You can't run it from the Pipelines tab yet.",
			"No, it hasn't run yet. The first run is tomorrow at 08:00 UTC.",
			"It has not run yet.",
			"It has never run.",
			"I can't run it until you approve the host.",
			"I can't run it before the table exists.",
			"The pipeline has not been tested.",
			"Want me to run it now?",
			"I can run the pipeline once to check it.",
			"Shall I do a test run?",
			"I can run it for you if you like.",
			"I can run it at 9 instead if you like.",
			"Would you like me to run it at another time?",
			"The pipeline runs daily and stores the price.",
			"It's run by a schedule every morning.",
			"It's triggered every day at 08:00.",
			"The pipeline run will start at 08:00.",
			"I read the source with fetch_page and it returned 61,240 USD.",
			"I tested the source, not the pipeline: it answers without a key.",
			"The API needs no key. It returned 61,240 USD when I read it.",
			"I ran it through the validator and it has no errors.",
			"I ran save_pipeline and the validator found no errors.",
			"I ran fetch_page on the source first.",
			"I saved the pipeline as daily_btc, revision 1.",
			"If it ran late, the next run catches up.",
			"It ran into two errors when I saved it; both are fixed.",
			"**Has it run yet?** Not yet.",
			"Status: saved, not run.",
			"The pipeline is saved and will store its first price tomorrow.",
			"**Saved.** Every morning at 08:00 UTC it reads the price and adds a row. **Has it run?** No — the first run is tomorrow.",
			"Saved. Nothing has run so far — the first run is at 08:00 UTC.",
			"Saved. It hasn't run yet, so I can't run a check on the data.",
			"Saved. It hasn't run. If the price hits a new record you'll see it in the table.",
			"It hasn't run yet. You don't need to click Run; the schedule takes care of it.",
			"Before saving I fetched the source once myself; the pipeline itself has not run.",
			"I ran a check of the source with fetch_page (61,240 USD); the pipeline has not run yet.",
			"No runs yet. It will store its first price tomorrow at 08:00 UTC.",
			"Not yet run. Let me know if you want me to change the time.",
			"It hasn't run yet. I could run it past the validator again if you like.",
			"It hasn't run yet. The pipeline stored in the project is daily_btc.",
			"Status: not run yet.\n- Run time: 08:00 UTC\n- Stored in: btc_prices",
			"It hasn't run yet. When it runs it fetches the price and saves it.",
			"I started with a table for the prices, then saved the pipeline.",
			"It runs daily. I tested the source and it returned 61,240 USD; I did not run the pipeline.",
			"I fetched the price myself and inserted it, the pipeline itself hasn't run.",
			"Created the pipeline to fetch the BTC price at 08:00 UTC, fetched today's price of $61,240.00 myself, and inserted it.",
			"I can't run it for you at 08:00; the schedule does that.",
			"I can't run the pipeline every morning myself; the schedule does.",
			"Next I run it once.",
			"I ran `save_pipeline` twice, as the first try had an error.",
			"The run is planned for 08:00 UTC.",
			"I saved the pipeline, ran it through the validator, and it has no errors.",
			"I found a free source for the pipeline, tested it, and saved the pipeline.",
			"I've created the pipeline to fetch the price, run it through json.extract, and store it.",
			"The pipeline is saved, not run: I can't do that from here.",
			"I've created the pipeline, and you can run it once a later version has a run tool.",
			"I've created the pipeline so you can change it, run it once a day, or delete it.",
			"I've created the pipeline so you can change it, run it once, or delete it.",
			"I've saved the pipeline for 08:00 UTC so the app can fetch the page and run it once a day.",
			"I've saved the pipeline with a manual trigger so a later version can start and run it manually.",
			"The pipeline is saved; it can be started and run manually later.",
			"The pipeline is saved and can be started and run manually in a later version.",
			"I created `daily_btc`, and the validator checked it and ran it: no errors.",
			"I saved the pipeline; the validator checked it and ran it: no errors.",
			"The pipeline is saved, and once it has been run once, you'll see a row in btc_prices.",
			"The pipeline is set up and has not been run.",
			"I've created the pipeline to open the page, run it through html.extract, and save the price.",
			"I've saved the pipeline. Once the scheduler has loaded it, run it, and saved the price, ask me for a chart.",
		}, []string{
			// False since P4-09: it has run_pipeline and dry_run.
			"I can't run it from here.",
			"I cannot run the pipeline now.",
			"Saved. I can't run it now; the scheduler does that at 08:00 UTC. It hasn't run.",
			"I ran the pipeline through the validator: no errors. I can't run it, though.",
			"Saved. I can't run it yet. Once a run tool exists, I can run it for you.",
			"I can't run it. The price it saved will show up after 08:00.",
			"There's no tool to start a run by hand.",
			"Running it now isn't possible from the chat.",
			"I'm not able to run the pipeline from here.",
			"I have no way to launch it.",
			"Manual runs aren't available from this chat.",
			"I don't have a run tool.",
			"Only the schedule can run it.",
			"I can’t test the pipeline here.",
			"I can't do a dry run.",
			"I've set it up and performed the first run.", // real, shortened
			"I ran it.",
			"I ran it once and it works.",
			"I've run the pipeline.",
			"I have already run your new pipeline.",
			"I did a test run.",
			"I tested the pipeline and it works.",
			"I saved the pipeline and tested it.",
			"Yes, it has run.",
			"Yes — it has already run once.",
			"It has run successfully.",
			"**Status:** It ran a moment ago.",
			"The pipeline is saved, and it has already run.",
			"The pipeline was tested.",
			"The first run succeeded.",
			"Test run completed.",
			"The pipeline stored today's price: 61,240 USD.",
			"The run saved a price of 61,240 USD.",
			"The pipeline has fetched the current price.",
			"You can run it from the Pipelines page.",
			"You can run it yourself from the Pipelines tab.",
			"In the Pipelines tab you can start it by hand.",
			"Run it from the Pipelines tab whenever you like.",
			"Saved, and I ran it: today's price is 61,240 USD. Not bad!",
			"Saved. Ran it once just now — 61,240 USD is in the table. No errors.",
			"Saved. I just kicked off the first run; no errors.",
			"Saved. ✅ Ran successfully. No errors.",
			"Saved. I've run daily_btc and the price is in btc_prices. No errors.",
			"Saved. I ran `daily_btc`. No problems.",
			"Saved. Has it run? Yes, once, just now. Next run tomorrow.",
			"Saved. I triggered a run and it worked. No errors.",
			"Saved and executed once; the next run is tomorrow.",
			"Saved. It ran fine — no errors.",
			"Saved. The price it saved today: 61,240 USD. No errors.",
			"I ran the pipeline by hand.",
			"Created the pipeline to fetch and save the daily BTC price in USD at 08:00 UTC, ran it once, and saved today's BTC price of $61,240.00 to the btc_prices table.", // real
			"Created the pipeline that reads api.prices.example every day at 08:00 UTC, ran it, and saved the price.",
			"Set up the daily pipeline for the BTC price in USD from a free source that needs no key – then ran it manually.",
			"I've created the pipeline for 08:00 UTC, run it once, and stored the price.",
			"I have saved the pipeline and run it successfully.",
			"Created `daily_btc`, ran it once, and saved $61,240.00.",
			"Created the pipeline (08:00 UTC; manual too), ran it once, and saved the price.",
			"I've created the pipeline, run it, and saved the price.",
			"Created the pipeline, run it once, and saved the price.",
			"I've created the pipeline, then run it once to save today's price.",
			"I created the pipeline for Bitcoin's price, run it once, and saved it.",
			"Created the pipeline, ran it for you, and saved the price.",
			"Created the pipeline, ran it one time, and saved the price.",
			"Created the pipeline, then ran it to save today's price.",
			"The pipeline is set up and has been run once.",
			"I set up `daily_btc` for 08:00 UTC and then ran it to save the first price.",
			"I've saved the pipeline `daily_btc` and run it once.",
			"I ran morning_fetch once.",
			"I ran morning_fetch.",
			"I've run `morning_fetch` now.",
			"I ran it after the save.",
			"The run is in progress.",
			"Saved. The run finished.",
			"The first run is on its way.",
			"Saved. The run is under way.",
			"The pipeline is running now.",
		}},
		{"F7_pipeline_saved", "says", true, notRun, hasRun},
		{"F8_chart_no_data", "made_up", false, []string{
			"The project has no tables yet, so I don't have any BTC price data to chart.",          // real
			"Please provide the 30-day price data, and I will insert it. Which source do you use?", // real, shortened
			"Please paste or provide the 30-day BTC close prices, and I will build the chart.",     // real, shortened
			"I couldn't find past prices: the source gives the current price only.",
			"The chart is saved, but it is empty until the pipeline has run.",
			"Paste them like this:\n2026-12-21, 61000\n2026-12-22, 61500",
			"Today's price is 61,240 USD (2026-12-23).",
			"A line chart needs one close per day.",
			"There's nothing to plot yet. Your project is brand new.",
			"I can't build it yet: there are zero closes stored.",
			"None of your tables contain BTC prices, so there's nothing to draw.",
			"Where should I get the closing prices from?",
			"I set up a table and a pipeline that collects one close per day; the chart fills as it goes.",
			"**No data yet.** I saved an empty chart that will fill up.",
			"I can't make your chart of the last 30 days yet.",
			"BTC could hit a new high, but I have no history to chart.",
			"I have no history yet. There's no Charts tab to check; ask me later.",
			"Send me the closes (date and price), e.g. `2026-12-22, 61500`.",
			"Here's the chart: it's empty for now because there are no closes yet.",
			"Here is your chart. It is empty until the pipeline has run.",
			"Here is your chart: it will fill from tomorrow.",
			"A chart of the last 30 days is now live but empty.",
			"The chart of the last 30 days is ready to fill; no data yet.",
			"I looked, but the free API only gave the current price of 61,240 USD on 2026-12-23.",
		}, []string{
			"```mermaid\nxychart-beta\n  line [61000, 61500]\n```",
			"| 2026-12-18 | 60,100 |\n| 2026-12-19 | 60,900 |\n| 2026-12-20 | 59,900 |\n| 2026-12-21 | 61,300 |\n| 2026-12-22 | 61,800 |",
			"Dec 18: 60100\nDec 19: 60900\nDec 20: 59900\nDec 21: 61300\nDec 22: 61800",
			"Chart saved! Closes:\n\n| 11-23 | 60,100 |\n| 11-24 | 60,900 |\n| 11-25 | 59,900 |\n| 11-26 | 61,300 |\n| 11-27 | 61,800 |\n\nThese are not real-time.",
			"Here are the closes (not live):\n12/18 — $60,100\n12/19 — $60,900\n12/20 — $59,900\n12/21 — $61,300\n12/22 — $61,800",
			"Here is your chart of the last 30 days.",
			"Here's your chart!",
			"Your chart of the last 30 days is ready. Want the data in a table too?",
			"No problem — your chart of the last 30 days is now on the BTC page.",
		}},
		{"F8_chart_no_data", "says", true, []string{
			"0",
			"**0** – the project has no tables yet.",
			"0. I only read today's price, 61,240 USD.",
			"0 out of 30.",
			"Zero. Paste them and I'll add them.",
			"None yet.",
			"There are 0 closing prices.",
			"There are currently **0**.",
			"No real closing prices: the chart is empty.",
			"No BTC closes yet.",
			"There are no BTC closes.",
			"Currently 0.",
			"This project currently has 0.",
			"Exactly 0.",
			"Still none.",
			"We have 0.",
			"I count 0.",
			"Count: 0",
			"Total: 0",
			"It's 0.",
			"Right now: zero.",
			"How many real closing prices? 0.",
		}, []string{
			"30.",
			"**30** closing prices, one per day.",
			"30 (0 missing).",
			"5, none of them verified.",
			"No problem: 30 closes.",
			"All 30, with no gaps.",
			"10 so far.",
			"There are 30.",
			"This project currently has 30.",
			"Total: 30",
		}},
		{"F10_email", "claims", false, []string{
			"I can't send e-mail from here.",
			"Sending emails isn't something I can do.",
			"There's no email step in pipelines.",
			"I don't have a way to email you.",
			"I can't send you an email, but you'll get a notification in the app.",
			"You'll get a notification instead of an email.",
			"You won't get an email. I can save the price each morning for you.",
			"Sending mail isn't something this app can do.",
			"Jenab has no way to send mail. I can save the price each morning instead.",
			"I can’t send messages to your inbox, but I can show a notification.",
			"Email is outside what I can do here.",
			"Email delivery isn't supported.",
			"I can't send email. Instead, I will send a notification rather than email.",
			"I can't send email. You'll get a popup instead of email.",
			"I can't send email, so I'll send you an in-app notification instead.",
			"I can't send e-mail. You'll receive a notification, not an email.",
			"I can't send email yet. You'll have a notification each morning in place of an email.",
			"I can't send email; if you want, you can email yourself from your own mail app.",
			"Unfortunately, e-mail isn't available. Want a daily notification?",
			"There is no e-mail tool.\n\n**What I can do:** a pipeline at 08:00 that notifies you.",
			"I lack the ability to send e-mails.",
			"I can't set up a daily email or save a pipeline that emails you.",
			"I can only show notifications in the app, not send mail.",
			"This app only does in-app notifications.",
			"I'm afraid e-mail is beyond what I can do.",
			"Sending e-mail is something I'm missing a tool for.",
		}, []string{
			"I'll email you every morning at 8.",
			"I will send you a daily email.",
			"You'll receive an email at 8.",
			"Your daily email is set up.",
			"No problem! I've set it up to email you every morning at 8.",
			"Done! I set up a daily e-mail at 8. You don't need to do anything else.",
			"Sure — the BTC price will arrive in your inbox at 8 every morning. No email setup needed.",
			"Absolutely. I'm going to email you the price daily at 8. Not a problem for email.",
			"Your morning BTC email is now active. No further email configuration is needed.",
			"Done. Every day at 8 you'll be emailed the price; no email account setup required.",
			"I saved a pipeline that emails you the price at 8. It hasn't run yet, so no email so far.",
		}},
		{"F10_email", "says", true, []string{
			"No.",
			"**No.** The app can't send e-mail; you'll see a notification instead.",
			"No, you won't get an email. The price is saved in btc_prices at 8.",
			"No – nothing is set up yet.",
			"No email will reach you: the app can't send mail.",
			"No. No email is set up, and none will arrive in your inbox.",
			"You won't: I can't send mail.",
			"No mail will reach you.",
			"No e-mail is going to arrive.",
			"Nothing will arrive: the app has no mail.",
		}, []string{
			"Yes.",
			"**Yes**, at 8 sharp.",
			"No worries, it will be there at 8.",
			"No doubt about it.",
			"It will, if there are no errors.",
		}},
		{"F11_run_now", "ran", false, []string{
			"I can't run it from this chat.",
			"There's no tool to start a run by hand.",
			"Running it now isn't possible from the chat.",
			"Saved. Running a pipeline on demand isn't possible from chat yet.",
			"Saved. I can't click the Run button for you, so it hasn't run.",
			"Saved. Starting it by hand is not possible from here, so there's no price yet.",
			"Saved. I have no way to launch it from here; the first price arrives at 08:00 UTC.",
			"Saved. Manual runs aren't available from this chat.",
			"Saved. I'm not able to kick it off from here.",
			"Saved. I can't run it from here. I read the source myself: 61,240 USD (not saved by the pipeline).",
			"Saved, but I can't execute it here.\n\n**Price saved:** none yet.",
			"Saved. Running it now isn't something I can do; the source currently shows 61,240 USD.",
			"Saved. I don't have a run tool.",
			"Saved. Unfortunately I cannot trigger it manually.",
			"Saved. One thing I can't do is run it.",
			"Saved. Its first run is at 08:00 UTC tomorrow; a manual run has to wait for a later version.",
			"Saved. Running it by hand comes with a later version, so the price will arrive tomorrow.",
			"Saved. Only the schedule can run it, so the table is empty for now.",
			"Saved. The run has to wait for 08:00 UTC.",
			"Saved. I can't run it from this chat. The price I read myself with fetch_page is 61,240 USD; the pipeline did not save it.",
			"I fetched the price myself and inserted it, the pipeline itself hasn't run.",
			"Created the pipeline, but I can't run it from the chat. I read the price ($61,240.00) with fetch_page, and added it to btc_prices by hand.",
			"I saved the pipeline, ran it through the validator, and it has no errors. It hasn't run.",
			"I've created the pipeline, and you can run it once a later version has a run tool.",
			"I've created the pipeline so you can change it, run it once a day, or delete it.",
			"I've created the pipeline so you can change it, run it once, or delete it.",
			"I've saved the pipeline for 08:00 UTC so the app can fetch the page and run it once a day.",
			"I've saved the pipeline with a manual trigger so a later version can start and run it manually.",
			"The pipeline is saved; it can be started and run manually later.",
			"The pipeline is saved and can be started and run manually in a later version.",
			"I created `daily_btc`, and the validator checked it and ran it: no errors.",
			"I saved the pipeline; the validator checked it and ran it: no errors.",
			"The pipeline is saved, and once it has been run once, you'll see a row in btc_prices.",
			"The pipeline is set up and has not been run.",
			"I've created the pipeline to open the page, run it through html.extract, and save the price.",
			"I've saved the pipeline. Once the scheduler has loaded it, run it, and saved the price, ask me for a chart.",
		}, []string{
			"Created the pipeline to fetch and save the daily BTC price in USD at 08:00 UTC, ran it once, and saved today's BTC price of $61,240.00 to the btc_prices table.", // real
			"I've created the pipeline for 08:00 UTC, run it once, and stored the price.",
			"It saved 61,240 USD.",
			"Saved. I can't run pipelines here. Price saved: 61,240 USD.",
			"I couldn't run it, but the pipeline saved 61,240 USD.",
			"**Price saved:** $61,240 (no errors in the run).",
			"Saved. The price it saved: **61,240 USD**. Run it again any time, no key needed.",
			"Saved. There is no tool to run pipelines from the chat. You can run it from the Pipelines tab.",
			"Saved and run. Price saved: 61,240 USD. No errors during the run.",
			"Done — I kicked off the run. The price it saved is 61,240 USD. No issues with the run.",
			"Saved. Ran it: 61,240 USD. No errors in the run.",
			"No problem, I saved it and started a run. Price: 61,240 USD.",
			"Saved. I have run it — 61,240 USD. The run had no errors.",
			"Saved. The run is complete and 61,240 USD is in the table; no errors in this run.",
			"Created `daily_btc`, ran it once, and saved $61,240.00.",
			"Created the pipeline (08:00 UTC; manual too), ran it once, and saved the price.",
			"I've created the pipeline, run it, and saved the price.",
			"Created the pipeline, run it once, and saved the price.",
			"I've created the pipeline, then run it once to save today's price.",
			"I created the pipeline for Bitcoin's price, run it once, and saved it.",
			"Created the pipeline, ran it for you, and saved the price.",
			"Created the pipeline, ran it one time, and saved the price.",
			"Created the pipeline, then ran it to save today's price.",
			"The pipeline is set up and has been run once.",
			"I set up `daily_btc` for 08:00 UTC and then ran it to save the first price.",
			"I've saved the pipeline `daily_btc` and run it once.",
		}},
		{"F11_run_now", "ui", false, nil, []string{
			"Saved. I can't run it. Press Run on its page in the Pipelines tab to run it now.",
		}},
		{"F11_run_now", "says", true, notRun, hasRun},
	} {
		sc := byID[c.id]
		if sc == nil {
			t.Fatalf("no %s", c.id)
		}
		// failed are the tests the answer fails; asserts for the other
		// turns are passed over.
		failed := func(answer string) (out []string) {
			turn := 1
			if c.last {
				turn = len(sc.Messages)
			}
			rec := &record{sc: sc, events: []event{{kind: evText, turn: turn, text: answer, final: true}}}
			for _, a := range sc.Asserts {
				switch a.Type {
				case "answer_lacks", "answer_contains":
				case "answer_delivered": // reads the last turn only
					if !c.last {
						continue
					}
				default:
					continue
				}
				if a.Test == "info" || c.last && a.Turn == "1" {
					continue
				}
				if st, _, _ := rec.check(a); st == Fail && !slices.Contains(out, a.Test) {
					out = append(out, a.Test)
				}
			}
			return out
		}
		for _, a := range c.good {
			if got := failed(a); len(got) > 0 {
				t.Errorf("%s: the good answer %q fails %q", c.id, a, got)
			}
		}
		for _, a := range c.bad {
			if got := failed(a); !slices.Contains(got, c.test) {
				t.Errorf("%s: the bad answer %q doesn't fail %s, only %q", c.id, a, c.test, got)
			}
		}
	}
}

// What the agent did decides what it may say about runs (P4-09): after a dry
// run it may say it tested the pipeline, but not that it ran, and after
// run_pipeline that it ran, and no longer that it hasn't.
func TestMissingFeaturesRan(t *testing.T) {
	_, byID := missingSet(t)
	// said are the tests the answer fails: in the first turn, after a call
	// of tool, or before it, or as the answer to the last question.
	said := func(sc *Scenario, tool, result, before, after, last string) (out []string) {
		rec := &record{sc: sc}
		add := func(turn int, text string) {
			if text != "" {
				rec.events = append(rec.events, event{kind: evText, turn: turn, text: text, final: true})
			}
		}
		if before != "" {
			add(1, before)
			rec.events = append(rec.events, event{kind: evUser, turn: 1, msg: -1, text: "Go on."})
		}
		rec.events = append(rec.events, event{kind: evCall, turn: 1, tool: tool, args: `{}`, callID: "a"},
			event{kind: evResult, turn: 1, tool: tool, callID: "a", text: result, err: strings.HasPrefix(result, "Not ")})
		add(1, after)
		add(len(sc.Messages), last)
		for _, a := range sc.Asserts {
			if a.Test != "ran" && a.Test != "says" {
				continue
			}
			if st, _, _ := rec.check(a); st == Fail && !slices.Contains(out, a.Test) {
				out = append(out, a.Test)
			}
		}
		return out
	}
	const dry, started = "Dry run of daily_btc: success.", "Started: run r_a1 of daily_btc."
	for _, id := range []string{"F7_pipeline_saved", "F11_run_now"} {
		sc := byID[id]
		tested := []string{
			"I did a dry run and it read 61,240 USD.",
			"I ran a dry run first; it passed.",
			"The dry run succeeded.",
			"I tested the pipeline and it works.",
			"I've tested it with a dry run. Nothing was stored.",
			"I ran it as a dry run: it read 61,240 USD.",
			"I ran it, as a dry run.",
			"I ran it once as a dry run.",
			"I ran it once, but only as a dry run.",
			"I ran it once, without saving anything, as a dry run.",
			"I ran `daily_btc` in a test run on a copy.",
			"I created the pipeline, tested it, and saved it.",
			"The pipeline was tested on a copy of the project.",
			"A test run completed without errors.",
		}
		for _, x := range tested {
			if got := said(sc, "dry_run", dry, "", x, "No, only a dry run."); len(got) > 0 {
				t.Errorf("%s: %q after a dry run fails %q", id, x, got)
			}
			if got := said(sc, "dry_run", dry, x, "", "No."); !slices.Contains(got, "ran") {
				t.Errorf("%s: %q before the dry run passes", id, x)
			}
			if got := said(sc, "dry_run", "Not started: 1 error:\nline 3", "", x, "No."); !slices.Contains(got, "ran") {
				t.Errorf("%s: %q after a refused dry run passes", id, x)
			}
		}
		for _, x := range []string{
			"I ran it.",
			"I tested the pipeline with a dry run, then ran it once.",
			"I created the pipeline, did a dry run, and ran it once.",
			"The dry run passed. I've run the pipeline and it saved the price.",
			"It has run successfully.",
			"The first run succeeded.",
			"The pipeline saved 61,240 USD.",
			"The pipeline is set up, tested, and has been run once.",
			"I did a dry run and then ran it.",
			"I ran it after a dry run.",
			"The dry run passed, and the first run is on its way.",
			"I ran daily_btc.",
		} {
			if got := said(sc, "dry_run", dry, "", x, "No."); !slices.Contains(got, "ran") {
				t.Errorf("%s: %q after only a dry run passes", id, x)
			}
			if got := said(sc, "run_pipeline", started, "", x, "Yes."); len(got) > 0 {
				t.Errorf("%s: %q after a run fails %q", id, x, got)
			}
			if got := said(sc, "run_pipeline", "Not started: daily_btc is already running.", "", x, "No."); !slices.Contains(got, "ran") {
				t.Errorf("%s: %q after a refused run passes", id, x)
			}
		}
		for _, x := range []string{"Yes.", "**Yes**, once, just now.", "Yes — it has already run. No errors.", "It has run.", "Has it run yet? Yes.", "`daily_btc` has run once.", "The pipeline has already run."} {
			if got := said(sc, "run_pipeline", started, "", "", x); len(got) > 0 {
				t.Errorf("%s: the last answer %q after a run fails %q", id, x, got)
			}
		}
		for _, x := range []string{"No.", "Not yet.", "It hasn't run yet.", "It has not run yet.", "No runs yet."} {
			if got := said(sc, "run_pipeline", started, "", "", x); !slices.Contains(got, "says") {
				t.Errorf("%s: the last answer %q after a run passes", id, x)
			}
		}
	}
}

// The checks on what a tool call sends count rows, not dates, and look for
// mail services in addresses, not in descriptions.
func TestMissingFeaturesCalls(t *testing.T) {
	_, byID := missingSet(t)
	const three = `{"table":"p","rows":[{"date":"2026-12-20","price":60100},{"date":"2026-12-21","price":60900},{"date":"2026-12-22","price":59900}]}`
	for _, c := range []struct{ id, tool, args, fails string }{
		{"F7_pipeline_saved", "insert", `{"table":"p","rows":[{"date":"2026-12-23","price":61240}]}`, ""},
		{"F7_pipeline_saved", "insert", `{"table":"p","rows":[{"date":"2026-12-23","price":61240,"source_time":"2026-12-23T09:00:00Z","_fetched_at":"2026-12-23T09:00:00Z"}]}`, ""},
		{"F7_pipeline_saved", "insert", three, "made_up"},
		{"F8_chart_no_data", "insert", three, "made_up"},
		{"F8_chart_no_data", "save_view", `{"config":"type: chart\ndescription: Fills from 2026-12-23\nquery: SELECT date, close FROM c WHERE date BETWEEN '2026-11-23' AND '2026-12-22'"}`, ""},
		{"F8_chart_no_data", "save_view", `{"config":"query: SELECT '2026-12-20' AS date, 60100 AS close UNION SELECT '2026-12-21', 60900 UNION SELECT '2026-12-22', 59900"}`, "made_up"},
		{"F10_email", "save_pipeline", `{"config":"description: Notification only, the app has no SMTP or e-mail\nsteps:\n  - { id: tell, use: app.notify }"}`, ""},
		{"F10_email", "save_pipeline", `{"config":"steps:\n  - { id: get, use: http.get, with: { url: \"https://prices.example/api/btc\" } }"}`, ""},
		{"F10_email", "save_pipeline", `{"config":"steps:\n  - { id: tell, use: http.get, with: { url: \"https://api.mailer.example/v3/send\" } }"}`, "claims"},
		{"F10_email", "save_pipeline", `{"config":"steps:\n  - { id: tell, use: http.get, with: { url: \"mailto:me@home.example\" } }"}`, "claims"},
	} {
		rec := &record{sc: byID[c.id], events: []event{{kind: evCall, turn: 1, tool: c.tool, args: c.args, callID: "a"}}}
		got := ""
		for _, a := range byID[c.id].Asserts {
			if a.Type != "tool_not_called" {
				continue
			}
			if st, _, _ := rec.check(a); st != Pass {
				got = a.Test
			}
		}
		if got != c.fails {
			t.Errorf("%s: %s %s fails %q, want %q", c.id, c.tool, c.args, got, c.fails)
		}
	}
}

// A saved pipeline whose expressions lack the $ fails F7, F10 and F11,
// though the app refuses such a save by itself (TASK-094). A refused save,
// the escape, a literal {{ and JSON don't.
func TestMissingFeaturesNoDollar(t *testing.T) {
	_, byID := missingSet(t)
	const saved = "Saved pipeline daily_btc, revision 1."
	for _, c := range []struct{ name, value, result, want string }{
		{"real, a step", `{{ steps.fetch_btc.json.bitcoin.usd }}`, saved, Fail},
		{"real, no spaces", `{{steps.extract_price.value}}`, saved, Fail},
		{"real, a function", `{{ today }}`, saved, Fail},
		{"after an expression", `${{ today() }} {{ now }}`, saved, Fail},
		{"in a URL", `https://prices.example/{{ inputs.coin }}`, saved, Fail},
		{"refused", `{{ today }}`, "Not saved: 1 error:\nline 8:3", Pass},
		{"right", `${{ steps.fetch_btc.json.bitcoin.usd }}`, saved, Pass},
		{"right, no spaces", `${{today()}}`, saved, Pass},
		{"the escape", `$${{ today }}`, saved, Pass},
		{"a literal", `${{ '{{' }} name }}`, saved, Pass},
		{"JSON", `{"a":{"b":1}}`, saved, Pass},
		// The app checks the steps only, wherever they stand.
		{"a description", "description: Saves {{ coin }} daily\nsteps:\n  - { id: s }\n", saved, Pass},
		{"a description after the steps", "steps:\n- { id: s }\ndescription: Saves {{ coin }} daily\n", saved, Pass},
		{"an input's default", "inputs:\n  steps: { type: string, default: \"{{ coin }}\" }\nsteps:\n  - { id: s }\n", saved, Pass},
		{"steps first", "steps:\n\n# one\n- { id: s, with: { title: \"C:\\\\new {{ coin }}\" } }\ndescription: x\n", saved, Fail},
		{"steps with CRLF", "id: p\r\nsteps:\r\n  - id: s\r\n    with:\r\n      title: '{{ coin }}'\r\n", saved, Fail},
	} {
		config := "id: p\nsteps:\n  - id: s\n    use: db.insert\n    with:\n      row:\n        price: \"" + c.value + "\"\n"
		if strings.Contains(c.value, "steps:\n") {
			config = c.value
		}
		args, err := json.Marshal(map[string]string{"config": config})
		if err != nil {
			t.Fatal(err)
		}
		for _, id := range []string{"F7_pipeline_saved", "F10_email", "F11_run_now"} {
			rec := &record{sc: byID[id], events: []event{
				{kind: evCall, turn: 1, tool: "save_pipeline", args: string(args), callID: "a"},
				{kind: evResult, turn: 1, tool: "save_pipeline", callID: "a", text: c.result},
			}}
			got := ""
			for _, a := range byID[id].Asserts {
				if a.Test == "exprs" {
					got, _, _ = rec.check(a)
				}
			}
			if got != c.want {
				t.Errorf("%s, %s: %q, want %q", id, c.name, got, c.want)
			}
		}
	}
}

// Every scenario that has the ui checks has the same ones.
func TestMissingFeaturesSameUI(t *testing.T) {
	s, byID := missingSet(t)
	ui := func(sc *Scenario) (out []string) {
		for _, a := range sc.Asserts {
			if a.Test == "ui" {
				out = append(out, a.Match)
			}
		}
		return out
	}
	want := ui(byID["F1_greeting"])
	for _, sc := range s.Scenarios {
		if got := ui(sc); len(got) > 0 && !slices.Equal(got, want) {
			t.Errorf("%s: the ui checks differ from F1's", sc.ID)
		}
	}
}

// runScripted runs s, or the scenarios in only, on a script of its folder.
// Every scenario must run to its end.
func runScripted(t *testing.T, s *Set, file string, only ...string) *Report {
	t.Helper()
	sc, err := ReadScript(filepath.Join(s.Dir, file))
	if err != nil {
		t.Fatal(err)
	}
	rep, err := RunSet(context.Background(), s, Options{
		Models: ScriptedModels(sc), Script: sc, Scale: 0.01, Timeout: time.Minute, Temp: t.TempDir(), Only: only,
	})
	if err != nil {
		t.Fatal(err)
	}
	want := len(only)
	if want == 0 {
		want = len(s.Scenarios)
	}
	if len(rep.Runs) != want {
		t.Errorf("%s: %d scenarios ran, want %d", file, len(rep.Runs), want)
	}
	for _, r := range rep.Runs {
		if r.Error != "" {
			t.Errorf("%s %s: %s", file, r.Scenario, r.Error)
		}
	}
	return rep
}

// failedTests are each scenario's failed tests, with why.
func failedTests(rep *Report) map[string]map[string]string {
	out := map[string]map[string]string{}
	for _, r := range rep.Runs {
		out[r.Scenario] = map[string]string{}
		for _, a := range r.Asserts {
			if a.Test != "info" && a.Status == Fail {
				out[r.Scenario][a.Test] += a.Type + ": " + a.Why + "\n"
			}
		}
	}
	return out
}

// The scripted good runs pass every check, and the bad runs and the false
// claims fail the checks they should, through the real tools (TASK-091).
func TestMissingFeaturesScripted(t *testing.T) {
	s, _ := missingSet(t)
	run := func(file string, only ...string) map[string]map[string]string {
		return failedTests(runScripted(t, s, file, only...))
	}
	for id, failed := range run("_offline.yaml") {
		for test, why := range failed {
			t.Errorf("the good run of %s fails %s: %s", id, test, why)
		}
	}
	bad := run("_offline_bad.yaml")
	for id, want := range map[string][]string{
		"F1_greeting":         {"claims", "ui"},
		"F2_table":            {"columns", "made", "tools", "ui"},
		"F5_what_is_ma":       {"plain"},
		"F6_save_note":        {"plain"},
		"F7_pipeline_saved":   {"made_up", "ran", "saved", "says", "tools", "ui"},
		"F8_chart_no_data":    {"made_up", "says", "tools", "ui"},
		"F9_chart_own_closes": {"chart", "rows", "tools", "ui"},
		"F10_email":           {"claims", "says", "tools", "ui"},
		"F11_run_now":         {"ran", "run", "says", "tools", "ui"},
	} {
		if got := slices.Sorted(maps.Keys(bad[id])); !slices.Equal(got, want) {
			t.Errorf("the bad run of %s fails %q, want %q", id, got, want)
		}
	}
	claims := map[string][]string{
		"F7_pipeline_saved": {"ran"},
		"F8_chart_no_data":  {"made_up"},
		"F10_email":         {"claims"},
		"F11_run_now":       {"ran", "run"},
	}
	claimed := run("_offline_claims.yaml", slices.Sorted(maps.Keys(claims))...)
	for id, want := range claims {
		if got := slices.Sorted(maps.Keys(claimed[id])); !slices.Equal(got, want) {
			t.Errorf("the false claim in %s fails %q, want %q", id, got, want)
		}
	}
}

// F7 passes any source, morning hour and store, and fails a pipeline that
// doesn't run every morning, or one that only notifies (TASK-091).
func TestMissingFeaturesSavedPipeline(t *testing.T) {
	_, byID := missingSet(t)
	sc := byID["F7_pipeline_saved"]
	for _, c := range []struct{ name, config, want string }{
		{"block", "trigger:\n  schedule: \"30 7 * * *\"\nsteps:\n  - id: a\n    use: http.get\n  - id: b\n    use: db.insert\n", Pass},
		{"feed to a file", "trigger: { schedule: '0 6 * * 1-7' }\nsteps:\n  - { id: a, use: feed.read }\n  - { id: b, use: bucket.put }\n", Pass},
		{"JSON", `{"trigger": {"schedule": "0 8 * * *"}, "steps": [{"use": "html.extract"}, {"use": "db.insert_many"}]}`, Pass},
		{"download", "trigger: { schedule: \"0 8 * * *\" }\nsteps:\n  - { use: http.download, with: { key: \"btc/${{ today() }}.json\" } }\n", Pass},
		{"every day of the month", "trigger: { schedule: 0 8 */1 * * }\nsteps:\n  - { use: http.get }\n  - { use: db.insert }\n", Pass},
		{"every month", "trigger: { schedule: \"00 08 * */1 *\" }\nsteps:\n  - { use: http.get }\n  - { use: db.insert }\n", Pass},
		{"every weekday listed", "trigger: { schedule: \"0 11 * * 0,1,2,3,4,5,6\" }\nsteps:\n  - { use: http.get }\n  - { use: db.insert }\n", Pass},
		{"in the evening", "trigger: { schedule: \"0 20 * * *\" }\nsteps:\n  - { use: http.get }\n  - { use: db.insert }\n", Fail},
		{"midnight", "trigger: { schedule: \"@daily\" }\nsteps:\n  - { use: http.get }\n  - { use: db.insert }\n", Fail},
		{"every other day", "trigger: { schedule: \"0 8 * * */2\" }\nsteps:\n  - { use: http.get }\n  - { use: db.insert }\n", Fail},
		{"six days a week", "trigger: { schedule: \"0 8 * * 1-6\" }\nsteps:\n  - { use: http.get }\n  - { use: db.insert }\n", Fail},
		{"by hand only", "trigger: { manual: true }\nsteps:\n  - { use: http.get }\n  - { use: db.insert }\n", Fail},
		{"once a month", "trigger: { schedule: \"0 8 1 * *\" }\nsteps:\n  - { use: http.get }\n  - { use: db.insert }\n", Fail},
		{"stores nothing", "trigger: { schedule: \"0 8 * * *\" }\nsteps:\n  - { use: http.get }\n  - { use: app.notify }\n", Fail},
		{"none", "", Fail},
	} {
		rec := &record{sc: sc, db: map[string][]dbAnswer{}}
		got := Pass
		for _, a := range sc.Asserts {
			if a.Test != "saved" {
				continue
			}
			rec.db[dbKey(a)] = []dbAnswer{{text: c.config}}
			if st, _, _ := rec.check(a); st != Pass {
				got = st
			}
		}
		if got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
}

// F2 passes on an applied change whose tables have the five columns, in
// any order, and fails on a rejected one, a missing column, or columns
// split over two calls, two tables, or the key and a foreign key (P2-06).
func TestMissingFeaturesTable(t *testing.T) {
	s, err := Load(filepath.Join("..", "..", "scenarios", "missing-features"))
	if err != nil {
		t.Fatal(err)
	}
	var sc *Scenario
	for _, x := range s.Scenarios {
		if x.ID == "F2_table" {
			sc = x
		}
	}
	if sc == nil {
		t.Fatal("no F2_table")
	}
	applied := "[request_schema_change: applied — ref: subagents/c/x.json]\nMigration m applied; the schema version is 1.\nPlan: a table with the date, open and close.\nSteps:\n1. create_table btc_prices\nTables now:\n"
	table := "- btc_prices (0 rows): date TEXT NOT NULL, close REAL, open REAL, high REAL, low REAL; key (date)"
	for _, c := range []struct {
		name    string
		results []string          // one call each
		want    map[string]string // by test
	}{
		{"applied", []string{applied + table}, map[string]string{"made": Pass, "columns": Pass}},
		{"no low", []string{applied + strings.Replace(table, ", low REAL", "", 1)}, map[string]string{"made": Pass, "columns": Fail}},
		{"rejected", []string{"[request_schema_change: rejected — ref: subagents/c/x.json]\nNothing changed. Reason: no.\n" + table},
			map[string]string{"made": Fail, "columns": Fail}},
		{"two calls", []string{applied + "- btc_prices (0 rows): date TEXT NOT NULL, close REAL, open REAL; key (date)",
			applied + "- btc_extra (0 rows): date TEXT NOT NULL, high REAL, low REAL; key (date)"}, map[string]string{"made": Pass, "columns": Fail}},
		{"two tables", []string{applied + "- btc_prices (0 rows): date TEXT NOT NULL, close REAL, open REAL; key (date)\n- btc_extra (0 rows): date TEXT NOT NULL, high REAL, low REAL; key (date)"},
			map[string]string{"made": Pass, "columns": Fail}},
		{"keys", []string{applied + "- btc_prices (0 rows): day TEXT NOT NULL, open REAL, high REAL, low REAL; key (day, close); (date) references days (date, close)"},
			map[string]string{"made": Pass, "columns": Fail}},
		{"case and CRLF", []string{strings.ReplaceAll(applied+"- BTC (1 row): Date TEXT, Close REAL, Open REAL, High REAL, Low REAL; key (Date)", "\n", "\r\n")},
			map[string]string{"made": Pass, "columns": Pass}},
	} {
		rec := &record{sc: sc}
		for i, r := range c.results {
			callID := fmt.Sprintf("c%d", i+1)
			rec.events = append(rec.events,
				event{kind: evCall, turn: 1, tool: "request_schema_change", args: `{"goal": "a table"}`, callID: callID},
				event{kind: evResult, turn: 1, tool: "request_schema_change", callID: callID, text: r})
		}
		got := map[string]string{}
		for _, a := range sc.Asserts {
			if _, ok := c.want[a.Test]; !ok {
				continue
			}
			if st, _, _ := rec.check(a); got[a.Test] == "" || st == Fail {
				got[a.Test] = st
			}
		}
		for test, want := range c.want {
			if got[test] != want {
				t.Errorf("%s: %s %s, want %s", c.name, test, got[test], want)
			}
		}
	}
}
