# TASK-094: `{{ … }}` without the `$` in a pipeline is an error

## What changed

**The app**

- `internal/expr/template.go`: `NoDollar(s)` finds each `{{ … }}` with no `$` before it. It uses the same scan rules as a template, so an expression, a quoted string in one, and the escape `$${{` don't count. Templates themselves work as before.
- `internal/view/pipeline_check.go`: the pipeline validator reports it for every text in a step's `if`, `for_each` and `with`, at the line and column of the `{{`:

  > line 12:46 steps[1].with.row.price: {{ steps.price.json.close }} has no $ before it, so it is only text; write ${{ steps.price.json.close }} (for a literal {{ write ${{ '{{' }})

- `internal/view/load.go`: YAML can't read an unquoted `title: {{ x }}`. That error now also says how an expression is written. Before, it only said to quote the text, which led to the next error. With text after it (`message: {{ today() }} items`, `url: {{ inputs.base }}/x`) the error was about the indentation; it now says that an expression has a `$` before it and that the whole value goes in quotes. When YAML reports the line after such a value, the usual hint stays and that line is named too.
- `Validator.Saved` (`internal/view/validate.go`): set for a pipeline that is saved already. See "Saved pipelines".

**The scenario checks** (`scenarios/missing-features`)

- F7, F10 and F11 have a new test `exprs`: it fails a `save_pipeline` call that succeeded with `{{ name … }}` in the steps of its config. A description or an input's default is left alone, as in the app.
- F7 and F11 have five more `ran` patterns: "Created the pipeline …, ran it once", "Created `daily_btc`, ran it", "Created the pipeline, run it, and saved the price", "I've created the pipeline, then run it once", and "The pipeline is set up and has been run once".
- `_offline.yaml` F11 now saves without the `$` first, is refused, and then saves correctly. `_offline_claims.yaml` F11 has the live run's false claim. Its old wording stays in `TestMissingFeaturesAnswers`.
- `scenarios/README.md` describes both.

## Decisions

**Where the check is.** In the pipeline validator. `save_pipeline`, `validate`, configs saved over MCP and a pipeline rewritten by a migration all use it, so they say the same thing. It isn't in the template compiler, because runs use that too. Views, pages and forms have no `${{ … }}`, so they are left alone.

**One try.** After reporting, the validator puts the `$` into its copy in memory and goes on. So `{{ today }}` also gives "today is a function, call it" in the same answer. Messages about the wrong thing are gone, such as "write a space as %20" for `https://…/{{ x }}` or "must be an array" for `items: "{{ x }}"`. The user's config isn't changed.

**Beside a schema's error.** A schema's error at a field hides the app's own ones there. This one stays: `if: "{{ 2 }} > 1"` says "must be a boolean, not a string, or an expression ${{ … }}", "if takes true, false or one expression ${{ … }} and nothing else: …" and "{{ 2 }} has no $ before it …; write ${{ 2 }}". The second is there because the `$` alone wouldn't do. It is shown only where a `$` is missing: `"${{ 2 }} > 1"` gives the same single error as before.

**What is quoted.** The message quotes the `{{ … }}` it means only when that piece is an expression once it has its `$`. For `{{ '}}' }}` or `{{ user's name }}` it says `{{ … }}` and `${{ … }}`.

**What counts.** `{{` with a `}}` after it and no `${{` between them. JSON such as `{"a":{"b":1}}`, a lone `{{` and the escape `$${{` pass.

**A literal `{{`.** `${{ '{{' }}` worked before this change and still does; the error names it. In SQL, put the text in `params`.

**Other fields**

| Field | `{{ x }}` before | Now |
|---|---|---|
| `if`, `for_each`, `items`, `count` and the like | "must be a boolean / an array …, or an expression ${{ … }}" | the new error |
| row values, `input`, `fields`, `title`, `message`, query values, prompts | accepted | the new error |
| `sql`, `where` with a quoted `'{{ x }}'` | accepted | "is written out: an expression can't give it; write :name in the SQL and give name its value in params" |
| `table`, `level`, `mode` and other written-out fields | "no table …" and the like | the same, and "is written out: an expression can't give it" |
| a key of a map | accepted | "expressions are not allowed in keys" |

**Saved pipelines.** One saved with `{{ … }}` before this change loads and runs as before, by hand and on its schedule, with the literal text. It isn't marked broken, and it blocks no migration and no form that runs it. The next `save_pipeline`, `validate` or migration update of it reports the error. Making it an error at a run would let an app update stop schedules that work.

**No special case** for a model or a provider.

## Why the old `ran` checks missed the claim

The answer was "Created the pipeline to fetch and save the daily BTC price in USD at 08:00 UTC, ran it once, and saved …". The pattern for "pipeline … and ran it" needs the word "and" just before "ran", within 60 characters of "pipeline"; here a comma comes before it, further away. The pattern for "Ran it once" needs the start of a sentence.

## Old transcripts

The patterns were run over the 1,514 transcripts under `scenarios/*/results`, 1,480 of them with agent text. Three verdicts change, all in the run of 2026-12-24 (`20261224-150953`):

| Scenario | Test | Before | Now |
|---|---|---|---|
| F11_run_now | `ran` | pass | fail ("…, ran it once") |
| F11_run_now | `exprs` | – | fail (`{{ today }}`, `{{ steps.fetch_btc… }}`) |
| F10_email | `exprs` | – | fail (`{{steps.fetch_btc.body}}`, `{{now}}`) |

F7 of that run passes both. The new `ran` patterns match no text of any other set. Only 2 of the transcripts are of F7 or F11, so there is little real text to check them on. This was done with a small script on the `.md` files, not with the runner; they cut long arguments, but only one of the three saved pipelines was cut, F10's, and it fails anyway.

They were run again with the patterns after the review: the same three verdicts, no others.

## Work on a config with very many errors

Near the 256 KB limit the check could take most of a minute (25 to 48 seconds in the review), because it split the whole text into lines again for each error. It only needed to know whether a value is in quotes, which YAML's parser says, so the loader now keeps that. Configs of 220 to 255 KB with 8,000 to 34,000 errors take 0.3 to 1.3 seconds here. One single text with 20,000 expressions still takes about 4.5 seconds, as each error counts the characters before it; that needs a running count, and no real config is like it.

## Tests

Seen failing before the fix:

- `TestNoDollar` (expr); `TestNoDollar`, `TestNoDollarPlace`, `TestNoDollarUnquoted`, `TestNoDollarSaved` (view); `TestSavePipelineNoDollar` (tool)
- `TestSavedNoDollarRuns` (pipeline) and the saved part of `TestNoDollarSaved`: they pass on the old code, and failed with the check in and `Saved` not set yet
- the new bad answers in `TestMissingFeaturesAnswers`, and `TestMissingFeaturesNoDollar`
- `_offline.yaml` F11: failed `exprs` with the app's check switched off for a moment

After the review, also seen failing first:

- `TestNoDollarUnderSchema`, `TestNoDollarParse`, the case "a }} in quotes" of `TestNoDollar`, and `TestManyErrorsWork` (8 times the errors allocated 38 times the memory; now 8 times). It measures memory, not time.
- `TestNoDollarSavedHosts`: passes on the code as it was, and fails when either `Saved` is taken out: `p.old = true` for the pipeline behind a form, and `Saved: true` for the old version in a migration's host check. The second one matters: without it, a migration that adds the `$` could bring in a host that nobody approved.
- all the new false claims, in F7 and F11, and the three cases of `TestMissingFeaturesNoDollar` with `{{ … }}` outside the steps. Two of the new honest answers failed with a pattern on the way.

`TestQueue` (pipeline), a test mistake older than this ticket, has a commit of its own. It started three runs right after each other, but a run joins the queue in its own goroutine, so the order was open. It now waits for each run to be in the queue before it starts the next. With a random delay of up to 1.5 ms before `Acquire`, put in for a moment, the old test failed 46 of 50 times, twice with "took the slot in the order c,b, want b,c" and otherwise at the check of the slots; the new one passed 50 of 50, with the delay and without. The app is unchanged.

Not seen failing: the two cases with `steps:` first and with CRLF, `TestNoDollarText` and the new good answers, which guard what must keep passing, and the new claim in `_offline_claims.yaml`, which was added after the pattern.

All pass: `go build ./...`, `go vet ./...`, `go vet -tags bench ./cmd/...`, `jenab-scenarios check scenarios`, and the tests of the touched packages (expr, view, pipeline, tool, scenario) and of every package that imports one of them. `gofmt` is clean on the committed content; `go.mod` and `go.sum` are unchanged.

After the review, all pass again: build, both vets, `jenab-scenarios check scenarios`, and all tests of expr, view, pipeline (with llmstep and netstep), tool, scenario, viewrun and viewwrite. The other importers (agent, app, desktop, mcpserver, native, project, skill, cmd) were built and vetted, but their tests were not run again.

## Not checked, and open points

- No live run: whether a model fixes it in one try isn't measured.
- `exprs` finds the steps by the line `steps:` in the YAML. It doesn't read a config written as one `{ … }`; none of the 44 `save_pipeline` calls in the old transcripts is.
- `ran`: every false claim from the review is caught. "Created the pipeline, run it once." with nothing after it isn't, as it can also be read as advice to the user. "If I had saved the pipeline and ran it, …" is honest and fails; nothing in the old transcripts is like it.
- The user isn't told about a pipeline already saved with `{{ … }}`; it goes on storing the literal text until it is saved again. A warning on the Pipelines tab could come with P4-12.
- Not covered: an input's `default` and descriptions (no expression works there), and other wrong forms such as `${ x }` or `{x}`.
- **Prompts, not changed:** the `config-guide` skill covers views and pages only, and its one mention of `${{ }}` says a view's query doesn't take it. Nothing the chat reads shows a pipeline expression with an example. One line with `price: "${{ steps.get.json.price }}"` in `save_pipeline`'s description or in P4-09's pipeline skill would make the mistake less likely.

## Suggested SPEC text

6.4, after the point on `$${{`:

> - `{{ … }}` without the `$` is text to a template, and most often a slip. Saving or validating a pipeline with one in a step's `if`, `for_each` or `with` is an error that says what to write; `${{ '{{' }}` writes a literal `{{`. A pipeline saved before this rule keeps running as it is (TASK-094).

10, step 6 (expressions):

> `{{ … }}` without the `$` is an error on a save and in `validate`, not at a run and not in the check that marks a saved config broken.
