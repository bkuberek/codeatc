---
status: landed
labels: [work-board]
---
# G1 Owner blockers on the Work page

Branch `feat/owner-blockers`. Specs: work.md ("The work item", "Owner items", "Owner requests on an item", "The Work page", "Brief fragments", "Database cost"), owner-requests.md ("A request", "Tools and commands", "The Approvals page", "Data", "Events"), console-api.md ("Work", "Owner requests"), data-model.md ("Owner requests", "Migrations"), coordinators.md ("The brief"), worker-protocol.md ("Owner requests").

## Scope

Every blocked item on the Work page says why it is blocked, and when the owner is the blocker, the owner decides from the Work page.

- **Owner items.** The task files reader reads a ledger's "Waiting on the owner" table (`columns.owner_heading` renames its heading) into items of kind `owner`: the ID is the first column's bold text, the title the "Decides or does" column, and the state `blocked` until the row is closed (under a Landed or Done heading, struck through, or a cell that starts with Landed, Done or Answered). A Waits on entry `the owner: <ID>` that names an owner item, whole and ignoring case, is a dependency on it: in `blocked_by` and in the new `waits_on_owner`. Any other `the <who>: <what>` is an outside reason (`outside`), not `unresolved`.
- **`atc ask --item`.** Owner requests take an optional `item` (at most 200 bytes), from `atc ask --item`, `atc_ask`'s `item` and the machine route; migration `0023_request_item.sql` adds `owner_requests.item` in both dialects. The request views carry it, and `request.created` records its size only.
- **The Work view joins requests.** Each item carries the open requests of its project whose item names it or one of its owner items, read once with the sessions (`store.ListItemRequests`), never per item.
- **UI.** A blocked card says why (Waiting on you and the owner item's title, its blockers as links, an outside reason, the unresolved text or the latest note), with Answer when a request is attached: the Approvals page's request card, in a dialog or inline in the sheet. A Waiting on you strip lists the open owner items, the most items unblocked first. Owner items carry an Owner mark on cards and are squares on the radar. The sheet shows the same.
- **The brief.** For a table tracker, the coordinator's rules say to record owner waits in the table and raise one `atc ask --item` per owner item.

## Decisions

- An owner item's name is matched only through `the owner: `, and the text of an owner link or outside reason is not read for unit names, so `the owner: K8 press setup` names the owner item, not the unit `K8`.
- A request's `item` meets an item when both are equal ignoring case, or equal once made item IDs (`Paid runs cap` and `Paid-runs-cap`), through `protocol.ItemKey`. The console does not check `item` against the tracker.
- The page stops attaching a request the owner answered there at once, without waiting for the next snapshot: the hub reads requests with the sessions, at most once every few seconds.
- Owner items are squares on the Work radar: the sessions radar's diamond already means Codex.
- A card is a focusable element with the button role, not a button, so its blocker links and Answer are controls of their own.
- `item` is redacted like the question, and `request.created` records `item_bytes`, never the item.

## Steps

- [x] Specs: work.md, owner-requests.md, console-api.md, data-model.md, coordinators.md, worker-protocol.md
- [x] Owner items and outside reasons in the table reader
- [x] Migration 0023 and the store's `item`
- [x] `atc ask --item`, `atc_ask`'s `item`, the views
- [x] The Work view's join of requests
- [x] The card's reason, Answer, the strip, the radar's mark and the sheet
- [x] The coordinator brief's `tracker.owner`
- [x] Tests: reader, store on both backends, routes and tools, join, node, browser

## Tests

- `go test ./...` on SQLite and on Postgres 16 (a disposable container in tmpfs).
- `node --test web/app/*.test.js`: the strip's order and counts, the reasons, the attached requests.
- The browser suite with headless Chromium, including `TestOwnerBlockersOnTheWorkPage` at 1440 × 1000 and 390 × 844, light and dark: the reasons, the strip, Answer opening the request inline and answering it, and the radar's legend.
- `golangci-lint run ./...` and `make hygiene`.

## Not done

- The owner table's "What waits on it" column is shown in the detail only; the links come from the Waits on cells.
- A Beads tracker has no owner items: a request with `--item` attaches to the issue it names.
