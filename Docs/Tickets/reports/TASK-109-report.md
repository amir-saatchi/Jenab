# TASK-109: the chat's cards and composer

All four claims of the ticket hold: each was seen failing in a test first.

## What was wrong, and what changed

**1. A click on a moving card.** `MoveGuard` was used only by its own test, so nothing guarded the click. It is now `internal/native/kit/moveguard.go` and in use.
- It notes the card's box as it is painted, which is the box the user sees and clicks on, and compares place, size and what the card offers. A card not shown before counts as just moved.
- A click that allows something counts only when the card held still for 500 ms. A mouse press counts from its start, so a press before a move and released after it is ignored.
- Enter and Space choose as they go down, and the repeats of a key held down choose nothing. MyGo clicks a button on every repeat of Enter, and takes a repeat of Space for a new press, so a key that went down on another card, button or window could allow something once the card was at rest. The repeat mark comes with each key message, so no key-up is needed to tell a new press. The numpad Enter is the same key to MyGo.
- A button that was off, as while an answer is on its way, takes its keys from the next build only. The guard asks for that build at once and counts it as a change, so a key that went down meanwhile chooses nothing.
- Deny always works.
- The same guard is on every approval in the chat, and on the requests of other apps (`internal/native/shell/mcp.go`), where the next card takes the place of the one just answered.
- Two windows with the same title had the same button key and so shared one button's state. The key is the grant now.

**2. *Other…* in a question.** The option chosen before was sent with the typed text. Now typing takes the option out, and choosing an option takes the text out. Clearing the text, or leaving only spaces, gives the option back. A `multi` question sends both, and each question of a form keeps its own.

**3. A send that fails late.** It overwrote text, files, quote and draft. Now the failed text goes before the new text with a blank line between, the files of both stay in the order they were attached, and a newer quote stays. An empty composer gets the message back as it was.
- The text comes back as an edit of the field, so a letter typed at that moment and the caret's place are kept.
- It goes to the chat it came from, also when another chat is open.
- Several failed sends keep the order they were written in, whichever fails first.
- Enter or Send pressed as an earlier send fails sends only what was shown.
- While an input method composes a word, the message waits until the word is done, as the edit would drop it. If the user goes to another chat meanwhile, the message goes into the draft of its own chat.
- It also waits while *Send* or *Stop* is held down. Before, letting go of *Send* sent the message that had just come back as well, and a click on *Stop* was lost, as *Send* took its place.
- The text field has its own key now. It lost the focus when a quote or a file appeared above it.
- *Edit and resend* now updates the draft too.

**4. *Earlier messages*.** A failed read was repeated on every frame: 8 reads and 7 messages in the test. After a failure only a click tries again, with one message for each try. Once a read works, scrolling loads them again.

## Decisions

- An ignored click says so: "This card had just appeared, moved or changed, so nothing was chosen. Choose again." Many ignored clicks show it once. The repeats of a held key say nothing.
- On these buttons Space chooses as it goes down, not as it comes up. That way one rule covers both keys.
- Less than 1 px is no move, so a card that trembles can still be answered. A slow drift adds up and counts. Deny is the way out in every case.
- An ignored click does not start the 500 ms again.
- Scrolling by the user counts as a move, as the button under the pointer changes.

## Tests

New: `chat/cards_test.go`, `chat/composer_test.go`, `kit/moveguard_test.go`, `shell/mcp_test.go` (all under `internal/native`). They use the test window's clock and no sleeps. With the 500 ms taken out, the guard's tests fail.

Passed: `go build ./...`, `go vet ./...`, `go vet -tags bench ./cmd/...`, gofmt on the changed files, all tests of `internal/native/...` and `cmd/desktop`, and the new tests three times.

## Open

- Not tried in the running app, so also not with a real input method or a real held key. The numpad Enter was checked in MyGo's code only: its test window can't send it apart from Enter.
- The guard sees only the card. A dialog or menu closing over it, or the app's window coming to the front, is not a move.
- SPEC 8.10 says the window list scrolls inside the card. The code shows it in full.
- `internal/native/pages/screen.go` has no card that grants anything, so it needs no guard.
- If the chat was deleted before its send failed, only the error is shown.

## Suggested SPEC text

8.10, in place of the second sentence of "The card holds still":

> A click or key that allows something counts only if the card has kept its place, its size and what it offers for 500 ms. This includes a card that has just appeared or whose list was just unfolded. A mouse press counts from its start. Enter and Space count as they go down, and a key held down chooses nothing more. An ignored click sends nothing and says so, once at a time. Deny always works. The same holds for every approval card, also those of other apps (8.12).

8.8, on the question form:

> A question with one answer sends either the chosen option or the text in *Other…*: typing takes the option out, and choosing an option takes the text out. A `multi` question sends both.

8.3, on the composer:

> A message that could not be sent comes back to its own chat's composer. Its text goes before what was typed since, with a blank line between, its files are added, and a newer quote stays. It waits while an input method composes a word, and while *Send* or *Stop* is held down. If loading earlier messages fails, only a click on *Earlier messages* tries again.
