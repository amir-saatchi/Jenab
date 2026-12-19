# P4-01 report — Expressions in pipelines

**Branch:** `claude/brave-pasteur-dcec0f` · **Package:** `internal/expr` · **New dependency:** `github.com/expr-lang/expr v1.17.8` (approved 2026-12-19)

## What was built

`internal/expr` is the sandboxed `${{ … }}` language of SPEC 6.4. It has no pipeline code in it, and it imports only the engine and the standard library.

**API**

| Name | What it does |
|---|---|
| `Compile(src, Config) (*Program, error)` | Checks and compiles one expression, the text inside `${{ }}`. |
| `Program.Eval(ctx, *Env)` / `EvalStart` | Evaluates until `ctx` is done. `EvalStart` adds the 1 s step-start watchdog. |
| `Program.Refs()` | The `steps.<id>.<output>`, `inputs.<name>` and `item` an expression reads, with line and column. |
| `CompileTemplate(value, Config) (*Template, error)` | The one function that turns a YAML value with expressions in it into its result. Shared by the runner (P4-03) and validation (P4-02). |
| `Template.Eval` / `EvalStart` / `EvalEach` / `Refs` | `EvalEach` runs a per-item template over a list under one watchdog, for `transform.map` fields and `transform.filter` conditions. |
| `NewEnv(Vars)`, `Env.WithItem(item)` | The checked environment. Only JSON-like values are accepted, and numbers are normalised. |
| `Config{Location, Now, Scope}` | The pipeline's time zone, the clock (for tests), and the optional compile check against known names. |
| `Error{Line, Column, Msg, Hint, Path, Offset, Item}`, `Errors`, `List(err)` | Every error has its place and a fix hint where one is known. Several errors come back together. |

**How the sandbox works.**
- **Whitelist:** a check on the tree as written allows only 6.4's syntax. Refused syntax is reported with line and column, and every problem comes back at once.
- **Rewrite:** before the engine checks the tree, a rewrite turns:
  - `steps`, `inputs` and `item` into `__var(…)`, so every read of a value can stop an abandoned evaluation;
  - every field and index access into a strict `__get` (`__try` in a default chain);
  - `+`, `-`, `*`, `/` and unary `-` into checked functions;
  - `==`, `!=`, `<`, `>`, `<=`, `>=`, `in`, `contains`, `startsWith` and `endsWith` into counted functions.
- **Builtins:** the engine's builtins are off except `map`, `filter`, `all`, `any`, `len` and `round`. The other listed functions are the sandbox's own.

## Decisions

1. **Package name:** `internal/expr`, the name CODE-OUTLINE gives it in the import graph. The engine is imported as `engine`.
2. **Names:**
   - `steps` and `inputs` must be followed by a static name: `steps.<id>`, `steps["<id>"]`, `inputs.<name>`. A bare `steps` or `inputs`, or a dynamic `steps[x]`, is refused with or without a Scope, because it would read later steps past the reference check.
   - A function's name alone (`upper`, `map(list, upper)`) is refused: "upper is a function, call it: upper(x)".
3. **Defaults (`??`):**
   - The access chain on the left of `??` is lenient: a missing field, an index out of range or a null parent gives `nil`.
   - In `a ?? b ?? c`, which parses as `(a ?? b) ?? c`, both `a` and `b` are lenient. The last default stays strict.
   - Only access chains are lenient. `len(steps.a.missing) ?? 0` is still an error, and so is reading a field of a number or of text (`steps.a.price.x ?? 0`).
4. **Numbers:**
   - In the environment, in results and in template literals, whole numbers are `int64`. That includes a whole `float64` up to 2^53, as from `json.Unmarshal`, `10 / 2` and `round(2.5)`. So SQLite stores them as `INTEGER`, and `%` works on them. The 2^53 bound is the view loader's; above it a float64 no longer holds every whole number. `NewEnv` copies only the lists and objects that change, and never changes the caller's values.
   - Integer `+`, `-`, `*`, unary `-` and `int()` report overflow.
   - `/` gives a float, as the engine's does, and **division by zero is an error**. A float result of `+`, `-`, `*` or `/` that isn't finite is an error ("the number is too large"), so no expression makes Inf or NaN. `%` by zero stays the engine's error.
   - The result check and text conversion still refuse a non-finite number, as a second line of defence.
   - `-0` is written `0`, alone and inside lists and objects, and a whole `-0.0` is the integer 0.
   - **Comparisons are exact.** `==`, `!=`, `in` and `<`-type comparisons between an integer and a float compare their exact values, so `9007199254740993 == 9007199254740992.0` is false and `>` is true. The engine's own comparisons convert to float64 first; they are no longer used.
   - Unary `+` is refused ("a number needs no + sign"): it let text and lists through unchanged.
