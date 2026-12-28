# TASK-100 — Page forms and filters must read numbers the user's way and keep the values they did not change
**Type:** Task
**Status:** Done
**Gate:** 4
**Needs:** P3-06, P3-07, P3-08

## Goal
A code review on 2026-12-25 found four faults in the values that page forms and filters read and write (5.2, 5.5). All four were found by reading the code; none was run or reproduced.

Items 1 and 2 are one question: how a typed number is read. Forms and filters need one way to read a number, in the user's locale, and to write the value they show. Persian and Arabic digits and the Persian decimal (`٫`) and grouping (`٬`) marks must keep working. Today both readers take both digit sets. `plainNumber` (forms, `internal/native/kit/formblock.go`) turns `٫` into a point and deletes `٬` wherever it stands, so `۳٬۵` is 35. `readNumber` (filters, `internal/native/kit/filterblock.go`) turns both marks into the locale's own and accepts grouping only where the locale puts it.

## Scope
1. **A form must not read "3,50" as 350.** `plainNumber` deletes every comma without looking at the locale, so `3,50` is saved as 350 and `1,5` in a whole-number field as 15. A form reads as `readNumber` does, says "Not a number" for what it can't read, and keeps a whole number exact past 2^53. A loaded value or a default is shown with a point in every locale (`valueOf` in `internal/viewwrite/values.go`). It must be written the locale's way, or an unchanged German form would refuse `1.5` and save `1.125` as 1125. A text field that writes a number column is read by `parseNumber` (same file), which deletes `٬` anywhere too and must not.
2. **A number filter must not change or refuse its own value.** With German formats, a value of 1.234 (a fraction) shows as `1.234`, and leaving the field unedited makes it 1234, while 1.5 gives "Not a number". `filterText` shows the value with `plainText`, which always uses a point, and reads it back by locale. Leaving a field with unchanged text must do nothing. The value is shown the locale's way, with all its digits.
3. **An update form's date field must not cut the time off a stored timestamp.** The user changes another field of a row that holds `2026-11-26T10:00:00Z`, saves, and the column becomes `2026-11-26`. `valueOf` reads the first 10 characters, and `Submit` (`internal/viewwrite/form.go`) writes every field. An unchanged day leaves the stored text exactly as it was, and a changed day keeps the time of day. The form shows the day the table shows, in the computer's zone, also near midnight.
4. **An update form must save a row whose NOT NULL text column holds empty text.** Saving any other change fails with "note needs a value", though the field is not required. `read` turns blank text into NULL, and `Submit` refuses NULL for a NOT NULL column on every update. On an update, a `text` or `textarea` field left as it was keeps what the row holds, also in a column that allows NULL. An emptied text field writes `''` to a NOT NULL column, and a required field still needs a value.

## Rules
- No new dependency.
- 5.5 gets a sentence for items 1, 3 and 4.

## Done when
- A table test of the one reader in `en`, `de`, `fa`, `fr`, `de-CH` and `en-IN`, for forms: `3,50` is 3.5 where the comma is the decimal and is refused in `en`. Persian and Arabic digits and marks read as today, and `۳٬۵` is refused.
- A test that an update form in `de` with stored values 1.5 and 1.125, saved unchanged, writes the same numbers.
- A test that a number filter holding 1.234 and one holding 1.5, in `de`, keep their value when focus enters and leaves.
- A test that saving another field leaves a stored timestamp unchanged, also near midnight in a zone far from UTC. A test for a changed day.
- A test that a row with `''` in a NOT NULL text column saves after another field changes, and still holds `''`.

## Result
Merged on 2026-12-28. Report: [TASK-100-report.md](reports/TASK-100-report.md).

- All four faults were reproduced with failing tests, and are fixed. One claim of item 1 was not quite right: an untouched 1.5 in a German form was saved as 1.5; only typed numbers went wrong.
- **More than the ticket asked:** an update form writes only the fields the user changed. It used to write every field, and so put old values over newer ones.
- **A change for users:** forms no longer read `.5` or `1e5`, as filters already didn't.

### Open
- Not seen in the running app.
- A load that rounds its own column (`round(price, 2) AS price`) still writes the rounded number when the field is left alone. It can't be told from a value the load means to set.
- A load that cuts the day in a way the app doesn't know, as `CASE … THEN date(at) END`, still writes the day alone. The known ways are in the report.
- `date()` of another table's column with the same name, within a day of this one, counts as this column's own day.
- An insert form refuses empty text for a `NOT NULL` column without a default.
- A break typed into a text with CRLF line breaks is `\n`, so the text can hold both.
