# X13 Demo pause under database load

Branch `fix/demo-pause`. Specs: data-model.md (owner sessions and storage), security.md (sign-in), coordinators.md (kill switches), and demo.md (history and tests).

## Scope

Make the pause path wait in the store's write queue while daemon uploads hold SQLite's writer. Queue both the kill switch's desired-revision broadcast and a due owner-session timestamp refresh. Keep the read-only authentication fast path and the existing request budgets and demo retry window.

## Cause and evidence

A race-enabled demo run confined to one CPU with another CPU-bound process reproduced the CI startup failure. The first pause exceeded the request deadline; the next failed with `store: bump every desired rev: database is locked (5) (SQLITE_BUSY)`. Temporary statement timing measured the broadcast's `UPDATE machines` at 5.18 seconds, matching SQLite's busy timeout. Successive daemon upload transactions could reacquire the database writer while this standalone mutation waited outside the store's writer queue.

The pause handler reads the project, sets its pause and cancels pending approvals in a transaction, stops pending coordinator launches, broadcasts a new desired revision, sends notices, and returns the switch states. Its broadcast called `bumpAllDesiredRevs` directly instead of entering the queue. Authentication can also write before the handler: after a minute, `TouchOwnerSession` updated `last_seen_at` outside the queue. Real-SQLite regression cases with an active store transaction and a zero busy timeout failed with `SQLITE_BUSY` for both operations before the fix.

The usage history magnifies CPU load under the race detector, but pause does not query that history. In an initial two-thread race run, history took about 35 seconds and startup succeeded. Under CPU contention, startup crossed a minute and daemon uploads competed with pause. The fix addresses write admission rather than extending a timer or changing an index.

Both CI matrix jobs ran the demo on SQLite. The matrix's Postgres job sets `ATC_TEST_DATABASE_URL` in `.github/workflows/ci.yml`; the `storetest` helper uses that variable for its fixtures. `demo.Run` does not use that helper. In `internal/demo/demo.go`, it passes `console.LoadConfig` a private environment map containing `EnvDataDir` and no `EnvDatabaseURL`. In `internal/console/config.go`, a missing database URL becomes `store.SQLiteURL(DefaultSQLiteFile(cfg.DataDir))`. The process environment cannot override this map. Thus the Postgres job's identical demo failure has the same SQLite cause; it is not evidence of a Postgres row-lock failure.

## Decisions

Use the existing atomic write mechanism for both mutations. Once a timestamp refresh acquires the writer, recheck session existence, expiry, and the current stamp to avoid accepting a session that expired or was deleted while waiting, or stamping again after a concurrent refresh. No migration is needed.

The contention regressions use a real SQLite file and two pooled connections: one holds a write transaction, and the other has no busy wait. Before the fix, both mutations return `SQLITE_BUSY`; after the fix, they wait until the transaction commits and succeed.

## Tests

- The original loaded demo reproduced the pause 503 failure.
- The fixed demo passed under the race detector with `GOMAXPROCS=2`, one-CPU affinity inherited by its child processes, and one competing CPU-bound process. It became ready in about 123 seconds and completed cleanly in about 141 seconds. One pause attempt still exceeded the request deadline under this artificial CPU restriction; the existing idempotent retry then succeeded, rather than exhausting its retry window on writer-lock failures.
- An additional run with two overlapping CPU load processes exhausted the existing three-minute readiness budget. The controlled single-loader rerun above passed; the readiness budget was not extended.
- Both new contention cases failed before the fix and passed after it with the race detector.
- Existing owner-session tests passed with the race detector.
- `go test -count=1 -race ./internal/store ./internal/console/coordinators ./internal/console ./internal/demo` passed on SQLite and with `ATC_TEST_DATABASE_URL` pointing at disposable Postgres 16 in tmpfs. The demo itself used its private SQLite file in both runs, as described above. Go ran under temporary home directories.
- `mise x golangci-lint@2.15.0 -- make lint` passed with zero issues.
- `node --test web/app/*.test.js` passed.
- Pre-commit `make hygiene` passed.

## Not done

No schema, demo timing, or UI changes. No screenshots are needed for this storage fix.
