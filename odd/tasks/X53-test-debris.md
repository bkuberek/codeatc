# X53 Test debris

Branch `fix/x53-test-debris`. Specs: session-discovery.md (test isolation and dead sockets), deployment.md (disposable database containers).

## Scope

Probe socket listeners before invoking tmux so dead socket files cause no subprocess or warning each discovery cycle. Preserve those files and retry the cheap probe so a new server at the same path can be discovered. Add a labeled, tmpfs-backed Postgres test helper with a one-day in-container lifetime and age-based cleanup that reports by default.

## Decisions

The existing shared tmux helper already removes owned sockets and has a detached pipe watchdog for abrupt test exits, with a real-process regression test. Retain it and verify that regression rather than adding a second ownership mechanism. Never claim pre-existing files or unlabeled containers.

## Tests

Validation results are recorded after running the affected race suites, loaded stress gate, lint, hygiene, and a real disposable Docker container smoke test.

Passed: discovery/tmux, discovery, daemon/discover, discovery/merge and fixtures/capture race suites; listener tests for 20 runs under CPU load with race detection; lint (zero issues), staged hygiene and shellcheck. A real Docker smoke test verified the label, report-only cleanup, and explicit stop/removal. The unchanged tmuxtest package fails its provenance assertion when the process environment is still pending; the first run also hit long macOS temporary socket paths, corrected by setting TMPDIR=/tmp. Integration and watchdog stress outcomes are in the private validation report.

## Not done

No existing socket files or containers were deleted. The unrelated pending-environment assertion is reported separately rather than broadening this task. The full 24-hour expiry interval was not waited out in the smoke test.

Coordinator review: treat only ENOENT and ECONNREFUSED as absent sockets. Timeouts and other probe errors fall through to tmux so a busy live server cannot disappear because its connect probe timed out. An injected timeout regression verifies tmux is still called.
