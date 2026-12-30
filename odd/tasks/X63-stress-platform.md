# X63 Leave tests that don't build on the CI platform out of the stress plan

Branch `fix/x63-stress-platform`. Gate: [CONTRIBUTING.md, "Stress gate"](../../CONTRIBUTING.md#stress-gate).

## Scope

The stress planner (`scripts/changedtests`) selected tests from files that only build on macOS, such as `ps_environment_darwin_test.go`. Its build-tag reading drops operating systems and architectures, and it never looked at file-name constraints. The Linux stress jobs had no such tests to run, so `stresscheck verify` failed the aggregate `tests` check with "missing or incomplete backend results" while every job passed.

The planner now asks `go/build` whether each test file is part of its package on the CI platform (linux/amd64, cgo, `-race`, plus the file's own tags), from the file's name and its `//go:build` line. Files that don't build there are skipped, with their tests and helpers. A file it cannot judge is kept.

## Tests

- `TestTestsThatDoNotBuildOnTheCIPlatformAreLeftOut`: a darwin-only file, by name or by build line, selects nothing, and a changed helper they share selects only the tests that build on Linux. It fails with the check disabled.
- `go test -race ./scripts/changedtests/ ./scripts/stresscheck/` passes.
