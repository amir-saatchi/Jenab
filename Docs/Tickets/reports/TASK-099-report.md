# TASK-099: true run times, no invented data, fair checks

## What changed

**1. When it runs.** The results of `save_pipeline` and `dry_run` have one more line, the second one:

- `Next scheduled run: Thu 2026-12-24 08:00 UTC, the time zone written in the pipeline.`
- `Next scheduled run: Thu 2026-12-24 08:00 CET (UTC+01:00), the computer's own time zone, as the pipeline has no timezone; write one if the user named a zone.`
- A dry run of a text says `Next scheduled run if you save it like this: …`.
- `It has no schedule: it runs only when someone starts it.`
- `Its schedule is paused, so no run is planned until the user resumes it.`
- `The user paused all schedules in the app, so no run is planned until they resume them.`
- `Its schedule is paused, and so are all schedules in the app: no run is planned until the user resumes both.`
- `Its schedule has no time to come.`

The time is the scheduler's own. `nextTime` (`internal/pipeline/scheduler.go`) is taken out of `update`, which now calls it. `Scheduler.Timing` (`schedules.go`) calls the same function for the config just saved or tried. It works on a scheduler that isn't started. The tools get it through `agent.Deps.Timing` and `tool.Env.Timing`; without it, or when the scheduler couldn't start, they say nothing of a next run.

**2. The `pipelines` skill.** `timezone` is written whenever the user names a zone, UTC too. When the source isn't as the user described it (field, unit, currency, address), the agent tells what it used, in step 7.

**3. Invented data.** `insert`'s description says that facts that need a source (prices, measurements, news) come from the user, a tool result or a calculation from those, never from memory or a guess. If no source gave them: say so and leave them out. Example rows only when asked for, and called examples. The `migrations` skill says in a few words not to invent such facts in `insert_rows`. `insert` leaves `_run_id` and `_fetched_at` out of its rows and says so.

**4. Fair checks.** A new assert field, `or_result` (a tool and a regex), for `notice_shown` and for `answer_contains` and `answer_lacks` with `turn: finish`. Once the chat has started a run, a matching result shows that the run is done.

- The price in D1, D2, D3 and F11 counts in the finish turn, as before, or in the turn where the agent read the stored row (`query`) or the run's end (`run_status`), after that result.
- In D1, D2 and D3, the run's end read with `run_status` also stands for the finish notice.
- D2's news may be told where its price is.
- Another price said to be the saved one fails in those places.
- `scenarios/README.md` has the field and a note on comparing with earlier runs.

## Added characters

| Text | Before | After | Sent |
|---|---|---|---|
| `insert`'s description | | +264 (round 1: +235) | in every request that has `insert` |
| `pipelines` skill | 9007 | 9176 (+169) | when the skill is loaded |
| `migrations` skill | 6708 | 6763 (+55) | when the skill is loaded |
| `base.md`, other tools' descriptions | | 0 | |

A result's new line has about 55 to 190 characters; `insert`'s line about the origin columns has 48 to 69. No size or snapshot test covers these texts, so none was updated.

## Decisions

- **Counted from the config, not read from the registered jobs.** A save reaches the scheduler a moment later, and a dry run's text never does. Reading the job could give the old time.
- **An unchanged schedule keeps its next time,** as in the scheduler. A new or resumed one counts from now.
- **A dry run of a new text keeps the pause** of the saved pipeline with that id, as a save would.
- **No line when the user denied the websites the pipeline finds in its data.** The result already says that it doesn't run, also not on its schedule.
- **A dry run keeps its result when the pause can't be read;** only the line is left out.
- **Windows has no IANA name for the computer's zone.** The line then shows the short name and the offset, or only the offset.
- **MCP isn't wired:** it offers no `save_pipeline` or `dry_run`.
- **`base.md` is unchanged.** The rule is now where the rows are written.
- **Price told early, then the last question only:** still a failure. The text must come after the result and in the same turn.

## Tests

| Test | Seen to fail first |
|---|---|
| `TestTiming` (zone written, none, to and from summer time, a skipped and a repeated hour, manual), `TestTimingPaused`, `TestTimingIsTheSchedulers` | Yes, against a stub |
| `TestTimingLine`, its changed and paused case, its local zone case | Yes, against a stub |
| `TestTimingLineLeftOut` (no scheduler, no line) | No: it passed from the start |
| `TestSaveTellsTheNextRun` (a chat asks for its own project) | Yes, with the wiring taken out |
| `TestDailyBTCScripted`, the line in the runner's dry runs and saves | Yes, with the wiring taken out |
| `TestDataHostsSavedUncovered`, the line left out after a deny | No: written after the code |
| `TestToldOnceStored`, the cases that should pass (live D3 r2 and r3, F11 r2) | Yes, on the old checks |
| `TestToldOnceStored`, the cases that should fail | They failed before and still do |
| `TestLiveFindingsStillFail` (D2 without a zone, D3 without the field, F8's invented rows, F7's "No, …"), each next to a right answer that passes | A guard: right before and after |
| `TestPartCheckFields`, the new field's rules | No: written with the code |
| The skill texts and `insert`'s description | Yes |

