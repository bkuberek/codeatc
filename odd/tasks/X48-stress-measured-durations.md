# X48 Stress measured durations

Branch `ci/stress-measured-durations`. Specs: deployment.md (stress gate), CONTRIBUTING.md (Stress gate).

## Scope

Read duration artifacts from the latest successful main push CI run with the default read token. Browser shards and unit/system reports supply per-test elapsed times. The planner takes the largest measurement with a 1.5 safety factor and rounds up; unmeasured browser and Go tests use 240 and 10 seconds respectively. Complete selection, repetition counts and budget enforcement remain unchanged.

## Decisions

Bound API responses and decompressed reports to 64 MiB, bound lines to 1 MiB, accept only current-attempt report names and passing top-level selected tests with positive durations no greater than 22 minutes. Invalid or missing reports retain defaults. Read ZIP members without extracting paths.

## Tests

`go test -race ./scripts/stresscheck` passed. Parser tests cover malformed, oversized, unknown, skipped and invalid duration data; a synthetic heavy/light browser plan demonstrates conservative fallback rejection and measured selection acceptance.

## Round 2

Keep selection early and plan only after the Go and browser jobs publish their reports. Tests without main measurements use this run's reports, with the same bounds and safety factor; main remains authoritative. Missing measurements in both sources retain defaults. Target 1100 estimated seconds per chunk, leaving margin within the unchanged 1320-second runtime deadline. Estimates cannot bypass the deadline or repetition verification.

The package race tests cover a current-run artifact for an unmeasured browser test and splitting a 1220-second estimate below the new target. CI proof dispatch results and planned versus actual durations are reported to the coordinator.

## Review fixes

Scope stress result artifact names and downloads to the workflow attempt so a replanned full rerun cannot count stale chunks. Overwrite the selection artifact on reruns. Remove Actions read permission and planning token variables from selection. Match duration reports against the exact module package, including the root package, and emit bounded, token-free diagnostics for unavailable or malformed duration sources. Restore escaped tabs in string literals and document the conservative default's four-chunk limit.

Fake API tests cover run wire validation, attempt, expiry and size filters, exact ZIP report member selection with decoys, and module identity. The new tests use in-memory data without processes or timing waits.

Validation: `go test -race ./scripts/...`, `actionlint`, and `make lint` passed; the final duration parser changes also passed the stresscheck package race tests. Hygiene passed before commit and is repeated after commit. The initial scripts run failed because a temporary HOME selected a mise shim; rerunning with the installed shellcheck binary passed.

## Chunk rerun resolution

The plan artifact now includes its planning attempt and matrix. Aggregate verification downloads result artifacts into separate directories, validates names and backend/chunk identity, and selects the highest eligible attempt for every planned chunk. Full replans exclude older attempts and unplanned chunks; partial reruns retain passing chunks from the original plan. Empty selections remain accepted without planning metadata.

Unit coverage includes single-chunk reruns, smaller replans with stale extra chunks, missing eligible results, and malformed artifact directories. Actionlint and repository lint passed. The first scripts suite run encountered a shellcheck shim configuration error under temporary HOME; validation was repeated with the installed binary.
