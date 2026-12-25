# Proposal 0001: one product, two modes, published as CodeATC

- **Status:** proposed
- **Date:** 2026-12-14
- **Supersedes:** decisions D5 (no license) and D6 (private repository) in [plan.md](../plan.md)
- **Affects:** [PRD.md](../PRD.md), [deployment.md](../specs/deployment.md), [security.md](../specs/security.md), [data-model.md](../specs/data-model.md), [coordinators.md](../specs/coordinators.md), [console-api.md](../specs/console-api.md), [terminal.md](../specs/terminal.md), [worker-protocol.md](../specs/worker-protocol.md), README, AGENTS.md

Lab Console is built for one homelab: four named machines, one tailnet, one shared Postgres, Beads for work, Engram for memory. This proposal turns it into a product anyone can install, in one of two modes, from one codebase and one release:

- **Fleet:** one console and a `labd` on each of several machines, reached over a private network that proves who the caller is. This is what runs today.
- **Local:** the console and one `labd` on a single machine, reached only from that machine's browser, with the database in a SQLite file. Nothing listens beyond loopback, nothing connects out, and there is nothing else to run.

A local install also serves a machine that must stay apart from a fleet, such as a work laptop that may not join a personal network.

The homelab becomes one fleet deployment among many. Its names, paths and habits move out of the code and the docs, into settings and into the owner's own configuration management.

