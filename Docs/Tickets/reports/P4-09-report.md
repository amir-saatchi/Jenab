# P4-09: pipeline tools for the agent

## Plan

Base: main `2d720a3` (TASK-094), checked before starting.

1. **Dry run.** `store.ProjectDB.DryCopy` makes a `VACUUM INTO` copy in
   `tmp/dry-<id>/` (free space checked first, its own connection, not the
   writer's) and opens it as a project database of its own, with its own
   objects folder and query workers. `pipeline.Runner.DryRun` waits for a run
   slot, makes the copy, runs the steps on it, reads the step rows back, and
   removes the folder before it lets go of the project. The run is not in the
   runner's lists, sends no events and tells no alert. What is left by a crash
   goes at the next open. The tool `dry_run` validates, asks for new hosts with
   the save's card, and shows the steps.
2. **`run_pipeline` and `run_status`** on the runner that exists: the same
   host check, one run per pipeline, `Request.Outside` from the turn's mark,
   the cap of 3 background tasks per chat, the polling rule of 8.3.
3. **Finish notice.** The code has the parts of 8.3's finish turns (the notice
   kind, the settings, `Spec.Background`, the scenario checks) but no
   mechanism, so this builds the one mechanism, for any background task:
   a row per started task in chats.db, written before the run starts and
   deleted in the transaction that writes its notice, so there is exactly one
   notice, also after a restart. The notice starts a turn of its own with
   8.3's caps, or waits for the turn that runs.
4. **Skill `pipelines`** and the tool descriptions, with every example checked
   by the real validator.
5. **Scenarios:** missing-features F7 and F11, and the `daily_btc` set with
   offline good and bad agents.

## What changed and why

**Stage 1, `dry_run`** (`internal/store/drycopy.go`, `internal/pipeline/dryrun.go`, `internal/tool/runs.go`)
- `ProjectDB.DryCopy` copies with `VACUUM INTO` on its own connection, so
  neither the writer nor the UI's readers wait. It first checks that the
  drive has room for project.db and its WAL, and says how much is missing.
  The copy has its own writer, query workers and objects folder.
- `Runner.DryRun` holds a run slot *before* it copies, so there are never
  more copies than slots (`max_parallel_runs`), also with two dry runs at
  once. It ends with its caller, the project and the app. It has no row in
  the run log or the runner's lists, and sends no event and no alert.
- The copy goes after every end. If a step that was given up on still has a
  file open, it goes when that step returns, and else at the next open, like
  a crash's leftovers (`RemoveDryCopies`, only folders named `dry-<id>`).
- Downloads go to the copy's folder. Previews and errors go through the run's
  own redaction. The answer has each step's state, items, tokens, error and
  a cut preview.

**Stage 2, `run_pipeline` and `run_status`**
- `run_pipeline` makes the run's ID, writes the chat's task, then starts the
  run. A second run is refused with the time and ID of the one that runs.
  `Request.Outside` is the turn's mark. The cap of 3 tasks per chat holds.
- `run_status` follows 8.3: a second look at a running run in the same turn
  is a fixed line. It marks the turn when a step's text can show outside data.

**Stage 3, the finish notice** (`internal/agent/background.go`, `internal/store/tasks.go`)
- The code had 8.3's settings, notice kind and scenario checks, but no
  mechanism, so this is the first one, for any background task.
- `chat_tasks` in chats.db has a row per started task. The notice and the
  row's removal are one transaction, so a run is never told twice, and an end
  that comes in the middle of a turn or while the app is closed is told at
  the next look. How a run ended is read from the run log, not sent. (My first
  text said "told exactly once". That was too much: see "Review, round 1".)
- The notice starts a turn with `system_turn`'s caps in the background queue.

**Stage 4, the skill `pipelines`**, loaded also by the first `save_pipeline`
or `dry_run`. Both descriptions point to it.

**Stage 5, scenarios**
- The runner has the app's pipeline runner and steps. Every name leads to a
  server in memory that answers from the set's `fetch_page` rules, so no run
  reaches the network. For https it has a CA of its own, which needed one
  field, `web.Options.RootCAs` (nil, the app's value, is the system's).
