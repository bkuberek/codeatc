# E4 Jira tracker

Branch `feat/jira-tracker`. Specs: proposal 0003 (Jira), work.md (Jira).

## Scope

Add a read-only Jira Cloud and Data Center reader on the tracker machine, with
project-bound searches, issue details, state mapping, blockers, and a Jira brief.
E1 owns migration 0031 and the shared tracker hooks for the phase E readers.

## Decisions

Scoped Cloud API tokens use the Atlassian API gateway, as Atlassian's token
documentation requires. The credential file binds its token to the configured
API base. Deployment selects Cloud Basic authentication or Data Center Bearer authentication. Cloud cursor repetition fails the read so the Work view
keeps its last good snapshot. An open inward Blocks link prevents readiness even
when its issue is outside the project or the bounded snapshot.

## Tests

The targeted Jira race checks pass: Cloud cursor pages, Data Center offsets,
repeated cursors and duplicate pages, the 500-item bound, status overrides,
external blockers, detail bodies, permission and URL binding refusals, safe HTTP
errors, and rate-limit backoff across refreshes. Fixtures are synthetic Jira API
responses with invented project and issue names; no live tracker account is used.

The Jira brief golden and supervised approval cycle pass on SQLite and on a
disposable Postgres 16 database. Browser checks cover Settings, Test connection,
state mapping persistence, and Work at desktop and phone widths with the real
reader against a local TLS fake. Screenshots are named `e4-desk-settings.png`,
`e4-phone-settings.png`, `e4-desk-work.png`, and `e4-phone-work.png`.

`node --test web/app/*.test.js` passes all 287 tests. The pinned golangci-lint
reports zero issues. `go test -race -p 2 ./...` completes with only the known local
`TestInstallScriptShellcheck` failure: the mise shellcheck shim is invalid. All
other packages pass. After that run, `ATC_BROWSER_TESTS=1 go test -tags browser
./internal/integration/browser/` passes the full browser suite. The suites run
serially, with a temporary HOME.

## Limits

Jira search is eventually consistent. This change does not infer sprint membership
or map administrator-defined priority IDs. The coordinator cycle uses fake
machines and real approval routes, without a live Jira account or an external
write. E1 supplies the shared migration and credential/transport helpers.
