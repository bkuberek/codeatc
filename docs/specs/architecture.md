# Architecture

CodeATC has three Go binaries: a console on one machine (the console machine), a daemon on every machine, and a CLI that doubles as an MCP server for agents. The daemons connect out to the console, over Tailscale in a fleet or over loopback in local mode, so the console never needs SSH access to a machine. This document describes the components, how they connect, and where the shared services fit. The other specs define each part in detail.

## Components

The system has these parts:

| Component | Runs on | Responsibility |
|---|---|---|
| `atc-tower` | The console machine, as a user service (systemd on Linux, a LaunchAgent on macOS) | Web UI and API; session, project, and message registry; message routing; coordinator registry and limits; live usage, usage rollups, and charts; terminal relay endpoint |
| `atcd` | Every machine that runs agent sessions (LaunchAgent on macOS, systemd user service on Linux) | Discovers sessions; launches, attaches, and stops tmux sessions; relays terminals; delivers messages to local sessions; reads usage and limits; receives the CLIs' OpenTelemetry on loopback and uploads per-minute rollups; reports capacity |
| `atc` | Every machine | CLI for the owner and agents; `atc mcp` serves the same operations as an MCP server over stdio |
| The console's database | A SQLite file in the console's data directory (the default), or a Postgres database the owner runs | Console state ([data model](./data-model.md)) |
| Beads | Wherever the owner runs it | Work tracking for agents, for the projects whose tracker is `beads`; optional |
| Engram | Wherever the owner runs it | Shared memory for agents, for the projects whose memory is `engram`; optional |

## Diagram

The diagram shows the connections. Arrows point from the side that opens the connection.

```mermaid
flowchart LR
  Browser[Browser or phone] -->|HTTPS on the tailnet| Console
  subgraph CM["The console machine"]
    Console[atc-tower]
    Coord[Coordinator sessions]
  end
  subgraph M["Each machine"]
    D[atcd] --- S[Claude Code and Codex sessions]
    S -->|stdio| MCP[atc mcp]
    MCP -->|Unix socket| D
    S -->|OTLP JSON on loopback| D
  end
  D -->|HTTPS and WebSocket on the tailnet| Console
  Console --> DB[(SQLite file or Postgres)]
  S -.->|when the project's tracker is beads| Beads[Beads]
  S -.->|when the project's memory is engram| Engram[Engram]
```

## Connections

Each connection has one owner and one direction:

