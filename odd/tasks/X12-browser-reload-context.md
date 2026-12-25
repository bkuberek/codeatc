# X12 Browser reload context

Branch `fix/browser-reload-wait`. Specs: console-api.md ("Tests of the UI"), work.md ("The `work` relay", "Tests").

## Scope

Make Work subscriptions recover when a reload cancels the first subscriber, and make browser readiness checks survive navigation replacing the execution context.

## Causes and decisions

The console published a new project hub before loading its sessions and owner requests. If that read failed or its request was canceled, acquisition returned before starting the relay. A second subscriber could join the published hub before its idle timeout and receive no items, no reading indicator, and no error. A controlled cancellation during the first session read reproduced that silent empty view.

Initialize the hub privately. Publish it only after the read succeeds, rechecking for a hub another subscriber initialized concurrently. Reuse that hub so concurrent initialization cannot create duplicate relays. Failed initialization leaves nothing for the next subscriber to join. Database reads stay outside the module mutex.

The previous browser predicate poll retained an execution context across navigation. The original loaded tests reproduced `Inspected target navigated or closed` and missing-context errors after reloads. The navigation helper's generic load wait can also finish on an old application's fragment navigation. Reload checks now subscribe explicitly to the document load event before issuing the reload, then require the new document to be complete. A shared predicate wait retries only the recognized context-replacement protocol errors under one deadline. JavaScript errors and unrelated protocol errors remain failures.

The owner-blockers preference check now waits for its first owner-request snapshot before reloading. The browser regression drives navigation from inside an active predicate, checks that reload discards an old document marker, verifies the deadline for a false predicate, and verifies that a JavaScript error fails immediately.

## Tests

The deterministic canceled-first-subscriber regression failed on the previous publication order. After the fix, that regression and a 16-subscriber concurrency check each passed 50 repetitions with the Go race detector.

- `go test -race -p 4 ./...` passed with a disposable home and the installed ShellCheck binary first on `PATH`. The first attempt encountered a tool-shim trust error; using the actual installed binary resolved it.
- `go test -race ./internal/console/work` passed on SQLite. The Work and console packages passed with the race detector on Postgres 16 in a disposable Docker container whose data directory used tmpfs. The targeted browser cases, including effort settings and the navigation regression, also passed on Postgres. The container was stopped afterward.
- `node --test web/app/*.test.js` and `mise x golangci-lint@2.15.0 -- golangci-lint run` passed.
- The additional browser-tagged lint check leaves pre-existing findings in `launch_queue_test.go`, `message_files_test.go`, `nested_test.go`, and `notifications_test.go`; none is in the changed files.
- Screenshot capture passed for desktop and phone tracker settings, effort settings, and the owner-blockers page in both themes.
- The full Chromium browser suite passed on the final code with `ATC_BROWSER_TESTS=1`.
- The original code failed 4 of 150 top-level tracker and owner-blockers runs in a 50-repetition loaded baseline, reproducing both missing-context and navigated-target errors. The browser fixes alone then passed all 50 repetitions.
- With the production fix included, each of `TestLinearTrackerSettings`, `TestYouTrackSettings`, and `TestOwnerBlockersOnTheWorkPage` passed 50 loaded repetitions with no failures. That covers 50 desktop and 50 phone runs per tracker, and 50 runs of each of the four owner-blockers size/theme combinations. `TestBrowserWaitAcrossNavigation` also passed 50 repetitions. Four background CPU workers and the test binary shared the same four CPU cores; the test binary used `-test.count=50` and a 30-minute deadline. Readiness checks observed conditions throughout.
- Post-commit `make hygiene` passed with the private denylist after the production commit.