The product is published as **CodeATC**: air traffic control for your AI coding agents ([Name](#name)).

## Name

**Decided:** the public name is **CodeATC**, at `codeatc.com` (and `codeatc.dev` when available). "Lab Console" names one homelab; CodeATC names what the tool does for anyone. The metaphor matches the product's own model, and the README and the UI use it for branding, not as a new vocabulary in the API:

| Air traffic control | CodeATC |
|---|---|
| Flights | Agent sessions (Claude Code, Codex) |
| Runways and gates | Machines and their worker caps |
| The tower | The console, and a project's coordinator |
| Launch clearance | Launch approvals at the supervised level |
| Holding pattern | A session waiting on input or a permission prompt |
| Radio | Messages between sessions and the owner |
| Ground stop | The kill switches: pause, stop workers, hands-off |

The rename happens in phase D, with the publish, so the homelab moves once:

| Today | CodeATC | Compatibility until v1.0.0 |
|---|---|---|
| The private repository `lab-console` and its module path | `github.com/bkuberek/codeatc` ([P8](#open-decisions)) | The private repository is archived as `lab-console-private` |
| `lab-console` (the console server) | `atc-tower` | — |
| `labd` (the machine daemon) | `atcd` | — |
| `lab` (the CLI and MCP server) | `atc` | `lab` ships as a symlink to `atc` |
| MCP tools `lab_launch`, `lab_send`, … | `atc_launch`, `atc_send`, … | The `lab_*` names stay as aliases, so running coordinators keep working until their MCP server restarts |
| `LAB_CONSOLE_*`, `LABD_*`, `LAB_*` env vars | `ATC_TOWER_*`, `ATCD_*`, `ATC_*` | The old names are read, with a warning naming the new one |
| State, config and logs under `labd` and `lab-console` | under `atcd` and `atc-tower` | `atcd` and `atc-tower` move the old directories on first start |
| tmux socket `lab-console`, sessions `lab-<lane>` | socket `codeatc`, sessions `atc-<lane>` | `atcd` keeps watching the old socket and adopting `lab-*` sessions until none is left |
| Message header `[lab message …]` | `[atc message …]` | The brief and the session rules name both while old sessions run |
| Service labels | `com.codeatc.atcd`, `com.codeatc.tower` ([P5](#open-decisions)) | `setup` replaces the old units |
| Database | unchanged: tables carry no product name | — |

Known overlaps: Concourse CI calls its web and API component "ATC", and a GitHub user named `codeATC` exists. Neither is a product or a domain of that name, and the binaries are `atc`, `atcd` and `atc-tower`, which no common package installs.

## Goals

1. **One binary set, chosen by configuration.** The mode only picks defaults and checks; no build flags.
2. **Nothing about the homelab in the product.** No hostname, tailnet, user, home path, time zone or private repository in code, defaults, tests or published docs. A check in CI keeps it that way (see [Hygiene check](#hygiene-check)).
3. **Local mode in one command, with no services to run.** From a fresh machine with tmux and an agent CLI to a signed-in browser in under five minutes, without Postgres or Docker.
4. **Two storage backends, one store.** SQLite is the default in both modes, and Postgres stays fully supported for owners who want it, such as the homelab.
5. **No forced tools.** Work tracking and memory are optional and pluggable. A project with neither still gets a working coordinator.
6. **The owner's fleet keeps running.** It stays on Postgres, and every step has an upgrade path with its order spelled out ([Upgrade of the owner's fleet](#upgrade-of-the-owners-fleet)).
7. **Safe to publish.** A license, no private data in the tree or its history, and a written threat model for each mode.

## Non-goals

- Multiple users, teams or roles. Lab Console stays single-owner in both modes.
- Joining a local install to a fleet, or federating consoles. The design does not prevent it later: a mode is only defaults.
- Calling tracker APIs from the console. Agents use their own tools (`bd`, `gh`, the Linear MCP server); the console names the tracker and the issue.
- Windows outside WSL2. `labd` needs tmux and a Unix process table.
- Exposing the console to the internet. Both modes keep it on loopback behind a trusted front.

## Configuration

Two kinds of settings, kept apart.

**Bootstrap settings** are what the console needs before it can read its database. They stay environment variables, written by `setup` to an env file (mode 0600) that the service unit loads:

| Variable | Fleet | Local |
|---|---|---|
| `LAB_CONSOLE_MODE` | `fleet` (the default when unset, so today's install needs nothing) | `local` |
| `LAB_CONSOLE_DATABASE_URL` | optional: a `postgres://` URL selects Postgres; unset means SQLite at `$LAB_CONSOLE_DATA_DIR/lab-console.db` | same |
| `LAB_CONSOLE_LISTEN` | `127.0.0.1:8741` | `127.0.0.1:8741` |
| `LAB_CONSOLE_ACCESS` | `tailscale` | `local` |
| `LAB_CONSOLE_BASE_URL` | required; startup fails and names the variable when missing | `http://127.0.0.1:8741` |
| `LAB_CONSOLE_OWNER_LOGIN` | required by `tailscale` access | the OS user, when unset |
| `LAB_CONSOLE_OWNER_TOKEN_HASH` | required | required (`setup` writes it) |
| `LAB_CONSOLE_DATA_DIR` | `~/.local/share/lab-console` | same |

`DefaultBaseURL` and every other hostname default leave the code.

**Runtime settings** belong to the owner, not to the host. They move into the database and get a Settings page and owner API (`GET/PATCH /v1/settings`), so they survive a reinstall and need no restart:

| Setting | Replaces | Fresh install | Existing install |
|---|---|---|---|
| `time_zone` (IANA name), used by daily rollups and the nightly retention job | `America/New_York` in `usage.go`, `usage_query.go`, `retention.go`, `serve.go` | the machine's zone, written by `setup` | see below |
| `default_worker_cap` | `DefaultWorkerCap` | 2 | 2 |
| `machines.worker_cap` (column, null means the default) | the `WorkerCaps` map keyed by hostname | null | null; the owner sets them once |
| `default_coordinator_machine` | `DefaultCoordinatorMachine`, a host name | local: the only machine; fleet: unset | unset; the owner sets it once |
| `new_machines_run_workers` | `machines.allow_workers DEFAULT false` | local: true; fleet: false | false |
| `memory_floor_bytes` | `MemoryFloorBytes`, a rule named after one machine | 4 GiB | 4 GiB |

**Time zone on an existing install.** Days that are already rolled up must not move. The migration that adds `settings` leaves `time_zone` empty. A console that finds it empty while daily rollups exist refuses to start, and says to set `LAB_CONSOLE_TIME_ZONE` once. On that start it stores the value, and the variable is no longer needed. No zone is written into a migration, and no install silently takes its host's zone.

**Worker caps on an existing install.** No migration seeds caps by hostname, because that would put the homelab back into public code. Until the owner sets them, every machine takes the default of 2. The upgrade steps include setting them.

## Access

Access becomes a small interface chosen by `LAB_CONSOLE_ACCESS`. Every provider keeps the parts that do not depend on the network:
- the owner token sign-in (`POST /v1/session`), compared as a SHA-256 hash in constant time;
- the 12-hour `HttpOnly`, `SameSite=Strict` session cookie, `Secure` whenever the base URL is https (as today);
- the Origin check on state-changing requests and WebSocket upgrades;
- the sign-in rate limit.

| Provider | Who the caller is | The console refuses to start unless |
|---|---|---|
| `tailscale` | The single `Tailscale-User-Login` header equals `LAB_CONSOLE_OWNER_LOGIN` (today's behavior) | the listen address is loopback |
| `local` | The owner, by the owner token alone | the listen address and the base URL host are both loopback |
| `proxy-header` | A configured header set by an authenticating reverse proxy (oauth2-proxy, Cloudflare Access, Authelia) | the listener is loopback, explicit trusted loopback proxy IPs and an identity header are configured, and the owner login and HTTPS base URL are pinned |

`local` adds a **Host check**: every request's `Host` must match the base URL's host and port (`127.0.0.1:8741` or `localhost:8741`). It stops DNS rebinding, which the tailnet header ruled out before. The WebSocket routes, which skip the library's own Origin check (`terminal/attach.go`), rely on it too.

`proxy-header` is what lets a fleet run on another private network (WireGuard, a LAN behind a proxy) without Tailscale. Phase F implements it; [security.md](../specs/security.md#the-proxy-header-provider) defines peer-address trust, header validation, and fail-closed refusals.

### Threat model

Both modes trust one person, the owner, and the machines that person enrolls. What each mode adds:

- **Fleet.** The tailnet decides which devices reach the console, `tailscale serve` vouches for the login, and the owner token proves it is the owner. `labd` holds a per-machine credential that can report and relay only for its own machine.
- **Local.** No network front vouches for anyone, so the owner token is the only credential. The agents run on the same machine and share its loopback. A Claude Code or Codex session that has been tricked by what it read can `curl 127.0.0.1:8741`. Therefore:
  - the token exists in plain text only once, printed by `setup`; the env file holds its hash;
  - nothing the agents can call (`lab`, the MCP tools, `labd`'s local socket) can create an owner session or read the token or a cookie;
  - the sessions talk to the console only as their machine (`labd`'s credential), with the same limits as in a fleet;
  - other OS accounts on a shared machine reach loopback too, so local mode is for a machine with one user, and the docs say so.
  - the SQLite database and its backups are mode 0600 in a 0700 directory; the agents run as the same user and could read the file, so it holds the token's hash only, never the token, and no other credential.

Lab Console sends nothing to its authors. In both modes, it connects only to its own database, its `labd`s and, when the owner configures one, an OTLP collector that `labd` forwards to.

## Storage

The console is one process, and every `labd` reaches it over HTTP, never through the database. Nothing in the console uses what only a database server gives (no `LISTEN`/`NOTIFY`, no second writer). So neither mode needs a database server, and a single machine should not have to run one. `modernc.org/sqlite`, the pure-Go SQLite that `labd`'s journal already uses, keeps `CGO_ENABLED=0` and the static release builds.

**Two backends, one store:**

| Backend | Selected by | For |
|---|---|---|
| SQLite (default) | `LAB_CONSOLE_DATABASE_URL` unset, or `sqlite:///path/to/lab-console.db` | every new install, local or fleet |
| Postgres 16 or later | a `postgres://` URL | owners who already run Postgres or want it, such as the homelab |

**One implementation, not two.** The store keeps its methods and its callers. It moves from pgx to `database/sql`, with a small dialect value for the few places where the two backends must differ. The SQL itself stays shared, written in the subset both understand. SQLite 3.35 and later has `RETURNING` and `ON CONFLICT ... DO UPDATE`, 3.30 has `FILTER`, 3.38 has `->>`, and 3.39 has `IS DISTINCT FROM`; `modernc.org/sqlite` v1.61.0 links 3.54. [data-model.md](../specs/data-model.md#storage) has the rules. What is Postgres-only today changes like this (counted again at `2a463a5`, in the store's 31 non-test files, about 11,300 lines, and its 20 migrations; the counts are statements or call sites, not lines):

| Today (Postgres) | Where | Both backends |
|---|---|---|
| `SELECT ... FOR UPDATE` | 31 queries in 13 files: `settings`, `attachments`, `requests`, `repositories`, `sessions`, `schedules`, `approvals`, `projects`, `roles`, `terminals`, `messages`, `folders`, `machines` | The dialect adds `FOR UPDATE` on Postgres and nothing on SQLite, whose write transactions run one at a time. |
| Transaction-scoped advisory locks (`pg_advisory_xact_lock`) | 4 keys: `lab_console.events` first in every write transaction (`events.go`); `lab_console.time_zone` (`settings.go`); `lab_console.handle:<handle>` (`handles.go`); `folder-writers:<machine>`, which guards `folder_write_taken` (`folders.go`) | Postgres keeps them. On SQLite the store holds an in-process mutex for each write transaction, which begins `IMMEDIATE`: one writer at a time gives events in `rev` order and leaves the other locks nothing to do, so the dialect skips them. |
| Session advisory lock and `statement_timeout` for migrations | `migrate.go` | Postgres keeps them. On SQLite the lock file keeps other processes out. |
| `AT TIME ZONE` with `to_timestamp`, and `SELECT now() AT TIME ZONE $1` | the daily rollup (2, `usage.go`); the zone check (`settings.go`) | Day boundaries are computed in Go from the `time_zone` setting and passed as epoch ranges. The zone check becomes `time.LoadLocation` alone, with the zone data the binary embeds. |
| `DATE` columns, `::date` casts and `to_char(day, 'YYYY-MM-DD')` | `usage_daily.day`, `usage_daily_project.day`; `::date` 9 and `to_char` 3 in `stats.go` and `usage.go` | `TEXT` in `YYYY-MM-DD` form on SQLite, which sorts in day order; the dialect names the expression that reads a day as text. |
| `TEXT[]` columns | 4: `projects.allowed_machine_ids`, `sessions.warnings`, `usage_daily.models`, `project_roles.folder_ids` | JSON arrays in text on SQLite, read and written as `[]string`. |
| Array parameters and functions | `= ANY($n)` 26 in 14 files; `::text[]` 23; `unnest` 2 (`inbox.go`, and the bulk insert of 8 arrays in `schedules.go`); `array_append` (`machines.go`), `array_remove` (`folders.go`); `cardinality` 2; `array_agg(...)[1]` (`usage_query.go`) | `IN (SELECT value FROM json_each($n))` on SQLite, named by the dialect; the bulk insert becomes a multi-row `VALUES`; the array updates become JSON functions on SQLite; `array_agg(...)[1]` becomes a window function. |
| JSONB | 12 columns in 5 migrations; `jsonb_each` and `jsonb_typeof` (`usage_query.go`), `::jsonb` 5 (`work.go`, `sessions.go`, `usage_query.go`), `->>` 18 (`coordinators.go`, `stats.go`, `usage_query.go`, `schedules.go`) | JSON text on SQLite with `->>`, `json_each` and `json_type`; the dialect names the functions. `summary IS DISTINCT FROM $3::jsonb` in `work.go` compares text on SQLite, which holds because the store marshals the summary the same way each time. |
| `DISTINCT ON` | 6: `usage_query.go` (4), `usage.go` (2) | Window functions (`row_number() OVER (...)`), which both have. |
| `LATERAL` | 4: `inbox.go`, `coordinators.go`, `usage_query.go` (2, with `jsonb_each`) | A correlated subquery, or SQLite's `json_each`, which is lateral by nature. |
| `::type` casts | 177 in non-test code: `::bigint` 90, `::text[]` 23, `::text` 20, `::int` 15, `::date` 9, `::jsonb` 5, `::numeric` 4 | `CAST(... AS ...)`, or dropped where the parameter's type is known; SQLite has no `::`. |
| `GENERATED ALWAYS AS IDENTITY`, sequence `desired_rev_seq` | `events.rev`; `nextval` 5 (`coordinators.go`, `messages.go` and 3 in `machines.go`) | `INTEGER PRIMARY KEY AUTOINCREMENT` for `events.rev`; a one-row counter table for `desired_rev`, advanced in the same transaction. Postgres keeps both. |
| `RETURNING (xmax = 0)` to tell an insert from an update | `usage.go` (1) | A read in the same transaction. |
| `greatest`; aliased `UPDATE`/`DELETE` with `RETURNING alias.col`; `DELETE ... USING` (found in phase B's work, missed by the first count) | `greatest` 9 (`machines.go`, `retention.go`, `handles.go`, `usage_query.go` 6); 4 aliased statements; 1 `USING` (`pendingcommands.go`) | `max` on SQLite; the dialect adds `AS` and drops the alias in `RETURNING`; a subquery in place of `USING`. |
| `bool_or`, `starts_with` | `roles.go`, `folders.go` | `count(*) FILTER (WHERE ...) > 0`; `substr(a, 1, length(b)) = b`. Both work on both backends (done). |
| Regex `CHECK` constraints | 6: `machines.name`, `projects.slug`, `repositories.slug`, `provider_windows.window_name`, `attachments.sha256`, `projects.color` | Validated in Go before the write. Plain `CHECK`s, such as enums, stay in both schemas. |
| BRIN index, PL/pgSQL trigger | `events_recorded`; `events_no_update` | A plain index; a trigger with `RAISE(ABORT, ...)`. |
| `ctid` in batched deletes | `retention.go`, `schedules.go` | The primary key (or SQLite's `rowid`), named by the dialect. |
| `$1` placeholders | everywhere | Kept in the source and rewritten to `?N` for SQLite by the dialect, once per query text. |
| pgx itself: `pgxpool`, `pgx.Tx`, `RowToStructByName`, `CollectRows`, `pgconn.PgError`, `pgx.QueryTracer` | 13 of the 31 files and `storetest`; the query counter of `internal/console/metrics` tests | `database/sql` with pgx's `stdlib` driver; a scanner of the store's own by `db` tag; `SAVEPOINT` for `Tx.Try`; errors mapped per driver by the dialect; a query hook of the store's own in place of the tracer. |
| Test-only: `generate_series`, `xmin`/`xmax` row versions, `DROP DATABASE ... WITH (FORCE)`, direct `pgx.Connect` in 11 test files | `internal/store`, `internal/console`, `internal/integration`, `cmd/lab-console` | Rewritten for both backends where the test is about the store; kept and skipped on SQLite where it is about a Postgres migration or Postgres itself. |

**Migrations** live in two directories, `migrations/postgres` and `migrations/sqlite`, with the same version numbers. A test applies both and checks that they end with the same tables, columns, keys and indexes. The deployed Postgres migrations 0001 to 0020 move to `migrations/postgres` unchanged and are never edited. SQLite starts at a baseline, `0020_baseline.sql`, with the schema Postgres has after 0020, because no SQLite database exists before phase B; from 0021 each migration has a twin under the same number. A change the portable schema needs from Postgres arrives as a new Postgres migration from 0021.

**Tests.** The store tests become one contract suite that runs against both backends:
- SQLite always, with nothing to install;
- Postgres when `LAB_TEST_DATABASE_URL` is set, as CI does with its service container today.

The rule that tests use a real database holds for both. A contributor needs nothing to run the whole suite, and CI runs it twice.

**One process per SQLite file.** The console takes an exclusive lock file next to the database and refuses to start if another console holds it. It opens SQLite in WAL mode with a busy timeout, and the file is mode 0600 in a 0700 directory.

**Backups.** On SQLite, the nightly retention job also writes a consistent copy with `VACUUM INTO` to `$LAB_CONSOLE_DATA_DIR/backups/`, keeps the last 7, and the docs show how to restore one. On Postgres, backups stay the owner's (`pg_dump`).

**Moving between backends.** `lab-console db copy --from URL --to URL` copies every table in dependency order inside one transaction, and refuses a destination that is not empty. It lets an owner start on SQLite and move to Postgres later, or the reverse ([P7](#open-decisions)).

**Cost.** This is the largest piece of the proposal: about 11,300 lines in 31 store files (20,100 with the tests, at `2a463a5`), plus the second migration set and the contract tests. It is still the right trade, because it removes the one external dependency that would stop most people from trying the product, and it makes contributing need nothing but Go.

## Setup and services

Today an install is hand-copied service files with the owner's paths, and secrets placed by Ansible. Setup becomes three commands with one lifecycle: they install user services, start them, and can remove them.

| Command | Mode | Does |
|---|---|---|
| `lab-console setup local [--database-url URL]` | local | Checks for tmux, Claude Code and Codex. Creates the SQLite database (or uses the Postgres URL given). Generates the owner token and prints it once. Writes the env file. Installs and starts the console and `labd` as user services (a LaunchAgent on macOS, a systemd user unit on Linux), enrolls `labd` over `http://127.0.0.1:8741`, and prints the URL. Run again, it repairs and changes nothing that works. |
| `lab-console setup console --base-url URL [--access tailscale] [--database-url URL]` | fleet | The console half: database (SQLite unless a Postgres URL is given), token, env file, service. It prints the `tailscale serve` command to run and a join grant for the first machine. |
| `labd setup <join-string>` | fleet | Joins the console, writes `labd`'s env file, and installs and starts `labd` as a user service. |
| `lab-console teardown` / `labd teardown` | both | Stops and removes the services. With `--purge`, also the env files and the state and data directories, the SQLite database and its backups included. A Postgres database is never dropped. |

`lab-console run` and `labd run` stay as the foreground commands that the services call and that development uses.

- **Service files** are rendered from templates in `deploy/` at setup time, with the real binary path and `$HOME`. Their labels use a neutral reverse-DNS prefix (`io.github.bkuberek.lab-console.*`). The rules learned in the homelab stay in the templates: `KillMode=process`, `AbandonProcessGroup`, and a `PATH` that finds tmux, `claude` and `codex`.
- **Distribution:** release archives with checksums (as today), a Homebrew tap from GoReleaser, and an install script that verifies the checksum. A public repository needs no token for mise's `github:` backend.
- **No console container by default:** `labd` must run on the host, because it reads tmux and the agents' files, and one install method is easier to support.

## Trackers and memory

Projects name their tools instead of assuming Beads and Engram:

| New column | Values | Replaces |
|---|---|---|
| `projects.tracker_kind`, `projects.tracker_ref` | `none`, `beads` (database name); later `github` (`owner/repo`) and `linear` (team key) | `beads_database` |
| `sessions.issue_ref` | `bd-42`, `#123`, `ENG-123` | `beads_issue` |
| `projects.memory_kind`, `projects.memory_ref` | `none`, `engram` (project name) | `engram_project` |

- **The coordinator brief** becomes a core plus one fragment per tracker and per memory. The core covers the roles, the limits, the repositories, the reporting and the worktree rules. The fragments cover how to find ready work, claim it, record progress, and save decisions. With `none`, the coordinator works from the project's goal and the owner's messages.
- **Template override:** a project may replace the whole brief with its own template.
- **Issue references:** the issue pattern and the branch name (`lab/<issue>`) come from the tracker. `LAB_ISSUE` replaces `LAB_BEADS_ISSUE`, which is still set for one release.
- **Migration:** a migration copies `beads_database` to `tracker_kind = 'beads'` with its `tracker_ref`, and `engram_project` to `memory_kind = 'engram'` with its `memory_ref`. Existing projects behave as before.
- **Ordering:** `none` and `beads` ship before publishing, so that no public user needs Beads. GitHub and Linear come after.

## Agent support policy

Lab Console reads files that Claude Code and Codex do not document: the session registry, transcripts, rollouts, and Claude's messaging socket. Public users will run versions the owner never ran. The product says so plainly and handles it:

- **Tested versions:** the README lists the tested versions of Claude Code, Codex and tmux, and the platforms (macOS, Linux). Today these are the versions the fixtures were captured with (`testdata/fixtures/`).
- **Untested versions:** an untested version still works on a best-effort basis. Its sessions carry the `untested_version` warning that exists today, and parse rejects show on the machine page.
- **Contributing a new version:** `internal/fixtures/capture` already records a session and redacts it by allowlist. CONTRIBUTING describes how to capture and submit fixtures for a new version.

## Publishing

### Repository and history

The private repository's history is full of the homelab: `odd/` alone has 32 commits, with real hostnames, session names and dates, and earlier versions of files carry the tailnet name. Deleting them in a commit would still publish them through the history.

**Decided:** the public repository is created with a clean history just before going public, so work continues here until then.
- The public repository starts from a clean tree, with a fresh history from the first portable release.
- This repository is renamed (for example to `lab-console-private`) and archived as the full record.
- The public one is `github.com/bkuberek/codeatc` ([Name](#name)). The Go module path changes with it, and the owner's install pins move to the new repository in phase D.

Release numbering continues in the public repository from v0.3.0. The v0.2.x assets stay on the archived one.

### Hygiene check

A `make hygiene` target, run in CI, fails when a tracked file matches a denylist. Because the denylist itself names the homelab, it lives outside the repository: a file whose path is in `LAB_HYGIENE_DENYLIST`, kept locally and as a CI secret. CI without the secret runs the generic checks only:
- absolute home paths (`/Users/<name>/`, `/home/<name>/`);
- `*.ts.net` names other than `example.ts.net`;
- private repository URLs.

Today the generic check alone finds 17 files with home paths. The tailnet name appears in 8 tracked files besides this proposal.

### Content to change before the first public commit

- [x] **License:** Apache-2.0 ([P1](#open-decisions)) with a NOTICE. The vendored xterm.js and uPlot keep their MIT license files.
- [x] **RopeShift headers:** the code copied from RopeShift belongs to the same owner, so it can be relicensed. Its 55 provenance headers become one line in NOTICE, or stay as short "adapted from" notes without private commit references. RopeShift is public, so its headers, commit `a830cb4` included, can stay as they are.
- [x] **Fixtures:** audit `testdata/fixtures`, `internal/protocol/testdata`, `internal/otel/testdata` and `internal/daemon/usage/testdata` for paths, titles, prompts and session IDs. The redactor's allowlist makes this a confirmation, not a rewrite.
- [x] **Tests:** use `console.example.ts.net`, `example/repo` URLs and machine names such as `alpha` and `beta`.
- [x] **Docs:** specs describe roles ("the console machine", "a worker machine", "the owner's devices"), not the owner's machine names.
  - `docs/deployments/local.md` and `docs/deployments/fleet-tailscale.md` are worked examples with placeholder names.
  - The configuration management of the owner's own machines (roles, secret storage, the wrapper that loads the secrets) moves to the owner's private infrastructure repository (decision D4).
- [x] **PRD and plan:** the PRD is rewritten as a product for any owner. The homelab's machine table and its history move to the private repository. `docs/plan.md` restarts with the phases below.
- [x] **AGENTS.md:** keeps the spec-first, testing, attribution and secret rules, which are project rules. Owner preferences stay in the owner's global agent file, as they already do.
- [x] **`odd/`:** the task records written before publishing stay in the private repository's history. The public repository keeps the workflow, described in `odd/README.md`, with records written for a public reader and covered by the hygiene check ([P3](#open-decisions)).
- [x] **New files:** README for a new reader (what it is, the two modes, a local quick start, the support policy), CONTRIBUTING (running the suite, which needs only Go, and against Postgres too; fixture capture), SECURITY (how to report, the threat model above), and issue templates.
- [x] **UI text:** the offline page's "Check that Tailscale is on" (`web/app/sw.js`) names the access provider only in fleet mode.

## Upgrade of the owner's fleet

Each phase is a release, and the fleet that ran Lab Console before this proposal (four machines: a Linux console machine, here `alpha`, a second Linux machine and two Macs) moves with each one. The steps that must happen before an upgrade are marked.

| Release | Before upgrading | After upgrading |
|---|---|---|
| Phase A | **Set `LAB_CONSOLE_BASE_URL` and `LAB_CONSOLE_TIME_ZONE=America/New_York` in the console's environment, wherever the owner's configuration management writes it.** Both are ignored by the current version, so this is safe to roll out first. | In Settings, set the worker caps (`alpha` 6, `beta` 3, `gamma` 2, `delta` 1) and the default coordinator machine (`alpha`). After the first start, `LAB_CONSOLE_TIME_ZONE` can be removed. |
| Phase B (storage) | **Take a `pg_dump` of the console's database.** `LAB_CONSOLE_DATABASE_URL` stays the `postgres://` URL, so the console stays on Postgres. | The new Postgres migrations have run (the console logs its schema version). Nothing else changes. |
| Phase C | Nothing. | Optionally, replace the hand-copied units with `labd setup` and `lab-console setup console`. The old units keep working. |
| Phase D (publish and rename) | **Point the install pins at `github.com/bkuberek/codeatc` v0.3.0, and rename the services in the owner's configuration management: `lab-console` to `atc-tower`, `labd` to `atcd`, and the env vars to `ATC_*` (the old names keep working until v1.0.0).** | `atcd` adopts the running `lab-*` sessions, so no agent restarts. Restart coordinators when convenient to get the `atc_*` tool names. Remove the GitHub token that installs needed for the private repository. |

## Plan

| Phase | Work | Done when |
|---|---|---|
| **A. Settings and access** | Bootstrap and runtime settings; the `settings` table and `machines.worker_cap`; Settings page and API; time zone, worker caps, coordinator machine and memory floor out of the code; the `local` access provider with the Host check; tracker and memory columns with `none` and `beads`; the split brief; `LAB_ISSUE` | The homelab runs on it with the upgrade steps above. The generic hygiene check passes over `cmd/` and `internal/`. A project with tracker `none` runs a supervised coordinator cycle. |
| **B. Storage** | The store on `database/sql` with a dialect; the SQLite backend and its migrations; new Postgres migrations for the portable schema; the schema-equivalence test; the contract suite on both backends in CI; the lock file; SQLite backups; `db copy` | The full suite passes on SQLite and on Postgres. The homelab runs on Postgres with no change but the new migrations. A copy from the homelab's Postgres to SQLite (a test copy, not the live database) starts a console with the same sessions, projects, messages and usage. |
| **C. Local mode and setup** | `setup local`, `setup console`, `labd setup`, `teardown`; service templates; `docs/deployments/local.md`; a CI job that runs `setup local` on Linux with the fake CLI from `internal/daemon/terminal/testdata` | The local-mode checks below pass on a clean macOS machine and a clean Linux machine. |
| **D. Publish** | The rename to CodeATC with its compatibility layer ([Name](#name)); hygiene check with the private denylist; fixture audit; docs restructure; PRD rewrite; license and NOTICE; README, CONTRIBUTING, SECURITY; Homebrew tap and the install script at `codeatc.com/install.sh`; the new public repository at v0.3.0 | The checklist in [Publishing](#publishing) is complete, the hygiene check passes with the private denylist, and the homelab runs the public v0.3.0. |
| **E. More trackers** | `github` and `linear` brief fragments and issue patterns | A GitHub project and a Linear project each run a supervised coordinator cycle. |
| **F. More access** | The `proxy-header` provider and a fleet example behind a reverse proxy | A fleet without Tailscale passes the fleet release checks. |

### Local mode release checks

- [ ] On a fresh macOS and a fresh Linux machine with only tmux, Claude Code and Codex, `lab-console setup local` reaches a signed-in browser in under five minutes, with no database server and no Docker.
- [ ] Only loopback listens: `lsof -iTCP -sTCP:LISTEN` (or `ss -ltn`) shows `127.0.0.1` or `::1` for the console and `labd`.
- [ ] A request with another `Host`, a cross-origin POST, and a WebSocket upgrade from another origin are each refused.
- [ ] Nothing reachable from a session's shell creates an owner session: `lab`, the MCP tools, and `labd`'s socket are each tried.
- [ ] A Claude Code session and a Codex session started by hand in tmux appear in the console, exchange messages, and each wakes from idle.
- [ ] Restarting the console or `labd` kills no agent session, and a console restart loses no event (the SQLite WAL is durable).
- [ ] A second console on the same SQLite file refuses to start.
- [ ] A backup from `backups/` restores to a working console.
- [ ] `teardown --purge` leaves no service or file behind.

## Open decisions

| ID | Question | Recommendation |
|---|---|---|
| P1 | License | Settled: Apache-2.0, for its patent grant and its trademark clause. `LICENSE` and `NOTICE` are in the repository. |
| P2 | Fresh public history or a rewritten one | Settled: a new repository with a clean history, made before going public. |
| P3 | Task records (`odd/tasks/`) in the public repository | Settled: keep the workflow, with records written for a public reader and covered by the hygiene check ([odd/README.md](../../odd/README.md)). The records written before publishing stay in the private repository's history. |
| P4 | A config file beside environment variables | Not now. `setup` writes the env file, and runtime settings live in the database, which removes most of the need. |
| P5 | Service label prefix | `com.codeatc` (`com.codeatc.atcd`, `com.codeatc.tower`), now that the domain is the product's. |
| P6 | When to ship `proxy-header` | After publishing (phase F), unless an early adopter needs a fleet without Tailscale. |
| P7 | Ship `db copy` in phase B, or only when someone asks to move | Settled: in phase B. It is also the test that the two schemas really match, run on real data ([data-model.md](../specs/data-model.md#moving-between-backends)). |
| P8 | Where the public repository lives | `github.com/bkuberek/codeatc`. A GitHub organization would read better, but `codeatc` is taken by a personal account; `code-atc` is free if an organization is wanted later, and GitHub redirects a transferred repository. |
| P9 | Binary names | `atc` (CLI and MCP), `atcd` (daemon), `atc-tower` (console). The alternative is one `codeatc` binary with `tower`, `daemon` and CLI subcommands, which simplifies installs but merges three processes with different privileges into one binary. |

## Appendix: couplings, as of `e79d593`

| Location | Coupling | Phase |
|---|---|---|
| `internal/console/config.go:29` | `DefaultBaseURL` with the tailnet name | A |
| `internal/console/config.go:79`, `auth.go:86` | Owner login and identity from `Tailscale-User-Login` only | A |
| `internal/console/coordinators/limits.go:19-29` | Memory floor (a rule named after one machine), `DefaultCoordinatorMachine` (a host name), `WorkerCaps` keyed by hostname | A |
| `internal/console/coordinators/brief.go:23-74,207` | Beads and Engram in the brief and its data | A |
| `internal/console/terminal/launch.go:29,52,271`, `internal/daemon/terminal/env.go:170` | Beads issue pattern and field, branch naming, `LAB_BEADS_ISSUE` | A |
| `internal/store/migrations/0001_init.sql` | `beads_database`, `engram_project`, `beads_issue`, `allow_workers DEFAULT false` (changed by new migrations; 0001 is never edited) | A |
| `internal/store/usage.go:520,532`, `usage_query.go:467`, `retention.go:25,38`, `store.go:21`, `internal/console/serve.go:180` | `America/New_York` | A |
| `web/app/sw.js` | Offline text names Tailscale | A |
| `internal/store` (18 files, about 10,600 lines): pgx, 18 `FOR UPDATE`, advisory locks in `events.go` and `migrate.go`, `AT TIME ZONE`, JSONB, arrays, `DISTINCT ON`, a sequence, regex checks, `ctid` | Postgres is the only backend | B |
| `deploy/launchd/*.plist` (labeled with the owner's name), `deploy/systemd/*.service` | Home paths, mise shims, a wrapper script of the owner's, the owner's label, hostnames in comments | C |
| 17 tracked files | Absolute home paths | D |
| 8 tracked files: `config.go`, tests in `cmd/lab`, `internal/console`, `internal/daemon` and `internal/protocol`, `deploy/systemd/lab-console.service`, `deployment.md`, `security.md` | The tailnet name | D |
| 55 Go files, nearly all tests | The owner's four machine names as string literals | D |
| 55 files | RopeShift provenance headers with a private commit | D |
| `.github/workflows/ci.yml:16` | A comment naming the homelab's database host | D |
| `docs/specs/*`, `docs/PRD.md`, `docs/plan.md`, `odd/` | Homelab machines, infrastructure and history | D |
