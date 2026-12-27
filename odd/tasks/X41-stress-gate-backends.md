# X41 Stress gate backends

Branch `ci/stress-backends`. Spec: deployment.md ("Pull-request stress gate").

## Scope

Select once, balance exact tests into bounded chunks, run each chunk on SQLite and Postgres, and verify complete per-test coverage across both backends. Keep Chrome stable, quarantine exclusions, validated trailers and existing dispatch rules.

## Decisions

Use conservative count estimates rather than downloading duration reports: 240 seconds per browser test, 20 seconds per other test and 120 seconds per package build. Choose the smallest number of chunks fitting 22 minutes, capped at four per backend. Runtime deadlines remain authoritative and never drop tests. Reuse one compiled package binary for the tests assigned to its chunk.

The aggregate requires two complete backend result sets per selected test, no failing rounds, and all rounds passing on at least one backend. All-backend skips identify the test by package and name. Empty plans launch no stress runners.

## Tests

Stdlib Go unit checks cover complete selection preservation, chunk sizing, oversized selections, backend-specific skips, all-backend skips, missing results, partial passes and exact top-level log parsing. Workflow validation, shell lint and package assignment checks are run alongside the affected Go packages and Go lint.

## Not done

CI proof runs are recorded after execution.
