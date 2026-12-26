# X13 Demo pause under database load

Branches `fix/demo-pause` and `fix/owner-refresh`. Specs: data-model.md (owner sessions and storage), security.md (sign-in), coordinators.md (kill switches), and demo.md (history and tests).

## Scope

Make the pause path wait in the store's write queue while daemon uploads hold SQLite's writer. Queue both the kill switch's desired-revision broadcast and a due owner-session timestamp refresh. Keep the read-only authentication fast path and the existing request budgets and demo retry window.

## Cause and evidence

A race-enabled demo run confined to one CPU with another CPU-bound process reproduced the CI startup failure. The first pause exceeded the request deadline; the next failed with `store: bump every desired rev: database is locked (5) (SQLITE_BUSY)`. Temporary statement timing measured the broadcast's `UPDATE machines` at 5.18 seconds, matching SQLite's busy timeout. Successive daemon upload transactions could reacquire the database writer while this standalone mutation waited outside the store's writer queue.

The pause handler reads the project, sets its pause and cancels pending approvals in a transaction, stops pending coordinator launches, broadcasts a new desired revision, sends notices, and returns the switch states. Its broadcast called `bumpAllDesiredRevs` directly instead of entering the queue. Authentication can also write before the handler: after a minute, `TouchOwnerSession` updated `last_seen_at` outside the queue. Real-SQLite regression cases with an active store transaction and a zero busy timeout failed with `SQLITE_BUSY` for both operations before the fix.

The usage history magnifies CPU load under the race detector, but pause does not query that history. In an initial two-thread race run, history took about 35 seconds and startup succeeded. Under CPU contention, startup crossed a minute and daemon uploads competed with pause. The fix addresses write admission rather than extending a timer or changing an index.

Both CI matrix jobs ran the demo on SQLite. The matrix's Postgres job sets `ATC_TEST_DATABASE_URL` in `.github/workflows/ci.yml`; the `storetest` helper uses that variable for its fixtures. `demo.Run` does not use that helper. In `internal/demo/demo.go`, it passes `console.LoadConfig` a private environment map containing `EnvDataDir` and no `EnvDatabaseURL`. In `internal/console/config.go`, a missing database URL becomes `store.SQLiteURL(DefaultSQLiteFile(cfg.DataDir))`. The process environment cannot override this map. Thus the Postgres job's identical demo failure has the same SQLite cause; it is not evidence of a Postgres row-lock failure.

## Decisions

Keep the desired-revision broadcast in the existing atomic write mechanism. A due owner-session refresh instead holds SQLite's writer slot outside a transaction and uses a guarded update followed by a live-session read when no row matches. Postgres runs these statements without opening a transaction or taking the events advisory lock; its READ COMMITTED row recheck handles concurrent refreshes. A transaction scope already owns the SQLite writer slot. No migration is needed.

The contention regressions use a real SQLite file and two pooled connections: one holds a write transaction, and the other has no busy wait. Before the fix, both mutations return `SQLITE_BUSY`; after the fix, they wait until the transaction commits and succeed.

## Queued refresh regression coverage

The original atomic refresh introduced a deterministic failure in `TestTheResourcesRouteAnswersFromTheRing`: authentication added `begin`, the global events advisory lock, and `commit` to a route that otherwise answers from its resource ring. Every due refresh also serialized with unrelated Postgres event writes. The guarded statement removes that transaction and lock; the metrics regression stays unchanged.

Keep four channel-synchronized regressions on both SQLite and Postgres. An active transaction owns SQLite's writer slot and locks the session row on Postgres. A test-only observer signals admission after the initial session read, at SQLite's queue or Postgres's guarded update. Channels order expiry at the current-time boundary, deletion, a competing refresh, or cancellation before releasing the writer. The expiry case moves the stored expiry to the boundary while the writer is held, so Postgres must re-evaluate the guard even though the statement captured its clock before waiting. No sleeps synchronize these cases; timeouts only bound failures.

Expiry and deletion must return `ErrNotFound` and leave no changed timestamp. A competing refresh must return and retain its newer stamp. Cancellation must return `context.Canceled` while the writer is held; on SQLite it must leave persisted state unchanged after a subsequent transaction (on Postgres see the review fix below). Assertions inspect persisted state rather than counting attempted statements: a guarded update matching no row is correct.

`BumpAllDesiredRevs` remains atomic as introduced in the original fix. It broadcasts desired revisions across machines and must still queue behind SQLite writers; this regression concerns the independent owner-session stamp.

## Tests

Owner-refresh regression validation:

- `go test -race ./internal/...` passes on SQLite and Postgres 16 in tmpfs, with temporary home directories and `ATC_TEST_REQUIRE_DATABASE=1` for Postgres. Both runs include the unchanged metrics regression and the four owner-refresh cases.
- `go test -race ./internal/store ./internal/console/metrics` passes on SQLite under a temporary home directory. The resources-route regression is unchanged.
- `node --test web/app/*.test.js` passes all 296 tests.
- `mise x golangci-lint@2.15.0 -- make lint` passes with zero issues.
- Pre-commit `make hygiene` passes.

Earlier X13 validation:

- The queued refresh follow-up passes `go test -count=3 -race ./internal/store` on SQLite and on disposable Postgres 16 in tmpfs, with Go running under a temporary home directory.
- The follow-up passes `mise x golangci-lint@2.15.0 -- make lint` with zero issues and `node --test web/app/*.test.js` with 296 passing tests.
- Pre-commit and post-commit `make hygiene` pass for the follow-up.
- The original loaded demo reproduced the pause 503 failure.
- The fixed demo passed under the race detector with `GOMAXPROCS=2`, one-CPU affinity inherited by its child processes, and one competing CPU-bound process. It became ready in about 123 seconds and completed cleanly in about 141 seconds. One pause attempt still exceeded the request deadline under this artificial CPU restriction; the existing idempotent retry then succeeded, rather than exhausting its retry window on writer-lock failures.
- An additional run with two overlapping CPU load processes exhausted the existing three-minute readiness budget. The controlled single-loader rerun above passed; the readiness budget was not extended.
- Both new contention cases failed before the fix and passed after it with the race detector.
- Existing owner-session tests passed with the race detector.
- `go test -count=1 -race ./internal/store ./internal/console/coordinators ./internal/console ./internal/demo` passed on SQLite and with `ATC_TEST_DATABASE_URL` pointing at disposable Postgres 16 in tmpfs. The demo itself used its private SQLite file in both runs, as described above. Go ran under temporary home directories.
- `mise x golangci-lint@2.15.0 -- make lint` passed with zero issues.
- `node --test web/app/*.test.js` passed.
- Pre-commit `make hygiene` passed.

## Review fix: expiry after a row-lock wait

The v0.15.1 review found that on Postgres the guarded update rechecks a blocked row against the bound it took before waiting, so a session that expired during the wait could authenticate (the code before X13 had the same window). The refresh now checks the returned session against the clock after the statements, and the fallback read takes a fresh time. A new `elapsed expiry` case advances the clock while the refresh waits on the held row; it failed 3/3 on Postgres without the check and passes with it. On Postgres the cases now wait until the refresh is blocked on the row lock (`pg_stat_activity`) before the writer changes it. A canceled refresh on Postgres may still land its stamp once the row frees; the test accepts that, since the stamp grants nothing.

`go test -race -count=10 -run 'TestOwnerSession|TestPauseWrites' ./internal/store` passed on SQLite and Postgres 16.

## Not done

No schema, demo timing, or UI changes. No screenshots are needed for this storage fix.
