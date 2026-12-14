# TASK-088 report: match columns

## Summary

A table can name match columns (`match_on`). Jenab folds their values into one match key per row and keeps the keys in its own table, so a table holds at most one row per item, however a re-run spells it. `insert` gains `on_conflict` (error, skip, update), compares rows on the match key, and lists possible duplicates. `create_table` (schema agent and MCP) takes `match_on`, and a new migration step `set_match_on` sets, changes or removes it. The PhD scenario now matches on title and institution, with no hand-folded `key` column. A Persian item spelled with the Arabic letter forms, other digits and no ZWNJ on the second page is still found again.

No new dependency: `golang.org/x/text` (v0.43.0) was already a direct dependency in go.mod.

## Review fixes (Main-Session's review of 15fd6f0)

| Item | Fix | Tests |
|---|---|---|
| M2: folding removed every combining mark | Marks are removed only after a Latin, Greek or Cyrillic letter, plus Arabic harakat (U+064B–U+0652, U+0670) and Hebrew points (U+0591–U+05C7). The madda, hamza, Japanese voicing marks and Indic vowel signs stay. | `TestFoldMarks`: かん/がん, कि/की/कु/क, آب/اب, أمل/امل and مسؤول/مسوول stay apart; é/e, Café Crème and كَتَبَ/كتب fold together. `TestFold` has Greek, Cyrillic and Hebrew cases. |
| M3: with skip, a unique or key clash failed the whole call | With match columns, a row whose match key is new but whose unique columns or primary key hold another row's values (a row there, or an earlier row of the call) counts as there with skip. The result says by which column ("rows[0] by the same link, not by the match columns"), and lists the row there as a possible duplicate ("rows[0] wasn't added: it has the link of the row [1] there…"). With error and update, the call fails with a text that names the column and says it isn't the match key. | `TestInsertMatchedTakenValues` (each mode, the plan, a clash within the call), `TestInsertTakenAndInCall` (tool text) |
| L1: an MCP noop could race another writer | The no-card insert now runs through `store.InsertUnchanged`, which plans again in the write's own transaction. If the rows would now add or change one, it writes nothing and returns `ErrWouldWrite`. The MCP write then prepares again and goes the way of any write at the permission level (TASK-087): under `never` it writes, under `always` and `every` it asks. | `TestInsertUnchanged` (store), `TestMCPQuietInsertAsksIfRowsChanged` under `never`, `always` and `every` (a test hook deletes the row between the plan and the write; under `never` it writes, under the others a card comes and nothing is written before the answer) |
| L2: the 80% rule was Jaccard | Close now means at least 80% of the words of the value with fewer words are in the other (the overlap coefficient). That covers "one holds the other". The word index's prefix filter was changed to match: it looks a value up both ways, since either side may have fewer words. | `TestClose` (4 of 5 is close, 3 of 5 and 7 of 10 aren't), `TestIndexFindsWhatCloseFinds` |
| L3: rows of one call weren't compared with each other | Possible duplicates now also pair rows added by the same call ("rows[2] and rows[1] of this call differ in title; both were added"), using the word index for groups over 64 rows. Over MCP the check runs twice, in the plan and in the write, in separate transactions, so the plan's result isn't reused (the table may change in between). Each run costs about 13–51 ms for 50 rows against a 10,000-row table (see 3). | `TestPossibleDuplicatesInCall` (a small group, and 100 rows in one group) |
| L4: request keys built in Go could differ from stored keys | SQLite now computes a request's key parts in the same transaction, as the value would be stored and then read with `CAST(… AS TEXT)`. The column's affinity is applied, and a column the row leaves out gets its default. `sqlText` is gone. | `TestRequestKeysFollowAffinity`: INTEGER, REAL, TEXT and BLOB columns with 1, 1.0, "1", "1.0", " 1 ", 100, "1e2", 100.0, 0.1, "0.1", "abc", "0x10" and true. Each value is found again after it is written, and the item counts are what SQLite stores apart. |
| L5: a match column dropped and added again passed | `drop_column` of a match column is refused at that step, not at the end of the migration. A `rebuild_table` that doesn't copy a match column (under its name or through the mapping) is refused at its step too. | `TestMatchColumnDropRefused` (drop then add; rebuild without it then add; `set_match_on` first goes through) |
| L6: match clashes from forms and row actions had no row index | Each logged row now carries the index of the request's row that wrote it. A match clash from `Insert`, `Update` or `InsertMatched` is a `*RowError` with that index, wrapping the `*ConstraintError` (unique, on the match columns). Undo batches have no request rows and still get the `ConstraintError`. | `TestMatchClashNamesRow` (insert row 1; update row 0) |
| Cyrillic й (second review) | The breve (U+0306) after и stays, so й and и fold apart; ё still folds to е. Other letters with a breve, such as Belarusian ў, still lose it. | `TestFoldMarks`: й/и, Йод/иод, Мой/мои apart; ё/е, Ёлка/елка together |
| L7: the ON UPDATE CASCADE note | It was wrong. `cascade.go` refuses a foreign-key action that changes a child's primary key ("the action changes their primary key, by which the change log knows them"), so no child row gets a new key that way. The note is removed. | — |

