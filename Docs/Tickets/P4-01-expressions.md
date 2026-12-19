# P4-01 — Expressions in pipelines
**Type:** Feature
**Status:** Open
**Gate:** 4 (Phase 4)
**Needs:** –
**Requirements:** R-51

## Goal
The sandboxed `${{ … }}` expressions that pipelines use, as a package of their own with no pipeline code in it (SPEC 6.4, SPIKE-005).

## Scope
- **Package:** `internal/pipeline/expr` (or a fitting name). It compiles an expression once and evaluates it many times against an environment of JSON-like values only: objects, lists, text, numbers, booleans and null, never Go values with methods.
- **Engine:** `expr-lang/expr`, as SPIKE-005 decided. It's a new dependency: ask Main-Session before adding it, with the version and whether it is already in the module cache (`GOPROXY=off`). Pin it, and keep SPIKE-005's cases as tests here, because the sandbox depends on the engine's syntax tree types (6.4 "Engine upgrades").
- **Syntax:** only what 6.4 allows. `let`, `matches`, `..`, `$env`, method calls and names starting with `__` are refused when compiled, with the position.
- **Strict fields:** a missing field or index is an error, except on the left of `??`. Every field access is rewritten into a strict lookup.
- **Functions:** `today()` and the date helpers in the pipeline's time zone, `now()` in UTC, and the list from 6.4, including `flatten`. Every other builtin is off.
- **Limits per evaluation:** source at most 4 KB, at most 500 syntax nodes, no list function nested inside a predicate, at most 1 MB of text built (counted across `+` and the text functions), and a finite number as the result.
- **Numbers:** whole JSON numbers that fit in int64 are integers. Integer `+`, `-` and `*` report overflow.
- **Watchdog:** expressions evaluated at step start get 1 s; per-item ones run inside a deadline the caller gives. The engine can't be cancelled, so a timeout only stops waiting.
- **Strings:** a value that is only an expression keeps its type; an expression inside a string becomes text (6.4). One function turns a YAML value with expressions in it into its result, so the runner (P4-03) and validation (P4-02) share it.
- **Errors:** each error has the position in the expression and a short fix hint where one is known, e.g. the parentheses a map literal needs in a predicate.
- **Types where known:** a compile check against a description of the environment (which steps and outputs exist, `item` or not), for validation step 6 (SPEC 10). `item` outside the places 6.3 lists is an error.

## Done when
- Tests for each rule above, with SPIKE-005's cases: refused syntax, strict fields and `??`, the limits (a 1 MB text bomb, a nested predicate, a 501-node expression), integer overflow, non-finite results, the date helpers across a DST change in a named zone, and the watchdog.
- No Go value with methods can reach the environment: a test passes one in and expects a refusal.
- The package imports nothing from `store`, `tool`, `agent` or the network.
