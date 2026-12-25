# X2 Codex managed lane discovery

Branches `fix/codex-lane-split` and `release/v0.12.0`. Specs: session-discovery.md ("Merge algorithm"), terminal.md ("Capture the provider session ID"), worker-protocol.md ("Heartbeat", error codes), roles.md ("The supervisor").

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

## Round-three executable resolution

The process table on macOS can contain only a relative argv[0], leaving `Exe` empty. Discovery's previous fallback filled private Codex metadata, while wrapper checks read the unchanged table. A valid forking launcher therefore failed handoff and managed stop.

Discovery and managed stop now use one executable-path cache to resolve every executable on the candidate's ancestor path through the OS source (lsof/readlink). Successful lookups and definitive `ErrGone` results are cached by PID and process start time; reused PIDs cannot inherit them, dead keys are discarded, and transient failures may be retried. The OS lookup takes precedence over an absolute argv[0], and changed command identity invalidates its cached result. Discovery's Codex metadata reads that resolved table too. Explicit Node/nodejs Comm is accepted as wrapper proof when the path is unavailable. An executable named `codex` cannot wrap another Codex, including different versioned installs. Intervening processes are restricted to provider or Node wrappers, so a shell that has not exec'd away refuses the path.

Both managed-stop regressions run against real tmux with the native source and with a macOS-shaped source that parses relative argv[0] and empty executable paths, resolving the executable through the underlying OS source. The nested-Codex test's precondition now reads executable identities through that source as well. Discovery regressions exercise fallback lookup for bound and unbound native children, and versioned Codex parents retain their own lanes. Cache tests cover all processes on the path, successful reuse, transient retries, and PID reuse. The new wrapper and macOS-shaped stop tests reproduce failures against the restored pre-fix code. Native macOS execution remains for a macOS runner; these regressions were executed on Linux.

The standing-role relaunch sentence now follows its supervisor list, and the worker-protocol error table documents `403 approval_required`.

## Tests

Round-three validation on the release branch:

- Race-enabled discovery and terminal suites passed, including both native and macOS-shaped stop cases, versioned Codex lane ownership, OS lookup precedence over argv[0], and the resource-limit regression.
- Full race-enabled SQLite suite passed except the known local `TestInstallScriptShellcheck` failure from the unavailable shellcheck shim.
- Full race-enabled Postgres suite ran against a disposable tmpfs-backed container, including migrations through 0029. A telemetry integration test intermittently observed output before input rollups; its existing wait checks only that both sessions have some rollups. The isolated test passed three consecutive retries. The shellcheck failure also remains.
- Full browser suite passed. The integration task retained desk and phone screenshots of Settings General, Coordinator, and brief preview.
- Node UI tests: all 269 passed. Lint: zero issues. Hygiene is checked after this commit.

Earlier implementation validation:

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

## Review fixes

V12b caches transient executable-lookup failures until one reconcile interval after the failed call. Discovery supplies its configured clock and scaled interval, so slow lsof failures no longer repeat on every cycle while holding discovery's lock. PID reuse and changed command identity invalidate the failure cache immediately; successful resolutions and definitive process-gone results retain their existing cache behavior. Native `codex-*` release assets and loader metadata (`/usr/lib/dyld`) cannot prove a wrapper.

Race-enabled discovery and daemon terminal tests pass, including deterministic retry-deadline, successful-retry caching, PID reuse, command changes, native release assets, and loader evidence. Final whole-repository validation is recorded in V12b.
