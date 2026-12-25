# V14 Review fixes

Branch `fix/v14-review`. Specs: [work.md](../../docs/specs/work.md), Jira, API readers, snapshot limits, and omission notices; [data-model.md](../../docs/specs/data-model.md), work summary metadata.

## Scope

Preserve Jira pagination omissions in snapshots on Cloud and Data Center. Restore the review regression and distinguish exactly 500 eligible issues from 501 or more.

The Work view now describes omitted or unscanned items without guessing their state, names each reader’s budget, and distinguishes exact counts from lower bounds. Linear and YouTrack mark their conservative counts. The flag reaches the stream, connection test, and stored summaries. The browser regression uses the production GitHub reader with 501 open issues.

## Decisions

Cloud reports a lower bound of one when the retained final page has a next cursor. Data Center reports its remaining total. Pagination metadata belongs to each read, avoiding shared mutable state between List and Snapshot. The optional `dropped_lower_bound` flag survives API adaptation and additional relay size truncation.

## Tests

- Targeted Jira and work relay tests pass on both deployments, covering exact and lower-bound counts, exactly 500 issues, 501 issues, larger totals, and metadata preservation through relay framing.
- `go test ./internal/daemon/work/... ./internal/console/work -count=1` passes.
- Chromium regressions pass for 501 open GitHub issues and a capped Jira Cloud snapshot with an unknown total. The browser asserts the entire notice, including the count and reader budget.
- `TestConsoleIconActions` passes on desktop and phone. Screenshots show the playback Pause icon and the omission notices.
- Full `go test -race ./... -count=1` passes on SQLite and disposable Postgres 16 with tmpfs data. Runs use Go 1.26.12, a disposable HOME, and installed tool binaries directly; an initial unresolved shellcheck shim required correcting the test PATH.
- Full `go test -tags browser ./internal/integration/browser -count=1` passes on SQLite and Postgres with Chromium required.
- `node --test web/app/*.test.js` passes all 290 tests.
- `mise x golangci-lint@2.15.0 -- golangci-lint run` reports zero issues.
- `make hygiene` passes with the private denylist.
- `git merge-base --is-ancestor c644f12 HEAD` exits 1, confirming that the excluded change is absent.

## Pause action

The shared Pause action now uses two vertical playback bars in the console’s 24-unit, rounded stroke style. Resume keeps its play icon. The G8 action inventory and console API spec describe the new symbol. The icon browser test checks the project header’s Pause drawing on desktop and phone.
