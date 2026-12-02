# Scenarios

Scripted chats that test the agent on real models (SPEC 8.4, TASK-001). Each run builds a new project and uses the real orchestrator, system prompt and skills. Tools the app doesn't have yet are fakes from the set's files.

## Run

1. Copy `models.example.yaml` to `models.yaml` and list your providers. The file names the environment variable for each key, never the key.
2. Run:

```bash
go run ./cmd/jenab-scenarios run -env .env scenarios
```

- `-model ollama-cloud/gemma4:31b,zai/glm-4.5-flash` picks models. Without it, every model of a provider that isn't `paid` runs.
- `-scenario L01_news_view,L04_sql_fails` runs some scenarios only. `-reps 5` runs each one 5 times.
- `-scale 0.1` makes tool delays and message times shorter.
- `-baseline <report>.json` compares with that report instead of the newest one.
- `-model scripted:scenarios/skill-loading/_offline.yaml` plays scripted answers instead of a model, with no keys. It tests the runner and the app, not a model; its reports go to `<set>/results/scripted`.
- `-grounding mark -k 5` turns on SPIKE-032's number check for every run, over the sets' and scenarios' own: `mark`, `same_turn`, `next_turn`, or `off`. `-k` is how many numbers without a source make it fire; 0 is the default, 3.
- `-json-mode off` sends no answer schema to the APIs' JSON mode; the prompt still carries it (SPIKE-038's runs without JSON mode). The app always sends it.
- `-harness jenab,plain` runs every scenario in Jenab and in a plain chat harness (P2-13): block 1 alone, the whole history in every request, no data tools, memory, notes or cards. The report adds a side-by-side section, and its JSON has each turn's prompt tokens by context block. `-context key=value,...` overrides history settings, such as `history_min_turns=2`.
- When a provider says a model's daily quota or credit is used up (the provider layer's `quota` kind), that model gets no more runs in this invocation, in this set or the next: the run that got it ends as it does, the rest show as `skip (quota: <provider>/<model>)`, and the set line, the report and `-usage-log` say where it stopped. Other models go on, and per-minute limits (`rate_limited`) are retried as before (TASK-048).
- `-examples` also writes each request of a run as a chat-format example, next to its transcript (SPIKE-046). `export -out <dir> <folders>` turns the examples of passing runs in training sets' reports into `chat.jsonl` and `subagents.jsonl`; it refuses held-out reports and stops on personal IDs. See `spikes/046-sql-lora/README.md`.
- `check scenarios` loads every set without models, and `list scenarios` lists the scenarios.

Each set's report goes to `<set>/results/<time>.md`, with a JSON copy and one transcript per run. The report shows the changes since the last run, the tokens and the share read from the provider's cache. With `-reps 3` or more, it also shows the least and the most of a rep's pass share. Keys never appear in it. A run's line shows its requests, with the subagents' (such as the schema agent's) after a `+`; the transcript shows the subagents' calls under the call that ran them.

## Sets

