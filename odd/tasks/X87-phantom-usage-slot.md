# X87 Phantom empty usage slot on SQLite

Branch `fix/x87-phantom-usage-slot`. Specs: data-model.md ("Usage").

## Scope

When a newly learned lane or project moves a minute's counters to its stored label, the old-label `usage_slot` row is deleted once empty. `removeEmptyUsageSlot` required `cost_usd` to be exactly 0. On SQLite cost is `REAL`, so `0.1 + 0.2 - 0.1 - 0.2` leaves about 2.8e-17 and a zero-token `unassigned` row stayed forever. Postgres (`NUMERIC(12,6)`) was never affected.

## Decisions

- Emptiness tests `abs(coalesce(cost_usd,0)) < 0.0000005` (half of the Postgres cost scale) instead of exact zero, in one SQL form that works on both backends. Integer counters stay exact. No migration and no change to stored values.
- Written into data-model.md next to the slot description.

## Tests

- `TestEmptiedSlotIsRemovedDespiteCostDrift` failed on `main` on SQLite and passes after the fix, on SQLite and Postgres.
- `go test -race ./internal/store/` on SQLite and Postgres.

## Not done

Float noise of the same size can remain in the surviving slot's cost; it is below display precision and was left alone.
