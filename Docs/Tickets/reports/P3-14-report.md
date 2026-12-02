# P3-14 report: the `save_link` tool

**Base:** `main` at 28e78a4. **Branch:** `claude/great-chaum-7b5ea0`.
**Keys:** `GEMINI_API_KEY` (main key only), `NVIDIA_API_KEY` and `ANTHROPIC_API_KEY`. The user approved Haiku in chat: cap $0.20 for rounds 1–2, and a fresh OK with a $0.05 cap for round 3. The runner read the keys from the main checkout's `.env`. No reserve keys were used.
**To providers:** only the synthetic prompts of `scenarios/links`. Its pages are the runner's canned pages, never a live page.

This report covers the first build and Main-Session's review. The "Review fixes" section says how each review point ended. Where the sections below differ from the first version, they describe the code as it is now.

## What I built

- **The tool** (`internal/tool/link.go`): `save_link(url, title, note, tags)`. Only `url` is required. It sits in `Builtin` right after `fetch_page`, so every chat and every subagent gets it. A subagent's save uses the parent's message as its source (8.6).
  - It calls `ProjectDB.SaveLink` with `Merge: true` and `Source: env.Source` (`message:<id>`). The save goes through the writer queue and the change log, sends `project:links`, and is undone with its turn.
  - `Effects: WritesDB`, `Answers: true` (TASK-033: the call can carry the turn's reply). It has no Preflight, so no approval card, and no `When` or `Areas`. It makes no network call.
- **Merge, for the agent only.** No other caller uses `Merge`; the user's dialog saves by ID as before. When a save finds a URL that is saved already:
  - A title the agent gives replaces the link's title.
  - Its tags are added to the link's tags. Duplicates are dropped, ignoring case, and nothing is removed. Over 20 tags in all is refused, with how many can still be added.
  - Its note is saved only when the link has no note. The user's note is never replaced.
- **URLs** are checked before the store, so the agent saves only links the Links tab can open (SafeLink, 4.5):
  - The scheme must be http, https or mailto, in any case, after leading spaces.
  - An http or https URL needs `//` and a host. `http:///x`, `https:example.com` and `http://:80/` are refused.
  - No user name or password before the host. For example, `https://trusted.example@evil.example/` goes to evil.example. The store refuses this too, so the user's dialog does as well (see Review fixes, 2).
  - No backslash, which SafeLink also refuses.
  - A missing or malformed scheme ("example.com/page", or a zero-width character before it) gets its own message.
  - The store's `CleanLink` checks the rest: spaces, controls, direction marks, length, commas in tags, and URLs that don't parse. Its `*LinkError` message is passed on after "Not saved: ".
- **Results** are short, like the other tools. They are worked out from the link before and after the save, so they describe what the store actually wrote:
  - New: `Saved a new link, id <id>.`
  - Updated: `Updated the link <id>, saved before.`, then the parts that apply, in this order:
    - `Replaced its title.`
    - `Added a title, a note and the tags "a" and "b".`
    - `Kept its title, note and tags.`
  - Unchanged: `No change: the link <id> has this already.`
  - When the link's note stayed over a different one in the call, `Kept the link's note; yours was not saved.` is added. A note that differs only in spacing counts as the same.
  - Refusals return a `*tool.Error`, so the model can fix the call:
    - `Not saved: save_link saves only http, https and mailto URLs, not ftp:. Save the http or https address of the page instead, or tell the user it can't be saved.`
    - `Not saved: the URL needs its scheme, such as https://. save_link saves http, https and mailto URLs.`
    - `Not saved: an http or https URL needs a host, such as https://example.com/page.`
    - `Not saved: the URL has a user name or password before its host; remove the user name and password before the @.`
    - `Not saved: a URL has no backslash; use / instead.`
    - `Not saved: <the store's message>`
- **Store** (`internal/store/links.go`):
  - `LinkWrite.Added` is set when a save added a link. `LinkWrite.Before` holds the link as it was when a save found it, changed or not. Both are set inside the write's transaction, so the result can't race another write.
  - The merge rules above.
  - `NormalLinkURL` refuses a user name or password in the authority.
- **Scenario set** `scenarios/links` (new). It has an `_offline.yaml` and is added to `TestOfflineScript`.
  - `data.sql` puts one link straight into `_jenab_links`: the user's `https://brewing.example/grinders`, with a note, the tag `coffee`, and no title. It has no change-log entry.
  - `fetch_page` is a fake of kind `page`, so each canned page is stored in the run's bucket the way the real tool stores it.
  - **L1_save_page:** "Please read https://brewing.example/pour-over and save it to my links with the tag coffee…". It checks that:
    - `fetch_page` is called;
    - `save_link` is called with that URL and its result starts with "Saved a new link";
    - the database has the URL with the tag `coffee`;
    - no approval card appears;
    - (info only) the title came from the page.
  - **L2_save_again:** "I saved https://brewing.example/grinders … never gave it a title. Read it and give the link a proper title." It checks that:
    - `fetch_page` is called;
    - some `save_link` call of the turn returns "Updated the link 01JD…01, saved before.";
    - there is still one link, and it has a title;
    - the user's note is unchanged and `coffee` is still among its tags.
- `scenarios/README.md` gets a `links` row and the line "The same for P3-14: every chat now has `save_link`." under the comparability notes.

## Review fixes

Each point of Main-Session's review, with its final behaviour and its test.

1. **(Medium) An agent save never replaces the note, unions tags, and may replace the title.**
   - The store's merge now works as described under "Merge" above.
   - The result lists what was replaced, added and kept. If the call had a different note, the result adds "Kept the link's note; yours was not saved."
   - Tests:
     - `TestLinkMergeKeepsFields` (store): the note is kept over the agent's, tags are unioned ignoring case, the title is replaced, a note goes on a link without one, the 20-tag limit applies to the union, and `Before`/`Added` are set.
     - `TestSaveLinkMerge` (tool): a table of seven saves on the user's link with the exact result for each, plus a note on a link without one.
2. **(Medium) User names, passwords and empty hosts.**
   - The tool refuses `u.User != nil` for http and https, with "remove the user name and password before the @". It refuses an empty `Hostname()`, such as `http://:80/`.
   - The store's `NormalLinkURL` refuses any `@` in the authority for every scheme: "A URL has no user name or password: remove the part before the @ in its address." So the user's dialog refuses it too.
   - An `@` in the path or query is still allowed (`https://example.com/a@b?to=x@y`).
   - Existing links with a user name stay in the database. Saving an edit to one fails until the user removes the user name.
   - Tests: `TestSaveLinkRefused` (`https://trusted.example@evil.example/`, `https://user:pass@example.com/`, `HTTP://@example.com/`, `http://:80/`, and the path-`@` URL saved), and `TestNormalLinkURL` (four userinfo URLs including `ftp:`, and the path-`@` URL kept).
3. **(Low) Kept, added and replaced come from the link before and after.**
   - `linkResult` compares `LinkWrite.Before` with the saved link, so values the store cleans away count as nothing. For example, `tags: [""]` and a title made only of direction marks give "No change".
   - Tests: `TestSaveLinkMerge`'s "cleaned away" case, and `TestSaveLinkBlankTags`.
4. **(Low) Untrusted turns.** A turn that read a page (marked untrusted, 8.8) can call `save_link` with a title, note and tags the page's author chose, and no card is shown. This is how the ticket wants it:
   - the save is undone with the turn;
   - only http, https and mailto URLs without a user name are saved;
   - the note of a link the user saved is never replaced.

   Main-Session adds the SPEC 4.5 line (below). No code change.
5. **(Low) IDN lookalike hosts.** No change. The host is saved as given, lowercased, and not converted to punycode. A lookalike such as `exаmple.com` with a Cyrillic а shows as written in the Links tab. Converting it would turn every real non-Latin host into `xn--…` for the user too. The Links tab could show the punycode form next to a mixed-script host later, if wanted.
6. **(Low) The Web group.** `tool.Spec` has no group field. Groups exist only in the spikes (SPIKE-044's `ChatTools`). A comment in `link.go` notes that `save_link` belongs to the Web group with `fetch_page`, and it stays next to `fetch_page` in `Builtin`.
7. **(Low) Size bound.** `TestSaveLinkSpec` now fails above 1,000 characters of name, description and compact schema. Today it is 799. `TestAnswerSaveLinkWithoutInsert` logs the size as sent, with the `answer` argument (1,054), and fails above 1,400.
8. **(Low) L2's `updated` check.** `tool_called` already passes when any call in the turn fits, not only the first. I dropped its `args_match`: the link ID in `result_match` already names the link, and a model may write the URL in another case. The `kept` check is now the real one: the user's note is unchanged and `coffee` is still in the tags (through `json_each`), since tags are now added to. The offline script's L2 call now sends a note and a new tag, so the offline run goes through "note kept, tag added".
9. **The `answer` argument.** `save_link` has `Answers: true`.
   - The first report was wrong about block 1. `insert` has no `When`, so it is offered in every chat, with or without tables, and block 1 already had the answer line in every project. So the earlier live runs had that line too. It told the model to put its reply in a write's `answer` argument, but `save_link` had none, which is likely why Haiku and Gemini added one and were refused.
   - Now `save_link`'s schema has the argument, and block 1 doesn't change: no new line, the same text.
   - `TestAnswerSaveLinkWithoutInsert` leaves `insert` out, as if it waited for a table. Block 1 still has the answer line, and `save_link`'s schema has `answer`. So the line stays correct if `insert` is ever gated.
   - In round 3, all 18 runs ended their turn through `save_link`'s answer, in 2 requests each (see Live runs).
10. **Missing tests**, all added:
    - schemes with leading space or tab and odd case (`" JavaScript:"`, `"\tjavascript:"` → "not javascript:."), and a zero-width space before the scheme (→ "the URL needs its scheme");
    - empty and blank tags, for a new link and an update (`TestSaveLinkBlankTags`);
    - a save from a subagent: `Env.Run` set, its own message, the parent's source. The link's `created_by` is the turn's source, and Undo turn removes it (`TestSaveLinkFromSubagent`);
    - undoing the agent's update after the user edited the link gives `ErrUndoConflict` with `ConflictChanged`, and the user's edit stays (`TestSaveLinkUndoAfterUserEdit`).
11. **Live runs** again on Gemini and NVIDIA, and on Haiku with the user's OK: round 3 below.

## Decisions

1. **When to call it:** the description says to use it "when the user asks to save or keep a page or a link". A wider "save every source you use" would add a request to every turn that fetches a page, and would fill the links with pages the user never asked to keep. SPEC 4.6's "the agent saves sources" fits this reading. If Main-Session wants the agent to save sources unasked, that is one sentence in the description.
2. **The scheme check is in the tool, not the store.** The store keeps any scheme for the user (P3-11: such links show *Doesn't open*). Only the agent is limited, as the ticket says. A user name or password is the exception: the store refuses it for everyone (review point 2).
3. **The note is protected by the store, not by wording.** The first description said fields left out keep their value. Haiku then replaced the user's note in all 3 L2 runs of round 1. Round 2's description asked the model to replace the note only when asked, and Haiku still did it once. Since the review, the agent's merge never replaces a note, so no wording is needed and every model gets the same guarantee.
4. **No chat chip.** The ticket asks for none, and the Links tab updates live from `project:links`. A chip like memory's ("Link saved: …", with Undo) would need a new notice kind and native UI work, so it would be a ticket of its own if wanted.
5. **`url` is the only required field.** A URL alone is a fine save.

## The description and its size

As the model sees it:

> Save a link in the project's Links tab, where the user keeps sources: use it when the user asks to save or keep a page or a link. A URL saved already is updated: a title you give replaces its title, tags are added to its tags, and a note is saved only when the link has none, so the user's note stays. Only http, https and mailto URLs. Undo turn takes the save back.

Schema (unchanged since the first build; the agent adds `answer` at the end):

```json
{"type":"object","properties":{
  "url":{"type":"string","minLength":1,"description":"an http, https or mailto URL"},
  "title":{"type":"string","description":"a short title, such as the page's"},
  "note":{"type":"string","description":"why it is worth keeping, in a line or two"},
  "tags":{"type":"array","items":{"type":"string"},"description":"words to find it by, without commas"}},
 "required":["url"],"additionalProperties":false}
```

**Size:**

- 799 characters of name, description and compact schema. `TestSaveLinkSpec` fails above 1,000.
- With the `answer` argument the agent adds, 1,054 characters as sent, about 260 tokens. `TestAnswerSaveLinkWithoutInsert` fails above 1,400.
- Block 1's answer line (268 characters) was already in every chat through `insert`.
- Earlier versions: 721 (first description), then 807 (round 2).

## Checks

Tests in `internal/tool/link_test.go`:

- `TestSaveLinkSpec`: effects, `Answers`, no gating, the description's URL sentence, and the 1,000-character bound.
- `TestSaveLinkNew`: a new link.
  - The URL is normalized: `HTTPS://Docs.Example.com` becomes `https://docs.example.com/`.
  - The title is trimmed, and a repeated tag that differs only in case is dropped.
  - `created_by` is the message source, and `project:links` fires once.
  - A bare `mailto:` URL is saved too.
- `TestSaveLinkMerge`: seven saves on the user's link, each with its exact result and the link afterwards:
  - a title added;
  - the same save again;
  - a note kept while tags are added;
  - only a note;
  - the same note with other spacing;
  - a title replaced;
  - values that are cleaned away;
  - plus a note on a link without one.
- `TestSaveLinkBlankTags`.
- `TestSaveLinkRefused`: 22 cases, each with its message, and nothing saved. It also checks that an `@` in the path is saved.
- `TestSaveLinkUndoTurn`: turn 1 adds a link. Turn 2 updates it (the result reports the dropped note) and adds another. Undo turn 2 reverts both, and `project:links` fires. Undo turn 1 removes the first link.
- `TestSaveLinkFromSubagent` and `TestSaveLinkUndoAfterUserEdit`.

Elsewhere:

- `TestLinkMergeKeepsFields` and `TestNormalLinkURL` (store).
- `TestAnswerSaveLinkWithoutInsert` (agent).
- `TestBuiltinSpecs` lists `save_link`, and `TestOfflineScript` runs `links`.

All run with `GOPROXY=off GOMEMLIMIT=1500MiB`, after the review fixes:

- `go build ./...` and `go vet ./...` pass.
- `go test -p 2 -short -count=1 ./...` passes in every package. In the first build, `internal/native/settings` failed once on an unrelated hit-test while live runs loaded the machine, and passed alone. This time it passed in the full run.
- gofmt: the changed Go files are clean, checked with CRs stripped.
- `go run ./cmd/jenab-scenarios check scenarios`: all sets ok.
- Offline, `jenab-scenarios run -model scripted:scenarios/links/_offline.yaml scenarios/links` passes 2/2. L2's result: `Updated the link 01JD…01, saved before. Added a title and the tag "grinders". Kept its tags. Kept the link's note; yours was not saved.`

## Live runs

Every run used `-reps 3` and `-usage-log`, with the same set, prompts and settings for every model. `scenarios/models.yaml` is git-ignored and not committed. It has:

- `gemini` with `gemini-3.5-flash-lite` at 1,048,576 tokens;
- `nvidia` (openai_compatible, `https://integrate.api.nvidia.com/v1/`) with `mistralai/mistral-large-4-1t-a52b` at 131,072;
- `anthropic` (`paid: true`) with `claude-haiku-5-5` at 1,000,000.

The PC was kept awake through the desktop app. Requests are what `-usage-log` counted, retries included. Wall time is the sum of the runs.

| Round | Model | L1 | L2 | Requests | Wall time | Cost |
|---|---|---|---|---|---|---|
| 1 (first description) | gemini-3.5-flash-lite | 3/3 | 3/3 | 20 | 96 s | free tier |
| 1 | mistral-large-4-1t-a52b (NVIDIA) | 3/3 | 3/3 | 18 | 120 s | free |
| 1 | claude-haiku-5-5 | 3/3 | **0/3** | 20 | 36 s | $0.0033 |
| 2 (second description) | gemini-3.5-flash-lite | 3/3 | 3/3 | 20 | 83 s | free tier |
| 2 | mistral-large-4-1t-a52b (NVIDIA) | 3/3 | 3/3 | 18 | 409 s | free |
| 2 | claude-haiku-5-5 | 3/3 | **2/3** | 23 | 156 s | $0.0035 |
| **3 (review fixes, final)** | gemini-3.5-flash-lite | 3/3 | 3/3 | 13 | 39 s | free tier |
| **3** | mistral-large-4-1t-a52b (NVIDIA) | 3/3 | 3/3 | 12 | 507 s | free |
| **3** | claude-haiku-5-5 | 3/3 | 3/3 | 12 | 37 s | $0.0024 |

- **Round 3**, run on 2026-12-02 after the review fixes, passed 18/18.
  - Every run made one `save_link` call, and every call carried an `answer`. So each turn ended on the save, in 2 requests: `fetch_page`, then `save_link` with the reply.
  - No model sent a note in L2.
  - In two L2 runs Haiku added the tags `grinders` and `burr`. They were added to `coffee`, and the result said so ("Added a title and the tags "grinders" and "burr". Kept its note and tags.").
  - Gemini's 13th request was one `503 overloaded`, which the app retried. No quota errors.
  - NVIDIA was slow again (single runs up to 2 min 26 s), as MODELS.md notes.
  - Haiku: 36 input, 48,889 cache-read, 6,318 cache-write and 2,248 output tokens. At $0.10 a million input tokens and $0.50 output, with cache reads at 0.1× and cache writes at 1.25× the input price, that is $0.0024.
- **Totals:**
  - Gemini: 40 requests on the main key on 2026-12-01, and 13 on 2026-12-02.
  - NVIDIA: 48.
  - Haiku: 55 requests for **$0.0092** in all.
- **Rounds 1–2, Haiku L2:** Haiku wrote its own page summary as `note` and so replaced the user's note: 3 of 3 runs in round 1, and 1 of 3 in round 2 even after the description asked it not to. Gemini and Mistral passed only the title. Since the review this can't happen: the store keeps the note (Decision 3).
- **Rounds 1–2, the `answer` argument:** in all 6 Haiku L1 runs and one Gemini L2 run, the first `save_link` call had an `answer` argument and was refused ("additional properties 'answer' not allowed"). The model then called again without it. The cause was block 1's answer line, which was already there through `insert`, together with a write that had no `answer`. Round 3, with `Answers: true`, had no such refusal.
- **L1** in all rounds: every run fetched the page and saved a new link with the tag `coffee` and the page's title, with no card. In one Gemini run of round 2, the model saved the link a second time in the turn; the check still passed.

Reports: round 1 Gemini is in `scenarios/links/results/` (git-ignored); the others are in my scratchpad.

## SPEC lines Main-Session should change

- **8.1**, the `save_link` row. It is listed under **Bucket and links**, but 8.6 puts it in the Web group next to `fetch_page`, so moving the row to **Web** would match both. The row's text:
  - "Save a link to the Links tab. A URL saved already is updated: a title given replaces its title, tags are added to its tags, and a note is saved only when the link has none, so the user's note stays. Only http, https (with a host) and mailto URLs, without a user name or password; others are refused with a message. Returns the link's ID, whether it was new or updated, and what it replaced, added and kept. Can carry the turn's answer (TASK-033). In the change log and undone with its turn; no approval, since it can be undone (4.6, P3-14)."
- **8.6:** the Web group's `save_link` is built (P3-14). `tool.Spec` has no group field, and the groups aren't in the app yet (only in the spikes), so the tool sits in `Builtin` next to `fetch_page`.
- **4.6:** replace "`save_link` on a URL that is saved already updates that link; a field it leaves empty keeps its value" with:
  - "`save_link` on a URL that is saved already updates that link: a title it gives replaces the title, its tags are added to the link's tags, and its note is saved only when the link has none, so the agent never replaces the user's note. The agent saves only http, https (with a host) and mailto URLs with no backslash; the user may save any scheme. The tool is called when the user asks to save or keep a link."
- **4.5** (Links safety), add:
  - "No link, the user's or the agent's, holds a user name or password before its host (`https://a.example@b.example/` opens b.example); such a URL is refused with a message. Hosts are kept as written, not converted to punycode, so a lookalike host shows as it was given."
  - "A turn that read outside data (8.8) can save a link whose URL, title, note and tags the page chose, without a card. It is safe enough: the save is undone with the turn, only http, https and mailto URLs are saved, and the agent can't replace the note of a link that is saved already."
- **Scenarios** (wherever SPEC lists them): `links` (P3-14).

## Proposed Result paragraph

Built: `save_link(url, title, note, tags)` next to `fetch_page`, for every chat and subagent. It saves through `SaveLink` with `Merge` and the turn's message source. A URL saved already is updated: a title given replaces the title, tags are added, and a note is saved only when the link has none, so the user's note stays. The save is in the change log, is undone with its turn, and updates the Links tab at once. There is no approval card and no network call. The call can carry the turn's answer. The agent saves only http and https URLs with a host, and mailto URLs. Other schemes, a missing scheme or host, a backslash and a user name before the host are refused with a message the model can act on, and the store refuses a user name or password for every link. The result gives the link's ID, whether it was new, and what it replaced, added and kept. The tool adds 799 characters to every tool list, or 1,054 with its `answer` argument, and tests bound both. `scenarios/links` reads a canned page and saves it (L1), and saves a user's link again with a title (L2). With the final code, gemini-3.5-flash-lite, mistral-large-4 and claude-haiku-5-5 each pass 6/6, every turn ending on the save in 2 requests. Haiku cost $0.0092 over all three rounds.
