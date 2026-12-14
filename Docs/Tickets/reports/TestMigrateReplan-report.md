# TestMigrateReplan: timing race fixed

## What failed

On 2026-12-14, `TestMigrateReplan` failed once under load (`go test -p 2 -short ./...` next to other runs). The test holds the writer with an uncommitted `ALTER TABLE prices ADD COLUMN extra`, starts `Migrate` in a goroutine, sleeps 300 ms and releases the writer. When the goroutine had not planned within those 300 ms, it planned after the commit, saw `extra`, and succeeded, so `err` was nil. The migration code was right. The test raced.

## Fix

- `internal/store/project.go`: `ProjectDB` has a new unexported field, `migratePlanned func()`. It is nil except in tests.
- `internal/store/migrate.go`: `Migrate` calls `p.migratePlanned()` (when it is set) after the plan on the reader and its checks, right before `doConn` queues for the writer. When the field is nil, production behaviour is unchanged.
- `internal/store/migrate_test.go`:
  - `TestMigrateReplan` sets the hook to close a channel. It waits on that channel instead of sleeping, then releases the writer and clears the hook (the test calls `Migrate` again later).
  - `TestMigrateSnapshotOnWriter` used the same sleep. It doesn't fail when the race goes the wrong way, but then it no longer tests anything: the migration plans after the write, so the snapshot holds `late` whichever connection takes it. It now waits for the same signal, so it always checks a snapshot that was queued behind the held writer.

After review, both tests wait with `select` on `planned` or `done`. A migration that returns before it plans now fails at once with its error, instead of hanging until the test timeout. Both tests also set the hook back to nil after the signal, so it fires only once. A rerun of the two tests with `-count=20` passed 40/40.

## Other sleeps checked (left as they are)

- `TestMigratePlanned` has no sleep and no concurrency. It is in the run below only because the task names it.
- `TestMigrateLong` (`migrate_test.go`, skipped with `-short`): it sleeps 300 ms so that a write lands while a try on a copy runs. A try on a copy never waits for the writer, so the hook doesn't fit there. If it is late, the write just goes through sooner and the test still passes. It is a timing benchmark by design.
- `export_test.go`: `TestExportCopyWithWorker` waits for a query worker, not a migration. Out of scope.
- The other `time.Sleep` calls in `internal/store` tests are pacing loops or crash-test delays, not this pattern.

## Verification

- `GOPROXY=off GOMEMLIMIT=1500MiB go test -p 2 -count=20 -run 'TestMigrateReplan|TestMigratePlanned|TestMigrateSnapshotOnWriter' -v ./internal/store/`, run twice while `go test -p 2 -short ./...` ran at the same time (once during its build phase, once during its test phase): 120/120 passed. Replan now takes about 0.1 s a run instead of at least 0.3 s.
- The whole-repo `go test -p 2 -short ./...` load run passed in all 51 packages (exit 0).
- `go build ./...` and `go vet ./internal/store/` passed. gofmt shows no diff on the three changed files (checked with CR stripped, because the worktree checks files out with CRLF).
- `-race` wasn't run: `CGO_ENABLED=0` on this machine.
