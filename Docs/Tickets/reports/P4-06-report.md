# P4-06 report: network steps and host rules in pipelines

## What was built

**The five steps** are in the new package `internal/pipeline/netstep`, registered in `cmd/desktop/main.go`.

- `http.get`: `query`, `headers`, `fail_on_status`, 5 MB limit. Outputs `status`, `headers`, `body`, `json`.
- `http.download`: streams to a temporary file in the project's `tmp` folder, then stores it in the bucket under `key`. `max_size` is 50 MB by default. Outputs `key`, `size`, `mime`.
- `html.extract`: `readable` mode (the code `fetch_page` uses) and `selector` mode. Outputs `title`, `text`, `links`, `status`.
- `web.search` and `feed.read` run the code of `web_search` and `read_feed`.

**One request path.** The steps use P4-05's path in `internal/web/call.go`, extended with custom headers, any status and streaming. There is no second one. Custom headers are dropped when a redirect goes to another host.

**Host approval at save.**
- `save_pipeline` has a preflight. It validates the config, takes the hosts written out in it, and asks for the ones not yet approved in one card. The card can carry several targets (`chat.Approval.Targets`).
- The answer is stored as one row per host in `_jenab_approvals`, all or none. Auto approves the hosts when the turn hasn't read untrusted content.
- A card for up to 8 hosts names them in its title. With more, the title gives the number and the card lists every host below it, without a click. The answered card and the Auto chip keep the full list one click away, and so does the chat's Markdown export, in full.
- A save that would fail anyway asks nothing: an invalid config, a stale revision, past the repair limit, or when the forms, buttons and actions that run the pipeline can't be checked.
- The save itself checks the approvals again, so a caller that can't ask saves nothing.
- `save_view` asks in the same way for the hosts a form writes out for its pipeline; see "Forms" below.

**Which hosts count as written out.** See "Hosts in expressions" below.

