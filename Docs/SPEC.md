# Spec v0.7 — Project Storage, Context, Views and Pipelines

> **v0.7:** semantic recall, decided in SPIKE-033 and Later in Gate 1 (R-124 to R-127), so the design leaves room for it without a v1 promise: a rebuildable `index.db` per project with message vectors, file chunks, their FTS table and vectors, stored as int8 at full width, out of the change log, undo and exports, and rebuilt when damaged or when the embedding model changes (2.1, 2.7, 2.9); hybrid `search_history`: FTS5 and embedding cosine, the top 50 of each merged with RRF (k = 60), and `matched` on each hit (2.3, 8.1); an embedding call that marks each text as a query or a document, with prefixes from the model's settings, the `embed` alias, and int8 made in Go (3.8, 3.9); `bucket_search`, files chunked by heading at 1,200 bytes, what is indexed, and how the sweep frees old chunks (4.4, 4.9, 8.1); embedding stored texts as background work, and a search query embedded right away (7.6); the embedding model in *Settings → Models*: which chats are embedded, *Embed files too*, and asking before a new model (3.9); no built-in embedder for now (11). The open points were decided the same day (QUESTIONS 37–49): long messages split like files, prefixes only from the user, Ollama and `openai_compatible` first, FTS hits when the query can't be embedded, all chats by default, a new model embedded in open projects at once and in the others when they next open, what `bucket_search` indexes, vectors deleted with their messages, turning search by meaning off, and an FTS-only `bucket_search` first (R-128).
>
> **v0.6:** API connections: saved APIs with the user's key, `connect_api`, `call_api` and `api.get`; secrets are used only through connections (6.5, 6.7, 6.9, 8.1); read-only workspace with `list_files`, `read_file` and `search_code`, and the plan for code tools later (8.5); connections and workspace in the project card (3.2) and `registry.db` (2.4); Mother chat, chat titles and roles, `list_chats`, `create_chat` and `send_to_chat` (2.3, 3.1, 8.1, 8.3, 8.6); MCP servers, draft (8.7); layout per chat, the open-page notice and `open_page` (5.9); page header and the `card`, `filter`, `button` and `image` blocks (5.9, 5.10); `set` and `bulk` row actions and the `badge` format (5.3); theme and tones (5.11); approval card, question form and `ask_user`, approval levels (8.8); skills (3.1, 8.1, 8.9), decided in SPIKE-025; *Refresh memory* replaces *Recheck memory*: it applies edits, writes a summary to the session notes and ends with a cut (3.1, 3.3–3.6); model catalog and first run without a wizard (3.9); pipeline page with Flow and Steps views, and *Pause schedule* (6.10); model picker per chat (3.9); app shell, project settings and window sizes (5.12); the waiting bar above the composer (8.8); starter prompts (3.9); Markdown styling with shadcn Typeset (5.8); right-to-left text (5.8); SPIKE-023 decisions: the prompt rule, status polling, `turn_max_requests`, messages during a turn and batched notices (7.6, 8.3), and Mother's delegation guidance (8.6); Gate-2 high-fidelity decisions: Mother's gradient colour (8.6), the folded sidebar rail, a resizable dock and Settings as a full view (5.12), `remark-gfm`, explicit list and table directions and the Vazirmatn font (5.8), *Settings → Usage*, *Other models*, *Open the example* and Ollama first when it runs (3.9), and *Inspect* in the turn footer (8.4); Phase 1 providers: Anthropic, OpenAI, Gemini, OpenAI-compatible and Ollama (3.9); web search with Tavily or SearXNG, Brave later (6.5); `thinking` message parts, stored with their signature so they can be sent back unchanged (2.3, 3.8); running background tasks in Mother's chat list (8.6); the Runtime panel in the developer tools (8.4); what *Stop* cancels, open tool calls closed as cancelled, and kept partial text (8.3); cancelled writes never commit (7.3); LLM stall timeouts (3.8); one source format for who did something, in the change log, chats, objects, links and approvals, with `app` for the Mother chat (2.3, 2.5, 4.2, 4.6, 8.8); subagents: one level, transcripts in the bucket, changes undone with the parent turn (8.1, 8.6); the app is named Jenab, so internal tables start with `_jenab_` and the lock file is `jenab.lock` (was the working name Burrow); Linux as a beta, shipped as an AppImage (2.8); user settings in `config.yaml` instead of `config.toml`, so one YAML library reads every config and comments survive saves (2.1); app files stay in `<user data dir>/Jenab` and only projects move with the data folder (2.1); limits split from provider pressure: chat calls never wait for a slot, `max_parallel_calls` 8 for background calls, a limit per provider, `max_subagents_per_chat` 5, limits change without a restart (7.6), provider error kinds, waits and one pause per provider (3.8), and who retries what (6.5, 8.3); planned limits for `run_command`: the agent states each command's memory need and the app checks it at the start, a hard stop at 500 MB, high count limits as a safety net, and below-normal priority (8.5, SPIKE-026); a rail separate from the left sidebar, with projects, *Waiting*, schedules and Settings, a bottom bar with work, commands, pipelines, context use, memory and provider problems, no tabs, and chat shortcuts (5.12); `llm.decide` planned for later, from SPIKE-027 (6.5); OpenAI through the Responses API, a local Ollama through its native API, and the Anthropic thinking settings (3.8, 3.9); nothing set up when the app ships, presets in *Connect*, base-URL placeholders kept in the keychain, and typed-in models when a provider has no model list (3.9, 7.6); bucket details: a version row for every put, how `move` numbers versions, and how each type is served (4.2, 4.3, 4.7); chats: a sequence number per chat, a `role_changes` table, and what *Clear* removes (2.3, 8.6); history search: a chat column in the index, ranking among the newest 2,000 matches, and a Go scan for *Search inside words* (2.3); readable text: the BOM first in the charset order, `data:` URLs removed, bounds for tables, and the next offset in the preview footer (3.7); `read_messages` at most 20 turns a call and `bucket_list` pages of 100 (8.1); agent loop: a cut on the first turn after a restart, the wait in `chat:status`, *Retry now* ends the provider's pause, the `turn_failed` card, what *Stop* keeps of an unfinished answer, calls in the last request closed unrun, a message during the last request answered, *Clear* only between turns, and the chat list row (3.6, 8.3, 8.6); a message after *Stop* starts a new turn, *Retry* after a restart, a role change waits for the next cut, and the `answer_cut` notice (8.3, 8.6); approvals: `fetch_page` asks for each new host, the Once, Always and Deny grants, the newest decision counts, a card closed by *Stop*, and the level notice (6.7, 8.8); skills: a folder with `SKILL.md` and extra files, `load_with` text added to the tool's result within the limit, the `skill_loaded` chip, and *Clear* keeps loaded skills (8.6, 8.9); Gate 1 priorities: `script.starlark` and the GDELT news source move to later (6.5, 9.2, 11).
>
> **v0.5:** model-neutral rule (1, 3.8); dependents in the project card (3.2); query options for view filters (5.2); page format and virtual rows for tables (5.3); chart size rules (5.4); frontend rules (5.8); exact `for_each` rules (6.3) and `flatten` (6.4); `feed.read`, search sources and search providers, no keyless web search (6.5, 8.1); `read_feed` and `read_config` tools (8.1); `op` field for migration steps and full dependent configs for the schema agent (8.2); turns and background work, draft (8.3); scenario runner and turn inspector (8.4); pages built from blocks, a block registry and where pages open (5.9, 5.10), pie charts (5.4) and `stat` views (5.10); corrected Bitcoin example with news from feeds, a news view and a new news key (9); repair loop (10).
>
> **v0.4:** agent SQL guard that does not depend on a driver's authorizer (2.2); rules for agent tables: explicit primary key, no triggers or SQL views (2.2); indexed row keys and per-row before-images in the change log, 90-day undo window (2.5, 2.6); structured migration steps instead of agent-written DDL, plus a schema guard before commit (7.5, 8.2); bucket write order for crash safety (4.3); file bytes kept for the undo window, with the cost shown (4.4); WAL checkpoint, cache and temp-file rules (7.2); expression sandbox rules (6.4); keychain rules (6.7); rules for long migrations and tries (7.5); warning for cloud-synced folders (2.1); crash recovery on open and the `interrupted` run status (2.7, 6.2); message-before-change order (2.3); safe-copy rule for `VACUUM INTO` (7.5); full-text search rules for English, German and Persian (2.3); cron syntax, day matching, DST and time-zone rules, and the wall-clock check with resume events (6.2); Starlark sandbox limits, with `db.query` through the parent and the memory cap on every OS (6.5); config parsing rules (1) and the schema check (10); readable-text pipeline for web pages (3.7); provider layer rules, with truncation, Ollama and OpenAI-compatible provider rules (3.8); app updates and the storage format version (2.8).
>
> **v0.3:** added project storage, change log and undo (section 2), context and memory (3), bucket and links (4), agent tools and the schema agent contract (8). Changed: table pagination and sorting, filter defaults, update forms, row actions, `upsert` replaces `replace`, `llm.select` returns original items, secret and network rules, catch-up for missed runs, re-validation instead of failing on `schema_changed`, migrations in one transaction, validation of view columns against query results.
>
> **v0.2:** added concurrency and database access: async data layer, short write transactions, batched inserts, write priorities, schema-version checks for running pipelines.

This spec defines:

- how a project is stored on disk (section 2)
- what the agent sees each turn and how memory works (3)
- the per-project bucket (4)
- the formats the LLM generates most often: **views and pages** (5) and **pipelines** (6)
- concurrency rules (7) and the agent's tools (8)

Rules of thumb: **views read, pipelines write. Tables hold data, memory holds intent.** Views never call the web or an LLM. Pipelines never render UI. Data never has to pass through the LLM's context to reach the database.

---

## 1. Conventions

- Every config has `version: 1`. The runner rejects unknown versions.
- Configs are stored as JSON internally and shown/edited as YAML. Both parse to the same structure.
- **Config parsing** (SPIKE-013):
  - **Library:** YAML is read with `go.yaml.in/yaml/v4` as a node tree (v3 until 2026-11; SPIKE-002 planned the move once v4 was final). Jenab's own loader builds the value and records a line:column for every JSON path.
  - **Rejected:**
    - duplicate keys (in YAML and in JSON)
    - anchors, aliases, merge keys (`<<`) and tags
    - keys that are not strings
    - `NaN` and `Inf`
    - nesting deeper than 64
    - files over the size cap
  - **Values:**
    - `yes`, `no`, `on` and `off` stay strings.
    - Dates stay text.
    - Numbers with a leading zero, such as `0755`, are rejected; the fix is to quote them.
  - **Display:** JSON is shown as YAML with the node styles reset, and multi-line strings (SQL) are shown as `|` blocks. The round trip gives back the same JSON.
- IDs are `snake_case` and unique within a project.
- Every config is validated before it is saved (section 10). Invalid configs are never stored.
- Validation errors are returned to the LLM with a path, e.g. `steps[2].with.table: table "btc_price" not found (did you mean "btc_prices"?)`.
- Dates are stored as ISO 8601 text: dates as `YYYY-MM-DD`, timestamps as RFC 3339 in UTC (`2026-09-27T08:00:03Z`).
- Durations use Go syntax (`500ms`, `60s`, `5m`, `2h`). Longer periods in lifecycle rules, filter defaults and `feed.read` `since` use `d`, `m`, `y` (days, months, years).
- Internal tables start with `_jenab_`. The agent cannot see or query them (2.2).
- Agent tool names use underscores (`read_ref`), because LLM APIs do not allow dots in tool names. Pipeline step names use dots (`http.get`).
- **Model-neutral** (SPIKE-021):
  - Prompts, guides, tools, schemas, error messages and the repair loop are the same for every model.
  - Nothing above the provider layer (3.8) knows which model runs.
  - A guide or schema change is kept only if it helps, or is neutral, on every tested model.

---

## 2. Project storage

### 2.1 Layout

```
<user data dir>/Jenab/        app files, always here
  config.yaml                 user settings; secrets stay in the OS keychain
  registry.db                 project list and user memory
  logs/                       jenab.log, rotated (Q36); crash-*.log, the last 5 crashes
  snapshots/                  registry.db backups before a format update (2.8)
<data folder>/                ~/Jenab unless changed in Settings → General (3.9)
  projects/
    <project_id>/             stable ULID; the display name is stored separately
      project.db              the project's state
      chats.db                the project's logs
      index.db                search index for semantic recall, can be rebuilt (2.9, later)
      objects/ab/12/ab12f9…   bucket contents, named by SHA-256 (section 4)
      snapshots/              VACUUM INTO copies taken before destructive migrations
      tmp/                    dry-run copies and partial downloads
```

- `<user data dir>` is `%LOCALAPPDATA%` on Windows, `~/Library/Application Support` on macOS and `$XDG_DATA_HOME` or `~/.local/share` on Linux. Moving the data folder moves only the projects; the settings, registry and logs stay, so the app can always find them.
- `config.yaml` is read into typed settings with the same YAML library as the configs (10). Saving from *Settings* keeps comments the user wrote. An unknown key, a wrong type or a value out of range is logged with its line and replaced by the default, so the app still starts. A file that doesn't parse at all gives the defaults; the next save first keeps a copy of it as `config.yaml.broken`. The settings are one YAML document: a file with a second one counts as one that doesn't parse.
- **Settings that guard something are strict in doubt** (TASK-102). One that guards access or deletes history gets its strictest value, not the default, when it is there and can't be used, or when an unknown key looks like it:

  | Setting | In doubt |
  |---|---|
  | `mcp_ask` | `every` |
  | `mcp_off` | other apps (MCP) are off, and can't be turned on until the line is corrected |
  | `approvals.default_level` | `strict` |
  | `downloads.allowed_mime` | no type is allowed |
  | `scheduler.paused` | paused at a start; while the app runs, *Pause all* stays as it is |
  | `scheduler.run_preview_days`, `scheduler.run_keep_days` | 36,500 days, also their maximum |

  A file that can't be read gives all of these. One that doesn't parse gives them too, except that *Pause all*, `allowed_mime` and `mcp_off` follow what can be made out in its lines.
- **A save keeps what the user wrote** (TASK-102):
  - It starts from the file as it is at that moment, so an edit by hand stays and applies with it. Nothing watches the file.
  - A value that can't be used stays as written until the user corrects it or changes that setting in the app. A setting chosen in the app is always written.
  - A value two settings share (`&u` and `*u`, or `<<`) changes only where the user changed it. A save that would take out a value another place uses is refused and names the line.
  - A file with a key twice isn't saved over; the message names both lines.
  - **When a save fails,** what it makes stricter, such as *Pause all* or turning other apps off, is in force until the app closes, and the next save that works writes it. The app says so. Everything else in it is refused.
- **When the projects move** (TASK-098): only when `config.yaml` gives another data folder; `data_folder: ""` gives the default, `~/Jenab`.
  - **In doubt nothing moves:** a file that can't be read or is gone, or a `data_folder` that is missing, has no value, is there more than once or can't be used. The app keeps the last recorded data folder (the file `data-folder`), or the default with no record, and every project opens from where it is. Settings and the log say so, unless every project is in the default folder, no other folder is recorded and nothing in the file is wrong.
  - **A save in Settings** then keeps the user's `data_folder` lines, unless the user chooses a folder there. Without a line, it writes the folder in use if every project is in it, and else none, until the user chooses one.
- Only one copy of the app runs at a time: a second one says Jenab is already running and quits.
  - A second start while the first copy quits waits up to 15 s for it to let go of the app lock, then starts. MyGo gives up the single-instance check as quitting begins, before the shutdown has closed the databases (TASK-067).
- **Crashes** (TASK-067): a panic that nothing recovers, on any goroutine, or a fatal error ends the app. Go writes the panic and every goroutine's stack to `logs/crash-<time>-<pid>.raw` as well as to stderr; the windowed app has no console. MyGo's `App.Run` sends the crash output to its own `crash.log` in the same logs folder until the app takes it back as it becomes ready; a crash in between is kept there, and the next start treats it as the app's own (TASK-084).
  - The next start turns the file into `crash-<time>-<pid>.log`, with every key and field replaced by `[secret:NAME]` (6.7), and keeps the last 5. It hides the secrets of the providers set up then and, where the keychain can list them (Windows), every other secret it holds for Jenab; then anything shaped like a key (a bearer token, a field named like a key, a known prefix such as `sk-`) becomes `[secret]`, for a key removed since the crash (TASK-076), also inside escaped JSON (TASK-078). The keychain is read only when there is crash output to turn into a log. A run that quits normally leaves no file, neither the app's nor MyGo's.
  - It then shows a toast that stays until closed: "Jenab closed unexpectedly", the log's name, and *Open the log*, which opens it with the system's app.
  - If the `.log` can't be written, the `.raw` file stays for the next start. At the third failed try, or at the first once it is 7 days old, it is deleted, since it can hold keys, and a toast that stays says the crash log couldn't be kept (TASK-073).
  - Nothing is sent anywhere.
- A project folder is self-contained. Backup, export and delete work on the folder.
- A folder is never copied while the project is open, because the `-wal` file may hold committed data that is not yet checkpointed. Export uses `VACUUM INTO` (or the SQLite backup API) for both databases, then copies `objects/`. `index.db` is left out, since it can be rebuilt (2.9). So are the chats' background tasks (8.3), and an exported chat starts no turn by itself. Every `VACUUM INTO` follows the safe-copy rule in 7.5.
- If `registry.db` is lost, it is rebuilt by scanning `projects/`. The project's name is also stored in `_jenab_meta`.
- SQLite in WAL mode needs a local disk. Jenab warns when the data folder is on a network drive or inside a folder synced by OneDrive, Dropbox, iCloud Drive or Google Drive, since syncing the `-wal` file separately can corrupt the database. Backups go through export instead.

### 2.2 project.db

Holds the tables the agent designs, plus internal tables:

| Table | Holds |
|---|---|
| `_jenab_meta` | Project ID, name, schema version, storage format version, bucket lifecycle rules |
| `_jenab_columns` | Column annotations, e.g. `kind: object_ref` (4.5) |
| `_jenab_views` | View configs (the YAML as written) with type, title and revision (5) |
| `_jenab_pages` | Page configs, the same way (5.9) |
| `_jenab_pipelines` | Pipeline configs with revision, and the *Pause schedule* flag (6.10) |
| `_jenab_memory` | Project memory sections with revision (3.3) |
| `_jenab_changes`, `_jenab_change_rows` | Change log and the row keys each change touched (2.5) |
| `_jenab_runs`, `_jenab_run_steps` | Pipeline runs and step results |
| `_jenab_objects`, `_jenab_object_versions` | Bucket index (4.2) |
| `_jenab_links` | Saved links (4.6) |
| `_jenab_approvals` | Approved hosts, pipelines that may take websites from their data, Starlark script hashes, destructive migrations and MCP tools, each with who approved it: the user, or the Auto level (8.8) |
| `_jenab_notifications` | Notifications from runs and `app.notify` |
| `_jenab_outside` | Tables that hold data from outside the project, with since when and from what (8.8) |
| `_jenab_outside_check` | In a project from before TASK-093, the tables whose writers are still to be checked; otherwise empty |

Configs, memory and the change log live in the same file as the data, so a migration, the config updates it requires and its change-log entry commit in one transaction.

Internal tables are left out of the project card.

**Agent tables**