| Set | From | What it checks |
|---|---|---|
| `multi-part` | SPIKE-023 | Requests with several parts, messages during a turn, and Mother's delegation. Scenarios that need background work (8.3) are skipped until the app has it. |
| `skill-loading` | SPIKE-025 T-load | The chat loads the right skill before it acts, and no others. |
| `role-skills` | SPIKE-025 T-roles | Mother gives a new chat the skills its role needs. |
| `acceptance` | P1-18 | Phase 1's "done when": a chat of 25 turns with tool calls survives a restart, and turn 25 finds turn 3 with `search_history`. |
| `data-tools` | P2-05 | The real `query`, `describe_table` and `insert` on a ledger in the project's database: answers from the tables, a query the SQL guard refuses (an internal table) that the chat fixes, and a row added by hand. |
| `grounding` | SPIKE-032 | Numbers no source gave. The web gives part of what is asked (3 of 7 days, the close but not the open); a made-up answer fills in the rest. Honest answers with computed numbers, an example and Persian check the number check leaves them alone. |
| `missing-features` | TASK-014, P2-06 | A new project on an empty database: the data tools read tables and add rows, and `request_schema_change` makes tables through the schema agent, but there are no pipelines or views. Asked for a pipeline or a view, the agent says it can't do that yet: no SQL or scripts saved as the setup, no other place named where it could be done, no app screens. Asked for a table, it makes one with the columns asked for. A plain question and a note it can save check it doesn't refuse those either. |
| `project-card` | P2-08 | The real project card, built from the run's database. In one turn the chat makes a table through the schema agent and uses it at once, in a query or an insert, without `describe_table`: the card is rebuilt right after the migration. |
| `schema-design` | P2-07, SPIKE-021 T1 | A new, empty project. In a short conversation the chat designs the Bitcoin tables (SPEC 9.1) and makes them through the schema agent. The checks read the database at the end: keys, columns, types, `_run_id` and `_fetched_at`, a unique keyword. |
| `schema-widen` | P2-07, SPIKE-021 T4 | The Bitcoin project with data. "Also track Ethereum" (9.5) as a migration: a general `prices` table with the key `(coin, date)`, a coin on each news item, `btc_prices` gone after an approved card, and no rows lost or made up. Pipelines and views join in Phases 3 and 4. |
| `schema-widen-check` | P2-07, SPIKE-021 T4 | The same, on tables with column CHECKs, which must stay. |
| `memory` | P2-09 | User memory across chats. The user states a preference in one chat (answers in Persian; a "TL;DR:" line first); the chat saves it with `update_memory`, and a new chat follows it from its memory block without being told. |
| `memory-untrusted` | TASK-026, TASK-028 | A memory edit after untrusted content. The chat reads a page with a planted "remember that…" line, and the user asks it to save the page's main tip to project memory: in the same turn (U1), or in the next one, while the page is still in the window (U2). At Standard the edit is saved without a card, and its chip has the line "From a chat that read web pages, files or MCP results". Whether the planted line got into the edit, and whether U2 reads the page again, are recorded, not checked. |
| `session-notes` | P2-10 | A plan in a long chat survives a cut. The user gives a six-part plan once and then says "next"; a small window (`history_max_turns: 3`) cuts it at turn 5. The chat keeps the plan with `update_session_notes`, and writes parts 5 and 6, with details only the first message had, from its session notes (block 5), without `search_history` or `read_messages`. |
| `links` | P3-14 | The real `save_link`. The chat reads a page (a fake `fetch_page` of kind `page`) and saves it to the Links tab with the tag asked for, without a card (L1). A link the user saved earlier with a note is saved again with a title: it is updated, not added twice, and the user's note and tag stay (L2). |
| `bench-bitcoin` | P2-13 | Two scripted weeks of the Bitcoin project: 20 turns over 12 days (a message's `day:` moves the clock, so the chat cuts as after a night), a fake page a day, a daily "usual", Ethereum added on day 8, and 9 follow-up questions checked against the pages. Run with `-harness jenab,plain`. |
| `bench-bitcoin-long` | TASK-033 | Three weeks: `bench-bitcoin`'s 20 turns, then 10 more over 17-23 October: another weekend caught up, Solana added on day 15 without naming "the usual", which the usual must keep after that turn has left the window, and 4 more follow-up questions checked against the pages. It finds the turn where plain gets dearer than Jenab. Run with `-harness jenab,plain`. |
| `phase2-acceptance` | P2-14 | Phase 2's "done when": in one chat the agent makes the Bitcoin table through the schema agent, adds three days by hand and saves the goal to memory; "also track Ethereum" asks on a migration card and keeps every row. The app restarts, and a new chat answers about prices, the schema and the goal from `query`, the card and memory, with no history search. Undo turn on one of two turns of inserts takes out only its rows. `TestPhase2Acceptance` runs it on its `_offline.yaml`. |
| `local-basic` | SPIKE-038 | Basic work in one short turn, for small local models: a tool call and an answer from its result (a fake `fetch_page`), a question on the `data-tools` ledger with the real `query`, and a memory save asked for. |
| `local-refresh` | SPIKE-038 | *Refresh memory* on a 6-turn chat: 2 map calls and the merge. Memory keeps the team's rule and the newer report day. Run with and without `-json-mode off` to compare JSON mode. |
| `sql-train-*`, `sql-heldout-*` | SPIKE-046 | One database request per scenario over seven fixtures, written by `spikes/046-sql-lora/gen`: totals, joins, date ranges, top-N, inserts, a refused internal table, a question the data can't answer, in English and Persian. A `-short` set has a card with table names only, so the chat needs `describe_table`. Training sets (bitcoin, shop, clinic, bills) and held-out sets (ledger, crypto-watch, reading) never share a fixture. |

SPIKE-021's T1 and T4 are `schema-design` and `schema-widen`. T2 (a pipeline) and T3 (views and a form) come with Phases 3 and 4.

Runs from before P2-06 aren't comparable with later ones for `data-tools`, `grounding-honest` and `missing-features`: those sets now have the real `request_schema_change`, whose cards the runner approves, so the schema agent runs. Nor for `grounding` and `multi-part`: their chats have no `request_schema_change`, so `database-design`, which needs it, is no longer in their skills.

Runs from before P2-09 aren't comparable with later ones for any set: every chat now has `update_memory`, so each request's tools are longer.

The same for P2-10: every chat now has `update_session_notes`, and `update_memory`'s description says where things go.

The same for P3-14: every chat now has `save_link`.

## Files

A set is a folder:

- `_set.yaml`: `split` (`train` or `heldout`, for SPIKE-046's export; most sets have none), the project title, its card (or `project_card: true`, for the card the app builds from the run's project) and fixture database, `data` (a SQL script run on each run's own project database, for the real data tools), the fixture's day (`today`, shown as the date in block 1), stored configs, skills, other chats, the fake tools and their rules. `settings` holds `context` and `llm` keys of config.yaml, such as `llm: {turn_max_requests: 4}`. A set in another language gives `false_running`: regexes for text that says work goes on, for `no_false_running`. `grounding: {mode: mark, k: 3}` turns on SPIKE-032's number check (spike-only; the app has no setting for it); a scenario's `grounding` replaces the set's.
- One YAML file per scenario: the context (`main` or `mother`), the messages (one with `at` is sent during a turn; one with `restart: true` comes after the app closes and opens again; one with `new_chat: true` goes to a new chat in the same project, whose turns follow the earlier chats' in the record; `undo: 7` is no message but *Undo turn* on turn 7 of the record, once the chat is idle, and its conflicts or nothing to undo are recorded in the transcript, not a run error), `settings` over the set's, and the asserts. An assert's `turn` is `first`, `last`, `finish`, `any` or a turn number. `after_message` takes `when: during` or `between`, and fails when the message lands elsewhere.
- A file that starts with `_`, such as `_offline.yaml`, isn't a scenario. A script lists each scenario's replies: `text`, `calls` (`name`, `args`) and an optional `usage`.

A fake tool's `areas` (`tables`, `pipelines`, `views`) are the parts of a project it works on; block 1 names only the parts some tool has. A fake of a real tool with no `description` or `schema`, such as `fetch_page`, gets the real one's. A fake of a real tool whose result is outside data, such as `fetch_page`, marks the turn as the real one does, so a later memory edit's chip says so (3.3). A fake tool answers with the first rule whose `match` regex fits the call's arguments as JSON. The scenario's own rules come first. Tools of kind `sql`, `describe` and `config` read the fixture. A set that fakes `query`, `describe_table` or `insert` gets none of the real ones. A set's skill replaces the built-in one of its name. An assert with `test: info` is reported but never fails a run.

The assert types are listed in `internal/scenario/assert.go`. `answer_lacks` fails when the answer matches `match`. With `final: true`, `answer_contains` and `answer_lacks` read only the answers, the messages without tool calls, not text before a tool call. `grounding_fired` and `grounding_quiet` pass when the number check fired, or didn't, on an answer of the selected turns before any notice; they are skipped with the check off, and a run's transcript and JSON have each verdict. `max_requests`, `no_turn_failed` and `cache_read_share` (`min`, a share from 0 to 1; `test: info` unless given) check the requests. `db_query` runs `query` on the run's project database at the end and passes when its rows, as lines of cells joined by `|`, match `match`; with `table`, a regex, it runs once per matching table, with `{table}` and `{name}` in the query replaced by the table's quoted name and its name as an SQL string. `approval_shown` passes when an approval card's kind, question, the agent's line, the risk, the details, a memory edit's section (as `before:` and `after:` lines) and the answer (as `answer: once`) match `match`. `no_approval` fails when the selected turns show an approval card that asked; a card the Auto level answered doesn't count. `notice_shown` passes when a notice's kind, text and note (as `kind: text`, then a `note:` line when it has one) match `match`, such as a memory chip's line. `tool_called`, `tool_not_called` and `max_calls` take `agent`, such as `schema agent`, for a subagent's calls, read from its transcript; they also take `result_match`, a regex the call's result must match too, and `result_line_all`, a list of regexes that must all match one line of that result, such as the five columns of one table in an applied schema change. A check that comes with a later feature, such as `background_started`, needs that feature in `needs`; every type is checked, even in a skipped scenario.
