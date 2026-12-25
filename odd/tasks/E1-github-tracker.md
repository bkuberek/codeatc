# E1 GitHub tracker

Branch `feat/github-tracker`. Specs: [work](../../docs/specs/work.md), [proposal 0003](../../docs/proposals/0003-trackers-and-work.md), and [coordinators](../../docs/specs/coordinators.md).

## Scope

Add read-only GitHub Issues and Projects v2 tracking on the tracker machine, tracker settings, issue and branch patterns, and the coordinator brief fragment. Credentials stay on the tracker machine; tests use invented repositories and fake GitHub responses.

## Decisions

Use the existing tracker configuration for the optional project, fixed API base URL, and local credential file path. Migration 0031 widens the tracker constraint in both database backends for GitHub, Linear, YouTrack, and Jira, shared by the four phase E tasks. Per-kind registered protocol validators, shared configuration fields and a Settings field-group seam let each task add its reader independently. A shared remote package reads private host-bound TOML credential files (`kind`, `url`, `token`, optional `username`) and makes bounded HTTPS JSON/GraphQL requests; redirects are refused and errors expose only codes. Projects show issue-backed items only; scan at most 500 project items so older closed content cannot cause an unbounded read. Closed issue state wins over project Status overrides.

## Tests

Shared foundation: protocol tests and focused owner API tests pass; migration 0031 preserves project fields and repository/folder references on SQLite and Postgres. The Work UI logic tests include GitHub Settings patches and error help. Shared transport tests cover private permissions, host binding, symlinks, redaction, redirect refusal, response limits, GraphQL requests, cancellation, and rate-limit retry times, including non-2xx GraphQL rate-limit envelopes with Retry-After. GitHub reader race tests replay invented GraphQL fixtures for repository and project state mapping, unused Status options, open blockers, qualified IDs, detail confinement, the 500-item budget, repeated cursors, backoff, a fake logged-in gh, and credential fallback without network access. The relay adapter test preserves unused state options. Existing work reader tests pass. GitHub brief goldens cover repository and project trackers for launched and adopted coordinators, and the `tracker.find` override. A supervised test-project cycle reads fixture issues, requests and receives owner approval, preserves the GitHub issue and default branch, reports milestones, and checks the coordinator’s approval notice. Browser tests at desk and phone sizes pass Test connection, map an unused project Status option, save it, and show GitHub items without horizontal page overflow. Screenshots are written to the externally supplied `ATC_BROWSER_SHOTS` directory. All 287 Node tests pass. golangci-lint 2.15.0 reports zero issues after removing an unused fixture callback parameter and simplifying three checkout conditions. Full Go and browser verification results follow before delivery.

## Not done

Other API trackers are separate tasks.