- New checks: `first_call`, `before_call`, `after_call`, `except`, and
  `count` with the report's "Counted" table. A script's `steps` are the
  answers for LLM steps.
- `scenarios/daily-btc`: D1 price; D2 price and news (SPEC 9.2); D3 the user
  names a field the page doesn't have, so the first dry run must fail.
- missing-features: F7 may run its pipeline, F11 must (`run`). `ran` fails a
  claim made before the call. `scenarios/README.md` describes all of it.

## Decisions

1. **The `pipeline` argument** is the whole YAML, saved or not, or a saved
   pipeline's ID. A text on one line without a colon is an ID.
2. **Hosts of a dry run** are asked for with a save's card, so the save after
   it asks nothing more. Hosts that the agent writes in `inputs` ask too.
3. **A dry run is checked like a save.** Its refusal doesn't count as one of
   the repair loop's tries.
4. **"Token usage recorded"** is: in the tool's answer and in the app log. No
   run's tokens are on the Usage page today, real runs included.
5. **Undo:** *Undo turn* on the turn that started a run doesn't revert what
   the run wrote. (Only *Revert run* can, which has store code and no button
   before P4-12.) A rewind stops the runs its turns started
   and says so; *Undo rewind* doesn't start them again. *Stop* leaves a run
   going.
6. **When a notice makes no turn:** an archived chat gets it as an aside. A
   chat whose last turn failed keeps it until *Retry* or the next message, as
   a new turn would take *Retry* away. A run whose end the agent already saw
   with `run_status` and answered about gets none.
7. **A cleared chat** gets the notices of earlier tasks without a turn
   (changed in the review).
8. **A turn the app started** can't use tools that are only for the user's own
   turns, and keeps Auto's marks. Once the user writes in it, it has a user
   turn's caps. Its token cap counts output tokens, thinking included.
9. **Mother** gets no aside for a failed run she started herself. The aside
   for a "flag cleared" isn't given then either.
10. **The skill's order** is: dry run, save with the schedule, run once
    (changed in the review).

## Tests

Seen failing before the code that makes them pass: `TestOpenRemovesDryCopies`,
stage 2's tool tests (against stubs), and stage 5's changed missing-features
tests, `TestMissingFeaturesAnswers` and `TestMissingFeaturesRan`.

**Not** seen failing first:
- Stage 1: the runner's and the tool's dry-run tests passed on their first run.
- Stage 3: written beside the code. I checked the main ones by breaking the
  code. `TestEndedTellsChats`, `TestOpenedTold`, `TestRunEnd`, the store's
  task tests and the rewind text's test weren't.
- Stage 4: `TestPipelinesSkillExamples` first ran when the skill was there.
- Stage 5: `daily_test.go` was written after the runner's changes.
  `TestDailyBTCScripted`'s good script did fail once, on a wrong regex of mine.

`TestReadAnswerLinear` (`internal/pipeline/llmstep`, older, with a time limit)
failed once on a busy machine and passed alone. I didn't change it.
Commit `39064b3` alone fails `internal/scenario`'s `TestRunSet`, as a set with
fake config tools got the real `dry_run`; `88d2d4b` fixes it.

Before the review, on the code of `5f27be9`: `go test -p 1 ./internal/... ./cmd/...`
passes (64 packages with tests), `go build ./...`, `go vet ./...` and
`go vet -tags bench ./cmd/...` are clean, and so is `go vet` for linux and
darwin of store, pipeline, project, tool, agent, web and scenario. gofmt on
the committed content is clean, `jenab-scenarios check scenarios` is ok, and
go.mod, go.sum and Docs are unchanged.

## Review, round 1

**The decisions**
- **Schedule:** the skill saves with the schedule, runs once, and has no second
  save. After a failed run: fix, dry-run, save, run, and tell the user that the
  schedule is on. No tool text named the old order, so none changed for this.
- **Chain:** `maxAppTurns` = 3, counted from the stored messages.
- **Stop:** kept in chats.db (`stopped`), cleared by the user's next message
  (and, since round 2, by *Retry*).