**Rules in a run.**
- Every written-out host must still be approved. This is checked when the run starts, before any step has written something, and again at each request, before any lookup. The error names the hosts and says to save the pipeline again.
- A host from an expression is allowed, but not with headers. If it is one the pipeline writes out elsewhere, it needs the approval too.
- Private addresses are blocked unless the host is an exception. The exceptions are read at each request and checked on the resolved address and on each redirect. The error names the project setting.
- **Redirects** (the user's decision of 2026-12-23):
  - A request to a host the pipeline writes out, anywhere, is redirected only to the same host or an approved one. So is a search service's.
  - A request whose host only comes from data, such as a search result, a feed item or a query's row, may be redirected to any public host.
  - A host that the pipeline writes out but that isn't approved any more is refused as a redirect target too, as it is for a direct request.
  - How the request started counts for the whole chain. A written-out host's request gains nothing by passing through another host.
  - A private-network exception isn't public, so a redirect to one needs its approval also for a request from data. Otherwise a site on the web could redirect a run to a device at home. This holds for redirects only: a URL from data may name an exception directly.
  - The two rules stand side by side, `tool.ApprovedRedirect` and `tool.PublicRedirect`. `target` in `netstep.go` picks one. The chat tools only use the first.
  - A refused redirect's error names the target host.
- Custom headers stay on the origin: the same host and port, never from https to http. An upgrade from http to https on the usual ports keeps them. A different port on the same host is allowed, since approvals are per host, but gets no custom headers.
- A 307 or 308 doesn't send a request's body on to another origin; it is refused. Only the search provider's POST has a body.

**Validation.**
- The selector is parsed at save.
- Header names and values, `max_size` and the number of feeds are checked.
- `web.search` with source `web` fails when no provider is set up. Its message names wikipedia, hn and `feed.read`, and says nothing about a key.
- The "broken" marks follow the provider setting.

**Settings.** New `downloads.allowed_mime` in `config.yaml`, a list of types or `type/*`.

## Hosts in expressions

A URL's host can come from an expression, and the pipeline can write that host out itself: in the expression, a `for_each` list, an input's default, or an earlier step. Those hosts are now on the same card and in the same checks.

**What is listed, and why.** As long as every URL field has its host written out, no other text can become a host, and only those hosts are listed. Once one URL's host comes from an expression, the hosts of all http and https URLs are listed that stand in:
- the expressions of URL fields,
- the defaults of inputs and the `for_each` lists,
- every field of a step that a later step can read, such as `transform.map`'s `fields`, `db.query`'s `sql` or a row to insert.

Following the data from step to step would list fewer hosts, but one missed path would be a hole. Listing every URL would ask about links that are only text. So each step type names the fields nothing can read later (`StepType.Aside`): a notification's text, an LLM's instruction, headers, a file's content, a filter's condition. Texts that an expression only compares with aren't listed either. The cost is that a URL which is only stored, for example as a source in a row, is asked about when the pipeline also has a URL from an expression.

**What is refused at save.** A scheme or a host built from written-out pieces, as `https://${{ "a.example" }}`, `${{ "https" }}://a.example` or `${{ "https://a.exa" + inputs.v }}`. The same goes for a bare host name in the input's default or the `for_each` list that `https://${{ … }}` reads. The message says to write the whole URL.

**At run time.** A bare host name in a step or a list that something puts behind a scheme, as `https://${{ item }}` in the URL or in an earlier step, isn't on the card: the save can't tell which names become hosts. A request to one needs the approval, and the error says how to write the URL.

**What this doesn't cover:**
- A URL put together from pieces, in one expression ("ht" + "tps://…") or over several steps.
- A file name after an expression looks like a host: `data.json` in `${{ inputs.base }}data.json`. It is noted, not listed, and the run refuses it only as the host of a request, so it does no harm.
- A bare host name read from SQL text.
- An LLM step whose instruction tells it to answer with a URL.
- URLs that an earlier run or a tool stored in the database.

The hosts of these count as data, so their requests may also be redirected to any public host.

A value the user types when starting a run by hand needs no approval, unless it is a host the pipeline also writes out.

### Forms

A form can write out a URL that reaches its pipeline's URL field through an input. The agent wrote that URL, so its host is asked for at the save, on the same card and with the same listing. Auto treats it the same way.

- **What counts:** a field's default, its listed options and the SQL of an options query, as long as a URL of the pipeline takes its host from an expression. A bare host name counts in a field whose input is the host of `https://${{ inputs.x }}`.
- **A migration** can't bring in such a host, through the form or through its pipeline. This is judged on the state after all updates, so their order doesn't matter. An update that leaves the form's hosts alone applies, also when an approval was taken back.
- **A file field can't give a host.** Its value is the config's `prefix` and the file's name, and the form shows only the name, so `prefix: a.example/` would be a host the user doesn't see. The rule follows the input:
  - An input that is the host of `https://${{ inputs.x }}` can't have a file field.
  - An input that may become a URL's host needs a file prefix that is a folder and doesn't start with a host name, as `uploads/`. Without the slash the file's name could complete a host, as `evil.` and `test`. Such an input is one the URL's expression reads, or one that a step or list reads when a URL's host comes from a step or list. The check doesn't follow which step, so it refuses in doubt.
  - Any other input can have any prefix.
  - A form is validated again when it is opened and when it is submitted, so this holds after an undo too.
- **What doesn't:** what the user types, labels, buttons and actions. A button or an action gives a pipeline no inputs, so `save_page` has nothing to ask for.
- **A pipeline that changes after its form was saved:** `save_pipeline` also asks for the hosts of the forms that run it. A form can't be saved before its pipeline exists.
- **Another app's `save_view`** has a card of its own that can't approve hosts. A form with a host that isn't approved is refused before that card, with a message to have it saved in a chat in Jenab. A form without such a host saves there as before.

**At the submit**, the hosts the form writes out are looked up again, with the same list and the same approvals as at the save. One that isn't approved refuses the submit before anything starts, and the files uploaded for it are removed. So a form that an undo brought back, or whose host's approval was taken back, doesn't run. The message names the form and the host and says to ask the agent to save the form again, which shows the card; the app has no other place to allow a host.

- This goes by what the form writes out, not by what is in the field. With such a host in its default, the form is refused also when the user typed something else.
- A host the user types into a form without such a host needs no approval. The run can't tell the two apart, which is why the check is at the submit.
- A bare host name in a form that reaches a URL through a list or a step isn't asked about, and neither the submit nor the run checks it. This stays open, for three reasons: the user sees the value in the form, private addresses stay blocked, and the request carries no headers. The pipeline's own text is stricter here: a bare name there is noted (`Names`), and the run refuses it as a host unless it is approved.

Private addresses stay blocked in all of these.

## Every way a pipeline's config can change

| Path | What it does with a new host |
|---|---|
| `save_pipeline` | One card for all new hosts. Deny saves nothing. |
| `save_view` of a form that runs it | The same card, for the hosts the form writes out for the pipeline. |
| `apply_migration` (updates of kind form or view) | The same, compared with the saved version of the same form. The message points to `save_view`. |
| `apply_migration` (updates of kind pipeline) | Refused in the migration's transaction, unless the host is approved or already in the saved pipeline. The message points to `save_pipeline`. The same goes for an update that starts to use a host its forms give it. |
| Undo and redo | Writes the old config without a card. The check at the run's start stops it before its first step. A form's hosts are checked when it is submitted. |
| Import of a project | Doesn't exist yet. An export for sharing drops the approvals, so the run check would stop such a pipeline too. |
| App services | None saves a pipeline's config; they only start, pause and list. |

**What is saved is what was asked about.** The save checks the hosts of the text it writes, right before writing it. A second save at the same time goes through the same check with its own text, and one with a stale revision is refused. Without a revision the last save wins, as before.

## Decisions

1. **A run checks approvals again.** An approval can be taken back after the save, and undo or an import can bring a pipeline in without a card.
2. **`downloads.allowed_mime` by default:** PNG, JPEG, GIF, WebP, BMP, ICO, PDF, plain text, CSV, TSV, Markdown, XML, JSON, ZIP, DOCX. HTML, SVG, programs and unknown types are refused. The type comes from the file's bytes, not from the server, and is checked before the rest is downloaded.
   - For plain text, the server's type or the key's extension may pick CSV, TSV, JSON or Markdown. It never turns binary into text or the reverse. A file that starts as text and has a zero byte later is refused.
   - Web pages and SVGs are found behind a byte-order mark, UTF-16, comments, an XML declaration, a doctype or a namespace prefix, in the first 64 KB, so they don't pass as text or XML. If the first element or word isn't reached by then, the file is refused. An XML file that has an `svg` element further inside stays XML.
   - A zip with a Word document's parts is stored as DOCX. Every other zip (XLSX, JAR, APK) is stored as `application/zip`, whatever the server or the key says. With only DOCX allowed, a zip must be downloaded whole to tell; it is then removed.
3. **`since`: `m` is months and `y` is years**, as SPEC's rule for longer periods says. The schema had `m` for minutes; it now takes `h`, `d`, `w`, `m`, `y`. A written-out value is checked at save with the parser the run uses.
4. **`Set-Cookie` is left out** of `http.get`'s `headers`, since the run log keeps outputs.
5. **A body that isn't text** gives `body: null` and `json: null`, with a note in the preview that names `http.download`.
6. **A download identical to the current version adds no version.**
7. **`feed.read` fails when one of its feeds fails**, and names it. Four feeds are read at a time, 50 at most.
8. **An own selector matcher.** Cascadia parses the selector, so its syntax is what the ticket asks for. Matching is our code: cascadia's matcher can take quadratic time or worse on hostile pages. The two agree on the 33 selectors tested.
9. **Retries.** 4xx (except 408, 425 and 429), blocked hosts, refused redirects, too large files and wrong types aren't retried.
10. **A `for_each` keeps at most about 100 MB of outputs.** Without it, many `http.get` items of 5 MB each could fill the memory. The step then fails and keeps the items before. This is in the runner, so it holds for every step type.
11. **A private address written out in a pipeline** gets the usual host approval, and the save's result tells the model that runs can't reach it until the user adds the exception.
12. **Errors** show a URL without query, fragment and user info. A search provider and a redirect target are shown by host only.

## Different from the ticket, or beyond it

- `api.get` and `connection` stay out, as they are P4-07's. `http.download` with a connection fails with a message that says so.
- `github.com/andybalholm/cascadia` v1.3.5 is now a direct dependency in `go.mod`. It was an indirect one at the same version; nothing was downloaded.
- The scenario runner answered every card with Once, which a host card doesn't offer. It now answers Always there.
- `save_pipeline`'s description has one more sentence: the user is asked to allow new hosts before the save. `save_view`'s has one for forms.
- The checks of a pipeline's URLs, headers, selectors and spans are in a new package, `internal/webcheck`, which imports nothing that opens a connection. `web` and `view` both use it; see D1.
- `internal/agent` has a `TestMain` now, since `save_pipeline` checks queries in a worker program. Only the two `TestSavePipeline*` tests may start workers, in a process of their own: a worker started inside a synctest bubble stops its clock, which hung the package in one of my full runs.

## Tests

All use local servers, a fake resolver and scratch folders.

| Done when | Test |
|---|---|
| 6 MB body, with and without a length | `netstep` `TestGetLimit` |
| 60 MB download, with and without a length | `TestDownloadLimit` |
| Disallowed MIME type | `TestDownloadType` |
| Bad selector refused at save | `TestSelectorCheckedAtSave`, `view` `TestNetworkStepChecks` |
| Redirect to an unapproved host | `TestRedirects`, `TestWrittenHostRedirects` |
| Redirects of a request from data: public hosts in every step, private ones blocked at each hop | `TestDataHostRedirects` |
| Chat tools still stop at a redirect to a public host | `tool` `TestChatRedirectsStop` |
| Host at 127.0.0.1 blocked, then runs as an exception | `TestPrivateHostNeedsAnException` |
| `daily_btc` asks once, then nothing | `agent` `TestSavePipelineAsksOnce` (SPEC 9.2's YAML) |
| No step runs with an unapproved host; approval taken back in mid-run | `netstep` `TestHostsCheckedBeforeTheFirstStep` |
| Claimed types, hidden web pages and SVGs, zips (38 files) | `TestDownloadClaims` |
| Stop during a `for_each` over 50 URLs: no further request | `TestForEachStops` |
| Size limit of a `for_each` | `pipeline` `TestForEachOutputLimit` |
| A migration brings in no host | `view` `TestMigrationBringsNoHost` |
| Two saves at once | `tool` `TestSavePipelineAtOnce` |
| A body stays on the origin | `web` `TestBodyStaysOnTheOrigin` |
| Hosts in expressions, defaults, lists and steps are listed; text that is only shown isn't | `view` `TestHostsWrittenElsewhere` |
| Schemes and hosts built from pieces are refused | `view` `TestHostsBuiltFromPieces` |
| Those hosts at the run's start, in mid-run, and bare names | `netstep` `TestHostsWrittenElsewhere`, `TestBareHostNeedsApproval` |
| 50 hosts on the card, the record and the Auto chip, 520 and 1100 wide, light and dark | `native/chat` `TestAnApprovalCardListsManyHosts` |
| 50 hosts in the export | `chatexport` `TestMarkdownListsManyHosts` |
| Nothing asked when what runs the pipeline can't be checked | `tool` `TestSavePipelineChecksUsersFirst` |

Nothing stays in the bucket or in temporary files after a refused type, the size limit, a lost connection or a stop.

Also covered: headers not following a redirect, expression hosts, approvals taken back, no lookup for an unapproved host, Auto with and without untrusted content, secrets kept out of errors, a cut connection, Stop during a download and during feeds, a SearXNG on a private address, exact large whole numbers in JSON.

**Checks run after review round 1, on the final code, all clean:**
- `go build ./...`, `go vet ./...`, `go vet -tags bench ./cmd/...`, and `GOOS=linux go vet` on the touched packages except `native/chat` (its card code).
- gofmt on the changed files, and `jenab-scenarios check scenarios`.
- The full tests of web, expr, view, tool, pipeline with its subpackages, chat, chatexport, `native/...`, scenario, app, agent and `cmd/...`, with `-p 1`.
- `-count=20` on the timing tests, all passed: the links and addresses of large pages, the hosts check, large answers, the size count, stop during a `for_each`, its output limit, two saves at once, and the agent's `TestSavePipeline*`.

The `-count=20` runs, and the full tests of config, store and bucket, were before the redirect rule was added. Those three packages don't use the changed code.

Not run: the whole repository's tests, the race detector, and the app itself.

## Review round 1

| Finding | Fix | Test |
|---|---|---|
| **A1** Hosts in expressions, defaults, lists and earlier steps weren't on the card | Listed at save and checked at the run's start and at each request; hosts built from pieces are refused. See "Hosts in expressions". | `view` `TestHostsWrittenElsewhere`, `TestHostsBuiltFromPieces`, `TestWrittenHostsTime`; `netstep` `TestHostsWrittenElsewhere`, `TestBareHostNeedsApproval` |
| **A2** A card for many hosts didn't show them all | Over 8 hosts, the title has the number and the card lists every host. The record, the Auto chip and the export keep the list. | `tool` `TestHostsApprovalNamesAll`; `native/chat` `TestAnApprovalCardListsManyHosts`; `chatexport` `TestMarkdownListsManyHosts` |
| **A3** The user was asked, then the save failed | What runs the pipeline is checked before asking | `tool` `TestSavePipelineChecksUsersFirst` |
| **A4** Stored web data and untrusted turns | No code; the paths are listed in open item 9 | none |
| **B1** No link limit when the selector matches the links themselves | `add` checks the limit for each element, so a new link is never added past 1,000 | `web` `TestLinkLimit`: 50,000 links, 7 selectors, among them `a`, a base of 2,000 and of 4,000 characters |
| **B2** A feed over 5 MB was called a bad redirect and retried | `Feed` returns `*TooLargeError`, which isn't retried. `read_feed` now says "the response is larger than 5 MB". | `netstep` `TestLargeAnswersAreNotRetried`; `web` `TestBodyLimits`; `tool` `TestReadFeedTooLarge` |
| **B3** `since: 8760h` saved, then every run failed | The check uses the run's parser, now `web.ParseSpan`. The error gives the limits: 3660 for `h`, `d`, `w` and 9999 for `m`, `y`. | `view` `TestNetworkStepChecks`; `web` `TestParseSpan`; `netstep` `TestLimitsAtTheRun` for a `since` from an expression |
| **B4** Objects counted far too small in a `for_each` | Measured with Go 1.27: 48 bytes when empty, 336 with 1 to 8 entries, then 41 to 92 for each entry. `sizeOf` uses the upper values. | `pipeline` `TestSizeOf` compares it with the memory really used, for 14 shapes |
| **B5** 64 KB of whitespace hid HTML or SVG | The type is unknown whenever the first element or word isn't in the first 64 KB | `TestDownloadClaims`, 7 more files (38 in all) |

**Added to round 1: redirects of requests from data.** The rule is under "Rules in a run". Each line of it has a test:

| Line | Test |
|---|---|
| A written-out host, also in an expression, a default, a list, a bare name, or named by data as well: strict | `netstep` `TestWrittenHostRedirects` |
| A host from data: any public host, in `http.get`, `http.download`, `html.extract` and `feed.read` | `TestDataHostRedirects` |
| http and https only, 10 redirects at most, no custom headers | `TestDataHostRedirects` |
| Private targets, as the first, second and third redirect, by name and by address: blocked, with no connection made | `TestDataHostRedirects` |
| A private-network exception without approval: refused | `TestDataHostRedirects` |
| No body sent to another origin | `web` `TestBodyStaysOnTheOrigin`, unchanged; no step sends one to a host from data |
| A written-out host's chain through an approved host: still strict | `TestWrittenHostRedirects` |
| `fetch_page`, `web_search` and `read_feed` in chats: stop and name the target | `tool` `TestChatRedirectsStop` |
| `feed.read` with written-out URLs, also next to one from data; `web.search`: strict | `TestWrittenHostRedirects` |

I broke the rule in 9 ways, one at a time; each time one of these tests failed. For the tests, `web.Options` has a new `Dial`: it connects to an address after the rules have allowed it, so a local server can answer for a public address.

**Gaps of the same kind, found while testing every limit past its end, and fixed:**

- **A page's own address was copied into every relative link.** A redirect can make an address up to 1 MB long. In readable mode, 6,000 links at a 4 KB address gave 23 MB of text; without the fix, a test page of 2.8 MB at a 300 KB address asked for almost 10 GB. This concerned `fetch_page` too, since the code is shared. Now an address over 2 KB, counted without its query, isn't used for relative links. Readable mode leaves relative links as the page wrote them once writing them out would add more than 16 MB. Test: `web` `TestLongAddress`.
- **The same in feeds:** 300 items at a 300 KB address kept 87 MB. An item's link over 4 KB is now left out. Tests: `TestLongAddress`, `TestFeedSizes`.
- **A search answer over 5 MB was retried.** It is now a `*TooLargeError` too. Test: `TestLargeAnswersAreNotRetried`.
- **Search results had no limit on their link**, and a Hacker News item's id could be any length. Links over 4 KB are left out, and so are items with an id over 32 characters. Test: `TestSearchLimits`.
- **Selector mode** now returns as soon as it is canceled also while it collects text and links. This has no test of its own.

**Limits that now have a test past their end on each path:** links (selector and readable mode), a link's address and text, a page's title, a feed's items, texts and links (RSS, `content:encoded`, Atom), a search's results and texts (all four sources), 5 MB bodies (get, feed, page in both modes, plain text, HTML from a step, the four search sources), 1 MB of headers, 50 feeds (at save and at the run), 200 feed items, the query's 400 characters, the selector's 500 characters and 64 parts, a JSONPath's length, a recorded error. Limits that had one already: download size, redirects, feed depth, tables, the outputs of a `for_each`, a JSONPath's results.

**Seen to fail without the fix:** I took out 15 parts of A1 to A3, then 27 more (4 of A1's last change, 23 of B1 to B5, the gaps above and older limits), one at a time. Each time a test failed.

## Review round 2

| Finding | Fix | Test |
|---|---|---|
| **C1** Without an address, readable mode still changed links; the count of addresses was too high | The library gets no address then, and links stay as the page wrote them, for `fetch_page` too. The count takes only the attributes the library resolves. It copies some of any name, so an attribute with a dot counts as well. | `web` `TestLinksWithoutAddress`; `TestAddressCostBounds` compares the count with what the library writes, on 12 pages |
| **C2** A host before a port from an expression wasn't listed | The host before the colon is listed. In a URL field such a port was refused already and still is. | `view` `TestHostsWrittenElsewhere`; `netstep` `TestHostsBeforePortsAndAfterExpressions` |
| **C3** A whole host after an expression that gives the scheme | It is noted as a bare name: the run refuses it only when it is the request's host and isn't approved. Nothing is refused at save for it. | `view` `TestHostsAfterExpressions`; `netstep` `TestHostsBeforePortsAndAfterExpressions` |
| **D1** `view` reached the network through `web` (`viewrun` `TestNoNetworkImports`) | The checks moved to `internal/webcheck`; `web` keeps thin aliases. `net/http`'s header rules come from a package that imports `net`, so `webcheck` has its own. | `viewrun` `TestNoNetworkImports`, unchanged; `webcheck` `TestNoSockets`; `web` `TestCheckHeaderAsHTTP` compares the header rules with `net/http`'s for every byte |
| **Redirects** to a written-out host that isn't approved any more | Refused, on the first and on later hops | `netstep` `TestDataHostRedirects` |
| **Forms** that write out a URL for a pipeline | Asked for at the save; see "Forms" | `view` `TestFormHosts`; `tool` `TestSaveFormAsksForHosts`, `TestSavePipelineAsksForItsForms` |
| **Submitting a form** with a host that isn't approved | Refused in `FormService` before the pipeline starts | `app` `TestSubmitNeedsApprovedHosts` (default, options, options query; approval taken back), `TestSubmitAfterUndo` (of the form and of its pipeline), `TestSubmitOfOtherHosts` (typed hosts; a pipeline that takes no host from an input), `TestRefusedSubmitRemovesItsUpload` |
| **A file field's prefix** as a host the form doesn't show | Refused by validation, tied to the input | `view` `TestFormHosts`; `app` `TestFilePrefixAsHostIsRefused` (opened and submitted) |
| **Forms in migrations** | A host the saved form didn't have is refused unless it is approved | `view` `TestMigrationBringsNoFormHost`, and see round 3 |

**Found on the way, and fixed:**
- A migration could make a pipeline take its host from an input that a saved form fills with a URL. The error names the form and the host. Test: `TestMigrationBringsNoFormHost`.
- In a `<noscript>`, a comma written as `&#44;` wasn't counted, so the count of addresses could be too low.
- A bare name with a path before an expression, as `a.example/${{ item }}`, that a URL puts behind `https://` wasn't noted for the run.
- A host with a port after an expression, as `${{ inputs.s }}a.example:8443/x`, was refused at save.
- A page or form that names its pipeline with a YAML escape wasn't checked when that pipeline was saved.

**Seen to fail without the fix:** I broke or took out 59 parts of this round's changes, one at a time. Each time a test failed. Five were not noticed at first: for four I added or corrected test cases, and the fifth was code that did nothing, which is gone.

## Review round 3

Each finding in the code was reproduced with a failing test first.

| Finding | Fix | Test |
|---|---|---|
| **A file prefix without a slash** could be completed to a host by the file's name | Where the input may become a URL's host, the prefix must have a slash, and its first folder must not look like a host. Prefixes on other inputs stay as they were. | `view` `TestFormHosts` |
| **Spellings of a bare host** that weren't recognized: an empty port, an IPv6 address in brackets, and dots such as U+3002, U+FF0E and U+FF61 | The text is read as the request would read it, and the host that comes out is judged. This also covers a dot written as its UTF-8 bytes in `%` form, combining marks and soft hyphens. It holds for forms and for the pipeline's own texts. | `view` `TestFormHosts`, `TestBareHostSpellings` |
| **The refusal of a form's migration** didn't name the form | It names the form, the host and the tool to use | `view` `TestMigrationBringsNoFormHost` |
| **The order of a migration's updates** decided whether a valid one applied | The hosts that forms give are checked after all updates, against the state before the first one. The store is unchanged. | `view` `TestMigrationBringsNoFormHost` (both orders), `TestMigrationOfPipelineAlone`, `TestMigrationKeepsAPipelinesHost` |
| **Text below a `<noscript>` in an SVG or MathML** wasn't counted, so resolving its addresses could take any amount of memory | It is counted at any depth, and once for each `<noscript>` around it, since the library parses it once for each. The library also gets no address over 2048 bytes: a longer one loses its query first, and if that isn't enough, links stay as the page wrote them. | `web` `TestAddressCostBounds` (five new inputs), `TestReadableAddress`, `TestLinksWithoutAddress` |
| **A `<figure>` with many attributes that name a picture** was walked once for each | Before the library runs, an element keeps at most 100 attributes, and a figure only the first that names a picture. The library uses no other. | `web` `TestBoundPage`, `TestReadableHostileAttributes` |
| **The comment on redirects** promised more than holds | It now says that it is only about redirects, and so does this report | none |
| **`TestSizeOf` in `internal/pipeline` failed now and then** beside other tests | It measures the heap of the whole process, so memory that other tests left and that was freed in between made a value look smaller. With 3 MB left in a `sync.Pool`, the old measurement gave 96 bytes for a value of 799. The test now collects until the heap stops shrinking, and repeats a measurement that is out of range, up to five times. The limits are the same. | `pipeline` `TestSizeOf` |

- **No valid text is newly refused:** I compared the old and the new recognition on 3 million random texts. The new one lost no host. The 40 I looked at of those it newly finds were all names the request would use as a host.
- **Comparing the address cost with the library:** on 150,000 random nestings of SVG, MathML, `<noscript>`, pictures and escaped pictures, each with and without the new bounds, the library never wrote out more addresses than were counted. In 188,846 cases it wrote out at least one.
- **Two more products found while looking for them,** both bounded now:
  - The library splits the whole title into words again for each `<h1>` and `<h2>`. A page of 118 KB took 109 s. Where title × headings is over 8 MB, the headings become `<h3>`, which the library doesn't compare; their text stays. Just under the limit it takes about 2 to 4 s. Round 4 changed what is counted.
  - `<noscript>` elements within each other parse the same text again each: 0.5 MB took 1.4 s with 400 of them, growing with the product. A `<noscript>` with elements in it is dropped, and so is one with over 16 KB of text. The library drops every one that isn't a single picture anyway.
- **An empty prefix** on a file field was already refused by validation, so nothing changes there.
- **The problem's place in the error** is now the config, as `view:run_it` or `pipeline:fetch`, instead of `updates[1].config`, as for the other checks after the updates.
- **Mutations of the changed lines, approvals:** 20. Of the four that weren't noticed at first, two led to new tests and one was a guard that did nothing, which is gone. The fourth only saves work: views that aren't forms have no hosts to check.
- **Mutations of the changed lines, readable mode:** 26. Seven weren't noticed at first; each led to a new test case, and now all are caught.
- **Mutations of `sizeOf`:** 9. One wasn't noticed at first: leaving out the values of an object. Two new cases cover it, and now all are caught. The whole `pipeline` package then passed five times while two other processes kept the CPU busy.

**Checks run after round 3, on the final code, all clean:**
- `go build ./...`, `go vet ./...`, `go vet -tags bench ./cmd/...`, `GOOS=linux go vet` on the touched packages, gofmt on the changed files, and `jenab-scenarios check scenarios`.
- The tests of the touched packages and of every package that imports `view`, with `viewrun` and `app`.
- 20 times each: `TestWrittenHostsTime`, the tests of forms in migrations, the tests of the address count and of the bounds for the readability library, `TestSizeOf`, and the tests of the submit check.
- **Not run:** the race detector, the tests of the packages this doesn't touch, and the app itself.

## Review round 4

Both findings were reproduced with a failing test first.

| Finding | Fix | Test |
|---|---|---|
| **The bound for headings counted too much:** all JSON-LD and every `<meta>`. A real page with much of it had its `<h1>` and `<h2>` turned into `<h3>` and could get another title | Only what can become the title counts, and only the longest: a `<title>`, an `<h1>`, a `<meta>` with "title" in its name, and a `name` or `headline` in JSON-LD | `web` `TestBoundHeadings` |
| **It also counted too little:** the library splits each heading's own text too, and headings nest through a `<div>` | A heading's text counts once for each heading around it | `web` `TestBoundHeadings`, `TestReadableHostileAttributes` |
| **A form that a migration moves to another pipeline** kept its old hosts, also one whose approval was taken back | It keeps its hosts only while it runs the same pipeline. Once it is moved, every host that isn't approved is refused, in either order of the updates | `view` `TestMigrationBringsNoFormHost` |

- **One more way around the bound,** found while fixing it: the library puts a picture from a `<noscript>` into the page with the headings around it. 6,000 of them with a title of 30 KB took 60 s. Such headings count now, and over the limit these pictures are dropped.
- **At the limit** the library takes 2 to 3 s; one run on a busier computer took nearly 10 s.
- **Kept as it is:** a bare host is also recognized in text without spaces, such as 今日は。元気です, whose ideographic full stop a request reads as a dot. The other way round, a real host could go unasked.
- **Mutations of the changed lines:** 33. Four weren't noticed at first: three led to new test cases, and one was a guard that did nothing, which is gone. Now all are caught.

**Checks run after round 4, on the final code, all clean:** the same list as after round 3, without the run under load. The same things were not run.

## Measured

On answers just under 5 MB, through a whole run:

| Input | Time |
|---|---|
| `http.get`: arrays of 1.7 to 2.6 million values | 0.63 s |
| `http.get`: an object repeating one key | 0.37 s |
| `http.get`: deep nesting, long text, escapes, broken UTF-8 | under 0.1 s |
| `html.extract` selector: many links, anchors, attributes | 0.11 to 0.44 s |
| `html.extract` selector: tags nested over 512 deep | refused in under 0.05 s |

Readable mode is slower on hostile pages. Content inside 400 nested divs took 1.6 s for 512 KB, 4.1 s for 1 MB and 10.1 s for 2 MB. At 5 MB it would be about 25 s; that is an estimate, not a measurement.

## Open items

1. **A host the user denied, that the pipeline doesn't write out,** can still be reached by a request from data, directly or by a redirect. Only hosts the pipeline writes out are checked there.
2. **Readable mode on hostile pages.** The readability library can't be stopped. The step returns as soon as it is canceled or times out, but the library's goroutine works on until it is done. `fetch_page` uses the same library and doesn't have this guard.
   - Bounded before it runs: the memory for written-out addresses, attributes per element, walks of a figure, the text of a `<noscript>`, and title × headings.
   - Not bounded: nesting. Several of its passes walk a subtree once for each element around it, up to 512 deep; the times are under "Measured".
   - Not bounded either, found in review round 4 and measured there:
     - nested divs whose attributes add up (`simplifyNestedElements`): 100 divs with 100 attributes each, 61 KB, took 4.9 s; 200 divs, 130 KB, took 54 s
     - nested divs around nested objects with a video address in the text: 100 and 100 around 100 KB took 3.5 s
     - matches in a `<meta>`'s property times its blank content: 202 KB took 1.6 s
   - Bounding such inputs one by one doesn't end. A new ticket will look at reading pages in a process of its own, with a time and a memory limit, together with the next point.
   - **The HTML parser itself, `golang.org/x/net/html`, can run the app out of memory on a small page.** This is older than this ticket and still open. It repeats formatting elements that are still open, such as `<b>`, in each new paragraph, with their attributes. One `<b>` with 4,000 attributes and 4,000 paragraphs, 53 KB, kept 751 MB. 480 open `<b>` and 4,000 paragraphs, 34 KB, kept 293 MB. Both grow with the product. It affects `fetch_page` and `html.extract` in both modes, and the parser has no option for a limit. It needs a fix of its own, for example a check of the page's tags before parsing.
3. **One dead feed fails the whole `feed.read`.** An option to go on without it could be useful for daily pipelines.
4. **No page in Settings** for `downloads.allowed_mime`; it is edited in `config.yaml`.
5. **AVIF and other types the detection doesn't know** are seen as unknown and refused, even with `image/*`.
6. **Pages without a charset** whose first 1024 bytes are ASCII are read as windows-1252. This is older behaviour of the shared page code; `http.get` doesn't have it.
7. **The card with several hosts was not looked at in the app.** I looked at pictures of it from the headless tests, with 50 hosts, one of them 241 characters long.
8. **A host name that resolves to a private address** is found only when the pipeline runs. The save makes no lookup.
9. **Data from the web that a pipeline stored doesn't mark a turn as untrusted** (SPEC 8.8, for the user; no code changed). Files from the bucket do mark it, since the tools that read them count as untrusted. The `query` tool doesn't, so after reading such rows, Auto can still approve a host by itself. This concerns:
   - rows written by `db.insert`, `db.insert_many` or `db.update` from the outputs of `http.get`, `html.extract`, `feed.read`, `web.search`, and `api.get` once it exists;
   - rows with the outputs of `llm.select` or `llm.extract` on such data;
   - rows with what `transform.*`, `json.extract` or a later `db.query` made of it, also over several runs or pipelines;
   - of `http.download`, only `key`, `size` and `mime` in a row. The file's content marks the turn when a bucket tool reads it.
10. **Values the user may not see in a form.** The hosts that a form writes out for a URL are approved whenever it runs, so this is about its other values, and about a bare host name that reaches a URL through a list or a step; "Forms" gives the reasons why that one stays open.
    - **Tested:** validation refuses an unknown control such as `hidden`, unknown keys such as `hidden: true`, a default on a file field, and a select's default that isn't one of its listed options (`view` `TestFormHidesNoField`).
    - **Only read in the code, not seen in the app:** every field of the config is drawn, a submit fills in no default of its own, and a select sends the text it shows. I didn't run the app.
    - **Also only read:** a one-line field cuts off a long value, and Enter in a one-line field submits while a later field may be scrolled out of view. No change was made for this.
11. **A change exactly between the submit's check and the run's start isn't covered.** The submit checks one version of the pipeline, and the run loads it again. A save or an undo in between could bring in a host of the form that isn't approved.

## SPEC text suggestions

- **6.5, `http.get`:** "`headers` has lower-case names and leaves out `Set-Cookie`. A body that isn't text gives `body` and `json` null."
- **6.5, `http.download`:** "The type is read from the file's bytes and must be in `downloads.allowed_mime` of `config.yaml` (types, or `type/*`). `max_size` is 50 MB by default and 100 MB at most. A file identical to the key's current version adds no version."
- **6.5, `html.extract`:** "`status` is `ok`, `needs_javascript` (readable mode) or `no_match` (selector mode)."
- **6.5, `feed.read`:** "At most 50 feeds. A feed that fails fails the step. `since` takes `h`, `d`, `w` (up to 3660), `m` (months) and `y` (years, up to 9999)."
- **6.3:** "A `for_each` keeps at most about 100 MB of outputs; past it the step fails and keeps the items before."
- **6.7:** "A run checks that each written-out host is still approved, before its first step and at each request. A migration's update can't bring in a host that isn't approved. Hosts written out in expressions, `for_each` lists, input defaults and step fields count as written out when a URL's host comes from an expression; a scheme or host built from written-out pieces is refused. A request to a host from an expression can't carry custom headers. Custom headers don't follow a redirect to another host. A form that runs a pipeline counts the same way at its save, for the URLs in its fields' defaults and options, and a migration can't bring in a host through it either, judged on the state after all its updates. A submit is refused while one of those hosts isn't approved. A file field can't give a URL's host. A request to a written-out host follows redirects only to the same host or an approved one, whatever hosts the chain passes. In a run, a request whose host only comes from data may follow redirects to any public host; a host the pipeline writes out and a private-network exception need their approval there too. Every hop has the checks of a first request."
- **2.x (imports, R-48):** "`view` and `viewrun` use `internal/webcheck` for the checks of URLs, headers, selectors and spans; it opens no connection."
- **8.12:** "A form that needs a host that isn't approved is refused; it is saved in a chat, which asks."
- **8.8:** "One card can ask for several hosts, as for a pipeline or a form that runs one. The answer counts for each, with one record per host. The card shows every host without a click; the record and the Auto chip keep the list."
- **10, step 8:** "Hosts not approved yet are asked for in one card before the save; an invalid config asks for nothing."
- **Settings:** add `downloads.allowed_mime` with the default list above.
