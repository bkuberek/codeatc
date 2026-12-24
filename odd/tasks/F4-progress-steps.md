---
status: landed
---
# F4 Steps in atc_progress

Branch `feat/radar-view`. Specs: work.md ("atc_progress", "Sessions on an item", "Database cost"), coordinators.md ("The brief"), data-model.md ("Sessions and generations", "Migrations", "Event catalog").

## Scope

`atc_progress` and `atc progress` take optional steps, `done` of `total`, so that the sessions radar (F5) can place a session by how far it is through its item rather than by its state alone. The steps travel from the tool through `atcd`'s socket and the machine link to the console, which stores them in two new nullable columns of `sessions` (migration `0021_work_steps.sql`, in both backends), answers them in the reply and adds them to `session.work_changed` and to the sessions on a Work item. The brief's `tracker.report` clause asks workers to report steps when they know their step count.

The session list's JSON gains the progress fields in F5, with the radar that reads them.

## Decisions

- Both or neither, `0 <= done <= total`, `1 <= total <= 10000`: a fraction needs both, and a total of zero has none.
- A call without steps keeps the stored ones, as a call without a state keeps the state, so a note alone does not reset the radar. A call that names another item clears them: they were the last item's.
- The steps do not set the state. A session that finishes says `state done` as before; the radar puts a session at the centre on either.
- The write-on-change rule compares the steps too; the rate limit and the owner's refusal are unchanged.
- Postgres checks both-or-neither and `done <= total` in a table constraint; SQLite cannot add one with `ALTER TABLE`, so the store checks it before it writes. The schema test does not compare `CHECK`s.

## Tests

- `go test ./internal/protocol ./internal/store ./cmd/atc ./internal/mcpserver ./internal/console/work ./internal/console/coordinators`: body shapes, write-on-change with steps (kept, repeated, cleared by another item, refused shapes), the CLI flags and their refusals before `atcd`, the steps through the console to the Work view, and the brief's golden files.

## Not done

- The Work view's cards do not show the steps yet; the sessions radar is their first reader.
