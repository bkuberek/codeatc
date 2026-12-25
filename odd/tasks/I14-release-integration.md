# I14 Release integration

Branch `release/v0.14.0`. Specs: work.md (API tracker credentials and transport, GitHub, Linear, and YouTrack), security.md (proxy-header access).

## Scope

Integrate the API tracker readers, trusted proxy access, and test isolation fixes for the release. Each source branch retains a separate merge commit. Follow-up fixes retain separate commits and regression tests.

## Decisions

Repository-mode GitHub state overrides apply to both assigned and unassigned open issues before readiness is calculated. Closed issues retain their final done or canceled category regardless of an override.

GitHub uses `gh auth token` only for local credential retrieval. All API traffic uses the shared transport so redirects, environment proxies, request deadlines, and response limits are identical for both credential sources. Credential output uses a writer without promoted buffer interfaces and cancels on overflow.

Linear combines its reset headers before applying the common 5-second minimum and 1-hour maximum backoff.

YouTrack probes one extra issue at the 500-item cap and carries the truncation lower bound through its snapshot cache. Exactly 500 items remain distinguishable from a truncated result.

The radar timing diagnostic spells out its time unit so the private hygiene check does not mistake the abbreviation for an installation-specific identifier.

## Tests

YouTrack regressions reproduce missing truncation metadata before the fix and pass afterward for exactly 500 and 501 eligible issues, including cached rereads.

Linear regression cases reproduce unbounded one-second and one-day delays before the fix; the reader tests pass with the final delay bounded for Retry-After and millisecond reset headers.

The pinned linter requires wrapped-safe credential error handling; GitHub credential fallback uses `errors.As`, and its race tests pass.

The repository-state regression fails before the fix for backlog, blocked, and todo overrides. The GitHub reader tests pass after the fix. GitHub and shared transport tests with the race detector cover fixed credential lookup arguments, immediate output-overflow cancellation, redirect refusal, response cutoff, and request deadlines.

## Not done

Live tracker accounts and a deployed authenticating reverse proxy are outside this integration's fixture-based validation.
