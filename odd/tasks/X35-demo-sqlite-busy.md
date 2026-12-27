# X35 Demo SQLite writer admission

Branch `fix/x35-demo-sqlite-busy`. Specs: data-model.md (Storage), demo.md (History).

## Scope

Make provider-window recording share SQLite writer admission with bulk demo history seeding. Audit standalone store mutations for the same bypass and admit them through the existing context-cancelable queue. Keep history seeding atomic, the existing request budgets, and Postgres statement and transaction behavior.

## Cause and fix

The history step runs bulk seeding, daily rollup and provider-window recording sequentially, before starting the daemons. Its seed cannot overlap its provider-window writes. `RecordProviderWindow` previously executed its insert directly against the pool, competing with another admitted console write in the background for SQLite's database lock instead of waiting for admission. The exact background writer in the original CI failure was not identified. Restoring only the original provider-window direct write through a Go source overlay makes the real-SQLite regression fail with `store: record provider window: database is locked (5) (SQLITE_BUSY)`. The queued implementation passes. The regression uses a held bulk-seed transaction to prove the general contention mechanism, not the demo's exact interleaving; the mechanism matches the writer bypass fixed for the pause path in X13.

Standalone Exec mutations now use a shared helper that holds admission through statement completion. Returning attachment and project-work mutations drain their returned rows under admission too. Desired-revision allocation and machine high-water updates hold admission across their SQLite sequence step and returned-row scan. Existing transaction scopes reuse their admission, and Postgres opens no extra transaction.

The audit also covered session usage, usage backfills, subscriptions, machine availability, schedule updates, launch-queue checks, notification secrets and maintenance, retention batches, worktree outcomes, and owner-session creation and deletion. RawExec now uses admission, covering the demo's machine-history timestamp updates. Migration transactions on a dedicated connection hold admission around migration execution. Database copy already admits its destination transaction; its source transaction is read-only. SQLite backups write a separate output file with VACUUM INTO, without mutating the source database.

Private helpers that issue Exec also use the shared helper when they have no local atomic wrapper, so their existing transaction callers reuse admission and standalone callers cannot bypass it. Direct Exec statements left in repository methods are inside atomic transactions. The underlying connection adapter remains the low-level executor.

## Changed paths

Every production path changed below only adds or reuses writer admission.

| File | Functions |
|---|---|
| `internal/store/attachments.go` | `CreateAttachment`, `CopyAttachments`, `DeleteExpiredAttachments` |
| `internal/store/checkouts.go` | `pinCheckout` |
| `internal/store/coordinators.go` | `bumpAllDesiredRevs` |
| `internal/store/db.go` | `writeOne`, `writeAll` |
| `internal/store/filedeliveries.go` | `ApplyFileDeliveryFact` |
| `internal/store/folders.go` | `putFolderPath`, `folderPathChanged` |
| `internal/store/idle_workers.go` | `superviseIdleWorker` |
| `internal/store/launch_queue.go` | `CheckQueuedLaunch` |
| `internal/store/machines.go` | `SetCapacityAvailable`, `MarkUnreachable`, `bumpDesiredRev`, `NextDesiredRev`, `AdvanceEventsHighWater` |
| `internal/store/messages.go` | `createMessage` |
| `internal/store/migrate.go` | `migrate`, `migrateAdmitted` |
| `internal/store/notifications.go` | `SaveNotificationSecret`, `enqueueNotification`, `writeNotificationLog`, `NotificationPace`, `PruneNotificationLog`, `ReplaceNotificationCiphertext`, `ReplaceNotificationPayload` |
| `internal/store/ownersessions.go` | `CreateOwnerSession`, `DeleteOwnerSession` |
| `internal/store/projects.go` | `SetSetting` |
| `internal/store/repositories.go` | `setHome` |
| `internal/store/requests.go` | `escalateCoordinatorRequests` |
| `internal/store/retention.go` | `deleteInBatches` |
| `internal/store/schedules.go` | `InsertScheduleRuns`, `AdvanceSchedule`, `SetScheduleNext` |
| `internal/store/sessions.go` | `WorktreeOutcome` |
| `internal/store/store.go` | `RawExec`, `exec` |
| `internal/store/subscriptions.go` | `SubscriptionSecret`, `createSubscription`, `RenameSubscription`, `detectedSubscription` |
| `internal/store/terminals.go` | `finishTerminal`, `ApplyTerminalFact` |
| `internal/store/usage.go` | `RecordSessionUsage`, `RecordProviderWindow`, `mergeMinuteDetail`, `UpsertUsageDaily`, `UpsertUsageSession`, `rollupUsageDaily` |
| `internal/store/work.go` | `PutProjectWork` |

