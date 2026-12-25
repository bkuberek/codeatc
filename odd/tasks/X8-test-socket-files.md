# X8 Test socket files

Branch `fix/test-socket-files`. Spec: session-discovery.md (Test process isolation).

## Scope

Remove owned tmux socket files after stopping disposable servers, including cleanup after failed assertions or process inspection. Extend the shared ownership helper with a final file assertion, and move direct owner-server fixtures to temporary socket paths.

## Decisions

Socket removal is deferred with a fresh bounded kill-server attempt so early returns and exhausted inspection deadlines cannot skip it. Removal errors fail the test, and an independent cleanup assertion fails if the exact owned path remains. Register ownership before terminal harness setup can fail. Preserve the existing process-identity checks and shutdown ordering.

A new shared socket-path helper uses `t.TempDir()` and `tmux -S`. It falls back to a short disposable directory when a long test name would exceed Unix socket limits. Direct owner-server fixtures use it. Tests exercising adapters that require a named socket retain isolated `-L` names; the shared cleanup removes their files. Existing user sockets are never adopted or removed.

Subprocess regressions intentionally fail after starting real tmux, fail process inspection, and leave a stale socket with no live server. Parent-owned fixture paths prove that temporary-directory teardown cannot hide a missed unlink. A separate real-server regression exercises long test names.

## Tests

- Shared tmux helper and both terminal packages pass with race detection under a disposable HOME.
- Full `go test -p 4 ./...` on Postgres 16 in tmpfs, with a disposable HOME and required database access: passed with exit 0. The immediate socket comparison also passed: four entries before and after, zero additions, removals or metadata changes.
- `node --test web/app/*.test.js`: all 286 tests pass.
- `mise x golangci-lint@2.15.0 -- golangci-lint run`: passes with zero issues.
- `go test -tags browser ./internal/integration/browser/ -run '^TestTheTerminalPageInABrowser$'`: passed with required Chromium and a disposable HOME; the socket inventory remained unchanged.
- `go test -p 4 ./...` under a disposable HOME: passed with exit 0. The default socket directory had four entries before and after, with zero additions, removals or changes to names, inodes, modes, sizes or modification times. No pre-existing socket was removed. An immediate post-run comparison overlapped transient socket churn while concurrent tests were active; the exact original inventory returned without removing any extra socket.
- The first full race run was interrupted by signal 143 before completion. Its newly created test socket was cleaned and the original four-entry inventory restored before retrying.
- The additional full SQLite race run reported passing results for every package except `internal/store`, which reached the default ten-minute package timeout while concurrent test load was active. The running store test had been active for two seconds at timeout. The complete non-race suite passed; the changed helper and both terminal packages passed with race detection.
- Post-commit `make hygiene` is required before pushing.

## Not done

No production tmux or command implementation changes. Existing socket debris from unrelated runs is outside this task.