- Every table has an explicit primary key. Undo and the change log identify rows by primary-key value, never by `rowid`, which `VACUUM` may renumber.
- No triggers, SQL views or virtual tables in agent tables (v1). Views in the UI are view configs (section 5), not SQL views.
- Names do not start with `_jenab_` or `sqlite_`.
- **Match columns** (TASK-088): a table may name the columns that identify an item, such as `title` and `institution` (`match_on`). Jenab builds a match key from them and keeps it unique, so the same item can't be stored twice however a re-run spells it.
  - The key folds each value (`internal/matchkey`): Unicode NFKC, then full case folding, then:
    - combining marks are removed only where they are accents or optional points: after a Latin, Greek or Cyrillic letter (but Cyrillic й keeps its breve; ё folds to е), Arabic harakat (U+064B–U+0652, U+0670), Hebrew points (U+0591–U+05C7), and a mark with no letter just before it (at the start of a word, after a digit or symbol, or the one NFKC splits `´` into). Every other mark stays: madda and hamza (آ and أ aren't ا), Japanese voicing marks (`゛` and `゜` count as them, so か゛ is が), Indic vowel signs;
    - format characters (the zero-width non-joiner among them) and tatweel are removed; ي and ى become ی, ك becomes ک, Persian and Arabic digits become ASCII;
    - every run of spaces, punctuation and control characters becomes one space, trimmed. Folding twice changes nothing.
  - The folded values are joined with a separator that can't occur in a folded value. NULL and empty fold alike; an empty part matches only an empty part, and a row whose match columns are all empty gets no key and is never matched. A request's key is built by SQLite in the write's transaction, as the value would be stored.
  - The keys live in an internal table, so agent SQL, views and exports of the table don't see them. Every write path keeps them current in the same transaction: `insert`, forms and row actions, undo and redo, migrations, imports, and pipelines (Phase 4).
  - `create_table` sets them for a new table, and the migration step `set_match_on` sets, changes or removes them on an existing one. A table that already holds two rows with one key can't get it: the step is refused with the groups of duplicates, so they can be merged first.
  - A migration can't drop a match column, or rebuild a table without copying one: change the match columns first. A generated column can't be a match column, and a default that changes per call (`random()`, `CURRENT_TIMESTAMP`) can't make a stable key.
  - A table without match columns is matched on its unique columns, then its primary key.

**Agent SQL guard**

Agent-written SQL is only ever a single read-only query: `query`, `db.query`, view queries and the `from` query of the `copy_data` migration step (8.2). All writes are built by Go from typed requests (7.3), with table and column names checked against the schema and quoted.

Every agent query passes three layers, in this order. None of them depends on a driver-specific authorizer, so any SQLite driver works. SPIKE-007 tested 52 attacks and 11 normal queries against them on two drivers.

1. **Text check, in Go, before SQLite sees the query.** A small lexer that follows SQLite's rules for strings, quoted names and comments. It rejects:
   - more than one statement (some drivers run every statement in a string)
   - anything that does not start with `SELECT`, `WITH` or `VALUES`
   - names starting with `_jenab_`, `sqlite_` or `pragma_`
   - virtual table modules other than `json_each` and `json_tree`
   - `load_extension`, `rtreecheck` and the other functions on the deny list, where they are called
   - NUL bytes, `#`, a BOM, and any other character outside SQLite's plain token set
   - a query over 64 KiB, more than 500 `SELECT`, `WITH` and `VALUES`, more than 100 CTEs, or more than 2,000 SELECTs once each use of a CTE counts as a copy. This is an early refusal with a message the model can act on, not the safety limit: the worker (layer 3) is.

   This layer must come first. SQLite runs some PRAGMAs while *preparing* a statement: just preparing `PRAGMA query_only = 0`, or running `EXPLAIN` on it, turns read-only off. So no agent text is prepared, explained or inspected for columns before it passes this check.
2. **EXPLAIN check.** `EXPLAIN <query>` is compiled with NULL bound to every parameter, and its program is scanned. Tables opened by `OpenRead` are mapped to names through `sqlite_schema` (the map is cached by `schema_version`). The query is rejected if it:
   - opens a `_jenab_*` table, `sqlite_schema`, or the temp or an attached schema
   - opens a virtual table (`VOpen`) other than `json_each` or `json_tree`
   - calls a function outside the allow-list
   - starts a write transaction, or uses `OpenWrite` or another schema- or file-changing opcode

   Before it runs EXPLAIN, it prepares the query (without running it) in a form that only compiles when SQLite reads the whole text as one statement, so no hidden second statement is ever run.

   This catches access through CTEs, subqueries, `IN table` and index-only lookups. Row opcodes such as `Insert` are allowed, because CTEs and sorting use them on temporary tables.
3. **Query worker.** SQLite can't interrupt a query while it prepares it or inside one long function call, and it has no per-query memory limit, so agent queries run in a separate worker process that the OS can cap and kill (P2-01). The `copy_data` query is the exception: it runs on the writer, inside the migration.
   - The worker is the app's own executable, started in worker mode. Each project has up to 2, started when needed (one in the background when the project opens), stopped after 3 minutes idle and closed with the project. They die with the app.
   - The app runs layer 1. The worker runs layer 1 again, then layer 2 and the query, on its own connection: opened read-only, with `query_only`, `SQLITE_LIMIT_ATTACHED = 0` (without it, a read-only connection can attach and read any other file, such as another project's database), `SQLITE_LIMIT_LENGTH = 1 MiB` and `SQLITE_LIMIT_VARIABLE_NUMBER = 999`. A stored value over 1 MiB can't be read by agent SQL; `length()` still works. Each query reads its own snapshot.
   - A prepare-only request runs the layers without running the query, and returns the result columns with the `table.column` each comes from. Validation uses it (10, P3-02).
   - Memory: 256 MiB per worker. On Windows, a Job Object enforces it; elsewhere a watchdog in the worker checks every 20 ms and before each answer (on Linux it reads the peak from `/proc/self/status`, since `getrusage` can start at the app's own peak). A query over it is stopped with "the query used more than 256 MiB and was stopped". Sorts spill to temp files, which SQLite deletes when the worker ends.
   - Time: a `context` deadline, 2 s for views (5.7) and 10 s for `query` and `db.query`. Waiting for a free worker counts against the deadline; starting a new one does not (it has its own 30 s limit). A view query is the exception: its 2 s start when a worker takes it, and its wait for a worker is bounded by the page run, which closing the page or changing its filters cancels (P3-05). At the deadline, or when the caller cancels, the worker is killed and the next query starts a new one (about 35–70 ms, longer on the first start after an update). A killed worker leaves the database, the WAL and the writer intact.
   - The process code (`internal/proc`) is shared with the page workers (3.7).
   - At most 8 MiB of rows are returned to `query`. The rest are left out, as with rows past the maximum, and the result says so.

No single layer is enough on its own: EXPLAIN does not see PRAGMAs, and the worker's settings do not stop reads of internal tables. Only layer 3 stops runaway queries. The cost is about 2–4 µs for layer 1, 100 µs for layer 2 and 0.1–0.25 ms for the round trip to the worker (P2-01). If the driver offers an authorizer callback, it can be installed as an extra layer.

### 2.3 chats.db

| Table | Holds |
|---|---|
| `chats` | ID, kind (`mother` / `chat`), title, title_fixed, role, `tool_groups` (the chat's tool groups, fixed when it starts, 8.6), `publishes` (the channels it publishes on, 8.6), `skills` (8.9), `model` (3.9), default_page, created_by (a source as in 2.5: `app` for the Mother chat, `user`, or `message:<id>` of Mother's `create_chat` call), created_at, archived, `memory_reviewed_up_to` (3.5) (8.6); `ui_state` with the chat's layout (5.9); `seq`, which goes up with every change to the chat, for snapshot plus sequence (a session-notes save is counted by the tool result written right after it) |
| `messages` | ID, chat_id, turn number, role (`user`, `assistant`, `tool`), model, token counts, created_at |
| `message_parts` | message_id, seq, type (`text`, `thinking`, `tool_call`, `tool_result`, `image`, `notice`, `approval`, `question` (8.8), `quote`), content, `ref` to a bucket object for large outputs, preview |
| `session_notes` | chat_id, content (the agent's notes), summary (written by *Refresh memory*), revision, updated_at (3.4) |
| `review_chunks` | Results of *Refresh memory* per message range (3.5) |
| `role_changes` | Each role change: before, after, source and time (8.6) |
| `subscriptions` | chat_id, the event (`schema_changed`, `pipeline_run`) or `channel:<name>`, the filter as JSON, created_by (`user` or `message:<id>` of Mother's `create_chat` call), created_at (8.6) |
| `channels` | The project's channels: name, the one-line description, created_at (8.6) |
| `reports` | Reports published on channels: ID, channel, chat_id, message_id of the `publish` call, title, body, created_at (8.6) |
| `rewinds` | Each rewind (8.3): the turn the chat went back to, the last turn that left, the notice it wrote, the notes, skills and *Refresh memory* progress it replaced (for its undo), and the time |
| `rewound_messages` | The messages a rewind took out, with their parts as JSON, token counts and times; out of the chat, the context and `messages_fts` |
| `turn_state` | Per chat and turn, the session notes and loaded skills as they were before the turn first changed them, so a rewind can put them back |
| `messages_fts` | FTS5 index over text parts, used by `search_history`. See the full-text search rules below |

- A **turn** is one user message plus everything the agent does until it replies.
- Streamed text is kept in memory and written when a part completes. A crash loses at most the part in progress.
- The change log in `project.db` refers to messages by ID. These are plain IDs, not foreign keys, because they point into another file.
- **Full-text search** (SPIKE-011):
  - **Table:** `messages_fts` uses `tokenize = 'unicode61 remove_diacritics 2'`, `content = ''`, `contentless_delete = 1`. The rowid is the text part's rowid.
    - A second column holds the chat ID as one token, so a search in one chat stays inside the index.
  - **Normalization:** Go normalizes the text before indexing, and queries the same way:
    - NFKC
    - `ي ى` → `ی`, `ك` → `ک`
    - remove tatweel and Arabic diacritics
    - Persian and Arabic-Indic digits → ASCII
    - `ß` → `ss`
    - remove ZWNJ
  - **Query builder:**
    - Split on spaces and control characters, quote each term (doubling `"`) and add `*`; join with `AND`. At most 32 terms.
    - A term with a ZWNJ becomes `("joined"* OR "split form"*)`.
    - Terms match only the text column.
    - An empty query does no search.
    - No other text reaches `MATCH`.
  - **Ranking:** bm25 orders the newest 2,000 matches, so a common word stays fast. One hit per message.
  - **Snippets** are built in Go from the stored text, because the index text differs from it.
  - **Inside words:** `search_history` with `substring: true` (and the UI toggle "Search inside words") scans the text parts in Go instead, newest first.
    - It compares with the same normalization, plus lower case and Latin diacritics removed. A `LIKE` scan can't do that.
    - That is about 0.65 s per 100,000 messages, so it stops at 500 ms and returns what it found with a note.
  - **Measured on 100,000 messages (P1-07):** queries take 8 ms p50 and 17 ms p95, and 28 ms p95 in one chat. The index is 0.4 × the text size (SPIKE-011).
- **Search by meaning** (SPIKE-033). **Later,** not in v1 (Gate 1, R-124). The design below is kept for when it is built.
  - **Hybrid by itself:** once an embedding model is set up (3.9), `search_history` is hybrid. It has no new parameter and no option. On the spike's corpus, hybrid found 80–89% of the targets in the top 5, against 33% for FTS, and kept every message FTS found.
  - **Two lists:** the FTS list as above, and the cosine similarity of the query's vector to the message vectors in scope (2.9). The vector list is a brute-force scan in Go, about 40 ms over 250,000 vectors at 768 wide on all cores.
  - **Merge:** the top 50 of each list, merged with reciprocal rank fusion: score = Σ 1 / (60 + rank). An item in only one list keeps its one term.
  - **Not embedded yet:** a message without a vector, such as a new one or one in a chat that isn't embedded (3.9), is still found by FTS.
  - **When the query can't be embedded** (the call fails, or its provider is paused, 3.8), the search returns the FTS hits with one line saying they matched by words only. It never waits.
  - `substring: true` stays the Go scan above, without vectors.
  - **No score cutoff:** a vector search always returns something. In the spike, a no-answer query's best score (0.72 to 0.78) was above 7% to 52% of the real hits, and scores differ by model and width. Instead, each hit has `matched`: `words`, `meaning` or `both`. When no hit matched by words, the result starts with one line saying the hits are only the closest by meaning. The text is the same for every model (1).
  - The message FTS stays in `chats.db`, so `search_history` never depends on `index.db`.
- **Message before change:** message IDs are ULIDs made in Go. Before a tool call writes to `project.db`, the assistant message and its `tool_call` part are written to `chats.db`. A crash can then leave a message without a change, which is harmless, but never a change pointing to a missing message, which would break *Undo turn*. In SPIKE-008, the reverse order left a dangling entry in 11 of 20 crashes.
- **Reply to part of a message** (TASK-019): a user message may start with one `quote` part: the quoted text, the source message's ID, its turn and role, and whether it was cut.
  - Only a user or assistant message of the same chat can be quoted. A quote alone isn't a message: it needs text or an image.
  - The text is cut at 4,000 bytes, at a character, in the UI's stores and in the agent alike.
  - Quote text is indexed like text, so history search finds the reply.
- **Rewind** (TASK-018): a rewind (8.3) moves the later turns' messages to `rewound_messages` in one transaction. Deleting their parts takes them out of `messages_fts`, so history search, `read_messages` and the substring scan no longer find them. *Undo rewind* writes them back with their IDs and indexes them again.
  - Usage (3.9) still counts their tokens: they were spent.
  - A change-log source `message:<id>` of a rewound message still names its chat, for conflict lists and *Undo turn*.
  - Rewinds and their messages are dropped with the change log after `change_keep` (90 days, 2.5), and with *Clear* or the chat.
  - The model reads it as plain text before the message, the same for every model: `[Quote from your answer in turn N]` (or `my message`), then the passage as `> ` lines. A cut quote ends with a line naming `read_messages(chat_id, from: N)`.
  - `read_messages`, history cards (3.6), *Refresh memory* and the Markdown export show it.
- **Export a chat** (TASK-016): *Export chat…* in the chat menu saves one chat as a file. It reads only what is stored, never calls a model, and leaves out a part still streaming.
  - **Markdown**, for reading: a header with the title, project, model and dates, then the messages under *You* and *Assistant · model* headings. A tool call is one line: the tool, its arguments cut to 80 characters, and the result's size, error or `jenab://` link. Notices, approvals and questions are short lines. Thinking and the notices the chat doesn't show are left out; images are `jenab://` links. Right-to-left text goes in `<div dir="rtl">`, or `<bdi>` on a short line, so Markdown viewers show it right to left (5.8).
  - **JSON**, for keeping everything: `{"format": "jenab.chat", "version": 1, …}` with the chat row, the session notes and every message part as stored, thinking included. The version goes up when the shape changes.
  - **Safe:** every key and field Jenab stores is replaced with `[secret:NAME]` (6.7), raw or JSON-escaped, before anything is cut or written. A key the user never gave Jenab can't be known.
  - **Large chats** are read and written 50 turns at a time. The file is written next to the target and renamed when complete, so a failed export leaves nothing behind.

### 2.4 registry.db

| Table | Holds |
|---|---|
| `projects` | ID, name, folder path, workspace path (8.5), pinned, last_opened, created_at |
| `user_memory` | User memory sections with revision (3.3) |
| `connections` | Connection configs with revision (6.9); the keys are in the keychain |
| `mcp_servers` | MCP server configs with revision, and the projects each one is enabled in (8.7) |

Written rarely. One connection with `busy_timeout`, no writer goroutine needed.

### 2.5 Change log

Every write that changes project state adds one entry to `_jenab_changes`, in the same transaction as the write.

| Field | Meaning |
|---|---|
| `id`, `at` | Entry ID and time |
| `source` | `message:<id>`, `run:<id>`, `form:<view_id>`, `user`, `migration:<id>`, `refresh:<chat_id>`, `undo:<change_id>` (the source format below) |
| `target` | `table:<name>`, `view:<id>`, `page:<id>`, `pipeline:<id>`, `memory:<scope>/<section>`, `object:<key>`, `schema` |
| `op` | `insert`, `update`, `upsert`, `delete`, `save`, `migrate` |
| `before`, `after` | Previous revision for configs, memory and objects. Row changes keep their before-images in `_jenab_change_rows`; after cleanup, `after` holds the row counts per kind |

- One entry per write request, not per row. A 5,000-row insert is one entry.
- **Source format:** `<kind>` or `<kind>:<id>`. It is the one way Jenab records who did something: the change log, `chats.created_by` (2.3), `created_by` on objects and links (4.2, 4.6) and approvals (8.8). `app` means the app itself, e.g. for the Mother chat. A kind may gain an ID later (for example `user:<id>` if projects are ever shared), so readers accept both forms.
- The rows each entry touched are listed in `_jenab_change_rows(change_id, table_name, row_key, kind, before)`:
  - It is a rowid table with indexes on `(table_name, row_key, change_id)` and `(change_id)`.
  - `row_key` is the primary-key value as a JSON array, e.g. `["BTC","2026-09-27"]`. Configs, memory sections and objects use their target as the key.
  - `kind` is `i` for an inserted row, `u` for an updated one and `d` for a deleted one. An undo also writes `s` for an item of the reverted change that it left as it is (skipped by the user, or already as the undo puts it). An `s` entry has no `before` and doesn't flip the item; the conflict check ignores it, and it doesn't count toward the undo cap (`MaxUndoEntries`).
  - `before` is the row as a JSON object before the change; it is empty for inserted rows.
  - The index keeps the undo conflict check an index lookup instead of a scan of the log (8–10 ms at 1 million entries in SPIKE-009).
- **Cleanup after 90 days (configurable):** a daily job, working forward from a stored watermark, deletes the change's row entries and keeps only the change entry, with row counts per kind in `after`. In SPIKE-009 this kept the log at about 30% of a one-year project; keeping row entries without before-images left it at 55%.

### 2.6 Undo

- **Undo turn** reverts all changes whose source is a message of that turn, in reverse order. Inserted rows are deleted, updated and deleted rows are restored, and configs, memory and objects return to their previous revision. Changes from other chats, forms and pipelines are not touched, also not those of a pipeline run the turn started.
- **A form's or row action's write**, and a form's file upload, is undone from its notice by its change ID. Only changes whose source is `form:` can be undone that way (P3-06).
- **Revert run** does the same for one pipeline run. Large runs are reverted in chunks of 5,000 row entries, each its own short write. Before the first chunk the whole run is checked for conflicts, and nothing is written if one is found; each chunk checks its own rows again. A conflict list names the first 100 and counts the rest. If the app stops during a revert, the run shows as partly reverted, and *Revert run* again finishes it. *Undo turn* on a run's changes keeps its 20,000-row cap and points to *Revert run* (P4-04).
- **Rewound turns:** a rewind (8.3) never undoes the turns' changes to project data. Its mark in the chat has *Undo changes*, which works like *Undo turn* (plan, conflicts, partly undone, redo) over the changes whose source is a rewound message. Its notice names the turns: `[the changes of turns 4–6, taken out of this chat, were undone: 12 rows in prices]`; after a rewind to the start there is no turn to hold it, so there is none.
- **Conflicts:** if a later change touched the same row, config, memory section or object (found through `_jenab_change_rows`), undo stops and lists the conflicts. The user chooses to skip those items or cancel.
  - **Undo state is per item.** An undo flips each item it reverts and writes an `s` entry for each item it leaves. A skipped item stays as it is, and a later undo of the turn tries it again, for example once the later change is undone. A redo works the same way. If every item is skipped, nothing is written and the turn stays as it was.
  - A later change is no conflict when its undo chain cancels out after the item's reverted entry (an even number of entries), or when that chain started before and is undone now. So undo B, undo A, redo A, redo B works.
  - **Partly undone:** a turn with items in both states. Its last action is the newest undo or redo across `project.db`, `chats.db` and `registry.db`, by time; the items in the other state are the ones it left. The footer follows that:
    - After an undo: "partly undone: N items not undone", with *Undo the rest* and *Redo turn* (which puts back only what was undone).
    - After a redo: "partly redone: N items not redone", with *Redo the rest* and *Undo turn*.
    - A crash between the turn's databases leaves it partly done the way the newest database went, so *the rest* finishes the job. If no side can be told, both buttons say *the rest*.
    - Undoing one of the turn's changes alone (its chip) leaves the turn partly undone too.
    - A wrong side, e.g. after the clock moved back, changes only the labels: each button runs its own side's full plan.
  - The notice after the rest says so: `[the rest of turn 3 was undone: 1 row in prices]`.
  - Chat roles (8.6) and user memory (3.3) follow the same rules: a skipped role writes no record, and a skipped user memory section writes a `skip` entry that doesn't count.
- **A later migration of the table is a conflict,** unless it only added columns or created or dropped indexes there. Then undo restores the rows as before and keeps the added columns (P2-04).
- **Migrations are not reverted by undo.** They are reversed by a new migration from the schema agent, or by restoring the snapshot taken before a destructive migration. Restoring a snapshot shows how many writes happened since and will be lost.
- An undo is itself recorded as a change, so it can be redone. It is chained to the change (`undo:<id>` of the chain's last undo). An item's state is the number of undos in its chain that flipped it: odd is undone, even is in effect. An undo or redo reverts each item from the newest undo that flipped it.
- **Undo window:** changes older than the cleanup limit (90 days) are history only and cannot be undone. File bytes are kept for the same window, and their size is shown to the user (4.4).
  - A chain whose first change is past the cleanup's watermark is history as a whole, even if its later undos are newer, since the cleanup dropped its `s` entries. It reads as in effect, is never partly undone, and can't be redone. User memory needs no such rule: its cleanup drops entries by age, so a chain loses its first entry first.
- Cost (SPIKE-009): undoing a 5,000-row run takes about 0.3 s, and a chat turn about 1 ms. A 5,000-row upsert with change log must stay under 1 s.

### 2.7 Connections and lifecycle

- `project.db` and `chats.db` each have their own writer goroutine and reader pool (section 7). So does `index.db`, later (2.9).
- Connections of a project that has not been used for 10 minutes are closed. The scheduler opens a project when a run starts.
- At startup, the scheduler reads `_jenab_pipelines` of every project through a read-only connection to register triggers, then closes the connections again; no project is opened. Scheduled and catch-up runs open their project without marking it opened, so the recent list doesn't change. The project list is compared with the registered projects every 5 minutes, so a project added or removed while the app runs is picked up (P4-10).

**Recovery after a crash.** Opening a project creates `jenab.lock` in its folder, and a clean close removes it. If the file is already there when the project is opened, the last session did not end cleanly, and before the project is used Jenab:

1. runs `PRAGMA quick_check` on both databases (about 2 ms per MB, so ~0.3 s for 150 MB in SPIKE-008). If it fails, the project opens read-only and offers the latest snapshot. A failed check on `index.db` only rebuilds it (2.9)
2. marks runs still `running` as `interrupted` (at every open, not only after a crash; their end time is their last step's). Their committed chunks stay, and *Revert run* removes them if wanted
3. empties `tmp/` and deletes `snapshots/*.partial` and `*.partial-journal`
4. sweeps `objects/` for files that no index row points to (4.3)

SQLite itself needs no help: an interrupted transaction is discarded the next time the database is opened.

### 2.8 App updates (SPIKE-019)

The app (5.8) updates itself with MyGo's signed updater, `mygo.Updater`, behind `internal/update` (TASK-059). SPIKE-019 tried Wails `pkg/updater` for the earlier Wails app; the rules below are the MyGo updater's.

- **Version** (TASK-037): one version, in semantic versioning, set in `mygo.json` (`version`), with the git commit from Go's build info. Settings → General shows it on an *About* line, `Jenab 0.1.0-dev (d449b7e)`, with the Go version and the OS under it and a copy button for bug reports. The first log line of each start names the version and the commit. The updater compares this version with the latest release's. Every build that is handed over raises the patch number (`0.1.1-dev`, `0.1.2-dev`), and the first release drops the `-dev`.
- **Install:** `go tool mygo build` makes a per-user NSIS installer. It installs into `%LOCALAPPDATA%\Programs\Jenab`, so updating needs no admin rights, adds a Start menu entry and an entry under Apps with the publisher "Jenab", and closes a running Jenab first. MyGo's updater doesn't touch that entry, so at each start the app writes its version into it, if the entry points at the app's own folder (TASK-062). The uninstaller removes the program only: settings, projects and keys stay.
- **Feed:** the build writes `update-<os>-<arch>.json` (version, date, archive URL, size, signature) next to the archive `jenab-<version>-<os>-<arch>.tar.gz`. The feed URL and the public key are in `mygo.json` (`updates`); the private key is given to the build in `MYGO_UPDATER_PRIVATE_KEY` and is never in the repository. A build without them can't update itself, and Settings says so. The release key and feed come before the first public release (Phase 5).
- **Platforms:** Windows 11 and macOS are supported. Linux x64 is a beta, shipped as an AppImage: one file the updater can replace, installed per user. The macOS and Linux builds come with TASK-060.
- **Fail closed:**
  - A release must carry an ed25519 signature that verifies against the public key built into the app. A manifest without one is refused at the check. MyGo checks it on every install; nothing turns it off.
  - The archive's size must match the manifest's.
  - The feed must use https; plain http only on the loopback interface, for tests.
  - Prerelease versions are ignored unless the user picks the beta channel (Jenab's rule; MyGo is told which).
- **Checks:**
  - At start, then every 6 hours, on Jenab's own timer. Each version is downloaded once. A version whose install failed is not installed again on its own; the user can try again from Settings.
  - Once a version is installed, Settings keeps showing it and *Restart now* while later checks run. A check or an install of a newer version that fails is logged; the installed version stays offered (TASK-067).
  - *Restart now* during a download stops the download and restarts into the installed version. Updates turned on again, even during a download, check at once (TASK-073).
  - The user chooses automatic, notify only, or off. Off sends nothing. A check sends only the version, platform and architecture.
  - Switching to off during a download stops it. The app stays as it was, no restart is offered, and the version is not marked as failed. A download that had already finished its swap counts as installed (TASK-067).
- **Swap:** MyGo downloads into a work folder next to the app, checks it, then renames each file of the app aside (`.<name>.old-<pid>`) and moves the new one in. Windows lets the running exe be renamed, so the running app is not stopped. If a step fails, the renames are undone and the work folder is removed: the app stays as it was and keeps running. There is no helper process and no backup copy.
- **Restart:**
  - Automatic mode restarts into an installed version when no work goes on and the window isn't in front, checked every minute. Work is every turn, queued, running or waiting for the user, with its subagents and its title; every memory refresh; and every project's leased work (TASK-067). The orchestrator and the project manager report it, not the UI. Pipeline runs and background tasks (8.3, 8.6) join the check when they are built. Notify mode waits for *Restart now* in Settings.
  - MyGo quits the app and starts the new exe with `--after-update`. That copy waits up to a minute for the app lock, which the old copy lets go of after its shutdown. The lifecycle shutdown has a 10 s deadline. A restart took under a second (TASK-059).
  - There is no watchdog: no helper exits half-way. A new version that crashes at start is not rolled back; the old files are gone by then.
- **Cleanup on start:**
  - MyGo removes the `.old-<pid>` files of the last update
  - all but the last 2 pre-update database backups
- **Moving from the Wails app:** both apps use the same data root, data folder and keychain service, so settings, projects and keys stay. The first native version comes with its installer, over the Wails app in the same folder, not as an update.
- **Storage format version:**
  - Each `.db` stores it in `PRAGMA user_version`.
  - A newer app backs the file up with `VACUUM INTO` into `snapshots/`, then migrates in one transaction.
  - `project.db` step 5 (TASK-022) adds the `s` entries that older undos left out: for each undo in a chain, one for each of the chain's items it has no entry for. Where an old undo really changed nothing for an item, the item reads as skipped too, so that turn reads partly undone until one more undo or redo.
  - `project.db` step 6 (P3-01) adds `_jenab_views` and `_jenab_pages`, and step 7 (P3-11) adds `_jenab_links`.
  - An older app refuses a newer file without touching it and asks the user to update.

### 2.9 index.db

**Later,** not in v1 (Gate 1, R-124 to R-127). The design below, from SPIKE-033, is kept for when it is built.

`index.db` holds the search index for semantic recall: one per project, next to `project.db` and `chats.db`.

| Table | Holds |
|---|---|
| `message_vectors` | One vector per piece of a message text part, split like a file (4.9), so no text is longer than a chunk; a hit on any piece is a hit on the message. With the part's rowid (as in `messages_fts`, 2.3), the chat ID, and the vector as int8 with its scale |
| `chunks` | File chunks (4.9): key, version, the text's sha256, byte offset, length and heading path |
| `chunks_fts` | FTS5 index over the chunks, with the tokenizer, normalization and query builder of `messages_fts` (2.3) |
| `chunk_vectors` | One vector per chunk, as int8 with its scale |
| `embedding_model` | The model the vectors came from: provider, model ID, width, and the query and document prefixes (3.8) |

- **Vectors** are stored as int8 at the model's full width. In SPIKE-033, int8 kept the same recall as float in every condition, with 4× less storage: 772 bytes per vector at 768 wide.
- **No vector index.** The driver is modernc.org/sqlite (pure Go, SPIKE-001), which can't load sqlite-vec. Searches scan the vectors in scope in Go (2.3).
- **It can be rebuilt,** from `chats.db`, the bucket and the embedding model. So:
  - It stays out of the change log and undo (2.5, 2.6).
  - It is left out of exports (2.1).
  - If it is damaged, it is rebuilt in the background (2.7). `search_history` keeps its FTS meanwhile, since that is in `chats.db` (2.3).
- **Removed messages:** when messages go (*Clear*, a deleted chat) or a chat leaves the embedded set (3.9), their vectors are deleted right after. A check when the project opens removes any left by a crash.
- **A new embedding model** (3.9): every vector is embedded again. The chunks and `chunks_fts` stay, so FTS covers search while that runs.
- An embedding model per project comes later (R-127).

---

## 3. Context and memory

### 3.1 Context order

Every request of the main agent is assembled in this order, from most stable to most changing:

1. System prompt, plus today's date, the chat's role if it has one (8.6), its loaded skills and the list of available skills (8.9)
2. User memory
3. Project memory
4. Project card (3.2), plus the chat list in the Mother chat (8.6)
5. Session notes (3.4), plus the chat's subscriptions and channels (8.6)
6. History window (3.6)
7. Current turn

Provider prompt caches reuse the longest unchanged beginning of a request, and newer Claude models drop earlier thinking when it changed (3.8). The rule that follows: **between window cuts, a request only grows at the end.** Blocks 1–5 and the tool list are built at a cut and kept until the next one (TASK-047). The one exception is the tool list at the project's first table (below). *Refresh memory* (3.5) also ends with a cut.

Anything that changes in between is added at the end as a short note and folded into its block at the next cut:

```
[memory updated by another chat: preferences → prices in EUR]
[run daily_btc finished 08:00: success, 6 rows inserted]
[schema_changed by chat "Schema agent": btc_prices + column volume REAL]
[user opened page bitcoin: from_date = 2026-07-01]
[the project card changed; this one replaces the one before]
[the project card changed: there is none now]
[the date changed: Today is Tuesday, 2026-10-06, in the user's time zone (UTC+03:30).]
[this is the last request of this turn: answer with what you have, without tools]
```

A schema, view or pipeline change sends the card note, followed by the new card. The last request of a turn (8.3) sends the last line. A note stays in its place in every request until the cut, so the next request still starts the same. Card, date and last-request notes aren't stored: a restart starts with a cut, which builds the blocks fresh.

For providers with explicit cache control (Anthropic), cache points are placed after block 5 and at the end of the latest message.

Block 1 (TASK-011):
- **Date:** today's date and the user's time zone, as a UTC offset, since Windows has no IANA name for it. It has no time, so it changes only on a new day. It is built at each cut; a new day between cuts comes as a note.
- **Only what the tools can do:** lines about a kind of work come only with the tools that do it. The prompt rule for requests with several parts (8.3) comes with a tool that starts background work, and Mother's delegation guidance (8.6) with `create_chat`. The first line names a project's tables, pipelines and views only when a tool for each is registered, and says the others aren't in this version yet, so the model doesn't build them from files. A tool says which of them it works on (TASK-014).
- **When no tool fits:** one line, the same for every model: tell the user so and offer what the tools can do; a saved file doesn't run or update itself; don't make up data no tool gave; don't describe screens, menus or steps the model can't see (TASK-014).
- **Fewer rounds** (TASK-033): one line asks for calls that don't need each other's results in the same message. The line on answering with a write (8.3) comes with a tool that can carry an answer.

**Tool list** (TASK-033, TASK-047): a tool is in the requests only once the project or the chat has what it works on. This is decided at a cut and kept until the next one:
- `query` and `describe_table` once the project has a table. They also join at the migration that makes the first one, like the project card: the one change to the list between cuts, once in a project's life. Offered before that, `query` led mistral to make a table for a note (TASK-047).
- `search_history` and `read_messages` once the chat has turns before its window or the project has another chat; `list_chats` once there is another chat besides Mother.
- `bucket_list`, `bucket_read` and `bucket_delete` once the bucket holds something outside `cache/`. `read_ref` and `search_ref` (3.7) are always there.
- `insert` is always offered: gating it lost day 1's insert in 4 of 6 runs.
- This gating works within the chat's tool groups (8.6).
  - A tool the gating left out still runs if the model calls it.
  - A tool outside the chat's groups doesn't run: the call gets the refusal (8.6).
  - When the project can't be read, every tool of the chat's groups that is on is offered.
- A tool switched on or off in Settings (8.10) is added or left out from the next turn, which cuts. Within a turn the list stays; a call to a tool that is off is refused.
- Both refusals apply. A call to a tool outside the chat's groups gets the group refusal first. A call to a tool in its groups that is off gets the Settings refusal.

### 3.2 Project card

Generated by the app, never written by the agent. Contains:

- **Tables:** name, columns with types, primary key, object-reference columns, row count, min/max for date columns, and the views, pipelines and forms that use the table (SPIKE-021)
- **Views:** ID, title, type. A view that fails validation is marked on its line: `— broken: <first issue> (and N more); read_config shows it, save_view fixes it`. The short card lists the broken views by ID (P3-04).
- **Pages:** ID, title, the views they use
- **Pipelines:** ID, trigger, last run status and time, and the description. A paused schedule says so, and a pipeline that fails validation is marked `— broken: …` as views are (P4-02)
- **Connections:** ID, title, host, docs link (6.9)
- **MCP servers:** each enabled server with its tool names and one-line descriptions (8.7)
- **Workspace:** folder name and top-level entries, if a folder is linked (8.5)
- **Bucket:** top-level prefixes with object counts; number of saved links

Counts and run status are shown "as of" the time the card was built, since the card only refreshes at cuts or on schema and config changes. A config change reaches the card at the next turn's first request, not in the middle of a turn; a schema change still reaches it at once (P3-03). The card is sent again in full then, at most about 2,000 tokens. Target size is under 2,000 tokens. For larger projects, the card lists table names only, and the agent uses `describe_table`. For a table the card lists with its columns, `describe_table` is a wasted request.

### 3.3 User memory and project memory

| | User memory | Project memory |
|---|---|---|
| Scope | All projects | All chats in one project |
| Stored in | `registry.db` | `project.db` |
| Size cap | 1,000 tokens | 2,000 tokens |

Both are organized in named sections. Default sections: `goals`, `preferences`, `decisions`, `conventions`. The agent may add sections.

**Content rule:** memory holds intent: goals, preferences, decisions with their reasons, conventions. It never holds values that live in tables, such as prices, counts or lists of tracked items.

**Standing changes** (TASK-033): when the user adds to or changes one ("add Ethereum to the usual"), `update_memory`'s description asks for its section to be updated in the same turn, and block 1 asks to leave a write's answer (8.3) empty until that is saved. gemma4:31b still missed it in 2 of about 20 runs.

**Editing** uses `update_memory(scope, section, content, expected_revision)`:

- Writes go through the writer queue as interactive requests and are recorded in the change log.
- If the section's revision has changed since the agent read it, the edit is rejected and the current content is returned, so the agent can merge.
- Empty content deletes the section. Edits that exceed the size cap are rejected.
- **After untrusted content:** an agent's edit doesn't ask at Standard and Auto (8.8), as in other assistants: a card the user can't judge protects nothing. While a turn whose tool results hold untrusted content (web pages, files, MCP results) is still in the history window (3.6), the edit's chip has a line under it: "From a chat that read web pages, files, MCP results or saved web data". Rows from a table with data from outside (8.8) count too. The user's next message doesn't clear this; the cut that drops that turn does, and a cut that keeps the turn as stubs doesn't.
  - The line is stored with the chip, so it shows the same after a restart. The model doesn't read it.
  - After a restart, the turn is found again among the turns the first cut keeps.
  - At Strict, the edit asks first with an approval card. It opens with only the added and removed lines, in full, so a long section can't hide a planted line; the whole section folds open below. An edit that a write in between has made stale is refused before the card, so the card always shows what gets saved.
  - Known limit: a planted line can reach memory, where it reaches every later chat. The chip's line and *undo* are how the user catches it. The agent can also copy a planted line into its session notes (3.4), which survive a cut.
- Each saved edit shows a chip in the chat: `Memory updated: preferences [undo] [edit]`, with the line under it when it applies.
- **Undo:** user memory lives in `registry.db`, so its before-content is kept there (`user_memory_changes`), and the project's change log entry points to it. Undo is refused if the section changed since (P2-09).

**Who writes:** main agents in chats, the user, and *Refresh memory* (3.5). Subagents, pipelines and the schema agent do not.

### 3.4 Session notes

One per chat, stored in `chats.db`, capped at 2,500 tokens. This includes a `summary` section of at most 1,000 tokens, written by *Refresh memory* (3.5). They hold the current task, the plan, open questions and decisions not yet confirmed. The agent maintains them with `update_session_notes` (same revision rule as memory), and *Refresh memory* updates them. They are deleted with the chat.

Where information goes: *Would a new chat in this project need it?* Then project memory. *Only this conversation?* Then session notes.

- **Context:** block 5, rebuilt at each cut: `Session notes of this chat, revision N:`, then the `[summary, written by Refresh memory]` and `[notes]` sections. Edits between cuts are already in the turn as the tool call, so there is no notice.
- **The summary is separate:** only *Refresh memory* writes it. When the agent copies the block back, the first line, the section headers and an unchanged copy of the summary are dropped; a changed summary is refused. The agent's own lines and headings are kept.
- **Caps:** both sections count towards 2,500 tokens. As with memory, a save over the cap but shorter than before goes through. The tool description gives no cap number; the refusal does.
- **Who writes:** the main agent and *Refresh memory*. Subagents don't get the tool, and an agent's edit never asks, since the notes reach only this chat.
- **UI:** a *Notes* button in the chat header opens them read-only.
- *Clear* empties them.
- **Rewind** (8.3): the notes go back to how they were before the first turn that left changed them, with a new revision, so a model holding the old one is told to read them again. *Undo rewind* puts back the notes it replaced, again with a new revision. A chat from before TASK-018 has no record of earlier notes, so a rewind keeps them as they are.

### 3.5 Refresh memory

A button per chat, in the chat header. It makes sure memory and session notes hold everything important from the chat, then shortens the history window. It is Jenab's compaction, done on request: the summary goes into capped, structured notes, and the history itself is never rewritten.

1. **Split.** Messages after `memory_reviewed_up_to` are split at turn boundaries into chunks of up to 5 turns or 12,000 tokens. Tool outputs appear as stubs.
2. **Map.** One background LLM call per chunk, run by the app (model alias `fast`, or the chat's model; background priority, within `max_parallel_calls`; thinking off). Each gets its chunk plus the previous turn as read-only context, at most 2,000 tokens, and lists nothing from that turn. It returns items:
   ```yaml
   - kind: preference        # goal | preference | decision | convention | open_question | progress
     text: Prices are shown in EUR
     scope: project          # user | project | chat
     source: [msg_210, msg_214]
   ```
3. **Merge and compare.** One LLM call merges the items in chat order (later items replace earlier items on the same subject, duplicates are removed, items that state data values are dropped) and compares them with the current user memory, project memory and session notes. Each item is labeled `present`, `missing`, `contradicts` or `outdated`. The same call rewrites the `summary` section of the session notes (3.4): what was done, what was decided, what is still open.
   Chat-scope items (progress, open questions) only go into the summary. Both calls answer JSON with the schema in the prompt, the same for every model, and the same schema goes to the provider's JSON mode where it has one (3.8). Go checks the answer either way; a wrong answer gets one retry that lists what was wrong (SPIKE-030). An answer cut off at its output cap is retried with the merge's cap (8,192 tokens), and the retry says it was cut off; cut off again, the refresh fails with "cut off at the output limit" (TASK-043). The merge returns the full new content of each section it changes.
4. **Apply.** Go reads memory again after the merge. It drops an edit whose section changed meanwhile or that would go over a cap, and names it on the chip. The rest are written as normal memory edits (3.3) with source `refresh:<chat_id>`. One chip shows them: `Memory refreshed: 3 added, 1 changed · view changes · undo`. *View changes* shows the diff per section. *Undo* reverts the whole batch, or nothing if a section changed since; then it names that section.
   - **Asking first:** only at Strict, with one approval card for the batch, *Save* or *Deny*, and the diff per section (8.8). Standard and Auto save without asking.
   - **The chip's line:** "From a chat that read web pages, files, MCP results or saved web data" when the reviewed turns or the context turn hold results of tools that read untrusted content, or rows from a table with data from outside (8.8); "Changed a section you wrote" when a saved edit changes, deletes or brings back a section whose last edit was made by the user. When both apply, one line says both. A batch that saved no edit has no line.
   - At Strict, *Deny*, or a message sent while the card waits, writes no memory. The summary is still saved, the cut happens and progress moves on.
   - When the session notes have no room left, no summary is written, and the chip says so.
5. **Cut.** A cut of the history window follows (3.6): the chat keeps its last `history_min_turns` turns, and blocks 2–5 are rebuilt with the new memory, card and notes. Older turns stay reachable through `search_history`.
6. **Save progress.** `memory_reviewed_up_to` moves forward, and chunk results are saved in `review_chunks` as each call ends, so the next refresh only reads new messages and a cancelled one doesn't pay for finished chunks again. *Full refresh* reviews the whole chat and drops the saved chunks when it finishes.

- **While a refresh runs,** the chat is busy: messages queue for after it, *Stop* cancels it, and *Clear*, delete, *Retry* and *Undo turn* are refused. Nothing is applied before the merge ends. Once the card is answered, the refresh does what the card says.
- **Failure:** a notice says what happened. If the edits were saved but the progress wasn't, it names them, keeps their undo, and the next refresh reviews those turns again.
- **Long chats:** a refresh of more than 2 calls or about 20,000 tokens asks first, with the turns, calls, model and estimated tokens.

### 3.6 History window

There is no automatic LLM compaction; *Refresh memory* (3.5) is the one the user starts. The history window is configured in `config.yaml`:

```yaml
context:
  history_min_turns: 3        # turns kept after a cut
  history_max_turns: 8        # a cut happens when the window grows past this
  history_max_tokens: 24000   # ...or when the history block grows past this
  tool_preview_tokens: 1500   # maximum size of a tool result preview
  turn_trim_ratio: 0.5        # in-turn trimming starts at this share of the model's window
```

- The current turn is always complete.
- Previous turns in the window contain user and assistant text in full and tool results as previews (3.7).
- **Cut:** when the window passes `history_max_turns` or `history_max_tokens`, it is reduced to the last `history_min_turns` turns in one step. At the same cut, tool results of previous turns become stubs and blocks 2–5 are refreshed. *Refresh memory* also ends with a cut. So do a rewind and its undo (8.3): blocks 2–5 are rebuilt with the notes and skills the rewind left. So does a tool switch in Settings (8.10), at the next turn.
- **Thinking:** at a cut, the thinking parts of the turns before it leave the window, for every model. Their texts and tool calls stay. Every provider takes this: Anthropic would drop them anyway (3.8), OpenAI's function calls don't refer to reasoning items, and Gemini's calls carry their own signature (TASK-047).
- If the chat was idle long enough for the provider's cache to expire (5 minutes), the next turn cuts only when a cut would build other blocks 1–5 (the date aside) or another tool list: changed memory, a new schema version, another chat list in Mother, a loaded skill or a tool switch. Otherwise the window stays as it is, and a new day comes as a note (3.1). The card counts as the same while the schema version is, so its row counts stay "as of" the last cut. The first turn after the app starts always cuts.
- After the first cut, the context includes a line such as: `This chat has 38 earlier turns. Use search_history or read_messages.`
- **History cards** (TASK-027): after a cut, at a turn's first request, Go adds cards for earlier turns before the window that the user's message points to. `search_history` and `read_messages` stay for what cards miss.
  - **Words:** the message's words as history search reads them: normalized (2.3), lower case, letters, digits and marks, two characters or more, each once, at most 32. A word counts for nothing when 1/8 or more of the project's text parts have it (counted against at least 160 parts), or more than 1/4 of the chat's earlier turns. This is the same for every language; there is no word list.
  - **Score:** each counted word weighs log(earlier turns / earlier turns with the word), and an earlier turn scores the sum over the counted words it shares. A turn before the window gets a card when it shares at least 2 counted words, scores at least 5.0, and scores more than 1.25 times the best turn in the window. At most 2 cards; a second needs at least half the first's score. A turn a card in the window already shows, and a turn that was undone, fully or in part, get none, and no other turn takes their place.
  - **The card:** one text part added to the turn's first user message in the request, never stored: `[Turn N of this chat, before the recent turns. read_messages(chat_id: <the chat's id>, from: N) has its tool results.`, then `User: …`, one `Call name {args}` line per call (`search_history` and `read_messages` left out), and `Answer: …]`. Caps: 1,000 bytes for the request or the answer, 2,000 for a call's arguments, 4,000 for one card, 6,000 for a message's cards, cut at a character.
  - **Append-only:** a turn's cards are found once and kept while the turn is in the window, and the cut's token count includes them (3.1).
  - **Untrusted:** a card of a turn that read untrusted content, or whose own cards showed such a turn, marks the new turn as having read it (8.8, 3.3). The mark is also stored in the turn as a notice the model, `read_messages` and the chat view never show, so it survives a restart and passes on to a card of a card. `search_history` counts as reading untrusted content. A card of a turn that read rows from a table with data from outside passes on that mark, which doesn't keep a page from docking (5.9).
  - **Time:** the search has 300 ms. A slower database, or any failure, leaves the turn without cards and logs a warning. The project's count of text parts is reused for 10 minutes. Harnesses can switch cards off; the app can't.
  - **Measured** (2026-10-30 and 31): repeats were done 13/24 → 24/24 on gemma4:31b with 44% fewer prompt tokens, about the same on gemini-3.5-flash-lite (7/8 → 6/8, one a fixture flaw) with 46% fewer, and 4/24 → 20/24 on ministral-14b. Paraphrases are mostly missed. A false card on a control changed no answer on the reference models.

These sizes were checked with the benchmark (P2-13) and kept: other values changed nothing beyond noise, and `history_min_turns: 1` cost 56 % more tokens and lost answers, so it is at least 2. Memory and notes stayed far below their caps.

### 3.7 Tool outputs and web pages

- A tool result larger than `tool_preview_tokens` is stored in the bucket under `cache/tool/<chat_id>/<message_id>-<seq>`.
- Web pages are fetched, converted to readable text in Go (HTML, menus and ads removed) and stored under `cache/pages/<host>/<hash>.txt`.
- **Word documents** (TASK-021) are read through their text: Markdown made in Go and stored under `cache/text/<sha256>-v<n>.md`, where `n` is the extractor's version. The text is made when the file is uploaded, and again when it has expired or the version changed. `bucket_read`, `read_ref` and `search_ref` read and search it; the ref stays the document's own key, and the cache key is never shown to the agent. The header names the type: `[object uploads/report.docx — Word document — 2,400 tokens, showing first 1,500 — ref: uploads/report.docx]`.
- **Word to Markdown:**
  - Headings come from the paragraph's outline level, then its style and the styles it is `basedOn`. A style counts by its name ("heading 2", "Title") or its outline level, never by its ID, which Word translates.
  - Lists come from the numbering definitions: `-` for bullets, the item's number for numbered lists, nested by level.
  - Tables follow the bounds below.
  - Links are kept. Footnotes and endnotes become `[^n]` with their text at the end. Tracked changes are accepted. Text boxes follow their paragraph. Pictures and charts become `[image: alt text]` and equations `[equation]`. Hidden text is left out.
  - The text is normalized to NFC with the ZWNJ kept.
- **A Word file is untrusted input:** it is never unpacked to disk; reading stops at 2,000 parts, 50 MB unpacked, or a part that unpacks to more than 100 times its packed size (at least 1 MB). A password-protected, old (.doc), damaged or fake file gets an error that says which.
- **Readable text** (SPIKE-015), used by `fetch_page` and `html.extract`:
  1. **Charset:** Go decodes the page to UTF-8 first, taking the charset from the BOM, then the HTTP header, then `<meta>` (`x/net/html/charset`), as browsers do. Bytes that aren't valid become U+FFFD. The libraries guess charsets and turned every raw windows-1256 page into garbage.
  2. **Size:** the body is capped at 5 MB before parsing (6.6). Go also bounds the addresses written out for relative links. A page address over 2 KB without its query isn't used for them (P4-06).
     - **Page worker** (TASK-092): the parser and the readability library can't be stopped, and a small page made for it takes them minutes or gigabytes. So a page is parsed and read (steps 3 to 6) in a worker process: the app's own executable started again, without the app's environment. It opens no connection, file or database; on Linux it reads its own `/proc/self/status`. The app itself never parses a web page, and there is no fallback.
     - The app has up to 2 page workers for all projects, stopped after 3 minutes idle. A page may take 384 MiB, enforced as for query workers (2.2), and 15 s from when a worker has it. Past either, or when the chat or the step stops, the worker is ended. The error is plain, quotes nothing of the page, and a run doesn't try that page again.
     - A page waits for a free worker as long as its caller's own limit allows. If that runs out, the error says that the page waited.
     - Feeds and search results are read in the app; their cost grows only with their size.
  3. **Main content:** `codeberg.org/readeck/go-readability/v2` finds the main content. `data:` URLs are removed from it: an image becomes its alt text, a link its text. One inlined screenshot was 680 KB of base64.
  4. **Markdown:** `html-to-markdown/v2` turns that content into Markdown, so tables and links stay readable. It runs with newlines in cells kept and spans mirrored; its defaults skip such tables. A table over the bounds (250,000 cells counting spans, 1,000 columns, 50,000 cells covered by spans or 2 MB of text copied into them) becomes plain paragraphs, since the converter pads every row and copies spanned cells: one `rowspan=999999` cell asked for 7 GB.
  5. **Title:** the title readability finds (from the page's metadata, such as `og:title` and `<title>`), normalized to NFC, with the ZWNJ kept, on one line, at most 300 characters.
  6. **JavaScript-only pages:** if the text is under about 200 characters, the result has status `needs_javascript` instead of an empty success. JavaScript is not rendered in v1.
- The result enters the context as a **preview**; the `ref` is the bucket key:
  ```
  [page "Laptop X review" — example.com — 8,000 tokens, showing first 1,500 — ref: cache/pages/example.com/ab12f9.txt]
  …first part of the text…
  [use read_ref(ref, offset) or search_ref(ref, query) for more; the next offset is 6,000]
  ```
- Offsets are in bytes of the stored text; an offset inside a character starts at the next one. A result that fits whole has no "showing" part and no footer.
- Keys and refs may also be given as the object's `jenab://` link to this project.
- At a cut, previews of previous turns become **stubs**: the header without its size. A result without a ref stays as it is.
  ```
  [page "Laptop X review" — example.com — ref: cache/pages/example.com/ab12f9.txt]
  ```
- **In-turn trimming:** when the current turn passes `turn_trim_ratio` of the model's window, all tool previews in the turn except the two most recent become stubs, in one step. They stay stubs until the next cut.
- `cache/` objects expire (4.4). `read_ref` on an expired ref returns `expired` with the source URL, so the agent can fetch it again.
- For heavy reading, the agent uses a subagent, which reads in its own context and returns only its result.
- Images from tools are not placed in the context unless the agent opens them with `bucket_read` on a vision-capable model.

### 3.8 Provider layer

The orchestrator owns the agent loop. LLM providers are reached behind Jenab's own `Provider` interface, which streams text, tool calls, thinking, usage and the stop reason. Anthropic and OpenAI use their official SDKs, `anthropics/anthropic-sdk-go` and `openai/openai-go/v3`. Gemini and Ollama use small clients for their REST APIs: Google's Go SDK would add 13 MB and grpc (TASK-004). OpenAI uses the Responses API, Gemini its Interactions API, OpenAI-compatible APIs Chat Completions with their base URL, and every Ollama its native `/api/chat`. No agent framework is used (SPIKE-012).

- **Protocol only:** the provider layer handles each API's protocol details, such as message shapes, field names, error codes, stream ends and rate limits. It never changes what the agent is told or what it may do (1, model-neutral).
- **Tools:** the provider layer never runs tools. The assistant message and its `tool_call` parts are written to `chats.db` before any tool runs (2.3).
- **Complete streams only:**
  - A stream counts as complete only after `message_stop` (Anthropic), a `finish_reason` (OpenAI) or `interaction.completed` (Gemini). Otherwise it is a truncation error. The SDKs return no error for a stream cut off early.
  - `ctx.Err()` is checked after the stream, so a cancelled partial message never looks complete.
  - A tool call cut off at the output limit is reported as a `max_tokens` stop, not as a broken call.
- **JSON mode** (TASK-029): a request may carry the answer's JSON Schema. Each kind sends it unchanged as its API's JSON mode: Chat Completions `response_format` and the Responses API `text.format`, both `json_schema` with `strict: false` (strict needs closed objects with every property required); Gemini's `response_format` with `mime_type: application/json`; Ollama's `format`. Anthropic's isn't used yet: its structured outputs need closed objects. The prompt always carries the schema too, and Go checks the answer; Google ignores some keywords, such as `minLength`.
  - When an API with a JSON mode rejects the schema (400 or 422 before anything streams), the request is sent once more without it, unless the provider was paused in between. If that one is taken, the schema is dropped for that connection, model, use of tools and schema, until the connection's kind or base URL changes or the app restarts. A cancel or any other error never does this, and a kind that ignores the schema is never sent twice.
- **Broken tool calls** (TASK-003, TASK-007): a complete stream whose tool-call arguments are not a JSON object (invalid JSON, or `null`, an array, a string) gives a normal call, with the raw text kept and `{}` as its arguments, so every API takes it back. The call is not run; its result gives the parser's error and asks for the call again (8.3). This is the same for every model.
- **Tool-call IDs** (TASK-007): a call the provider sends without an ID gets a new random one, so no two calls in a chat share an ID. Each API kind maps a stored ID it can't take to a hash of the ID, the same in every request: Anthropic takes only `^[a-zA-Z0-9_-]+$`, Chat Completions at most 40 characters. An ID that fits is sent as it came, since some models read their own IDs. So a chat can move to another provider.
- **Timeouts:** a request fails as stalled if its first event doesn't arrive within 2 minutes (10 minutes for Ollama), or if 60 s pass between two events. Starting values, tuned with the benchmark.
  - **Time limit per answer** (TASK-089): an answer may stream for at most `llm.answer_max_minutes` (default 20, from 1 to 1,440; 7.6) from its first event. One still streaming then is cut: some models never stop, for example by adding tool calls without end, and events keep coming, so the stall timeouts can't catch it. The wait for the first event doesn't count, nor does time the caller spends on events, as for the stall timeouts. The limit is the same for every model.
  - A cut answer is a `transport` error that no caller tries again: the turn stops with a notice that offers *Retry*, a subagent's call fails with an error its parent reads, a pipeline step fails at once whatever its `retry`, and *Refresh memory* fails with its chip. Nothing of the cut answer is stored, and none of its tool calls run.
  - Data a backend keeps until a part is finished, such as tool-call arguments, sends a heartbeat event at most once a second. It counts as an event, so a long tool call doesn't stall, and it moves the turn's last activity in the runtime panel (TASK-006).
  - Ollama sends nothing while it writes a tool call and then the whole call (Ollama Cloud: 1,554 tokens in 7 s, 2026-10-11). So a call after text must be written within 60 s, about 600 tokens at 10 tokens a second; a call that is the first thing in the answer has the 10 minutes.
- **Message shapes:**
  - Anthropic: all tool results of a turn go in one user message.
  - OpenAI: tool messages take text only, so tool images follow in one user message.
  - Thinking blocks are sent back unchanged, signature included, before their `tool_use`. On Anthropic, only when the request has a thinking setting (below).
  - OpenAI's Responses API is used with `store: false`; its reasoning comes back encrypted and is sent back the same way. Its newest models take tools only there. A catalog model that reasons gets `reasoning: {summary: "auto"}` when thinking is on, so its thinking shows. A `refusal` part is kept as the answer's text, with a `refused` stop (TASK-008).
- **Anthropic thinking:** a catalog model that thinks gets `adaptive` thinking with summarized text. A model marked `thinking_budget` in the catalog (Claude Haiku 4.5) gets `enabled` with a budget of half `max_tokens`, at least 1,024 tokens and always below `max_tokens`; when that can't be, thinking is off. Unknown models get the API's default. Changing these settings between requests invalidates the prompt cache.
  - **Changed context:** newer Claude models (Haiku 5.5, Sonnet 5.5, Opus 5.5, Fable 5.1 and 5.2) refuse a thinking block whose system prompt, tools or earlier messages changed since it was made. Jenab changes them only at cuts, where it has already left out the thinking before the cut (3.6), once when the project's first table adds its tools (3.1), and when it trims the current turn or makes stubs of a series (3.7). So adaptive thinking always carries `block_binding.prefix_mismatch_behavior: "drop_block"` with the `thinking-binding-controls-2026-08-01` beta: the API leaves out the first stale block and every thinking block after it, for that request, and goes on. Budget thinking gets neither: those models don't check (TASK-046).
  - A request without a thinking setting (unknown model, thinking off, no room for a budget) sends no earlier thinking blocks; leaving all of them out is always valid. Jenab never removes a block from the middle itself.
  - The `thinking_dropped` entries of `input_transformations` in `message_start` are counted as the request's dropped thinking blocks, with the first one's path, in the trace and the scenario runner, not stored. The runner also counts **breaks**: requests that drop thinking at a new place, keyed by the system blocks, the tool names and the first dropped path, so one stale block dropped again in every later request is one break. Other types and reasons are ignored, and no error text is matched. A dropped block is lost reasoning, so the prefix should change as little as possible.
- **Caching and usage:**
  - Cache points follow 3.1.
  - Cache write and read tokens are stored with the message.
  - Thinking tokens are part of the output tokens. When the provider reports them (Gemini, OpenAI), the usage also gives them on their own; they are not stored yet.
  - OpenAI streams set `include_usage`.
- **Errors and retries:**
  - Jenab sets the SDK retry count itself and caps `retry-after`, which the SDKs do not cap.
  - Errors map to a `ProviderError` with status, kind and `retry-after`. The kind decides what happens:

    | Kind | Examples | What happens |
    |---|---|---|
    | `rate_limited` | 429 "too many requests" | Wait, then retry |
    | `overloaded` | 503, Anthropic's 529 | Wait, then retry |
    | `transport` | lost connection, a cut-off or stalled stream | Wait, then retry; no retry for an answer cut at its time limit |
    | `quota` | daily quota or credit used up, often sent as a 429 | No retry: the model stops until the user acts |
    | `too_large` | 413, or a 400 that says the context is exceeded (Anthropic "prompt is too long", OpenAI `context_length_exceeded`, Gemini "exceeds the maximum number of tokens"), also inside a stream | No retry as is: the context is shrunk |
    | `request` | 400, 401, 403, 404, a refused redirect | No retry: the error is shown |

  - **Redirects** (TASK-097): a redirect is followed only to the connection's own scheme, host and port, at most 10 in a row, and only as the same request: a 301, 302 or 303 that would turn a POST into a GET is refused. The case of A to Z and a written-out default port don't matter. Any other redirect is refused before anything is sent there, for every kind and every request, so a key and a chat never reach another host or travel in clear text. The error names both addresses without path or query. It never suggests the target as the new base URL, since it may be a login page of the network or an attacker's.
  - **A silent server** (TASK-097): every backend waits at most 10 minutes for the headers of an answer. This also ends a model list or a *Connect* that gets none.
  - **Waits:** the provider's own wait when it sends one (`retry-after`, or Gemini's `retryDelay` in the body). Otherwise 10 s, 20 s, 40 s, 80 s, then every 100 s. Up to 20 % is added at random, so calls don't all retry at the same moment.
  - **One pause per provider:** when a call is `rate_limited` or `overloaded`, every call to that provider waits until the pause ends, instead of each call trying again on its own. The provider's limit for background calls is also halved (at least 1), then raised by one after every 20 calls in a row that succeed, up to its setting (7.6). A key that another app also uses is handled this way, with nothing to set.
  - How long a caller keeps trying is up to the caller: chat turns and subagents (8.3), pipeline steps (6.5). Starting values, tuned with the benchmark.
- **Silent truncation:**
  - Jenab compares the reported `prompt_tokens` with its own estimate for the request, without thinking and tool definitions: some Ollama templates send the tools only when the last message is the user's, and a real cut drops old messages (TASK-032).
  - A large shortfall is a truncation error, not a normal reply. Ollama drops old messages without an error (SPIKE-017).
- **Ollama** (SPIKE-017):
  - `/v1` ignores `num_ctx` and uses a small default context (4,096 tokens without a GPU). It also reads only `max_tokens`, and turns thinking off only with `reasoning_effort: "none"`.
  - So Jenab talks to every Ollama, local or Ollama Cloud, through the native `/api/chat`. The *Ollama* kind says so; Jenab never guesses from the URL. An Ollama added as OpenAI-compatible still works, but its output isn't capped and its thinking stays on.
  - A local Ollama's background calls go one at a time unless `provider_max_parallel_calls` sets more (7.6). Chat calls never wait (7.6), so Ollama queues them itself; the 10-minute first-event timeout covers that queue.
  - The native request: `num_ctx` is the model's context window, `num_predict` the output cap, `keep_alive` is 30 minutes, and `think` is sent only to models whose `/api/show` lists thinking.
- **Gemini** (TASK-004):
  - Requests go to `/interactions` with `store: false`, so the whole history is sent each time, as steps: `user_input`, `thought`, `model_output`, `function_call` and `function_result`. Tool images go inside their `function_result`.
  - Thought signatures are kept as `{"google":{"thought_signature":…}}` on thinking parts and tool calls, and sent back unchanged. Other backends leave them out, and the Gemini backend leaves out other providers' thinking.
  - **Thinking on:** `medium`, then `high`, then `low`, with thought summaries. `medium` is most models' default; some, like `gemini-3.5-flash-lite`, default to `minimal`, which doesn't think. **Off:** the lowest level the model takes: `minimal`, then `low`. A 400 about the level moves to the next one, remembered per model; past the last one, no level is sent. No model names are checked (1).
  - Thought summaries aren't guaranteed: a thought can come back with only its signature.
  - The end status decides the stop: `completed` or `requires_action` is a normal end or tool use, `incomplete` is `max_tokens`, and `failed` maps its error code to the kinds above.
  - Output tokens include thought tokens; cached tokens count as cache reads.
  - The model list holds the models that take `generateContent`, with their input and output limits.
- **OpenAI-compatible providers** (SPIKE-018):
  - The stream is read to its end. Usage comes either in its own chunk after `finish_reason` or in the same chunk.
  - Errors, mapped to the kinds above:
    - **413** means the request is too big for the provider's limit (`too_large`).
    - Daily or quota errors are `quota`. Examples: Gemini `PerDay`, and Z.ai codes 1113, 1308 and 1310. They often come as a 429, so the body decides the kind, not the status.
    - Transport errors and cut-off streams are `transport`.
  - Waits follow the rules above. Ollama Cloud and Z.ai send no rate-limit headers, so the pause per provider is their only pacing.
  - An assistant message with only tool calls is sent with a single space as `content`, to every provider. Each empty form breaks one of them: Cloudflare Workers AI refuses a message without `content`, Z.ai refuses `""` or `null` (with a 429 "overloaded"), and Ollama turns `[]` into no message and attaches the calls to the message before, so every call after the first is lost and the model repeats it. `TestSmokeChain` checks this on each provider.
  - Clients are built with explicit options and an allow-list of outgoing headers. The SDKs' `OPENAI_*` and `ANTHROPIC_*` environment variables are ignored, so they never reach another host.
  - Gemini's compatible API (the `gemini` kind uses the native one):
    - Tool calls carry `extra_content` (a thought signature), which is sent back unchanged. Without it, Gemini returns a 400.
    - Error bodies are JSON arrays.
    - In a stream, a new tool-call id starts a new call even if the index repeats.
    - No `reasoning_effort` for Gemma models.
    - Per-minute 429s also mention "quota" and "billing", so neither word makes an error `quota`.
- **Embeddings** (SPIKE-033). **Later,** not in v1 (Gate 1, R-124). The design below is kept for when it is built.
  - `Provider` gets one more call: it embeds a list of texts, each marked as a `query` (a search) or a `document` (a stored message or chunk). Only the `embed` model uses it (3.9).
  - **Prefixes:** each embedding model has a query prefix and a document prefix, set by the user in the model's settings, from the model's card. No preset fills them: presets fill only the kind and base URL (3.9). The provider layer adds the one that fits to each text. Otherwise the text is sent as it is stored, the same for every model (1). In SPIKE-033, the prefixes from its model card gave `embeddinggemma-2:270m` 4 to 17 more points.
  - **int8 in Go:** the provider returns floats at the model's full width, and Go turns each vector into int8 with one scale per vector (2.9).
  - **Reference model:** `embeddinggemma-2:270m` through Ollama's native API, with its prefixes. It is what the tests use, not a built-in choice: the user still sets up the provider and the model. No cloud embedding model has been tested yet.
  - **Provider kinds:** Ollama's native API and `openai_compatible` (`/embeddings`) first; the `gemini` kind later. A cloud host of either kind works the same way.
  - Anthropic has no embeddings API.


### 3.9 Models and first run

**Model catalog.** Jenab ships a list of known models, `models.json`, built into the app.
- One entry per model: provider, model ID, display name, context window, output limit, whether it takes tools, images and thinking (and whether thinking needs a token budget), and the price per million tokens (for the usage shown in the app).
- It holds facts about limits and prices only, never prompts or rules for a model (1).
- An entry can be the provider's suggested `default` or `fast` model.
- New models arrive with app updates (2.8). A release can also mark a model as retired: it stays usable while the provider serves it, and the model picker suggests a replacement.

**Providers and keys.**
- Anthropic, OpenAI and Google Gemini, plus *OpenAI-compatible* (any base URL, e.g. Z.ai or Groq) and Ollama, local or Ollama Cloud (3.8). All five come in Phase 1 (decided 2026-09-29). Anthropic and OpenAI use their SDKs, Gemini and Ollama their native APIs, and OpenAI-compatible providers the OpenAI SDK (3.8).
- Nothing is set up when the app ships: users bring their own keys (decided 2026-10-04).
  - The *Connect* form has presets for well-known providers: Anthropic, OpenAI, Gemini, Ollama, Ollama Cloud, Cloudflare Workers AI, Groq, OpenRouter, Z.ai and LM Studio (*OpenAI-compatible* with `http://localhost:1234/v1`, no key). A preset fills in only the kind and base URL; the user can edit both. The form picks the provider from a list in three groups: *Cloud*, each with its host; *On this computer* (Ollama and LM Studio), "no key needed"; and *Other*, *OpenAI-compatible* by hand. The fields follow the choice: a key only when one is needed, and a field for each base-URL placeholder (TASK-052).
  - A provider whose base URL is this computer needs no key, whatever its kind: *Connect* and calls take an empty key there (TASK-052). Ollama Cloud is the *Ollama* kind with `https://ollama.com/`. Any OpenAI-compatible provider can also be added by hand.
  - Models are never preset. They come from the provider's list or from the user.
- *Connect* stores the key in the OS keychain (6.7), reads the provider's model list and turns on every catalog model the key can use. They appear in the model picker at once.
  - A base URL can hold placeholders, such as Cloudflare's `{account_id}`. The form asks for each value, which must be letters, digits, `-` or `_`. The values are kept in the keychain as `provider:<name>:<field>` and hidden in logs and errors like keys; the settings file keeps the placeholder.
  - Some providers have no model list (Cloudflare's OpenAI-compatible endpoint answers 404 or 405). *Connect* then stores the key anyway, and the user types the model IDs and their context windows. The key is checked at the first call.
- For Anthropic, OpenAI and Gemini, catalog models are shown first. Models the provider lists but the catalog doesn't know yet appear under *Other models*, off by default; turning one on asks for its context window. For OpenAI-compatible providers and Ollama, the models come from the provider's list; the context window is read from the provider when it reports one (Ollama `/api/show`), otherwise the user enters it.
- `llm.models` in `config.yaml` maps the aliases `default` and `fast` (used by `llm.*` steps, 6.5) to models. With the first provider they are set from the catalog's suggestions; the user can change them in *Settings → Models*. Later, a third alias, `embed`, names the embedding model (see below).
- **Model picker:** a chip in the composer shows the chat's model by its catalog name, e.g. "Gemma 4 31B". Its menu lists the models that are on, grouped by provider, and marks which ones are `default` and `fast`. Providers without a key are listed with *Add key*.
  - The choice applies to that chat and is stored in `chats.model`. New chats use `default`.
  - Changing the model changes nothing else: same prompts, tools and limits (1).
- **Usage:** *Settings → Usage* shows tokens per day, per chat and per model, with pipeline steps as their own line. The cost comes from the catalog prices; models without a price show tokens only.

**Embedding model** (SPIKE-033). **Later,** not in v1 (Gate 1, R-124, R-125). The design below is kept for when it is built.
- Nothing is set up when the app ships, as for chat models. Without an embedding model, search is FTS only (2.3, 4.9).
- The user picks the embedding model in *Settings → Models*, from a provider they set up. It becomes the `embed` alias, with its query and document prefixes (3.8). There is no built-in embedder (11).
- **Where the texts go:** the setup says that texts are sent to the embedding model's provider, which may not be the chat model's. Setting up an embedding model covers messages, since they were already sent to a chat model.
- **Which chats are embedded:** all chats (the default), or only the Mother chat, the one chat that lasts (8.6, R-125). The choice is per app, like the model. Messages in other chats are found by FTS only.
- ***Embed files too:*** files in the bucket are embedded only with this on (4.9). It is off by default for every provider. A file put in the bucket wasn't sent anywhere, and the app can't tell a local provider from a cloud one: an Ollama can be Ollama Cloud, and the base URL is never read for that (3.8). It turns off again when the embedding model moves to another provider, since the consent is about where the files go. A new model on the same provider keeps it.
- **Changing the embedding model asks first.**
  - The question says every vector will be embedded again, how many texts that is in the open projects, and about how long it takes, from the rate measured last time. Other projects are embedded again when they next open.
  - The user goes ahead or keeps the old model.
  - While the texts are embedded again, FTS covers search (2.9), and the progress shows in the bottom bar (5.12).
- **Turning it off:** the user can turn off search by meaning in *Settings → Models*. That removes the `embed` alias and deletes every vector: in open projects at once, in the others when they next open. The chunks and `chunks_fts` stay, so search by words keeps working.
- An embedding model per project comes later (R-127).

**First run.** There is no setup wizard.
- The app opens to its main window with *Create project* and *Open the example*, which creates the Bitcoin project from section 9 with sample data. Its pipelines run once a provider is set up. The data folder defaults to `~/Jenab` and can be changed in *Settings → General*; the warning from 2.1 shows as a banner if it applies.
- *Create project* asks for a name and opens the project's Mother chat. It starts with a short greeting and three starter prompts, e.g. "Track a price every day". A starter prompt fills the composer; it is sent only when the user sends it. They are built in and the same for every model (1).
- A message sent while no provider is set up is kept. A card in the chat asks for a provider: the provider list and a key field, the same form as *Settings → Models*. If Ollama is running on this machine (`localhost:11434`), it is listed first and picked, with no key needed. Once connected, the kept message is sent.
- Everything else is asked when it is first needed: start at login when the first scheduled pipeline is saved. It is a toast in the app, shown once, when the window is visible (`ui.start_at_login_asked`); *Settings → General* has the switch. On Windows it is the current user's Run key, `"<exe>" --background`, which starts the app with its window hidden; turning it off removes the value only if it starts this copy. macOS and Linux follow with TASK-060 (P4-11). A search provider is never asked for (6.5).

---

## 4. Bucket and links

### 4.1 Model

Each project has one bucket: an S3-style store that maps keys to objects. Keys are what users, the agent and tables see; underneath, content is stored by hash.

```
Key                                         Content (immutable)
images/btc/2026-09-27.png        ───────►   objects/ab/12/ab12f9…
reports/weekly.pdf               ───────►   objects/c3/7e/c37e01…
cache/pages/example.com/9d04.txt ───────►   objects/9d/04/9d04aa…
```

- **Keys** are segments of `[A-Za-z0-9._-]` separated by `/`, at most 512 characters, with no leading `/`, no empty segments and no `..`. Prefixes act as folders.
- **Content** is immutable. The same bytes are stored once (deduplication), and a file's name is its checksum. Original file names are metadata and are never used as paths.
- Overwriting a key creates a new version; the old one is kept according to lifecycle rules.

### 4.2 Index tables

```
_jenab_objects(key PRIMARY KEY, sha256, mime, size, metadata JSON,
                source, source_url, created_by, updated_at)
_jenab_object_versions(key, version, sha256, size, created_by, created_at)
```

`source` is `upload`, `http`, `pipeline`, `agent` or `tool`. `created_by` is a source (2.5), e.g. `message:<id>`, `run:<id>` or `user`.

- Every `put` adds a version row, so `_jenab_object_versions` holds the current version too. A `put` with the same bytes as the current version adds none.
- The MIME type is detected from the first bytes. The key's extension only turns plain text into another text type, such as CSV or JSON.
- A zip is looked at once it is stored (TASK-021). If `[Content_Types].xml` gives its main part the Word document type, it is stored as a Word document (`application/vnd.openxmlformats-officedocument.wordprocessingml.document`, or `application/vnd.ms-word.document.macroEnabled.12` with macros). An OLE compound file is `application/x-ole-storage`: an old Office file, or one saved with a password.
- The composer's attach button stores a file under `uploads/<name>`, with `source` `upload` and the original name in `metadata.name`. The name keeps the key's characters, each run of others becomes `-`, and a name with none left is `file`. A taken key gets `-2`, `-3`, … before the extension; an upload never replaces a file. The user's message carries the file's `jenab://` link.

### 4.3 Operations

| Operation | Meaning |
|---|---|
| `put` | Store content under a key (new version if the key exists) |
| `get`, `head` | Read content or metadata |
| `list` | List by prefix, with `/` as delimiter |
| `delete` | Remove the key; bytes stay until the sweep (4.4) |
| `move` | Rename a key with its versions; object-reference columns are updated in the same transaction. The new key must be free; versions it kept from a deleted object stay, and the moved ones are numbered after them |

All operations are recorded in the change log.

**Write order (crash safety):**

1. `put` streams the bytes into `tmp/`, computing the SHA-256 on the way.
2. The file is flushed to disk (`fsync`) and renamed into `objects/`. If a file with that hash already exists, the temporary file is removed.
3. The index row, the version row and the change-log entry are written in one transaction.

A crash leaves at most a file that no index row points to. The sweep (4.4) removes it. `delete` removes only the index row; the bytes are removed later by the sweep. So an index row never points to a missing file (SPIKE-008).

### 4.4 Lifecycle

Rules are stored in `_jenab_meta` and editable in project settings. Defaults:

```yaml
lifecycle:
  - { prefix: "cache/", expire_after: 30d }
  - { prefix: "", keep_versions: 5 }
cache_max_size: 500MB      # cache/ is trimmed least-recently-read first
```

- Objects referenced by an object-reference column are never expired.
- **Daily sweep:** it removes bytes only when nothing points to them: no current version, no kept version, and no change still inside the undo window (2.6). So file undo reaches back as far as row undo.
  - When the change-log cleanup drops before-images older than 90 days (2.5), the next sweep frees their bytes.
  - `cache/` keeps its own `expire_after` (30 days): cached pages can be fetched again.
  - Files in `objects/` with no index row at all (left by a crash) and files in `tmp/` older than a day are removed too.
  - **Later, file chunks** (4.9): an old version keeps its chunks and their vectors in `index.db` until the sweep frees that version. Chunks are keyed by the text's sha256, so a version that becomes current again needs no new embedding while its chunks are kept.
- **The cost is visible:** project settings and the project card show **"Kept for undo: N files, X MB"**, meaning bytes that only the undo window still holds.
  - **Free now** removes them at once, after a confirmation that names the size. Undo then stops working for those files and says so.
  - The same line appears in the bucket's size total, so the user sees why a project is larger than its visible files.

### 4.5 Links and references

- Every object has a link: `jenab://<project_id>/<key>`. Links are used in chat, in the UI and for "copy link". In chat, a link written as a link, bare, or alone in inline code opens the object in the Files panel (5.12); in the user's own message, only a bare link does. A link to another project or to a missing object says so and opens nothing.
- **Other links,** in an answer, a user's message, a file or a page, open in the system only if they are http, https or mailto (MyGo's `ui.SafeToOpen`, through `kit.SafeLink`). Any other link opens nothing when clicked, since a fetched page can make the model write one: `file:`, `javascript:`, a program's name, a relative path, a `\\host` or `//host` path, or a link with a control character. A `#heading` link scrolls to its heading in the same text (TASK-064).
- **No link holds a user name or password before its host,** the user's or the agent's: `https://a.example@b.example/` opens b.example. Such a URL is refused with a message. Hosts are kept as written, not converted to punycode, so Persian domains stay readable and a lookalike host shows as it was given (P3-14).
- **A turn that read outside data (8.8) can save a link** whose URL, title, note and tags the page chose, without a card. That is accepted: the save is undone with the turn, only http, https and mailto URLs are saved, and the agent can't replace the note of a link saved already (P3-14).
- **In tables, object-reference columns store the key only**, not the full link, so data stays valid when a project is imported under a new ID. The schema agent marks such columns in `_jenab_columns` with `kind: object_ref`. A write with a key that does not exist fails.
- **Loading objects:**
  - There is no webview, so there is no route. A screen reads an object's bytes in the same process, through the services (`BucketService`), which lease the project, never through `file://` paths. A link opens the object in the file view (5.12) with the chat in the dock. A type the file view doesn't show offers *Open with the system app* instead, with the rules of 4.7. The bytes come from `NativeBucket.Read`, at most the first 1 MB of a text file (TASK-056). MyGo plays audio and video but has no player controls, and the kit has no player yet, so the app offers *Open with the system app* for those too (TASK-082; a player is TASK-083).

### 4.6 Saved links

```
_jenab_links(id, url UNIQUE, title, note, tags, created_by, created_at)
```

`created_by` is a source (2.5).

Shown in the right sidebar's **Links** tab (5.12). The agent saves sources with `save_link` (P3-14); the user can add, edit and delete links (P3-11).

- Newest first, searchable by title, host and tag, with the chat search's fold (2.3); a space also matches a half-space (ZWNJ).
- Only http, https and mailto links open, through SafeLink (4.5). Others show *Doesn't open* and can still be copied.
- A URL is stored normalized: the scheme and host in lower case, and "/" for an empty http path. It may hold no spaces, control characters or direction characters. Titles, notes and tags lose direction overrides, and are shown isolated in their own direction.
- Tags have no commas, since commas separate them.
- `save_link` on a URL that is saved already updates that link: a title it gives replaces the title, its tags are added to the link's tags (at most 20), and its note is saved only when the link has none, so the agent never replaces the user's note. The agent saves only http, https (with a host) and mailto URLs with no backslash; the user may save any scheme. A link saved before this rule with a user name in its address keeps showing, and loses it when edited (P3-14).
- A delete is a change by `user`, with *Undo* in its notice. Every committed write, undo or redo sends `project:links`.
- `_jenab_links` came in `project.db` format step 7 (2.8).

### 4.7 Showing untrusted files

- The file view (5.12) shows a file by the MIME type detected when it was stored, never by the source or the key's extension (`state.KindOf`).
- Nothing in a file runs or loads.
  - Markdown is shown as Markdown, with the link rules of 4.5. HTML, XML, JSON, scripts and other text are shown as text, never rendered as a page.
  - Pictures the kit can draw (PNG, JPEG, GIF, WebP, BMP and SVG) are shown. SVG is drawn by MyGo's SVG renderer, which runs no script in it. A picture the kit can't draw opens with the system app instead.
  - Audio, video, PDF and every other type are not shown: the view offers *Open with the system app*, with the rules below.
- Files are never executed. Opening one in an external app requires an explicit user click.
  - *Open with the system app* (TASK-015) never opens the stored file. It copies the current version to a temporary folder, read-only, with the extension of the type detected when it was stored, never the key's, and marks the copy as downloaded (the Mark of the Web on Windows, quarantine on macOS), so Office opens it in Protected View.
  - Only images, audio, video, PDF, plain text and data files, and Office or OpenDocument documents open. HTML, SVG, XML and scripts open as `.txt`. Programs, shortcuts, archives, macro-enabled documents and unknown types are refused.
  - Copies older than a day are removed when the app starts.
- Size limits: 100 MB per upload, 50 MB per `http.download` by default.
- Uploads go through the services' upload route, `POST /upload/<project_id>`, with the file as the body and its name in the `X-Jenab-Upload-Name` header. The app calls the route in its own process; no port serves it.
- A `.docx` opens with the system app only when it was detected as a Word document; a zip that only has the name doesn't.

### 4.8 Backend

The bucket sits behind an `ObjectStore` interface (`put`, `get`, `head`, `list`, `delete`). v1 uses the local folder. Later, a project's bucket can use an S3-compatible backend (S3, R2, MinIO) with credentials in the keychain, and presigned links for sharing.

### 4.9 Search across files

**Later,** not in v1 (Gate 1, R-124 to R-126). The design below, from SPIKE-033, is kept for when it is built. An FTS-only `bucket_search` comes first, as its own requirement after TASK-021 (R-128); search by meaning comes with semantic recall.

`read_ref` and `search_ref` read and search one file at a time, by words. `bucket_search` searches across the project's files, and by meaning once an embedding model is set up (3.9).

- **`bucket_search(query, prefix, limit)`** returns passages (8.1). `prefix` keeps the search under a key prefix. `limit` is 10 by default and at most 50.
- **Each hit** has the key, a byte offset for `read_ref(key, offset)`, the heading path, a snippet of about 300 characters and `matched` (2.3).
- **Search:**
  - Without an embedding model, it is FTS only, over `chunks_fts` (2.9) with the rules of 2.3.
  - With one, it is hybrid like `search_history` (2.3): the top 50 of each list merged with RRF (k = 60), no score cutoff, and the same first line when no hit matched by words.
  - On the spike's files, hybrid with chunks by heading found 74–100% of the targets in the top 5, against 30% for FTS.
- **What is indexed:** the newest version of text files (`text/*`, Markdown, CSV, JSON, XML, YAML and code), of documents turned into text (TASK-021), and of subagent transcripts (8.6), up to 10 MB of text a file, with offsets in bytes of that text (3.7). Nothing under `cache/` (web pages, tool outputs) is indexed until R-126.
  - Files are embedded only with *Embed files too* (3.9). Without it, they are searched by FTS only.
  - Web pages, workspace code and other sources come later, each after its own chunking test (R-126).
- **While `index.db` is rebuilt** (2.9), `bucket_search` doesn't wait: it says the file index is being rebuilt and suggests `search_ref` on a known file.
- **Untrusted:** file text is untrusted, like a web page (3.7). A `bucket_search` result keeps that mark for the turn, as reading the file does (8.8, TASK-012).
- **Chunks by heading:**
  - Each section is one chunk, led by its file name and heading path, e.g. `contract.docx › 4 Termination › 4.2 Notice`.
  - A long section is split at paragraph ends. A table is split by rows, with its header row repeated.
  - A chunk has at most 1,200 bytes, including the file name and heading path that lead it, counting 3 bytes a token. At 4 bytes a token, 13 of the spike's chunks were over granite's 512-token window.
  - Chunks by heading led fixed windows in the two best conditions, by 2 of 23 queries. Chunking is tested again later, with a line of context per chunk and chunks made by a model, on a harder file set.
- **Keyed by the text's sha256,** so the same text is chunked and embedded once. An old version keeps its chunks until the sweep frees them (4.4).
- A new version is found by FTS at once, and by meaning once its vectors are written (7.6).

---

## 5. Views and pages

- A **view** is one block: a table, chart, `stat` or form. It is saved once and can be used on several pages.
- A **page** arranges views and static blocks in rows (5.9). Pages are what the user opens.
- The LLM writes only configs, never HTML, CSS or code.

### 5.1 Common fields

| Field | Required | Description |
|---|---|---|
| `version` | yes | Always `1` |
| `id` | yes | Unique among the project's views and pages, since `read_config` and `delete_config` take an ID alone. 1–64 letters, digits, `_` or `-`, starting with a letter or digit; stored in Unicode NFC, so two spellings of a Persian ID are one (P3-01) |
| `title` | yes | Label shown above the block |
| `type` | yes | `table`, `chart`, `stat` (5.10) or `form` |
| `description` | no | Short text shown under the title |
| `query` | table, chart, stat | A single read-only SQL `SELECT` (or `WITH ... SELECT`) |
| `params` | no | Fixed values for named parameters that are not bound to a filter |
| `filters` | no | UI controls bound to query parameters (5.2) |
| `actions` | no | Buttons, e.g. run a pipeline (5.6) |

A parameter name may appear in `params` or in `filters`, not both.

### 5.2 Filters

A filter is a UI control whose value becomes a named query parameter.

```yaml
filters:
  - { param: from_date, control: date, label: "From", default: "today-90d" }
  - { param: coin, control: select, label: "Coin", options: [BTC, ETH] }
```

- Controls: `text`, `number`, `date`, `select`, `checkbox`.
- `required: true` prevents the user from clearing the filter.
- Date defaults accept an ISO date or a relative form: `today`, `today-7d`, `today-3m`, `today-1y`, `start_of_month`, `start_of_year`.
- A cleared optional filter binds `NULL`. Queries handle this explicitly: `(:coin IS NULL OR coin = :coin)`. An optional checkbox binds `NULL` when unchecked; a required one binds false.
- A date filter binds its date as ISO text (`2026-11-20`), as SQLite compares dates. Relative dates go back only; months and years run on as SQLite's do (March 31 less one month is March 3).
- A number filter reads the user's regional formats, and grouping must fit their pattern: "1,5" is no number in English, and "0,500" is none anywhere the comma groups. It shows its value the same way, and leaving it unchanged changes nothing (TASK-100). What it can't read, or an emptied required filter, goes back with the reason shown under it (P3-07).
- A required select with no value takes its first option.
- `select` options can be a static list or `{ query: "SELECT ..." }`, as in forms (5.5). The query returns one column and takes no parameters. A `select` needs `options`, and only a `select` has them.
  - Options from a query are capped at 1,000. A view's options queries run in parallel.
- A value of `""` or blanks is cleared. A cleared required filter binds its default, or a select's first option, and says it needs a value (P3-05).
- A value that can't be read, NaN and infinities included, binds the default and shows why under the filter.
- On a page, a block's own filter on a parameter the page's filters set is hidden, and the page's value binds.

### 5.3 Table

| Field | Required | Description |
|---|---|---|
| `columns` | yes | List of `{ field, label, format, format_options, align }` |
| `default_sort` | yes | `{ field, direction }`, the initial sort; the user can re-sort by clicking a column heading, or with Enter or Space on it |
| `page_size` | no | Rows per page, default 50, at most 500 |
| `rows_from` | for row actions | `{ table, key }`: the base table and its key column; the query must select the key |
| `row_actions` | no | Buttons per row (below) |

**Pagination and sorting.** The query does not contain `ORDER BY`, `LIMIT` or `OFFSET`: an outer `LIMIT` or `OFFSET` fails validation, and an outer `ORDER BY` is a warning. The runtime wraps it:

```sql
SELECT * FROM (<query>) ORDER BY <sort> LIMIT <n> OFFSET <m>
SELECT count(*) FROM (<query>)
```

An `ORDER BY` inside a table query is ignored and produces a validation warning. If the count query hits the timeout, the table shows "many rows" instead of a total.

- The rows are ordered by the sort column, then by `rows_from.key` when there is one.
- Any shown column can sort the table, except `image` and `file` columns.
- The count runs only when the page tells no total, with its own 2 s: after a full page, or a page cut by the 8 MiB result cap, which also shows a notice.
- A page past the last shows the last.
- Changing a page filter, or a block's own filter, shows the first page again (P3-12).
- An `image` or `file` key that isn't in the bucket shows blank. When the bucket can't be checked within 2 s, all of them show blank, with a notice on the block.

**Transfer and rendering** (P3-12, measured on the six-block page of `internal/pagespeed` at 1280×800):
- Rows come from a query worker over its pipe in a binary frame (column names, then rows of tagged values), at most `ResultCap`, and reach the page as Go values: no JSON and no webview. A 500-row page of 12 columns took 22–43 ms in Go with its count, under 50 ms, apart from rare stalls under load.
- The table renders virtual rows: it builds only the rows in view, and 2 more on each side. On a page a table block shows at most 15 rows, fewer in a short window (5.9), and scrolls the rest itself. It scrolled 10,000 rows × 12 columns at 52–60 fps, about 8–9 ms of work a frame.

**Formats:** `text`, `number`, `currency`, `percent`, `date`, `datetime`, `url`, `boolean`, `badge`, `image`, `file`. `image` and `file` expect a bucket key and show a thumbnail or a link, each opening the file view. Format options go in `format_options`, e.g. `{ currency: USD, decimals: 2 }`.

- `percent` shows up to one decimal unless `decimals` is set, so 0.004 is "0.4%".
- NULL, and a time that is zero, show blank; NaN and the infinities show a dash.
- `date` and `datetime`: a date alone, or a time at midnight in its own zone, is a calendar day, shown as it is. Any other time is shown in the computer's zone; a timestamp without a zone is read as UTC, as `datetime('now')` writes it.
- A table whose column labels read right to left runs its columns right to left. Plain text takes its own direction in each cell; other formats line up with their heading, numbers at the column's end (P3-07).

**`badge`** shows a value as a coloured label, e.g. a status. `format_options: { tones: { new: blue, read: neutral, failed: red } }` maps values to tones (5.11); other values are `neutral`.

**Row actions:**

```yaml
rows_from: { table: watch_keywords, key: id }
row_actions:
  - { label: "Edit", open_form: edit_keyword }
  - { label: "Delete", delete: true, confirm: true }
```

- **`set`** updates fields of that row without a form, e.g. `{ label: "Mark read", set: { read: true }, bulk: true }`.
  - The fields must be columns of `rows_from.table`. The key and `_run_id` / `_fetched_at` can't be set.
  - Values are literals, `now()` or `today()`, checked against the column types. `now()` is the current time as RFC 3339 in UTC, as pipelines write it (7.2); `today()` is the project's local date (P3-06).
- **`bulk: true`** (for `set` and `delete`): the table gets a checkbox column, and the action also works on the selected rows of the loaded page, at most 500. It is one write request and one change-log entry. A row chosen twice counts once toward the 500. *Choose all* chooses at most 500 rows, and with any chosen it clears them. Past 500 chosen, the bulk actions are off and a note says why.
- **Writes:** `set` and `delete` go through the writer queue, are recorded in the change log and can be undone.
  - A delete that other rows still refer to (a foreign key without `CASCADE`, `SET NULL` or `SET DEFAULT`) is refused, naming their tables: "Not deleted: rows of deals still refer to it." (P3-06)

### 5.4 Chart

| Field | Required | Description |
|---|---|---|
| `chart_type` | yes | `line`, `bar`, `scatter` or `pie` |
| `x` | yes | `{ field, label, format }` |
| `y` | yes | List of series: `{ field, label }` |
| `series_by` | no | Field used to split rows into series (e.g. `coin`); `y` then has exactly one entry |

- The runtime wraps the query as `SELECT * FROM (<query>) LIMIT 10001`. If more than 10,000 rows come back, the first 10,000 are shown with a notice to aggregate in the query.
- Line and scatter charts are sorted by `x`. A line breaks at a missing value instead of joining across it.
- Several series in a bar chart are grouped side by side.
- A time `x` is shown in the computer's zone, unless every value falls on midnight UTC: then the axis is days, in UTC, as 5.3's dates are. A time outside the years 1 to 9999 is left out, as a NULL is.
- A row whose `x` is NULL is left out: it has no point, bar or slice. A `y` that is NULL, not a number, NaN or infinite is a gap.
- With `series_by`, series come in the order the query first gives them. On a bar or pie chart, a repeated category keeps its last row.
- **Pie charts:**
  - `x` is the label field and `y` has exactly one entry, the value. `series_by` isn't allowed.
  - At most 12 slices are drawn, "Other" among them: the 11 largest, and the rest summed into "Other". The runtime passes every row, and the kit folds them.
  - Zero and empty values are skipped. Negative values are an error shown on the block, naming the slice.
- **Size rules** (P3-08, measured on MyGo's chart package). The runtime applies these from the data size; they aren't config fields.
  - **The 10,000-row limit** stays, with its notice. It holds back memory and query time, not drawing.
  - **No downsampling.** A line keeps each pixel column's lowest and highest value, so its shape and peaks are exact at any width. Scatter draws every point. A 10,000-point line took 1.7 ms to draw and a 10,000-point scatter about 5 ms; on the GPU every chart stayed inside a 60 fps frame at p95, with new data every frame. On a six-block page (P3-12) the 10,000-point line chart's block was ready 27–39 ms after the click when warm, and drew within the page's 6–14 ms frames.
  - **No animation.** Dots on a line show only when there is room for them, about 12 px a point, decided at each width.
  - **Bar charts above 1,000 bars:** the first 1,000 bars, counting each series' bars, are shown, with a notice to aggregate in the query, like the 10,000-row notice. 1,000 bars took about 1 ms a frame; 10,000 bars took about 20 ms to resize, and at that size the bars are thinner than a pixel.
  - Resizing the window costs about 20 ms for any chart, most of it MyGo resizing the window's surface.

### 5.5 Form

Forms write only through their `submit` action. Their writes go through the project writer queue and are recorded in the change log like any other data change.

| Field | Required | Description |
|---|---|---|
| `fields` | yes | List of `{ field, label, control, required, default, options, prefix }` |
| `submit` | yes | What happens on submit (below) |
| `load` | for update | Query that fills the fields; receives the row key as `:key` |

- Controls: `text`, `textarea`, `number`, `date`, `select`, `checkbox`, `file`.
  - `number` shows and reads the user's regional formats, as a number filter does (5.2), and Persian and Arabic digits and marks. "3,50" is 3.5 where the comma is the decimal and is refused in English. It keeps a whole number exactly, for `INTEGER` columns past 2^53. A `text` field that writes a number column is shown as a `number` (TASK-100).
  - A required `checkbox` must be checked. An optional `select` has a "None" choice.
  - `date` starts empty, with a "Choose a date" button. On an update it shows the day the table shows, in the computer's zone. A changed day keeps the time of day and the way the stored text is written; where the clocks skip that time, the nearest one is used (TASK-100).
  - A `select` shows a stored value that is none of its choices, and an update keeps it until the user picks another.
- `options` can be a static list or `{ query: "SELECT ..." }`.
- A `file` control uploads into the bucket under `prefix` (e.g. `uploads/`) and stores the key. A `file` field needs a `prefix`, and has no default.
- In a form, an unchecked checkbox writes false, never NULL, so a checkbox covers a `NOT NULL` column.

```yaml
submit:
  action: insert          # insert | update | run_pipeline
  table: watch_keywords   # for insert / update
  key: id                 # for update
  pipeline: daily_btc     # for run_pipeline; form fields become pipeline inputs
```

- **Update forms** are opened from a row action (`open_form`), which passes the row's key. `load` fills the fields:
  ```yaml
  load: "SELECT keyword FROM watch_keywords WHERE id = :key"
  submit: { action: update, table: watch_keywords, key: id }
  ```
- Values are validated in Go against the table's column types before writing.
- Constraint errors are shown on the field, e.g. `keyword: a row with this value already exists`. A CHECK error goes on a field only when its text names exactly one of the form's columns; otherwise above the button.
- Values are read as their control gives them (Persian and Arabic digits in numbers), and text a number column would keep as text is refused. A row's key is read against its column's type (P3-06).
- **An update writes only the fields the user changed** (TASK-100).
  - The others keep what the row holds, byte for byte, and anything written there since the form opened. A field the user changed wins over a newer value.
  - A value the `load` computes, rather than reads from the column, is written. The day of the column itself, as `date(at)`, counts as read.
  - Emptied text is saved as `''` in a `NOT NULL` column and as NULL elsewhere. A required field needs a value.
  - With nothing changed, the form closes with "Nothing was changed." and the change log gets no entry.
- A file field takes only a file uploaded to it, or on an update the row's own. When a submit fails, its uploads go to the bucket's trash; a file uploaded for a form that is never submitted stays.
- A form marks its table as holding data from outside (8.8) when its `load` reads a marked table, or when it writes a choice whose options query does. A run it starts with such a choice is marked from its start. When the app can't find out, nothing is saved or started and the form says so (TASK-093).
- For `run_pipeline`, if the pipeline is already running, the form shows "already running since 08:00" and does not queue a second run.

### 5.6 Actions

```yaml
actions:
  - { label: "Refresh now", run_pipeline: daily_btc }
```

The same "already running" rule as in 5.5 applies.

### 5.7 Runtime rules for views

- Queries run on the **guarded read-only path** through the project's query workers (2.2), as agent queries do, with the view deadline. They never wait for the writer (section 7).
- Views load asynchronously: each block shows its own loading state and fills in when its rows arrive. The blocks of a page query in parallel on the 2 query workers. Each query's 2 s start when a worker takes it (2.2), so one slow block doesn't hold up the others, and blocks waiting behind slow ones don't time out. A panic is an error on its block only.
- Only named parameters (`:name`). No string building.
- Query timeout: 2 seconds per block. Chart result limit: 10,000 rows. Tables are always paginated.
- No LLM call and no network access when a view opens.
- View queries cannot reference `_jenab_*` tables.
- After a migration, open views re-validate their queries on next load. A view that no longer validates shows an error with its issues on its block (`Block.Issues`) and is marked in the project card with its first issue. This should be rare, since the schema agent updates dependents in the same migration.
  - Whether a view validates is cached by schema version, config stamp and objects stamp (P3-04).

### 5.8 UI rules (SPIKE-022, SPIKE-048)

The desktop UI is native, drawn on the GPU with [MyGo](https://github.com/egoist/mygo) (SPIKE-048, decided on 2026-11-16). It replaced React in WebView2 (Wails v3) with TASK-061. MyGo is pinned in `go.mod`, and it is the only UI library: no other component library.

- **The app:** `cmd/desktop` builds the services (`internal/app`), then the stores and the screens (`internal/native`), and opens the window.
- **The kit and the stores:**
  - **The kit** (`internal/native/kit`) is Jenab's components on MyGo's `ui`: the theme (5.11), the fonts, the right-to-left defaults, and the fixes for MyGo's bugs. Each of these is done once, there, and a change in MyGo's API before its v1 touches only the kit.
  - **The stores** (`internal/native/state`) hold what the screens show, in plain Go, with no MyGo. They are read and changed on the UI thread only, so they need no locks. Work that waits, such as a service call, runs in a goroutine and posts its result back to the UI thread (`state.Post`, made from MyGo's `Window.Update`). Their tests run without a window and are the spec.
  - **Screens** (`internal/native/{shell,chat,…}`) draw with the kit and read and change the stores. Besides those two, they use only the Go side's own types (`app`, `chat`, `id` and the like). They never import `github.com/egoist/mygo/ui` or its packages: `TestOnlyTheKitImportsMyGoUI` walks the repository and fails on any such import outside the kit. `cmd/desktop` may import `github.com/egoist/mygo` itself, for the app, the window, the tray and notifications.
  - **A MyGo bug** is fixed or worked around in the kit and reported upstream, with the issue linked in the code.
  - **Every kit component has a headless test** (`ui.NewTester`): in light and dark, reached by the keyboard, found by its accessible label, and with right-to-left text in it.
- **Events:** the services send every live update through one `Publisher` (`internal/app`). The `Publisher` posts each event to the stores on the UI thread through `Window.Update`, which returns without waiting, so the services never wait on the UI. A mailbox keeps the events sent before the window exists and posts them in order once it does.
- **Streaming chat:**
  - Go coalesces tokens into at most one delta per chat every ~16 ms (`agent`). Sending never blocks, so a faster producer would only grow memory and latency.
  - The app applies each delta to the stores as it comes; MyGo draws at most one frame per screen refresh, so there is no frame buffer of its own.
  - A part that is streaming is shown with MyGo's `markdown.Stream` (through `kit.Markdown`), which parses only the text appended since the last frame. A finished part is shown with `markdown.View`.
  - The thread is a virtual list (`kit.List`, MyGo's `ui.List`) that builds only the rows in view and follows the newest message until the user scrolls up.
  - The thread's Markdown views share one selection, so a drag copies across messages.
  - Measured in SPIKE-048 on the SPIKE-022 PC: at 1,000 tokens/s, 59.8 fps with no frame over 33 ms, and a key press reached the screen within 24.1 ms. A 200-message chat showed its first rows in about 14 ms.
- **Right-to-left text:** the SPEC supports right-to-left text, not a mirrored layout (11).
  - The window stays left to right: `kit.Root` lays it out left to right whatever the OS language is, and MyGo's layout mirroring stays off.
  - Each paragraph, input, table cell and quote takes the direction of its first strong character, as `dir="auto"` does (`kit.RightToLeft`), so a Persian line starts on the right, also next to English. Arabic and Persian digits are weak.
  - A Markdown list or table whose direction differs from the text around it is laid out in its own direction: a Persian table's columns run right to left, and a Persian item has its marker on the right. A list that mixes directions takes each item's own.
  - Code blocks stay left to right, with tab stops every 2 columns; other text has tab stops every 4.
  - A quote, in the composer's chip and above a sent message, takes its own direction, with its bar on the start side, so a right-to-left quote keeps its direction (TASK-019).
  - An answer takes the chat column's width, so each paragraph lines up on its own start edge: a right-to-left one on the right, a left-to-right one on the left.
  - The user's own message is shown as typed, not as Markdown. Only bare `jenab://` links in it become links, opening the file as in answers (4.5). A link runs left to right on its own, so it doesn't change the direction of the text around it.
  - **Font:** Geist has no Arabic-script glyphs, so Vazirmatn (OFL) comes right after it. Persian then looks the same on every OS; Latin text stays Geist. The kit embeds Geist, Geist Mono and Vazirmatn as variable TTF files and registers them with MyGo (`kit.RegisterFonts`).
  - The UI itself stays English and left to right. Only the text is handled.
- **Known gap:** MyGo on Windows misplaces or drops some Arabic harakat inside words ([egoist/mygo#1925](https://github.com/egoist/mygo/issues/1925), fixed upstream; TASK-054 moves to the release with the fix).

### 5.9 Pages

A page is what the user opens. It arranges blocks in rows on a 12-column grid.

```yaml
version: 1
id: bitcoin
title: Bitcoin
description: Daily price and the news most likely to move it
filters:
  - { param: from_date, control: date, label: "From", default: "today-90d", required: true }
actions:
  - { label: "Refresh now", run_pipeline: daily_btc }
rows:
  - [ { view: btc_price_chart, span: 8 }, { view: btc_today, span: 4 } ]
  - [ { view: btc_price_table, span: 5 }, { view: btc_news_table, span: 7 } ]
  - [ { card: "Keywords", rows: [ [ { view: keyword_list }, { view: add_keyword } ] ] } ]
```

| Field | Required | Description |
|---|---|---|
| `version`, `id`, `title`, `description` | as in 5.1 | |
| `filters` | no | Page filters (5.2). Each one binds to the parameter of the same name in every block that has it. A block's own filter for that parameter is hidden on the page. A filter shown by a `filter` block is left out of the header |
| `actions` | no | Buttons in the page header, as in 5.6, plus `open_page` and `open_form`. Until Phase 4, `run_pipeline` says "Pipelines can't run yet." With `confirm` the page asks "<pipeline>?" or "<label>?" first, its Yes button named for the action |
| `rows` | yes | A list of rows; each row is a list of 1–4 blocks |

**Blocks:**

| Block | Fields | Notes |
|---|---|---|
| `view` | `view` (a view ID), `span` | Data blocks always point to a saved view, so a view has one definition however many pages use it |
| `heading` | `heading` (text), `span` | A section title |
| `text` | `text` (Markdown), `span` | Static text, rendered like chat Markdown, with no raw HTML |
| `card` | `card` (title), `rows`, `span` | A titled frame around rows of blocks, e.g. a stat and a chart. Its rows follow the same rules, on a 12-column grid inside the card. A card can't contain a card |
| `filter` | `filter` (the `param` of a page filter), `span` | Shows that page filter here, e.g. a search box above a table, instead of in the header |
| `button` | `button` (label), one of `run_pipeline`, `open_page`, `open_form`; `tone`, `confirm`, `span` | The "already running" rule of 5.5 applies. `confirm` and `run_pipeline` work as in the header's `actions` |
| `image` | `image` (a bucket key), `alt`, `span` | Read through the bucket service as the file view reads a picture (4.7) and drawn by the kit, at most 480 px tall. A missing key, a file that is no picture, or one too large to show gives a warning in its place |

- **Page header:** the page's `title`, `description`, filters and `actions` are drawn at the top, so pages don't need a heading block for their title.
- **Writing data** stays with `form` views and row actions; `filter` blocks only set query parameters.

- **Span:** 1–12 columns. The spans of a row add up to at most 12. A block without a span shares what the others leave: [`span: 8`, no span] gives 8 and 4, and when it doesn't divide, the first blocks get one more. If nothing is left for a block without a span, the row fails validation (P3-02).
- **Tables on a page** show at most 15 rows, and at most the rows that fit in 60 % of the page's visible height, but never under 6, then scroll the rest inside the block. The next block shows below a table, and the wheel scrolls the page once the table's rows end (P3-12).
- **Narrow windows:** below about 900 px of window width, rows stack into one column, and the chat becomes a drawer over the page (5.12).
- **No other layout:** no CSS and no positions. Simple shapes are what models write reliably (SPIKE-021).
- **Where pages open:**
  - The right sidebar has four tabs: Pages, Pipelines (6.10), Files and Links. Saved views aren't listed; they are building blocks.
  - Clicking a page opens it in the main area. The chat moves to a side dock, on the right by default.
  - The user can swap the dock to the left, hide it, or close the page to get the full chat back.
  - The agent puts views on a page even when a project needs only one.
- **Layout per chat:** pages belong to the project, and any chat can open any page. Each chat remembers its own layout:
  - Saved: the open page, pipeline or file, its filter values, whether the chat is hidden, the dock side and width, the right-sidebar tab, whether the chat list shows, and when the chat was last used: a project opens at the chat used last that is not archived. They are stored in `chats.ui_state`. This is UI state, not project state, so it isn't in the change log.
  - Switching chats restores that chat's layout.
  - Opening a project opens its last active chat; the first time, that is Mother (8.6). So a page is always shown next to a chat.
  - A new chat starts full width, or with its `default_page` (8.6). The dock side defaults to the project's last choice.
  - The same page can be open in several chats, each with its own filter values.
  - A page changed by another chat refreshes live. A deleted page closes, and the chat goes back to full width; it leaves the back and forward history. A layout naming a page or file that is gone opens the chat full width.
  - A layout is saved 300 ms after its last change, and at once when the window closes or the app quits; a failed save is tried again after 1 s, 5 s and 30 s, then every 30 s (P3-10).
  - Each block loads, refreshes and fails on its own. A page filter re-runs only the blocks that use it. A run that fails as a whole shows its error over the blocks, which keep what they showed, with *Refresh*. A page stops running when its dock closes (P3-09).
  - Every committed save, delete, undo or redo of a view or page sends `project:configs`, with the IDs, kinds, ops and new revisions, in commit order (P3-01).
- **The agent knows the open page:** opening a page or changing its filters adds a notice to the chat (3.1), e.g. `[user opened page bitcoin: from_date = 2026-07-01]`, so questions like "why did this chart drop?" work.
  - The notice is `[user opened page <id>: <param> = <value>, …]`, or `[user changed the filters of page <id>: …]`, with the values the page bound after its first run (the known values if that run fails).
  - Values are cleaned: `[` and `]` become `(` and `)`, control and format characters (Unicode Cf: bidi controls, zero-width spaces, tag characters) are removed, ZWNJ and ZWJ kept, each value is cut at 100 characters, and a notice carries at most 10 filters and 600 characters.
  - Only the latest notice per chat waits for the next request; sending a message sends it first. Closing the page or archiving the chat before then drops it, and an archived chat gets none. Reopening a page with the same values, a `default_page`, a restored layout and `open_page` add no notice (P3-10).
  - A value picked from options that a query takes from a table with data from outside counts as saved rows for the turn that first reads the notice (8.8). A typed value, one of a fixed list and the filter's default don't. Go looks this up when the notice goes out, for at most 2 s; what it can't tell counts (TASK-093).
- **`open_page(id, filters)`:** the agent can open a page in its own chat, e.g. after building or changing it (8.1). It shows as a chip with *Open*, which docks the page.
  - It docks at once only when the agent's chat is the one shown (still, when the notice arrives), the call is from a turn the user started in that chat with a message or *Retry* (not a subagent or a turn the app starts), the turn has read no outside data (8.8; rows and filter values from a marked table don't count here, a `search_history` call does), it is the turn's first, and no file the user opened is docked there. Otherwise nothing moves. The result tells the agent which happened; it can be a frame stale, and the chip then docks the page (P3-10).
  - Each filter value is one scalar that fits the filter's control: a `date` takes `YYYY-MM-DD` or a relative date, a `number` a JSON number, a `checkbox` true or false. The values are at most 4 KiB in all (P3-03).

### 5.10 Block registry and `stat`

**Block registry:**
- Each block type is one unit: a component in Go, in `internal/native/pages`, built from the kit (5.8), which `pages.Register` puts in the unit's `Component` slot; a JSON Schema; and a Go validator. A type with no component shows a warning in its place.
  - Data blocks (saved views): `table`, `chart`, `stat`, `form`. A table's row actions reach the screen as `viewrun.Table.Actions` (label, bulk, delete), in the view's order.
  - Page blocks: `heading`, `text`, `card`, `filter`, `button`, `image`.
- The page screen looks the type up in a registry. A new block type is added by registering one unit, with no change to pages.
  - The registry is `internal/view` (P3-02). A page-block type can't be named `span`, `rows` or another block's field, and a block's fields can't be block types.
- A block's component is built from the kit like any other, with a headless test, and it takes its colours from the tokens and tones (5.11).
- More types are expected later, e.g. kanban, tabs and lists. Each one uses tones (5.11), not colours.

**`stat`** shows one number:

| Field | Required | Description |
|---|---|---|
| `value` | yes | `{ field, format, format_options }` (5.3 formats) |
| `change` | no | `{ field, format }`, e.g. the change against yesterday, shown green or red |
| `caption` | no | Short text under the number |

- The query must return exactly one row. Any other result shows an error on the block.
- A NULL, NaN or infinite value shows as a dash.
- The change is signed, and muted at zero. With no format it is a number; a change that is no number has no arrow (P3-07).
- `ORDER BY` and `LIMIT` are allowed in a `stat` query, unlike in table queries. Example: `SELECT price, price / LAG(price) OVER (ORDER BY date) - 1 AS change FROM btc_prices ORDER BY date DESC LIMIT 1`.

### 5.11 Theme

- **Setting:** Light, Dark or System (the default, following the OS). Set in *Settings → Appearance* and stored in `config.yaml` (`ui.theme`).
- **How it works:**
  - The kit holds the tokens: `kit.Light` and `kit.Dark` (`internal/native/kit/theme.go`), the colours shadcn/ui names in the mockups' `index.css` (background, foreground, card, primary, muted, accent, destructive, border, input, ring and the sidebar's), with the tones below. `kit.Theme` maps them to MyGo's theme, and `kit.Root` sets it on every frame for the window's appearance.
  - The setting goes to MyGo as the theme source (`kit.SetThemeSource`): light, dark, or System, which follows the OS. A change, or an OS change with System, applies at the next frame.
  - Blocks, charts, code highlighting and the chat all take their colours from the tokens through the kit; screens never name a colour.
  - The theme source is set from the saved setting before the window opens, so the first frame is drawn in the theme.
- **Tones:** configs never contain colours or CSS. They can only name a tone: `neutral`, `blue`, `green`, `amber`, `red` or `purple`.
  - Each tone has a light and a dark value, and text in each tone meets WCAG AA contrast (4.5:1) in both themes. In the kit, a tone is a text colour and a soft fill (`kit.ToneColors`). The kit's `contrast_test.go` checks its text colours against that threshold, in light and dark.
  - Validation rejects anything else, such as hex colours.
  - So every page the agent builds looks right in both themes.
- **Charts:** series take the tones in a fixed order: blue, green, amber, red, purple, then neutral. After the sixth, the order repeats, faded toward the background. Changes (`stat.change`) are green or red.
- **Later:** accent colours, custom themes, high contrast.

### 5.12 App shell

Agreed in the Gate-2 low-fidelity review (screens 01, 02, 08 and 11).

The frame is `internal/native/shell`, built from the kit's frame pieces (5.8):
- **Kit pieces:** `kit.Root` (the window, left to right), `kit.Rail` (56 px, on the start edge) with `kit.RailTile` (a bar on the start edge marks the open one), `kit.SidePanel` (the chat list, 256 px), `kit.Bar` (a screen's top bar, one line as high as the window's buttons, 32 px on Windows 11, or 40 px where the system keeps its title bar; its empty parts move the window), `kit.BarIconButton` (a bar's 28 px icon button), `kit.PanelHead` (a side panel's part of that bar), `kit.ControlsRoom` (the room left for the window's buttons), `kit.BarToggle` and `kit.BarGroup` (the right sidebar's tab icons), `kit.PanelTitle` (the right sidebar's small title), `kit.Main` (the main area, a landmark for assistive technology), `kit.List` (virtual lists), `kit.Dialog` and `kit.Toasts`. The rail and the side panel take the sidebar tokens (5.11).
- **What it has now** (SPIKE-048, TASK-056): the rail (projects, *New project*, *Waiting*, Settings, and the project's chats while the chat list is hidden), the chat list, the main area with the chat, a file in the main area with the chat in the dock (`kit.Split`), the right sidebar with the Files tab (`kit.Tree`) and the Links tab (P3-11: each link's title, host, note, tags, who saved it and when; search; a row menu with *Open*, *Copy link*, *Edit* and *Delete*; an add and edit dialog), and the bottom bar with work, provider pauses and memory. While the developer tools are on, the rail has *Developer tools*, which opens the turn inspector and *Runtime* (8.4, TASK-058). Settings came with TASK-055, and project settings uses its frame (`kit.SettingsLayout`, TASK-062). Below 900 px (TASK-062, `shell/narrow.go`): the rail and the chat list open as an overlay from ☰ on the start edge, the right sidebar from its tab icons on the end edge (`kit.Sheet`), a docked chat opens as a 448 px drawer over the file from *Chat*, a page without a chat gets a header with ☰, the settings list narrows to 176 px, and the bottom bar is hidden. The bottom bar's commands, pipelines and context use come with the screens they belong to.
- **Title bar** (TASK-063, `kit/titlebar.go`, `shell/titlebar.go`): on Windows the window has no system title bar. The top row of each column lines up as one bar in its place, one line as high as Windows' buttons (32 px on Windows 11), with a rule under it: the chat list's head with the project's name and menu, the chat's or the file's header, and the right sidebar's head. The bar's buttons are 28 px and centered with Windows' buttons. The project's folder is the name's tooltip, and a long chat or file title is cut, with all of it as its tooltip. What a chat does and when it was last active show on its row in the chat list, not in the bar. The rail's top is an empty strip as high as the bar, which moves the window too. Windows' own minimize, maximize and close buttons stay at the top end corner, with snap layouts, and take the app's light or dark theme. The bar keeps clear of them. Its empty parts move the window, and a double-click maximizes it. Settings, project settings, the developer tools and pages without a chat have the same bar. macOS and Linux keep the system's title bar until TASK-060.
  - **The right sidebar's tabs** are four icons at the end of the bar, just before the window's buttons: *Pages*, *Pipelines*, *Files* and *Links*, each a toggle button with a tooltip and that name. A click opens the sidebar on that tab. A click on the open tab's icon hides the sidebar, and the open tab's icon shows pressed. The icons sit in the right sidebar's head while it shows, and at the end of the chat's or the file's header while it is hidden, in the same place. The sidebar has a small title naming its tab in place of a tab row; *Files* has none, since its path bar starts with *Files*. A `jenab://` link opens *Files* and shows the sidebar. Below 900 px the icons open the right overlay on their tab. Whether the sidebar is hidden is kept for the session, not saved.
- **Not yet:** the dot on the chat button for new activity, and the chat row's ⋯ always shown below 900 px. An overlay gives the focus to its first control as it opens, as MyGo's dialogs do. MyGo names the dock's divider "Divider" for assistive technology, and the kit can't rename it in v0.11.1.
- **Project screens** (TASK-057, `internal/native/projects`): the welcome page, *New project*, project settings (the folder warning, the approval level, private-network exceptions, *Export*), the project and chat exports, the chat menu in the header and on each chat row, the project menu on the chat list's title, and the chats in the rail while the list is hidden. Storage isn't on project settings yet; the workspace folder is (P4-13).
- **Closing the window hides it,** and the app keeps running for the chats still working. A tray icon shows the window again and has *Quit Jenab*, the one way to quit; the rail has no quit button. A second launch shows the running window. The window's size and place are saved and come back at the next start.

- **Layout:** from the start edge: the rail, the left sidebar (this project's chats), the main area (a chat, or a page or pipeline with the chat in the dock, 5.9), and the right sidebar (Pages, Pipelines, Files, Links), which its tab icons in the title bar open and hide. The bottom bar runs under all of them.
- **Rail:** always shown, 56 px wide. It holds what belongs to the whole app:
  - At the top, one tile per project with its initial, then *New project*. A bar on the start edge marks the open project. Switching is one click.
  - *Search*, and *Waiting*: the approvals and questions from every project (8.8), with a count. Clicking one opens its chat.
  - At the bottom, the schedules (which keep running in the tray) and Settings. The schedules item counts flagged pipelines; its menu lists the runs in progress, the next runs across projects, flagged pipelines, and *Pause all* / *Resume all* (6.2, P4-11).
- **Left sidebar:** the project's name, a menu with *Project settings*, then *New chat* and the chat list with Mother pinned at the top (8.6). Each chat row has a ⋯ menu, shown on hover or focus in place of its status badge, with *Export chat…* (2.3).
- **Reply** (TASK-019): selecting text inside one message shows *Reply*; a user message has *Reply* on hover or focus, and the last answer in its footer, for the whole message. It puts a quote chip above the composer's input, which X or Escape removes; one quote per message. The chip is kept per chat and comes back if the send fails. Clicking a sent quote scrolls to its source, loading older turns if needed, and marks it.
- **Chat header:** a ⋯ chat menu after *Notes* (3.4), with *Export chat…*: a dialog picks Markdown or JSON, then the save dialog picks the file (2.3).
- **Page open:** while a page or pipeline is open, the left sidebar hides and its chats move into the rail, below a divider: one tile per chat, then *New chat*. The user can show the sidebar again; the choice is saved in `chats.ui_state`.
  - A chat's tile shows its initials; Mother's tile is filled with its gradient (8.6).
  - A bar on the start edge marks the open chat, a spinner means working, and an amber dot means waiting. Every tile has a tooltip with the title and status.
- **Bottom bar:** about 24 px high. It shows only what changes and what the user can act on. Clicking an item opens it.
  - Start side: this project's work ("2 working · 1 waiting", opens the chat), its commands ("1 command running" or "Waiting for memory", a list with *Stop*, 8.5), and its pipelines (the running one with its time, or the next scheduled run; opens the Pipelines tab).
  - End side: how full the open chat's context is, e.g. `41% of context` (3.1), while the model shows in the composer's chip (3.9); memory, e.g. `Memory 5.4 GB free`, amber below 1 GB and red below the 500 MB hard stop. It is what the OS can still hand out, so on Windows it counts the page file too; the tooltip gives the RAM and the page file. No total is shown, since on Windows it would read as the RAM size; and provider problems while they last, e.g. "Z.ai rate-limited, retry in 30 s" (3.8).
  - Memory is the same free-memory reading as 8.5, read about every 2 s while the window is visible. There is no CPU reading: nothing in the app acts on it.
- **No tabs:** the main area shows one chat, with its page if one is open. Each chat keeps its own layout (5.9), and the agent is told which page is open, so tabs would add a second, competing idea of what is open. Every page or file the user opens or closes next to the chat shown is a step for *Alt+←*/*Alt+→*; docks made by the agent, a `default_page` or a restore are not (P3-10).
  - *Ctrl+Tab* goes to the last chat used, with its page; pressing *Tab* again while holding *Ctrl* goes further back.
  - *Alt+←* and *Alt+→* (*⌘[* and *⌘]* on macOS) go back and forward through the chats and pages opened.
  - Two pages side by side is a later option (a split view, R-122).
- **Dock:** one dock for everything opened in the main area: files now, pages and pipelines later (5.9). The dock can be resized. It starts at about a third of the main area, is at least 320 px wide, and its width is saved with the dock side, per chat (5.9). While something is docked, the chat list moves to the rail until the user shows it.
- **Files tab:** one folder of the bucket at a time, with a path bar back to the top. A folder opens in place; a long one loads 100 entries at a time as the list scrolls. `cache/` isn't listed with the user's folders: it is last, as *App cache* (fetched pages and long tool results, 4.4). Rows show a file's original name or page title from its metadata, in any script, under its key.
  - A file opens in the main area with the chat in the dock. Text and Markdown show as in the chat, and images, audio and video play; other types show their name, type and size. Below, its versions (4.3): size, who and when. Old versions are listed, not opened.
  - Each file has *Copy link*, *Open with the system app* (4.7) when its type allows, and *Delete*. A delete is a change by `user` and can be undone from its notice while the change is in the undo window (2.6, 4.4).
- **Settings:** a full view in the main area, like the project settings: a page list on the left, *Back to chats*, and one scrolling page. *General* ends with *About*: the version, the commit, the Go version and the OS, with a copy button (2.8). Under the pages, a group with the open project's name (the project of the chat used last) has *Project settings*. *Memory* is user memory: it says it is for every project, and links to the open project's memory (3.3).
- **Project settings:** one scrolling page, titled with the project's name, with the cloud-sync warning (2.1) when it applies, the workspace folder (8.5), storage ("Kept for undo" with *Free now*, the cache and lifecycle rules, 4.4), the approval level (8.8), allowed hosts and private-network exceptions (6.7), and *Export* (2.1).
  - **Private-network exceptions** (TASK-036): the hosts whose requests may reach this computer or the local network without asking, each with *Remove*, and a field to add one ("A name or an address, without http://, a path or a port"). A card's *Allow in this project* adds to it. One line says what it allows.
- **Window size:** at least 640 × 480 px.
- **Narrow windows:** below about 900 px, page rows stack (5.9), the rail and both sidebars open as overlays from ☰, the chat opens as a drawer over the page, and the bottom bar is hidden. A dot on the chat button shows new activity.

---

## 6. Pipelines

### 6.1 Top-level fields

| Field | Required | Description |
|---|---|---|
| `version` | yes | Always `1` |
| `id` | yes | Unique pipeline ID |
| `description` | no | What the pipeline does |
| `trigger` | yes | `{ schedule, timezone, catch_up }` and/or `manual: true` |
| `inputs` | no | Named inputs with type and default, e.g. `{ coin: { type: string, default: BTC } }`; types: `string`, `number`, `boolean`, `date`. A `date` default uses the filters' forms (an ISO date, `today`, `today-7d`, `start_of_month`). A button or an action can run only a pipeline whose inputs all have defaults; a form gives the rest, one field per input (P4-02) |
| `steps` | yes | Ordered list of steps (6.3) |
| `on_error` | no | `stop` (default) or `continue` |
| `timeout` | no | Whole-run limit, default `5m`, counted from when the run leaves the queue; the queue's wait is bounded by the same duration |

`timezone` is an IANA name, defaulting to the user's local time zone. Date helpers in expressions use it (6.4).

### 6.2 Runs and triggers

- `schedule` is a 5-field cron expression, evaluated in `timezone` (SPIKE-014):
  - **Syntax:**
    - Allowed: numbers, ranges, lists, steps on `*` or a range, three-letter month and day names, `7` as Sunday, and `@yearly`/`@annually`/`@monthly`/`@weekly`/`@daily`/`@midnight`/`@hourly`.
    - Rejected: 6 or 7 fields, `L`, `W`, `#`, `?`, `H`, backwards ranges, `@reboot`, `@every`, `TZ=` prefixes.
    - An expression with no run in the next 9 years is rejected.
    - A step longer than what it steps over is rejected, since it matches only its start: write `0` for `*/60`. Uneven steps such as `*/45` pass, as in cron.
    - The 5 fields are separated by one plain space each; tabs, other spaces, two spaces in a row and spaces around the expression are rejected (P4-10).
  - **Day matching** is classic cron: if day-of-month and day-of-week are both restricted, either one matches. A day field starting with `*` makes it AND.
  - **DST:**
    - A fixed-time job whose time is skipped runs once, at the first minute after the gap.
    - A fixed-time job whose time repeats runs only the first time.
    - Jobs with `*` in minute or hour follow the real clock.
  - **Time zones:** the app embeds `time/tzdata`, so zones work on machines without Go. A pipeline without `timezone` uses the computer's time zone as read when the pipeline is registered; a change of the computer's zone applies after a restart or the next save.
  - **Told to the agent** (TASK-099): the results of `save_pipeline` and `dry_run` say when the pipeline runs next: date and time in the schedule's zone, the zone, and whether the pipeline names it or it is the computer's. The time is the scheduler's own calculation and never a past one. A paused schedule, *Pause all* and a pipeline without a schedule say that instead. After a denied approval for websites from data, and when the scheduler couldn't start, the line is left out.
  - Jenab finds the next run with its own search over the checked fields (day by day, then the first matching hour and minute), so the check and the search can't disagree about an expression (P4-10).
- **Wall-clock check** (SPIKE-004):
  - The scheduler compares the wall clock with the job times every minute. Job times are never long timers, since those don't follow clock changes.
  - On Windows the minute check fires within 1.5 s of waking. The process does not run during Modern Standby.
  - It also checks on resume events from `PowerRegisterSuspendResumeNotification`, which arrive on Modern Standby too.
  - Suspend and resume times are logged, so a late run can show when the laptop was asleep.
  - Without sleep events (another OS, a missed event), two checks more than 2.5 minutes apart are logged as a gap and handled the same way.
  - **Clock set back:** treated as DST. A fixed-time job doesn't run its times again; a `*` job follows the clock when it went back an hour or more, and never repeats a time for a smaller correction (P4-10).
- **Catch-up:** `catch_up: once` (default) means that if one or more scheduled times were missed in the last 24 hours (app closed, laptop asleep), the pipeline runs once as soon as possible, with trigger `catch_up`. With `catch_up: skip`, missed times are recorded as `skipped`.
  - A time is missed when the check finds it more than 2 minutes late.
  - Missed times count from the pipeline's last scheduled or catch-up run or its last change (a save, pause or resume), whichever is later, and only those of the last 24 hours.
  - With `catch_up: skip`, each missed time is a skipped run stamped with that time and saying why, at most 24 per check (the oldest says how many earlier ones it stands for); a time that is on time still runs (P4-10).
- **One run per pipeline at a time.** A scheduled or catch-up run that starts while the previous one is still running is recorded as `skipped`. A manual or form-triggered run is rejected with a message and not queued. A run waiting in the queue counts as the pipeline's run. Different pipelines in the same project can run in parallel; only their writes are serialized (section 7).
- When `max_parallel_runs` is reached, runs wait in a FIFO queue. A run that waits longer than its pipeline timeout is recorded as `skipped`.
- Run status: `success`, `failed`, `partial` (some steps failed with `continue_on_error` or `on_error: continue`), `skipped`, `interrupted` (the app stopped or the project closed during the run, 2.7). *Stop* ends a running run `failed` ("stopped by the user") and a queued one `skipped`. A stop, timeout or shutdown that comes after the last step finished doesn't change the run's status.
- **A scheduled run that can't start** (its inputs don't resolve, its pipeline doesn't load) is recorded as `failed` with the reason: the first time, at the failure that flags the pipeline, then at most once an hour while the same failure repeats, with how many times it failed in between (P4-10, P4-11).
- **Failure notifications:** when a scheduled or catch-up run ends `failed` or `partial`, the app shows a desktop notification and adds an entry to `_jenab_notifications`. After three failures in a row, the pipeline is flagged in the sidebar and the project card; its schedule keeps running.
  - A failed run's notice whose error can quote outside data counts as saved rows for the turn that first reads it (8.8, TASK-093).
  - **The streak** is read from the run log, newest first: a `failed` or `partial` scheduled or catch-up run counts 1 (a failed-before-start row counts the failures it stands for); a success from any trigger ends it; manual and form failures, skipped and interrupted runs are passed over. Nothing is stored, so the flag survives restarts. A success after a flag clears it and is told, from any trigger (P4-11).
  - **Repeats are throttled:** the first failure of a streak, the one that flags, and a different failure are told at once; the same failure at most once an hour, saying how many times it happened since. "The same failure" compares the state, the failing steps and the error with times, durations, IDs and addresses masked; plain numbers such as status codes stay. It is a best-effort comparison (P4-11 report). The runs in between only update the counts.
  - **Pause all** (5.12) stops every scheduled and catch-up run in the app until resumed; manual runs still work. It is kept in `config.yaml` (`scheduler.paused`, `scheduler.resumed_at`), and a resume counts from now, so the pause isn't caught up, also after a restart (P4-11). If the app starts and `scheduler.paused` can't be read, every schedule is paused and Settings says why; *Resume all* writes a clean line. While the app runs, a line that is taken out by hand or can't be read resumes nothing (2.1, TASK-102).

### 6.3 Step fields

| Field | Required | Description |
|---|---|---|
| `id` | yes | Unique within the pipeline: ASCII letters, digits and `_`, starting with a letter or `_`, but not `__`, which expressions can't name |
| `use` | yes | Step name from the catalog, e.g. `http.get` |
| `with` | depends | Inputs for the step, checked against its input schema |
| `if` | no | Expression; the step is skipped when false |
| `for_each` | no | Expression returning a list; the step runs once per item, available as `item`. Its output is `each` and `count`. The first item that fails fails the step, and the items after it don't run; the output keeps `each` and `count` for the items before it |
| `retry` | no | `{ max: 3, backoff: 10s }`: `max` retries after the first try; the wait starts at `backoff` (default 10 s) and doubles, capped at 1 h. Errors a retry can't fix (an expression error, `schema_changed`, a bad input) aren't retried |
| `timeout` | no | Per-step limit, default `60s`, for each try and each `for_each` item. A step that doesn't stop soon after its timeout or a stop is given up on after a short grace, and nothing it writes afterwards is kept |
| `continue_on_error` | no | Default `false` |

Steps run in order. (`depends_on` for parallel branches is planned for a later version.)

**`for_each`** (SPIKE-021; misuse was the most common error the models made):
- Use it only to run a step once per element of a real list, such as one price request per coin. A step that already takes a list, such as `llm.select`, `transform.map` or `db.insert_many`, doesn't need it.
- `item` is available only in:
  - the `with` and `if` of a step that has `for_each`
  - `transform.map` fields and `transform.filter` conditions
- In any other place, `item` is a validation error.
- The step's output is `each`, a list of `{ item, ...outputs }` in item order, plus `count`. Later steps read it as `steps.<id>.each`, e.g. `steps.pages.each[0].text`. They never use `item` for it.
- To turn `each` into rows, use `transform.map` over `steps.<id>.each`. To merge lists made per item, use `flatten` (6.4).
- `if` is checked once per item, before the step runs for that item. A skipped item has no entry in `each`.
- The outputs kept are bounded to about 100 MB. Past it the step fails and keeps the items before (P4-06).

### 6.4 Expressions

Expressions are written as `${{ ... }}` and evaluated with a sandboxed expression engine (`expr-lang/expr`).

- If a value is **only** an expression, the result keeps its type (list, object, number).
- If an expression is **inside** a string, the result is converted to text. `$${{` writes a literal `${{`; to write a `$` just before an expression, write it as one: `${{ "$" }}${{ x }}` (P4-01).
- `{{ … }}` without the `$` is text to a template, and most often a slip. Saving or validating a pipeline with one in a step's `if`, `for_each` or `with` is an error that says what to write; `${{ '{{' }}` writes a literal `{{`. A pipeline saved before this rule keeps running as it is (TASK-094).
- Referencing a missing field is an error that names the fields that are there: at most 12, sorted, each shown whole or only counted, as they are data from outside. Use `??` only for a field that may be absent: `${{ item.note ?? '' }}`. After such an error, `dry_run` and `run_status` ask the agent to tell the user which field it used instead of the one they named (TASK-099).
- A field that takes a value or an expression (`if`, `for_each`, `count`, `limit`, `fail_on_status` and the like) takes one `${{ … }}` and nothing else, so it never turns into text (P4-02).

Available in expressions:

| Name | Meaning |
|---|---|
| `steps.<id>.<output>` | Output of an earlier step |
| `inputs.<name>` | Pipeline input |
| `item` | Current item inside `for_each` and per-item expressions |
| `today()` | Current date as `YYYY-MM-DD` in the pipeline's timezone |
| `now()` | Current time as RFC 3339 in UTC |
| `date(s)`, `format_date(d, layout)`, `add_days(d, n)` | Date helpers. `date(s)` takes a date (`2026-09-27`) or an RFC 3339 time, read in the pipeline's time zone. Dates are calendar days, so `add_days` never skips or repeats a day. `format_date` uses `YYYY`, `YY`, `MMMM`, `MMM`, `MM`, `DD`, `dddd`, `ddd`, `HH`, `mm` and `ss`; a date's time is `00:00` |
| `map`, `filter`, `all`, `any`, `len`, `lower`, `upper`, `trim`, `split`, `join`, `round`, `int`, `float`, `string`, `flatten` | Allowed functions; other `expr` builtins are disabled. `flatten(list)` joins a list of lists into one list, one level deep |

References may only point to **earlier** steps.

Per-item expressions (`transform.map` fields and `transform.filter` conditions) are not evaluated when the step starts. The step evaluates them once for each item, with `item` set to that item.

**Sandbox rules** (SPIKE-005):
- **Syntax:**
  - Allowed: literals, field and index access (a negative index counts from the end), arithmetic, comparisons, `and`/`or`/`not`, `in`, `contains`/`startsWith`/`endsWith`, `??`, `? :`, `if/else`, list and map literals, and pipes (`x | upper()`).
  - Rejected when the pipeline is saved: `let`, `matches`, `..`, `$env`, method calls, names starting with `__`, slicing (`a[1:3]`), unary `+`, `?.`, a bare `steps` or `inputs` (they need a name after them, so the reference check sees every read), and a function's name without a call.
- **Strict fields:** a missing field or list index is an error, except in a default chain. In `a ?? b ?? c`, the reads `a` and `b` give `null` when something on their path is missing or null, and only the last default is strict. `??` covers field and index reads only: `len(steps.a.missing) ?? 0` is an error, and so is reading a field of a number or of text. The engine alone returns `nil`, so Jenab rewrites every field access into a strict lookup.
- **Limits per evaluation:**
  - source at most 4 KB
  - at most 500 syntax nodes
  - list functions may not nest inside a predicate (`filter(a, any(b, …))` is rejected), so cost stays linear in the list size
  - each text built at most 1 MB, and at most 8 MB of text built in all, counted across `+`, the text functions and text written into a string; text passed on unchanged doesn't count
  - comparison work at most 10 million units (an item compared by `in`, `==` or `!=`, or 64 bytes of text compared), so a comparison inside a predicate can't cost the square of a list
  - `split` and `flatten` make at most a million list elements
  - the result must be a finite number (no `Inf` or `NaN`)
  - An evaluation is one value with all its expressions, or one item of a per-item field.
- **Timeouts:** expressions evaluated at step start get a 1 s watchdog. Per-item expressions run inside the step timeout. The engine cannot be cancelled, so these timeouts only stop waiting; the limits above bound the actual cost, and an evaluation nobody waits for stops at its next read of a value.
- **Environment:** only JSON-like values (objects, lists, text, numbers, booleans, null), never Go values with methods.
- **Numbers:**
  - Whole numbers are integers, also when they come as a float (from JSON, `10 / 2` or `round(2.5)`), up to 2^53, so `%` works and SQLite stores them as `INTEGER`.
  - Integer `+`, `-` and `*` report overflow. `/` gives a float, and dividing by zero is an error, as is a float too large to hold, so a result is always finite.
  - An integer and a float compare by their exact values. `-0` is written `0`.
- **Map literal as a predicate body:** it needs parentheses: `map(list, ({symbol: .id, value: .price}))`.
- **Engine upgrades:** the sandbox depends on the engine's syntax tree types, so the SPIKE-005 cases run in CI.

### 6.5 Step catalog v1

**Network**

| Step | Inputs | Outputs |
|---|---|---|
| `http.get` | `url`, `query`, `headers`, `fail_on_status` (default `true`: a non-2xx status fails the step). The time limit is the step `timeout` (6.3) | `status`, `headers`, `body`, `json` |
| `api.get` | `connection`, `path`, `query`, `headers` (the connection adds the key), `fail_on_status`, as in `http.get` (6.9) | as `http.get` |
| `http.download` | `url` (or `connection` and `path`), `key`, `headers`, `max_size` (default 50 MB) | `key`, `size`, `mime` |
| `web.search` | `query`, `limit`, `freshness` (`day` / `week` / `month` / `any`), `source` (`web` / `news` / `wikipedia` / `hn`, default `web`) | `results[]` — `{ title, url, snippet, published }` |
| `feed.read` | `urls` (RSS or Atom feeds), `match` (optional keywords: keeps items whose title or summary contains one, ignoring case; an empty list keeps all), `since` (default `7d`), `limit` (default 50) | `items[]` — `{ title, url, summary, published, feed }`, newest first |
| `html.extract` | `url` or `html`, `mode` (`readable` / `selector`), `selector` | `title`, `text` (Markdown in `readable` mode), `links[]`, `status`. `readable` follows 3.7; an invalid `selector` is a validation error (CSS parsed with cascadia) |

`http.download` saves the response into the bucket under `key` (which may contain expressions, e.g. `images/btc/${{ today() }}.png`).

**Details of the network steps** (P4-06):
- **`http.get`:** `headers` has lower-case names and leaves out `Set-Cookie`. A body that isn't text gives `body` and `json` null.
- **`http.download`:** the type is read from the file's bytes, never taken from the server, and must be in `downloads.allowed_mime` of `config.yaml`, a list of types or `type/*`. The default is PNG, JPEG, GIF, WebP, BMP, ICO, PDF, plain text, CSV, TSV, Markdown, XML, JSON, ZIP and DOCX; HTML, SVG, programs and unknown types are refused. `max_size` is 100 MB at most. A file identical to the key's current version adds no version.
- **`html.extract`:** `status` is `ok`, `needs_javascript` (readable mode) or `no_match` (selector mode).
- **`feed.read`:** at most 50 feeds. A feed that fails fails the step. `since` takes `h`, `d`, `w` (up to 3660), `m` (months) and `y` (years, up to 9999).

**Search sources** (SPIKE-020). Jenab never scrapes search result pages. There is no keyless general web search: none that is allowed worked.
- **`web`:** the search provider set up by the user.
  - Tavily with the user's key; it has a free monthly tier.
  - Or the URL of a SearXNG instance the user runs.
  - **Later:** Brave. Its terms limit storing results, which matters when a pipeline saves them, so the settings page will say so.
  - **A provider is optional, never required or asked for** (decided 2026-12-19). Most users have no search key, so nothing waits on one and no card asks for one.
    - Without a provider, `web` isn't offered: it isn't in `web_search`'s `source` list, and the tool's description names only the keyless sources, with no word about providers or keys. So the model doesn't try it or ask the user for a key.
    - A call that names `web` anyway gets the sources that work, as an ordinary tool error, never a request to set up a key.
    - **General web search without a key** goes through the user's own browser, with desktop control (8.10), when its Settings switch is on. The agent asks for a browser window, opens a search page there and reads the results, as the user would, while the user watches. It stops at a CAPTCHA or a consent wall. With the switch off, the agent uses the keyless sources, feeds and `fetch_page` on sites it knows.
    - Pipelines run unattended and can't use a browser. A `web.search` with `source: web` fails validation when no provider is set up, and the `pipelines` skill steers trackers to feeds and keyless sources (P4-09).
    - *Settings → Search* stays, for users who have a key. It is closed by default. Saving a provider runs one test search first; Tavily's key goes to the keychain as `jenab:provider:search/tavily`, and `config.yaml` keeps only `search: { provider, url }`. A SearXNG URL that holds an `@` is refused, since it may carry a password.
    - The form of `web_search` follows only whether a provider is set up, the same for every model. A change applies at the next turn, with a cut, as a switch does (3.6, 8.10).
- **Keyless sources:**

  | `source` | Service | Notes |
  |---|---|---|
  | `news` | GDELT DOC 2.0 | **Later**, not in v1 (Gate 1, R-66). Best effort: only 12 of 44 attempts got through in the test. 60 s timeout, 30 s TLS handshake timeout, backoff on 429, results cached for a day. Queried in English with `sourcelang:`; words shorter than 3 characters are dropped |
  | `wikipedia` | MediaWiki search | The wiki is `lang`, or picked from the query's script and letters (`fa.`, `de.`, …; else `en.`). Its host is built only from a fixed list of language codes, never from the model's text. No publication dates, so `freshness` is ignored with a warning |
  | `hn` | Hacker News (Algolia) | Uses `search_by_date` |

- **Rules for every source:**
  - Every request sends a User-Agent with the app name, version and project URL (Wikimedia requires contact info).
  - The tool descriptions ask for 2–4 keywords with no filler words: HN matches every word, and GDELT rejects short ones.
- **Feeds** (`feed.read`) are the most reliable keyless source for trackers: all items are dated and fresh. The user picks the feeds, and their hosts need approval like any literal host (6.7). Jenab ships no publisher content.
  - RSS 2.0, RSS 1.0 and Atom, up to 5 MB. The charset comes from the byte-order mark, then the `Content-Type`, then the XML declaration. Sloppy feeds are read where possible: unescaped HTML, control characters and unknown entities don't fail a feed.
  - Items without a readable date are kept, after the dated ones. At most the first 5,000 items of a feed are read; the result says when there were more.
- **Links from outside** (search results and feed items) are http or https only, without a user name, and in plain ASCII: a host in another script is shown as punycode, the form host approval uses, and other characters are percent-encoded.

**Transform (no LLM, no network)**

| Step | Inputs | Outputs |
|---|---|---|
| `json.extract` | `input`, `path` (JSONPath without filters; filter with `transform.filter`) | `value` |
| `transform.map` | `items`, `fields` (map of name → expression using `item`) | `items[]` |
| `transform.filter` | `items`, `condition` (expression using `item`) | `items[]` |

**Database**

| Step | Inputs | Outputs |
|---|---|---|
| `db.query` | `sql`, `params` | `rows[]`, `count` |
| `db.insert` | `table`, `row`, `on_conflict` (`error` / `skip` / `update`), `conflict_key` | `inserted`, `updated`, `skipped`, `id` |
| `db.insert_many` | `table`, `rows`, `on_conflict`, `conflict_key` | `inserted`, `updated`, `skipped`, `duplicates`, `duplicates_truncated` |
| `db.update` | `table`, `set`, `where`, `params` | `updated` |

- `on_conflict` has the same values and rules as the `insert` tool (8.1, TASK-088), so a model learns one set: `error` (the default), `skip` or `update`. They match on the table's match columns (2.2) when it has them, else on `conflict_key`, which defaults to the table's unique columns, then its primary key, as the `insert` tool does. Giving `conflict_key` for a table with match columns is a validation error. `skip` or `update` needs match columns, a primary key or a unique index to match on; `conflict_key` with `error` is ignored, with a warning. `update` sets only the columns given in the row; other columns are untouched (P4-04).
- `duplicates` lists the possible duplicates, as `insert` does; they are added, and the run log shows them. It lists at most 20 per 500 rows; `duplicates_truncated` says there were more.
- `db.insert_many` writes in chunks of 500, each its own transaction and change-log entry with `run:<id>`. If a failure a retry may fix stops the step between chunks, the retry goes on after the rows already written (rows are matched by value, so rows built from per-try values such as the time start again). A row that is already there with `on_conflict: error` fails the step without a retry.
- `db.update` updates each matching row once, in chunks a stop can end between; the step reports how many were updated.
- There is no `replace`. SQLite's `REPLACE` deletes and re-inserts the row, which clears columns not given and can trigger foreign-key delete actions.
- `db.query` is read-only. `db.update` requires a non-empty `where`: one SQL condition whose brackets balance, with no `;`, checked by preparing the real `UPDATE` without running it. Its `set` can't change the primary key. Schema changes are **not** possible from pipelines; they go through the schema agent.

**LLM**

| Step | Inputs | Outputs |
|---|---|---|
| `llm.select` | `items`, `instruction`, `count`, `add` (fields the LLM adds per item, e.g. `{ reason: string }`), `model`, `max_input_tokens` (default 20,000) | `items[]`, `indexes[]` |
| `llm.extract` | `input`, `instruction`, `output` (field schema), `model`, `max_input_tokens` (default 20,000; an input past it fails the step before the call) | `data`: every field of `output`, null when the input doesn't give it |

- `llm.select` asks the LLM only for the indexes of the chosen items and the `add` fields. The runtime returns the **original** items with the added fields, in ranked order, so the LLM cannot change URLs or titles. If there are fewer items than `count`, all are returned, ranked. The model picks exactly `count` items (all of them when there are fewer), each at most once. `add` is only for items that are objects, and can't name a field the items have, or `index`. `max_input_tokens` counts the whole request (4 ASCII characters a token, one token for any other character); an item that doesn't fit is left out and the next ones are still tried, and the step's preview starts with a warning naming how many were left out. With none sent, the step fails and says why.
- Items and inputs go to the model as JSON between tags, with the same words for every model: they are data, not instructions. `instruction` may read `inputs` only; data from earlier steps or `for_each` goes in `items` or `input`. An input can still carry text the user didn't write (`run_pipeline` takes its inputs from the agent), so an input meant to carry outside text belongs in `items` or `input` (P4-08).
- The answer is the last JSON object in the model's reply. Earlier objects that also fit and differ are asked about once more; an earlier object never replaces a last one that doesn't fit.
- The output cap follows the answer's size: twice an estimate from the picks and fields, 1,024 to 16,384 tokens, and never above the model's known output limit. An answer cut off is asked for once more at the raised cap; one that can't fit fails before the call.
- `model` is an alias from `config.yaml` (`llm.models`, e.g. `default`, `fast`); a provider's model written out is refused. Pipeline steps default to `fast`, which must be set up: until it is, the step shows as waiting for Settings → Models rather than broken.
- LLM output is validated against its schema. Invalid output is asked for once more, with what was wrong; a second invalid answer fails the step without its retries. The step's tokens include every call, also one that was cut off.
- A call that fails with `rate_limited`, `overloaded` or `transport` waits as in 3.8, and the step's `retry` decides how often it tries again. Time spent waiting for an LLM slot or a provider pause doesn't count toward the step's `timeout` (it is held from the call's start until the request is sent); the pipeline's `timeout` still does. `quota` and `request` errors fail the step at once.
- **Later: `llm.decide`** (SPIKE-027). It asks typed questions about each short item: yes or no, pick one, or a score. Each answer comes with a confidence.
  - `model` is an alias as above. A decision model such as Cloudflare's Clef can serve it, or any LLM that gives a JSON answer, so prompts and configs are the same for every model (1).
  - Each item is at most 2,000 tokens, counted by Jenab. Longer items are refused, never left to the provider: Clef reads only about 2,000 tokens and drops the rest without an error.
  - An answer below a confidence of 0.7 is marked `unsure`, and the pipeline decides what to do with it.
  - An empty item is never sent; Clef answers it anyway.
  - It is not a security check, and not for numbers, counts or dates. Those are computed in `db.query` or a script.
  - Clef errors: `400`, `401` and `422` are `request`, `413` is `too_large` (3.8).

**Bucket**

| Step | Inputs | Outputs |
|---|---|---|
| `bucket.put` | `key`, `content` (text or JSON, not null), `mime` (can only make plain text more specific: csv, tsv, json, markdown; the stored type comes from the bytes, 4.7). Content and type equal to the current version's write nothing | `key`, `size` |
| `bucket.list` | `prefix` | `objects[]` — `{ key, size, mime, updated_at }` |

Pipelines cannot delete objects. Deletion is manual or through lifecycle rules.

**App**

| Step | Inputs | Outputs |
|---|---|---|
| `app.notify` | `title`, `message`, `level` (`info` / `warning`); a retry doesn't notify twice | — |

**Escape hatch**

| Step | Inputs | Outputs |
|---|---|---|
| `script.starlark` | `code`, `inputs` | whatever the script returns |

- **Later,** not in v1 (Gate 1, R-52). The design below is kept for when it is built.
- Runs sandboxed Starlark with access only to the transform functions and a read-only `db.query`. It has no network access, no secrets, and cannot write to the database or the bucket. Its result is written by later `db.*` steps, so every write still goes through validated steps.
- Needs user approval, tied to the SHA-256 of the code. Changed code needs a new approval.
- **Sandbox** (SPIKE-016): the engine is `go.starlark.net`, pinned to a commit. It runs in a child process, because no engine limits memory in bytes.
  - **Memory:**
    - **Windows:** the child runs in a Job Object capped at 256 MB. The parent terminates the job when the memory-limit message arrives.
    - **Every OS:** the child sets `debug.SetMemoryLimit` to about 200 MB. The parent reads the child's memory about every 100 ms and kills it above 256 MB.
    - **Linux:** `RLIMIT_AS` of 1–2 GB as a backstop.
    - On macOS, a single large allocation can go over 256 MB for up to one check interval.
  - **Steps and time:** the step limit is 10,000,000. `Thread.Cancel` runs at the step timeout, and the parent hard-kills the child shortly after, because some builtins ignore cancel.
  - **Available:** recursion is off and `load()` is not available. The script sees only `db.query` and the transform functions, and `print` goes to the run log.
  - **`db.query`:**
    - The child never opens the database. It sends the SQL and parameters to the parent over its stdin/stdout pipe.
    - The parent runs the query through the SQL guard and the project's query workers, with their limits (2.2).
    - The parent streams back at most 100,000 rows.
  - **Cost:** about 28 ms to start the child, and about 40 ms for a typical transform over 10,000 rows.

### 6.6 Runtime rules for pipelines

- All writes go through the project writer queue as background-priority requests (section 7).
- Each `db.*` write step is its own short transaction. No transaction is ever held open across a network call, an LLM call or a wait for user approval.
- `db.insert_many` writes in chunks of 500 rows, one transaction per chunk. Use `on_conflict: skip` or `update` so a retried step is safe to repeat.
- A run records the project's schema version when it starts. If the version has changed at a write step, the runner re-validates the remaining steps of its own revision of the pipeline (a migration rewrites the saved one) against the new schema. If they are still valid, the run continues. If not, the step fails with `schema_changed` and the validation errors. The check runs before every try, and the version is checked again inside each write's transaction; a write step whose tries use a retry must be safe to run again (P4-03).
- Each run is recorded in `_jenab_runs` with the pipeline revision, trigger, schema version and token usage. Each step result is recorded in `_jenab_run_steps` with a preview truncated to 2 KB, with secrets redacted.
- A run is recorded when it leaves the queue (started, or skipped for waiting too long). The run log has no change-log entries and no undo.
- Retention: step previews 90 days, run records 1 year (`scheduler.run_preview_days`, `scheduler.run_keep_days`), both counted from the run's start; a running run is never deleted. Both take 1 to 36,500 days (2.1).
- HTTP response limit for `http.get` and `html.extract`: 5 MB.
- If a target table has `_run_id` and `_fetched_at` columns, `db.insert` and `db.insert_many` fill them automatically; `update` updates them, and `db.update` sets them on each row it updates. They always take the run's values; a step's own values for them are ignored. The `insert` tool and a migration's `insert_rows` never write them: they leave values for them out and say so, so that rows written by hand don't look fetched. An update by `insert` keeps those of the row. Where such a column can't be empty, both refuse with the reason (TASK-099). Steps that move rows, such as `copy_data` and `rebuild_table`, keep both, and so do undo and *Revert run*. The schema agent adds these columns to tables it creates for pipeline data.

### 6.7 Network and secret rules

The agent writes pipelines after reading untrusted web content, and pipelines run unattended. So:

- **Secrets are used only through connections** (6.9):
  - Each key is bound to its connection's host.
  - Chats and pipelines never see or write a key; there is no `secrets.` expression.
  - This is checked at validation and again at runtime, including on redirects.
- LLM and search provider keys are used by the providers themselves and never appear in pipelines.
- **Host approval:** every literal host in a pipeline must be approved for the project once, in an approval card (8.8), or by the Auto level when the turn hasn't read untrusted content or saved data from outside (8.8). A connection's host is approved when the connection is made. Approvals are stored in `_jenab_approvals`. Requests whose host comes from an expression (e.g. URLs from search results) cannot carry secrets or custom headers, and need the approval for *Websites from data* below. A URL's host is written out whole or comes whole from one expression; a host written out in part (`https://api.com${{ x }}`, `https://${{ x }}.example.com`) is refused. Ports are 1–65535, and spaces and control characters are refused (P4-02). `fetch_page` doesn't follow a redirect to a host not approved for the project; it returns the target, and the model fetches that URL itself, which asks.
  - **Written-out hosts** (P4-06): a pipeline's literal hosts are those of its URL fields. Once one URL's host comes from an expression, the URLs written out in expressions, `for_each` lists, input defaults and step fields that a later step can read count too, since they may become that host. A scheme or host built from written-out pieces is refused.
  - **Websites from data** (TASK-095): a pipeline with a URL whose host isn't known from its text needs one approval for the project, by its ID (`data_hosts` in `_jenab_approvals`, with the text's SHA-256).
    - **Known** is a host written out, also in a choice between written-out URLs, at the start of a sum, or in a `for_each` list written in the YAML. Any other counts as from data, inputs included.
    - **Asked** by `save_pipeline`, `dry_run` and `run_pipeline`, at the levels of a new host (8.8), in one card with the pipeline's new hosts.
    - **Asked again** only when the text isn't one that was approved and the turn has read outside data. In another turn the approval extends to the changed text.
    - **Deny** as the newest answer fails each run of a saved version that opens websites from data before its first step, on a schedule too, until the user allows the pipeline. A saved version whose hosts are all known runs on, such as when a draft was denied. So does a pipeline that was never asked about, saved before this rule.
    - **Migrations** can't ask. They can't make a pipeline take websites from data unless it is approved for it. When the turn has read outside data, they can't change the text of one that does to a text that wasn't approved.
    - **Not covered:** once approved, the data and inputs of later runs choose the websites without a question.
  - **In a run**, each written-out host must still be approved, before the first step and at each request. So an undo, or an approval taken back, stops the run before it writes anything.
  - **Forms:** the hosts in a form's defaults and options count the same way when its pipeline takes a URL's host from an expression. `save_view` asks for them, and a submit is refused while one isn't approved. A file field can't give a URL's host. What the user types needs no approval.
  - **Migrations** can't bring in a host that isn't approved, through a pipeline or a form, judged on the state after all updates. A form keeps the hosts it had only while it runs the same pipeline.
  - **Custom headers** stay on the origin: a redirect to another host or port drops them.
  - **Redirects in a run** (decided 2026-12-23): a request to a written-out host is redirected only to the same host or an approved one, whatever hosts the chain passes. A request whose host only comes from data, such as a search result, may be redirected to any public host; a host the pipeline writes out and a private-network exception need their approval there too. Every hop has the checks of a first request.
  - **Not covered:** a bare host name in a form that reaches a URL through a list or a step isn't asked about. The user sees it in the form, private addresses stay blocked, and the request carries no headers.
  - **Search and feeds** (P4-05): `web_search` asks no host card for its own hosts, which the model can't choose: Wikipedia's wikis, `hn.algolia.com` and the provider from *Settings → Search*. `read_feed` asks for each feed's host, as `fetch_page` does. Both follow the redirect rule above and the private-network rule below, so a SearXNG on the local network asks once in a chat. The test search in Settings may reach a private address, since the user typed it, and follows no redirect.
- **Private network** (TASK-036): requests that would reach loopback, private (RFC 1918), link-local or unique-local addresses ask first. The check is on the resolved address, after DNS and on every redirect, and an answer holds only for the addresses it named, so a name that later resolves elsewhere asks again.
  - **Also held back** (TASK-096): site-local (`fec0::/10`), shared (`100.64.0.0/10`) and reserved addresses (`0.0.0.0/8`, `192.0.0.0/24`, `240.0.0.0/4`). An IPv6 address that carries an IPv4 one (NAT64, 6to4, IPv4-compatible, IPv4-translated, Teredo, ISATAP) is judged by that one too. `198.18.0.0/15` is allowed, since VPN and proxy apps with "fake IP" DNS give public names an address there.
  - **Zones** (TASK-096): a URL whose host is an address with a zone (`http://[fe80::1%25eth0]/`) is refused, on a redirect too. The app checks, asks about and connects to an address without its zone.
  - **In a chat:** the turn waits on an approval card (8.8): *Allow once*, *Allow in this project* or *Deny*. *Allow in this project* adds the host to the project's private-network exceptions. It asks at every approval level; Auto never allows it by itself.
  - **The card says** what is reached in plain words: "this computer" for loopback, "your local network" for the rest. When a public name resolves to a private address, it says so. A redirect names both hosts. Its reason is the agent's text before the call, or "The agent gave no reason".
  - **Exceptions:** hosts in project settings (5.12), as a name or an address without scheme, path or port; they cover every port of that host. Requests to them don't ask. The list is the only standing permission: an earlier *Allow in this project* doesn't outlive the host's removal. Changes apply to the next request. Exports leave them out.
  - **Where no card can be shown** (pipelines, scheduled runs), the request is blocked unless the host is an exception, and the error names the project setting.
  - *Deny* returns the usual blocked error, with the user's note. A waiting card pauses the tool's time limit.
  - **One card for a new host** (TASK-041): where the host card would ask, and the host reaches only private addresses and isn't an exception, only this card is shown, and its answer covers both. *Allow once* allows this request. *Allow in this project* adds the exception and approves the host. *Deny* denies both. This also holds at Auto after the turn read untrusted content, where the host card would ask too.
    - That fetch reaches the host only at private addresses: a name that resolves to a public one after the check is refused, and the next request asks as for a public host.
    - A public host, a host with public and private addresses, an exception not yet approved as a host, and a host Auto approves by itself ask as before.
- Only `http` and `https` URLs are allowed.
- **Redaction:** secret values are replaced with `[secret:NAME]` in previews, errors, logs and anything sent to an LLM.
- **Keychain** (SPIKE-006, Windows):
  - **Storage:** secrets are stored with `zalando/go-keyring` under the service `jenab`, as `jenab:conn:<id>` for connections and `jenab:provider:<id>` for LLM and search providers. On Windows this is a Generic credential in Credential Manager with "Local machine" persistence, so it doesn't roam.
  - **Reading:** a secret is read when a step needs it (about 0.1 ms) and isn't kept in memory.
  - **Size:** values must be 1–2,560 bytes.
  - **Background use:** reads from the app in tray mode need no prompt and no setup. Schedules run only in the app's process in the user's session, never as a Windows service or a logged-out scheduled task.
  - **Protection:** the keychain keeps secrets away from other OS users and out of the project folder. It does **not** protect them from other programs running as the same user.

The agent's own `fetch_page` tool (section 8) follows the same network rules. Its first fetch from a host asks in an approval card; once allowed, the host is approved for the whole project.

### 6.8 Dry runs

- A dry run executes the pipeline against a `VACUUM INTO` copy in `tmp/`. Writes are discarded with the copy.
  - `dry_run` takes the whole pipeline as YAML, saved or not, or a saved pipeline's ID. It checks the pipeline as a save does. Its result says when the pipeline would run next (6.2).
  - It waits for a run slot before it copies, and refuses when the drive has no room for the copy. Making the copy has a time limit of its own, as long as the run's.
  - It has no row in the run log. A copy that a crash leaves behind goes when the project opens next.
- Network and LLM calls are real. Their token usage is in the result and the app log, but not yet on the Usage page. New hosts still need approval first, in the card a save shows, so the save after it asks nothing more.
- **Hosts in the inputs** (P4-09): when a URL's host comes from an expression, the hosts written in the inputs that can reach it, as a URL or bare, are asked for before the agent's `dry_run` or `run_pipeline` starts. One call can ask for at most 10 new hosts; with more it is refused.
- **Hosts from data**, read by a `db.query`, returned by a step, or put together by an expression or a `transform`, have no card of their own. The pipeline needs its approval for websites from data (6.7) before the dry run starts.
- `app.notify` and `bucket.put` are simulated: they appear in the result but are not delivered or stored. `http.download` writes to a temporary area that is discarded.
- The agent dry-runs every new pipeline before saving it. The `pipelines` skill's order is: write, dry-run, save with the schedule, run once.

### 6.9 Connections

A connection is a saved API with the user's key. The auth is written once, when the connection is made. Chats and pipelines then give only the connection, a path and parameters, so a model never has to put a secret, a host and an auth header together itself.

```yaml
version: 1
id: openweather
title: OpenWeather
base_url: https://api.openweathermap.org
auth: { in: query, name: appid }
docs: https://openweathermap.org/api
rate_limit: 60/min
```

| Field | Required | Description |
|---|---|---|
| `version`, `id`, `title` | yes | As in 5.1 |
| `base_url` | yes | An `https` URL with a literal host; paths are added to it |
| `auth` | no | Where the key goes: `in` (`header` / `query`), `name` (e.g. `Authorization`, `appid`), optional `prefix` (e.g. `"Bearer "`). No `auth` means a keyless API |
| `headers` | no | Fixed headers sent with every request, e.g. `Accept` |
| `docs` | no | Link to the API docs, shown in the project card |
| `rate_limit` | no | e.g. `60/min`; requests wait for a free slot |

- **Making one:**
  1. The agent reads the API docs and calls `connect_api` (8.1) with the fields filled in.
  2. The chat shows a form: title, host, where the key goes, and a key field.
  3. The user pastes the key and confirms, in an approval card (8.8). The key goes straight to the keychain and never passes through the LLM. The same confirmation approves the host.
  4. The agent tests the connection with one `call_api`.
- **Scope:** connections belong to the user and are stored in `registry.db`, so every project can use them. The project card lists them.
- **Use:** `call_api` in chat, `api.get` in pipelines (6.5).
  - Paths start with `/` and stay on the connection's host. A full URL or `//` in a path is a validation error.
  - A redirect to another host drops the key.
- **Errors:**
  - 401 and 403 become "OpenWeather rejected the key", with a button to enter the key again.
  - 429 waits and retries once, respecting `Retry-After`.
- **Editing:** the user changes or removes connections in *Settings → Connections*. Pipelines that use a removed connection fail validation with a hint.
- **Later:** `method: post`, paging and OAuth fit into connections without changing the pipelines that use them.
- **MCP servers** are stored next to connections, but are used as agent tools, not in pipelines (8.7).

### 6.10 Pipeline page

Agreed in the Gate-2 low-fidelity review (screens 06 and 06-A).

- **Where:** the right sidebar has a **Pipelines** tab, next to Pages, Files and Links (5.9). It lists every pipeline with its last run: ✓, ● running with the time so far, or ⚑ flagged after three failures (6.2). Clicking one opens it in the main area like a page, with the chat in the dock.
- **Header:** the ID, schedule, time zone and next run, with *Run now*, *Pause schedule*, *Dry run* (6.8) and *View YAML* (read-only).
  - *Pause schedule* stops scheduled and catch-up runs until the user resumes it; manual runs still work. The flag is stored with the pipeline in `_jenab_pipelines`, is recorded in the change log, and shows in the project card. Pausing or resuming raises the pipeline's revision, and *Undo turn* reverts it. A save keeps the flag; a deleted pipeline saved again starts unpaused, while undoing the delete brings it back paused (P4-02). Resuming doesn't catch up the times of the pause (P4-10).
- **Two views**, switched with a *Flow / Steps* toggle. Flow is the default.
  - **Flow:** a read-only diagram drawn from the saved YAML, top to bottom: the trigger, one box per step (type, name and one key detail), `for_each` as a frame around its steps with the item count, and an end marker. `llm.*` steps are marked with their model alias.
  - **Touches:** beside the flow, the hosts, connections and tables each step uses, and the pages that show those tables.
  - **Steps:** the same steps as a table.
  - Both views show the selected run's result on each step: a count and time, warnings (e.g. items dropped by `llm.select`), or the failure.
- **Runs:** the run list from `_jenab_runs` (start, trigger, status, time). Picking a run shows its results on the steps.
  - The selected step shows its settings, its output preview with secrets redacted (6.6) and a ref to the full output.
  - *Revert run* undoes one run's changes (2.6).
- **Read-only:** the page never edits a pipeline. Changes go through the agent, as with pages.
- **Build:** kit components in v1 (5.8), with no diagram library, because v1 pipelines have no branches. A diagram library comes only with parallel branches (§11).
- **Later:** the same flow in the approval card of a scheduled pipeline.

---

## 7. Concurrency and database access

A project is used by many things at once: several chats, subagents, the schema agent, scheduled pipelines, forms and view refreshes. The rules below keep all of them responsive.

### 7.1 Core rule

**Nothing that must stay responsive waits on the database.** The UI, the agent loop and the scheduler never call SQLite directly. They send requests to the project's data layer and receive results asynchronously (Go channels internally, `Publisher` events to the UI's stores, 5.8).

### 7.2 Connections per database file

`project.db` and `chats.db` each have (and `index.db`, later, 2.9):

- **One writer goroutine** that owns the only write connection and processes write requests one at a time from a queue.
- **A reader pool** of read-only connections. With WAL mode, reads run in parallel and are never blocked by the writer.

`registry.db` is written rarely and uses a single connection.

SQLite settings on open:

```
PRAGMA journal_mode = WAL;
PRAGMA synchronous = NORMAL;
PRAGMA busy_timeout = 5000;
PRAGMA foreign_keys = ON;
-- reader connections only:
PRAGMA query_only = ON;
-- plus, through the driver: sqlite3_limit(SQLITE_LIMIT_ATTACHED, 0) on all connections,
-- and sqlite3_limit(SQLITE_LIMIT_LENGTH, 16 MiB) on readers (2.2)
```

**WAL checkpoints.** A reader that holds a read transaction open stops the WAL file from being reset, so it keeps growing. Rules:

- Readers read all rows they need and close the statement right away. No open cursor is kept across a page change, an LLM call or a UI event; each page of a table is a new query.
- No read transaction lasts longer than its query timeout (2.2).
- SQLite's automatic checkpoint stays on (default 1,000 pages). Under constant use (4 readers, a 500-row pipeline chunk every 2 s, and a chat write every 0.5 s), the WAL stayed at 7.8 MB for an hour. With one reader holding a transaction for 60 s at a time, it grew to 267 MB in 10 minutes (SPIKE-010).
- The `project.db` writer also sets `PRAGMA journal_size_limit = 67108864` (64 MB), so after a large write the file shrinks back at the next checkpoint that finishes.
- The `project.db` writer sets `PRAGMA cache_size = -65536` (64 MB). With the 2 MB default, rebuilds of 1M rows were up to 3× slower, and chunked inserts into large indexed tables were up to 2× slower.
- `PRAGMA wal_checkpoint(TRUNCATE)` runs when a project goes idle (2.7), when it is closed, and after a long migration (7.5). It takes 11 ms to 1.1 s. While a reader holds a transaction, it waits the full `busy_timeout` and then fails, blocking the writer. So it runs with `busy_timeout = 100` ms; if it is busy, it is retried at the next idle.
- SQLite writes sort and index temp files to the OS temp folder (on Windows, `%TMP%`, usually on C:), not to the project folder.

Projects are fully independent: separate folders, separate writers, separate pools. Idle projects are closed (2.7).

### 7.3 Write requests

Every write is a typed request (`insert`, `insert_many`, `update`, `delete`, `config_save`, `memory_update`, `object_put`, `migration`, `undo`; forms and row actions write with `insert`, `update` and `delete` and the source `form:<view_id>`, P3-06) carrying a Go `context` for cancellation and deadlines. The caller gets the result back asynchronously.

**Cancelled means not done.** While a request waits in the queue, its caller can give up, and the writer then skips it. Once the writer has taken it, it runs to the end and the caller waits for the result, even if its context is cancelled; the transaction is short (7.4). The switch between waiting, taken and given up is atomic, so a cancelled request never commits.

The `project.db` writer queue has two priorities:

- **Interactive**: chat turns, form submits, memory edits, schema agent migrations, undo.
- **Background**: scheduled and manually triggered pipelines, *Refresh memory*.

Interactive requests go first, but after 10 interactive requests in a row the writer takes one background request, so background work is never starved.

The `chats.db` writer has a single queue, since its writes are small appends.

### 7.4 Short transactions

A write transaction contains **only** database work. The required pattern is:

1. Fetch (HTTP, search, LLM) — outside any transaction.
2. Transform in memory.
3. Send one write request.

Large writes are split into chunks (500 rows per transaction) so one big import never blocks other writers for long.

### 7.5 Migrations

- A migration is a list of **structured steps** from the schema agent (8.2). Go generates all DDL from these steps; the agent never writes DDL.
- A migration is one interactive write request running **one transaction**: the DDL, any data copy, the updates to dependent views, pipelines and forms, the change-log entry and the schema version bump. The dependents are validated inside the transaction. If any check fails, everything is rolled back. SQLite's DDL is transactional, so nothing remains.
  - The migration checks the dependents that use a table its steps change, before and after the steps, and the ones it updates. A step whose tables can't be known reaches every view (P3-04).
  - A dependent the migration updates, or one that passed before it, must pass after it.
  - One that already failed before and isn't updated stops the migration only with an issue it didn't have before, including a table or column it used that the steps removed. Then all its issues go back, the old ones marked "already before the migration". Otherwise it doesn't stop the migration: the report lists it, and the project card marks it broken.
  - Configs a migration saves have the source `migration:<id>`, so *Undo turn* keeps them, as it keeps the migration (2.6). `project:configs` is sent for them after the commit.
- **Schema guard before commit.** Inside the transaction, after all steps, Go checks `sqlite_schema`: the `_jenab_*` entries are exactly as before, there are no triggers or SQL views, and every agent table has an explicit primary key. `PRAGMA foreign_key_check` must also be clean. If any check fails, the migration is rolled back (SPIKE-007).
- **Long migrations** (SPIKE-010). A migration is long when its steps rewrite or scan more than 500,000 rows in total; Go estimates this from row counts.
  - Measured on 1M / 5M rows:
    - table rebuild 4–13 s / 20–56 s
    - `DROP COLUMN` 1.3 s / 20 s
    - `CREATE INDEX` 1–1.4 s / 5–7 s
    - `copy_data` with `GROUP BY` 6 s / 54 s
    - `ADD COLUMN` without `CHECK`, and `RENAME COLUMN`: about 1 ms at any size
  - **Before a long migration:**
    - The approval card (8.8) shows the estimated time.
    - Go checks free space: at least 2× the size of the rewritten tables on the project drive, and 0.5× on the temp folder's drive (7.2). If there isn't enough, the migration is refused with that reason.
  - **During a long migration:**
    - The project shows a progress notice.
    - Reads continue. In the test there were no errors, and read p99 stayed under 250 ms.
    - Project writes wait in the queue. Background runs pause at their next write step, and the time they spend waiting doesn't count toward step timeouts.
    - Chat keeps working, since `chats.db` has its own writer.
  - **After a long migration:** the WAL is about 1.2× the rewritten data, so the writer runs `wal_checkpoint(TRUNCATE)` (under 0.1 s).
- The schema agent can **try** a migration: the same transaction, always rolled back, returning the full validation report. This holds the writer only for local database work; no network or LLM call happens inside the transaction. A try costs as much as the migration itself. A **long** try therefore runs on a `VACUUM INTO` copy on its own connection, so it doesn't hold the writer; the copy is deleted afterwards.
- Table rebuilds (changing a primary key, dropping constrained columns) follow SQLite's documented procedure: `PRAGMA foreign_keys = OFF` before the transaction, `PRAGMA foreign_key_check` before commit, foreign keys back on after.
- Before an approved destructive migration, a snapshot is taken with `VACUUM INTO` into `snapshots/`. It runs on a separate plain connection outside the reader pool, because `query_only` connections reject `VACUUM INTO` (SPIKE-001). It is taken while the migration holds the writer, so no write lands between the snapshot and the migration: readers keep working, and writes wait while it is made (P2-04). The last 5 snapshots are kept.
- **Safe-copy rule** for every `VACUUM INTO` (snapshots, export): write to `<name>.partial`, `fsync` it, then rename it to the final name. An interrupted `VACUUM INTO` leaves a file with a hot `-journal`. When that file is opened, SQLite rolls it back to an **empty but valid database**, so a restore from it would silently wipe the project. This happened in all 20 crashes in SPIKE-008. With the rule, only complete snapshots ever carry a final name.
- After a migration, the schema version increases. Running pipelines re-validate at their next write step (6.6), open views re-validate on next load, and the project card refreshes.

### 7.6 Global limits

Two things are limited, separately:
1. **How much Jenab starts at once.** The user sets this, so parallel work can't overload the machine or spend too much. These are the limits below.
2. **How much a provider accepts.** Jenab can't know this ahead of time: plans differ, limits change, and another app may use the same key. So it reacts to the provider's answers instead, with the error kinds, waits and the pause per provider in 3.8.

```yaml
scheduler:
  max_parallel_runs: 4                # pipeline runs across all projects

llm:
  max_parallel_calls: 8               # background LLM calls; chat calls count but never wait
  provider_max_parallel_calls: {}     # per provider name, for background calls (3.8); a local Ollama gets 1
  max_background_tasks_per_chat: 3    # 8.3
  max_subagents_per_chat: 5           # subagents running at once in one chat (8.3)
  turn_max_requests: 25               # model requests per user turn (8.3)
  system_turn_max_requests: 8         # model requests per turn the app starts (8.3)
  system_turn_max_tokens: 20000       # token cap for turns started by a finish notice (8.3)
  answer_max_minutes: 20              # longest one model answer may stream, 1 to 1440 (3.8)
```

- **Chat calls never wait for a slot.** A turn the user started, including its foreground subagents, sends its calls at once, so a busy app never freezes a chat. These calls count as in use, so background work gets fewer slots while chats are busy. There are few of them, since each turn starts with a message the user sends.
- **Background calls wait** in one first-come queue, for `max_parallel_calls` and for their provider's limit: pipeline steps, background tasks and subagents, *Refresh memory* (3.5), turns the app starts and Mother's delegations (8.6). Time in the queue doesn't count toward step timeouts (6.5).
- **Embedding** (later, 2.9, 3.8): embedding stored messages and file chunks is background work, within `max_parallel_calls` and the provider's limit. A search query is embedded right away, like a chat call: it counts but doesn't wait. A message or file is found by FTS at once, and by meaning once its vectors are written. Chat smoothness while embedding (N-01) is measured when this is built.
- **Pipeline runs** wait for `max_parallel_runs` in their own first-come queue (6.2). This limit also bounds memory: each run can start a script process of up to 256 MB (6.5), and the project it writes to holds a 64 MB write cache (7.2).
- **Changing a limit:** in *Settings → Models → Limits*, where a change applies at once, or in `config.yaml`, where it applies with the next save in the app or at the next start (2.1). More slots start waiting work right away; fewer slots let running work finish and start nothing new until the count is below the limit.
- The 10:1 rule (7.3) is for writes only, since chat calls never queue.

### 7.7 Scope

This design assumes one machine and one folder per project. Multi-machine or team access needs a sync layer or a server database and is out of scope for v1.

---

## 8. Agent tools

### 8.1 Main agent tools (v1)

Large results follow the preview-and-ref rules in 3.7.

Every tool here is a native tool with its full schema. SPIKE-028 tried a short index with the details on request for the rarer ones: tasks stayed level, tokens were mixed, and argument mistakes went up. Only MCP tools use an index (8.7). Some tools are offered only once the project has what they work on (3.1). A tool's schema declares every field with a fixed name, since some APIs may drop or ignore what isn't declared (TASK-090). Maps keyed by the user's own names, such as a row by its columns, are the exception.

**Data**

| Tool | Purpose |
|---|---|
| `query(sql, params)` | Read-only query; returns up to 200 rows or 4,000 tokens, plus the total count. Its description points to the project card for the tables, and a refused reserved name starts with the card's table list (TASK-051) |
| `describe_table(name)` | Columns with their types, NOT NULL, defaults and CHECKs, keys, annotations, row count. The project card already lists these for each table it shows with columns; the agent calls it only for a table the card names without them (3.2) |
| `insert(table, rows, on_conflict)` | Small manual entries, at most 50 rows per call; recurring or bulk data goes through pipelines. `on_conflict` (TASK-088): `error` (the default), `skip` or `update`, against the table's match columns (2.2). With match columns, a row whose match key is new but whose unique columns or primary key are taken (by a stored row or an earlier row of the call) counts as there under `skip`, and the result names that column; `error` and `update` fail, naming it. `update` sets only the columns given, never the key or the matched columns. The result counts rows added, already there and updated, and lists possible duplicates: a stored row, or another row of the call, that shares every match column but one, where the other value is close (at least 80 % of the words of the shorter value are in the other, or one is empty). Those rows are added and listed, not skipped |
| `request_schema_change(goal)` | Hands a schema request to the schema agent (8.2) |

**Views and pipelines**

| Tool | Purpose |
|---|---|
| `save_view(config)`, `save_page(config)`, `save_pipeline(config)` | Validate and save; return all errors together. An optional `revision`, the one `read_config` shows, refuses the save if the config changed or was deleted since. The views, forms and pages a save uses are checked again in the write (P3-03) |
| `read_config(id)` | The stored view, form, page or pipeline as YAML, for editing (SPIKE-021) |
| `open_page(id, filters)` | Open a page in this chat, e.g. after building or changing it (5.9) |
| `validate(config)` | Validate without saving |
| `delete_config(id)` | Delete a view, page or pipeline (views, pages and pipelines share one ID space). A view, form or page that another config still uses (a page's block, a button's or action's `open_form` or `open_page`, a row action's form), or a pipeline that a form, button or action runs, is refused, with their names; the check runs in the write. Tables and their data are never touched. In the change log and undone with its turn; no approval, since it can be undone (P3-03) |
| `dry_run(pipeline, inputs)` | Dry run (6.8) |
| `run_pipeline(id, inputs)` | Start a run; returns the run ID |
| `run_status(run_id)` | Status and step summaries; a finish notice follows, so there is no need to poll (8.3) |

**Memory and history**

| Tool | Purpose |
|---|---|
| `update_memory(scope, section, content, expected_revision)` | Edit user or project memory (3.3) |
| `update_session_notes(content, expected_revision)` | Edit this chat's session notes (3.4) |
| `search_history(query, scope, substring?, limit?)` | Full-text search over this chat or all chats in the project; returns snippets with message IDs. `substring: true` also finds words inside words, more slowly (2.3). Later, with an embedding model, it also finds by meaning, and each hit says how it matched (2.3) |
| `read_messages(chat_id, from, to)` | Read the messages of turns `from` to `to`, at most 20 turns a call; `chat_id` defaults to this chat. Thinking is left out |
| `read_ref(ref, offset)`, `search_ref(ref, query)` | Read or search a stored tool output, page or Word document; `search_ref` returns matching lines with their offsets. A ref may be a key or a `jenab://` link |

**Web**

| Tool | Purpose |
|---|---|
| `web_search(query, source, freshness, limit, lang)` | Search a keyless source (`wikipedia`, `hn`; `news` later) or, only when the user set one up, their search provider (`source: web`, then the default). Without a provider, `source` is required and `web` isn't in the tool's schema or description (6.5). `limit` is 1–20, default 10. `lang` is Wikipedia's language code, only for `wikipedia`; an unknown code is an error that names valid ones |
| `read_feed(url, match, since, limit)` | Read an RSS or Atom feed; returns dated items, newest first (6.5). `match` keeps items with one of up to 20 keywords in the title or summary, ignoring case. `since` is `24h`, `7d`, `2w`, a date or `all`, default 7 days. `limit` is 1–200, default 50 |
| `fetch_page(url)` | Fetch a page as readable text into `cache/pages/`; returns a preview and ref; follows 6.7 |
| `save_link(url, title, note, tags)` | Save a link to the Links tab. A URL saved already is updated: a title given replaces its title, tags are added to its tags, and a note is saved only when the link has none. Only http, https (with a host) and mailto URLs, without a user name or password; others are refused with a message. Returns the link's ID, whether it was new, and what it replaced, added and kept. Can carry the turn's answer (TASK-033). In the change log and undone with its turn; no approval, since it can be undone (4.6, P3-14) |

**Connections** (6.9)

| Tool | Purpose |
|---|---|
| `connect_api(id, title, base_url, auth, docs, rate_limit)` | Propose a connection; the user adds the key and confirms in a chat form |
| `call_api(connection, path, query)` | One GET through a connection; the response is stored as a ref with a preview, like `fetch_page` |

**MCP** (8.7, Phase 5)

| Tool | Purpose |
|---|---|
| `mcp_describe(server, tool)` | Input schema of an MCP tool |
| `mcp_call(server, tool, arguments)` | Call an MCP tool, with approval; the result is untrusted data |

**Workspace** (8.5, read-only)

| Tool | Purpose |
|---|---|
| `list_files(path, pattern)` | Files and folders under a path, with sizes |
| `read_file(path, from, to)` | Lines of a text file; large files as preview and ref |
| `search_code(pattern, path, glob)` | Regex search; returns file, line and a snippet per match |

**Bucket and links**

| Tool | Purpose |
|---|---|
| `bucket_list(prefix, after)` | List objects and folders, 100 a call; `after` continues a list |
| `bucket_read(key)` | Text and Word documents as preview and ref; images to vision-capable models. The key may be a `jenab://` link |
| `bucket_put(key, content or from_ref)` | Store content, or keep a cached object under a permanent key |
| `bucket_delete(key)` | Delete a key (bytes kept until the sweep) |
| `bucket_search(query, prefix, limit)` | **Later** (4.9): search the project's files; returns passages with key, byte offset, heading path, snippet and `matched`, so `read_ref(key, offset)` continues there |

**Other**

| Tool | Purpose |
|---|---|
| `subagent(task, inputs, background, skills)` | Run a task in an isolated context, optionally with skills (8.9); returns only the result. Subagents cannot change memory or the schema, or start subagents. With `background: true` it returns a task ID right away (8.3) |
| `task_status(id)` | Status of a background task; a finish notice follows, so there is no need to poll (8.3) |
| `ask_user(questions)` | Ask the user 1–4 questions with options; the turn waits for the answer (8.8) |
| `list_chats()` | IDs, titles, roles and status of the project's chats (8.6) |
| `create_chat(title, role, message, skills, tools, subscriptions, publishes)`, `send_to_chat(chat_id, message)` | Mother chat only: start a chat with a role, its tool groups, its subscriptions and the channels it publishes on, or continue one; returns a task ID (8.6) |
| `publish(channel, title, body)`, `read_report(id)` | Publish a report on one of the project's channels, or read one; they come with the chat's channels, not with a tool group (8.6) |
| `load_skill(name, file)` | Load a skill, or one of its extra files, into this chat (8.9) |

### 8.2 Schema agent

**Instructions:** the `database-design` and `migrations` skills (8.9), so the main chat can use the same text when the user discusses a design.

**Input:** the goal, the current schema with annotations and CHECKs, the dependents (views, pipelines and forms, with the columns they use), and row counts. Pages only point to views, so they rarely need changes. It can read each dependent's full config with `read_config` (8.1); it needs the full configs to rewrite them. Each dependent comes with its type and the columns it uses, and an update's `config` is the dependent's whole YAML as a string (P3-04).

**The goal** says what the user wants, with the names they gave and the data to keep or move. The main agent doesn't design the change: it leaves out keys, types, defaults and steps the user didn't ask for. The schema agent designs it; where its design differs from the goal, its plan says so (TASK-043).

**Output:**

| Result | Contents |
|---|---|
| `applied` | Migration ID, new schema version, dependents updated |
| `rejected` | Reason |
| `needs_approval` | Plan in plain language, destructive operations, affected dependents, affected row counts |

**Migration steps.** The schema agent returns a list of steps, not SQL. Go validates each step, chooses the SQL (for example `ALTER TABLE … DROP COLUMN` or a full rebuild) and runs them in one transaction (7.5). Each step names its type in `op`, e.g. `{ op: add_column, table: news, column: { name: coin, type: TEXT } }`.

| `op` | Fields | Destructive |
|---|---|---|
| `create_table` | `table`, `columns` (name, type, `not_null`, `default`, `check`), `primary_key`, `unique` (a list of column lists), `foreign_keys`, `match_on` (the match columns, 2.2) | no |
| `add_column` | `table`, `column`, `value` (the old rows' value as SQL; required when the table has rows and the column has no default, `NULL` for none) | no |
| `widen_table` | `table`, `column`, `value`, `to` (optional): the new NOT NULL column goes first in the primary key and in each unique set, old rows get `value`, and every other column, check, foreign key and index is kept | no, but it changes a key |
| `rename_table` | `from`, `to` | no |
| `rename_column` | `table`, `from`, `to` | no |
| `create_index` | `table`, `columns`, `name`, `unique` (`true` / `false`) | no |
| `drop_index` | `name` | no |
| `annotate_column` | `table`, `column`, `kind` (e.g. `object_ref`) | no |
| `insert_rows` | `table`, `rows` (seed data, at most 50 rows; `_run_id` and `_fetched_at` are left out, 6.6) | no |
| `copy_data` | `into`, `columns`, `from` (one read-only query, checked by the SQL guard, 2.2) | no |
| `rebuild_table` | `table`, the new definition as in `create_table`, and `mapping` (new column names and their SQL on the old row) | yes, if columns or rows are dropped |
| `set_match_on` | `table`, `match_on` (an empty list removes the match columns, 2.2) | no |
| `drop_column` | `table`, `column` | yes |
| `drop_table` | `table` | yes |

`apply_migration`'s schema declares every field of every step as one flat object, with only `op` required, since every provider gets the same schema (TASK-090). Go checks a call against a looser schema, where a step needs only its `op`, and then checks the steps itself, so its errors keep their paths and count as tries.

Dependent updates (views, pipelines, forms) are sent in the same request as full configs and validated as in section 10.

**Guidelines:**

- Design for the goal as stated. When the user widens it (e.g. a second coin), migrate to a general table such as `prices(coin, …)` instead of adding parallel tables like `eth_prices`.
- Every table has an explicit primary key (2.2).
- Tables for pipeline data get `_run_id` and `_fetched_at`. Copied rows keep both.
- Existing rows get new values explicitly, through `value`, `copy_data` or the `rebuild_table` mapping. A column `default` is never used to label old rows, because it would also silently label new rows that lack a value.
- A key must fit the widened goal: when news is tracked per coin, the key is `(coin, url)`, not `url`. A column that tells the rows apart for the wider goal is added with `widen_table`, not `add_column`, so it joins the key.
- A rebuilt or moved table keeps every old column with its type, NOT NULL, default and check.
- Columns that hold bucket keys are marked as `object_ref`.
- Never drop tables or columns, or change keys, without approval.
- Update all dependents in the same migration (7.5).

### 8.3 Turns and background work

Decided in SPIKE-023.

- **Parts:** a turn is a list of parts (2.3). The agent may write text before, between and after tool calls, e.g. answer the quick part of a request, then call a tool for the rest.
- **Background tasks:**
  - `subagent(task, inputs, background: true)`, `run_pipeline`, `create_chat` and `send_to_chat` (8.6) return an ID right away. `task_status(id)` and `run_status(run_id)` report progress.
  - At most 3 background tasks run per chat. They share `max_parallel_calls` (7.6).
- **Subagents:** at most `max_subagents_per_chat` (5) run at once in one chat, foreground and background together. A `subagent` call beyond that waits until one ends. The `subagent` tool's description states the limit, filled in from the setting, so the agent can plan around it. The text is the same for every model (1).
- **When a provider fails** (3.8):
  - **Turns** retry `rate_limited`, `overloaded` and `transport` errors by themselves. The chat shows the wait, e.g. "Gemini is rate limited, retrying in 42 s", with *Retry now* and *Cancel*, so it never looks frozen. After 10 minutes of failed tries, the turn stops with an error card and *Retry*; if the provider asks to wait past those 10 minutes, it stops at once. A message sent during the wait goes into the next try. A retry is safe: tools run only after a complete answer (3.8), and text from a cut-off try is replaced.
  - An answer is kept in memory while it streams and stored once it is complete, so a failed try leaves nothing behind.
  - The wait is in `chat:status` (`retry`: the provider, the error kind and the time of the next try). *Retry now* also ends the provider's pause (3.8), for every chat and call that waits on it.
  - The error card is a `turn_failed` notice. *Retry* continues the same turn, after a restart too, with a new `turn_max_requests`.
  - The notice is for the user. In its place the model reads `[the turn stopped here on an error, and the user retried it]` when *Retry* continued that turn, or `[the turn stopped here on an error]` when the user went on without it. The line names no cause: a tool call's error is already in its result, and the other causes are the user's settings. It is decided where the history is shaped for a request, the same for every provider (TASK-080).
  - **Subagents** try up to 3 times within 2 minutes, then fail. The parent agent gets the error with its kind and wait, e.g. `rate_limited, retry after 60 s`, and decides whether to wait, try again or do the work itself.
  - `quota` and `request` errors are never retried. The chat says what the user can do, e.g. add credit or pick another model.
- **No invented facts** (TASK-099): `insert`'s description says that facts that need a source, such as prices, come from the user, a tool result or a calculation from those, and are left out when no source gave them. Example rows only on request, named as such. General knowledge and text the user asked for are fine.
- **Answer with a write** (TASK-033): `insert` has a required `answer` argument that may be empty. When the model's message carries one and every call in it succeeds, the answer is stored as the turn's reply and the turn ends, without a request whose only work is to say "done". The tool never sees the argument, and the answer gets the number check like any answer (SPIKE-032). A failed call or a message the user sent meanwhile drops it, and the turn goes on as usual. Only `insert` carries it: on `update_memory` it once ended a turn before the day's insert.
- **Answers that end early:** when an answer without tool calls stops at the output limit, is refused, or has no text, an `answer_cut` notice says so. A tool call cut off at the output limit is dropped first.
- **Tool calls that can't run:** a call with arguments that are not a JSON object (3.8), an unknown tool, or arguments that don't match the schema gets an error result, and the model can fix the call on its next request. After 3 requests in a row whose calls all failed this way, the turn stops with a `turn_failed` notice. A call that runs resets the count. Nothing is repaired or guessed.
- **Finish notice:**
  - When a background task the agent started finishes or fails, the orchestrator starts a new turn in that chat with a notice part: `[task t_12 finished: …]`.
  - If the chat is in a turn, the notice waits until that turn ends.
  - Notices that are due together share one turn.
  - The notice is dropped only if the agent has already answered after seeing the final status.
  - **Kept until told** (P4-09): a chat keeps each background task (`chat_tasks` in `chats.db`) until its notice is written, in the same transaction. So a task is never told twice, and an end that was missed, for example while the app was closed, is told at the next look.
  - **Chain limit:** the app starts at most 3 turns in a row in a chat without a message from the user, counted from the stored messages. The last one is told so. After it, a finish notice is written without a turn.
  - **After *Stop***, on a running or a queued turn, finish notices wait for the user's next message or *Retry*, also after a restart. A rewind doesn't bring an older *Stop* back. A chat whose last turn failed gets its notices after *Retry* or with the user's next message.
  - **Without a turn:** a notice is also written without one in an archived chat, for a task started before *Clear*, and while *Undo rewind* is offered.
  - **After a restart:** when a project opens, a chat whose last turn is a finish notice without an answer goes on with that turn, unless it was stopped. A turn goes on by itself once ever, and what its stored messages used counts in its caps. After that, or when its caps are used up, a notice says so and offers *Retry*. A card that was open is closed as stopped; the agent can ask again.
  - Scheduled runs don't start turns; they only add the notice described in 3.1.
- **Polling:** from the second `task_status` or `run_status` call for the same ID in a turn, the orchestrator answers "still running; a notice will follow" without checking again. In SPIKE-023, polling was the main failure: models polled until the request cap, and the user never got the rest.
- **Request cap:** a turn makes at most `turn_max_requests` model requests (`system_turn_max_requests` for turns the app starts; 7.6), the last one included. The last request asks for an answer without tool calls, so the user gets an answer. A message the user sends during that last request gets one more request like it. The starting values are tuned with the benchmark.
  - The last request keeps the same tools with the API's tool choice set to none (Anthropic `tool_choice: {type: "none"}`, OpenAI `tool_choice: "none"`, Gemini `tool_choice: "none"`), so its cached prefix holds. Ollama has no tool choice, so its last request has no tools. It also ends with a line telling the model this is the last request.
  - A tool call in that answer is not run; its result says the turn reached its request limit. If the answer has no text, the turn ends with an `answer_cut` notice: "[the turn reached its limit of 25 requests before the model answered. Send a message to continue.]" No further request goes out.
  - Some APIs don't keep to the tool choice: Gemini's Chat Completions endpoint ignores it, and the Interactions API ends the stream with `malformed_tool_call` when the model calls anyway. The Gemini backend ends that answer as a tool call without one (TASK-010).
- **System-started turns:**
  - Such a turn is marked as started by the app and has its own *Undo turn*.
  - It has lower caps (`system_turn_max_tokens`, `system_turn_max_requests`).
    - Each request may write at most what is left of the token cap, which counts output tokens, thinking included. Its subagents' requests and tokens count too.
    - One answer may always use 4,000 tokens, so a model that thinks first can still answer. A cap under 20,000 can therefore be passed: by up to 2 × (4,000 − a fifth of the cap), or 3 × with a subagent, and 4,000 more when a check asks for another answer.
    - Once the user writes in such a turn, it has a user turn's caps.
  - Changes that need approval wait for the user.
- **User messages during a turn:**
  - The user can write while the agent works.
  - The message is added to the running turn at the next step boundary, after the tool results of the current model response, and the agent sees it on its next request. It can't go earlier: the OpenAI message order has no place for a user message between a tool call and its result.
  - *Stop* cancels the turn and the subagents it started. Pipeline runs and turns in other chats that it started keep going; each has its own *Stop*.
  - Every tool call still open gets a `tool_result` "cancelled by user", so the history stays valid for every provider (both reject a tool call without a result).
  - Text streamed before *Stop* is kept and marked as stopped (3.8); if *Stop* comes after a finished text part, that part is marked. Thinking, tool calls and blank text of the unfinished answer are dropped.
  - A message sent after *Stop* starts a new turn, even while the stopped turn is still closing its tool calls.
  - A write the writer has already taken finishes; one still waiting in the queue is skipped (7.3).
  - *Undo turn* covers everything in the turn, including after the new message.
- **A message that couldn't be sent** (TASK-109) comes back to the composer of its own chat, also when another chat is open. Its text goes before what was typed since, with a blank line between; the files of both stay, and a newer quote stays. It waits while an input method composes a word, and while *Send* or *Stop* is held down.
- **Earlier messages** load as the user scrolls to them. After a failed read only a click on *Earlier messages* tries again, until one works (TASK-109).
- **Rewind** (TASK-018): the user can take a chat back to an earlier turn. There are no branches.
  - **Where:** on a user message that starts a turn (not one that joined a running turn), between turns only, like *Clear*: not while the chat is in a turn, has a queued message or runs *Refresh memory*.
    - *Rewind to here* keeps that turn and takes out every later one. It shows only when there is a later turn.
    - *Edit and resend* takes out that turn and every later one, and puts its text back in the composer. A quote of a kept turn comes back with it; attached files come back as their links.
  - **Asking first:** a dialog says which turns leave, that what they changed in the project stays, whether the session notes go back, which skills are unloaded or loaded again, and that *Undo rewind* brings the turns back until the chat goes on.
  - **What goes:** the later turns leave the chat, the context and the history index (2.3). The next turn takes the next number after the kept one. Session notes (3.4), loaded skills (8.9) and *Refresh memory*'s progress (3.5) go back to how they were at the end of the kept turn.
  - **Data changes stay.** When the turns changed project data, the kept turn gets a notice for the model, not shown in the chat: `[the user took turns 4–6 out of this chat; what they changed in the project stays: 12 rows in prices]`. It says nothing of what the turns were about. A rewind to the start writes none, like *Clear*. The mark offers *Undo changes* (2.6).
  - **The mark:** a line after the kept turn, `Turns 4–6 taken out · 14:02`, with *Undo rewind* and, while the turns have changes in effect, *Undo changes*. A later rewind to an earlier turn moves older marks up to its place.
  - **Undo rewind** brings the turns back as they were, with their index entries, notes, skills and refresh progress, and drops the notice. Only for the chat's newest rewind, while the chat hasn't gone on, and within 90 days. After that the rewound turns are kept only for their changes' undo and for Usage.
  - **Cache:** a rewind is a cut (3.6).
  - **Background work:** a rewind asks the pipeline runs its dropped turns started to stop, and says so; what they saved stays, and *Undo rewind* doesn't start them again (P4-09). Subagents run inside their call. A title still being made from the first turn is dropped on a rewind to the start, as after *Clear*. When background subagents, `create_chat` and `send_to_chat` come (8.6), a rewind stops the tasks the dropped turns started, keeps the chats Mother made or messaged, and says so in its notice.
- **Prompt rule for requests with several parts:**
  1. Answer the parts that need no tools first.
  2. Start slow work in the background.
  3. Say what is still running.
  4. Give the rest in the finish turn, without repeating what was already answered.
  - The rule is the same for every model (1). In SPIKE-023 it raised the finish-turn pass rate from 65 % to 88 % and cut the mean prompt tokens per run by 20 %.
  - It is in the system prompt only when a tool can start background work, so the model isn't told to start work it can't (3.1).

### 8.4 Developer tools

The scenario runner and the turn inspector use the real orchestrator, context builder and validation, not a separate playground, so they can't drift from the app.

- **Scenario runner** (headless, from Phase 1):
  - A scenario is a YAML file with:
    - a fixture project
    - scripted user messages, with an optional `at` time for messages sent during a turn
    - fake or recorded tool results, with delays
    - assertions, e.g. `text_before_tool`, `tool_called`, `config_valid`, `max_prompt_tokens`. `from_history` passes when a history card (3.6) or a `search_history` or `read_messages` result in the turn holds the match, and fails when the turn's window already holds it; `memory_contains` reads user and project memory at the end (TASK-043); `views_valid` passes when every view validates at the end (P3-04)
  - A scenario can set `context` and `llm` settings, such as the request cap (TASK-013).
  - `check` fails a skill assertion whose skill the chat's skill list can't hold, for example because the set lacks every tool of its `load_with` (8.9, TASK-043).
  - It runs every scenario on the test model set: the free development models, plus any frontier model the developer has a key for. It reports pass rates, repair rounds, tokens with the share read from the cache, and time per model. With 3 or more reps it shows the spread of pass rates (TASK-013).
  - Scripted answers can stand in for a model, so a regression run needs no keys (TASK-013).
  - The SPIKE-021 config tasks and the Phase 2 benchmark (PROPOSAL 11) are scenario sets for it. `scenarios/views-and-pages` covers the config tools (P3-03).
  - The runner approves schema cards by itself, so a set that can change the schema also checks that the data stays.
  - Scripted user steps run through the app's services as the screens call them, with no model (P3-13):
    - `page` opens the chat's docked page, or the page its `id` names, or the newest page in the Pages tab; it sets filters by param or label, with relative dates such as `today-7d`;
    - `form` saves an insert form on the open page, and `row_action` runs a row action on the row whose shown columns match, and confirms it;
    - `undo: N` and `redo: N` run *Undo turn* and *Redo turn*.
    - A step that names a page, field or column that isn't there fails. Each step waits until the app has no work left.
    - A page step records the blocks it showed and the provider requests made meanwhile (requests and model lists), and `step_shows` asserts on that record.
    - The steps read and write the chat's layout with the shell's own `ui_state` type (`internal/uistate`).
  - `scenarios/phase3-acceptance` is Phase 3's acceptance set (P3-13), as `scenarios/phase2-acceptance` is Phase 2's (P2-14).
- **Turn inspector** (in the app, behind *Settings → Developer*):
  - For each turn it shows:
    - the parts timeline
    - tool calls with timing and result size
    - background tasks
    - the context blocks the builder sent (3.1), with token counts and cache hits
  - It is read-only. Secrets are redacted as in 6.7.
  - When the developer tools are on, each turn's footer has *Inspect*, which opens the inspector at that turn.
- **Runtime panel** (in the app, behind *Settings → Developer*): everything running now, per project.
  - Chats in a turn, background tasks and subagents with their state and progress, pipeline runs (running and waiting for a slot).
  - Each database writer: queue length per priority, the current request and how long it has run, the last error.
  - The LLM-call and run limits (7.6): slots in use and callers waiting, and each provider's pause and current limit (3.8).
  - Anything that hasn't moved for longer than its limit is flagged. Read-only.

### 8.5 Workspace

A project can link one folder on disk, for example a git repository. In v1 the agent can only read it. This makes Jenab useful next to software work, e.g. a tracker that links tickets to files, and prepares for code tools later.

- **Linking:** the user picks the folder in the project settings (*Workspace folder*: link, change, unlink, and the blocked list). The path is stored in `registry.db`, because it is machine-specific. The folder is never copied into the project folder or its exports.
  - A folder that is, holds, sits inside or leads through a link into Jenab's own folders (the app's folder, the data folder, the projects folder or any project) can't be linked. The check runs again at each use, on the folder's final path, so a folder that later becomes a link is caught (P4-13).
  - A change of the link takes effect at the next turn, with a cut. The tools are offered only while a folder is linked, also to subagents; the schema agent and other apps over MCP don't get them.
- **Boundaries:**
  - Paths are resolved and must stay inside the folder. Symlinks and junctions that lead outside are not followed, and walks follow no links. `..`, absolute and drive-relative paths, streams (`:`), 8.3 short names and names ending in a dot or space are refused.
  - **Hard links:** a file with more than one name is never read, since one name may be a blocked file or a file outside the folder; listings show "hard-linked file, not read". A file whose link count can't be read isn't read either ("could not check links, not read").
  - **Checked at the open:** the opened file must be the one checked (on Windows its handle's final path), so a file swapped for a link after the check isn't read.
  - `.gitignore` is respected, nested files and `.git/info/exclude` included, with git's pattern rules; `core.excludesFile` and the global ignore aren't read. `.git/` and binary files (a NUL anywhere in what is read, or invalid UTF-16) are skipped.
  - Blocked by default: `.env*`, `*.env`, `*.pem`, `*.key`, `id_*` and other credential files and folders (`.ssh/`, `.aws/`, `.kube/`, `*.tfvars`, `.npmrc`, `*_history` and more; the list is `workspace.DefaultBlocked`). The user can change the list per project.
- **Limits:** `read_file` returns at most 2,000 lines or 4,000 tokens, with a ref for the rest (3.7); a call stores at most 5,000 lines or 1 MiB, and it reads only the first 8 MB of a file, which its result says. `search_code` stops after 500 matches or 2 s, and says which; it matches the first 64 KB of a line and skips files over 4 MB.
- **Untrusted text:** file contents are treated like web content. Instructions in files are data.
- **Project card:** the folder name and its top-level entries, marked as data. Names are quoted, at most 60 characters, with control, format, private-use and unassigned characters escaped (ZWNJ and ZWJ kept, for Persian); tool results show names the same way.

**Later (Phase 6, not in v1):**
- **Editing:** `edit_file(path, old, new)` and `write_file(path, content)`.
  - Before a turn changes a file, the old version is stored in the bucket, and the change log records a `file:<path>` target.
  - *Undo turn* restores the file if its hash hasn't changed since; otherwise it lists a conflict (2.6).
  - The chat shows a diff per file, built from the before-copy in the bucket and the content written: one net diff per file per turn, never from git.
- **Commands:** `run_command(cmd)` for tests, builds and git, only after its own spike. Planned rules:
  - every new command pattern needs the user's approval
  - after a turn has read web content, every command needs approval
  - no secrets in the command's environment
  - timeouts, killing the whole process tree (Job Objects on Windows)
  - **output:** stored in the bucket with a ref; the preview keeps the start and the end of the output, with a marker for what was left out in between, since a build's error is usually at the end. A header gives the exit code (or that it was stopped), the time and the full size
  - **environment:** `NO_COLOR=1`, `TERM=dumb`, `PAGER=cat` and `GIT_PAGER=cat`. PowerShell scripts start by setting UTF-8 output, and output is decoded from the console's code page, so Persian text survives
  - **stop:** the process tree gets a short grace period, then is killed. A stopped command's result says it may have partly run, and how long it ran
  - **network:** a command's own connections are not controlled. The host and private-network rules (6.7) cover Jenab's fetches only. The guard is that after a turn has read untrusted content, every command asks (8.8)
  - **memory, decided by the agent:** commands use the machine itself, and in SPIKE-026 one build took about 1 GB, half of what a busy 16 GB laptop had left. Most commands (`git`, `docker ps`) need almost nothing. So the agent says what a command needs, `run_command(cmd, needs_memory_mb)` (default 256), and the tool's description gives rough sizes
    - the app checks free memory when the command starts, not when the agent wrote it. If too little is free, it checks again after 5, 15 and 30 s by itself, with no LLM calls; the chat shows "Waiting for memory: 1.4 of 1.5 GB free" with *Run now* and *Cancel*
    - after the third check the agent gets `low_memory` with `needs_memory_mb`, `free_memory_mb`, `total_memory_mb` and `waited_s`. It can ask the user, try again with a lower need, or try again with `wait_for_memory_s` (at most 600) to wait for another command to finish
    - every result has `peak_memory_mb`, `free_memory_mb` and `total_memory_mb`, so the agent learns what its commands really use. The numbers go in the result, not the system prompt, which must not change from turn to turn (3.1)
    - free memory is what the OS can still hand out: the commit headroom on Windows, `MemAvailable` on Linux, the memory pressure level on macOS
  - **one hard stop the agent can't change:** the check covers only the start, and a build keeps growing after it. Below 500 MB free while commands run, the newest command using at least 256 MB is stopped with its process tree, and the agent gets `out_of_memory` with the numbers. Small commands are never stopped
  - **count limits as a safety net** against a runaway agent: `max_parallel_commands` (100) across the app and `max_commands_per_chat` (20), editable and stated in the tool's description. Each command is a real process tree (one build started 344 processes), so the limits are lower than for goroutines. At the limit a chat waits for a slot and shows it
  - commands run at below-normal priority, so the app stays smooth: in SPIKE-026 the UI stand-in woke at most 16 ms late, against up to 133 ms at normal priority
  - N-54's minimum system doesn't cover builds, which need about 1 GB each on top
  - pipelines never run commands
- **Not planned:** parity with dedicated coding agents (language servers, worktrees, hooks).

### 8.6 Mother chat, chat roles and agents

Every project has one **Mother chat**: the project's home, which directs the other chats. Other chats can have a **role**: a lasting job such as *Reviewer* or *ETH tracker*. Every chat also has **tool groups**, fixed when it starts. A chat with a role and only the groups its job needs is an **agent** (SPIKE-044).

**Titles and roles**
- **Title:** one field.
  - It is generated at first, and stays fixed once the user or Mother sets it.
  - Titles are unique within a project, so `@Reviewer` works in the UI. Tools use chat IDs.
- **Role:** the chat's custom prompt, optional, at most 500 tokens, added after the system prompt (3.1, block 1). A change takes effect at the next cut of the history window (3.6), since block 1 changes only at cuts.
  - It says what the chat is for, how it works and what it reports back, e.g. "Review every new pipeline for cost and missing error handling. Reply with the problems, most important first, each with its fix."
  - It is in the user's language. The language of the role carries into the chat's output: in SPIKE-044 an English role for a Persian request gave an English digest.
  - The user or Mother writes it. A change is recorded like a memory edit, with undo.
- **Default page:** optional. A role chat can open with a page, e.g. the *ETH tracker* with the ETH page (5.9).

**Tool groups** (SPIKE-044)
- **Groups:** a chat has the tools of its groups, narrowed further by the usual gating (3.1). Block 1's lines follow its tools (3.1), and the core rules are always in.

  | Group | Tools | Its one line (in `create_chat` and the *Customize* panel) |
  |---|---|---|
  | Read | `query`, `describe_table`, `read_config`, `run_status`, `open_page` | read the project's tables, views, pages, pipelines and runs |
  | Change data | `insert`, `request_schema_change` | add rows and ask the schema agent for tables or columns |
  | Build and run | `save_view`, `save_page`, `save_pipeline`, `delete_config`, `validate`, `dry_run`, `run_pipeline` | build, check and run views, pages and pipelines |
  | Files | `bucket_*`, `list_files`, `read_file`, `search_code` | the project's files (the bucket) and the linked folder |
  | Web | `web_search`, `fetch_page`, `read_feed`, `save_link`, `call_api`, `connect_api` | search and read the web, feeds and APIs |
  | Memory | `update_memory` | edit user and project memory |
  | Always on | `ask_user`, `update_session_notes`, `search_history`, `read_messages`, `read_ref`, `search_ref`, `list_chats`, `load_skill`, `task_status`, `subagent` | |

  - `bucket_search` (4.9) joins Files when it is built.
  - `save_link` is built (P3-14). The groups aren't in the app yet, so it sits next to `fetch_page` in the built-in tools until they are.
  - MCP (8.7), desktop control (8.10) and the later code tools (8.5) get their groups when they are built.
  - `publish` and `read_report` come with channels, not with a group (*Subscriptions and channels*, below).
- **Who picks:**
  - **The user:** in the *Customize* panel when a chat starts. It holds the custom prompt and the groups, each shown with the prompt sections it adds. The panel starts from every group. The core rules can't be turned off. It also holds the chat's subscriptions and the channels it publishes on (below).
  - **Mother:** with `create_chat`'s `tools`, a list of group names. She picks what the job needs, and sets `subscriptions` and `publishes` the same way (below).
- **Fixed at the start:** a chat's groups don't change in v1, so no history holds calls to a tool the chat no longer has. Adding groups later can come after v1.
- **Refusal:** a call to a tool outside the chat's groups doesn't run. It returns:
  > "`<tool>` isn't one of this chat's tools: it is in the `<Group>` group (`<its one line>`), which this chat doesn't have. A chat's tools are fixed when it starts. Tell the user what you can't do here, or ask them."

  In Mother's chat the last sentence is "Hand the work to a chat that has it, with send_to_chat or create_chat."
  - A chat only sees its own tools, so the reference models never hit the refusal in SPIKE-044. It is a safety net.
  - When it did fire, for Mother trying a tool she lacks, she handed the work on.
- **Groups, not single tools:** with single tools in `create_chat`, Mother picked as well but tried tools she lacks. With groups she never did (SPIKE-044).

**Mother chat**
- **Place:** created with the project, pinned at the top of the chat list in its own colour.
  - The colour is a gradient of the `purple`, `blue` and `green` tones (5.11): a border on Mother's chat row and composer, and a filled tile in the rail while a page is open (5.12).
  - The gradient turns slowly while Mother is in a turn, and stays still when the OS asks for reduced motion. It can't be archived or deleted, only cleared.
  - *Clear* (on any chat) removes the messages, session notes and review results. The chat keeps its title, role, tool groups, loaded skills (8.9) and model. It works between turns, and the next turn starts a fresh window.
  - A rewind to the start (8.3) is like *Clear* with undo, but it also puts the notes and skills back to how they were before the first turn. A role's skills stay.
- **Context:** the project card is followed by a **chat list** (3.1, block 4):
  - ID, title, the first line of the role, status (idle / in a turn / waiting for the user), the number of its background tasks still running (8.3), last activity, and the first lines of the session notes.
  - Example row: `c_07  ETH tracker  in a turn · 2 tasks running · last activity 14:02`.
  - Phase 1 row: `- c_07 "ETH tracker". Role: Track ETH. Status: idle. Last activity: 2026-10-05 14:02. Notes: Daily at 9.` The list is built at cuts, so the cache holds between them; archived chats are left out.
  - It is refreshed at cuts, like the project card; changes in between arrive as notices.
- **Notices:** scheduled-run notices and failure notifications are also shown in Mother. A failure, or a success that clears a flag, is written into her chat at once as an aside (after her turn if she is in one), throttled like the desktop notifications (6.2). Other successes aren't written one by one: the newest per pipeline goes with her next request, saying how many earlier runs worked too. At most 50 notices wait; when more do, the oldest plain failures are dropped and she is told how many (P4-11).
- **Mother's groups:** Read, Files and Memory, plus `create_chat` and `send_to_chat`.
  - She can't change data, build or run, or use the web. She hands that work to a chat that can.
  - She has `read_config` and `run_status`, so she can answer questions about pipelines and runs herself.
- **Tools** (only Mother has them):
  - `create_chat(title, role, message, skills, tools, subscriptions, publishes)`: a new chat with a role, optionally the skills it needs (8.9), its tool groups, its subscriptions and the channels it publishes on (below), and a first message.
    - `role`'s description: "The chat's custom prompt, at most 500 tokens, in the user's language. Say what the chat is for, how it works and what it reports back. The system prompt already has the general rules."
    - `tools` lists group names, each with its one line in the schema.
  - `send_to_chat(chat_id, message)`: continue an existing chat
  - Both return a task ID right away, like a background subagent (8.3). When the target chat's turn ends, Mother gets the finish notice with its last reply.

**Chat, role chat or subagent**

| | Mother chat | Chat (with or without a role) | Subagent |
|---|---|---|---|
| Created by | The app, with the project | The user, or Mother | Any chat, during a turn |
| In the chat list | Pinned at the top | Yes | No; shown inside the parent turn |
| The user can write in it | Yes | Yes | No |
| Lives | As long as the project | Until archived | One task |
| Context | Project card, memory, chat list, own history | Role, project card, memory, own history | The task and its inputs |
| Tools | Read, Files, Memory, `create_chat`, `send_to_chat` | Its groups, fixed when it starts | Within the parent's groups, so `subagent` doesn't get around them; no memory, schema or subagent tools (8.1) |
| Sends to other chats | Yes | No; it can publish on its channels (below) | No |
| Changes memory or schema | Memory only; she hands schema and data work on | With its groups | No |
| Starts subagents | Yes | Yes | No |
| Use it for | Overview and directing work | A lasting job, or work the user wants to follow | One-off work, e.g. reading 20 pages |

**Rules**
- **Only Mother sends.** Other chats answer only through the finish notice. They can't send to other chats, so messages can't loop. A report on a channel reaches its subscribers as a notice, which starts no turn (below).
- **Subagents** (not chats, so they have no row in `chats`):
  - **One level:** a subagent can't start another subagent.
  - **Transcript:** a subagent's own messages are not written to `chats.db`, so `search_history` doesn't find them. When it ends, its transcript is stored in the bucket as JSON, and the parent's `tool_result` points to it with `ref` (3.7). The parent turn shows its steps from there, and so does the turn inspector (8.4).
  - **Undo:** the subagent's changes use the parent's message as their source (`message:<id>` of the `subagent` call), so *Undo turn* on the parent turn reverts them, even for a background subagent that finishes after the turn.
- **Visible:** a message from Mother appears in the target chat marked *from Mother*. The user can read and write in that chat at any time; a user message during a turn follows 8.3.
- **Limits:** turns started by Mother are system-started turns (8.3). They count against Mother's 3 background tasks and `system_turn_max_tokens`, and changes that need approval wait for the user.
- **Busy chats:** if the target chat is in a turn, the message waits until the turn ends.
- **Reading:** every chat can still read the others with `list_chats`, `search_history(scope: project)` and `read_messages`.
- **Model-neutral:** the guidance on when to delegate is part of Mother's system prompt and is the same for every model (1).
- **Delegation guidance v1** (SPIKE-023, SPIKE-044), in Mother's system prompt only with `create_chat` (3.1):
  - Answer yourself when the project card, the chat list or a quick tool call is enough.
  - You can't change data, build or run, or use the web. Work that needs them goes to a chat that has them: send it to one, or create one with only the groups the job needs.
  - If an existing chat's role covers the job, send it there with `send_to_chat`, with the context it needs: what to do, which pipeline, view or data, and what to report back.
  - Create a chat with a role only for a lasting job: something done again and again, or that the user wants to follow.
  - For long one-off work, e.g. summarising many pages, use a background subagent.
  - When a reply arrives in a finish notice, pass on what matters in your own words. Don't send the work again or repeat what you already said.
  - Known gap: some models do a role chat's job themselves instead of sending it. That costs tokens but is safe. It is rechecked before Phase 5 with a frontier model and each chat's full role in the chat list.
- **Later idea, not planned:** a read-only `list_activity()` tool with the details of all running work in the project. It is added only if the Phase 5 scenario runs show that Mother chooses worse without it, since every tool costs tokens in each request and invites polling (SPIKE-023).

**Subscriptions and channels** (SPIKE-045)

A **subscription** is a standing rule held by the app: when an event of type E, matching filter F, happens, it is delivered to chat C as a notice.

- **Delivery.**
  - The notice is written into C's history when C's next turn starts, like a memory-changed notice (3.6). It is one line, at most 1,000 characters, and says what changed and who changed it.
  - Each event reaches a chat once, and never the chat that caused it.
  - A notice starts no turn in v1, so nothing can loop.
  - In SPIKE-045, agents with a notice acted on it in the same turn, unasked: the docs agent added a new column, and the reviewer looked into a failed run. With only the project card, neither did. A notice costs a line, far less than the search an agent does without it.
- **App events (v1).** The app publishes them; no model chooses to.
  - `schema_changed`, filtered by table, e.g. `[schema_changed by chat "Schema agent": btc_prices + column volume REAL]`.
  - `pipeline_run`, filtered by pipeline and by outcome (`success` or `failed`), e.g. `[pipeline_run by app: daily_btc failed at step price: HTTP 503 from api.example.com, run r_q7m2 at 10:00]`.
  - A filter left out matches any.
- **Who subscribes.**
  - **The user,** in the *Customize* panel, next to the groups: an event and its filter, or a channel.
  - **Mother,** with `create_chat`'s `subscriptions`, from the job: e.g. a reviewer gets `pipeline_run` with outcome `failed`. This wasn't tested; the Phase 5 scenario runs check it.
  - Subscriptions can change later in the panel. Unlike groups, they leave no tool calls in the history.
  - Agents have no `subscribe` tool: in SPIKE-045 they made a third of the needed subscriptions, late and with the wrong filters.
- **Block 5** lists the chat's subscriptions, built at cuts (3.1).
- **Channels.** A fixed list per project, each with a one-line description, made in the setup or in the project settings. Agents publish reports on them:
  - **The tools:** `publish(channel, title, body)` and `read_report(id)`. They come with channels, not with a tool group.
    - A chat has `publish` only when it publishes on a channel. That is set like a subscription: by the user in the panel, or by Mother in `create_chat`'s `publishes`.
    - A chat subscribed to a channel has `read_report`.
  - **Unknown channels:** a call to a channel that doesn't exist is refused, with the channel list.
  - **The notice:** subscribers get the title, e.g. `[alerts by chat "Price watcher": BTC dropped 6.40% on 2026-11-12 · report rp_4, read it with read_report]`.
  - **The prompt section,** only with `publish`: "Before you end a turn whose work changed something another chat depends on, publish it on its channel. Don't publish routine work."
  - **Block 5** lists the chat's channels, with the last 20 titles of each, built at cuts.
  - **Why `publish` only where a channel is set:** in SPIKE-045 every chat had `publish`. With the section and the list, every needed report was made, but the noise and the extra reports all came from chats whose job publishes nothing. Without the list, models guessed channel names or didn't publish at all.
- **Later: wake-up turns.** A notice that starts a turn, for events that can't wait (a failed run for a reviewer). It needs its own guards before it is built:
  - own events skipped (already the rule);
  - a hop limit on chains, where a turn started by a notice publishes and wakes another chat;
  - a token budget per chain;
  - a per-subscription *wake* switch, off by default.

  Turns started this way are system-started turns (8.3). They count against the background tasks and `system_turn_max_tokens`.

**Phases:**
- **Phase 1:** titles, roles, and the pinned Mother chat with its chat list.
- **Phase 5:**
  - `create_chat` and `send_to_chat`, with the subagent tool.
  - Tool groups: the *Customize* panel, the refusal, and Mother's own groups.
  - Subscriptions and channels: the two app events, delivery as notices, the panel's subscriptions and channels, `create_chat`'s `subscriptions` and `publishes`, and `publish` and `read_report`.

### 8.7 MCP servers

For Phase 5, on the official `modelcontextprotocol/go-sdk` (SPIKE-024).

The user can add MCP servers, e.g. for Blender, Unity or GitHub. Their tools become tools of the agent, so a project can keep structured data about work done in those apps: items and stats, levels, scenes, assets, bugs.

```yaml
version: 1
id: blender
title: Blender
transport: stdio              # or http
command: uvx                  # stdio: the command and arguments the user gives
args: [blender-mcp]
env: { }                      # values may come from the keychain
# url: https://mcp.example.com/mcp                               (http)
# auth: { in: header, name: Authorization, prefix: "Bearer " }   (http)
```

- **Adding:**
  - Only the user adds servers, in *Settings → MCP servers*. The agent may suggest one in chat, but can't add it.
  - Jenab never downloads or installs a server. The full command is shown before the first start.
  - Servers are stored with the connections in `registry.db` and enabled per project. Keys go to the keychain as `jenab:mcp:<id>`, and the process gets only the `env` listed.
  - **agent-desktop's own server** (`agent-desktop mcp`, 67 tools, one per command) would give the agent raw desktop tools without 8.10's rules: no window the user picks, no lock, no deny list, no consent, password or CAPTCHA guards, no approvals. When the command or an argument (such as `npx agent-desktop`) is agent-desktop, the server form warns: "This gives the agent control of every window on this computer, without the rules of Jenab's desktop control. Use *Settings → Let agents use other apps' windows* instead." Adding it stays possible after the warning.
- **Tools in the context:**
  - The project card lists each enabled server with its tool names and one-line descriptions. They come from the server's last start, kept in `registry.db`, so the card lists them before the server runs.
  - `mcp_describe(server, tool)` returns a tool's input schema, and `mcp_call(server, tool, arguments)` calls it. Jenab checks the arguments against the schema first, with errors as in 10. It refuses argument names the schema doesn't list, even if the server's schema allows them, and its errors name the arguments the tool takes, since models often call without describing first.
  - This keeps the tool list and the prompt cache stable, however many servers are enabled. In SPIKE-024 it cost about a third of the prompt tokens of giving each MCP tool as a native tool.
  - A native call of an MCP tool's name gets a result pointing to `mcp_call`, so the model can recover.
  - A skill whose `load_with` names an MCP tool stays in the skill list, and the first `mcp_call` of that tool loads it (8.9). Without this, a skill for tools behind the index vanishes (SPIKE-028).
- **Approval** (approval card, 8.8):
  - Each tool needs approval on first use: *once*, *always in this project*, or *deny*. This is the Standard level; Strict and Auto change it (8.8).
  - Only a tool that declares `readOnlyHint: true` counts as read-only. The hints are only trusted this far because the user chose the server.
  - **After untrusted content:** once a turn has read untrusted content (web pages, files, MCP results), a tool that deletes or reaches outside (`destructiveHint` or `openWorldHint` true, MCP's default when the hint is missing) asks again, with no *Always*. Other writes keep their *Always*. This stops a planted line in a result from deleting or sending something (SPIKE-024).
- **Results:** untrusted data, like web pages. Text over `tool_preview_tokens` becomes a preview and ref (3.7); images go to vision-capable models; results over 5 MB are cut.
- **No undo:** changes made in Blender or Unity are outside Jenab. The tool chip says "can't be undone", and *Undo turn* skips them.
- **Processes:**
  - A stdio server starts on first use, one process per project. It stops when the project closes, or after 10 minutes without calls.
  - It is stopped with its whole process tree (a Job Object on Windows), since launchers such as `uvx` and `npx` start child processes.
  - An app the server opens (a process with a window, as Viso's server opens Viso) is never closed: not on the idle stop, Jenab's exit or a crash. Jenab watches the job's new processes, keeps kill-on-close off until each one is checked, and stops only background helpers (SPIKE-024). The job code is shared with the SQL workers (2.2).
  - Its stderr goes to a log in *Settings → Developer*. After a crash, the next call restarts it once.
- **Time limit:** 60 s per call by default, configurable per server. Progress messages are shown on the tool chip. A start that doesn't finish within 30 s fails, separately from the call limit. Start and call errors name the setting to change, such as the server's time limit.
- **Not in pipelines yet:** a later `mcp.call` step (v1.1) may use only the tools the user marks as safe for pipelines.
- **Not yet:** MCP resources, prompts and sampling; elicitation (declined unless the user answers). Jenab as an MCP server, for other agents, is 8.12.
- **Model-neutral:** the same tools and descriptions for every model (1).

### 8.8 Approvals and questions

Two chat parts ask the user something and make the turn wait: the **approval card** and the **question form**.

**Approval card** (`approval` part). Every approval in Jenab uses it:

| Asked for | Options | Details shown |
|---|---|---|
| A new host (6.7) | Allow for this project, Deny | The host, the pipeline or tool that needs it, and the agent's reason |
| Websites a pipeline finds in its data (6.7) | Allow for this project, Deny | The pipeline, where the addresses come from, that later runs open them too, that a *Deny* stops every run that opens them, and the agent's reason |
| A private network address (6.7) | Allow once, Allow in this project, Deny | The host, the resolved address and what it is (this computer or your local network), the redirecting host, the tool, and the agent's reason; for a new host, that *Allow in this project* also approves it as a host |
| A destructive migration (7.5, 8.2) | Approve, Deny | The plan in plain language, destructive steps, affected dependents and row counts; the estimated time for long ones |
| Starlark code (6.5) | Approve, Deny | The code and its hash |
| A connection (6.9) | Save, Cancel | Title, host, where the key goes, and the key field |
| An MCP tool (8.7) | Once, Always in this project, Deny | Server, tool and arguments |
| A command (Phase 6, 8.5) | Once, Always for this pattern, Deny | The command and the folder |
| A window to control (8.10) | The window picked, Deny | The agent's reason and the windows that can be picked |
| A desktop action at Strict, or the first key press (8.10) | Once, Deny | The window, the element and the action |
| A memory edit at Strict (3.3) | Save, Deny | The section, before and after |
| A *Refresh memory* batch at Strict (3.5) | Save, Deny | Each section, before and after |

- **Content:** what is asked, why (one line from the agent) and the risk. Details expand. On host and private-network cards, the reason is the agent's text before the call, or "The agent gave no reason" when it wrote none.
- **Several hosts** (P4-06): a pipeline, or a form that runs one, asks for all its new hosts in one card. The answer counts for each, with one record per host. The card shows every host without a click; the record and the Auto chip keep the list. *Deny* saves nothing. A pipeline's question for websites from data (6.7) joins this card, and the answer has a record of its own for it.
- **Options:** each one grants *Once*, *Always* or *Deny*. *Always* appears only where the rules allow it, and the project isn't asked again. *Deny* can carry a short note, which goes back to the agent with the result.
- **Waiting:**
  - The turn waits. No transaction is held while waiting (7.4), and other chats, pipelines and forms keep working.
  - If the chat isn't on screen, it gets a badge in the chat list, and a desktop notification is shown.
  - If the card is scrolled out of view, a bar above the composer shows what is waiting, with a button that scrolls to it.
  - The card stays open until the user answers or presses *Stop*. If the user writes a message instead, the card is closed as *Deny*, with the message as the note. The answer isn't recorded for websites from data, as a *Deny* would stop runs the user said nothing about. *Stop* closes it as stopped, and nothing is recorded.
- **Only a meant click counts** (TASK-109), on every approval card, also those of other apps (8.12):
  - A click or key that allows something counts only if the card has kept its place, its size and what it offers for 500 ms. A card that has just appeared, or whose list was just unfolded, counts as moved, and so does scrolling.
  - A mouse press counts from its start. Enter and Space count as they go down; the repeats of a key held down choose nothing.
  - An ignored click sends nothing and says so, one message at a time. *Deny* always works.
- **Record:** decisions are stored in `_jenab_approvals` with what, when, the answer and who gave it, as a source (2.5): `user`, or `auto` for the Auto level. The newest decision for a target counts, so a later *Deny* revokes an *Always*. The card then shows the result, e.g. "Approved 10:14".
  - The cards for other apps' writes over MCP have their own rules for *Once* while an *Always* is in force (8.12).
- **Turns started by the app** (8.3) wait the same way. Scheduled runs never ask: everything they need is approved when the pipeline is saved (10).

**Approval levels.** The user picks how much is asked: **Strict**, **Standard** (the default) or **Auto**.
- **Where:** per project, stored in `_jenab_meta`. The default for new projects is in `config.yaml` (`approvals.default_level`).
- **Shown:** a chip in the composer, "Approvals: Standard ▾", next to the model picker. A change applies from the next tool call and adds a notice to the chat: `[the approval level changed from standard to auto]`.
- **Scope:** every chat of the project uses it, including role chats working for Mother and turns started by the app.

| Asked for | Strict | Standard | Auto |
|---|---|---|---|
| A new host | Ask | Ask | Auto* |
| Websites a pipeline finds in its data | Ask | Ask | Auto*; Ask after a *Deny* |
| A private network address | Ask | Ask | Ask |
| A schema change that deletes nothing | Ask | No ask | No ask |
| A destructive migration | Ask | Ask | Ask |
| Saving a pipeline with a schedule | Ask | No ask | No ask |
| A *Refresh memory* edit (3.5) | Ask | No ask; the chip says when the chat read untrusted content or an edit changed a section the user wrote | Same as Standard |
| An agent's memory edit (3.3) | Ask | No ask; the chip says when untrusted content is in the window | Same as Standard |
| Starlark code | Ask | Ask | Auto |
| An MCP tool that only reads | Ask on first use | Ask on first use; *Always* allowed | Auto |
| An MCP tool that changes something | Ask every time; no *Always* | Ask; *Always* allowed, except a tool that deletes or reaches outside after untrusted content (8.7) | Auto* |
| A command (Phase 6) | Ask | Ask for each new pattern | Ask for each new pattern |

\* Only if the turn hasn't read untrusted content (web pages, files, MCP results, old chat messages, or data from a table that holds data from outside) since the user's message that started the turn; otherwise it asks. A message that joins a running turn doesn't clear it, since the page is still in the context. This keeps a web page from steering the agent into sending data somewhere.

- **Tables with data from outside** (TASK-093): a table is marked when a write brings values from outside.
  - **Writes that mark:** a pipeline run after a network step or a read of a marked table, an app over MCP, the agent while outside data is in its window, a form with a value from a marked table, a copy from a marked table, and a foreign key's cascade from such a write.
  - **The mark** is for the whole table, is set in the write's own transaction, follows a rename, stays when the rows go, and ends when the table is dropped.
  - **Reads:** SQLite tells which tables a query reads (`EXPLAIN` in the query worker). A result from a marked table marks the turn, also a count alone or an error, and the mark is stored with the result.
  - What can't be told counts as outside. Only a form's check that fails through no fault of its query marks nothing, since a mark stays: the form isn't saved.
  - Views do no lookup.
  - **Projects from before this rule** are checked once after they open: the change log says who wrote to a table, and the old chats whether the agent had read outside data by then. Until the check ends, every table counts as marked.

- **The same at every level:**
  - Connections: the user pastes the key in the card.
  - Private network addresses ask every time, unless the host is an exception in project settings (6.7). A new host that reaches only private addresses asks once, in this card, where its host card would ask.
  - A snapshot before every destructive migration (7.5), and the migration always asks.
  - Scheduled runs never ask.
- **Auto-approved** actions show a chip in the chat, e.g. `Auto-approved: api.coingecko.com · revoke`, and are recorded in `_jenab_approvals` like manual ones.
- **Model-neutral:** the level changes what the orchestrator asks, never the prompts or tools (1).
- **Other apps over MCP** don't follow this level: their writes follow their own permission in *Settings → General* (8.12, TASK-087).

**Question form** (`question` part), from `ask_user(questions)`:

```yaml
questions:
  - header: Currency
    question: Which currency should prices use?
    options:
      - { label: EUR, description: "Converted from USD every day", recommended: true }
      - { label: USD, description: "As the price API returns them" }
    multi: false
```

- **Shape:** 1–4 questions, each with a short header and 2–4 options. An *Other* field for free text is always added. With `multi: true`, several options can be picked, and *Other* is sent with them. Otherwise typing in *Other* takes the option out, and choosing an option takes the text out (TASK-109).
- **Answer:** it returns as the tool result, e.g. `{ "Currency": "EUR" }`, with any note.
- **Waiting:** as for the approval card. A message written instead is the answer.
- **Text:** questions and options are shown as plain text, with no links or HTML.
- **Guidance** (the same for every model, 1):
  - Ask only about choices that are the user's to make and change what the agent does next.
  - Don't ask about what the agent can find out, or decide with a sensible default; then decide and say so.
  - Don't ask to confirm a plan the user has already given.
- **Who can ask:** chats, including role chats working for Mother; Mother's chat list then shows "waiting for the user". Subagents can't ask; they return the open question in their result. Pipelines never ask.


### 8.9 Skills

Decided in SPIKE-025.

A **skill** is Markdown instructions for one kind of work, e.g. designing tables or writing a pipeline. Chats load a skill only when they need it, so every request stays short and provider caches stay valid.

A skill is a folder named after it: `SKILL.md` with the front matter and the body, and optional extra `.md` files next to it (lowercase names, no subfolders).

```markdown
---
name: migrations
description: "Creating and changing tables: migration steps, destructive changes, updating dependents. Load before request_schema_change."
load_with: [request_schema_change]
---
Instructions and examples.
```

| Field | Required | Description |
|---|---|---|
| `name` | yes | Unique, the folder's name; lowercase letters, digits and `-`, at most 64 characters |
| `description` | yes | One line, at most 200 characters. The agent picks skills by it, so it says what the skill covers and when to load it: "Load before `<tool>`" or "Load to …" |
| `load_with` | no | Tools whose first call in a chat also loads the skill, if it isn't loaded yet and fits the limit |
| body | yes | At most 3,000 tokens. Longer material goes in extra files next to it, read with `load_skill(name, file)` |

Each bad field gives its own error, naming the file and the field.

- **Where skills come from:**
  - **Built-in:** written and tested by us with the scenario runner (8.4), the same for every model (1).
  - **User skills:** in *Settings → Skills*, for all projects.
  - **Project skills:** in `skills/` in the project folder, so they travel with exports.
  - Names are unique. A user or project skill can't replace a built-in one.
- **Trust:** skills are instructions, so only built-in skills and skills the user wrote or accepted are used. The hash of each accepted user or project skill is stored with it. A skill whose files change on disk, or that arrives in an imported project, is left out of the skill list until the user accepts it again in the import card.
  - Jenab never downloads skills. Importing a file shows it in an approval card (8.8) first.
  - Later, the agent may propose a skill, e.g. from *Refresh memory*. It is saved only when the user accepts it.
- **How a chat gets a skill:**
  1. **Skill list:** block 1 (3.1) ends with a `## Skills` list, one line per skill: `- name: description` (about 45 tokens each). It shows only the skills this chat can use, so `delegation` is in Mother only, and a skill whose `load_with` tools are all missing from this build is left out (TASK-011). It changes only when skills are added or removed.
  2. **`load_skill(name)`:** the agent loads a skill when it needs one. The text arrives as the tool result, never cut to a preview (3.7), and ends with the list of extra files. `load_skill(name, file)` returns an extra file like any tool result; it doesn't count as a loaded skill.
  3. **`load_with`:** the first call to one of those tools in a chat also loads the skill, if it isn't loaded yet, and adds its text to the tool's result, also when the call failed. Over the limit it is skipped without an error. It is a safety net for models that don't load a skill on their own, and costs nothing when they do.
     - When `request_schema_change` touches dependent pipelines or views, it also loads `pipelines` and `config-guide`.
  4. **Roles:** a chat can start with skills. Mother passes them in `create_chat(title, role, message, skills, tools, subscriptions, publishes)` (8.6), and the user can add them from the chat header. `skills` is optional: the new chat has its own skill list, so it can load a skill Mother missed.
- **Staying loaded:**
  - The chat's loaded skills are stored in `chats.skills`.
  - At the next cut of the history window (3.6), they move into block 1, after the role, so they survive cuts. Block 1 changes only at cuts, which keeps the cache valid in between.
  - The skill's text is stored as a `skill_text` notice after its chip, not in the tool result, and is joined to the result when the request is built. After the cut, the results kept in the window have a stub instead, `[skill sql: moved into the system prompt]`, so the text isn't sent twice; a `load_with` result keeps the tool's own output. In-turn trimming (3.7) stubs a `load_with` result like any other and keeps the skill's text (TASK-009).
  - **Unloading** (TASK-033): at a cut, a skill whose loading turn has left the window leaves block 1 when no turn in the window loaded it again or called a tool of its `load_with`. A skill no turn loaded, such as one from a role, stays. `load_skill` or a `load_with` tool brings it back.
  - Starting limit: 6 skills or 10,000 tokens per chat. Beyond that, `load_skill` returns an error that lists what is loaded.
  - *Clear* (8.6) keeps the loaded skills, like the role.
  - **Rewind** (8.3): the skills go back to those loaded at the end of the kept turn: skills loaded in the dropped turns are unloaded, and skills that left block 1 at a cut in them come back. The next request is a cut, so block 1 matches. *Undo rewind* puts back the skills it replaced.
- **Subagents:** `subagent(task, inputs, background, skills)` starts with those skills loaded. The schema agent (8.2) is a subagent with `database-design` and `migrations`.
- **Shown:** a loaded skill is a chip in the chat, `Skill loaded: migrations`. It is a `skill_loaded` notice in the tool message, which isn't sent to the model. The `skill_text` notice is not shown.
- **Skills and memory:** memory holds facts and intent and is always in the context (3.3). Skills hold procedures and are loaded when needed.

**Built-in skills (v1):**

| Skill | Content | `load_with` |
|---|---|---|
| `config-guide` | Views (table, chart, stat and form), filters, formats, actions and row actions, page rows and blocks (5), with examples, and when to delete one | `save_view`, `save_page`, `delete_config` |
| `pipelines` | Steps, expressions, `for_each`, schedules, dry runs (6). It says to write `timezone` whenever the user names a zone, and to tell the user when the source differs from what they described (TASK-099). The description says to load it for anything that runs on a schedule | `save_pipeline`, `dry_run` |
| `database-design` | Tables, keys, annotations, when to widen a table (8.2 guidelines) | – |
| `migrations` | Migration steps, destructive changes, updating dependents (7.5, 8.2) | `request_schema_change` |
| `sql-queries` | The SQLite dialect, window functions, the SQL guard rules (2.2) | – |
| `web-research` | Search sources, feeds, untrusted content (3.7, 6.5) | `web_search`, `read_feed` |
| `delegation` | Mother's delegation guidance v1 (8.6) | – (always loaded in Mother) |
| `desktop` | Desktop control (8.10): other tools first; for a general web search with no search provider, or when search fails, ask for a browser window and search there, saying why (6.5); name the app; look first and pick elements by name; decline consent; stop at a CAPTCHA; end the session. Shown only while the Settings switch is on | the five `desktop_*` tools |

**SPIKE-025 results** (the SPIKE-021 guide v2 split into skills, on the three development models):
- Models loaded the right skill before every first write (60/60 runs) and never loaded one they didn't need.
- No model loaded `web-research` before searching (0/12), and only one loaded `sql-queries` to explain a failed query. `load_with` covered the web case in 6/6 runs.
- Configs were as valid as with the whole guide on nemotron and glm. gemma did worse on the "add ETH" migration task (valid 0/2 against 2/2); the scenario runner (8.4) rechecks this with at least 5 reps before Phase 2.
- The first request of a turn drops from 4.3–4.7k tokens to 1.7–2.2k. Chats that need no skill cost 54–61% less.
- Mother picked the right skills for single-purpose roles (12/12) but missed one skill for combined roles (e.g. `pipelines` for "watch gold news daily"). The descriptions above were reworded for this; the scenario runner rechecks them.

**Phases:** the skill format, the skill list, `load_skill`, `load_with` and `config-guide` in Phase 1; the schema agent on skills in Phase 2; skills in `create_chat` and `subagent`, and user and project skills, in Phase 5.

---

### 8.10 Desktop control (SPIKE-039, TASK-035, Windows)

An agent can read and use one window of another app, through [agent-desktop](https://github.com/vercel-labs/agent-desktop) (Apache-2.0), which reads the accessibility tree and acts on elements by reference. v1 is narrow: one window the user picks, in a turn the user started and is watching.

**When it is there:**
- Off by default. A Settings switch turns it on: "Let agents use other apps' windows". While it is off, the tools are not offered. A switch takes effect at the next turn, with a cut (3.6); within a turn a tool switched off stays in the list, and a call to it is refused.
- Only in turns the user started in a chat. Never in pipelines, scheduled runs, subagents or turns the app started.
- Windows only in v1.

**Tools:** `desktop_start {app?, why}`, `desktop_snapshot {full?}`, `desktop_act {id, action, text?, key?}`, `desktop_wait {text | gone, seconds ≤ 20}` and `desktop_end`.

**Picking the window:**
- `desktop_start` shows an approval card (8.8) where the user picks one window, at every level, with no *Always*. The model sees only the picked window's title, never the list.
- **The agent names an app,** by its process name without .exe (`chrome`, `notepad`, `calculatorapp`), never a window title, and says why. Jenab matches it to each window's process name, without case or ".exe". Each window is offered as `title — app`:
  - **One window of that app:** "Let the agent use *Search — chrome*?" with *Allow*, *Deny* (with an optional note) and *Show all windows*, which opens the full list in the same card.
  - **Several:** that app's windows first, the rest folded under *Other windows*.
  - **None,** or an unknown or denied app: "Pick a window for the agent to use", with all the windows unfolded. The card doesn't repeat the agent's app, which is then often a window title or a description ("text editor").
  - **No app named:** the full list.
  - The list scrolls inside the card. The answer is the window picked (a pick grant, `pick:<window id>`) or *Deny*.
- **The card holds still:** while it waits, the chat doesn't follow new content by itself; the user can still scroll. A click counts only on a card that has held still (8.8). In TASK-035 an auto-scroll moved the list under a click and the wrong window was picked.
- These can't be picked: Jenab itself; terminals and shells (Windows Terminal, cmd, PowerShell, pwsh, conhost, wsl, the Run box); Registry Editor, Task Manager, Task Scheduler, the management console, Control Panel and Settings; password managers, also a browser whose title names one ("Google Password Manager"), and a tab that turns into one ends the session; the sign-in, lock, credential and UAC screens; invisible windows. Windows of programs running as administrator can't be reached anyway (UIPI).
- Apps that run commands themselves, such as the Claude desktop app, VS Code or Cursor, are left to the user's pick (decided 2026-11-05).
- **Lock:** the session is locked to the window's id and agent-desktop's process instance, not the window owner's process (a UWP app's frame belongs to ApplicationFrameHost). Every command names the window. When the window closes, the app restarts or agent-desktop no longer lists the window, the session ends and the agent must ask again. An action can do this: Calculator's *Keep on top* turns it into an overlay that agent-desktop doesn't list.
- In a browser, the lock includes the site's origin, taken from the page's document value and checked before each action. A window on a blank page takes the origin of the first site it opens.

**What the agent can do:**
- Element ids are Jenab's own (`3:e12`: snapshot 3, element 12) and only from this session's snapshots.
- Actions run without taking the pointer or focus: click, set value, toggle, expand, collapse, select.
- The text of a set value goes to agent-desktop on standard input (`--stdin`), never in its arguments, which other programs can read in the process list; a text with a NUL character is refused. An option's name for select and the text of `desktop_wait` come from the screen and stay in the arguments: agent-desktop has no `--stdin` for them.
- A ref acts only if agent-desktop proved it unique in the window when the snapshot was read, and exactly one live element matches it now. Otherwise nothing is sent (`AMBIGUOUS_TARGET`), and the model is told to take a new snapshot and, if the element is refused again, to use another one. A snapshot cut short says its ids may be refused.
- Keys: Return, Escape, Tab and Backspace, without combinations, sent to the app without taking the foreground; no real typing in v1. A key goes to the element that has focus in the app, so before a press Jenab checks that it is inside the locked window, and the result says where the key went. The first key press in a session asks in a card, at every level; later ones ask at Strict, like any action.
- No clipboard in v1.
- **Consent is never accepted:** a click on a button that accepts cookies, terms or other consent ("Accept all", "Alle akzeptieren", "پذیرش همه") is refused, with a message to decline or to stop and tell the user. Declining is allowed, and so is a button whose name also declines ("Don't accept", "Nicht akzeptieren"); a name of 60 characters or more is text, not a button. In SPIKE-039 both models clicked accept first in 5 of 6 Google searches, then declined.
- **CAPTCHAs:** a CAPTCHA or "unusual traffic" page ends the session and tells the user. Jenab never solves or avoids one.
- **Password fields** are refused: an element with the `secure` state (in the snapshot, or read again just before the action), or with a name such as password, PIN, passcode, or a verification, one-time or security code, in English, German and Persian (such as "رمز" and "گذرواژه"); a plain "Code" field is allowed unless it is `secure`. A secure field found after an action ends the session.

**Approvals** (8.8):

| Step | Strict | Standard | Auto |
|---|---|---|---|
| Picking the window | Ask | Ask | Ask |
| Snapshots and waits | — | — | — |
| An action | Ask each time | — | — |
| The first key press in a session | Ask | Ask | Ask |

**Screen text is untrusted,** like a web page (3.7): it marks the turn for the Auto rule (8.8) and the memory chip (3.3), and block 1's line on untrusted content covers it.

**What goes to the model:**
- A compact snapshot, one line per element: `- button "Send" [3:e14] (disabled)`. Interactive elements by default (`full` for all), at most 400 lines.
- In a browser, only the page, read to a depth of 40 (agent-desktop's default of 10 hid Google's results), plus the address bar as its origin, not the full URL: a `file://` URL carries the Windows user name. Tabs, profile and bookmarks stay out. Jenab waits until the page has children; a cold browser can report an empty page as complete.
- After each action, one line on what changed, e.g. `Display is "4,827"`.
- Older snapshots become stubs: `[snapshot 3 of "Calculator" — replaced by a newer snapshot]`. The chat keeps the full text.
- No screenshots in v1.

**Limits:** a session ends after 10 minutes, at `desktop_end`, at *Stop* or when the turn ends. A chat's session also ends at *Clear*, a rewind or its undo (8.3) and when the chat is deleted, since sessions are kept by turn number and those numbers come again. The chat shows each step as a tool chip with the action, the element id and the lengths of any text, not the text; the app log keeps the same, lengths and times only. The chat's history keeps the full results, which the model needs.

**How Jenab runs it:**
- agent-desktop's command-line program as a child process, not its library: it pins refs to a window, has `find` and `wait`, and a hung call can be killed. The library reads the app's focused window and blocks one shared thread when a call hangs (SPIKE-039).
- The program ships in Jenab's installer, pinned to a version and checked against its SHA-256 before each start, with its Apache-2.0 NOTICE. Nothing is downloaded at run time.
- Pinned to 1.2.0 (TASK-039), envelope version 2.6. Jenab never starts an agent-desktop session, so its cursor overlay (opt-in per session) never draws, and the runner drops every `AGENT_DESKTOP_*` variable, so one set outside can't turn it on. agent-desktop's own MCP server (`agent-desktop mcp`) is not used: its tools have none of these rules (8.7).
- No console window. A call is killed after 15 s, or 30 s for a session's first snapshot.
- Its state folder is `agent-desktop` under Jenab's fixed app folder (`%LOCALAPPDATA%\Jenab`, next to the settings and logs), not the data folder, which can be moved or synced. Jenab makes it with access for the user and SYSTEM only, and refuses to start agent-desktop if the folder inherits access or grants anyone else (Administrators allowed).
- The program goes next to `Jenab.exe` (`build/agent-desktop/` has its license, NOTICE and version); it is not in git.
- **Help:** the `desktop` skill (8.9) comes with the tools.
- The same tools and rules for every model (1).

### 8.11 Desktop macros and recipes (SPIKE-040)

An agent can save what worked in a desktop session (8.10) and reuse it, so a task it has done before takes a few requests instead of many. Built in TASK-038.

- **Macro:** steps Jenab replays in the picked window without the model, which gets only the result and the log.
  - **Jenab records the steps,** not the model: each action the guards allowed and the app received, each wait that found its text, and the steps of a replay before it failed, by role and exact name. In SPIKE-040 only 2 of 8 macros the models wrote replayed; all 5 recorded ones did.
  - `desktop_save_macro` gives a name, a one-line description, the values that change as params with the value used this time (`query=…`), what to log, and the numbers of recorded steps to leave out. Jenab puts `{query}` where the value was, folds keypad clicks that spell a value into one step, makes a decline click optional, and refuses a param whose value is in no step.
  - A step finds its element by role and name (a name can have alternatives, such as `["Search", "Suche"]`), then clicks, sets a value, toggles, expands, selects or presses a key from 8.10's list, or waits for a text. Optional steps cover a dialog that may not appear; log steps record what an element shows. 1–40 steps, no loops or branches.
  - **The log is checked:** each log step must match an element in the session's last snapshot or the window now, and one with no name must be an element whose text the last action changed (`log button` would match every button); the others are left out with a note. With no log step left, Jenab logs the elements whose text the last action changed, by the part of the name that stayed ("Display is" of "Display is 72"), never the window.
  - **The same save again** (the same steps and params, or a recipe with the same text) saves nothing and says "Not saved again … run it with desktop_run_macro". It counts as a save for the reminder.
  - **A replay** keeps every 8.10 rule: the picked window and its lock, the deny list, consent, password and key rules, and the CAPTCHA stop. A replay that fails returns the failed step, the steps before it, the log and a snapshot, and the agent carries on by hand. Saving again keeps the old names as alternatives, and a new version of a macro that has worked must keep its params.
  - **Age:** a macro that last worked more than a day ago says so in its replay result ("last worked 3 days ago: check the window"), and the agent checks with a snapshot. The list doesn't show the age: in SPIKE-040 a model skipped old macros when it did.
- **Recipe:** two to five sentences on how to do a task in an app; the model follows it and still checks each step. They cost little but saved nothing measurable in SPIKE-040, so they are hints, not a shortcut. Jenab ships two: Calculator and a web search in a browser. The agent adds its own, up to 1,200 characters; recipes for any browser are kept under `browser`. A list names each recipe once: the user's first, then the agent's, then the shipped one.
- **Saved without asking:** the chat shows a notice with the steps or text, *Undo* and *Edit*, like memory saves (3.3). *Undo* of a new version puts the old one back as it was, with its run counts. Once per session, an agent that acted and saved nothing gets one reminder before it answers, with one more request for it. A save in the answer to the turn's last request still runs (`Spec.AtLimit`): it is local and needs no further request.
- `desktop_start`'s result lists the macros and recipes for the picked app (and site). Tools: `desktop_run_macro {name, params}`, `desktop_save_macro`, `desktop_save_recipe {name, text}`, only inside a desktop session.
- **Approvals:** at Strict a replay asks once, in a card listing its steps with the params filled in; the first key press still asks (8.10). At Standard and Auto, no card.
- **Stored** in `registry.db`, app-wide like user memory: `desktop_macros`, `desktop_recipes`, `desktop_saved_changes` (for *Undo*) and `desktop_macro_runs` (the last 20 replays, lengths only).
- **Removal:** a macro after 3 failed replays in a row or 90 days unused; an agent's recipe after a year unused; shipped recipes and ones the user wrote or edited, never (a Jenab update replaces shipped ones by name); *Undo* rows after 30 days.
- **Settings › Desktop** (Windows only) lists them per app, with steps, params and the last 5 runs, and what was removed in the last 30 days. Macros can be edited (steps as JSON, checked as a save is) or deleted; recipes written or edited. The user's edit of a shipped recipe is their own copy.
- **Screen text stays untrusted:** a macro's element names come from the screen, so every macro is marked untrusted; params come only from the model's call.

### 8.12 Jenab as an MCP server (SPIKE-049)

Other agents on this computer, such as Claude Code or Claude Desktop, can read a project over MCP. Decided on 2026-12-06 from SPIKE-049; built in TASK-085 (reads) and TASK-086 (writes).

- **The bridge:** `Jenab.exe mcp` is a stdio MCP server that the client starts.
  - It opens no window, takes no lock and opens no database. It branches off in `main()` right after the checks for a query worker (2.2) and a page worker (3.7), before the single-instance lock.
  - Each tool call goes over a named pipe to the running app, which answers with the same services and limits as the agent's tools. So the guard, the single writer, the change log, undo and live updates stay in one place.
  - It is built on the official `modelcontextprotocol/go-sdk`, the SDK of 8.7.
- **Off by default:** *Settings → General → Other apps (MCP)*: *Off*, *Read only* or *Read and change* (`mcp` in `config.yaml`, TASK-087). It replaces TASK-085's `mcp_server` and TASK-086's two write switches; on first start the old values map to it: the read switch off is *Off*, on with no write switch is *Read only*, and any write switch on is *Read and change*.
  - The old keys are removed when the app starts; an older build reading the new file ignores the new keys and treats MCP as off. Moving from TASK-086, any project's write switch on gives *Read and change* for every project.
  - A project can be kept from other apps in its own settings: *Other apps can use this project*, on by default (`mcp_off`, a list of project IDs in `config.yaml`; if it can't be read, or has an entry that isn't a project ID, other apps are off, 2.1). Off leaves it out of `list_projects` and refuses every call on it. `create_project` with a name only such projects have is refused without naming them. IDs of projects that are gone stay in the list, since a project folder put back keeps its ID.
  - The setting shows the command to add Jenab to Claude Code, with the app's own path quoted for the shell it names: PowerShell on Windows (single quotes), bash or zsh elsewhere.
  - It takes effect without a restart. Turning it off disconnects connected clients until they reconnect.
  - While it is off, the app creates no pipe, the bridge still lists its tools, and a call says how to turn the setting on. A settings file that can't be read counts as off, as it does for the app.
  - While it is on, the app retries its pipe with backoff (250 ms up to 10 s) if it can't create it, and *Settings* shows why.
  - Opening a closed project for a client doesn't change the recent-projects list or the activity feed.
  - A form that needs a host not approved yet is refused before its card; it is saved in a chat, which asks (6.7).
- **The pipe (Windows):**
  - Name: `\\.\pipe\jenab-mcp-<hash of the user's SID and the data root>`, so a scratch data root never meets the user's.
  - Security: owned by the current user, with a DACL for that user only and a medium label that blocks reads and writes from lower integrity (`O:<user>D:P(A;;GA;;;<user>)S:(ML;;NRNW;;;ME)`). Remote clients are rejected, and the first instance is created with `FILE_FLAG_FIRST_PIPE_INSTANCE`.
  - The bridge refuses a pipe whose owner isn't the current user, and opens it with `SECURITY_IDENTIFICATION`.
  - Overlapped I/O on both ends: on synchronous handles, a cancel can block until the call ends (SPIKE-049).
  - There is no token and no TCP port. macOS and Linux use a Unix socket in the data root, mode 0600, with an owner check.
- **One connection per call:** one JSON request and one answer.
  - Closing the connection stops the call in the app, so a client's cancel (`notifications/cancelled`) or timeout stops its query.
  - A connection must send its request within 5 s, and a request is at most 256 KiB; a larger call gets an error that says so.
  - At most 64 connections wait for their request, 64 calls run and 64 watches stay open. Past that, a connection is refused, and the bridge never reads a refusal as the app being gone.
  - A watch connection, tried every second from the bridge's start, tells the bridge when the app quits. The bridge then exits, so it never holds `Jenab.exe` across an update, and the client starts it again on the next call.
  - When stdin closes, calls still running get 5 s to answer.
- **App closed:** `initialize` and `tools/list` answer from the binary, so the tools show. A call returns an error result that says Jenab doesn't answer, because it isn't running or couldn't open its connection (and *Settings* then says why).
- **App quitting:** calls still running are stopped and answered that Jenab is closing. The app waits up to 2 s for those answers before it closes the projects.
- **Tools (read-only):**
  - `list_projects`, `project_card`, `read_memory` (project memory only), `list_views`, `list_pages`, and `read_page(id, filters)`, which runs a page as the page screen does.
  - The agent's own `query`, `describe_table`, `read_config`, `search_history` (project scope), `read_ref` and `search_ref`.
  - Every tool but `list_projects` takes `project`, by name or ID; it may be left out when there is one project.
  - Every result goes through the agent's preview-and-ref rule (3.7).
  - Every result of project data carries `_meta` `jenab/untrusted`. The ones holding rows, messages, memory or file text (`query`, `read_page`, `search_history`, `read_ref`, `search_ref`, `read_memory`) also start with a note that they are data, not instructions. An outside model has none of Jenab's system prompt, so this rule is wider than the agent's.
  - Every read tool has `readOnlyHint: true` and `openWorldHint: false`.
- **Writes (TASK-086):**
  - Allowed: `insert`, `update_memory` (with `expected_revision`), and `save_view` and `save_page` (with `revision`).
  - Also allowed, at the user's request (2026-12-06), so that an outside agent can set up a project from nothing:
    - `create_project(name)`;
    - `create_table(name, columns)`, for a new table only, with column types, NOT NULL, keys and a unique column. It goes through the same checks and migration path as the schema agent's changes (8.2), with the agent-table rules of 2.2.
    - Each of the two asks every time, with no *Always*.
  - Not allowed: changing or dropping a table, pipelines, `bucket_delete` and user memory.
  - Source `mcp:<client>` (2.5), from the client's name; it labels the change, it doesn't prove who made it. One call is one change.
  - **Permission for changes** (TASK-087): with *Read and change*, a second choice, *Ask before changes* (`mcp_ask`), works like the permission modes of Claude's apps:
    - **Don't ask** (the default): writes run at once. Each is still a change with source `mcp:<client>`, listed with *Undo* below.
    - **Ask, allow Always:** every write asks with the card below, which offers *Always* for its group; an *Always* in force runs the write with no card. A *Once* given while an *Always* is in force is recorded under its own kind (`<kind>:once_kept`), so the *Always* stays; that card's *Deny* reads "Deny (ends the earlier Always)".
    - **Ask every time:** every write asks with *Once* or *Deny*. Earlier *Always* decisions are kept but not used, and count again when the choice goes back to *Ask, allow Always*. Answers are recorded under `<kind>:one_write`, so neither a *Once* nor a *Deny* ends an *Always*.
    - It covers every write tool, `create_project` and `create_table` included; when asking, those two offer *Once* or *Deny* only.
    - It is separate from the chat's approval level (8.8). Changing it doesn't answer cards already shown: the user answers them, and under *Don't ask* such a card says it still needs an answer for that write alone.
    - A card's options follow the permission and the *Always* in force when it is drawn, and each change counts a version. An answer to options the user no longer sees is refused with "choose again", and the card is drawn anew.
    - A write reads the permission once, when its call starts: one already running finishes under it even if the user switches to *Ask every time* meanwhile.
  - **Approval in the app, never over MCP:**
    - When the permission asks, a write shows the approval card (8.8) over every screen, with a desktop notification while the window isn't in front, and the Waiting inbox counts it.
    - The options are *Once*, *Always for <group> from apps that call themselves <client>, in this project*, and *Deny* with an optional note. The groups are new rows (`insert`, kind `mcp_rows`), project memory (`update_memory`, `mcp_memory`), and saved views and pages (`save_view`, `save_page`, `mcp_views`). `create_project` and `create_table` offer *Once* or *Deny* only.
    - Every check runs before the card shows, and a write that changes nothing ends without one.
    - The call waits with no transaction held. After 5 minutes it returns "Not written yet", saying the write waits for approval in Jenab. The card stays open for 30 minutes.
    - The same call again (same client, tool and arguments, compared as JSON values) joins that card, or gets the answer given meanwhile if it still holds: not given at another level, and for an *Always*, no newer decision on its group. The write runs at most once, and only inside a call, so the client always learns its result.
    - At most 8 cards wait per client name and 16 in all; past that a write is refused with a text that says so.
    - No MCP tool can answer, list or change approvals.
  - **Undo:** there is no turn. Instead, *Project settings → Changes from other apps* lists them by client and time, each with *Undo*, or *Redo* once undone (`UndoChange` by change ID, with the usual conflict rules). A new table has no *Undo*; its row says how to remove it.
  - **Tables changed:** after any row write, undo or migration, the app sends `project:tables` with the tables written, foreign-key cascades included. 250 ms later the open pages rerun only the blocks whose queries name a written table, and blocks that failed; a burst runs them once, and a write never closes a page. Forms and the agent use it too.
  - **Settings** save only what the screen changed (a three-way merge), so a change made meanwhile, such as a project created over MCP, isn't lost. (TASK-086 had a writes switch per project and a create switch; TASK-087 replaced them with the one setting above.)
  - Two more read tools: `config_guide` (the YAML guide the agent's prompt carries, with only tools offered over MCP) and `validate`.
  - A table meant for re-runs needs a stable key. A listing page's links may change or be missing, so such a table matches on what identifies an item, such as title and institution: `create_table` takes `match_on`, and `insert` takes `on_conflict` (2.2, 8.1, TASK-088). The tool descriptions say so to every model alike.
- **Not in v1:**
  - User memory, which spans projects (an outside agent has its own memory).
  - Streamable HTTP, SPIKE-049's option B: it needs a port, a token copied into the client, and Host and Origin checks.
  - Changing or dropping tables, and pipelines. An outside agent re-checks a site when asked; scheduled tracking comes with pipelines (Phase 4).

---

## 9. Full example — Bitcoin project

### 9.1 Tables (created by the schema agent)

```
btc_prices(date TEXT PRIMARY KEY, price REAL, _run_id TEXT, _fetched_at TEXT)
btc_news(url TEXT PRIMARY KEY, date TEXT, title TEXT, reason TEXT, _run_id TEXT, _fetched_at TEXT)
watch_keywords(id INTEGER PRIMARY KEY, keyword TEXT NOT NULL UNIQUE)
```

### 9.2 Pipeline

The price URL and the feed URLs are placeholders. The published example project uses a keyless public price API and suggests 2–3 crypto news feeds, which the user can change. News comes from feeds, not web search, so the example works without any key except the LLM's (SPIKE-020). Later, `web.search` with `source: news` (GDELT) can be added as a second, best-effort source.

```yaml
version: 1
id: daily_btc
description: Daily BTC price and the 5 news items most likely to affect it
trigger:
  schedule: "0 8 * * *"
  timezone: UTC
  catch_up: once
  manual: true
steps:
  - id: price
    use: http.get
    with:
      url: https://api.example.com/btc/daily

  - id: save_price
    use: db.insert
    with:
      table: btc_prices
      on_conflict: update
      row:
        date: ${{ today() }}
        price: ${{ steps.price.json.close }}

  - id: keywords
    use: db.query
    with:
      sql: SELECT keyword FROM watch_keywords

  - id: news
    use: feed.read
    with:
      urls:
        - https://news.example.com/crypto/rss
        - https://markets.example.org/feed.xml
      match: ${{ map(steps.keywords.rows, .keyword) }}
      since: 1d
      limit: 40

  - id: top5
    use: llm.select
    with:
      items: ${{ steps.news.items }}
      count: 5
      instruction: Pick the items most likely to affect the Bitcoin price today.
      add: { reason: string }

  - id: news_rows
    use: transform.map
    with:
      items: ${{ steps.top5.items }}
      fields:
        url: ${{ item.url }}
        title: ${{ item.title }}
        reason: ${{ item.reason }}
        date: ${{ today() }}

  - id: save_news
    use: db.insert_many
    with:
      table: btc_news
      on_conflict: skip
      rows: ${{ steps.news_rows.items }}
```

### 9.3 Views

```yaml
version: 1
id: btc_price_table
title: Bitcoin price
type: table
query: |
  SELECT date, price FROM btc_prices
  WHERE date >= :from_date
filters:
  - { param: from_date, control: date, label: "From", default: "today-90d", required: true }
default_sort: { field: date, direction: desc }
columns:
  - { field: date, label: "Date", format: date }
  - { field: price, label: "Price", format: currency, format_options: { currency: USD } }
actions:
  - { label: "Refresh now", run_pipeline: daily_btc }
```

```yaml
version: 1
id: btc_price_chart
title: Bitcoin price chart
type: chart
chart_type: line
query: SELECT date, price FROM btc_prices
x: { field: date, label: "Date", format: date }
y:
  - { field: price, label: "Price (USD)" }
```

```yaml
version: 1
id: btc_news_table
title: Bitcoin news
type: table
query: SELECT date, title, reason, url FROM btc_news
default_sort: { field: date, direction: desc }
columns:
  - { field: date, label: "Date", format: date }
  - { field: title, label: "Title", format: text }
  - { field: reason, label: "Why it matters", format: text }
  - { field: url, label: "Link", format: url }
```

```yaml
version: 1
id: btc_today
title: Today
type: stat
query: |
  SELECT price, price / LAG(price) OVER (ORDER BY date) - 1 AS change
  FROM btc_prices ORDER BY date DESC LIMIT 1
value: { field: price, format: currency, format_options: { currency: USD } }
change: { field: change, format: percent }
```

```yaml
version: 1
id: keyword_list
title: News keywords
type: table
query: SELECT id, keyword FROM watch_keywords
default_sort: { field: keyword, direction: asc }
columns:
  - { field: keyword, label: "Keyword", format: text }
rows_from: { table: watch_keywords, key: id }
row_actions:
  - { label: "Delete", delete: true, confirm: true }
```

```yaml
version: 1
id: add_keyword
title: Add news keyword
type: form
fields:
  - { field: keyword, label: "Keyword", control: text, required: true }
submit:
  action: insert
  table: watch_keywords
```

All six views are shown on the `bitcoin` page in 5.9. Its `from_date` filter binds to `btc_price_table`, whose own filter is then hidden.

### 9.4 Project memory after setup

```yaml
goals: Track the daily Bitcoin price and the news most likely to move it.
preferences: Update every morning at 08:00 UTC. Prices in USD.
```

The list of keywords is not in memory; it is data and lives in `watch_keywords`.

### 9.5 Adding Ethereum

The user says *"also track Ethereum."* The schema agent returns `needs_approval` with this plan:

1. Create `coins(symbol TEXT PRIMARY KEY)` with `BTC` and `ETH`.
2. Create `prices(coin TEXT, date TEXT, price REAL, _run_id TEXT, _fetched_at TEXT, PRIMARY KEY (coin, date))` and copy all `btc_prices` rows with `coin = 'BTC'`, keeping `_run_id` and `_fetched_at`.
3. Rebuild `btc_news` with `coin TEXT NOT NULL` and the key `(coin, url)`, setting `coin = 'BTC'` for existing rows in the mapping, then rename it to `news`. The new key lets one article be stored for both coins. There is no column default; the pipeline sets `coin` on every row.
4. Update the pipeline:
   - The price step runs once per coin, with `for_each` over the rows of a `db.query` on `coins`.
   - The feeds' `match` also includes the coin names.
   - `llm.select` adds a `coin` field next to `reason`, and `transform.map` puts it in each row.
5. Update the views:
   - The price table and chart read from `prices`, with a coin filter (`options: { query: "SELECT symbol FROM coins" }`). The chart uses `series_by: coin`.
   - The news table reads from `news` and shows the coin.
   - `btc_today` reads from `prices` for one coin.
   - The `bitcoin` page gets a page filter `coin` (`options: { query: "SELECT symbol FROM coins" }`), which binds to every block that has `:coin`. Its rows don't change, because it only points to views.
6. Drop `btc_prices` (destructive, hence the approval).

As migration steps (8.2), items 1–3 and 6 are seven steps: `create_table` + `insert_rows`, `create_table` + `copy_data`, `rebuild_table` + `rename_table`, and `drop_table`. Items 4 and 5 are dependent updates (one pipeline and three views), sent in the same request.

With `widen_table`, items 2 and 3 are one step each: widen `btc_prices` by `coin` to `prices`, and `btc_news` by `coin` to `news`. Nothing is dropped, but both keys change, so the user still approves (P2-07).

After approval, a snapshot is taken, and the seven steps and the dependent updates run in one transaction (7.5). Nothing already collected is lost.

---

## 10. Validation before saving

Every view and pipeline passes these checks, in order:

1. **Parse** the YAML (JSON is YAML too) and check it against the format's JSON Schema.
   - The loader refuses anchors, aliases, merge keys, tags, duplicate keys, NaN and infinity, leading zeros, a second document, nesting over 64 and files over 256 KiB. `8.0` reads as the whole number 8.
   - The ID is checked in NFC; views and pages share IDs, so a page's ID can't be a view's.
   For **pages**, also check that:
   - every row has 1–4 blocks, with spans adding up to at most 12 and at least 1 column left for each block without a span (5.9), also inside cards; no card inside a card
   - every page filter binds to a parameter of at least one block
   - every `filter` block names a page filter, and each page filter is shown at most once
   - tones are from the list in 5.11
   - a missing `image` key is a warning, since a pipeline may create it later
2. **Step check** — every `use` exists in the catalog, and every `with` matches that step's input schema.
3. **Reference check** — every `steps.<id>` points to an earlier step; every `inputs.<name>` is declared; every `connection` exists and has its key in the keychain; every page's `view`, `button` and action target exists; every `open_form` names a form view and every `open_page` a page; every `run_pipeline` target exists (until pipelines can be saved in Phase 4, every `run_pipeline` fails); form fields for `run_pipeline` match the pipeline's declared inputs.
4. **Schema check** — every table and column used by `db.*` steps, forms and `rows_from` exists in the project database; no `_jenab_*` table is referenced; every `NOT NULL` column without a default is covered by a required form field or a checkbox; an `update` form has `load`, which uses only `:key`, and doesn't list the key column as a field; `image` and `file` formats and `file` controls use object-reference columns.
5. **SQL check** — every query first passes the text check (2.2, layer 1), and only then is prepared with SQLite (without running it) to catch syntax errors and unknown columns and to run the EXPLAIN check (layer 2). View `columns[].field`, `x`, `y`, `series_by` and the `stat` fields are checked against the **result columns of the prepared query**, not against table columns, so aliases like `AVG(price) AS avg_price` work. They are matched as written, so `Date` is not `date`.
   - Only `:name` parameters are bound; `?`, `@name` and `$name` fail. A `:name` with no param or filter is a warning, since a page filter may bind it.
   - A table query's outer `LIMIT` and `OFFSET` fail, and its `ORDER BY` is a warning (5.3).
   - An `image` or `file` column must come straight from an object-reference column, in every arm of a compound `SELECT`.
6. **Expression check** — every expression compiles with the allowed functions; type errors are reported where types are known. `{{ … }}` without the `$` is an error on a save and in `validate`, but not at a run, nor in the check that marks a saved config broken (TASK-094).
7. **Trigger check** — cron expressions parse, and time zones are valid IANA names. Until the scheduler's parser (P4-10), a schedule is a strict 5-field cron or one of the lower-case `@` macros, with no surrounding space.
8. **Network check** — literal hosts (6.7) are listed, and those not approved yet are asked for in one card before the save; an invalid config asks for nothing; `api.get` paths stay on the connection's host; only `http` and `https` URLs.
9. **Optional dry run** — see 6.8.

All errors are returned together, each with its path, so the LLM can fix everything in one attempt. At most 50 errors are listed, then "and N more errors; fix these first"; warnings are capped at 50 apart (P3-02).

**Repair loop** (SPIKE-021). It is the same for every model (1).
- **Rounds:** after a failed save, the agent gets at most 4 more attempts per config in the turn. Then it stops and shows the user the remaining errors.
  - The count is per tool and config ID (the parsed YAML's `id`, in NFC) within a turn, or within a subagent run. A successful save starts it again.
  - The fifth failure says it was the last try, and a sixth save is refused unchecked. A save refused for its `revision` doesn't count.
  - `validate` has no limit of its own: the request cap bounds it (P3-03).
- **Measured:** 50 % of configs from the free test models were valid on the first try, and 81 % after repairs. Every run that hit the limit was repeating the same error.
- **Hints:** YAML errors carry a fix hint, e.g. "quote this value: it contains `: `".
- **Early stop:** if a turn ends right after a failed save that wasn't retried, the orchestrator adds one notice: "save_pipeline daily_btc failed validation (3 errors) and was not saved. Fix and save it, or tell the user why not." This happens at most once per turn, and once per subagent run, before the run answers.
- **Network check:** a `web.search` with `source: web` fails validation when no search provider is set up (6.5).

**Schema check** (SPIKE-013):
- **Validator:** JSON Schema 2020-12 with `santhosh-tekuri/jsonschema/v6`, `AssertFormat()` on, and custom formats `cron`, `iana-tz`, `go-duration` and `http-url`.
- **Which errors:** only the leaf errors are kept, and a failed `anyOf` counts as one error.
- **Where each error points:**
  - Unknown fields, missing fields and wrong whole objects point at the key.
  - All other errors point at the value.
- **Message form:** `line 4:13 trigger.schedule: '0 8 * *' is not valid cron: needs 5 fields`.
- **Checked in Go instead:** unique step IDs, `propertyNames` (which v6.0.3 reports with a wrong path), the 12-column span sums, one action per button, row action or action, `select` options and defaults, and date defaults (`today-90d`, `start_of_month`, an ISO date). Warnings (for example, `ORDER BY` in a table query) are returned too but do not block saving.

---

## 11. Not in v1

- A built-in keyless web search (SPIKE-020: none that is allowed worked)
- UI code written by the LLM; pages are configs only (5.9)
- A drag-and-drop page editor (the user asks the agent to change a page)
- A translated UI or a mirrored right-to-left layout; only right-to-left text is supported (5.8)
- `http.post`, and connection auth other than a key in a header or query (e.g. OAuth)
- Parallel branches (`depends_on`) and a visual pipeline editor
- Event triggers (e.g. run when a table changes)
- SQLite triggers, SQL views and virtual tables in agent tables
- Agent-written DDL (migrations are structured steps, 8.2)
- Schema graph view (planned for v1.1)
- Pipelines that read or write across projects
- Team or multi-machine access to the same project
- S3-compatible remote bucket backends and presigned links
- Editing files in the workspace and running commands (Phase 6, 8.5)
- MCP tools in pipelines (planned for v1.1), and MCP resources, prompts and sampling (8.7); Streamable HTTP and user memory for Jenab's own MCP server (8.12)
- A gallery view for images
- `script.starlark` and the GDELT news source (later, 6.5)
- Automatic *Refresh memory*, e.g. when a chat goes idle or at a cut once enough unread turns build up
- Semantic recall: embeddings, `index.db` and `bucket_search` (later, Gate 1 R-124 to R-127; 2.9, 4.9)
- Plan first as an approval check (SPIKE-035). Later, a plan feature: the agent decides when a task needs a written plan and keeps it with a `plan` tool; to be investigated in its own spike
- A built-in embedder (SPIKE-033). Later perhaps a separate helper program on ONNX Runtime, so only the helper needs cgo and the app keeps none (N-51)