5. **Slicing is refused** (`list[1:3]`, `text[0:1]`), with the hint "use list[0] or list[-1]". It isn't in 6.4's list, it cut text by bytes, and it clamped silently. Negative indexes count from the end (`list[-1]`).
6. **Text budget**, per evaluation:
   - Every text built is at most **1 MB**, and all text built together is at most **8 MB**. Built text counts the result of `+`, the text functions, `format_date`, `join`, JSON from `string()` or in text, and a string with expressions inside.
   - A chain of `+` is bounded by the 8 MB, so seven 50 KB pieces work.
   - Text that is only passed on, such as `${{ steps.page.body }}` or `split`'s parts, isn't counted. `split` counts only its list's elements.
   - Checks come before the work: `join` and strings with expressions inside add up their size first; `format_date` checks room for 3 × its layout. JSON for a list or object is measured first: exactly, escapes in text included. So 60,000 small integers, about 170 KB, are accepted; the first version counted every number as 20 bytes and refused them. Text and JSON write floats the same way.
   - `split` and `flatten` count their elements against 1,000,000, the size of the engine's own memory budget.
7. **Comparison budget**, per evaluation:
   - `in` over a list (one unit per item compared), `==` and `!=` (lists and objects item by item), `<`-type comparisons, `contains`, `startsWith` and `endsWith` all count against **10,000,000 units**. One unit is one value compared, or 64 bytes of text.
   - Past that: "the expression compares too much…". The 10k × 10k `in` that took 2.1 s now stops at about 60 ms, well before the 1 s watchdog.
   - Equality compares numbers by value at any depth, so `[1] == steps.x.list` holds when the list came as int64.
8. **Evaluations:**
   - One evaluation of a template is one evaluation for the limits. In `EvalEach`, each item is one.
   - Each evaluation runs on one goroutine, and one goroutine covers a whole `EvalEach` list. The per-item cost is about 1.4 µs for a two-field template.
   - When the caller stops waiting, the abandoned evaluation stops at its next read of a value, field access or sandbox function call. `EvalEach` also checks before each item.
9. **Templates:**
   - "Only an expression" ignores spaces and line breaks around `${{ }}`.
   - An expression ends at the first `}}` outside quotes and outside braces it opened.
   - **`$${{` writes a literal `${{`.** `${{ '${{' }}` also works.
   - Expressions in keys are refused. Object keys are sorted once, when compiled.
   - In text, `nil` writes as nothing, whole numbers have no fraction, and lists and objects write as JSON.
   - Scan errors (an unclosed `${{` or an unclosed quote) have Offset 0 and the line and column of the `${{` or the quote in the whole string, so they are right in a multi-line string.
   - `$$` before `{{` is the escape, so a literal `$` just before an expression can't be written as `$$`. Write it as an expression: `${{ "$" }}${{ x }}`. `$$${{ 1 }}` gives `$${{ 1 }}`, as the rule says.
10. **Date helpers:**
    - A date (`2026-09-27`) is a calendar day, worked on in UTC. Every day exists and every midnight is `00:00`, even in Pacific/Apia (which skipped 30 December 2011) or Africa/Cairo (DST at midnight).
    - A time (RFC 3339, or without an offset) is read in the pipeline's zone, and its date is the date there.
    - `today()` is the date in the pipeline's zone; `now()` is UTC.
11. **`format_date`** uses placeholders: `YYYY`, `YY`, `MMMM`, `MMM`, `MM`, `DD`, `dddd`, `ddd`, `HH`, `mm`, `ss`. A layout with none of them is an error. Go layouts aren't used, because a model's `"YYYY-MM-DD"` would print those letters as they are.
12. **Errors:** engine messages are reworded in an author's terms ("format_date needs text, not a number"). The rewrite's own names never show; a test checks that. Columns count characters, so they stay right with Persian text.
13. **Shared `Scope`:** Compile only reads a `Scope`; sorting for a hint works on a copy. A Scope can be shared between goroutines.
14. **A nil `*Env`** is an empty environment for `Eval`, `EvalEach` and `WithItem` alike.

## Tests

`go test -p 2 ./internal/expr/` passes; the timing tests are stable over `-count=3`.
- **SPIKE-005's cases** (`spike_test.go`): 59 cases, the spike's 65 minus the 7 that ran with expr's defaults, plus `$env.inputs`. Changes since the spike:
  - whole numbers are integers (`inputs.days % 2` is 1, `round(…)` is `int64(152)`);
  - `* 2` overflow is reported;
  - `1 / 0` is "division by zero";
  - the text messages are those of the 1 MB / 8 MB rule;
  - `format_date` uses `"DD.MM.YYYY"`.