Also run: `go test -p 2 -short ./internal/agent/` passes, and so does the full suite (see Tests).

## Second review fixes (Main-Session's review of 873328a)

| Point | Fix | Test |
|---|---|---|
| M-A: spacing accents survived folding | NFKC splits `´ ¨ ¯ ¸ ˘ ˜ ˙` and Greek `΄` into a space and a combining mark. A mark with no letter before it in its word (at the start, or after a gap) is now dropped, so `l´Oréal`, `l'Oréal` and `L Oreal` share a key, and `a´` is `a`. | `TestFoldMarks`: l´Oréal/l'Oréal, l´Oréal/L Oreal, a´/a, ¨über/uber together |
| L6: `Fold` wasn't idempotent | Unicode case folding maps Cherokee small letters to capitals, and NFKC then sent them back the other way, so a second fold changed the text (172 code points, all Cherokee). Fold now maps both cases of Cherokee to the capitals, as case folding has them. | `TestFoldIdempotent`: every code point, then 200,000 random strings from a pool of the letters, marks, scripts and spacing accents that Fold treats apart |
| L1: in-call clashes ignored collation and affinity | `takenValues` compares a call's own rows through SQLite, as the unique index would hold them: the column's affinity is applied, a real with no fraction becomes an integer, and NOCASE (lower case, ASCII only) and RTRIM (trailing spaces) are applied. | `TestTakenWithinCallFollowsIndex`: BTC/btc (NOCASE), 1/"1"/1.0/"01" (INTEGER), 2/"2.0" (REAL) and "x"/"x  " (RTRIM) are taken within one call, and the call succeeds under skip |
| L2: Taken wording | `Taken.Other` names the earlier row of the call, or -1 for a row there. Every row of a merged item is recorded, including the later rows that skip folds into it. The result says "not added, as their unique values are taken within the call: rows[3] has the same link as rows[1] of this call", apart from the rows that were there already. | `TestTakenWithinCallFollowsIndex` (merged item, both rows); `TestInsertMatchedTakenValues`; `TestInsertTakenAndInCall` (tool text) |
| L3: generated columns and defaults | A generated column can't be a match column: the end-of-migration check reads `pragma_table_xinfo` and refuses it, naming the columns it is computed from as the way out. A default that changes per call, such as `random()` or `CURRENT_TIMESTAMP`, can't make a stable key: the request's key is computed with that call's default, so the same item sent twice gets two keys. Such a column should not be a match column; nothing refuses it, as a default can't be told apart by its text. | `TestGeneratedMatchColumnRefused` |
| L4: `Update` could miss the row index | Request keys are found among the updated rows by a join in SQLite, comparing them as the `UPDATE`'s `WHERE` did, so `1.0` and `"1"` find the row `[1]`. | `TestMatchClashNamesRow` with the keys 1.0 and "1"; it fails on the old code for "1" |
| L5: a card for a write of nothing | After `ErrWouldWrite`, a second plan that again finds nothing to write runs quietly again. The insert is tried quietly at most twice; after that it asks. | `TestMCPQuietInsertPlannedAgain` (`always`): the row is deleted before the first quiet run and put back before the second plan; no card, nothing written. It fails with one try. |
| L7: the other MCP no-ops | `update_memory` and `save_view`/`save_page` already recheck inside their own write transaction. Both carry the revision they read: `expected_revision` is required for memory, and a config no-op only happens on a live config with its revision given. Every change, a delete included, raises the revision, so a no-op that went stale is refused on the revision and writes nothing. It doesn't come back as a card: the refusal gives the current content or revision, as for any stale edit. I left the code as it is and added a comment and a test hook (`beforeUnasked`, which replaces `beforeQuietWrite`). | `TestMCPNoopWriteRaced` (`always`): memory edited between plan and write is refused with the new content, and memory stays at the other edit; a view deleted between plan and write is refused, and stays deleted |

