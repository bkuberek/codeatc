---
status: landed
labels: [work-board]
---
# G1 Backlog and To do

Branch `feat/owner-blockers`. Specs: work.md ("The state table", "Task files", "The Work page"), deployment.md ("Visible changes on upgrade").

## Scope

The owner defined what the Work board's columns hold: Backlog is what is pending, in the queue; To do is what was opened or is next in line, for workers to claim; Blocked, In review and Done are as named. The task files reader's default state table follows it:

- `todo`: todo, to do, open, ready, next, up next.
- `backlog`: backlog, queued, proposed, planned, not started, new, pending, paused, deferred, icebox, later.

An item with no state of its own (a task file's checklist with nothing checked, a ledger row with an empty State cell) is `todo` when it is ready and `backlog` while it waits on something. A ledger row with an empty State cell used to be `unknown`. Each board column's heading carries its meaning as a tooltip. Beads is unchanged.

## Decisions

- A task file with neither a status nor a checklist stays `unknown`: a markdown file with nothing to say about its state may not be a task at all (this repository's own task records are such files), and Backlog would claim it is queued work.
- A ledger row with an empty State cell under a `Landed` heading stays `done`; the readiness rule applies only to a row whose state is still unknown.

## Steps

- [x] work.md's state table, Ready and the columns' meanings; deployment.md's visible change
- [x] the reader's word table and implicit items by readiness
- [x] the columns' tooltips
- [x] tests and fixture counts

## Tests

`go test ./internal/daemon/work/...` (the word table, the TOML and status-line fixtures, implicit items by readiness, the Landed row), `node --test web/app/*.test.js` (the columns' meanings), and the Work view's browser test with its board counts updated.

## Not done

Nothing.
