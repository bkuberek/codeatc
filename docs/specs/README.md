# Specifications

These specs define how CodeATC meets the [product requirements](../PRD.md). Start with the architecture, then read the spec for the area you are working on.

| Spec | Covers |
|---|---|
| [architecture.md](./architecture.md) | Components, connections, identifiers, failure behavior |
| [worker-protocol.md](./worker-protocol.md) | How `atcd` joins, registers, reports, and relays to the console |
| [console-api.md](./console-api.md) | The routes of the owner's browser: sign-in, join tokens, revocation, and the JSON of machines, sessions and events |
| [data-model.md](./data-model.md) | The console's schema on SQLite or Postgres, storage, and the event catalog |
| [session-discovery.md](./session-discovery.md) | Finding every Claude Code and Codex session and deriving its state |
| [terminal.md](./terminal.md) | Launching, attaching, stopping, worktrees, session handles, and machine terminals |
| [notifications.md](./notifications.md) | Owner alerts, destinations, devices, batching, quiet hours, encrypted secrets, and delivery |
| [messaging.md](./messaging.md) | Agent-to-agent messages and waking idle sessions |
| [coordinators.md](./coordinators.md) | Coordinators, autonomy levels, limits, and kill switches |
| [schedules.md](./schedules.md) | Prompts, worker launches and coordinator starts the console runs at set times |
| [folders.md](./folders.md) | Project folders beside the repositories: paths per machine, who writes them, launches into and with them, the brief, project resolution, Check |
| [roles.md](./roles.md) | Project roles beside coordinator and worker: standing and on-demand sessions such as a planner and a reviewer, `<role>:<project>`, `atc_launch {role}`, the role brief, a folder's manager |
| [files.md](./files.md) | The owner's read-only view of a project's checkouts, worktrees and folders: the `files` relay, confinement, the routes, links, the Files tab |
| [work.md](./work.md) | Trackers, the Work view, `atc_progress`, and how `atcd` reads Beads and task files |
| [owner-requests.md](./owner-requests.md) | Questions sessions ask, routed through the coordinator to the owner's Approvals page, with files and sandboxed HTML artifacts |
| [metrics.md](./metrics.md) | The OTLP receiver in `atcd`, usage rollups, subscription windows, console charts, machine health |
| [security.md](./security.md) | Access, credentials, and guardrails |
| [demo.md](./demo.md) | `atc-tower demo`: a synthetic console, six invented machines running real `atcd`s, scripted agents in tmux, and the recorder of the website's media |
| [versioning.md](./versioning.md) | How a merge to `main` becomes a tagged release, its GitHub release and the Homebrew formula: version rules, the workflow, the tap's token, and releasing by hand |
| [deployment.md](./deployment.md) | Releases, commands and defaults, service units, setup and teardown, the rename from Lab Console, upgrades, and the hygiene check |

Two worked examples follow the specs with placeholder machines: [local.md](../deployments/local.md) (the console and `atcd` on one machine) and [fleet-tailscale.md](../deployments/fleet-tailscale.md) (a console and several machines on a tailnet).

Each spec marks unverified facts with "Unverified:" and lists open questions at the end. The [plan](../plan.md) tracks the spikes that resolve them.
