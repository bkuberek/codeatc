# CodeATC: product requirements

CodeATC is air traffic control for AI coding agents. It watches and runs Claude Code and Codex CLI sessions in tmux, on one machine or across several. From one web page, on a computer or a phone, the owner sees every agent session on every enrolled machine, starts new ones, attaches to their terminals, lets agents message each other, and hands a project to a coordinator agent that runs workers within limits the owner sets.

This document states the problem, the users, the modes, the goals and the requirements. The [specs](./specs/README.md) define how the system meets them and are the source of truth for behavior. The [plan](./plan.md) tracks the work.

## Problem

A developer who runs many agent sessions in parallel, often on more than one machine, hits the same limits:

- **No single view.** Sessions live in tmux, or in plain terminals, on whichever machine started them. Finding out what runs, what waits for input and what is idle means visiting each machine.
- **Starting sessions takes a shell.** Each session needs a login, a tmux command and the right directory. From a phone this is impractical.
- **Agents cannot coordinate across tools.** Nothing connects a Claude Code session to a Codex session, or a session on one machine to a session on another.
- **Usage is invisible.** Subscription windows (five-hour and weekly) and token use are visible only inside each session.
- **Autonomy needs babysitting.** No agent can pick up work, start helpers on other machines and report back without the owner relaying every step.

## Users

CodeATC has one human user, the owner, and many agent users:

