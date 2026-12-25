# G2 Work swimlanes

Branch `feat/board-links`. Spec: work.md ("The Work page").

## Scope

Group Columns and List by the tracker's assignee or a ledger section's heading. Add a remembered lane filter shared with Radar, and show each lane's in-progress, in-review, and blocked counts.

## Decisions

Reuse the reader's assignee field, which already carries a ledger's owner column or section heading. Trim names and sort them naturally; keep Unassigned last and visible even when empty. Preserve the snapshot's lanes when another filter empties them, and preserve a saved lane missing from a newer snapshot so its filter can be cleared. Keep paging, sorting, and scroll positions independent within lanes.

## Tests

The Node suite passes with tests for grouping, state counts, natural sorting, missing and empty lanes, combined filters, and saved preferences. Browser tests use the real ledger reader and exercise Columns, List, Radar filtering, empty lanes, counts, and reload persistence on desktop and phone in both themes. The earlier done-item browser matrix also passes with lanes enabled. Screenshots cover both grouped views and filtered Radar.