| From | To | Transport | Purpose |
|---|---|---|---|
| Browser | `atc-tower` | HTTPS through `tailscale serve` or an authenticating reverse proxy, or HTTP on loopback with `local` access; WebSocket for terminals; server-sent events for live updates | UI, API, terminals |
| `atcd` | `atc-tower` | HTTPS on the private network, Bearer credential; WebSockets opened on demand | Registration, heartbeats, events including usage rollups, terminal relay ([worker protocol](./worker-protocol.md)) |
| `atc` and `atc mcp` | Local `atcd` | Unix socket `~/.local/state/atcd/atcd.sock`, mode 0600 | Agent and owner requests, forwarded to the console |
| `atc-tower` | Its database | A SQLite file it opens, or TCP to a Postgres server | State |
| Claude Code and Codex | Local `atcd` | OTLP/HTTP with JSON to `127.0.0.1:7319`, loopback only | Telemetry ([metrics](./metrics.md#local-otlp-receiver)) |
| `atcd` | An external collector, if configured | OTLP/HTTP with JSON | Optional forwarding of redacted telemetry, such as to RopeShift's `ropeshiftd` on 127.0.0.1:7318; off by default |
| A Claude Code status line script | `atcd` | Drop file in `~/.local/state/atcd/claude-limits/` | Claude subscription windows |

The console never opens connections to machines. When the console needs a machine to act, for example to launch a session or open a terminal, it records the desired state and signals the daemon through its watch stream. The daemon acts and reports back.

## Configuration

The console has two kinds of setting, kept apart ([proposal 0001](../proposals/0001-portable-deployments.md#configuration)):

- **Bootstrap settings** are what the console needs before it can read its database: the secrets file named by `ATC_TOWER_SECRETS_FILE` (`ATC_TOWER_DATABASE_URL` and `ATC_TOWER_OWNER_TOKEN_HASH`) and nonsecret environment variables (`ATC_TOWER_MODE`, `ATC_TOWER_ACCESS`, `ATC_TOWER_LISTEN`, `ATC_TOWER_BASE_URL`, `ATC_TOWER_OWNER_LOGIN`, `ATC_TOWER_DATA_DIR`, and `ATC_TOWER_TIME_ZONE` once), listed in [deployment.md](./deployment.md#atc-tower-serve).
- **Runtime settings** are the owner's: rows of `console_settings` and the `machines.worker_cap` column ([data-model.md](./data-model.md#settings)), changed in the Settings page and `PATCH /v1/settings` ([console-api.md](./console-api.md#settings)), with no restart.

The **mode** (`fleet` or `local`) only picks defaults; no build flag and no other behavior depends on it. The **access provider** (`tailscale`, `local`, or `proxy-header`) decides who may use the console ([security.md](./security.md#access-to-the-console)).

These constants leave the code in phase A, and their values come from here:

| Constant, as of v0.2.26 | Where | Value now comes from |
|---|---|---|
| `DefaultBaseURL` (a tailnet name) | `internal/console/config.go`, and the usage text of `cmd/atc-tower/main.go`, which prints it as the default | `ATC_TOWER_BASE_URL`, optional: unset with `tailscale` access, each request's `Host` and `X-Forwarded-Proto` give the address ([deployment.md](./deployment.md#the-address-of-each-request)); `http://codeatc.localhost:` and the listen port with `local` access ([security.md](./security.md#the-local-provider)). The constant is removed |
| Identity from `Tailscale-User-Login` only (`HeaderTailscaleLogin`) | `internal/console/config.go`, `auth.go` | The access provider; `tailscale` keeps the header, `local` uses none |
| `RetentionZone = "America/New_York"`, and the zone written into the rollup SQL | `internal/store/retention.go`, `usage.go`, `usage_query.go` (`DayStart`), and the comments of `store.go` and `internal/console/serve.go`; `internal/console/metrics/views.go`: the overview's `Zone`, `newYork()`, and the history answer's `note`, which tells the owner that rollup days are New York days | The `time_zone` setting controls `NextRetentionRun(now, zone)` and display `DayStart(t, zone)`. U2 stores UTC slots and sums display days at read time. The overview's `zone` and the history's today are the setting's; legacy days keep original-zone coverage. The prior history note was: `rollup days are <zone> days; ccusage days are the machine's own days`. `store.go` keeps its `time/tzdata` import, so any zone loads on any host. The constant and `newYork()` are removed |
| `DefaultWorkerCap = 2` | `internal/console/coordinators/limits.go` | The `default_worker_cap` setting; the constant stays as the default of a missing row |
| `WorkerCaps` (caps by host name) | `limits.go`, `brief.go` | `machines.worker_cap`. The map is removed |
| `DefaultCoordinatorMachine` (a machine name) | `limits.go`, `brief.go`, `supervisor.go`, `hosts.go` | The `default_coordinator_machine` setting. The constant is removed |
| `MemoryFloorBytes` (4 GiB) | `limits.go`, `brief.go`, `hosts.go` | The `memory_floor_bytes` setting; `DefaultMemoryFloorBytes` (4 GiB) is the default of a missing row. `atcd`'s own `memoryLowBytes` (`internal/daemon/resources.go`) stays ([decision A8](#open-decisions-of-phase-a)) |
| `machines.allow_workers` of a new machine (`DEFAULT false`) | registration in `internal/store` | The `new_machines_run_workers` setting |
| Two machine names in the code as a new project's allowed machines | `store.defaultAllowedMachines` | The live machines marked for workers |
| `issuePattern` (a Beads issue) and the branch `lab/<beads issue>` | `internal/console/terminal/launch.go` | The project's tracker ([terminal.md](./terminal.md#worktrees)) |
| `LAB_BEADS_ISSUE` | `internal/daemon/terminal/env.go` | `ATC_ISSUE`, with `LAB_BEADS_ISSUE` beside it until v0.3.0 |
| Beads and Engram in the brief, the laptops' names, `machineCapsText` | `internal/console/coordinators/brief.go` | The core template and the fragments of the project's tracker and memory; the caps from the machines ([coordinators.md](./coordinators.md#the-brief)) |
| "Check that Tailscale is on" | `web/app/sw.js` | The access provider's name, which the console writes into the worker |

## Sessions and identifiers

A session is one agent process the system knows about. Identifiers follow RopeShift so a later integration keeps them:

- **Lane ID:** a ULID the console assigns when it launches or first observes a session.
- **Handle:** a short, unique, readable name the console assigns with the lane (`codeatc-worker-12`), which the owner may change. It names the session in the UI, URLs, `atc` and message addresses, and its managed tmux session (`atc-<handle>`); the lane ID stays the key ([terminal.md](./terminal.md#session-handles)).
- **Generation:** an integer that increases when the same lane restarts or resumes.
- **Provider session ID:** Claude's `sessionId` or Codex's thread ID. It links the lane to transcripts and telemetry.
- **Kind:** `managed` (launched by the console, in the console's tmux socket) or `observed` (found by discovery).
- **Role:** `driven` (the owner's), `coordinator`, or `worker`.

Stored lane states are `pending` (a managed launch whose process does not exist yet), `starting`, `working`, `waiting_for_input`, `idle`, and `ended`. [Session discovery](./session-discovery.md#state-machine) defines how each is derived. Machine terminals, the owner's shells on a machine, are not sessions: they have their own table and states ([terminal.md](./terminal.md#machine-terminals)). Two conditions are not stored states: `unreachable` is a UI condition derived from a stale machine heartbeat, and `stalled` is a display flag for a `working` session with no recent activity.

## Where each capability lives

Each requirement area maps to one spec:

| Area | Spec |
|---|---|
| Daemon to console protocol | [worker-protocol.md](./worker-protocol.md) |
| Storage | [data-model.md](./data-model.md) |
| Finding sessions and their state | [session-discovery.md](./session-discovery.md) |
| Launching, attaching, stopping, worktrees | [terminal.md](./terminal.md) |
| Agent messaging and wake-up | [messaging.md](./messaging.md) |
| Coordinators, autonomy levels, limits | [coordinators.md](./coordinators.md) |
| Telemetry, usage, limits, charts | [metrics.md](./metrics.md) |
| Scheduled prompts, launches and coordinator starts | [schedules.md](./schedules.md) |
| Questions to the owner, answered on the Approvals page | [owner-requests.md](./owner-requests.md) |
| Trackers, the Work view, `atc_progress` | [work.md](./work.md) |
| Browsing a project's files | [files.md](./files.md) |
| Access, credentials, guardrails | [security.md](./security.md) |
| Installation and infrastructure | [deployment.md](./deployment.md) |

## Repository layout

The repository is one Go module:

```text
cmd/
  atc-tower/      console server
  atcd/            machine daemon
  atc/             CLI and MCP server
internal/
  protocol/        wire types shared by console and daemon, with validation and the event catalog
    link/          atcd's HTTP client of the worker protocol (from RopeShift's worker link)
  console/         the server core: atcd's routes, the owner's sign-in and JSON API, applying reports, jobs
    economy/       the presets of proposal 0011 (presets.json, embedded and dated): Defaults and Economy, which the Models and tiers panel fills
    access/        the access providers (tailscale, local): the startup check, the gate of every request (the Host check under local) and the identity of a browser request
    <feature>/     one sub-package per feature that adds routes through console.Module: terminal relay, messaging (routing, guards, the owner's inbox), metrics, coordinators, schedules, requests
    requests/      owner requests: atc_ask and the coordinator's answer and escalation, the owner's answer, the expiry timer
    schedules/     the owner's schedules: routes, the timer, firing
    work/          the Work view: work relays, joining sessions onto items, the summaries, Test connection, atc_progress
    terminal/      the attach relay, the pane view, and the owner's launch, stop and worktree routes
  daemon/          atcd: join, the link loop, the local socket, the SessionSource, Metrics, Binder and Delivery seams
    discover/      runs the discovery engine inside atcd as the daemon.SessionSource: journaling, snapshot, lanes, health, projects
    terminal/      launches, stops, relays and worktree removals: a DesiredHandler that the daemon binds to its host
    journal/       the durable event queue (SQLite), with the rollup cap and the applied-item keys
    delivery/      message delivery (daemon.Delivery): the wrapper, the routes into Claude Code and Codex sessions, and the watch for admission
    work/          the work relays: the Beads and task-file readers behind one Reader interface, and files/, the read-only file reader
    usage/         the usage collector (daemon.Metrics): labels the receiver's points by joining session IDs, rolls them up per minute, reads the status line drop files and the Codex limits, forwards, and runs the ccusage backfill
    localsock/     the local socket server, peer credentials, and the walk from a caller to its session
    fakeconsole/   a console for the tests of atcd: an httptest server that speaks the worker protocol
  localapi/        the request API of the local socket: routes, answers and the client that `atc` calls them with
  discovery/       session discovery: the engine, and its sources (proc/, tmux/, claude/, codex/), merge/ and watch/
  integration/     tests only: the console, atcd with discovery, real tmux and the fixtures, together
  fixtures/
    capture/       `atcd fixtures capture`, the fixture redactor and its check
    upstream/      `atcd fixtures versions`: the latest released CLI versions next to `TestedVersions`
  setup/           `atc-tower setup`, `atcd setup` and their teardowns: the env files, the rendered units and the service managers (systemd, launchd)
  store/           database access (SQLite or Postgres) and embedded migrations
    storetest/     shared test helper: a real database of the run's backend, a fresh one per test
  tmux/            tmux adapter (from RopeShift)
  mcpserver/       the MCP server over standard input and output that `atc mcp` runs: initialize, tools/list, tools/call
  otel/            OTLP/HTTP JSON receiver and attribute names
  pricing/         the API list price table (prices.json) and the estimate of a number of tokens
  health/          machine health: the thresholds, and the evaluation of a machine's report and resource ring into ok, warning, critical or unknown
deploy/            the unit templates that setup renders (templates/, embedded by the deploy package), and release/lab, the link to atc that the release archive carries
web/               UI (vanilla JS, xterm.js, uPlot), embedded into atc-tower: app/ (the shell, views and terminal page, served by internal/console/webui), usage/ (the usage views and charts), vendor/uplot/dist and vendor/xterm/dist (the vendored releases)
scripts/           hygiene.sh (the hygiene check), install.sh (the install script), ci-setup-local.sh (the CI job of setup), test-packages.sh (the packages of each CI job), stress.sh and changedtests/ (the stress gate), vendor-uplot.sh, render-icons.sh, render-social-preview.sh (the repository's social preview)
docs/
```

`internal/localapi` imports nothing of `atcd`'s, so `atc` links no journal and no console client. `internal/daemon` meets session discovery in one interface, `daemon.SessionSource` (`Run`, `Snapshot`, `Summary`, `AssignLanes`). The engine of `internal/discovery` imports nothing of the daemon, and `internal/daemon/discover` adapts it to the interface; `atcd run` uses that adapter by default. The daemon gives the source a `daemon.Host` to journal events through (`Emit`), to read the project registry from, and to raise machine warnings with, and it hands the source the lane assignments of the console's answers. The console assigns the lane of an observed session, and discovery keeps what it assigned in `lanes.json`. The daemon owns the link, the journal and the socket; discovery owns the knowledge of which sessions exist. Applying desired state meets the daemon in a second seam, `daemon.Binder`: a `DesiredHandler` that implements it is given a `daemon.HandlerHost` before the link opens (the `Host` above, the journal's applied-item keys, a dialer for relay sockets with the open session's credential and epoch, the state directory and the machine's name), and `Run` waits for it to finish before it closes the journal. The terminal part of `atcd` is the first handler, in a `daemon.Handlers` list. Message delivery is the other part that plugs in the same way: `daemon.Delivery` handles the messages item of desired state, and runs a loop that delivers to the sessions of the machine and reports each step through a `daemon.DeliveryHost` (the `Host`, and the journal's record of applied items); `atcd run` uses `internal/daemon/delivery`.

Code copied from RopeShift keeps a header comment with its original path and commit (`a830cb4`).

### How features join the console

`internal/console` never imports a feature. A feature is a package of its own, below or beside it, that implements `console.Module` (`Register(*console.Routes) error`), and `cmd/atc-tower` lists the modules it runs with. `Routes` offers two kinds of route and no third, so a feature cannot forget a gate:

- `Owner(pattern, handler)` is a route of the owner's browser: the identity header, the session cookie, and for a request that changes state or upgrades to a WebSocket the origin check ([security.md](./security.md#sign-in-and-sessions)).
- `Machine(pattern, handler)` is a route of a daemon: the Bearer credential of the machine named by `{id}` in the pattern. The option `EpochHeader()` also checks the `Lab-Epoch` header, and `Streaming()` lifts the request budget of a route that stays open (a stream or a WebSocket).

A module may also implement `DesiredContributor` to add items to a machine's desired state (the relays live in memory), `RevokeListener` to let go of a machine the owner revoked, and `SettingsHook` to act on a change of the runtime settings inside the transaction that writes it ([data-model.md](./data-model.md#settings)), with `SettingsCommitter` beside it to act once that change committed (the schedules module wakes its timer there). After a change that affects a machine's desired state commits, it raises the revision (`Store.BumpDesiredRev`) and pokes `Routes.Hub()`, which wakes the watch streams. A module that works in the background (a timer, a retention job) starts the loop with `Routes.Go(loop)`: the loop's context ends when the console closes, and `Serve` waits for every loop to return before it returns, so nothing a module runs outlives the console or its database. The coordinators module's timer of pending commands is one; proposal 0002 adds the terminals' expiry timer, the owner requests' expiry timer and the schedules' timer, each started the same way. The route patterns of the worker protocol are constants in `internal/protocol`, so a module registers the relay route as `protocol.PatternRelay`.

## Failure behavior

Every component can restart without stopping agent sessions:

- **Console restarts:** sessions keep running. Daemons reconnect with backoff and replay unsent events. Browsers reconnect and stay signed in, because a session lives in the database until its 12 hours end.
- **Daemon restarts:** sessions keep running. The daemon rediscovers them and reports the same lane IDs, which discovery keeps in `~/.local/state/atcd/lanes.json` after the console assigned them. It sends no session snapshot until its first discovery cycle has looked at the whole machine, so a restart never makes the console end sessions it has not seen yet. A session that ended while the daemon was down is ended by the first snapshot that lacks it.
- **Machine sleeps:** the console shows its sessions as unreachable once the machine's heartbeat is stale, with their last stored state. Messages to them stay `queued` until the daemon returns or the message expires.
- **Database down** (a Postgres server): the console can't read or write state and returns errors. Where Engram or Beads run on the same server, they are down too; agents keep running and retry.
- **Console machine down:** no console and no coordinators. Sessions on other machines keep running, and their daemons queue events and usage rollups locally, within the cap in [metrics](./metrics.md#buffering-when-the-console-is-unreachable).

## Open decisions of phase A

Phase A of [proposal 0001](../proposals/0001-portable-deployments.md#plan) leaves these points open, or the code showed something it did not foresee. Each spec is written for the recommendation; choosing the alternative changes the specs named.

| ID | Question | Recommendation, as specified | Alternative |
|---|---|---|---|
| A1 | The proposal names a `settings` table, and `console_settings` (key and JSON value) already exists and holds `hands_off` | Keep `console_settings` as the settings table: no second key-value table and no rename ([data-model.md](./data-model.md#settings)) | Rename it to `settings` in migration 0011, with the code that reads `hands_off` |
| A2 | How long "one release" keeps `LAB_BEADS_ISSUE`, `beads_issue`, `beads_database` and `engram_project` | Until v0.3.0 (phase D), which renames every variable anyway, so a fleet can upgrade one machine at a time ([worker-protocol.md](./worker-protocol.md#issue-references-across-versions)). The owner API, whose only client is the UI the console embeds, refuses the old project field names at once | Remove them in the next v0.2 release |
| A3 | The time zone of a new install before phase C's `setup` exists | With no stored zone, no `ATC_TOWER_TIME_ZONE` and no legacy counted day, store the machine's zone and log a warning; UTC slots alone do not select the pre-settings upgrade zone ([deployment.md](./deployment.md#atc-tower-serve)) | Refuse to start until `ATC_TOWER_TIME_ZONE` is set, on every install |
| A6 | "A project may replace the whole brief with its own template", next to `coordinator_prompt`, which already replaces the brief with plain text | A new `brief_template`, rendered with the brief's data and fragments, and `coordinator_prompt` kept as it is, winning over both ([coordinators.md](./coordinators.md#the-brief)) | Make `coordinator_prompt` itself the template, and add no column |
| A7 | A new project's allowed machines were two machines named in the code, a coupling the proposal does not list | The live machines marked for workers when the project is created; in `local` mode, a project created before the machine enrolls gets the machine when it registers ([data-model.md](./data-model.md#projects)) | An empty list, so the owner picks every time |
| A8 | `atcd` reports `memory_low` below its own 4 GiB constant, so a console floor set below 4 GiB does not lower the bar on such a machine | Keep `atcd`'s constant in phase A; the console's setting applies on top | Send the floor to `atcd` in desired state, a protocol addition |
| A9 | Where a coordinator starts when neither the project nor Settings names a machine | On the only live machine when exactly one is enrolled, else refuse with a message that says where to set one ([coordinators.md](./coordinators.md#how-the-console-applies-this)) | Always refuse until one is set |
| A10 | The proposal copies `engram_project` to the `engram` memory; the brief of earlier releases named the slug as the Engram project of a project that set none | Every existing project gets the `engram` memory, with its Engram project or else its slug, so its brief stays as it was ([data-model.md](./data-model.md#migrations)) | Only projects with an Engram project get `engram`; the others become `none` |
| A11 | Phase A is done when the generic hygiene check passes over `cmd/` and `internal/`, but the proposal builds the check in phase D | Build `make hygiene` with the generic rules in phase A and replace the matches in `cmd/` and `internal/` (about 30 test files and the `internal/protocol/testdata` fixtures); phase D adds the private denylist ([deployment.md](./deployment.md#hygiene-check)) | Check by hand in phase A |

The owner decided these, and the specs are written for them:

| ID | Question | Decision |
|---|---|---|
| A4 | Changing `time_zone` after days were counted | U2: changes freely. Usage is retained in UTC 15-minute slots and display days are summed at read time in the current zone. Legacy days keep their original-zone label. Active cron schedules recompute `next_run_at` inside the settings transaction; once-schedules keep their stored instant. Retention still runs at 03:30 local ([data-model.md](./data-model.md#retention)) |
| A5 | The proposal says every provider keeps "the sign-in rate limit", but the owner's sign-in has none today | A growing delay per failed sign-in, never a lockout: the right token always gets in ([security.md](./security.md#sign-in-and-sessions)) |
| A12 | Proposal 0002 is specified in parallel and adds migrations | The numbers are fixed, and CodeATC's stay behind CodeATC's: CodeATC v0.2.27's `0009_pending_commands.sql` and `0010_project_color.sql` keep their numbers, this one is `0011_settings_access.sql`, and proposal 0002 takes `0012` to `0016`: `0012_session_handles`, `0013_terminals`, `0014_session_resume` and `0015_owner_requests` in release A2, and `0016_schedules` in A3 ([data-model.md](./data-model.md#migrations)). **Amended December 21, 2026:** A1 first took `0009`; the port of v0.2.27 moved it to `0011` before any database outside the tests applied it |
| A13 | `atcd` takes a caller in an interactive shell (a controlling terminal whose session leader is among its ancestors) and no session among its ancestors for the owner, which an agent can fake ([security.md](./security.md#threat-model-of-each-provider)), and the owner's switch commands let that caller resume a paused project and turn hands-off off | Through `atc`, the MCP tools and that path, only the switches that stop things: pause, stop workers, and hands-off on. Resuming a project and turning hands-off off are browser-only owner routes, and the machine route answers `403 forbidden` that says to use the console's page ([coordinators.md](./coordinators.md#kill-switches)). A kill switch an agent could undo protects nothing. A change from earlier releases, listed in the upgrade notes ([deployment.md](./deployment.md#upgrading-an-existing-install-to-phase-a)) |
