# TestAFileIsDeletedAndPutBack: the flaky "still listed" check

On 2026-12-14 the `dark` subtest failed once at files_test.go:242 ("the deleted file is still listed") during a loaded `go test -short` run.

## Cause: a race in the test, not a bug in the app

The test made two waits, and neither one proved that the reload had landed:

1. `Drain(len(x.f.Bucket.Deleted) == 1)` becomes true as soon as the fake bucket's `Delete` returns on the background goroutine. That can happen before `Stores.DeleteFile` posts its follow-up to the UI loop. That post is what calls `Shell.Changed(p)` (Rev++). The wait could therefore end with Rev unchanged. It also read the fake's map without its lock.
2. `Drain(Files.Folder(p, "", Rev).Folder != nil)` is true straight away, even after Rev moves on. When `Files.Folder` sees a new rev for the same prefix, it copies the old listing into the new view ("what it shows stays until the list is in") and starts the list in the background. So `Folder != nil` held the old listing, which still had photo.png.

The test passed only when the background `List` happened to post before the check ran. On a loaded machine it sometimes didn't.

The app has no bug here. Showing the old listing while the new one loads is deliberate (it avoids a flash of an empty panel). The list's post then replaces it. Nothing can leave a stale listing on screen: if the list fails, the error replaces it.

Repro: I added a temporary 30 ms sleep to the fake bucket's `List` (reverted afterwards, not committed). The old test then failed every time, in both subtests, with the same message at line 242. The new test passed.

## Fix (test only: internal/native/shell/files_test.go)

- Before the Delete, record `rev := Shell.Rev[p]`. Then wait until `Rev[p] > rev` **and** the top folder no longer lists photo.png. A stale listing always holds the file, so the wait can only succeed once the reload is in. `Drain` gives up after 5 s and the test fails with both revs in the message.
- Undo: the old wait for `Folder != nil` here proved nothing. It now waits until Rev moves past its value before Undo and the file is listed again.
- New helper `fixture.listed(key)`.

The other waits on this pattern are first loads: `filesTab` (the top folder before the tab was ever shown), `notes/` (a new prefix, so nothing is kept), and `View(...).Loaded` / `Object != nil` (files opened for the first time). In each of these, `nil → loaded` is a real transition, so I left them as they were.

## Checks

- `GOPROXY=off GOMEMLIMIT=1500MiB go test -p 2 -count=20 -run TestAFileIsDeletedAndPutBack ./internal/native/shell/` passed while `go test -p 2 -short ./...` ran at the same time.
- `go build ./...` and `go vet ./internal/native/...` are clean. gofmt is clean on the committed (LF) content.
- Full `go test -p 2 -short ./...` (the load run): exit 0, all 52 packages ok.