Supporting paths: `internal/store/export_test.go` adds `DisableSQLiteBusyWait`; `internal/store/pause_contention_test.go` uses that test-only connection control; `internal/store/usage_contention_test.go` adds the seed/provider regression and its context observer. `docs/specs/data-model.md` documents admission coverage and `docs/specs/demo.md` documents history writes sharing admission with background transactions. This task record describes the cause, audit, and validation.

## Regression

The regression uses real SQLite with two pooled connections. Bulk seeding pauses before its second batch after its first batch has acquired the database writer. The other connection has zero busy timeout. A context observer signals the provider write reaching admission; channels then release the seed. A query hook detects SQL that bypasses admission. Assertions check both the seeded minutes and the persisted provider reading. No sleep orders the test.

A test-only connection-control helper sets the busy timeout without entering the table-writer queue while the seed is held. The existing pause contention test uses this helper too, since RawExec now joins admission.

## Review fixes

Corrected the demo contention explanation and merged writer-admission coverage into the Storage write-transactions bullet. Transaction callbacks must write only through their transaction handle; the spec and `InTx`, `atomic` and `serialized` comments now explicitly warn that writing through the outer store self-deadlocks on SQLite. A context marker cannot protect the original context captured by the current callbacks, so API changes to pass a marked context are deferred separately; no timeout or callback API change is introduced here.

Machine revision and high-water operations now wrap errors after admission, preserving their operation prefixes on cancellation. Migrations also wrap admission failures. The advisory `lockXact` call remains a direct database execution because it runs only inside Postgres transactions. A standalone provider-window cancellation test proves an `exec` caller returns before the held writer releases admission and persists no reading.

## Tests

- The new provider-window regression passes with the fix. Restoring only the original direct write with a source overlay fails with the exact `SQLITE_BUSY` error while bulk seeding holds the writer.
- `scripts/stress.sh -run '^(TestProviderWindowsWaitForBulkUsageSeed|TestPauseWritesWaitForSQLiteWriter|TestOwnerSessionRefreshRechecksAfterWriter|TestProviderWindowCancellationDuringAdmission)$' ./internal/store` passes 20 consecutive runs of each test under load with `-race`: 80 passing top-level runs in 86 seconds. On macOS the script uses two CPU loaders without affinity because taskset is unavailable.
- The demo gate is **not completed on the shared macOS worker: contention**. The loaded attempt reached history seeding at 65.1 seconds and then spent 114.9 seconds in that step before the unchanged three-minute readiness deadline; the next attempt reached it at 53.9 seconds and spent 126.1 seconds there. Neither reported `SQLITE_BUSY`. The run was stopped by its recorded PID and its disposable demo directory and tmux sockets were cleaned. The coordinator will compare history-seeding time against main in CI and decide the remaining demo gate. No timer or seeding transaction was changed.
- Whole-package `go test -race ./internal/store/` passes on SQLite under a temporary home directory. Docker's daemon is unavailable on this worker, so this review-fix pass leaves Postgres verification to CI.
- `GOOS=linux golangci-lint run ./...` with installed version 2.15.0 passes with zero issues. The Linux target avoids an existing macOS-only unused suppression in the daemon; no unrelated source was changed.
- Pre-commit `make hygiene` passes with the generic rules; no private denylist is configured for this review-fix pass. Post-commit hygiene is checked again for delivery.

## Not done

No schema, migration files, UI, or demo time-budget changes. No screenshots are needed for this storage fix. The coordinator owns the CI timing comparison, the remaining demo gate, Postgres verification, and the separately deferred transaction-context API change.
