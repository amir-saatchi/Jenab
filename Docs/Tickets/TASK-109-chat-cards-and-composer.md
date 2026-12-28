# TASK-109 — The chat's cards and composer must act only on what the user meant and keep what they typed
**Type:** Task
**Status:** Done
**Gate:** 4
**Needs:** TASK-035, TASK-019, TASK-054

## Goal
A code review on 2026-12-25 found four faults in the native chat's cards and composer (8.8, 8.10). All four were found by reading the code; none was run or reproduced.

## Scope
1. **A click on a window that has just moved is ignored.** Today the window list can shift as the user clicks, and the click grants access to another window. `Screen.approvalCard` (`internal/native/chat/cards.go`) checks only that the card is not busy, and `MoveGuard` (`internal/native/chat/logic/pick.go`), which does what 8.10 asks, is used only by its test. The window buttons and the single-window *Allow* must do nothing until the card has held its position and size for 500 ms. `Seen` records the position only, so a change of size must call `Moved`, as when *Other windows* unfolds.
2. **A typed *Other…* answer to a single-choice question can be sent.** Today *Submit* sends both a chosen option and the typed text, and `fit` (`internal/agent/approve.go`) refuses with "takes one answer". The recommended option is preselected and can't be cleared, so *Other…* can't be used at all there. In `Screen.questionForm` (`internal/native/chat/cards.go`), typing in *Other…* must clear the option, and choosing an option afterwards sends the option. A `multi` question still sends both.
3. **A failed send must not overwrite what was typed since.** Today the next message's text, files and quote are replaced by the old ones, because the error callback in `Screen.composerView` (`internal/native/chat/composer.go`) restores them without looking. With an empty composer the failed message comes back as it was. Otherwise the failed text goes before the new text, and both sets of files are kept. A newer quote stays, also when the failed message had none. The stores' draft matches what the composer shows.
4. **A failed load of earlier messages is not repeated by itself.** Today `Screen.older` (`internal/native/chat/screen.go`) starts again on the next frame, because the *Earlier messages* row is still first in view. The user gets one error toast per try until they scroll away. After a failure the chat must stop loading on scroll until a click on *Earlier messages* succeeds.

## Rules
- The same behaviour for every model.
- Right-to-left text keeps working in the composer and the cards (5.8).

## Done when
- A test with a set clock: a click on a window button or *Allow* within 500 ms of the card appearing, moving or changing size sends no answer. A later click does.
- A test: with a recommended option preselected, typing in *Other…* and *Submit* sends only the typed text. Choosing an option afterwards sends only the option. A `multi` question sends both.
- A test with a send that fails late: new text, a new file and a new quote typed meanwhile are all still there, with the failed text before the new one. With an empty composer the old message comes back.
- A test with a failing read of earlier messages: several frames make one call and one toast. A click makes a second call.

## Result
Merged on 2026-12-28. Report: [TASK-109-report.md](reports/TASK-109-report.md).

- All four claims were reproduced with failing tests, and hold no longer.
- **More than the ticket asked:** the guard is on every approval in the chat and on other apps' requests, and also covers a key held down. Two windows with the same title no longer share one button's state.
- **A change for users:** on these buttons Space chooses as it goes down, not as it comes up.

### Open
- Not seen in the running app, so also not with a real input method or a real held key.
- The guard sees only the card. A dialog or menu closing over it, or the app's window coming to the front, doesn't count as a move.
- 8.10 says the window list scrolls inside the card; the code shows it in full.
- If the chat was deleted before its send failed, only the error is shown, not the text.