## Third review fixes (Main-Session's review of 78f3439)

| Point | Fix | Test |
|---|---|---|
| 1: a mark after a digit or symbol was kept | Fold now records the letter before a mark only when the rune before is a letter, so a mark after a digit, a symbol, or at the start of a word is dropped. | `TestFoldMarks`: 5+U+0301/5, №+U+0308/№, x5+U+0301/x5 together |
| 2: Japanese spacing voicing marks | ゛ (U+309B) and ゜ (U+309C) are written as the combining U+3099 and U+309A before NFKC, so か゛ composes to が and ハ゜ to パ. | `TestFoldMarks`: か゛/が and ハ゜/パ together, か゛/か and ハ゜/ハ apart; ゛゜ added to the random pool |
| 3: merged rows and the card count | Under skip, a row that names the same item as an earlier row of the call that isn't stored is now a `Repeat{Row, Of}`, not a `Taken`. `InsertResult.Stored()` gives the rows of There that a stored row found. The text says "not added, as they repeat a row of this call: rows[3] has the same link as rows[1], rows[4] names the same item as rows[1]". The card counts only stored rows as there and mentions repeats apart: "Add 1 row to prices in Coins? 1 of the 3 are there already. 1 repeats an earlier row of the call." | `TestTakenWithinCallFollowsIndex` (Taken for the first row, Repeat for the second); `TestInsertTakenAndInCall` (tool text, with a repeat and a row there by the match columns); `TestMCPInsertCardCountsStored` |
| 4: the card after two quiet tries | If the last plan again finds nothing to write, the card reads "Write the rows of this insert call in Coins? Rows it names changed while it ran, so it adds or updates whatever is missing when it runs, as the call says." It still lists the rows, and the write runs only after an answer. | `TestMCPQuietInsertTwiceRaced` (`always`): the row is deleted before each quiet run and put back before each plan; the card has the new text, and after the row goes again, Once inserts it |
| 5: repeated keys in `Update` | The first index that names a row is kept. | `TestUpdateRowIndexKeys` "repeated": the old code named the last index |
| 6: composite keys in `Update`'s join | The join compares the row values as the `UPDATE`'s `WHERE` does. | `TestUpdateRowIndexKeys` on a TEXT and INTEGER key: 1.0 and "1" for the INTEGER, the same key written two ways (first index), and the integer 1 for the TEXT column |
| 7: the sweep comment | The sweep now covers plane 3 (CJK Ext G and H) and skips only planes 4 to 13, where nothing is assigned. | `TestFoldIdempotent` |

## What changed

- **`internal/matchkey`** (new): `Fold`, `Key`, `Words`, `Close` and an `Index` for possible duplicates. Its tests cover each fold rule.
- **`internal/store/match.go`** (new):
  - the storage format step `matchTables` (step 8);
  - key sync for every write;
  - `InsertMatched` and `PlanInsert`;
  - possible duplicates;
  - the migration checks.
- **`internal/store`** (changed):
  - `changes.go` (every chunked write syncs keys);
  - `undo.go` (undo and redo batches sync keys);
  - `migrate.go` (`match_on` on `create_table`, the new `set_match_on` step, and keys followed through renames, rebuilds and drops);
  - `tables.go` (`Table.MatchOn`);
  - `card.go` (the project card names match columns);
  - `project.go` (the format step).
- **`internal/tool/data.go`**:
  - `insert` takes `on_conflict`;
  - the result text counts rows added, already there and updated, and lists possible duplicates;
  - `describe_table` prints the match columns;
  - `PlanInsert` is exported for the MCP card.
- **Schema agent**: `apply_migration` gains `set_match_on`. The schema prompt, the migrations skill and the database-design skill get the match-columns rule.
- **MCP** (`internal/mcpserver/tools.go`, `internal/app/mcpwrite.go`): `create_table` takes `match_on`, and its description gives the rule. `insert` takes `on_conflict`. A call that would add or update nothing shows no card, if it still writes nothing when it runs. When some rows are there already, the card says how many and asks only about the rest.
- **PhD scenario**: `internal/app/mcpphd_test.go` and the two listings in `testdata/phd`.

## 1. Folding and keys

