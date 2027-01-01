# X128 Files tracker follow-ups

Branch `fix/x128-files-tracker-follow-ups`, stacked on `fix/x95-files-tracker`. Specs: work.md ("The file reader", "The Work view").

## Scope

Three follow-ups from the X95 review.

- **Refusal reasons.** The files reader ran `protocol.ValidBrowsePath` before the `.git` check, so a `.git` match or a path over 1,024 bytes was refused with "its name holds a control character or is not UTF-8". The `.git` check now comes first, an over-long path has its own reason, and the control-character reason is left for what it names.
- **A refused task file next to good ones.** It vanished: not counted, not logged. Every refused match is now counted in `dropped`, and `atcd` logs the first one, quoted. When nothing else was read it is still the read's `file_refused` error.
- **The omission notice.** It blamed a reader limit for every drop. It now lists the causes: the reader limit (where the tracker has one), a size limit, an item the reader refused, or an item that is not valid.

## Decisions

- The count reuses `dropped`, the field the relay already counts invalid items in, so no wire change.
- The notice lists causes rather than guessing one: the frame carries a count, not a reason.

## Tests

All fail on the X95 base: `TestRefusalReasonsNameTheirCause` (files), `TestARefusedTaskFileNextToGoodOnesIsCounted` (work), and the changed `omissionNotice` assertions in `web/app/work.test.js` and the browser test `review_dropped_test.go`.

## Not done

Nothing.