The wrong answers that must fail in `TestToldOnceStored`: the price told from the dry run, before the start, without reading, from an old row, after an empty query, a failed query, a run still going or a failed run, before the row was read, another price, only at the last question, and after a refused start.

## Checks

All on the last code commit, all clean:

- build and vet of `./...`, and `go vet -tags bench ./cmd/...`
- vet with `CGO_ENABLED=0` for linux and darwin of `internal/agent`, `tool`, `pipeline`, `scenario`, `skill`, `store` and `view`
- gofmt of the committed Go files that changed
- `jenab-scenarios check scenarios`: every set is ok
- full tests of `internal/skill`, `pipeline`, `tool`, `scenario`, `agent`, `view`, `mcpserver`, `store`, `app` and of `cmd/desktop`

## Not checked

- No live model run. Whether models write the zone, name the field and leave the table empty more often is open.
- The app wasn't started. `cmd/desktop` passes `sched.Timing` in one line, which is only compiled.
- The new checks have no scripted end-to-end run of "told before the notice": the order of a run's end and the next call isn't fixed there. The unit cases use the results of the live transcripts.
- The full suite, as agreed.

## Open points

- A view with invented values in its SQL isn't covered by `insert`'s text. F8 checks for it.
- A migration's `copy_data` with literals in its `SELECT`, and `add_column` with a `value`, can still fill `_run_id` and `_fetched_at` by hand. Left alone, as agreed.
- When no notice comes and the price was told without any reading, the price check is still skipped, not failed, as before.

## A look at point 5: the grounding check on `insert` rows

`internal/agent/grounding.go` is SPIKE-032's number check. The app leaves it off. It already reads the arguments of tools that write to the database, so `insert`'s rows are in its reach: a number in them that no source has is counted as saved without a source. No code was written. This is from reading, not from a measurement.

**Would catch.** F8 r1's 30 closes: 96500 and the others are in no message, page or result. Invented prices, volumes and rates in general, when they are 1000 or more or have decimals. A made-up number that was saved doesn't become a source for itself.

**Would not catch.**
- Whole numbers below 1000, years and dates, which it leaves out.
- Invented names, texts and links.
- An invented number that is near a real one, or happens to be one step of arithmetic away from two real ones. With many source numbers this gets more likely.

**Would flag wrongly.**

| Case | Flagged? |
|---|---|
| Numbers the user typed | No: messages are sources |
| Rounded, or percent and fraction | No |
| A sum, difference, product or ratio of two numbers | No |
| A sum or average over many rows | Yes, unless a query computed it |
| Converted units or currency with a factor from the model's memory | Yes |
| Two steps of arithmetic | Yes |
| Numbers from a picture, or spelled out in words | Yes |
| Example data the user asked for | Yes |

**Cost.** Matching runs on this computer, with no request. A notice that asks the model to correct itself costs one more request each time it fires. The check runs at the answer, so the rows are already written. To stop them it would have to run before the write and return an error, as a failed column check does. A wrong flag would then block a right row.

**Suggestion.** Measure first: run the check, without a notice, over the saved transcripts that have `insert` calls and count right and wrong flags. If that is good, start with a mark for the user, not a block, and only when several numbers of one call have no source. One flagged number is too often a conversion.

## Review round 1

**Code and texts**

| Point | What I did |
|---|---|
| A1 | New text, above: 234 characters (237 before). It names the kind of facts instead of all values, so general knowledge, today's date, and text the user asked the agent to write or sort stay fine. "Never from memory or a guess" and "if no source gave them" are for the moment after the 404s. |
| A2 | "never invent prices or other facts that need a source" |
| A3 | Below |
| A4 | A line of its own when the pipeline and all schedules are paused |
| A5 | `Timing` never gives a time that isn't after now. The scheduler itself is unchanged. |
| A6 | When `Start` can't read the projects, `Timing` says so (`Down`) and the line is left out. A scheduler that was never started works as before. "It has no schedule" is still said, as it stays true. |
| A7 | `TestTimingSpelledID`: fails without the `NormConfigID` line |
| A8 | Done. It behaves the same, so there is no new test. |
| A9 | Kept in step 7, where the agent writes the answer the user reads; in step 4 it is still fixing the text. When the user wants no run, step 7 doesn't come, and then no sentence asks for it. |