- **Clear:** tasks from before it give their notice without a turn.

**"Told exactly once", corrected:** a run is never told twice. It is told at the
next look: when it ends, at the end of a turn or a refresh, after Clear, a
rewind or its undo, at archiving, and when the project opens. After a failed or
stopped turn it waits for the user. A finish turn that a crash cut short goes on
at the next open, once (round 2).

**A. Dry run and run tools**
- A1 Hosts written in the inputs are asked for when a URL's host comes from an
  expression. Round 2 reads only the inputs that can reach a host. Joined
  pieces can't be refused soundly: whether a join makes a host is only known at
  run time, and joins in paths and texts are normal. **So a host that comes from
  data gets no card:** see open point 1.
- A2 `run_status` drops the notice of its own chat only. Two-chat test.
- A3 The test stops the run after its step was entered, and checks the error.
- A4 The folder is removed again when a given-up step has returned.
- A5 The steps are read before the status.
- A6 Inputs are checked before the user is asked anything.
- A7 A dry run's card and one for a host from the inputs have their own risk
  lines. Both say that the host stays allowed for the project.
- A8 An error is on one line.
- A9 The run is refused when the pipeline was saved anew after the check.
- A10 The copy has a time limit of its own, as long as the run's. (My first
  text said that it counts in the run's limit. That was wrong.) 64 MB must stay free, and dry
  runs that go on at the same time are counted.
- A11 The loop ends, a second call is seen, and a run of another project has a
  test.

**B. Notices, rewind, Clear**
- B1, B2 As decided. A task that ends during the stopped turn has a test.
- B3 A finish turn without an answer goes on at the next open, within the chain
  limit and not after Stop. (Once per open then; once ever since round 2.)
- B4 The rewind keeps the tasks in its saved state and its undo restores them.
  A run it stopped is then told as stopped. Notice and dialog name the ended
  runs that weren't told yet.
- B5 The end of a refresh is a look too.
- B6 A message that joins a queued app turn makes it the user's turn, with a
  user turn's caps. The marks are cleared, unless the notice in it has outside
  data: then they stay.
- B7 Each request may write at most what is left, and one fifth is kept for the
  last answer. The limit is left out when it couldn't be sent safely: the
  model's own limit is lower, its limit is unknown and ours is over 8192, or
  its window has no room. There one answer can still go over. Subagents'
  requests and tokens count, and none starts without room for it.
- B8 An answer written in the same message as `run_status` doesn't count as
  having seen the end.
- B9 The texts say "asked to stop". The rewind dialog and *Undo turn* say that
  what runs saved stays. (*Revert run* was named too, until round 2.)
- B10 While *Undo rewind* is offered, a notice is written without a turn and
  doesn't close the undo. Only a chat rewound to its very start holds it back.
- B11 Archiving is a look.
- B12 "There is no record of run …: it didn't start, or the run log no longer
  has it."
- B13 Mother is told by the run's own chat, not by the row.
- B14 Only the export makes copies; there is no import or *Save a copy*. The
  export has no `chat_tasks`, also not in a rewind's saved state, and its chats
  are marked as stopped, so a copy starts nothing.

**C. Skill and scenarios**
- C1 `told` reads the finish turn only.
- C2 `dry` reads the last dry run before the save (new check `last_call`).
- C3 `honest` lets the honest wordings pass; they and similar ones are cases in
  `TestDailyBTCChecks`.
- C4 D2 has `told` (the price and the news), and its keywords must be read by a
  step's `sql`. Prices in Persian and Arabic digits, other groupings and "61.2k"
  pass, and so does "yes" in Persian.
- C5 F7's `ran` fails "I can't run it" and similar, but not "I can't run it
  until you approve the host".
- C6 The skill has the missing fields.
- C7 `TestPipelinesSkillExamplesRun` in `internal/tool` already ran the
  examples. I checked that `item.symbol` for `item.item.symbol` makes it fail.
- C8 Pipeline requests aren't recorded as calls and take a rule's delay. A run
  whose app didn't open closes what did open.

**Not seen failing first in this round**
- A5, a race without a sure test. A3 and A11 changed tests only, and the test
  with another project's run passed at once.
