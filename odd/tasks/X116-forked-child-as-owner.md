# X116 A double-forked child of a session is taken for the owner

Branch `fix/x116-forked-child-owner`. Specs: security.md ("Local socket", "Threat model of each provider"), messaging.md ("Sending", "Why browser only"), schedules.md ("Why browser only"), architecture.md (A13), terminal.md ("Machine terminals").

## Scope

`atcd`'s local socket walks up the process tree from the caller to find its session, and took a caller with no session among its ancestors and a controlling terminal for the owner at an interactive shell. A session's process that runs `( atc send ... & )`, on purpose or by accident, starts a client whose parent exits at once: the client is re-parented to PID 1 or a subreaper, so the walk finds no session, and it keeps the pane's controlling terminal, so it spoke as the owner. The resolver's comment said such a process "has no controlling terminal unless it made one"; a plain double fork never drops it. A security hunt found it, with a failing test.

This change makes a caller the owner only when it has a controlling terminal and the leader of its terminal session (its session ID) is the caller or one of the ancestors the walk passed. A caller with a terminal whose leader is not among them left that tree; it keeps the session ID of the process that forked it, so it is matched to the live session whose process has that session ID, and refused when none or more than one does.

It leaves alone the escape security.md already accepts: a process that gets a terminal session of its own (`setsid` with a new pseudo-terminal, `script`, a new tmux server) still passes for the owner, which the trust model rules out as a boundary.

## Decisions

- **The session ID, not the terminal device.** Matching the caller's terminal against each session's terminal would also catch the owner who suspends a session started from their shell and runs `atc` beside it: both share the terminal. The leader check tells them apart, because the owner's command has the shell among its ancestors and the double-forked child does not. `ProcInfo` gains `SID`: field 6 of `/proc/<pid>/stat` on Linux, `getsid` on macOS (kinfo_proc holds only a kernel address for the session).
- **Matched to the session, not only refused.** The hunt's test expects the session, and a session's child keeps speaking as its session, as a child that did not double-fork does. Several processes of one live session row are one match; two different session processes in the terminal session are refused, since the caller could be either.
- **Fail closed.** An unknown session ID (0) and a leader that is PID 1, which the walk does not read, are never the owner. The latter refuses an owner whose interactive shell is a container's init; no supported install runs so.

## Tests

- `internal/daemon/localsock`: the hunt's test, `TestADoubleForkedChildOfASessionIsNotTakenForTheOwner`, with real processes and a pseudo-terminal: a shell in a terminal, registered as a session, runs the client directly (the control, a session) and through a subshell that exits first (the escape). It failed on `origin/main` (resolved as `owner`) and passes now. Its first form waited for the subshell's PID to die, which hangs when the subshell has already exited and the new parent is a subreaper (`systemd --user`) that never does; it now waits until its parent is no longer a child of the agent.
- Fake process tables: the owner needs its terminal's leader among its ancestors, a session leader with a terminal is the owner, and a command beside a suspended session in the owner's shell is the owner; a double-forked child is the one session of its terminal session, and is refused with no session, an ended session, a reused PID, a session in another terminal session, two sessions, and an unknown session ID.
- `TestParseStat` reads the session field; `TestSystemProcsReadsThisProcess` checks it against `getsid`.
- `internal/daemon`: the owner-at-a-shell fake now says the test process leads its terminal session too, so the test does not depend on how it was started.

Validation with Go 1.26.12 and `-race` under a temporary home: `go test -race ./internal/daemon/localsock/ ./internal/daemon/` (the package touches no store); `scripts/stress.sh -c 0` on the changed real-process tests (20 runs each under load, all passed); `golangci-lint` on Linux and with `GOOS=darwin`; `make hygiene`.

## Not done

The macOS `getsid` path is built and linted (`GOOS=darwin`) but not run: this change was tested on Linux, and CI runs Linux only.
