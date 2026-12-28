# TASK-100: forms and filters read numbers the user's way and keep what the user did not change

## What was wrong

Each claim of the ticket was reproduced with a failing test first.

- **Form numbers.** The form deleted every `,` and `٬` and always took a point: `3,50` was 350, `۳٬۵` was 35, in every locale. German `1.234` was 1.234, and `1 234,5` and `1’234` were refused.
- **One claim is not quite right.** An untouched 1.5 in a German form was saved as 1.5: the form wrote a point and read a point. Only typed numbers went wrong. It now shows `1,5`, as the tables do.
- **Number filter.** It showed a point and read the user's way. In German, focus in and out turned 1.234 into 1234, and 1.5 was "Not a number".
- **Dates.** An update form cut the time off an untouched timestamp. It also showed the day in the stored text, not the day the table shows.
- **Empty text.** `''` in a `NOT NULL` column stopped every save with "needs a value".
- **Found on the way.**
  - An update wrote every field, so it put old values over newer ones.
  - A choice no longer in the list, or text in a date or number column, blocked saving the other fields.
  - `parseNumber` read `۱٫۵٬۰۰۰` as 1.5.

## What changed

- **One reader, one writer** (`kit/filterblock.go`): `plainNumber` reads the user's writing, `writeNumber` writes it, for forms and filters. A number travels between the form and the store in Latin digits with a point. What can't be read says "Not a number; write it as 1,234.5", with the example in the user's formats.
- **A field left alone gives back what it was given** (`kit/formblock.go`), whatever it can show of it. A filter whose text is unchanged does nothing.
- **An update writes only what the user changed** (`viewwrite/loaded.go`, `form.go`). The form carries what the row's column held (`Loaded`), and a field that still shows it is not written. The column keeps its bytes, or a newer value written since.
- **A changed day** keeps the time of day in the computer's zone, and the text's zone, separator, seconds and fraction. If that time isn't there on the day, or would show as another day, it is the nearest minute that shows as the day picked. Only a day the zone skipped (Apia, 2011-12-30) is written as a date alone.
- **Emptied text** writes `''` to a `NOT NULL` text column, and NULL elsewhere as before. A required field still needs a value.

## Decisions

- **`parseNumber` knows no locale**, so it reads only what a config, a row or a choice holds: a point, or Persian and Arabic marks. `٬` counts only between groups of three. Everything else it accepted, it still accepts. Row actions use the same path and are otherwise unchanged; pipelines and MCP writes do not call it.
- **A `text` field on a number column is shown as a number field.** Otherwise German `1.234` typed there would reach `parseNumber` and be saved as 1.234.
- **"Left as it was" means the field shows what it showed on opening.** If someone changed the row meanwhile, their value stays. A field the user did change still wins, as before.
- **Values a load computes are still written**, as in `'done' AS status`. If the load only cuts the day out of the column, the column's own time is used (see the review below).
- **Saving with nothing changed** closes the form with "Nothing was changed." and makes no change-log entry. If the row is gone, it says so.
- **A NULL check box** is still saved as false (SPEC 5.5).
- **A number typed for a text column** is written digit for digit.
- **Failed submit that discards a new file:** an update form shows the row's own file again. It used to show none, and saving again would have erased it.

## After the review

All seven findings were right.

1. **`date(at)` across zones.** The value alone can't decide: `date(at, '+1 day')`, `date('now')` or a fixed day can equal the day the same time has in another zone. The old prefix test already lost such a day. So the load's text is read: `date`, `datetime`, `strftime('%Y-%m-%d', …)` and `substr(…, 1, 10)` of the column itself, with `'localtime'` or `'utc'`, also in `coalesce(…, '')`, leave the time alone. Anything else that gives another day is written.
2. **`0,500`** is refused in forms, filters and `parseNumber` when the first group starts with 0.
3. **Changed days** when clocks change at midnight: see above.
4. **A select whose value is no choice** shows it, also to a screen reader, until another is picked. A required select counts as filled by it, and an update keeps it.
5. **Nothing changed on a deleted row** says "This row is no longer there."; a failed read is an error.
6. **A write while the form opens.** Each query has its own worker connection, so there is no shared read transaction. The row is read before and after the load, up to five times; if it still changes, the form says to open it again.
7. `TestReadDecimal` is now `TestReadNumberInEnglish`.

Also tested, and right as they were:

- **Undo** restores the fields the save wrote. A value written elsewhere in the row before the save stays. One written after it makes undo stop with a conflict, as SPEC 2.6 says, and nothing changes.
- **Line breaks** in a textarea stay as they are around an edit. A break the user types is `\n`, so a CRLF text can end up with both.

## Tests

- `kit/numberfield_test.go`: typed numbers in the six locales of the ticket; numbers shown, left and typed again in 14 locales, from the smallest to the largest value.
- `viewwrite/loaded_test.go`: rows of awkward values in four zones, changed days with clock changes, newer values, empty text, computed loads.
- `pages/formsave_test.go`: the German form from the database to the screen and back.
- `state/openpages_test.go`: the row's file after a failed submit.

Locale and zone are set by the tests. The new ones also pass with Go's local zone set to New York and Kiritimati; Go on Windows ignores `TZ`, so a temporary test file set it.

## Open

- A load that rounds its own column (`round(price, 2) AS price`) still writes the rounded number when the field is left. It can't be told from a value the load means to set.
- A load that cuts the day in a way not listed above, as `CASE … THEN date(at) END`, writes the day alone when the field is left.
- An insert form still refuses an empty text for a `NOT NULL` column without a default. Nothing is lost.
- `.5` and `1e5` are no longer read in forms, as they already weren't in filters.
- The tests of `cmd/desktop` were not run, since some deal with starting the app. It builds and passes vet.
- Not looked at in the running app.

## Suggested SPEC text

5.5, in place of "`number` reads Persian digits and separators, and keeps a whole number exactly…":

> `number` shows and reads the user's regional formats, as a number filter does (5.2), and Persian and Arabic digits and marks. "3,50" is 3.5 where the comma is the decimal and is refused in English. It keeps a whole number exactly, for `INTEGER` columns past 2^53. A `text` field that writes a number column is shown as a `number`.

5.5, in place of "An update sends every field":

> An update writes only the fields the user changed. The others keep what the row holds, byte for byte, and anything written there since the form opened. A value the `load` computes, rather than reads from the column, is written; the day of the column itself, as `date(at)`, counts as read.

5.5, new:

> A `date` field shows the day the table shows, in the computer's zone. A changed day keeps the time of day and the way the stored text is written; where the clocks skip that time, the nearest one is used.

> A `select` shows a stored value that is none of its choices, and keeps it until the user picks another.

> Emptied text is saved as `''` in a `NOT NULL` column and as NULL elsewhere. A required field needs a value.

5.2, after "A number filter reads the user's regional formats…":

> It shows its value the same way, and leaving it unchanged changes nothing.