- **The rules** (`expr_test.go`, `template_test.go`):
  - refused syntax with line and column;
  - all problems together; hints;
  - strict fields; functions; integer overflow; division and finite numbers;
  - the limits; numbers;
  - the date helpers across both 2026 DST changes in Berlin;
  - the watchdogs, with the start one shortened for the test;
  - `item`, `Scope` and `Refs`;
  - templates, `$${{`, `EvalEach`;
  - no Go values; imports (no `net`, `os/exec`, `store`, `tool`, `agent` or `pipeline`, also through dependencies).
- **The review's findings** (`review_test.go`): bare names, `??` chains, whole numbers (from `json.Unmarshal`, results, literals, no copy when nothing changes), slicing, `+` chains, the comparison budget (in, contains, ==, < and endsWith on long text; stopped by the budget, not the watchdog), large JSON failing before 1 MB is allocated, a shared Scope compiled from 16 goroutines, one Program and one Template evaluated from 32 goroutines, bare function names, dates in Pacific/Apia and Africa/Cairo, `split` of 2 MB, an abandoned `EvalEach`.
- **The second review's findings** (`review_test.go`): JSON sizes (60,000 small integers in `string()` and in a string; `jsonSize` equal to the real length for numbers, booleans, null and nesting; text and JSON agree on floats), `-0`, unary `+`, `WithItem` and `EvalEach` on a nil Env, exact integer–float comparison above 2^53 and at 2^63, the `$` workaround and `$$${{`, scan error places in multi-line and Persian strings.
- **Benchmarks:** on f50558d with the machine idle, `BenchmarkPerItem` was about 1.4 µs per item, for two expressions, and `BenchmarkInScan` (1,000 × 1,000 `in`) about 9 ms. For this commit the machine was at 93% CPU from another session's tests, so the runs (2.7–3.4 µs and 17–19 ms) are noise, not a measure; the change adds a type switch per number compared.
- **Before handing back:** `go build ./...`, `go vet ./...`, gofmt on the committed files, and `go test -p 2 -short ./...`; results are in the message to Main-Session.

## Open

1. **Race detector not run:** `-race` needs cgo, which is off on this machine. Shared state is limited to one `atomic.Bool` per evaluation, plus the read-only Env and Program; `TestConcurrentEval` runs them from 32 goroutines.
2. **CI:** 6.4 says "the SPIKE-005 cases run in CI". They are ordinary tests of this package now, but Actions is blocked by the billing lock.
3. **For P4-02 and P4-03:**
   - Validation compiles each `with`, `if` and `for_each` with a `Scope`, whose `Item` follows 6.3.
   - The runner builds one `Env` per step, uses `EvalStart` for step-start values, and `EvalEach` under the step deadline for per-item fields.
   - Values in an `Env` must not change after it's built: an abandoned evaluation may still read them.

## SPEC 6.4 text suggestions

- **Syntax**, allowed: "… field and index access (a negative index counts from the end) …". Rejected: add "slicing (`a[1:3]`), unary `+`, a bare `steps` or `inputs`, `?.`, and a function's name without a call".
- **Strict fields:** "A missing field or list index is an error, except in a default chain: in `a ?? b ?? c`, the field reads `a` and `b` give `null` when something on their path is missing or null, and only the last default is strict. `??` covers field and index reads only: `len(steps.a.missing) ?? 0` is an error, and so is reading a field of a number or of text."
- **Numbers:** "Whole numbers are integers, also when they come as a float, as from `10 / 2` or `round(2.5)`, up to 2^53. Integer `+`, `-` and `*` report overflow. `/` gives a float, and dividing by zero is an error, as is a float too large to hold; so the result is always finite. An integer and a float compare by their exact values. `-0` is written `0`."
- **Limits per evaluation:** replace "at most 1 MB of text built" with "each text built at most 1 MB, and at most 8 MB of text built in all, counted across `+`, the text functions and text written into a string; text passed on unchanged doesn't count". Add "comparison work at most 10 million units: an item compared by `in`, `==` or `!=`, or 64 bytes of text compared, so a comparison inside a predicate can't cost the square of a list". Add "split and flatten make at most a million list elements". An evaluation is one value with all its expressions, or one item of a per-item field.
- **Timeouts:** add "An evaluation that nobody waits for stops at its next read of a value."
- **Strings:** add "`$${{` writes a literal `${{`. To write a `$` just before an expression, write it as one: `${{ "$" }}${{ x }}`."
- **Date helpers:** "`date(s)` takes a date (`2026-09-27`) or a time (RFC 3339); a time is read in the pipeline's time zone. Dates are calendar days, so `add_days` never skips or repeats a day. `format_date(d, layout)` uses `YYYY`, `YY`, `MMMM`, `MMM`, `MM`, `DD`, `dddd`, `ddd`, `HH`, `mm` and `ss`; a date's time is `00:00`."
