# TASK-108 — A query stops at its time limit, and a linked folder's rules stay cheap and complete
**Type:** Task
**Status:** Open
**Gate:** 4
**Needs:** P2-01, P3-02, P4-13

## Goal
A code review on 2026-12-25 found three faults in the query workers and in the rules of the linked folder. All were found by reading the code; none was run, reproduced or measured.

## Scope
1. **A time limit that waits too long.** Two agent queries hold both query workers for up to 10 s while a view or page is saved. The save's SQL check has 2 s, and the wait counts (2.2). But `Pool.Query` (`internal/sqlworker/pool.go`) doesn't watch that limit while it waits, so it fails only when a worker frees. The save then says preparing the query took too long and to make it simpler, which is wrong. Either the check's 2 s start when a worker takes it, as for view queries (`TimeoutOnSlot` in `QueryColumns`, `internal/store/agentquery.go`), or its wait ends at 2 s. Every request whose wait counts must end at its deadline, with an error that says the workers were busy. That error must not turn into "make it simpler" (`run.prepare`, `internal/view/validate.go`).
2. **A huge .gitignore.** This one is plausible: the cost was not measured. The user links a repository whose `.gitignore` is 1 MiB of one-character lines (8.5). `parseRules` (`internal/workspace/ignore.go`) would compile about 500,000 patterns, and every entry is then matched against all of them. The time limit and Stop are checked only between entries (`Root.walk`, `internal/workspace/walk.go`), and a listing without a pattern has no time limit. First measure the time and memory of one listing and one search on such a folder. Then cap the rules per file and in total, check the time limit and Stop while rules are parsed and matched, and say in the result when rules were left out.
3. **Blocked files below an odd folder name.** On Linux and macOS, a linked folder holds a directory with a line break in its name, with a `.env` in it. `read_file` and `search_code` can read it, though `.env*` is on the blocked list (8.5). The patterns from `parseRule` and `globRE` use `.`, which stops at a line break. Folder rules such as `.ssh/` miss below such a name too, and so do `.gitignore` lines. A name with a line break must match as any other name does. Windows doesn't allow such names.

## Rules
- No new dependency.
- The cap never drops a line of the blocked list without an error.

## Done when
- A test with every worker busy: the SQL check and an agent query end at their limit, not later, and the message says the workers were busy.
- A test that saving a view at such a time doesn't ask for a simpler query.
- The measured cost of the large `.gitignore` is written in the ticket's result.
- A test that a `.gitignore` over the cap lists within the limit, stops on Stop and says rules were left out.
- A test of the rules (it can run on Windows, since it needs no file) that `.env*` and `.ssh/` match below a folder name with a line break.
- If the wait no longer counts for the check, SPEC 2.2 says so.
