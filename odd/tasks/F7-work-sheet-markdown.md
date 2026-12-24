---
status: landed
---
# F7 The work item sheet renders markdown

Branch `feat/radar-view`. Specs: work.md ("The Work page", "One file per item", "One table"), owner-requests.md ("Rendering the detail").

## Scope

A report said the item sheet of the Work page did not render markdown. The sheet did pass the body to `markdown.js`, so three things made it look raw: the renderer had no tables, checklists or rules and drew headings as bold lines, so a task file's tables and a ledger row (whose body is a `| Column | Value |` table) showed their pipes; a task file with a byte order mark, or spaces after a front matter fence, kept its front matter in the body; and a ledger row was a table of cells rather than fields. This fixes all three.

## Decisions

- `markdown.js` gains headings as `h3` to `h6` (below the page's own), GFM tables with alignment and `\|`, checklists with a box that is an image of "done" or "not done" for a screen reader, and rules, still built with `createElement` and text only. Messages and owner requests get the same, which is what "the same renderer" means.
- A ledger row's body keeps atcd's form, so an older atcd works with the new page: the sheet recognises the `| Column | Value |` header and shows each cell as a term and its markdown.
- The body drops a first heading that repeats the title, and the separate Checklist section shows only when there is no body, so neither shows twice.

## Tests

- `node --test web/app/markdown.test.js web/app/work.test.js`: headings, tables (alignment, inline markdown, escaped pipes, ragged rows, a pipe that is no table), checklists, rules, no markup from text; a ledger row's fields; the dropped title heading.
- `go test ./internal/daemon/work -run TestFrontMatterLeavesTheBody`: plain, BOM, CRLF, spaces, TOML.
- `go test -tags browser -run TestTheWorkSheetRendersMarkdown ./internal/integration/browser`: a task file's sheet and a ledger row's at desk and phone size in both schemes, with screenshots.
