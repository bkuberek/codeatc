# CI17: stress gate leaves out tests that need another OS

Branch `fix/x115-ci17`, built on `fix/x115-macos-path-checks`. Specs: deployment.md ("Pull-request stress gate").

## Scope

Merge batch #283 failed `tests` at `stresscheck verify`: X115's macOS-only tests skip on the Linux runners, and the gate fails a test that "skipped on every backend". Nine tests failed this way (`internal/daemon`, `internal/daemon/attachpath`, `internal/daemon/terminal`, `internal/daemon/work`, `internal/daemon/work/files`).

## Decisions

- One helper, `testos.Only(t, "darwin")` in `internal/testos`, skips with `os-only: needs darwin`. The gate recognizes that message and nothing else, so a test cannot hide behind a skip without naming its OS.
- `stresscheck record` sets `os_only` on a result row when every skip of the test carried the message. `stresscheck verify` reports a test as `not stressed: needs darwin` when every round skipped on both backends with the same system; a partial skip, a different system, a failure or a missing chunk still fails. The planner still plans the test (it cannot know the skip before it runs), so the exclusion is in verification.
- `scripts/stress.sh` treats a run whose every skip is OS-only as "not stressed" instead of "no test ran". It asks `stresscheck osonly LOG`, so it applies the same rule as the verifier.
- Review fixes: the declared OS is read only from the skip's own reason (the log line just before `--- SKIP`), so `t.Log("os-only: needs darwin")` followed by `t.Skip("no tmux")` is an ordinary skip; and every skipped round of a test must declare the same OS, in `record` and in `stress.sh` (one function, `skipNeeds`/`uniform`). A mix fails both.
- Coverage of those tests: the macOS CI jobs of proposal 0013 run them once per pull request; the 20 loaded runs need a person running `make stress` on a Mac. Written in deployment.md and CONTRIBUTING.md.
- X115's six files use the helper in place of their `runtime.GOOS != "darwin"` skips. Skips that depend on the machine (no Data volume alias, case-sensitive volume) stay plain skips: they are not declared OS reasons.

## Tests

- `go test ./scripts/stresscheck/ ./internal/testos/`: `TestRecordMarksASkipForADeclaredOS`, `TestAnOSOnlyTestIsNotStressedButAnyOtherSkipStillFails`, `TestSkipsOnlyOnOtherSystems`.
- Review regressions: `TestAMarkerInEarlierLogOutputDoesNotExemptAnOrdinarySkip`, `TestRoundsOfOneTestMustDeclareTheSameOS`. `stress.sh` on throwaway tests: an OS-only test exits 0 with the note; a log-then-skip test and a test alternating darwin and windows exit 1.
- `scripts/stress.sh` with a plan of one OS-only test and one ordinary test: the first is "not stressed: needs darwin", the second passes. `stresscheck plan` and `verify` on that selection (20 rounds, both backends): exit 0 with the note; exit 1 with the marker removed.
