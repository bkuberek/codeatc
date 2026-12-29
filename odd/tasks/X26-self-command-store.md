# X26 Persist coordinator self commands

Branch `fix/x26-self-command-store`. Specs: coordinators.md ("How the console applies this") and data-model.md ("Coordinator self commands").

## Scope

Store a coordinator's queued `/compact` or `/rename` across console restarts. Migration 0048 creates `self_commands` on SQLite and Postgres, and the database copy registry includes the table. The coordinator module reads the rows each tick instead of holding an in-memory queue. Queue failures return an error rather than accepting a command that was not stored.

The migration 0047 regression locates that version explicitly so subsequent migrations do not invalidate its setup. SQLite uses canonical `INTEGER` declarations so the schema comparison agrees with Postgres.

## Decisions

Use a separate table because the console types self commands; `pending_commands` feeds the daemon's worker-command delivery. Keep one command per lane, the existing replacement reply, and the first request time for identical text in the same generation. Shutdown leaves rows intact. Ended lanes and changed generations drop silently; TTL expiry retains the coordinator notice. Conditional deletion matches lane, generation, request time, and text so an observed command cannot delete a newer replacement.

## Tests

The restart regression constructs a fresh coordinator module over the same store and drives its ticks explicitly. It checks that a busy coordinator's queued command is typed once after becoming idle, removes the stored row, and checks that expiry after restart sends one notice without typing. The store regression checks replacement, repeat-request TTL preservation, stale deletion, actor round trips, and idempotent deletion.

`make stress` passed all five selected tests 20 times each with `-race` and CPU loaders on SQLite and Postgres: the restart regression, replacement/TTL regression, migration 0047 regression, fresh schema inventory, and copy-table inventory. On macOS the script uses all CPUs because `taskset` is unavailable. `scripts/test-packages.sh check`, `golangci-lint run --timeout 20m`, and `make hygiene` passed.

`go test -race -timeout 30m ./internal/console/coordinators` passed on SQLite and Postgres. The aggregate package budget accommodates the full suite on a loaded machine; individual test waits are unchanged. The schema inventory and database-copy checks also passed on both backends.

`go test -race -timeout 30m ./internal/store` passed on both backends. Full `internal/integration` race runs completed on both backends with the same three failures in untouched discovery/messaging tests on macOS: `TestSessionsReachTheOwnerWithTheirStateAndALane`, `TestARestartOfTheConsoleLosesNothingAndRepeatsNothing`, and `TestAMessageReachesAnIdleSessionThroughItsPaneAndWaitsForABusyOne`.

## Not done

The macOS integration discovery/messaging failures are reported for Linux verification; this change does not alter discovery or message delivery.
