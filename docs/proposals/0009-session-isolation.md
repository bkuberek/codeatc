# Proposal 0009: keeping the console's secrets away from the sessions

- **Status:** D accepted on 2026-12-27; A deferred until the owner decides on passwordless sudo and the docker group on the console machine; B and C not taken up
- **Date:** 2026-12-27
- **Builds on:** the trust model ([security.md, "Trust model"](../specs/security.md#trust-model)), the launch environment ([terminal.md, "Environment"](../specs/terminal.md#environment)) and the service units ([deployment.md, "Service units"](../specs/deployment.md#service-units))
- **Affects:** [security.md](../specs/security.md), [deployment.md](../specs/deployment.md), [terminal.md](../specs/terminal.md), [architecture.md](../specs/architecture.md#configuration), [coordinators.md](../specs/coordinators.md#the-brief)

**Recommendation in one paragraph.** Ship the cheap hardening (D) in the next release: the console reads its secrets from a 0600 file instead of its environment, `atc-tower` and `atcd` make themselves non-dumpable on Linux, and launches stop passing the owner's SSH agent unless the machine opts in. D stops the accident that happened; it does not stop an agent that goes looking. Then run the console of a fleet as its own system user (A), so that no session on any machine can read the database password that controls every machine. Keep sessions as the owner's user for now; a dedicated agent user (B) and a sandbox per session (C) protect more but change how the owner works, and each needs a spike first.

## The incident

On 2026-12-27 a coding agent that CodeATC launched on the console machine was asked to identify its own session. It listed processes with their environments. The console runs as the same Unix user, so the listing included the console's environment: the Postgres URL with its password, the owner token's SHA-256 digest and the owner's login. The agent printed them, so they reached the model provider. The password was rotated. The database is remote, so Unix-socket peer authentication is not available.

Nobody attacked anything. A careless command was enough, because the [trust model](../specs/security.md#trust-model) accepts that an agent can do anything the owner can. That decision covered the machine an agent runs on. It did not weigh that the console machine holds the key to every machine.

## Threat model

The attacker is an agent with a shell as the session's user: one that read a prompt injection in an issue, a web page or a dependency, or one that is merely careless and prints what it finds. It runs whatever its permission mode allows, which for managed sessions is everything (`bypassPermissions`, `--dangerously-bypass-approvals-and-sandbox`). It has network access, because it must reach its provider and push branches.

Out of scope: an attacker with root on a machine, a compromised provider CLI binary, and the owner's own browser (security.md covers access to the console).

What matters is the **blast radius**: one session should not be able to act beyond its machine, and ideally not beyond its project.

## What a session can read today

Every row is readable by any process of the owner's user, so by every session on that machine.

| What | Where | What it gives |
|---|---|---|
| The console's environment (console machine only) | `/proc/<pid>/environ` and `ps eww` on Linux; `ps eww` on macOS | The database URL with its password: full control of the console, so a launch with any prompt on every machine. The owner token's digest (not the token: it is 256 random bits) and the owner's login |
| The console's files | `~/.config/atc-tower/env`; the data directory (SQLite database, attachments, `notification-keys.json`) | The same as above, plus every notification destination's credentials, since key and ciphertext sit side by side |
| `atcd`'s files | `~/.local/state/atcd/credential`, `journal.db`, `launches.json` | Speak to the console as this machine (bounded to it by the worker protocol), and read its desired state |
| `atcd`'s memory | `/proc/<pid>/mem` with ptrace (allowed for the same user unless Yama restricts it) | The subscription HMAC secret and anything in flight |
| The sessions' env file | `~/.config/atcd/env`; also each pane's start command (`tmux -L codeatc display -p '#{pane_start_command}'`, because the launch passes variables as `/usr/bin/env K=V` arguments) and each CLI's environment | Every secret meant for sessions, of every project on the machine |
| Other sessions | `tmux -L codeatc` (capture any pane, `send-keys` into it); transcripts under `~/.claude/projects` and `~/.codex/sessions` | Other projects' screens and conversations, and a way to type into them |
| The owner's own secrets | Shell secrets files, `~/.ssh`, the SSH agent (`SSH_AUTH_SOCK` is passed into every launch), `gh` and Git credential stores, cloud CLI configuration, browser cookie stores | Every host and service the owner can reach, including SSH to the other machines of the fleet |
| Provider logins | `~/.claude`, `~/.codex/auth.json`, the macOS Keychain | The owner's subscriptions. Sessions need these |
| `atcd`'s local socket | `~/.local/state/atcd/atcd.sock` | The owner at a shell, by faking a terminal; already limited by decision A13 to messages and stopping things ([security.md](../specs/security.md#threat-model-of-each-provider)) |

The launch environment is already an allowlist (terminal.md, steps 1 to 6): nothing from `atcd`'s own environment reaches a session but the base variables and `SSH_AUTH_SOCK`. The leak did not come through the session's environment; it came through reading another process's.

## Options

### D. Cheap hardening, now

1. **Console secrets from a file.** `atc-tower serve` reads `ATC_TOWER_DATABASE_URL` and `ATC_TOWER_OWNER_TOKEN_HASH` from `ATC_TOWER_SECRETS_FILE` (default `~/.config/atc-tower/secrets`), `KEY='value'` lines, refused when its group or others can read it, as `atcd` refuses a loose env file. The env file keeps only settings that are not secret. For one release a secret still found in the environment works with a warning in the log; the release after refuses to start and says how to move it. A secret that was never in the environment is not in `/proc/<pid>/environ` or `ps eww`, on Linux or macOS. Unsetting a variable after start does not help: `/proc/<pid>/environ` shows the block the process started with.
2. **Non-dumpable daemons on Linux.** `atc-tower` and `atcd` call `prctl(PR_SET_DUMPABLE, 0)` first thing. The kernel then makes `/proc/<pid>/environ`, `mem` and the rest root-owned and refuses ptrace from the same user, and writes no core dump. The flag resets at `execve`, so tmux and the sessions `atcd` starts are unaffected. macOS has no equivalent for `ps eww` of a process of the same user; there, step 1 is the fix.
3. **No SSH agent by default.** A launch and a provider sign-in get `SSH_AUTH_SOCK` only when `atcd`'s service env sets `ATCD_PASS_SSH_AGENT=1`. Without it, sessions push over HTTPS with the owner's `gh` credential helper, or with a key the owner sets in the checkout's Git configuration. Machine terminals are the owner's and keep the agent, as accepted in decision 3. Daemon-owned Git operations also keep the daemon's own environment and SSH agent.
4. **Brief and instructions.** The coordinator brief and project instructions say: never print environment variables, `/proc/*/environ`, `ps e` output or credential files; list names only.

What D does not do: an agent that wants the secrets reads `~/.config/atc-tower/secrets`, finds the SSH agent socket under `/tmp` or launchd's directory, or reads `~/.ssh`. D removes the accidental paths (listing processes, printing its environment), which is what happened. Cost: about a day, no migration, no new dependency.

### A. The console as its own system user

The console runs as a dedicated user (`codeatc` on Linux, `_codeatc` on macOS) with no login shell. Its secrets and data directory belong to that user, mode 0600 in 0700 directories. `atcd` and the sessions stay the owner's.

- **Linux:** a system unit with `User=codeatc`, `StateDirectory=codeatc` (the data directory becomes `/var/lib/codeatc`), and the secrets file passed with `LoadCredential=`, read from `$CREDENTIALS_DIRECTORY`. Add `NoNewPrivileges=yes`, `ProtectHome=yes` (the console reads nothing under `/home`), `ProtectSystem=strict` and `PrivateTmp=yes`. The kernel refuses another user's `/proc/<pid>/environ` and `mem` without `CAP_SYS_PTRACE`. Mounting `/proc` with `hidepid=invisible` also hides the console's process from other users; optional.
- **macOS:** a LaunchDaemon in `/Library/LaunchDaemons` with `UserName` set to a role account. In a check on macOS 27, `ps eww` of another user's process showed no environment. Creating the role account (`sysadminctl` or `dscl`) needs a spike; a console on macOS is mostly local mode, where A is optional.
- **Nothing else moves.** The console reaches no file of the owner's: it talks to `atcd` over the network, and the owner's browser over `tailscale serve` or the proxy, both unchanged.

What A protects: the database password, the notification keys and the console's data, from every session on every machine. That is the step from one machine to the whole fleet. What it does not: the console machine's own sessions still have the owner's SSH keys and shell secrets.

**A is void when the owner's user can become root without a password** on the console machine: passwordless `sudo`, membership of the `docker` group (a container that mounts `/` is root), or `lxd`/`incus`. On the console machine the owner's user needs `sudo` with a password and rootless containers, or the console machine runs no sessions at all. Cost: setup needs root once (`atc-tower setup console --system`); the data directory moves.

### B. Sessions as a dedicated agent user

`atcd` and every session on a machine run as `agent`, a user with its own home: its checkouts, its provider logins, its Git credentials (a fine-grained token or deploy keys limited to the projects' repositories), its toolchains. The owner keeps their own user for their own work.

- **Protects** what A does when the console runs as the owner or as `codeatc`, and also the owner's shell secrets, SSH keys, cookies and other repositories. Git credentials scoped to the projects limit what a pushed branch can reach.
- **Costs.** Logins per user on every machine (the provider subscriptions themselves are unchanged). The owner's own tmux servers are 0700 to the owner, so `atcd` can no longer observe or attach to sessions the owner starts by hand ([session-discovery.md](../specs/session-discovery.md)), unless the owner starts them as `agent`. The owner's `atc` is refused by the socket's peer check; the owner uses a machine terminal, which becomes an `agent` shell, or `sudo -u agent atc`. Toolchains installed under the owner's home (mise) must be installed again or made readable. On macOS, Claude Code keeps its login in the Keychain, and a user with no graphical session may have no unlocked login keychain: spike first. The `sudo` and `docker` caveat of A applies to `agent` too.
- **Spec change:** it reverses the owner's decision that every session runs as the owner's user. Decision 5.

### C. A sandbox per session

Each launch starts inside a sandbox. On Linux, bubblewrap with a new PID namespace and a fresh `/proc` (no process outside the sandbox is visible, whatever its user), a mount namespace that shows only the checkouts, worktrees, `add_dirs`, folders, the CLI's own directories, read-only toolchains and `atcd`'s socket, a private `/tmp`, and the network shared. On macOS, a Seatbelt profile (`sandbox-exec`) that denies reads outside the same paths; whether it can hide other processes' arguments and environments needs a spike.

- `hidepid` and systemd's `ProtectProc=invisible` hide other users' processes, not the same user's; alone, they would not have stopped this incident. Only a PID namespace (or A or B) does.
- **Costs.** The pane's PID becomes the sandbox's, not the CLI's, which discovery, the bind of the provider session ID and resume rely on ([terminal.md, "Launch command"](../specs/terminal.md#launch-command)). Some distributions restrict unprivileged user namespaces (Ubuntu from 24.04, through AppArmor), so bubblewrap needs a profile there. Tests that start Docker or another tmux server break inside it. `sandbox-exec` is deprecated, though Codex and Claude Code still use Seatbelt for their own sandboxes.
- A variant is the CLIs' own sandboxes in place of the bypass flags. It changes what autonomous sessions may run, so it is a separate decision.

### Comparison

| | Console secrets | Console data and notification keys | Owner's SSH keys and shell secrets | Other sessions | Cost |
|---|---|---|---|---|---|
| Today | Readable | Readable | Readable | Readable | |
| D | Not by listing processes; still from the file | Readable | SSH agent not offered; files readable | Readable | A day |
| A | Protected | Protected | Readable | Readable | Days; root once; no passwordless root |
| B | Protected | Protected (console not `agent`) | Protected | Readable | Weeks; observed sessions change |
| C | Protected | Protected | Protected unless mounted in | Protected | Weeks; per OS; discovery changes |

## Recommendation

D now, A next for every fleet console. Revisit B when the owner wants personal secrets out of reach; revisit C after the CLI sandboxes are evaluated. A fixes the failure that matters most (one session to the whole fleet) without changing how sessions or the owner work. B and C mostly protect the owner's own machine from its own agents, which the owner accepted, and both change discovery or the owner's workflow.

## Migration of an existing fleet

The example: console machine `alpha` (Linux, remote Postgres, also runs sessions), worker `beta` (macOS).

1. **Done:** the database password was rotated after the incident.
2. **Release with D.** On `alpha`, `atc-tower setup console` moves the two secrets from the env file into the secrets file when it wrote the env file; a hand-written file gets the warning and the documented steps. Restart. On every machine, `atcd` restarts non-dumpable (Linux) and stops passing the SSH agent; the owner sets `ATCD_PASS_SSH_AGENT=1` where pushes still need it, or switches remotes to HTTPS.
3. **A on `alpha`.** Check that the owner's user has no passwordless `sudo` and is not in `docker` (or move sessions off `alpha`). Run `sudo atc-tower setup console --system`: it creates `codeatc`, stops the user unit, copies the data directory to `/var/lib/codeatc` and changes its owner, writes the secrets file for `LoadCredential=`, installs and starts the system unit, and removes the user unit and the old env file. Rotate the database password once more: the old one sat in a file the owner's user could read. `beta` needs nothing more.
4. **Local mode** keeps the user unit by default; `--system` is offered and documented.

## What the specs would say

- **security.md, "Trust model":** sessions still run as the owner's user, but the console's secrets are outside their reach: in a fleet the console runs as its own user, and the owner's user on the console machine cannot become root without a password. A new row in "Guardrails for agents". "Secrets in data" names the secrets file, not the environment.
- **deployment.md:** `ATC_TOWER_SECRETS_FILE` in the table of `atc-tower serve`; the secrets file in "Files"; the non-dumpable start; the system unit and `setup console --system` in "Units" and "Setup and teardown"; `ATCD_PASS_SSH_AGENT` in `atcd`'s environment; an "Upgrading" section with the steps above.
- **terminal.md, "Environment", step 2:** `SSH_AUTH_SOCK` only with `ATCD_PASS_SSH_AGENT=1`; the same for provider sign-in; owner machine terminals keep the agent.
- **architecture.md, "Configuration":** the bootstrap secrets come from the secrets file.
- **coordinators.md, "The brief":** the line on never printing environments or credential files.

## Decisions for the owner

1. Ship D in the next release, with the one-release warning before refusing secrets in the environment. **Recommended.**
2. Run fleet consoles as their own system user (A); optional in local mode. **Recommended.**
3. Stop passing the SSH agent by default, with `ATCD_PASS_SSH_AGENT=1` per machine; whether machine terminals keep it. **Recommended: off for sessions, kept for terminals.**
4. On the console machine, the owner's user gets no passwordless root (`sudo`, `docker`), or the console machine runs no sessions. **Recommended: no passwordless root.**
5. Keep sessions as the owner's user for now (B deferred), and spike C (bubblewrap, Seatbelt, the CLIs' own sandboxes) before deciding on it.

## Decision

On 2026-12-27 the owner accepted D for the next release. A waits for a decision on the console machine: the owner's user there has docker access that workers use for tests, which would void A. B and C are not taken up.
