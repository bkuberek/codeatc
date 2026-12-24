---
status: landed
---
# F8 The Work page after the owner's first look

Branch `feat/radar-view`. Specs: work.md ("The Work page", "One table").

## Scope

Three changes from the owner's look at a real ledger of more than a thousand rows:

- The ready queue with a launch button per item took half the screen above the board. A project with a coordinator (supervised or autonomous) has none now: its coordinator launches, and ready items keep their badge and the Ready only filter. A manual project keeps a compact Ready (N) strip, closed by default, with the launches.
- Ledger titles read like fragments of a description. The ledger's unit cells are a bold title followed by a long description, and the reader took the description's first sentence. A bold phrase is now the title; a Title, Name or Summary column wins; an ID alone takes the first free column; long running text is cut at a clause.
- A long column made the page endlessly tall. Columns scroll inside themselves and draw 50 cards at a time, with Show more.

## Decisions

- **When a bold name is a title:** three words or more, or a name with no digit followed by a sentence longer than a title. A bold ID with a space (`PH1 (a)`, `AB9 (a)`) stays an ID, followed by its title, which keeps the earlier tables and their tests as they were.
- **The ledger was checked read-only**, by a local test that was not committed; the committed fixture is shaped like it with invented content.
- The cut at a clause looks only after the first third of the limit, so a title is never a word or two.

## Tests

- `go test ./internal/daemon/work -run 'TestLedgerTitles|TestAUnitsNameBecomesItsID'`: bold titles, a Title column, an ID alone, IDs with a space, the cutter.
- `node --test web/app/work.test.js`: a column's pages, and the ready rule by autonomy.
- `go test -tags browser -run TestTheWorkViewInABrowser ./internal/integration/browser`: the manual project's closed strip and its launches; no ready block once the project is supervised.
