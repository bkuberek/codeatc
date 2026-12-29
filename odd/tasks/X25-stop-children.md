# X25 Stop detached worker children

Branch `fix/x25-stop-children`. Specs: [terminal.md](../../docs/specs/terminal.md) ("Stop" and "Failure cases") and [session-discovery.md](../../docs/specs/session-discovery.md) ("Nested sessions", "Operating system sources" and "Merge algorithm").

## Scope

A managed stop cleans up the launch's detached children before reporting completion or removing its worktree. Discovery excludes Codex `app-server` and `pid-update-loop` helpers even when they run outside the default provider directory without `--listen`.

The review round adds four things:

- A failed cleanup holds the exit report and the worktree until a retry succeeds.
- Shared processes survive a stop.
- macOS reads exact argv.
- The cleanup is bounded and quicker.

## Decisions

Linux records the launched pane's dedicated systemd scope. Scope resolution rejects a scope shared with the pane's parent or the daemon. Tests inject scope operations so they cannot kill the runner's real scope. Stopping one lane leaves another lane's scope and process alive.

The launch ledger retains descendant process identities. Cleanup also finds processes of the same user carrying the exact inherited lane ID and launch generation, including when the original pane has exited. Every child signal rechecks its exact PID and start time. A conversation reset does not change the launch generation used for cleanup.

A stop records `cleanup_pending` on the launch's ledger entry before it signals the provider, and clears it only after cleanup succeeds. While the mark is set, these paths retry the cleanup as a kill first:

- the upkeep, for a dead or missing pane;
- the exit report flush;
- the close of an entry;
- the worktree sweep;
- the start watch.

On failure they keep the worktree and send no exit report. A failed scope kill, a child that outlives the kill wait, and an `atcd` restart mid-stop therefore no longer lose the cleanup. The start watch now keeps the scope, children and mark of the stop that killed its launch instead of rebuilding the entry without them. An idle stop whose guard refused the first signal clears the mark, since nothing was signaled.

The coordinator decided which processes count as shared. A stop never kills:

- a tmux process;
- `atcd` or its ancestors;
- another user's process;
- a Codex helper that serves the user's real `CODEX_HOME` (unset, empty, relative, or the same directory as `atcd`'s);
- a Codex helper whose environment or command line cannot be read.

It does end a helper whose `CODEX_HOME` is private to the lane. The environment allowlist gains `CODEX_HOME` for this. Before a unit kill, the stop reads the scope's `cgroup.procs`. If the scope holds a protected process, the stop leaves the unit alone and ends the scope's other members by PID and start time.

A signal refused with `EPERM` is logged and skipped, so it never blocks a stop. A graceful stop ends its wait as soon as no killable child is left. The recorded children are pruned to live identities and bounded at 256. `launches.json` is rewritten only when they change, and upkeep reads the process table once per pass. macOS reads argv for flags from `kern.procargs2` with its exact `argc` boundaries, so a quoted prompt stays one argument.

Without a dedicated scope, a child that escapes recorded ancestry and clears its inherited markers can escape cleanup. This includes macOS and cgroup v1 hosts. A process that ends without a stop leaves its detached children running. The terminal spec documents these limits. Observed sessions retain their existing stop behavior.

## Tests

Regression tests fail against the original stop and discovery implementations: detached children survive graceful, immediate, and already-exited stops, and both helper commands appear as sessions. With the change, these tests pass using a fake provider that starts a child in a new session.

Additional tests cover scope isolation, rejection of shared scopes, exact lane and generation matching, reused PIDs, and the generation environment allowlist. A fake `systemctl` verifies the exact unit and arguments and checks that a failed scope kill leaves cleanup incomplete.

The review round adds these tests:

- A scope stub fails its stop until released. Neither the upkeep nor the start watch removes the worktree or reports the exit until the retry succeeds. This test fails with the hold disabled.
- A real stop of lane A leaves lane B's marked detached child and provider running.
- Classification covers each protected and each private case: tmux server and client, helpers with an unset, empty, real, symlinked or relative `CODEX_HOME`, an unreadable environment, another user, and a private helper.
- A scope holding a tmux server or a shared helper is never stopped as a unit, and only the lane's own member is signaled.
- An `EPERM` child does not block the stop.
- A graceful wait ends when the children exit.
- Pruning, the bound, and no rewrite when nothing changed.
- The own-scope refusal, with invented scope paths and a fake runner.
- `cgroup.procs` parsing.
- The macOS quoted prompt: a portable parser test and a darwin `Flags` test.

No test resolves a unit from its own process or touches a systemd unit. Go checks use temporary home directories and the pinned toolchain.

## Not done

Native macOS execution requires a macOS runner. Linux tests exercise the shared marker cleanup, and cross-compilation and darwin lint check the macOS implementations.