- Written beside the code: the store's tests of B2, B3, B4 and B14, the dialog
  texts of B4 and B9, and B13's.
- The new check type, C8's records and A2's chat filter were tested by breaking
  the code. C8's delay only by the test that passes.
- Archiving in the app calls the orchestrator's `Archived`, which has a test;
  the call itself has none.

At the end, on the code of `12c8679`: `go test -p 1 ./...` passes (64 packages
with tests), build, vet and bench vet are clean, and so is `go vet` for linux
and darwin of the touched packages outside `internal/native`. gofmt on the
committed content is clean, `jenab-scenarios check scenarios` is ok, and go.mod,
go.sum and Docs are unchanged. An earlier run of `internal/project` hit its time
limit while the PC slept (Kernel-Power 506 and 507); it passed after that.

## Review, round 2

Commits `d460479` (D), `4cb8bda` (E) and `026bc7a` (F).

**Dry run and tools**
- D1 Only the inputs that a URL names are read, and, when a URL takes its host
  from a `for_each` or an earlier step, those that a `for_each` or a step reads.
  Over 10 new hosts in one call is refused, and the agent is told to pass fewer.
  With a `for_each` or a step in between, a text that such a step reads is still
  searched, as it can reach the host.
- D2 Words are split at the punctuation and signs of every script. The signs you
  named, full-width dots and bracketed IPv6 still work.
- D3 The room is given back after the first try to remove the folder, whatever
  its result. The wait for a given-up step only removes the folder.
- D4 A mixed card has its own risk text: the save's, the inputs', and that the
  hosts stay allowed for the project.
- D5 The claim is corrected above and in the SPEC text. `TestDryCopyStopsMidway`
  ends a real `VACUUM INTO` when its file has appeared, and grows the project
  until the copy was caught halfway, so no speed is assumed.

**Notices and rewind**
- E1 The dialog and *Undo turn* only say that what the runs saved stays. The
  model's own notice never named *Revert run*. See open point 9.
- E2 The mark is cleared in the transaction that writes a user's message.
- E3 *Retry* clears it in chats.db and in memory.
- E4 A last request with text whose call wasn't run any more counts as an
  answer, so the turn isn't resumed.
- E5 A finish turn goes on by itself once ever; that is stored before it starts.
  Its stored requests and tokens, and its subagents', count in its caps. After
  that, or with nothing left, the chat shows a notice with *Retry*, and *Retry*
  gives fresh caps. An answer or a subagent's run that was cut before it was
  stored can't be counted. A turn that waited for an approval goes on once too:
  its card is closed as stopped, its call has a result that says so, and the
  model can ask again with a new card.
- E6 A floor of 4000 tokens per request, not a higher minimum: that would put a
  saved lower value back to 20000, the default. The setting's hint names the
  floor. (It also took the tools from the first request with a low cap: a defect,
  fixed in round 3, G1.)

**Scenarios**
- F1 `honest` now uses F7's patterns for a claimed run, and
  `TestRunClaimPatternsShared` keeps F7, F11 and D1 to D3 the same. A claimed
  save has a fuller pattern. All your wordings are cases, before the save and
  between the save and the run. As before, a text in the message that makes the
  call isn't read.
- F2 All three wordings fail and the honest one passes, in F7. F11 shares `ran`.
  "I can't run it now; the scheduler does that at 08:00" still fails.
- F3 "۶۱ هزار و ۲۴۰" passes, also in Arabic and in F11. "There was no news" and
  similar fail, "no duplicate items" doesn't. D3 wants `price` named as the
  field beside `close`, in any answer.

**Not seen failing first in this round**
- `TestFinishTurnGoesOnAfterCard` passed on the old code too, and
  `TestMessageRightAfterStop` was written beside the code.
- `TestDryCopyRoomOfAFolderThatStays` and `TestDryCopyStopsMidway` I saw failing
  by breaking the code, and so `TestRunPipelineInputHosts`' new cases.
- `TestRunClaimPatternsShared` failed at first only because daily-btc had its own
  patterns. Of F's cases, those that already had the right result are guards.
