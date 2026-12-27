# X27 Settings scroll readiness

Branch `fix/x27-settings-scroll`. Specs: console-api.md ("Project settings page").

## Scope

Make settings refreshes restore the viewport after fonts and layout settle. Keep the existing browser scroll-preservation assertion and its timeout.

## Decisions

Refresh restoration previously waited for notification rules, then restored scroll and selected a navigation section immediately. Section-link positioning already waited for fonts and stable layout. The browser test used the selected navigation section as its readiness condition, so refreshes published readiness before the same layout guarantees held.

Refreshes now wait for font readiness and an unchanged form position, form height, document height, and viewport over consecutive animation frames before restoring scroll and selecting the section. A newer section request, replacement form, or unmount invalidates the pending restoration.

The browser regression holds font readiness across a refresh, checks that navigation remains unselected, changes layout above the saved viewport, then releases fonts and verifies the original scroll position. Failure diagnostics include the actual and saved scroll offsets.

## Tests

The controlled font-readiness regression failed before the production change and passed afterward in Chrome Stable. Repeated original tests did not reproduce the exact intermittent CI failure locally.

Validation uses temporary homes, a disposable Postgres database in tmpfs, and real browsers.

- `go test -race ./...`: passed on SQLite and Postgres.
- `go test -race -tags browser ./internal/integration/browser`: passed on SQLite with Playwright's headless shell and Postgres with Chrome Stable.
- `node --test web/app/*.test.js`: all 330 tests passed.
- `mise x golangci-lint@2.15.0 -- make lint`: passed with zero issues.
- `make hygiene`: passed with the private denylist.

- `scripts/stress.sh -c 0 -n 20 -tags browser -run '^TestTheWorkViewInABrowser$' ./internal/integration/browser`: all 20 Postgres runs passed in Chrome Stable, with `-race`, pinned beside a CPU busy loop.
- `scripts/stress.sh -c 1 -n 20 -tags browser -run '^TestTheWorkViewInABrowser$' ./internal/integration/browser`: all 20 SQLite runs passed in Playwright's headless shell, with `-race`, pinned beside a CPU busy loop.

Each stress run exercised the wide, desktop, and phone cases. A separate desktop run also captured the clean and dirty settings page screenshots.

## Not done

No timeout changes or unrelated UI changes.
