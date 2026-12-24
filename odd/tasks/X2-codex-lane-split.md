# X2 Codex managed lane discovery

Branch `fix/codex-lane-split`. Specs: session-discovery.md ("Merge algorithm"), terminal.md ("Capture the provider session ID"), worker-protocol.md ("Heartbeat").

## Scope

Keep a managed Codex worker on its launch lane when it starts another Codex process, and let a working worker leave `starting` when discovery reports before the launch fact.

Read-only journal inspection showed a managed lane first reporting its original process as working, then accepting a different Codex process under the same lane. The second process's exit ended the lane; the original process's next report caused adoption under a new observed lane with role `driven`. Both affected workers held a single writer lock and a matching Codex 0.172.0 rollout. Provider ID capture and rollout parsing succeeded.

The worker stuck at `starting` had working discovery reports before `session.launch_started`. The console discarded rows while the launch was pending, then dated `starting` by the later launch fact. Subsequent working rows retained the original task timestamp and never passed its timestamp comparison.

## Decisions

A Codex ancestor with a bound thread is a session, even when its child also runs Codex. Nested sessions lose the parent's pane, lane, and keyboard routes. An unbound wrapper still lets its native child keep the pane. The console independently refuses updates and ends that name a live lane but differ from its established process key, including PID reuse and heartbeat snapshots. A verified managed owner handoff is the exception: discovery attests the previous key is gone, or belonged to an unbound launch wrapper, and the console requires the same launch and pane before changing its stored key.

The first provider-derived live state replaces process-sourced `starting` regardless of source timestamp, dated at least one millisecond after the stored initial state. Later state changes keep the existing timestamp ordering. This handles both uploads and snapshots without changing the provider binding or generation.

Review identified a launch-wrapper gap: the terminal handler initially records tmux's pane PID, which can be a shell or provider launcher that forks the actual owner. The handoff attestation is persisted with the lane cache, preserves worker authority and the provider generation, and survives a daemon restart before upload. Startup replays live launch identities from the existing launch ledger, so an older lane cache can be repaired without losing a native process's known conversation generation. A persisted handoff takes precedence over the original launch note. A bound owner that still runs cannot hand its lane to a child, including when its writer lock is temporarily unreadable. A prior `/clear` does not confuse the launch's tmux generation with the current conversation generation. A different provider conversation can start the next generation through the normal upload path. Late ends from the replaced process cannot end its successor. Managed stop verifies the tracked owner's start time and membership below the lane's pane root, covering wrappers without signaling unrelated processes.

Relaunch and resume, including coordinator and standing-role restarts through the common relaunch route, clear the old PID and start time while moving the lane to pending. Exec preserves both process fields; ordinary rediscovery reuses the same key. A forked replacement uses the handoff only with complete launch and pane evidence. Sharing a working directory alone proves nothing.

Upgrade both the daemon and console. A worker still on its managed lane recovers from `starting` on its next report. An already ended lane stays ended; its observed replacement is not merged back and does not regain worker authority automatically. No migration or changes to running sessions are required to apply the fix.

## Tests

Two synthetic fixtures derived from the existing redacted Codex 0.172.0 capture reproduce nested process ownership and the launch/discovery timestamp race. Fixture redaction checks cover both. Regression tests fail against the original code and pass with the changes, covering child exit, reused PIDs, updates, ends, snapshots, provider binding, and generation preservation. Additional review regressions cover explicit handoffs for both providers, evidence mismatches, new launch generations, conversation changes, `/clear`, exec, and restarts before and after a handoff. Real tmux tests cover a persistent forking wrapper and stopping its native owner. The handoff regressions fail against the initial implementation.

Validation:

- `make build`: passed with a temporary home and the pinned Go toolchain.
- `go test -race ./...`: all packages passed except the known local `TestInstallScriptShellcheck` failure, caused by mise configuration trust under the temporary home.
- Race-enabled Postgres tests: console, discovery, store, daemon discovery and terminal handling, and integration passed against a disposable cluster with tmpfs storage. The final regression tests also passed on both SQLite and Postgres.
- `go test -tags browser ./internal/integration/browser/`: passed with the configured Chromium executable; no screenshots were requested or retained for this backend change.
- `node --test web/app/*.test.js`: all 254 tests passed.
- `mise x golangci-lint@2.15.0 -- golangci-lint run`: zero issues.
- Fixture goldens and redaction checks passed. `make hygiene` is checked again after the commit.

## Not done

No repair of historical split lanes, provider CLI changes, or changes to running agent sessions.
