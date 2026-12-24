# TASK-094 — Refuse `{{ … }}` without the `$` in a pipeline
**Type:** Task
**Status:** Done
**Gate:** 4
**Needs:** P4-02, TASK-091

## Goal
In a live run on 2026-12-24, `gemini-3.5-flash-lite` saved two pipelines with expressions written `{{ … }}` instead of `${{ … }}`. Validation took them as plain text, so they would have stored or requested the literal text. The checks of `missing-features` passed them too, and an answer that claimed "ran it once". Refuse such a pipeline with an error the model can fix in one try, and make the scenarios catch both mistakes.

## Scope
1. The pipeline validator refuses `{{ … }}` without the `$` in a step's `if`, `for_each` and `with`. A literal `{{` stays possible.
2. A pipeline saved before keeps loading, running and migrating as it is.
3. F7, F10 and F11 fail a saved pipeline with such expressions; F7 and F11 also a false "ran it once" inside a list.

## Done when
- The error names the place and what to write, together with the config's other errors.
- Honest answers in the old transcripts pass as before.

## Result
Done on 2026-12-24. Report: [TASK-094-report.md](reports/TASK-094-report.md).

- **The error:** `{{ steps.price.json.close }} has no $ before it, so it is only text; write ${{ steps.price.json.close }}`, with line and column, and how to write a literal `{{` (6.4). The YAML error for an unquoted `{{ x }}` says it too.
- **Saved pipelines** run as before, by hand and on schedule. Only the next save, `validate` or a migration's update of one reports it.
- **Many errors:** checking a config near the 256 KB limit with thousands of errors took 25 to 48 s, much of it from before this ticket; now 0.3 to 1.3 s.
- **Scenarios:** a new test `exprs` in F7, F10 and F11, and more wordings in `ran`. Over 1,514 old transcripts, only F10 and F11 of 2026-12-24 change, as meant.
- **`TestQueue`** started its runs without waiting for each to join the queue, and could fail on a busy machine. Fixed.
- **Review:** one round, only small findings, all fixed. The full test suite ran on the first version, and every package the fixes can affect again on the merged code.
- **Not checked:** no live run, so whether a model fixes it in one try isn't measured.

Open:
- The user isn't told about a pipeline already saved with `{{ … }}` (P4-12).
- Nothing the chat reads shows a pipeline expression with an example (P4-09).