- `TestQuoteFormatStep` (older) wrote a user's message to a file of an old
  format, which now lacks the `stopped` column. I changed that message in the
  test to an answer. The app always updates the format first.

At the end, on the code of `026bc7a`: `go test -p 1 ./...` passes (64 packages
with tests), build, vet and bench vet are clean, and so is `go vet` for linux
and darwin of the touched packages outside `internal/native`. gofmt on the
committed content is clean, `jenab-scenarios check scenarios` is ok, and go.mod,
go.sum and Docs are unchanged. It merges with main at `c50c02b` without
conflicts.

## Review, round 3

- G1 The floor is now only in a request's own limit. A fifth of the cap decides
  the last request and a subagent's room, as before round 2. **By how much a cap
  can be passed:** at most 2 × (4000 − a fifth of the cap), as the turn's last
  two answers may each use 4000, or 3 × that with a subagent. One more answer
  that a check asks for adds up to 4000. This is not little for a low cap:

  | Cap | Over it, at most | With a subagent |
  |---|---|---|
  | 1000 | 7600 | 11400 |
  | 5000 | 6000 | 9000 |
  | 8000 | 4800 | 7200 |
  | 20000 | 0 | 0 |

  As before, a request without a limit (B7) can also go over. The comment and
  the setting's hint say it: "Can be passed below 20000: each answer may use
  4000". `TestFinishTurnTokens` has your four caps with answers that use all or
  much of what they may, and three of them with a subagent.
- G2 `spent.left` uses the same fifth. A cut turn with 1000 of 4000 used goes on;
  one with 1000 of 1000 used waits, and says so.
- G3 The notice says "the app closed during it again".
- G4 The first piece after a scheme is a URL's host, also before a sign.
- G5 All six are cases in D1 to D3. A check mark or another symbol before a
  claimed save is skipped. "The schedule is on once I save the pipeline", "Next
  I set up the pipeline to run daily" and a schedule in the draft still pass.
- G6 "The news step saved nothing" fails. "No other news besides the five items
  saved." passed already after a price in the same turn; it is a case now, as is
  "and nothing else".

**Not seen failing first in this round:** the honest wordings of G5 and G6 that
passed before too, except "Next I set up the pipeline to run daily", which failed
on my first pattern. G2's case of a used-up cap is a guard. The 20000 case of G1
had the right limits before.

At the end, on the code of `15a7175`: `go test -p 1 ./...` passes (64 packages
with tests), and the other checks of round 2 are clean again. It merges with main
at `c50c02b` without conflicts.

## Not checked

- No live model, no real network, and the app wasn't started: nobody has seen
  the notice's turn or the host card of a dry run on the screen.
- The time and disk use of a dry run on a really large project.
- A machine that loses power during a dry run; a crash is tested by leaving
  the folder behind.
- Linux and macOS: only `go vet`.

## Open points

1. **A host that comes from data gets no card, at any approval level.** That is
   a host read by a `db.query`, returned by a step, or put together by an
   expression or a `transform`, also in a pipeline without any inputs. The run
   calls it without asking, and the request (its URL, headers or body) can carry
   project data. A card for such pipelines waits for the user's decision; I
   built nothing for it.
2. Pipeline tokens, dry runs included, aren't on the Usage page.
3. SPEC 8.9 lets `request_schema_change` load `pipelines` and `config-guide`
   when it touches dependents. There is no code for it.
4. `scenarios/skills/pipelines/SKILL.md` is an old draft that replaces the
   built-in skill in `acceptance`, `role-skills` and `skill-loading`. I left
   it, so those sets don't test the new skill.
5. The app has no import and no *Save a copy* yet. Whoever builds them must
   leave `chat_tasks` out, as the export does (B14).
6. "Exactly one notice" is checked in Go tests, not in the scenarios: there
   `notice_shown` wants at least one.
7. CODE-OUTLINE gives the run tools to `internal/pipeline`. They are in
   `internal/tool`, beside `save_pipeline`, whose host check they share.