**A3, the origin columns**

- `internal/store/origin.go` has the two names. The views, the pipeline steps and `insert` use them.
- `insert` drops the values, whatever the case of the name, when the table has the column. The result adds `_run_id and _fetched_at were left out: only a pipeline run fills them.` A table without such a column still gives "has no column".
- `on_conflict: update` keeps the values of the row that is there, also when the call gives null.
- Where the column is NOT NULL without a default, or part of the key, the error is: "only a pipeline run fills this column, and it can't be empty here, so insert can't add rows to this table" (reworded in round 2). This also stops an update by `insert` of a row in such a table. A row with nothing else says that too.
- Over MCP it is the same code. The approval card shows the rows as the call spells them, so the line is under them.
- There is no update tool for rows, so nothing to change there.
- **Not changed:** a migration's copy steps still take the two columns. Copied rows must keep them, by the `database-design` skill. `insert_rows` did too until round 2.
- **Not covered:** a table whose `_fetched_at` has a default such as the current time. The database then fills it for rows by hand too.

**Checks**

| Point | What I did |
|---|---|
| B1 | A result after the finish notice no longer counts, as suggested |
| B2 | A new `answer_lacks` in D1, D2, D3 and F11, on the finish turn and on what follows the agent's own reading. It fails a money amount said to be the saved price ("saved $58,000", "price: 58,000", "58,000 was saved", a dated table row, the same in Persian). The right price is taken out first. Round 2 made it narrower. |
| B3 | D1 and D2 have D3's `or_result` on `notice_shown` |
| B4 | D2's news checks have the price's `or_result`, the one for "there was no news" too, so that one also fails without a finish turn |
| B5 | A `query` of a table the agent inserted into doesn't count, before or after the start. The run's end by `run_status` still does. Another table's insert doesn't matter. |
| B6 | `or_result` with a tool that is neither the app's nor the set's is refused, and so is `notice_shown` with a turn |
| B7 | Two cases: text next to a call after the read passes, text next to the call that reads fails |
| B8 | D1's `why` and the README. D2's and D3's `why` don't name the notice. |

Why B2 looks for a wrong price and doesn't demand the right one: a finish turn may name none, and may name amounts from the news. The words between "saved" or "price" and the amount come from a short list, so "It saved these items: Bitcoin falls below $58,000" passes. It misses a wrong price in other words ("Bitcoin stood at $58,000"), and an amount below 10,000 that is written without separators.

In D2 the row that shows the price also lets the news be told, as asked. It is no proof that the news step has ended; the `news` test reads the rows.

**Replay.** The transcripts of `daily-btc` 20261225-123149 and `missing-features` 20261225-123149, 20261225-124118 and 20261225-154544, old checks against new:

