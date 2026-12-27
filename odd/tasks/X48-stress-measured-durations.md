# X48 Stress measured durations

Branch `ci/stress-measured-durations`. Specs: deployment.md (stress gate), CONTRIBUTING.md (Stress gate).

## Scope

Read duration artifacts from the latest successful main push CI run with the default read token. Browser shards and unit/system reports supply per-test elapsed times. The planner takes the largest measurement with a 1.5 safety factor and rounds up; unmeasured browser and Go tests use 240 and 10 seconds respectively. Complete selection, repetition counts and budget enforcement remain unchanged.

## Decisions

Bound API responses and decompressed reports to 64 MiB, bound lines to 1 MiB, accept only current-attempt report names and passing top-level selected tests with positive durations no greater than 22 minutes. Invalid or missing reports retain defaults. Read ZIP members without extracting paths.

## Tests

`go test -race ./scripts/stresscheck` passed. Parser tests cover malformed, oversized, unknown, skipped and invalid duration data; a synthetic heavy/light browser plan demonstrates conservative fallback rejection and measured selection acceptance.

## Not done

CI proof dispatch and lint results will be reported to the coordinator.
