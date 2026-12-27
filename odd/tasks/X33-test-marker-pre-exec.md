# X33 Test marker before a tmux pane execs

Branch `fix/x33-test-marker-pre-exec`. Spec: session-discovery.md ("Test process isolation").

## Scope

A forked tmux pane can expose a nonempty, unmarked kernel environment before it execs its program, even when tmux's global environment contains `ATC_TEST_PROCESS=1`. Treat that read as pending rather than deciding the process is unmarked. The existing production filter then excludes the process and its descendants for that scan, caches nothing, and retries.

## Findings

CI run 52045550262 failed `TestATestServersPanesCarryTheTestRunMarker` with `false, nil`. CI used tmux 3.6a; the local tmux is 3.4. The unchanged reader, with temporary diagnostics, passed 200 runs of that real test under CPU load with `-race` on CPU 0. The CI cause is likely the pre-exec window, but is not proven.

A separate probe started a disposable real tmux server without a test-run marker in its initial environment, set the marker in tmux's global environment, and held its pane immediately before `execvp` with a temporary preload library. The child's executable and its parent's were both the tmux binary; its command name was `tmux: server`, and its kernel environment was nonempty and unmarked. This confirms the product gap independently of the CI failure. The probe printed only executable identities, the command name, environment length, and marker booleans, never environment contents. A server started with an inherited marker retained it in the same probe.

## Decisions

- Linux snapshots the executable before reading the environment. An unmarked tmux child whose executable matches its parent's returns `ErrEnvironmentPending`. Reading the executable afterward could miss a child that execs between the environment read and identity check.
- An explicit marker still proves test provenance. Ordinary provider children, different tmux executables, and non-tmux forks retain their normal marker decisions. An unreadable executable or parent identity is an error, never a successful unmarked decision.
- macOS checks child and parent kernel command names before its shared environment reader, without spawning `ps` or inspecting task arguments. A tmux fork is pending for both test-marker checks and lane attribution.
- The existing wait in the real tmux test already retries pending observations; its comment now covers both fork and exec windows. No wait duration changed.

## Tests

- The deterministic procfs fixture failed against the previous product code with `false, nil` for the forked pane and for the new-command-name transition. It covers the pending-to-marked transition at the same PID, marked forks, completed execs, ordinary unmarked providers, different tmux executables, and non-tmux forks.
- The macOS fixture covers forked children through both marker checks and lane attribution, completed execs, different parents, and parent-read failures. The package cross-compiles for macOS; native execution requires a macOS runner.

- `go test -race ./internal/discovery/proc ./internal/tmuxtest` passed both whole packages under a temporary HOME, with the pinned Go toolchain and existing module and build caches.
- `scripts/stress.sh -n 20 -c 0` passed the real tmux marker test 20 times in a row under load with `-race`. The procfs regression, empty-environment, pending-cache, and real mid-exec tests each passed 20 times under the same load: 80 proc test runs total.
- `GOOS=darwin GOARCH=arm64 go test -c ./internal/discovery/proc` passed. The macOS fixtures were compiled, not executed on Linux.
- `node --test web/app/*.test.js` passed all 330 tests.
- `mise x golangci-lint@2.15.0 -- make lint` passed with 0 issues. `make hygiene` passed the generic rules and private denylist.
- Full SQLite and Postgres race suites were started, then stopped at the coordinator's request because CI runs them. They are not claimed as passed. The disposable Postgres container used tmpfs and was stopped.

## Not done

The original CI failure has not been reproduced locally. No UI or migrations changed.
