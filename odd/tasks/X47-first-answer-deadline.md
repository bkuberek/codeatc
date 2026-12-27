# X47 First-answer deadline tests

Branch `fix/x47-first-answer-deadline`. Specs: [work.md](../../docs/specs/work.md) ("The work relay") and [deployment.md](../../docs/specs/deployment.md) ("Reliable tests").

## Scope

Replace elapsed-time first-answer tests with explicitly controlled deadlines. A silent relay fails only when the test fires its timer; Refresh receives a separate timer that stays unfired while the tracker answers. Snapshot and unscoped-error tests observe timer cancellation directly rather than waiting past a short deadline. The browser timeout test uses the same injection.

## Decisions

The module option installs a timer factory returning an idempotent stop function. Production still uses `time.AfterFunc` with the existing 45-second deadline. The factory is held in unexported options; `WithFirstAnswerTimer` is exported because the separate browser test package imports the normal Work package and cannot use its `export_test.go` declarations.

No deadline is increased and no fixed sleep is added. Folder checks and one-shot reads retain their existing deadlines and their tests that prove the live deadline does not apply.

## Tests

The full Work package passes `go test -race ./internal/console/work/` on SQLite and a disposable Postgres 16 cluster backed by tmpfs. `mise x golangci-lint@2.15.0 -- make lint` passes.

`make stress` passes all three changed Work tests and the changed browser test 20 times each with `-race` under CPU load on SQLite and Postgres. The Postgres run is pinned to CPU 0 beside one busy loop; SQLite uses CPUs 0 and 1 beside two busy loops. Browser runs use the configured Chromium headless shell. Chrome stable is unavailable locally and remains a CI check.

`make hygiene` passes with the configured private denylist.

The full browser package passes with `go test -race -tags browser ./internal/integration/browser/ -timeout 20m` on SQLite and Postgres. The silent-tracker failure screenshot is captured.