| User | Needs |
|---|---|
| The owner | Sees and controls every session from a browser or phone; launches and stops agents; sets how autonomous each project is; watches usage and limits |
| Coordinator agents (at most one per project) | Find ready work, find machines with capacity, launch and instruct workers, receive their results, report to the owner |
| Worker agents | Receive assignments, message peers and the coordinator, report progress |
| Role sessions (a planner, a reviewer, a folder's manager) | Do one kind of job for a project when the owner or the coordinator asks |

CodeATC is single-owner. It has no accounts, teams or roles for people.

## Modes

One set of binaries serves both modes. A mode only picks defaults and startup checks; there are no build flags.

| Mode | What runs | Who reaches the console | Typical use |
|---|---|---|---|
| Local | The console (`atc-tower`) and one daemon (`atcd`) on one machine | The owner's browser on that machine, over loopback, with the owner token | One laptop or workstation, including a machine that must stay apart from any other |
| Fleet | One console, and an `atcd` on each enrolled machine | The owner's devices over a private network that proves who the caller is (Tailscale today), with the owner token | Several machines that run agents |

Both modes store the console's data in a SQLite file by default and support Postgres, tested on version 16. Each `atcd` connects out to the console, so the console never needs SSH access to a machine.

## Goals

The product succeeds when all of the following are true:

- **G1 Full visibility.** Every Claude Code and Codex session on every enrolled machine appears in the console within 10 seconds of starting, including sessions started by hand, with the correct machine, project, provider and state.
- **G2 Launch from anywhere.** From a phone, the owner launches Claude Code or Codex on any enrolled machine, attaches, types, detaches, and reattaches to the same process after the console restarts.
- **G3 Real-time messaging.** Any agent messages any other agent by session, role or project, across machines and providers. An idle recipient starts handling the message within 30 seconds.
- **G4 Coordinated autonomy.** A coordinator takes ready work, runs workers on machines with capacity in worktrees, gets a review from the other provider, and reports, with no relaying by the owner.
- **G5 Usage and limits.** The console shows tokens, estimated cost and both providers' subscription windows per session, project, machine and provider, keeps the history, and draws the charts itself.
- **G6 Safe to leave running.** The owner can pause any project or every coordinator at once, and autonomous work stays inside per-project limits.
- **G7 Easy to start.** A local install goes from a machine with tmux and an agent CLI to a signed-in browser with one command, with no database server and no container.

## Requirements

Each requirement has an ID that the specs reference. IDs are stable: a requirement that changes keeps its ID, and a new one takes the next number.

### Sessions and visibility

- **R1** Discover every Claude Code and Codex process on each enrolled machine, whether it runs in tmux on any socket of the owner's user or in a plain terminal.
- **R2** Show, for each session: machine, provider, project, working directory, Git branch, session name, state (starting, working, waiting for input, idle or ended; a launch that has not started yet is pending, and a working session with no activity for 15 minutes is flagged as stalled), model, start time, last activity, tokens and estimated cost.
- **R3** Distinguish sessions the console launched (managed) from sessions it found (observed). Both can be watched, attached when in tmux, and messaged. Stopping an observed session needs an explicit confirmation.
- **R4** Keep working when a machine sleeps or goes offline: show its sessions as unreachable with their last known state, and resume updates when it returns.

### Launching and projects

- **R5** Launch Claude Code or Codex on a chosen machine, in a project checkout or a new Git worktree, with an optional opening prompt and issue. Resume an ended conversation without running it twice.
- **R6** Attach from a browser or phone with a full terminal, with several viewers at once and a read-only view.
- **R7** Keep a project registry: its repositories and their checkout paths (one layout for every machine, the coordinator's by default, and a machine's own path where it differs; each machine reports whether the checkout is there, and the owner can clone a missing one), its tracker (`none`, `beads`, task `files`, `github`, or `gitlab`), its memory (`none` or `engram`), and its coordinator settings.
- **R8** Link each launched session to the provider's own session ID, so usage is attributed to it.

### Messaging

- **R9** Send a message to a session, a role (`coordinator`, or a project role) or every session in a project, from the CLI (`atc send`), the MCP tool (`atc_send`) or the console.
- **R10** Wake an idle recipient on any machine, for both Claude Code and Codex.
- **R11** Store every message with its delivery state, and show threads in the console.
- **R12** Label peer messages so agents never mistake them for instructions from the owner. Limit message rates to stop loops.

### Coordinators and autonomy

- **R13** Assign a coordinator (Claude Code or Codex) to a project: one per project, and one per stream the owner gives its own. Adopt one of its live sessions, wherever it runs, or start a new one on demand on the machine the owner chooses. The console never starts a coordinator by itself.
- **R14** Give coordinators tools to list machines with capacity, and to launch, message and stop workers.
- **R15** Support three autonomy levels per project: `manual`, `supervised` (the owner approves each launch) and `autonomous`.
- **R16** Enforce per-project limits (concurrent workers, allowed machines, launches per hour, a subscription ceiling) and per-machine worker caps. Mark a machine below the memory floor as unavailable for new workers.
- **R17** Provide kill switches: pause a project, stop a project's workers, and pause every coordinator (hands-off). An agent may turn a switch toward stopping, never back.

### Trackers and memory

- **R18** Workers and coordinators of a project use the project's tracker and memory when it names them, and work from the project's goal and the owner's messages when it names none. The console shows which session is on which item, and never writes to a tracker.
- **R19** Workers are instructed to use worktrees and branches, open pull requests, and never push to the default branch. Merging stays with the owner unless a project opts into merging by the coordinator after an approving review under the project’s selected review policy.

### Metrics

- **R20** Collect Claude Code and Codex telemetry through OpenTelemetry, received by `atcd` on loopback on each machine, store rollups in the console and chart them there, labeled by machine, project, provider and session, including for sessions started by hand.
- **R21** Show both providers' subscription windows per machine, live.
- **R22** Never present estimated cost as billing.
- **R38** Show each machine's health on its page and in the Machines list: CPU use, load, memory, swap, pressure, disk space, uptime and agent sessions, now and over the last 24 hours, with a state of ok, warning, critical or unknown and the reasons for it. The thresholds are fixed, a busy CPU is at most a warning, and health changes no launch rule or capacity.

### Security and operations

- **R23** The console listens on loopback only and is never exposed to the internet. An access provider decides who reaches it: `local` (the owner token, plus a Host check) or `tailscale` (the identity `tailscale serve` passes, plus the owner token).
- **R24** Each machine's daemon has its own credential, revocable from the console.
- **R25** No provider credentials leave the machine they are on. No secrets in messages, logs or metrics.
- **R26** A restart of the console or a daemon never kills an agent session.

### Owner tools

- **R27** Open a shell on an enrolled machine from the browser (a machine terminal), as an owner-only action that no agent can reach.
- **R28** Run schedules: at set times, send a prompt to a session, launch a worker, start a coordinator or resume an ended session. Only the owner's browser creates or changes a schedule.
- **R29** Let a project name folders beside its repositories (notes, knowledge, data), with a path per machine and a rule for who may write each one.
- **R30** Let a project define roles beyond coordinator and worker, reachable at `<role>:<project>`, started by the owner or, for an on-demand role, by the coordinator.
- **R31** Let a session ask a question with 2 to 6 options and attached files. A worker's question goes to its coordinator first; what reaches the owner appears on the Approvals page, and the owner answers there.
- **R32** Show a project's work from its tracker, read-only and only while the owner looks, with the session on each item and the progress agents report.
- **R33** Let the owner browse a project's checkouts, worktrees and folders read-only, with credential files refused by name and by place.

### Installation and settings

- **R34** Install, repair and remove each mode with commands: `atc-tower setup local`, `atc-tower setup console`, `atcd setup`, and `teardown` for each. Services run as user services (systemd on Linux, launchd on macOS).
- **R35** Store the console's data in SQLite by default, or in Postgres. Back up a SQLite database nightly and keep the last seven copies. Copy a database between backends (`atc-tower db copy`).
- **R36** Keep the owner's runtime settings (time zone, default worker cap, per-machine worker caps, default coordinator machine, memory floor) in the database, editable on a Settings page without a restart.
- **R37** Send nothing to CodeATC's authors. The console connects only to its database and its daemons; `atcd` forwards telemetry only to a collector the owner configures.

## Access and security

CodeATC gives whoever controls it shell-level power over every enrolled machine: it launches agents that run as the owner's user, with the owner's tools and keys. The stance follows from that:

- **One trusted person.** Both modes trust the owner and the machines the owner enrolls. Agents run as the owner's user, so account boundaries do not contain a misbehaving agent; rules, limits, review and kill switches do.
- **Private console.** The console listens on loopback only. In a fleet, the private network decides which devices reach it, `tailscale serve` vouches for the login, and the owner token proves it is the owner. In local mode, the owner token is the only credential, and every request must carry the console's own host name.
- **What agents cannot reach.** Nothing an agent can call (`atc`, the MCP tools, `atcd`'s local socket, the daemon routes) creates an owner session or reveals the owner token. Settings, schedules, owner answers, machine terminals, the file browser and lifting a kill switch need the owner's browser session.
- **Secrets stay put.** The owner token exists in plain text once, when setup prints it; only its SHA-256 digest is stored. Provider logins never leave their machine. Message bodies are scanned for common token formats before they are stored.
- **Local mode is for a machine with one user.** Every account on a machine can reach loopback.

[security.md](./specs/security.md) defines the trust model, the access providers, credentials and guardrails. [SECURITY.md](../SECURITY.md) says how to report a vulnerability.

## Non-goals

- Multiple human users, teams, or roles for people.
- Running agents in containers or as separate Unix accounts.
- Joining a local install to a fleet, or federating consoles.
- Calling tracker APIs from the console. Agents use their own tools; the console names the tracker and the issue.
- Exposing the console to the internet.
- Windows. `atcd` needs tmux and a Unix process table.
- Replacing the trackers, memory tools or pull request hosts that projects already use.

## Constraints

- Agents use subscription logins, not API keys. Each machine keeps its own logins.
- Claude Code and Codex release often, and CodeATC reads files they do not document. Any release can change a format; see the agent support policy in the [README](../README.md#agent-support).
- The release binaries are static (`CGO_ENABLED=0`), so SQLite is the pure-Go `modernc.org/sqlite`.

## Success measures

| Measure | Target |
|---|---|
| Sessions visible versus actually running, sampled on every enrolled machine | 100% |
| Time from session start to appearing in the console | 10 seconds or less |
| Idle-recipient wake time | 30 seconds or less |
| Owner relays needed for a coordinator to finish a two-issue test project | 0 |
| Agent sessions killed by a console or daemon restart | 0 |
| Time from `atc-tower setup local` on a prepared machine to a signed-in browser | under 5 minutes |
