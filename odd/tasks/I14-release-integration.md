# I14 Release integration

Branch `release/v0.14.0`. Specs: work.md (API tracker credentials and transport, GitHub, Linear, YouTrack, and Jira), security.md (proxy-header access), data-model.md (test database setup).

## Scope

Integrate GitHub, Linear, YouTrack, Jira, trusted proxy access, socket-test isolation, upload/browser test fixes, and reusable store test templates. Each of the eight source branches retains a separate merge commit. Jira is the last branch merged. The shared migration 0031 remains one migration pair, preserving project data and references on both database backends.

Resolve overlapping tracker integration points by retaining every provider's validator, reader dispatch, Settings fields, brief context, issue pattern, and branch rule. All API readers retain their 60-second polling interval. The public record and fixes remain separate from the coordinator's release and review workflow.

## Decisions

Repository-mode GitHub state overrides apply to both assigned and unassigned open issues before readiness is calculated. Closed issues retain their final done or canceled category regardless of an override.

GitHub uses `gh auth token` only for local credential retrieval. All API traffic uses the shared HTTPS transport so redirects, environment proxies, request deadlines, and response limits are identical for both credential sources. Credential output uses a writer without promoted buffer interfaces and cancels on overflow. Wrapped credential lookup errors are classified with `errors.As`.

Linear combines its reset headers before applying the common 5-second minimum and 1-hour maximum backoff.

YouTrack probes one extra issue at the 500-item cap and carries the truncation lower bound through its snapshot cache. Exactly 500 items remain distinguishable from a truncated result.

The radar timing diagnostic spells out its time unit so the private hygiene check does not mistake the abbreviation for an installation-specific identifier.

## Tests

The GitHub repository-state regression fails before the fix for backlog, blocked, and todo overrides, then passes afterward. GitHub transport tests with the race detector cover fixed credential lookup arguments, immediate output-overflow cancellation, redirect refusal, response cutoff, cancellation, and request deadlines.

Linear regression cases reproduce unbounded one-second and one-day delays before the fix and pass afterward for Retry-After and millisecond reset headers. YouTrack regressions reproduce missing truncation metadata before the fix and pass afterward for exactly 500 and 501 eligible issues, including cached rereads.

Final validation uses Go 1.26.12 under a temporary HOME, the installed ShellCheck 0.12.0 on PATH, and a disposable Postgres 16 cluster with its data directory in tmpfs. Long runs are detached and retain logs and explicit exit codes outside the repository. All final checks pass:

- `make build`.
- `go test -race ./... -count=1` on SQLite and Postgres, including migration preservation and backend schema equivalence where applicable.
- `go test -v -tags browser ./internal/integration/browser -count=1` on SQLite and Postgres with a required headless browser. Tests wait on conditions and retain desktop and phone screenshots outside the repository.
- `node --test web/app/*.test.js`: 289 passed, zero failures.
- `mise x golangci-lint@2.15.0 -- golangci-lint run`: zero issues.
- Store-template tests with the race detector on both backends.

The initial full Go runs found only an unconfigured ShellCheck shim; using the installed binary resolves that environment failure. The final full runs exit successfully on both backends. Post-commit `make hygiene` checks the complete tree with the private denylist before delivery. The excluded private-history root is checked before every push.

## Not done

Live tracker accounts and a deployed authenticating reverse proxy are outside this fixture-based integration validation. The coordinator owns the pull request, formal review, and release publication.
