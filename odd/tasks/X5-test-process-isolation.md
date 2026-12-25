# X5 Isolate and clean up test agents

Branch `fix/terminal-clear`. Spec: [session-discovery.md](../../docs/specs/session-discovery.md#test-process-isolation).

## Scope

Use shared ownership and verified cleanup for disposable tmux servers across discovery, delivery, terminal, and integration tests. Exclude marked fake providers and providers running on known test sockets from production discovery, so test debris cannot appear as observed sessions.

## Decisions

Register cleanup before starting tmux. Snapshot pane-process identities before stopping the server, kill descendants that survive hangup, and wait for their exit without targeting reused process IDs. Fail the test when a server or pane process survives cleanup. Stop and join daemon loops before this cleanup and remove directories afterward. Fake-provider wrappers also set `ATC_FAKE_AGENT=1`. The standalone wrapper test uses no child process that could outlive it.

Production discovery reads only the marker decision from process environments. Explicit fixture and integration process sources remain controlled by their tests; production launch management still sees the full process table.

## Tests

Real disposable tmux tests exercise cleanup of a pane that ignores hangup and termination. Process-source tests cover marker names, empty marker values, known sockets, real-session preservation, and descendant exclusion. Discovery, tmux, delivery, both terminal packages, integration, the shared helper, and fake-agent suites pass with `-race -p 4`. Lint reports zero issues. The integration suite found a file-delivery prompt assertion timeout; a diagnostic rerun passed. This timing concern is tracked during the following timing-flake task.
