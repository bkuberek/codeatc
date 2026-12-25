# E1 GitHub tracker

Branch `feat/github-tracker`. Specs: [work](../../docs/specs/work.md), [proposal 0003](../../docs/proposals/0003-trackers-and-work.md), and [coordinators](../../docs/specs/coordinators.md).

## Scope

Add read-only GitHub Issues and Projects v2 tracking on the tracker machine, tracker settings, issue and branch patterns, and the coordinator brief fragment. Credentials stay on the tracker machine; tests use invented repositories and fake GitHub responses.

## Decisions

Use the existing tracker configuration for the optional project, fixed API base URL, and local credential file path. Migration 0031 widens the tracker constraint in both database backends for GitHub, Linear, YouTrack, and Jira, shared by the four phase E tasks. Per-kind registered protocol validators, shared configuration fields and a Settings field-group seam let each task add its reader independently. A shared remote package reads private host-bound TOML credential files (`kind`, `url`, `token`, optional `username`) and makes bounded HTTPS JSON/GraphQL requests; redirects are refused and errors expose only codes. Projects show issue-backed items only; scan at most 500 project items so older closed content cannot cause an unbounded read. Closed issue state wins over project Status overrides.

## Tests

Shared foundation: protocol tests and focused owner API tests pass; migration 0031 preserves project fields and repository/folder references on SQLite and Postgres. The 25 Work UI logic tests pass. Shared transport tests cover private permissions, host binding, symlinks, redaction, redirect refusal, response limits, GraphQL requests, cancellation, and rate-limit retry times, including non-2xx GraphQL rate-limit envelopes with Retry-After. GitHub reader race tests replay invented GraphQL fixtures for repository and project state mapping, unused Status options, open blockers, qualified IDs, detail confinement, the 500-item budget, repeated cursors, backoff, a fake logged-in gh, and credential fallback without network access. The relay adapter test preserves unused state options. Existing work reader tests pass. End-to-end verification follows with Settings and the brief.

## Not done

Other API trackers are separate tasks.
