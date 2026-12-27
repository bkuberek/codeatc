# X43 Serve migration cancellation in startup tests

Branch `fix/x43-serve-migrate-canceled`. Spec: deployment.md (atc-tower serve).

## Scope

Fix the readiness check in the console startup tests. The reported failure at settings_test.go:91 is the error returned by stopping the console, not the initial startup error. Stopping explicitly cancels the context passed to migrations.

## Decisions

The old helper released a selected port before starting Serve and accepted any HTTP response on that port as readiness. A foreign responder can therefore make the helper stop Serve while migrations are still running. The migrator and writer admission pass through the caller context without canceling it. The inspected startup, options, migration and storetest paths do not differ at the reported G18 commit.

A private option reports the listener address after this Serve instance binds, exposed to tests through export_test.go only. Startup helpers use port zero and wait on that instance's signal or its returned error. No timeout increase or migration cancellation suppression is involved. The other console startup test uses the same signal before its health probe. A repository search found no other startup helper combining a released port with any HTTP response; the demo already has its own readiness callback.

## Tests

The foreign HTTP server regression deterministically demonstrates that the old HTTP check accepts another server, while Serve fails to bind and emits no bound-listener signal.

- `go test ./internal/console/`: passed on SQLite.
- `go test -race ./internal/console/`: passed on SQLite and disposable Postgres with tmpfs storage.
- `mise x golangci-lint@2.15.0 -- make lint`: package classification passed; lint reported zero issues but exceeded its default time budget under concurrent load. A direct rerun with `golangci-lint run --timeout=20m` passed with zero issues.
- `make hygiene`: passed with the private denylist.

An unmodified SQLite `-race -count=20` run reached the default ten-minute package timeout while applying migrations, without reproducing the reported cancellation. Loaded runs on the unmodified base and the exact G18 commit were stopped after the deterministic proof was established; neither is claimed as a successful stress gate.


The stress gate passed: `scripts/stress.sh -run '^(TestServeSettlesTheTimeZone|TestServeMigratesListensAndStopsOnItsContext|TestServeReadinessRefusesForeignHTTPServer)$' ./internal/console` completed all 60 top-level test runs (20 per test), with `-race` and two CPU loaders, in 1340 seconds. On macOS the script runs on all CPUs because taskset is unavailable. No runs skipped or failed.
