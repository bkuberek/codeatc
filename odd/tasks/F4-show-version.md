---
status: landed
---
# F4 Show the version

Branch `feat/show-version`. Specs: console-api.md ("Web UI", Versions; `GET /v1/settings`).

## Scope

The console's version shows in a quiet footer on a desk, under "Signed in as" in the More menu on a phone, and on Settings, "This console", with the build's commit and date. The Machines page (list and detail) shows each machine's atcd with a subtle badge when it differs from the console's. A release version links to its GitHub release tag in a new tab; `dev` and `0.0.0-SNAPSHOT` show no link.

## Decisions

- `console` in `GET /v1/settings` gains `commit` and `built`. The UI reads it once through `API.consoleInfo()` and keeps it, so no page adds a request.
- Older atcd: "update available" (warn). Newer atcd: "newer than console" (muted). A version that is not a release gets no badge.
- The desk footer is hidden on a phone, which has the More menu.

## Tests

- `web/app/version.test.js`: link rule, comparison, badge, build line.
- `internal/integration/browser/version_test.go`: desk and phone, light and dark.

## Addition: one-row header

The desk header was two rows (brand and account, then the sections). The sections now sit in the top bar after the brand: one row of 56px, labels collapsed to icons with tooltips below 1400px, the phone layout below 721px. `internal/integration/browser/header_test.go` checks 1440, 1280 and 1024 px in both themes.
