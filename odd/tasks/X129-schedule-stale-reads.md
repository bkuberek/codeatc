# X129 Schedule firing and PATCH stale reads

Branch `fix/x129-schedule-stale-reads`. Spec: schedules.md ("Firing", "Routes", "Tests").

## Scope

Two reads that happened outside the transaction that acts on them:

- `fireSchedule` read the `time_zone` setting before its transaction began, so a zone change that committed between that read and the row lock computed the next run in the old zone. The zone is now read inside the transaction.
- `PATCH /v1/schedules/{schedule}` loaded the row without a lock and decided "nothing changed" from it, so a concurrent write could make it skip a needed update. The load, the no-change check and the write now run in one transaction under the row's lock.

## Decisions

- The zone is read from the stored `time_zone` row (`Queries.TimeZoneNow`), not the store's memory copy: the memory copy changes only after the settings transaction returns, so it can lag a transaction that took the events lock just after that commit. Every settings write holds the events lock, so the row cannot change under a firing or a PATCH.
- PATCH keeps its answers: the same errors, one `schedule.updated` event, no write for a change that changes nothing.
- `TimeZoneNow` reads through `storedTimeZone`, and the store's next-run computation (X103) calls `TimeZoneNow`: one read of the zone row. PATCH wakes the timer only when it wrote.

## Tests

- `TestFiringReadsTheZoneInsideItsTransaction` and `TestPatchChecksNoChangeOnTheLockedRow` commit the competing change at a test seam just before the transaction begins. Both fail with the reads outside the transaction and pass with this change.
- The schedules, store and console packages with `-race` on Postgres and SQLite, lint and `make hygiene`.

## Not done

Nothing left.
