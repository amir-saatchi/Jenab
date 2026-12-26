# TASK-099b: a missing field's error names the fields that are there

Base: `aecc636`, branch `task-099b`.

## What changed

- **The error** (`internal/expr/fields.go`, `ops.go`): `missing field "close"; there are "currency", "price", "symbol", "time"`. Other forms: `there is only "price"`, `the object is empty`, `there are "a", "b" and 9 more`, `there are 3 fields with other names`.
- **No default as advice** for a missing field, or for a field of null (`json` is null when the body isn't JSON, so a default would hide that). A missing list index and `?.` keep a shorter one: `use ?? for a default`.
- **The note to tell the user** (`internal/tool/runs.go`): after a missing field, `dry_run` and `run_status` add once, "If the user named this field, tell them in your answer which one you used instead." It stands before the steps' data, in the app's own words. When the run's own error names no field and only a step's does (`on_error: continue`), it starts with what happened: "A step read a field that isn't there. If the user named it, tell them in your answer which one you used instead."
- **Pipelines skill, line 64:** "A missing field is an error that names the fields there are. Use the right one; don't chain guesses with `??`. `??` is for a field some items lack: `"${{ item.note ?? '' }}"`."
- **Alert throttle** (`failurekey.go`): the listed fields are left out of the key. Otherwise the same failure would be told again each time the answer's other fields change. This also holds for a list cut inside a name. A cut between two names or in the closing words leaves a few of those words in the key, but no name; no practical path to it is known.

## Decisions

- **Names are data from outside.** At most 12 names and 200 characters, sorted. A name is shown only when it is at most 40 characters and three words of letters, digits and `_-.:/@$#%()`. So `05. price` and `Time Series (Daily)` are shown; quotes, line breaks, control and direction characters are not, nor letters and marks that show as nothing (Hangul fillers, variation selectors, U+034F, U+17B4, U+17B5). U+200C and combining marks are kept, so Persian and Hindi names show. Others are only counted. A page can still write a three-word name; it stands in quotes among the others.
- **Whole or not at all.** A shortened or escaped name could keep part of a secret that the redaction, which looks for the whole value, misses. Shown names pass the same redaction as every step text; a test has a secret as a name and inside one.
- **The list is made only when the error is told**, so `??` over many items costs no more.
- **One line at the error, and nothing more in line 64.** The result with the note stays in the conversation until the answer. Step 7 of the skill's order of work already says to tell the user of any field that isn't the one they described. That rule alone wasn't followed live; the note repeats it at the moment it matters.
- **Not in the finish notice.** A notice has one stored text: the chat shows it to the user, and all provider encoders send the same text to the model. A text for the model only would need a new field or part, handled in each of them. A model that answers from the notice alone doesn't get the note; `run_status`, which the notice points to, has it. The reason is in a comment at `RunEnd`. Notices of scheduled runs don't have it either.

## Where else the message shows

- The run log, `run_status` and alerts show the recorded, redacted text. The save check only compiles expressions and never gives this message.
- The Pipelines tab isn't in the native UI yet; it will read the same recorded text.
- No scenario matches the text. `_offline_bad.yaml` uses `?? 0` on purpose, as a bad run.

## Tests

Seen failing first: the message's forms, null and index, the throttle key, the note (four pipelines, dry and real), the skill's example; and after the review: invisible characters, the step's note, a cut list. The redaction test guards the new list and passed from the start, as the list goes through the existing redaction. Changed on purpose: one case of `TestHints`, whose hint for a missing field is gone.

Closing checks, all passed. First part: build, vet, bench vet of `cmd`, linux and darwin vet of expr, pipeline, tool and skill, the scenarios check, and the full tests of expr, skill, view, tool, pipeline, scenario and agent. After the review: the full tests of expr, pipeline and tool, build, vet, linux and darwin vet of these three, gofmt. The full suite wasn't run here.

## Added characters

- In every request: 0. No tool description changed.
- Pipelines skill, when loaded: +29 (9,140 to 9,169).
- Only after a missing field: +83 for the note (+113 for the step's), and up to about 230 for the list, twice in a result (the outcome and the step). The old hint (29) is gone.

## Open

- `json.extract` has its own error (`$ has no field close`). It names no other fields and brings no note.
- The older test skill `scenarios/skills/pipelines/SKILL.md` still shows `?? 0`. Changing it would shift the sets that use it.

## Suggested SPEC text (6.4)

> Referencing a missing field is an error that names the fields that are there: at most 12, sorted, each shown whole or only counted, as they are data from outside. Use `??` only for a field that may be absent: `${{ item.note ?? '' }}`. After such an error, `dry_run` and `run_status` ask the agent to tell the user which field it used instead of the one they named (TASK-099).