`matchkey.Fold` does these steps, in order:
1. ゛ and ゜ to the combining voicing marks, then NFKC.
2. Full case fold (so ß matches ss).
3. NFD, then removes:
   - the combining marks after a Latin, Greek or Cyrillic letter (accents);
   - Arabic harakat (U+064B–U+0652, U+0670) and Hebrew points (U+0591–U+05C7);
   - every format character (Cf: ZWNJ, ZWJ, bidi marks);
   - the tatweel.

   - a mark with no letter just before it, such as the acute NFKC splits `´` into, or one after a digit.

   Every other mark stays: the madda and hamza (آ and أ aren't ا), Japanese voicing marks (が isn't か), and Indic vowel signs (की isn't कि). Cyrillic й keeps its breve: it is a letter of its own, not и with an accent. ё folds to е, as Russian text often writes it.
4. Maps ي and ى to ی, ك to ک, Persian and Arabic digits to ASCII, and small Cherokee letters to capitals (so a second fold changes nothing).
5. Turns each run of spaces, punctuation and control characters into one space.
6. Trims, then NFC.

Symbols (`+`, `$`, `©`) are kept. One value takes about 1.2 µs.

- **Key**: the folded match columns joined by U+001F. NULL and "" both fold to "".
- **A key with an empty part**: an empty part matches only another empty part in the same column. So ("PhD in X", NULL) is the same item as ("phd in x", "") but not as ("PhD in X", "North University"). A row whose match columns are all empty gets no key, so it is never matched. Possible duplicates do list the case where a part was empty and is now given (see 3).

**Where keys are stored:**
- `_jenab_match_on(table_name, columns)` holds each table's match columns.
- `_jenab_match(table_name, row_key, match_key)` holds the keys. `row_key` is the primary key as a JSON array, as the change log has it.
- A unique index on `(table_name, match_key)` makes two rows with one key fail inside the write's own transaction.

**The guard**: the `_jenab_` prefix keeps the tables away from agent SQL, views, `describe_table`, `insert` and exports of tables. `TestGuardRefusesMatchTables` checks each by name. The PhD test also checks that an MCP `query` of `_jenab_match` is refused. A project export copies the database, keys included.

### Write paths that keep keys current

| Path | How |
|---|---|
| Agent `insert`, MCP `insert` | `InsertMatched`, through the chunked writer |
| Forms, row actions, view edits (`viewwrite`) | `Insert`, `Update` and `Delete` through the chunked writer, which syncs keys for each chunk's rows |
| Foreign-key cascades | the cascade rows the chunk logs are synced with it |
| Undo and redo | each batch syncs the rows it put back. A put-back that would make two rows one item is reported as a constraint conflict |
| `create_table`, `set_match_on` | keys rebuilt for the table. Refused if rows hold duplicates |
| `rename_column`, `rename_table` | match columns renamed with them |
| `rebuild_table`, `widen_table`, `add_column` (rebuild) | match columns follow the column that copies them, under its name or through the mapping. A rebuild that copies none is refused at its step. Keys rebuilt, since row keys may change with the primary key |
| `insert_rows`, `copy_data` | keys rebuilt for each table a step touched, at the end of the migration. Refused with groups if they now hold duplicates |
| `drop_column` of a match column | refused at that step: remove or change the match columns first with `set_match_on` |
| `drop_table` | its match columns and keys are dropped |

There is no table import or CSV feature yet, so there is no import path to cover. Pipelines (Phase 4) will write through the same chunked writer.

## 2. `create_table` and `set_match_on`

- `create_table` (schema agent and MCP) takes `match_on`, a list of the table's columns. Over MCP, only `create_table` takes it.
- `{"op": "set_match_on", "table": …, "match_on": [...]}` sets or changes the match columns. `[]` removes them.
- When the rows hold groups that would be one item, the step is refused. The problem lists up to 10 groups, each with its row keys and the first row's values, for example: `"opps" can't match on title, institution: its rows hold 2 groups of rows that would be one item, compared folded. Merge or tell apart the rows of each group first, then try again: rows [1], [6] ("PhD in X", "North University"); …`
- `set_match_on` alone doesn't stand in the way of undoing earlier changes.

## 3. `insert` with `on_conflict`

**What a row is compared against:**
- the match key, if the table has match columns. A row whose match key is new is then checked against the unique columns and the primary key too: if another row has those values, skip counts it as there (by that column), and error and update fail, saying the column isn't the match key;
- otherwise its unique columns, then its primary key.

The request's match keys come from SQLite in the write's own transaction: each value as its column would store it, read as text, as the stored keys are.

**Modes:**
- `error` (the default) fails the call with the row, the row there, and a hint to use skip or update.
- `skip` leaves the row there as it is.
- `update` sets only the columns given.

With match columns, update doesn't change the primary key or the matched columns: the row keeps its stored spelling. Rows repeated within one call are merged (update), kept once (skip) or refused (error).

**The result** counts rows added, rows already there (with their indexes) and rows updated, and says what rows were compared on. The change holds only what was written: rows skipped, or updated with the same values, aren't logged. So Undo turn reverts only those writes (`TestInsertMatchedModes` checks the undo of each mode).

**Possible duplicates:**
- What counts: a row there, or an earlier row of the same call, that shares every match column but one, where that last one is close. Close means at least 80% of the words of the value with fewer words are in the other (so one that holds the other is close). An empty value against a given one also counts as close. Rows that skip counted as there by a unique column or the key are listed too, with the row there.
- What happens: the new row is added, and the rows there are left untouched and listed (up to 20), with the column that differs. The model decides and tells the user.
- How it is found: rows are grouped by "all match columns but one". Big groups use a word index with prefix filtering, so only candidates that can reach 80% are compared.
- Over MCP the check runs twice: in the plan for the card, and in the write. They are separate transactions, so the write doesn't reuse the plan's result.

**Cost** (`TestPossibleDuplicatesCost`, not in `-short`), a 50-row insert into a table of 10,000 rows, keys read included:
- two match columns: 13–23 ms;
- one match column: 33–51 ms.

These are 8 runs after the review fixes, on a machine busy with other work (about 60% CPU). Both listed the 20-entry cap of possible duplicates. The plan now also computes the request's keys in SQLite (one small query per row) and checks unique values for rows it would add (one query per unique index per row).

Before the word index, the one-column case took about 185 ms.

## 4. Tool descriptions

The descriptions are the same for every model:
- **`create_table` (MCP)**: name match columns for items that come back on re-runs, from what identifies an item (title, organisation, date), not a link that may be missing or change.
- **`insert` (agent and MCP)**: explains how rows are compared, the three `on_conflict` modes, what happens to a row whose unique values are taken under a new match key, the counts, and possible duplicates (in the call too).
- **Schema prompt and skills**: get the same rule.

## 5. PhD scenario

The table matches on `title` and `institution`. The `key` column and the test's own fold are gone. Each run inserts every item on the page with `on_conflict: skip`:
- **First run**: 11 rows (the 10 items and a synthetic Persian item: «دکتری زبان‌شناسی رایانشی، ورودی ۱۴۰۶», «دانشگاه کوهستان», with Persian letters, ZWNJ and Persian digits).
- **Second run**, listing-2: 1 row, the new item. The page still has the other item's changed case, spacing and link. The Persian item is now spelled «دكتري زبانشناسي رايانشي - ورودي 1406», «دانشگاه كوهستان» (Arabic ي and ك, no ZWNJ, ASCII digits, another link), and it isn't added again: the table holds it once, as the first run spelled it.
- **Third run**: 0 rows and no card.

The cards, the changes, the Engineering filter and the "deadline by" counts are as before.

## 6. The user's real project

I didn't touch it. The TASK-086 report says its `opportunities` table has:
- `link` unique, with links made up as page URL + `#` + a slug of the title;
- `institution` empty in all 9 rows.

**Steps in Jenab**, once a build with this change is running (opening the project adds the key tables, storage format step 8):
1. Open the "PhD opportunities" project and start a chat.
2. Ask: *"Give the opportunities table match columns title and institution, so a re-run that words an item differently doesn't add it again."*
3. The agent asks the schema agent for the change. The migration is one `set_match_on` step. Approve its card. Keep `link` unique: with skip, a re-run row whose title is worded past what folding covers, but whose made-up link is the same, now counts as there by its link and is listed as a possible duplicate.
4. If the table already holds rows that are one item, the migration is refused and lists each group. Delete or fix those rows (or ask the agent to), then ask again.
5. In the re-run prompt for Claude Code, replace "insert only the new items" with: *"insert every item you found with on_conflict skip; Jenab adds only the new ones and lists possible duplicates."* Keep leaving out facts the page doesn't give.

**Caveat about `institution`**: it is empty in all 9 rows. If a later run fills it in for an item, that row's key changes, so the item is added again (and listed as a possible duplicate). If institutions stay unknown on that site, matching on `title` alone avoids this. The step 2 request would then say "match column title".

**Checked on a scratch copy**: `TestMatchOnBuiltTable` builds the table as the real run did (9 rows, made-up `#` links, `link` unique, no institution) in a temp folder. It then runs that migration and checks that the match columns are set, `link` is still unique and 9 keys exist. The re-run has:
- 3 items reworded (case, a hyphen, an en dash) under other links: there by their match key;
- 1 title reworded past folding ("Climate Policy PhD") under its old link: there by its link, listed as a possible duplicate;
- 1 new item, the only one added. The schema agent's own choice of steps wasn't run with a model (no model requests).

## Decisions to review

1. **Empty parts**: empty matches only empty, and an all-empty key matches nothing (see 1).
2. **Fold scope**: all Cf characters are removed (more than ZWNJ). Marks are removed as the review set out (see 1), except the breve of й. Symbols are kept.
3. **What "writes nothing for those" means**: for possible duplicates, the new row is added, and the similar rows there are only listed, not changed. The other reading, holding the new row back, would lose real new items that look alike, such as the same title at another date.
4. **Update keeps the matched columns' stored spelling** and never changes the primary key.
5. **A unique or key clash under a new match key** counts as there with skip, and fails with error and update (review M3). An update action that matched by the match key and then sets a unique column to a taken value still fails with SQLite's constraint error.
6. **`drop_column` of a match column is refused**, and so is a rebuild that copies none, rather than quietly narrowing the key.
7. **MCP insert that would write nothing shows no card** and returns the result text, as long as the write, planned again in its own transaction, still writes nothing. If the plan fails (for example, a taken key with error), the card is shown as before, and the write says why. A test-only hook, `beforeUnasked`, runs between the plan and that write. If the write would now write and a second plan again finds nothing, it runs quietly once more before it asks.
8. **`InsertMatched` takes at most 500 rows a call** (the agent and MCP send at most 50).
9. **The `insert` result keeps "Inserted N rows into T"**, because two scenarios match that text.

## Tests

- **`internal/matchkey`**:
  - every fold rule, idempotence, and the two Persian spellings of one title;
  - which marks keep words apart and which fold;
  - `Key`;
  - `Close`;
  - the index finding what `Close` finds;
  - a benchmark.
- **`internal/store/match_test.go`**:
  - keys kept through insert, update, delete, undo and redo, and a column rename;
  - each `on_conflict` mode with counts and undo;
  - unique and primary-key matching;
  - possible duplicates, including a one-column table that uses the index;
  - `set_match_on` refused with groups, including Persian rows;
  - migrations (`insert_rows` refused, `rebuild_table` mapping);
  - the guard;
  - the scratch copy for scope 6;
  - the cost check;
  - review fixes: taken values, in-call duplicates, keys by affinity, row indexes, refused drops, `InsertUnchanged`.
- **`internal/tool/insertmatch_test.go`**: the result text of each mode, the error and its hint, a bad `on_conflict`, `describe_table`, possible duplicates, taken values and in-call pairs.
- **`internal/app/mcpphd_test.go`**: the PhD scenario above, in both of TASK-087's runs: under `never` with 0 cards, and under `always` with 10 cards.
- **`internal/app/mcpwrite_test.go`**: the no-card insert that asks when a row changed in between.
- Existing tests updated: the link format test (`Steps[:6]`) and the old-undo test (drops the new tables).

**Checks run**, all with `GOPROXY=off` and `GOMEMLIMIT=1500MiB`:
- `go build ./...`, `go vet ./...` and `go vet -tags bench ./cmd/...`;
- gofmt on the changed files (LF content);
- `go test -p 2 -short ./...`: all 52 packages with tests pass.

## Notes and limits

- The branch is rebased onto main with TASK-087 (e43127f). In `internal/app/mcpwrite.go` my changes are:
  - `prepInsert` (the plan, and the no-card case as `quiet`);
  - `prepTable` (`match_on`);
  - in `write`, the `quiet` step before the permission level is read (about 15 lines, run at most twice), which falls through to TASK-087's usual path;
  - a comment on the no-op path;
  - the test hook `beforeUnasked`.

  In the PhD test, the only conflict was two comments. Both TASK-087 runs keep the match columns, `on_conflict: skip` and the Persian item.
