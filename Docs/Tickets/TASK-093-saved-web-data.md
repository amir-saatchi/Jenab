# TASK-093 — Auto asks after the agent read saved web data
**Type:** Task
**Status:** Done
**Gate:** 4
**Needs:** P4-06, P4-11

## Goal
At the approval level Auto, a new website needs no card while the turn has read nothing from outside (8.8). A pipeline can save web text into a table, and the agent read it back with `query` as if it were the user's own data. A planted line could then steer it to a new website without a card. The user decided on 2026-12-23: once the agent has read table rows that came from the web, Auto asks before a new website for the rest of that turn. Nothing else about the levels changes.

## Scope
1. Mark the tables that hold data from outside, in the same transaction as the write.
2. Tell which tables a query reads from SQLite, not from the query's words.
3. Mark the turn that read such rows, so that the mark survives a restart and *Retry*.
4. Every other way table rows reach the agent: errors, failed runs' notices, history cards, `search_history`, the filter values of an open page.
5. Every other way outside values reach a table: forms, runs with inputs, migrations, foreign keys.
6. Projects from before this change.

## Done when
- A new website asks at Auto after a query on a marked table, a count alone included, until the user's next message.
- Pages open beside the chat as before, and views take no more time.
- What can't be told counts as outside.

## Result
Done on 2026-12-24. Report: [TASK-093-report.md](reports/TASK-093-report.md).

- **Marks:** `_jenab_outside` lists the tables that ever got values from outside. A mark is for the whole table, follows a rename and ends only when the table is dropped (8.8).
- **Reads:** the query worker takes a query's tables from SQLite's `EXPLAIN`: about 5 to 20 µs more for the agent's and the pipelines' queries. Views don't ask for it.
- **`search_history`** counts as reading outside content now, as `read_messages` did.
- **Old projects** get their marks from the change log at the first open, then from one check of the old chats. Until that ends, every table counts as marked.
- **Review:** two rounds. The first found that the notice of a failed run lost its mark at the user's next message. That and everything else found is fixed. The full test suite passed on the merged code.
- **Not checked:** no model and not the built app; no real old project; the check of old chats on a large `chats.db`. Linux and macOS were compiled, not run.

Open:
- Auto asks more often than strictly needed: after any `search_history`, and for a table that also holds the user's own rows. The user can't take a mark away.
- `bucket_list` shows keys, which a pipeline can make from web text. They don't count.
- An agent tool that starts a run (P4-09) must say whether its turn read outside data (`pipeline.Request.Outside`), and mark the turn when it shows the run's output or error.
