# X42: a failed test-report upload no longer fails the job

## What

The three steps that upload the `go test -json` stream (unit and system, browser, quarantine) run with `continue-on-error: true`. The stream is a diagnostic for the CI-failure ledger; the tests alone decide the job's result.

## Why

A push run on main failed with every test passing: the browser job's upload got an HTML page from the artifact service five times, the step failed, and the `tests` aggregate went red. That blocked the release candidate for an outage outside the code.

The stress plan and stress result uploads stay fatal: later steps read them.
