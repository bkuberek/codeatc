# Proposal 0015: users, access and machine capabilities

- **Status:** proposed
- **Date:** 2027-01-01
- **Builds on:** the access providers and sign-in ([security.md, "Access to the console"](../specs/security.md#access-to-the-console), ["Sign-in and sessions"](../specs/security.md#sign-in-and-sessions)), the local socket's caller identity ([security.md, "Local socket"](../specs/security.md#local-socket)), projects, machines and settings ([data-model.md](../specs/data-model.md)), limits, automatic placement and the launch queue ([coordinators.md](../specs/coordinators.md#limits)), roles ([roles.md](../specs/roles.md)), the events log ([data-model.md, "Events"](../specs/data-model.md#events))
- **Affects:** [PRD.md](../PRD.md) (users, non-goals, R23 to R25), [security.md](../specs/security.md), [data-model.md](../specs/data-model.md), [console-api.md](../specs/console-api.md), [coordinators.md](../specs/coordinators.md), [roles.md](../specs/roles.md), [worker-protocol.md](../specs/worker-protocol.md), [messaging.md](../specs/messaging.md), [owner-requests.md](../specs/owner-requests.md), [schedules.md](../specs/schedules.md), [notifications.md](../specs/notifications.md), [work.md](../specs/work.md), [deployment.md](../specs/deployment.md)
- **Depends on:** nothing unbuilt. It does not depend on proposal 0014.

**Recommendation in one paragraph.** Let one console serve several people without weakening what protects it today. People are **users**, identified by the access provider (the Tailscale login, as the owner is now) and proven by a **personal token** each one redeems from an admin's invite, because an identity header alone can be forged by any process on the console machine, and agents run there. A user is an **admin** or a **member**; a member sees and acts only in the projects they are granted, at one of three **access levels**: `view`, `operate` or `manage`. The proposal's central security fact shapes every rule: **launching an agent on a machine is a shell on that machine as its OS user**, with every key that user holds. So the real boundary is the machine, not the project: only admins choose which machines a project may use, set permission modes, open machine terminals and sign providers in. Machines gain **capabilities**: facts `atcd` detects with fixed probes (OS, architecture, Xcode, Docker, GPU) and labels an admin declares. Projects, roles, launches and work items declare **needs**, and placement puts work only where its needs are met. Work with no needs runs anywhere, except on machines an admin reserves. A single-owner install changes in nothing: the owner becomes the first admin, no user is added until the owner invites one, and `local` access stays single-user. Build it in eleven slices: detected and declared capabilities first (C1, C2), which help a single owner today and change no rights; then users and access (U0 to U6); then needs in placement and work items (C3, C4). Teams, priorities, other clouds, passkeys and Windows machines are sketched here and listed as backlog stubs.

## Contents

| Part | What it settles |
|---|---|
| [Why](#why) | The owner's request and what blocks it today |
| [Principles](#principles) | The rules every choice below follows |
| [The central fact](#the-central-fact-a-launch-is-a-shell) | Why the machine is the boundary |
| [Concepts](#concepts) | Users, admins, members, access levels, teams, capabilities, needs, priority |
| [Sign-in](#sign-in) | Identity, the personal token, invites, the break-glass owner |
| [Access](#access) | Who may do what, route by route |
| [Agents act for projects, not people](#agents-act-for-projects-not-people) | Coordinators, the local socket, schedules, requests |
| [Capabilities and needs](#capabilities-and-needs) | Detection, declaration, matching, placement, the queue |
| [Teams](#teams-sketch), [Priorities](#priorities-sketch), [Other environments](#other-environments-sketch) | Sketches |
| [Data model](#data-model), [API](#api-and-auth-changes), [UI](#ui) | The shape of the build |
| [Audit](#audit) | What records who did what |
| [Migration](#migration-from-a-single-owner) | How an existing install moves, untouched |
| [Security review](#security-review) | Each choice, its threat and its answer |
| [Slices](#slices) | The build tasks in order, and backlog stubs |
| [Decisions for the owner](#decisions-for-the-owner) | Open questions, each with a recommended answer |

## Why

The owner runs CodeATC on a server with many machines and wants more people on it: each person signed in through Tailscale, an admin who can do everything, people assigned to projects, teams of people, machines that differ (a macOS or iOS build needs a Mac, a Windows build needs Windows, some work needs a GPU), and projects that matter more than others.

Today that is impossible by design:

- **One person.** The PRD says CodeATC is single-owner and lists "multiple human users, teams, or roles for people" as a non-goal ([PRD.md, "Users"](../PRD.md#users), ["Non-goals"](../PRD.md#non-goals)). Every access provider admits exactly one login, `ATC_TOWER_OWNER_LOGIN`, with one owner token ([security.md](../specs/security.md#access-to-the-console)).
- **No rights model.** Every browser route is the owner's; the events log knows the actor kinds `owner`, `machine`, `session` and `system` ([data-model.md, "Events"](../specs/data-model.md#events)).
- **Machines are interchangeable.** Placement ranks by load and memory among the allowed machines ([coordinators.md, "Automatic placement"](../specs/coordinators.md#automatic-placement)). The manifest reports `os` and `arch` ([worker-protocol.md](../specs/worker-protocol.md#open-a-session-and-negotiate)), but nothing reads them to decide where work goes. A coordinator must know which machine is a Mac and say so.
- **Projects are equal.** The launch queue is oldest first per machine; no project goes ahead of another.

## Principles

1. **The user is always in control.** Every automatic behaviour is a setting with a stated default, as proposals 0011 and 0012 decided.
2. **No breaking change for a single-owner install.** An install that never invites a second person behaves exactly as today, with the same environment variables, the same sign-in and the same pages.
3. **Fail closed.** A route, event or stream that has not declared who may see it is admin-only. A new feature cannot leak by forgetting.
4. **Say what a right really grants.** The UI and the docs name the real power of each level; where a project right implies a shell on a machine, they say so.
5. **Nothing an agent can reach creates or widens a person's rights.** The rule that protects the owner today ([security.md, "Threat model of each provider"](../specs/security.md#threat-model-of-each-provider)) holds for every user: user management, grants, capabilities, needs at project level and reservations change only through an admin's or manager's browser session.
6. **Audit everything a person does,** under their own identity, surviving their removal.

## The central fact: a launch is a shell

Every session runs as the OS user of its machine, with that user's SSH keys, Git credentials, cloud credentials and provider logins ([security.md, "Trust model"](../specs/security.md#trust-model)). A person who can launch an agent on a machine can, through it, run any command as that user: with `bypassPermissions` directly, and in `default` mode by answering the agent's permission prompts. So:

- **Launch rights on a machine are shell rights on it.** A member who may launch in project A, whose allowed machines include `alpha`, holds a shell on `alpha` as its OS user, and everything that user can reach, including the checkouts of project B on `alpha`, and B's tracker and GitHub tokens if they live there.
- **Project boundaries are real only when machines are partitioned.** Two projects that share a machine share one trust domain. The console can hide B from a member of A in the UI; it cannot stop A's agents from reading B's files on a shared machine.
- **The console machine is special.** An agent that runs on the console machine as the console's OS user can read the console's database and secrets file, and under `tailscale` access can send any `Tailscale-User-Login` header to the loopback listener. With a second person, that agent could make its launcher an admin.

The proposal answers these three facts, in order:

| Fact | Answer |
|---|---|
| Launch = shell | Only admins choose a project's machines (`allowed_machine_ids`), its permission modes, machine terminals, provider sign-in, enrolment and caps. The grant dialog names the machines a level reaches. |
| Shared machine = shared trust | The Access page warns when two projects with different members share a machine, and names the machine. Partitioning stays the admin's choice. |
| Console machine | Slice U0: before a second user exists, no member's work may run on a machine whose `atcd` runs as the console's OS user on the console's host, unless an admin turns on a setting that states the risk. A dedicated console OS user (deferred in security.md) is the clean fix. |

## Concepts

| Concept | What it is | How it relates |
|---|---|---|
| **User** | A person who signs in. Identified by the access provider's login, proven by a personal token | Has one console role; holds project grants, directly or through teams |
| **Admin** | A user with every right, including users, machines, settings and lifting hands-off | The owner is the first admin and the break-glass admin |
| **Member** | A user who sees and acts only in the projects they are granted | The default console role of an invited user |
| **Access level** | `view`, `operate` or `manage`, per project | A grant: (project, user or team, level). Levels are ordered; the highest grant wins |
| **Team** (sketch) | A named group of users | Granted to projects like a user. One console is one organization |
| **Capability** | A fact about a machine: detected (`os=macos`, `tool:xcode`) or declared by an admin (`label:signing`) | Matched by needs |
| **Need** | A capability term that work requires | Declared on a project, a role, a launch, or a work item |
| **Reserved machine** | A machine that takes only work whose needs name one of its capabilities | Keeps the one Mac free for Mac work |
| **Priority** (sketch) | A number per project | Orders the launch queue across projects |

"Role" already means a project role (planner, reviewer) in [roles.md](../specs/roles.md). People's rights are therefore **console roles** (admin, member) and **access levels**, never "roles" alone, in the specs and the UI.

## Sign-in

### Identity

The access provider keeps deciding who the caller is; it now returns a login that may be any user's, not only the owner's:

| Provider | Identity | Multi-user |
|---|---|---|
| `tailscale` | The single `Tailscale-User-Login` header, as today | Yes |
| `proxy-header` | The configured identity header from a trusted proxy peer, as today | Yes |
| `local` | None: loopback cannot tell people apart | **No.** Invites are refused under `local` (`409 single_user`), and the docs say why |

A login maps to a user row, compared case-insensitively after trimming, as the owner's is today. A login with no live user row is refused `403 forbidden` before anything else, on every browser route, as a wrong login is now.

### The personal token

**Options:**

| Option | For | Against |
|---|---|---|
| A. Tailnet identity alone | No secret to hand out; the tailnet's identity provider already has MFA | Any process on the console machine can send the header to loopback ([security.md, "Sign-in and sessions"](../specs/security.md#sign-in-and-sessions), "The listener"). Agents run as that user. The owner token exists today precisely because the header alone is not enough |
| B. Identity plus a personal token per user | Same model as the owner's; the header and the token must both match; reuses the sign-in page, the digest storage, the rate limit | One secret per person to keep in a password manager |
| C. Identity plus a passkey (WebAuthn) | Phishing-resistant, no shared secret | A new dependency and flow; security.md lists it as an open question even for the owner |

**Recommendation: B now, C later** (backlog A1). A session still requires that its login equal the provider's login on every request, so a stolen cookie or token is useless from another tailnet identity.

### Invites

An admin invites a login (`alice@example.com`) with a console role and optional grants. The console makes a one-time invite secret (valid 24 hours, digest stored) and shows a link once: `https://console.example.ts.net/invite#<secret>`. The admin passes it on out of band. Alice opens it from her own tailnet device; the console checks that her provider login equals the invited login, then generates her personal token (64 hex characters, as the owner's) and shows it to her once. Only its SHA-256 is stored.

Why not let the admin see Alice's token: so that every action under Alice's name is Alice's, and the audit means something. A lost token is replaced by a new invite; the old digest is dropped at redemption.

### The owner and break-glass

`ATC_TOWER_OWNER_LOGIN` and `ATC_TOWER_OWNER_TOKEN_HASH` keep working unchanged. The owner's user row is created from them at the first start of the release (slice U1), is always an admin, cannot be disabled, demoted or deleted from the UI, and keeps signing in with the owner token. If every other admin is lost or compromised, the owner token is the way back in.

### Disabling a user

Disabling sets `disabled_at`, deletes the user's sessions and ends every stream and socket they opened, through the existing sign-out path ([security.md, "Streams and sockets end with their session"](../specs/security.md#sign-in-and-sessions)). Their schedules pause (below). Their events keep their name. Users are never deleted, so audit references never dangle.

## Access

### Console roles

| Right | Admin | Member |
|---|---|---|
| Users, invites, teams, console roles | Yes | No |
| Machines: enrol, revoke, worker cap, allow workers, capabilities, reserve, terminals, provider sign-in, subscriptions | Yes | No (sees the machines their projects may use, read-only) |
| Console settings, hands-off off | Yes | No |
| Hands-off on | Yes | Yes: stopping is always allowed |
| Create or archive a project | Yes | No (decision 1) |
| Everything in every project | Yes | Only by grant |

### Access levels per project

| Action | `view` | `operate` | `manage` |
|---|---|---|---|
| See the project, its sessions, work, messages, events, usage, radar | Yes | Yes | Yes |
| Read transcripts and pane output (attach read-only) | Yes | Yes | Yes |
| Files view of the project's roots | No | Yes | Yes |
| Launch, stop, relaunch, resume a project session; type into a pane; deliver files | No | Yes | Yes |
| Message sessions and `project:` broadcasts within the project | No | Yes | Yes |
| Answer approvals and owner requests of the project | No | Yes | Yes |
| Pause the project, stop its workers | No | Yes | Yes |
| Resume a paused project | No | No | Yes |
| Project settings: autonomy, limits up to the console ceilings, tracker, memory, brief, roles, folders, streams, needs | No | No | Yes |
| The project's schedules | No | No | Yes |
| Grant `view` and `operate` to others | No | No | Yes (decision 4) |
| Allowed machines, permission modes, `trust_own_worktrees`, checkout paths | No | No | No: admin only (the central fact) |

`operate` is a shell on the project's machines. The grant dialog says so and names them: "Operate lets Alice run commands as the OS user of alpha and beta."

### How it is enforced

- **One authorization point.** A module `internal/console/authz` answers `Can(user, action, resource)`. Every owner route declares its action and how to find its project when it registers. A test walks the route table and fails on any route without a declaration; an undeclared route answers non-admins `403 forbidden`. This is the same pattern as the test that checks no agent-reachable route sets a session cookie.
- **Reads are filtered, not only guarded.** Lists (sessions, projects, messages, approvals, requests, queue, schedules, usage) filter by the caller's projects in the query. The event stream and the live feed drop every event whose subject does not resolve to a visible project; an event with no project (machine, console, join grant) goes to admins only.
- **Streams recheck.** An open stream or socket is bound to its session already; it now also rechecks the user's grants at the 30-second session check, and ends a terminal attach when the grant that allowed it is gone.
- **Sessions with no project.** Observed sessions that resolve to no project, machine terminals, and subscription pages are admin-only.

## Agents act for projects, not people

- **Coordinators and role sessions act for the project.** Their authority is the project's settings (autonomy, limits, switches), which managers set. They carry no user's rights. Each launch records who started it: `started_by` is a user for a person's launch or a start of the coordinator, and the coordinator's lane for its own launches.
- **Approvals and requests go to the project's people.** A supervised launch or an `atc_ask` notifies every user with `operate` or more on the project (and admins who opted in). Any of them may answer; the answer records who. Today's "owner" wording becomes "a person on the project" in the brief.
- **Messages from people.** A message a user sends is stored with the user as sender. The recipient's wrapper names the person and says they have `operate` on the project, so the agent treats it as an instruction, as it does the owner's today. A message from someone without `operate` cannot be sent.
- **The local socket.** Today a caller in an interactive shell with no session above it is the owner ([security.md, "Local socket"](../specs/security.md#local-socket)). That becomes the machine's **steward**: the user an admin binds to the machine (`machines.steward_user_id`), by default the owner. The steward at a terminal acts with the steward's grants, toward stopping only for switches, as today. A machine with no steward refuses such a caller. This stays an identity for messages, not a boundary: whoever has a shell on the machine can pass for its steward.
- **Schedules run as their creator.** A run checks the creator's grants at run time. A creator who lost `manage`, or was disabled, pauses the schedule with a notice to the project's managers. So a schedule never keeps a departed person's power.
- **Kill switches.** Anyone with `operate` stops; lifting needs `manage` (a project's pause) or admin (hands-off), in the browser, as today.

## Capabilities and needs

### Capabilities

A capability is a **term**: `key` or `key=value`, lowercase, `^[a-z][a-z0-9_.:-]{0,63}(=[a-z0-9_.+-]{1,64})?$`.

| Source | Examples | Who sets it | Trust |
|---|---|---|---|
| **Detected** by `atcd` | `os=macos`, `os=linux`, `arch=arm64`, `os_version=15.2`, `tool:xcode`, `xcode=16.2`, `tool:docker`, `tool:podman`, `gpu=nvidia`, `provider:claude`, `provider:codex`, `cores=16`, `memory_gib=64` | `atcd`, on session open and with the provider pass (every 10 minutes) | The machine credential; a machine can only describe itself |
| **Declared** by an admin | `label:signing`, `label:ios-device`, `label:vpn-corp`, `label:fast-disk` | An admin on the machine page | The admin's browser session |

**Detection is fixed in `atcd`.** Each probe is a fixed argument vector with a timeout, run with the base environment only, as the provider version check is ([worker-protocol.md](../specs/worker-protocol.md#heartbeat)): `xcodebuild -version`, `docker version --format`, `nvidia-smi --query-gpu=name --format=csv,noheader`, and so on. The console never sends a command to probe with. A new probe is a code change. Detected capabilities travel in the manifest under `capabilities`, behind a new feature name `capabilities`; an older `atcd` reports none, and the console derives `os=`, `arch=` and `provider:` from the manifest fields it already has.

**Declared labels** always carry the `label:` prefix, so a declared label can never pass for a detected fact.

### Needs

A need is a capability term, optionally negated (`!label:shared`). A set of needs matches a machine when every term holds. Needs come from four places, and a launch's needs are their union:

| Place | Set by | Example |
|---|---|---|
| Project `needs` | A manager | An iOS app: `os=macos`, `tool:xcode` |
| Role `needs` | A manager | The project's `ios-builder` role: `label:signing` |
| Launch `needs` | The caller (`atc_launch {needs}`, the launch dialog) | A coordinator launching a Windows-only fix |
| Work item `needs` | The tracker (below) | A GitHub issue labelled `needs:gpu` |

**Work item needs.** The console reads no tracker at launch time ([data-model.md, "Projects"](../specs/data-model.md#projects)). So the tracker readers map labels with a configurable prefix (project setting `needs_label_prefix`, default `needs:`) and task-file front matter (`needs: [os=macos]`) into the work item's `needs`, shown on the Work page. The coordinator passes them in `atc_launch {needs}`; the brief tells it to. A label such as `needs:macos` maps through a small alias table (`macos` → `os=macos`, `linux` → `os=linux`, `windows` → `os=windows`, `gpu` → `gpu`), and any other label becomes `label:<name>`. The project's and role's needs are always added by the console, whatever the coordinator passes.

### Placement and launches

- **Candidates** ([coordinators.md, "Automatic placement"](../specs/coordinators.md#automatic-placement)) gain one filter: the machine meets the launch's needs. Ranking is unchanged.
- **Reserved machines.** An admin marks a machine **reserved**: it takes a placed launch only when the launch's needs name at least one of its capabilities other than `os=`, `arch=` and `provider:`. A reserved Mac takes Xcode work and no Linux-agnostic chore. An explicit machine still wins.
- **No capable machine at all** (no allowed machine has the capabilities, whatever its load): refused `409 needs_unmet`, naming the terms no allowed machine meets. It does not queue: waiting cannot cure it.
- **Capable machines, all busy:** today's `429 limit_reached`, and `queue: true` queues on the best capable machine, as a placed launch queues now.
- **An explicit machine that misses a need:** a coordinator, an approval, a schedule and `atc` are refused `409 needs_unmet`. A person with `operate` launching from the browser gets a dialog that names the missing terms, and may override, as with the machine safeties ([terminal.md, "Owner override"](../specs/terminal.md#owner-override)).
- **`atc_hosts`** lists each machine's capabilities and whether it is reserved, so a coordinator can reason about them.
- **General work anywhere.** A launch with no needs runs on any allowed, unreserved machine, as today.

### Windows

`atcd` needs tmux and a Unix process table, and Windows is a PRD non-goal. Two paths, both backlog: **WSL2** (an `atcd` in WSL reporting `os=linux` plus a detected `host:windows` when `cmd.exe` interop works, so a build can call `msbuild.exe` or `dotnet` on the Windows side; cheap, limited to tools that run through interop), or a **native Windows `atcd`** (ConPTY instead of tmux, a new process table reader; a large port). Recommend a WSL2 spike first (backlog W1).

## Teams (sketch)

One console is one organization. A **team** has a slug, a name and members; a project grant may name a team instead of a user; a user's level on a project is the highest of their own grant and their teams'. Team management is admin-only, with an optional team `maintainer` who adds and removes members. Teams add no right that a user grant cannot give; they save clicks. Build after U4, only when the number of people makes per-user grants tedious (backlog T1). With Tailscale v1.92 or later, team membership could come from tailnet groups through app capabilities (backlog O2).

## Priorities (sketch)

A project gets `priority` (an integer, default 0, set by an admin). It acts in three places, each a setting:

1. **The launch queue** visits entries by priority, then age, instead of age alone; a higher-priority project's entry on a machine goes ahead of a lower one's (setting `queue_by_priority`, default on once priorities exist).
2. **Placement's fair share** may weight a machine's share by the priorities of the projects running there (setting `weighted_fair_share`, default off).
3. **Preemption** (stopping lower-priority workers to make room) is **not** proposed: it kills work in flight, which breaks the principle that people stay in control. A notice to the lower project's managers ("project X is waiting for machine alpha") is the gentler tool.

Backlog P1.

## Other environments (sketch)

Tailscale stays required for now. A quick look at what else could carry identity and reach:

| Need | Tailscale today | Alternatives |
|---|---|---|
| Who the person is | `Tailscale-User-Login` through `tailscale serve` | An OIDC proxy in front of the loopback listener (oauth2-proxy, Pomerium) through the existing `proxy-header` provider; or a new **`jwt-header` provider** that verifies a signed assertion against the issuer's keys (JWKS), audience and expiry: Google Cloud IAP (`x-goog-iap-jwt-assertion`), AWS ALB with OIDC (`x-amzn-oidc-data`), Cloudflare Access (`Cf-Access-Jwt-Assertion`), Azure Entra application proxy or App Service authentication |
| Groups and roles from the identity provider | Tailscale app capabilities (`--accept-app-caps`, v1.92+, header `Tailscale-App-Capabilities`) | The `groups` claim of the verified JWT |
| Daemons reach the console | The tailnet | Any private network: a VPC with an internal load balancer, a WireGuard mesh (Headscale, NetBird), AWS SSM or IAP TCP forwarding. `atcd` only dials out over HTTPS with its Bearer credential, so it needs no change beyond a reachable URL |
| Machine fleets | One join string per machine, by hand | A reusable, scoped join grant (N machines, a name pattern, an expiry) for autoscaling groups and managed instance groups; later, cloud instance identity documents instead of a shared secret |

Recommendation: the `jwt-header` provider (backlog O1) is the single piece that opens Google Cloud, AWS, Azure and Cloudflare at once, and it fits the provider interface that exists. Reusable join grants (backlog O3) come when someone runs a fleet that scales.

## Data model

SQL in the Postgres form, as data-model.md writes it; each migration takes the next free number when built, and none rewrites existing rows except the backfills named.

```sql
CREATE TABLE users (                                  -- U1
  id                TEXT    PRIMARY KEY,              -- ULID
  login             TEXT    NOT NULL,                 -- the access provider's login, as first seen
  display_name      TEXT    NOT NULL DEFAULT '',
  console_role      TEXT    NOT NULL DEFAULT 'member' CHECK (console_role IN ('admin', 'member')),
  is_owner          BOOLEAN NOT NULL DEFAULT false,   -- the break-glass admin from ATC_TOWER_OWNER_LOGIN
  token_digest      TEXT,                             -- personal token; NULL for the owner (ATC_TOWER_OWNER_TOKEN_HASH)
  token_issued_at   BIGINT,
  invited_by        TEXT    REFERENCES users (id),
  created_at BIGINT NOT NULL, updated_at BIGINT NOT NULL, disabled_at BIGINT
);
CREATE UNIQUE INDEX users_login_live ON users (lower(login)) WHERE disabled_at IS NULL;
CREATE UNIQUE INDEX users_one_owner  ON users (is_owner) WHERE is_owner;

CREATE TABLE user_invites (                           -- U3
  id TEXT PRIMARY KEY, secret_digest TEXT NOT NULL,
  login TEXT NOT NULL, console_role TEXT NOT NULL, grants JSONB NOT NULL DEFAULT '[]',
  created_by TEXT NOT NULL REFERENCES users (id),
  created_at BIGINT NOT NULL, expires_at BIGINT NOT NULL, used_at BIGINT, revoked_at BIGINT
);

CREATE TABLE project_grants (                         -- U4
  project_id     TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  principal_kind TEXT NOT NULL CHECK (principal_kind IN ('user', 'team')),
  principal_id   TEXT NOT NULL,
  level          TEXT NOT NULL CHECK (level IN ('view', 'operate', 'manage')),
  granted_by     TEXT NOT NULL REFERENCES users (id),
  created_at BIGINT NOT NULL,
  PRIMARY KEY (project_id, principal_kind, principal_id)
);

-- owner_sessions gains user_id (U1), backfilled with the owner's row; login stays for the header check.
-- events.actor_kind widens to 'user' (U1): actor_id is the user's ID, data.actor_login a snapshot.
-- machines gains steward_user_id (U5, backfilled with the owner), reserved BOOLEAN DEFAULT false (C2).
CREATE TABLE machine_labels (                         -- C2
  machine_id TEXT NOT NULL REFERENCES machines (id) ON DELETE CASCADE,
  label      TEXT NOT NULL,                           -- 'label:...'
  created_by TEXT NOT NULL REFERENCES users (id), created_at BIGINT NOT NULL,
  PRIMARY KEY (machine_id, label)
);
-- projects gains needs TEXT[] DEFAULT '{}', needs_label_prefix TEXT DEFAULT 'needs:' (C3, C4), priority INT DEFAULT 0 (P1).
-- project_roles gains needs TEXT[] DEFAULT '{}' (C3).
-- The stored launch item (launch_spec), approvals and launch_queue carry the launch's needs (C3).
-- schedules gains created_by_user_id (U5), backfilled with the owner.
-- Detected capabilities live in machines.manifest.capabilities (C1): state, not history; no table.
-- Teams (T1): teams (id, slug, name), team_members (team_id, user_id, maintainer BOOLEAN).
```

Existing `owner` events stay as they are and read as the owner's user. No existing column changes meaning.

## API and auth changes

| Route | Who | Does |
|---|---|---|
| `GET /v1/session` | Any user | Adds `user_id`, `console_role` and the caller's grants |
| `GET/POST /v1/users`, `PATCH/DELETE /v1/users/{id}` | Admin | List, change console role or display name, disable. The owner's row refuses every change but its display name |
| `POST /v1/invites`, `GET /v1/invites`, `POST /v1/invites/{id}/revoke` | Admin | Make (secret shown once), list, revoke. `409 single_user` under `local` |
| `GET /invite`, `POST /v1/invites/redeem` | The invited login, no session | Redeem: checks the provider login, returns the personal token once, sets a session |
| `GET/PUT/DELETE /v1/projects/{project}/grants[/{kind}/{id}]` | Manager (view, operate); admin (manage) | A project's grants |
| `PUT /v1/machines/{id}/steward`, `/reserved`, `/labels` | Admin | Steward, reservation, declared labels |
| `POST /v1/launches`, `atc_launch`, `atc launch` | As today | Accept `needs`; answer `409 needs_unmet` |
| `GET /v1/hosts`, `atc_hosts` | As today | Each machine's `capabilities`, `labels`, `reserved` |

`POST /v1/session` takes a personal token as it takes the owner token: the token's digest must be the digest of the user the provider's login names; a mismatch is `401 bad_credential` after the same delay. The comparison checks one digest, the login's, so the cost stays one hash and one constant-time compare.

The worker protocol gains `capabilities` in the manifest and in the heartbeat's provider pass, behind the feature name `capabilities`; nothing else changes for `atcd`.

## UI

- **Top bar:** the signed-in person's name and console role. Pages show only what the caller may see; a project without `operate` shows no Launch, Stop or Message buttons rather than buttons that fail.
- **Settings → People** (admin): users with role, last seen and status; Invite (login, console role, optional project grants); Disable. **Settings → Teams** in T1.
- **Project Settings → Access:** the grants table (person or team, level), Add, Remove; the line "Operate runs commands as the OS user of: alpha, beta"; a warning when a machine is shared with a project that has other people.
- **Project Settings → Needs:** the project's needs as chips, with the machines that meet them now.
- **Machine page → Capabilities:** detected chips (read-only, with when last probed), declared labels (add, remove), Reserved toggle, Steward.
- **Launch dialog:** a Needs field prefilled from the project, role and work item, the matching machines, and the override dialog when the chosen machine misses one.
- **Work page:** each item's needs as chips.
- **Events / audit:** filter by person.

## Audit

Every person's action is an event with `actor_kind` `user`, the user's ID and a login snapshot. New events: `user.invited`, `user.joined`, `user.changed`, `user.disabled`, `invite.revoked`, `grant.changed`, `machine.steward_changed`, `machine.labels_changed`, `machine.reserved_changed`, `launch.needs_overridden` (who, which terms, which machine). Sign-in and sign-out log lines name the login, as the owner's do. A launch, approval, answer, message and switch records its person. Users are never deleted, so every reference resolves.

## Migration from a single owner

1. **The release with U1 installs.** At start, when `users` is empty, the console creates the owner's row from `ATC_TOWER_OWNER_LOGIN` (under `local`, the OS user as today), admin and `is_owner`, backfills `owner_sessions.user_id`, and writes `user.joined` with actor `system`. Existing sessions stay signed in.
2. **Nothing else changes.** One user is an admin, and an admin can do everything, so every page and route behaves as today. The People page shows one person.
3. **The owner decides** to invite someone. U0's check runs first: while a machine whose `atcd` shares the console's host and OS user is enabled for workers, the Invite button explains the risk and stays off, unless the admin turns on `allow_members_on_console_machine`.
4. **Projects start private to admins.** No grant is created by the migration; the owner grants each project deliberately.
5. **Downgrade.** An older release ignores the new tables and columns; the owner token still works. Events with `actor_kind` `user` would fail an older release's CHECK only on write, and older releases never write them.

`local` installs never leave step 2.

## Security review

| Choice | Threat | Answer |
|---|---|---|
| Identity from the tailnet header | A process on the console machine forges the header to loopback | The personal token is also required; U0 keeps members' agents off the console machine |
| Personal token | Theft from a password manager or a screen | Bound to the login: useless from another tailnet identity; replaced by a new invite; stored as digest only; never logged |
| Invites | A leaked invite link | One-time, 24 hours, bound to the invited login, revocable, digest only |
| Break-glass owner | Admins lock each other out, or an admin account is compromised | The owner row cannot be changed from the UI; the owner token is outside the database |
| `operate` | A member runs commands as a machine's OS user | Stated in the UI; only admins choose the machines; shared machines warned about |
| Machine credentials reachable from a project | A member's agent reads another project's tokens on a shared machine | Partition machines; the Access page names the overlap. The console cannot do better without OS-user isolation, a PRD non-goal |
| Filtered reads | A forgotten route or event leaks another project | One authorization point; a route inventory test; undeclared routes and unresolved events are admin-only |
| Long-lived streams | A member keeps watching after losing access | Streams recheck grants every 30 seconds and end |
| Local socket steward | An agent passes for the steward at a terminal | Unchanged from today: an identity for messages, toward stopping only for switches; grants, users, needs at project level and labels have no socket route |
| Schedules | A departed person's schedule keeps running | Runs check the creator's grants and pause |
| Detected capabilities | A compromised `atcd` claims a Mac to attract Mac work | It can only describe its own machine, which it already controls; it gains only work the admin allowed on it |
| Declared labels | An agent labels a machine to steer work | Labels change only through an admin's browser session; `label:` prefix keeps them apart from facts |
| Probes | The console runs arbitrary commands to "detect" | Probes are fixed argument vectors in `atcd`, with a timeout and the base environment |
| Work item needs from labels | Anyone who can label an issue steers where it runs | Needs only narrow the candidates within the project's allowed machines; they cannot widen them |
| Subscriptions | One person's work spends another's provider plan | Admins choose each project's machines, and so their logins; the provider's terms on shared seats are the admin's to respect |
| Notifications | A push reveals another project's request | Pushes go per user, filtered by grants (U6) |

## Slices

Each slice is one pull request with its spec change, its tests and a task record. U0 to U2 change no behaviour for a single owner.

| Slice | Changes | Specs |
|---|---|---|
| **U0. Console isolation check** | Detect a machine whose `atcd` runs on the console's host as the console's OS user; the setting `allow_members_on_console_machine` (default off); docs for a dedicated console OS user | security.md ("Trust model"), deployment.md |
| **U1. Users and actors** | `users`, the owner's row at start, `owner_sessions.user_id`, `actor_kind` `user`, `GET /v1/session` fields | data-model.md, security.md, console-api.md |
| **U2. Authorization point** | `internal/console/authz`, every route's declared action, the route inventory test, admin-only by default. Everyone is still an admin | security.md, console-api.md ("Rules of every route") |
| **U3. Invites and members** | Invites, redemption, personal tokens, the member console role, People page, disable, `409 single_user` under `local`; PRD users and non-goals revised | PRD.md, security.md, console-api.md, data-model.md |
| **U4. Project grants and filtered reads** | `project_grants`, the Access page, filtered lists, event stream and live feed, stream rechecks, Files and attach by level | data-model.md, console-api.md, security.md |
| **U5. Members act** | Launch, stop, message, approvals, requests and switches by level; `started_by`; the steward at the local socket; schedules as their creator; message wrapper naming the person | coordinators.md, messaging.md, owner-requests.md, schedules.md, security.md ("Local socket") |
| **U6. Per-user notifications** | Push subscriptions and preferences per user, routing by grant | notifications.md |
| **C1. Detected capabilities** | `atcd` probes, manifest `capabilities` and the feature name, the machine page's chips, `atc_hosts` | worker-protocol.md, data-model.md |
| **C2. Declared labels and reserved machines** | `machine_labels`, `machines.reserved`, the machine page | data-model.md, console-api.md |
| **C3. Needs and placement** | Project and role `needs`, `atc_launch {needs}`, the placement filter, `409 needs_unmet`, queue semantics, the override dialog, the brief | coordinators.md, roles.md, terminal.md, console-api.md |
| **C4. Work item needs** | Label prefix and aliases, task-file front matter, the Work page's chips, the coordinator passing them | work.md, coordinators.md ("The brief") |

C1 and C2 can ship before or in parallel with U3 to U6: capabilities help a single owner today.

**Backlog stubs** (sketched here, to be proposed or specified when wanted):

| Stub | What |
|---|---|
| **T1. Teams** | `teams`, `team_members`, team grants, Settings → Teams |
| **P1. Priorities** | `projects.priority`, queue by priority, optional weighted fair share, waiting notices; no preemption |
| **O1. `jwt-header` access provider** | Verify IAP, ALB, Cloudflare Access and Entra assertions: JWKS, issuer, audience, expiry, login claim, groups claim |
| **O2. Tailscale app capabilities** | Spike: `tailscale serve --accept-app-caps`, read `Tailscale-App-Capabilities` to map tailnet groups to console roles and teams |
| **O3. Fleet enrolment** | Reusable, scoped join grants; later cloud instance identity |
| **A1. Passkeys** | WebAuthn as a second factor or a replacement for personal tokens |
| **W1. Windows spike** | `atcd` under WSL2 with `host:windows` interop detection; assess a native port |

## Decisions for the owner

1. **Who creates projects?** *Recommended:* admins only; they grant `manage` to a member who runs it. Creating a project means choosing machines, which is an admin's right.
2. **Personal token for members, or the tailnet identity alone?** *Recommended:* the personal token. Agents on the console machine can forge the header; the token is what they cannot.
3. **Block members while agents run on the console machine?** *Recommended:* yes, by default, with `allow_members_on_console_machine` for an admin who accepts the risk, and docs for a dedicated console OS user.
4. **May a manager grant access?** *Recommended:* managers grant `view` and `operate` in their project; only admins grant `manage`, because `manage` sets what the project's agents may do on machines.
5. **May members open machine terminals or sign providers in?** *Recommended:* no, admins only, in this proposal. A per-machine shell grant can come later if wanted.
6. **Who sees observed sessions?** *Recommended:* a session that resolves to a project is visible at `view` there; one that resolves to none is admin-only.
7. **Files view at `view` or `operate`?** *Recommended:* `operate`: it reads any file of the checkouts, which is more than a transcript shows.
8. **A person overrides a missing need on an explicit machine?** *Recommended:* yes, from the browser with a dialog and an event, as with the machine safeties; coordinators, approvals, schedules and `atc` never.
9. **Work item needs from a label prefix?** *Recommended:* yes, `needs:` by default, configurable per project, with a small alias table for OS names.
10. **Reserved machines by admin choice, not automatic scarcity rules?** *Recommended:* yes. An explicit flag is predictable; an automatic rule that keeps "scarce" machines free would move work in ways nobody set.
11. **Revise the PRD?** *Recommended:* yes, in U3: the users table gains admins and members, and "multiple human users" leaves the non-goals; "running agents as separate Unix accounts" stays a non-goal, and the PRD says plainly what that means for a shared machine.
12. **Build order.** *Recommended:* C1 and C2 first (useful to a single owner now, no security change), then U0 to U4, then U5, U6, C3 and C4; teams and priorities only after U4 has run with real people.