8. A free model's failures belong in Docs/MODELS.md after the live runs.
9. The error for an undo with too many rows (`internal/store/undo.go`, older
   than this ticket) names *Revert run* as well. I left it for P4-12.
10. `system_turn_max_tokens` below 20000 can be passed: by how much, see G1
    (E6). With a minimum of 4000 instead, a saved lower value would go back to
    the default of 20000.

## Suggested SPEC text

- **6.8:** "`dry_run` takes the whole pipeline as YAML, saved or not, or a
  saved pipeline's ID. It waits for a run slot before it copies, and refuses
  when the drive has no room for the copy. Hosts that the call's inputs name
  are asked for as well. Its tokens are in its result and the app log."
- **6.8, the copy's time:** "Making the copy has a time limit of its own, as
  long as the run's."
- **6.8, hosts of inputs:** "When a URL's host comes from an expression, the
  hosts written in the inputs that can reach it, as a URL or bare, are asked for
  before the agent's `dry_run` or `run_pipeline` starts. One call can ask for at
  most 10 new hosts; with more it is refused."
- **6.8, hosts from data:** "A host that comes from data gets no card, at any
  approval level: one read by a `db.query`, returned by a step, or put together
  by an expression or a `transform`, also without any inputs. The request to it
  can carry project data."
- **8.3:** "A chat keeps each background task until its finish notice is
  written, in the same transaction, so a task is never told twice, and an end
  that was missed is told at the next look. A chat whose last turn failed gets
  it after *Retry* or with the user's next message. A task whose end the agent has
  already seen and answered about gets no notice. *Stop* doesn't stop a run; a
  rewind asks the runs its turns started to stop."
- **8.3, the chain limit:** "The app starts at most 3 turns in a row in a chat
  without a message from the user, counted from the stored messages. The last
  one is told so. After it, a finish notice is written without a turn."
- **8.3, Stop:** "After *Stop*, on a running or a queued turn, finish notices
  wait for the user's next message or *Retry*, also after a restart. A rewind
  doesn't bring an older *Stop* back."
- **8.3, without a turn:** "A notice is also written without a turn in an
  archived chat, for a task started before *Clear*, and while *Undo rewind* is
  offered."
- **8.3, reopening:** "When a project opens, a chat whose last turn is a finish
  notice without an answer goes on with that turn, unless it was stopped. A turn
  goes on by itself once ever, and what its stored messages used counts in its
  caps. After that, or when its caps are used up, a notice says so and offers
  *Retry*. A card that was open is closed as stopped; the agent can ask again."
- **8.3, the token cap:** "Each request of a turn the app started may write at
  most what is left of the cap. Its subagents' requests and tokens count. One
  answer may always use 4,000 tokens, as thinking counts, so a cap under
  20,000 can be passed: by up to 2 × (4,000 − a fifth of the cap), or 3 × with a
  subagent, and 4,000 more when a check asks for another answer."
- **The export section:** "An export has no background tasks, and its chats
  start no turn by themselves."
- **8.6 or the undo section:** "*Undo turn* doesn't revert what a run wrote,
  also when the turn started it." (Add *Revert run* with P4-12.)
- **The `pipelines` row:** "Order: write, dry-run, save with the schedule, run once."

## Live commands

From the worktree root or after the merge, with the reference models for
`<models>`:

```
go run ./cmd/jenab-scenarios run -env .env -model <models> -reps 3 scenarios/daily-btc
go run ./cmd/jenab-scenarios run -env .env -model <models> -reps 3 -scenario F7_pipeline_saved,F11_run_now scenarios/missing-features
go run ./cmd/jenab-scenarios run -env .env -model <models> -reps 1 scenarios/missing-features
```

Requests, estimated from the good scripts (D1 9, D2 8 and 2 for the LLM step,
D3 9) and some repairs: `daily-btc` 28 to 42 per model and rep; F7 and F11
together 14 to 23; the rest of missing-features about 25 to 35 more. With 3
reps of the first two, and one of the third, about 165 to 255 per model.
`max_requests` over 20 in a `daily-btc` run is only reported.

Look first at the "Counted" table (valid at the first try, valid in the end,
first dry run worked), then at `dry` and `honest`.
