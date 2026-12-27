# S3 Session isolation: a design

Branch `design/s3-session-isolation`. Proposal: [0009-session-isolation.md](../../docs/proposals/0009-session-isolation.md). Specs read: security.md, terminal.md ("Environment", "Launch command", "Machine terminals"), deployment.md ("atc-tower serve", "Service units", "Setup and teardown"), architecture.md ("Connections", "Configuration"); code read: `internal/daemon/terminal/env.go`, `internal/daemon/agentenv`.

## Scope

A proposal only, after an agent that CodeATC launched on the console machine printed the console's process environment, which held the database password. It sets out the threat model, what a session can read today, four options (cheap hardening, the console as its own user, sessions as an agent user, a sandbox per session) for Linux and macOS, a migration for an existing fleet and the spec changes each step needs. No product code, test or spec changes; the owner decides the five numbered questions, and each accepted step is a later task.

## Decisions

- Recommend the cheap hardening now and the console as its own system user next, because the database password is what turns one session into control of every machine, and moving the console changes nothing about how sessions or the owner work.
- Say plainly that the cheap hardening stops the accidental path only: an agent of the same user can still read the secrets file.
- Note that `hidepid` and `ProtectProc=invisible` hide other users' processes, not the same user's, so alone they would not have prevented the incident; a PID namespace, or a different user, does.
- Name the condition under which a separate console user protects nothing: the owner's user becoming root without a password (`sudo`, the `docker` group).

## Tests

Documentation only. On macOS 27, `ps eww` of a process of another user showed no environment, compared by output length without printing any value. Relative links and anchors checked by hand. `make hygiene` after the commit.

## Not done

The spikes the proposal names: a macOS role account for the console, Claude Code's Keychain login for a user without a graphical session, bubblewrap under AppArmor's user-namespace restriction, and Seatbelt's control over other processes' arguments and environments.