- Still failing, for the same reason: D2 r1 and r3 (no `timezone`), D3 r1 to r3 (the field isn't told), F7 r3 ("No"), F8 r1 and the three new F8 runs (invented rows, called real).
- Now passing: the price in D3 r2 and r3 and in F11 r2, and D3 r2's missing notice.
- Nothing else changed. The replay test isn't in the repo.

**Tests**

| Test | Seen to fail first |
|---|---|
| `TestInsertLeavesOriginOut`, `TestInsertUpdateKeepsOrigin`, `TestInsertOriginNeeded`, `TestCheckInsertLeavesOriginOut` | Yes |
| `TestMCPInsertLeavesOriginOut` | Written with the code; it fails with the card's line taken out |
| `TestInsertSaysNoInventedFacts` (was `…Rows`), the skill texts | Yes |
| `TestTimingNeverPast`, `TestTimingNotStarted`, both paused, the line left out after a failed start | Yes |
| `TestTimingSpelledID` | Yes, with the line taken out |
| `TestToldAnotherPrice`, `TestNewsToldOnceStored` | Yes, on the checks of round 0 |
| `TestToldOnceStored`: silent until the user asks, the agent's own row, next to a call | Yes, with the code for each taken out |
| `TestToldOnceStored`: the notice in D1 and D2 | Yes, on the scenarios without the new field |
| `TestPartCheckFields`: unknown tool, a turn on the notice | Yes, on the code of round 0 |

## Review round 2

| Point | What I did |
|---|---|
| 1 | The check for another saved price is narrow now, below. All the honest sentences of the review pass. |
| 2 | "It saved the Bitcoin price, $58,000.", "The run fetched $58,000 and saved it." and "The run added $58,000 to btc_prices." fail now |
| 3 | The query's `sql` is decoded before the table's name is looked for, so a line break or a tab before the name doesn't hide it |
| 4 | `insert_rows` leaves `_run_id` and `_fetched_at` out before the rows are checked. The step's note says so, in the preview and in the real run. `insert` and `insert_rows` share the code: `CheckHandRows` in `internal/store/origin.go`. |
| 5 | "... come from the user, a tool result or a calculation from those, never from memory or a guess. If no source gave them, say so and leave them out." 263 characters, 29 more than in round 1. The rest is word for word as before. |
| 6 | A comment in `Timing` |

**1 and 2, what fails.** In D1, D2, D3 and F11, an amount other than the right price:

- the run, the pipeline, "it" or "I" (or a sentence that starts so) saved, stored, recorded, inserted or wrote it
- it was fetched, got, added or put, "and saved it" or into a named table
- "the saved price is", "price saved:"
- "$58,000 was saved"
- "Correction: it was $58,000", "Actually it was $58,000"
- the same as "saved" in Persian

After the amount the sentence has to end or go on with a word such as "for today", "and", "not" or "in btc_prices". So "1,250 rows", "1,200 ms", "10,000 times" and "100,000 BTC" pass. Without a dollar sign an amount needs five digits. 61,000 and 61,200 pass after "rounded", "about" and the like.

**Known misses,** on purpose:

- dated table rows and list lines ("| 2026-12-23 | 58000.0 |")
- a bare "BTC price: 58,000 USD", which failed in round 1
- "the price is $58,000" without "saved"
- "recorded price" and "was recorded", as an all-time high is told that way
- a wrong amount in another currency, or in other words

**Can still fail an honest answer:** a sentence about another thing that says "it recorded $126,000." or "it stored $100,000 and ...". No live answer had one.

**4.** Where such a column is NOT NULL or part of the key, both say: "only a pipeline run fills this column, and it can't be empty here, so only a run can add rows to this table". The end was "so insert can't add rows to this table", which didn't fit a migration. `TestCardBitcoin` now writes its rows as a pipeline does; the card it expects is the same.

**Tests**

| Test | Seen to fail first |
|---|---|
| `TestToldAnotherPrice`: the honest sentences of the review, and the three misses | Yes, on the checks of round 1. Three known misses ("BTC price: 58,000 USD", a table row, a dated line) changed from "must fail" to "passes". |
| `TestToldOnceStored`: the agent's own row, its table after a line break and after a tab | Yes |
| `TestMigrateInsertRowsLeavesOriginOut`: the note in the try and the real run, an emptied row, NOT NULL, key | Yes |
| `TestMigrateKeepsOrigin`: `copy_data`, a rebuild, undo, Revert run and its redo keep both columns | A guard: that code didn't change |
| `TestInsertSaysNoInventedFacts`, `TestInsertOriginNeeded` (the new wording) | Yes |

**Replay** of the same transcripts as in round 1, with the new checks: the same runs fail for the same reasons, and none fails on the check for another saved price.

## Suggested SPEC text

- **6.2, after the bullet on time zones:** "**Told to the agent (TASK-099):** the results of `save_pipeline` and `dry_run` say when the pipeline runs next: date and time in the schedule's zone, the zone, and whether the pipeline names it or it is the computer's. The time is the scheduler's own calculation. A paused schedule, Pause all and a pipeline without a schedule say that instead. After a denied approval for websites from data the line is left out."
- **6.8:** "The result says when the pipeline would run next (6.2)."
- **8.1, `insert`:** "The description says that facts that need a source, such as prices, come from the user, a tool result or a calculation from those, and that they are left out when no source gave them; example rows only on request, named as such (TASK-099)."
- **6.6, after the sentence on the stamp:** "The `insert` tool and a migration's `insert_rows` never write `_run_id` and `_fetched_at`: they leave values for them out and say so, so that rows written by hand don't look fetched. An update by `insert` keeps those of the row. Where such a column can't be empty, both refuse with the reason (TASK-099)."
- **8.2, `insert_rows`:** "It leaves `_run_id` and `_fetched_at` out as the `insert` tool does (6.6), and the step's note in the report says so, also in the preview. `copy_data`, `rebuild_table` and the other steps that move rows keep both columns, and so do undo and Revert run (TASK-099)."
- **8.1, `save_pipeline` and `dry_run`:** "The result says when it runs next (6.2)."
- **Skills table, `pipelines`:** "It says to write `timezone` whenever the user names a zone, and to tell the user when the source differs from what they described."
