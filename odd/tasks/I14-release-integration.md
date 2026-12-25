# I14 Release integration

Branch `release/v0.14.0`. Specs: work.md (API tracker credentials and transport, GitHub, Linear, and YouTrack), security.md (proxy-header access).

## Scope

Integrate the API tracker readers, trusted proxy access, and test isolation fixes for the release. Each source branch retains a separate merge commit. Follow-up fixes retain separate commits and regression tests.

## Decisions

Repository-mode GitHub state overrides apply to both assigned and unassigned open issues before readiness is calculated. Closed issues retain their final done or canceled category regardless of an override.

## Tests

The repository-state regression fails before the fix for backlog, blocked, and todo overrides. The GitHub reader tests pass after the fix.

## Not done

Live tracker accounts and a deployed authenticating reverse proxy are outside this integration's fixture-based validation.
