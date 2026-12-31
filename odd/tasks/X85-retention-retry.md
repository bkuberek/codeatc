# X85 Retention retry

Branch `fix/x85-retention-retry`. Specs: data-model.md ("Retention").

## Scope

A failed nightly retention run logged "retention failed: trying again later" with a one-hour wait, waited that hour, and then went back to the top of the scheduler loop, which computed the next 03:30: the following night. The promised retry never ran, so a failure (a Postgres restart, or on SQLite another writer holding the file past the busy timeout) skipped about a day of usage slot repair and deletes, and on SQLite the night's backup, which runs only after a successful run.

The scheduler in `internal/console/serve.go` now remembers that the last run failed: after the one-hour wait it runs retention again instead of rescheduling, hour after hour until a run succeeds, and only then waits for the next 03:30. Waiting for 03:30 (settings read, zone, zone change) moved into its own function, unchanged.

## Decisions

- Retries continue every hour until one succeeds, with no cap: each attempt is the same idempotent job, and stopping early would bring back the skipped night. A retry still in progress at the next 03:30 replaces that night's run rather than adding one.
- A change of the time zone during a retry wait does not cancel the retry; the zone applies to the 03:30 computed after the next success.

## Tests

- `TestFailedRetentionIsRetriedAfterTheRetryWait` (the Q3 hunt's test, extended): a second SQLite writer holds the database through the 03:30 run and the first retry, both fail and ask for the one-hour wait; once released, the second retry deletes a 200-day-old event and the next wait is until the following 03:30. It fails on the base (`wait after the failed run = 23h0m0s, want the 1h retry`) and passes with the fix. It runs on SQLite only, because it needs a run to fail without a hook; the scheduler it checks does not depend on the database.
- `go test -race ./internal/console/` on SQLite and Postgres; the stress gate on the new test.

## Not done

Nothing.
