# Proposal 0015: users, teams, permissions and machine capabilities

- **Status:** proposed, revision 2. Design only: nothing is built until the owner schedules it
- **Date:** 2027-01-01
- **Builds on:** the access providers and sign-in ([security.md, "Access to the console"](../specs/security.md#access-to-the-console), ["Sign-in and sessions"](../specs/security.md#sign-in-and-sessions)), the trust model and the local socket ([security.md, "Trust model"](../specs/security.md#trust-model), ["Local socket"](../specs/security.md#local-socket)), proposal [0009](./0009-session-isolation.md) (the console's secrets and its own system user), projects, machines and settings ([data-model.md](../specs/data-model.md)), limits, automatic placement and the launch queue ([coordinators.md](../specs/coordinators.md#limits)), project roles ([roles.md](../specs/roles.md)), the events log ([data-model.md, "Events"](../specs/data-model.md#events))
- **Affects:** [PRD.md](../PRD.md) (users, non-goals, R23 to R25, R34), [security.md](../specs/security.md), [data-model.md](../specs/data-model.md), [console-api.md](../specs/console-api.md), [coordinators.md](../specs/coordinators.md), [roles.md](../specs/roles.md), [worker-protocol.md](../specs/worker-protocol.md), [messaging.md](../specs/messaging.md), [owner-requests.md](../specs/owner-requests.md), [schedules.md](../specs/schedules.md), [notifications.md](../specs/notifications.md), [work.md](../specs/work.md), [files.md](../specs/files.md), [terminal.md](../specs/terminal.md), [deployment.md](../specs/deployment.md)
- **Depends on:** nothing unbuilt. It does not depend on proposal 0014.

**Recommendation in one paragraph.** Let one console serve an organization of people in **teams**, without weakening what protects it today. People are **users**, identified by the tailnet login and proven by a **personal token** each redeems from a one-time invite; the sign-in layer is pluggable, so SSO and OIDC come later without touching rights. Rights are a **catalogue of named permissions**, each mapped to the routes, actions and pages it covers, so no route is left undecided. Permissions are bundled into **roles**: six predefined, read-only roles (viewer, approver, operator, project manager, team admin, super admin) and **custom roles** that super admins compose. A role is granted at a **scope**: the whole console, a team, or a project. **Super admins** run the console; **team admins** run their team: they add people, set their roles within the team, create the team's projects on the team's machines, and sign the team's providers in. Teams and individuals are assigned to projects; a team member's rights on a project are what their team role allows *and* what the team's assignment allows. The central security fact shapes every rule: **launching an agent is a shell on its machine as that machine's OS user**. So the real boundary is the OS user, not the project, and because the owner's agents run on the console machine, the console must stop sharing an OS user with them: it runs as its own system user `atc`, listens where only `tailscaled` can reach it, and keeps its database and secrets out of every agent's reach (slice U0). Each team that is not the owner's own trust domain gets its own OS user and `atcd` on shared machines, with its own provider login or API key. Machine **capabilities** (C1 to C4) stay as drafted. Build it in fourteen slices; a single-owner install changes in nothing.

## Contents

| Part | What it settles |
|---|---|
| [Owner decisions so far](#owner-decisions-so-far) | What the owner's answers changed |
| [Principles](#principles) | The rules every choice follows |
| [The central fact](#the-central-fact-a-launch-is-a-shell) | Why the OS user is the boundary |
| [Concepts](#concepts) | Users, teams, permissions, roles, grants, scopes, pools, capabilities |
| [Sign-in](#sign-in) | Identity, personal tokens, invites, the break-glass owner, the pluggable layer |
| [Permission catalogue](#permission-catalogue) | Every permission, what it allows, the routes it covers |
| [Roles](#roles) | Predefined roles, custom roles |
| [Grants and how they combine](#grants-and-how-they-combine) | Scopes, team assignments, no escalation |
| [Enforcement](#enforcement) | One authorization point, the route inventory test, filtered reads |
| [Agents act for projects, not people](#agents-act-for-projects-not-people) | Coordinators, the daemon, the local socket, schedules |
| [Security with agents on the console machine](#security-with-agents-on-the-console-machine) | Isolation options, provider logins vs API keys, the recommended defaults |
| [Capabilities and needs](#capabilities-and-needs) | Unchanged from revision 1 |
| [Management pages](#management-pages) | Users, Teams, Roles, project Access, on desk and phone |
| [Data model](#data-model), [API](#api) | The shape of the build |
| [Audit](#audit), [Migration](#migration-from-a-single-owner), [Security review](#security-review) | Records, the upgrade path, threats |
| [Slices](#slices) | Build order and backlog stubs |
| [Open questions](#open-questions) | Each with a recommended answer |

## Owner decisions so far

| Question (revision 1) | Owner's answer | What it changed here |
|---|---|---|
| Q1. Who creates projects? | Super admins and team admins | Two admin levels; **teams are core**, not backlog; a full permission catalogue; predefined and custom roles. The access levels `view`, `operate` and `manage` become predefined roles; Q4, Q5 and Q7 become the defaults of those roles |
| Users, teams and roles in the console | Managed from pages of the console | [Management pages](#management-pages) and their [API](#api) |
| Q2. Personal token or tailnet identity alone? | Tailscale login plus a personal token from a one-time invite, for now | [Sign-in](#sign-in); SSO/OIDC is backlog S1, and the sign-in layer is pluggable |
| Q3. Members while agents run on the console machine? | It must work securely on one machine | "Block members" is dropped as the answer. [Security with agents on the console machine](#security-with-agents-on-the-console-machine); U0 becomes the isolation slice |
| Provider sign-in and API keys | Weigh subscription logins per OS user against API keys | [Provider logins and API keys](#provider-logins-and-api-keys) |

Revision 1's Q4 (managers grant access), Q5 (terminals and provider sign-in for admins only) and Q7 (Files at `operate`) are now the contents of the predefined roles below.

## Principles

1. **The user is always in control.** Every automatic behaviour is a setting with a stated default.
2. **No breaking change for a single-owner install.** An install that invites nobody behaves exactly as today: the same environment variables, sign-in and pages.
3. **Fail closed.** A route, event or stream that has not declared its permission is super-admin-only. A new feature cannot leak by forgetting.
4. **Say what a permission really grants.** Where a permission is a shell on a machine, the catalogue, the role picker and the grant dialog say so and name the machines.
5. **Nothing an agent can reach creates or widens a person's rights.** Users, teams, roles, grants, pools, labels and needs at project level change only through a person's browser session.
6. **No escalation.** Nobody grants a permission they do not hold at that scope.
7. **Audit everything a person does,** under their own identity, surviving their removal.

## The central fact: a launch is a shell

Every session runs as the OS user of its machine, with that user's SSH keys, Git credentials, cloud credentials and provider logins ([security.md, "Trust model"](../specs/security.md#trust-model)). Whoever can launch an agent, type into its pane or approve its requests can, through it, run any command as that user. So:

- **Launch rights on a machine are shell rights on it** as its OS user, including every checkout, token and login that user holds.
- **Project boundaries are real only when OS users are separated.** Two projects whose agents run as one OS user share one trust domain. The console can hide B from a member of A; it cannot stop A's agents from reading B's files as the same user, or from using that machine's `atcd` credential and socket.
- **The console machine is special.** Today the console, its database, its secrets file and the owner's agents share one OS user. An agent there can read the database, and under `tailscale` access can send any `Tailscale-User-Login` header to the loopback listener. With several people, such an agent could make its launcher a super admin.

| Fact | Answer |
|---|---|
| Launch = shell | Machine-level permissions (which machines a project may use, permission modes, terminals, provider sign-in) are separate permissions, held by super admins and, on their team's machines, by team admins. The grant dialog names the machines a role reaches |
| Shared OS user = shared trust | **Machine pools:** a super admin assigns machines to teams; a team's projects run only on its pool. On a shared host, each trust domain has its own OS user and `atcd`, enrolled as its own machine (slice U8) |
| Console machine | Slice U0: the console runs as its own system user `atc` and listens only where `tailscaled` can reach it; agents never run as `atc` |

## Concepts

| Concept | What it is |
|---|---|
| **User** | A person who signs in. Identified by an identity provider's login, proven by a personal token |
| **Team** | A named group of users inside the one organization a console serves. Each member holds one **team role** |
| **Permission** | One named right, for example `approval.answer`: what it allows and which routes it covers ([catalogue](#permission-catalogue)) |
| **Role** | A named set of permissions: predefined (read-only) or custom |
| **Scope** | Where a grant applies: `console`, `team:<id>` or `project:<id>` |
| **Grant** | (principal, role, scope). The principal is a user, or a team assigned to a project |
| **Super admin** | A user granted the `super-admin` role at console scope. The owner is the first and the break-glass one |
| **Team admin** | A member whose team role is `team-admin` |
| **Machine pool** | The machines a super admin assigns to a team. A team's projects may use only its pool |
| **Capability**, **need**, **reserved machine** | As in revision 1 ([Capabilities and needs](#capabilities-and-needs)) |

"Role" already means a project role (planner, reviewer) in [roles.md](../specs/roles.md). In the specs and the UI, people's roles are always **access roles** ("Access role: operator"); project roles stay "roles". The API keeps them apart by path (`/v1/access-roles`, `/v1/projects/{project}/roles`).

## Sign-in

### Identity, and a pluggable layer

Sign-in has two steps, each behind an interface, so that adding a provider touches neither users nor permissions:

1. **An identity provider** says who is calling: `{provider, subject, login, groups}`. Today: `tailscale` (the single `Tailscale-User-Login` header, from `tailscaled` only, see U0) and `proxy-header`. Later: `oidc` (backlog S1) and `jwt-header` (backlog O1).
2. **A credential** proves it is that person: today the **personal token**; later a passkey (backlog A1), or nothing extra for an OIDC provider whose identity provider already enforces MFA, if the owner chooses.

An identity maps to a user through `user_identities (provider, subject)`. A user may have several identities (their tailnet login and, later, their OIDC subject), all leading to the same grants. An identity with no live user is refused `403 forbidden` on every browser route.

| Provider | Multi-user |
|---|---|
| `tailscale` | Yes |
| `proxy-header` | Yes |
| `local` | **No.** Loopback cannot tell people apart; invites are refused `409 single_user` |

### Personal tokens and invites

A super admin, or a team admin for their team, invites a login (`alice@example.com`) with a team and team role, or with grants. The console makes a one-time invite secret (valid 24 hours, digest stored) and shows a link once: `https://console.example.ts.net/invite#<secret>`. The inviter passes it on out of band. Alice opens it from her own tailnet device; the console checks that her provider login equals the invited login, then generates her personal token (64 hex characters, as the owner's) and shows it to her once. Only its SHA-256 is stored.

- The inviter never sees Alice's token, so every action under Alice's name is hers.
- Alice can rotate her own token while signed in (`POST /v1/me/token`); a lost token is replaced by a new invite.
- `POST /v1/session` checks one digest, the login's: one hash and one constant-time compare, with today's growing delay on failure.
- A session requires, on every request, that its login equal the identity provider's login, so a stolen cookie or token is useless from another identity.

### The owner and break-glass

`ATC_TOWER_OWNER_LOGIN` and `ATC_TOWER_OWNER_TOKEN_HASH` keep working unchanged. The owner's user is created from them at the first start of the release (U1), holds `super-admin` at console scope, cannot be disabled, demoted or deleted from the UI, and keeps signing in with the owner token. If every other super admin is lost or compromised, the owner token is the way back in.

### Disabling a user

Disabling sets `disabled_at`, deletes the user's sessions and ends every stream and socket they opened, through the existing sign-out path. Their schedules pause. Their events keep their name. Users are never deleted, so audit references never dangle. The last super admin other than the owner can be disabled; the owner cannot.

## Permission catalogue

Each permission has a name, the scopes it can be granted at, what it allows, and the routes it covers. The catalogue lives in code (`internal/console/authz/catalogue.go`), is served by `GET /v1/permissions` for the role picker, and is checked against the route table by the inventory test ([Enforcement](#enforcement)). The routes are those of [console-api.md](../specs/console-api.md) and the specs it points to, route by route.

**Scopes.** `C` console, `T` team (for team permissions: that team; for machine permissions: the team's pool; for project permissions: the team's projects), `P` one project. ⚠ marks a permission that is a shell as the OS user of the machines it reaches.

### Self-service (every signed-in user, no grant)

| What | Routes |
|---|---|
| Sign in and out, see who I am and what I may do | `GET /sign-in`, `POST/GET/DELETE /v1/session`, `POST /sign-out`, `GET /`, `GET /v1/me`, `POST /v1/me/token`, `PATCH /v1/me` (display name) |
| Read the console's runtime settings (nothing in them is secret) and the catalogue | `GET /v1/settings`, `GET /v1/permissions`, `GET /v1/access-roles` |
| My browser notification devices and my own notification rules | `POST /v1/notifications/devices/prepare`, `POST/DELETE /v1/notifications/devices[/{id}]`, `GET /v1/notifications` (mine), `PUT /v1/notifications/rules/{scope}` for my rules (U9) |
| Static assets and health | `GET /healthz`, `GET /ui/...`, `GET /usage` page shell (its data routes are checked) |
| Redeem an invite (no session) | `GET /invite`, `POST /v1/invites/redeem` |

### Project permissions (grantable at C, T, P)

| Permission | Allows | Routes |
|---|---|---|
| `project.view` | See the project, its repositories, folders, roles, brief, sessions list and detail, launch queue, approvals and requests lists, schedules, work items, events, usage and stats of the project; refresh the work view | `GET /v1/projects[/{project}]` (filtered), `GET .../repositories[/{r}]`, `GET .../folders[/{f}]`, `GET .../roles[/{role}]`, `GET .../brief`, `GET .../repositories/{r}/checkouts/{m}/clone`, `GET /v1/sessions[/{lane}]` (filtered), `GET /v1/launch-queue` (filtered), `GET /v1/approvals[/{id}]`, `GET /v1/requests[/{id}]`, `GET /v1/schedules[/{s}][/runs]`, `GET .../work/stream`, `GET .../work/items/{item}`, `GET /v1/work/summaries`, `POST .../work/refresh`, `POST /v1/work/summaries/refresh`, `GET /v1/events[/stream]` (filtered), `GET /v1/stats/projects/{project}`, `GET /v1/usage/*` (filtered to the project), `GET /v1/hosts` (the project's machines), `GET /v1/hands-off` |
| `session.watch` | Watch panes read-only: the pane view, scrollback, a read-only attach | `GET /v1/panes/{lane}`, `GET /v1/panes/{lane}/scrollback`, `GET /v1/sessions/{lane}/attach?read_only=1` |
| `message.read` | Read messages to and from the project's sessions and people, threads, the inbox (filtered), attachments, the directory of the project's sessions | `GET /v1/inbox`, `GET /v1/threads[/{id}]`, `GET /v1/messages/{id}`, `GET /v1/sessions/{lane}/messages`, `GET /v1/broadcasts[/{id}]` (filtered), `GET /v1/attachments/{id}`, `GET /v1/directory` (filtered), `POST /v1/inbox/read`, `POST /v1/inbox/mark` (my read state) |
| `files.view` | Browse and download the files of the project's roots and worktrees, and message attachments as artifacts | `GET /v1/projects/{project}/files/{machines,roots,list,raw,artifact}`, `GET /v1/files/resolve`, `GET /v1/attachments/{id}/artifact` |
| `approval.answer` | Approve or deny the project's supervised launches, with a note to the agent | `POST /v1/approvals/{id}/approve`, `POST /v1/approvals/{id}/deny`, `POST /v1/notifications/attention/approval/{id}` |
| `request.answer` | Answer the project's agent questions (`atc_ask`) | `POST /v1/requests/{id}/answer`, `POST /v1/notifications/attention/request/{id}` |
| `project.pause` | Pause the project and stop its workers (stopping is cheap and safe) | `POST /v1/projects/{project}/pause`, `POST /v1/projects/{project}/stop-workers` |
| `session.message` | Send messages to the project's sessions and coordinator, reply in the inbox, upload attachments, `project:` broadcasts | `POST /v1/messages`, `POST /v1/inbox/reply`, `POST /v1/attachments`, `POST /v1/broadcasts/preview`, `POST /v1/broadcasts` (project targets) |
| `session.launch` ⚠ | Start, relaunch and resume sessions, start role sessions and the coordinator, queue launches and drop queued ones, override a missing need from the browser (C3) | `POST /v1/launches`, `POST /v1/sessions/{lane}/relaunch`, `POST /v1/sessions/{lane}/resume-here`, `POST /v1/projects/{project}/coordinator`, `POST .../roles/{role}/start`, `PUT .../roles/{role}/session`, `DELETE /v1/launch-queue/{id}` |
| `session.stop` | Stop a session (graceful or kill), stop a role's session | `POST /v1/sessions/{lane}/stop`, `DELETE .../roles/{role}/session` |
| `session.input` ⚠ | Type into panes, a read-write attach, put files on the session's machine | `POST /v1/panes/{lane}/input`, `POST /v1/panes/{lane}/clear`, `GET /v1/sessions/{lane}/attach` (read-write), `POST /v1/sessions/{lane}/files`, `GET /v1/file-deliveries/{id}` |
| `session.manage` | Rename sessions, remove an ended session's worktree, adopt or release the coordinator | `POST /v1/sessions/{lane}/rename`, `POST /v1/sessions/{lane}/worktree/remove`, `PUT/DELETE /v1/projects/{project}/coordinator` |
| `project.resume` | Resume a paused project | `POST /v1/projects/{project}/resume` |
| `project.settings.manage` | Change the project's settings other than execution: name, autonomy, limits (up to the console's ceilings), tracker, memory, brief template, review policy, needs; repositories (not checkout paths), folders (not machine paths), project roles, workstreams | `PATCH /v1/projects/{project}` (those fields), `POST/PATCH/DELETE .../repositories[/{r}]`, `POST/PATCH/DELETE .../folders[/{f}]`, `POST .../folders/{f}/check`, `POST/PATCH/DELETE .../roles[/{role}]`, `POST/DELETE .../streams[/{s}]`, `POST .../stream-skip`, `POST .../work/test` |
| `schedule.manage` | Create, change, pause, run now and delete the project's schedules. A run also needs its creator to hold the permission of its action | `POST /v1/schedules`, `POST /v1/schedules/preview`, `PATCH/DELETE /v1/schedules/{s}`, `POST /v1/schedules/{s}/pause`, `POST /v1/schedules/{s}/run` |
| `project.access.manage` | Grant and revoke access roles on the project to users and teams, within no-escalation | `GET/PUT/DELETE /v1/projects/{project}/access[/...]` |
| `project.execution.manage` ⚠ | Choose where and how the project's agents run: allowed machines (within the pool), permission modes, `trust_own_worktrees`, checkout paths per machine, folder paths per machine, Clone here | `PATCH /v1/projects/{project}` (`allowed_machines`, permission modes, `trust_own_worktrees`, `checkout_path`), `PATCH .../repositories/{r}` (`checkout_path`), `PUT/DELETE .../repositories/{r}/checkouts/{m}`, `POST .../checkouts/{m}/clone`, `PUT/DELETE .../folders/{f}/paths/{m}` |
| `project.delete` | Archive the project | `DELETE /v1/projects/{project}` |

### Team permissions (grantable at C, T)

| Permission | Allows | Routes |
|---|---|---|
| `team.view` | See the team, its members, its projects and its pool (every member has it) | `GET /v1/teams[/{team}]` (filtered), `GET /v1/teams/{team}/members` |
| `team.members.manage` | Invite people into the team, add existing users, set their team role, remove them, within no-escalation | `POST /v1/invites` (into the team), `GET /v1/invites` (the team's), `POST /v1/invites/{id}/revoke`, `PUT/DELETE /v1/teams/{team}/members/{user}`, `GET /v1/users?team=` |
| `team.projects.create` | Create projects owned by the team, on the team's pool | `POST /v1/projects` with `team` |

### Machine permissions (grantable at C, or T for the team's pool)

| Permission | Allows | Routes |
|---|---|---|
| `machine.view` | See machines, their health, checkouts, providers, stats and terminals list | `GET /v1/machines[/{id}]`, `GET /v1/stats/machines/{id}[/resources]`, `GET /v1/terminals[/{id}]` (metadata) |
| `machine.terminal` ⚠ | Open, use and close machine terminals | `POST /v1/machines/{id}/terminals`, `GET /v1/terminals/{id}/attach`, `GET /v1/terminals/{id}/pane[/scrollback]`, `POST /v1/terminals/{id}/pane/input`, `POST /v1/terminals/{id}/files`, `POST /v1/terminals/{id}/close` |
| `provider.sign_in` ⚠ | See the machine's provider accounts, refresh them, sign a provider in or out | `GET /v1/machines/{id}/subscriptions`, `POST .../subscriptions/refresh`, `POST .../logins`, `GET .../logins/{l}`, `POST .../logins/{l}/code`, `POST .../logins/{l}/cancel` |
| `machine.configure` | Worker cap, allow workers, declared labels, reserved, steward | `PUT /v1/machines/{id}/worker-cap`, `POST /v1/machines/{id}/allow-workers`, `PUT /v1/machines/{id}/labels`, `/reserved`, `/steward` |

### Console permissions (grantable at C only)

| Permission | Allows | Routes |
|---|---|---|
| `console.users.manage` | Invite anyone, disable and enable users, change display names | `GET /v1/users[/{id}]`, `PATCH /v1/users/{id}`, `POST /v1/users/{id}/disable`, `/enable`, `POST/GET /v1/invites`, `POST /v1/invites/{id}/revoke` |
| `console.teams.manage` | Create, rename and delete teams, set any member's team role, assign machines to pools | `POST /v1/teams`, `PATCH/DELETE /v1/teams/{team}`, `PUT/DELETE /v1/teams/{team}/machines/{m}` |
| `console.roles.manage` | Create, change and delete custom roles | `POST /v1/access-roles`, `PATCH/DELETE /v1/access-roles/{role}` |
| `console.grants.manage` | Grant and revoke roles at console scope | `GET/PUT/DELETE /v1/grants` (console scope) |
| `console.projects.create` | Create projects on any machines, owned by any team or none | `POST /v1/projects` |
| `console.settings.manage` | Change runtime settings | `PATCH /v1/settings` |
| `console.hands_off` | Turn the global hands-off switch on and off | `POST /v1/hands-off` |
| `console.broadcast` | Broadcast to every session (`all` targets) | `POST /v1/broadcasts` (all targets) |
| `console.notifications.manage` | Notification destinations, global and unprojected rules, the key, reset, the delivery log | `POST/PUT/DELETE /v1/notifications/destinations[/{id}]`, `POST .../destinations/{id}/test`, `PUT /v1/notifications/rules/{global,unprojected}`, `POST /v1/notifications/rotate-key`, `POST /v1/notifications/reset`, `GET /v1/notifications/log` |
| `console.usage.view` | Fleet usage and subscription views across all projects | `GET /v1/usage/fleet`, `GET /v1/usage/subscriptions`, `GET /v1/usage/windows[/history]`, unfiltered `GET /v1/usage/*` |
| `console.usage.manage` | Create, change, merge and assign subscriptions | `POST /v1/usage/subscriptions`, `PATCH .../{id}`, `POST .../{id}/merge`, `PUT .../assignment` |
| `console.enrol` | Make and revoke join tokens, revoke machines | `POST/GET /v1/join-tokens`, `POST /v1/join-tokens/{id}/revoke`, `POST /v1/machines/{id}/revoke` |
| `console.audit.view` | The whole events log, unfiltered, with the person filter | `GET /v1/events` (unfiltered), `GET /v1/events/stream` (unfiltered) |

### Not person permissions

- **Daemon routes** (`/v1/machines/{id}/heartbeat`, `/watch`, `/desired`, `/sessions`, `/events`, `/launches`, `/relaunches`, `/stops`, `/switches`, `/commands`, `/screen`, `/answers`, `/messages`, `/requests`, `/progress`, `/project`, `/hosts`, `/directory`, `/schedules`, `/attachments`, `/relays`, `/usage/daily`, `/v1/machines/register`) authenticate with the machine credential and act for the calling lane's project ([Agents act for projects](#agents-act-for-projects-not-people)).
- **The local socket** (`atc`, `atc mcp`) speaks for a lane, or for the machine's steward at an interactive terminal.
- **The demo routes** (`/story`, `/actor/*`) exist only in the demo build, which has no users.

Two rules the inventory test also checks: every browser route has an entry above (self-service counts), and a route split by field or target (`PATCH /v1/projects/{project}`, `POST /v1/broadcasts`, `POST /v1/projects`, the filtered and unfiltered reads) declares the permission of each field or target, and every ⚠ permission's routes are reachable only through a browser session.

## Roles

### Predefined roles (read-only)

Each role contains the one above it, except `team-admin`, which adds team and pool permissions, and `super-admin`, which holds all.

| Role | Adds | Who it is for | Grantable at |
|---|---|---|---|
| **viewer** | `project.view`, `session.watch`, `message.read` | Stakeholders who follow progress | C, T, P |
| **approver** | `files.view`, `approval.answer`, `request.answer`, `project.pause` | Someone on call for the agents: answers their questions and launch approvals, can read the code to judge, can always stop | C, T, P |
| **operator** ⚠ | `session.message`, `session.launch`, `session.stop`, `session.input`, `session.manage` | Someone who works with the agents hands-on. **A shell on the project's machines** | C, T, P |
| **project-manager** ⚠ | `project.resume`, `project.settings.manage`, `schedule.manage`, `project.access.manage` | Runs one project: its settings, schedules and who works on it | C, T, P |
| **team-admin** ⚠ | `project.execution.manage`, `project.delete`, `team.view`, `team.members.manage`, `team.projects.create`, and on the team's pool `machine.view`, `machine.terminal`, `provider.sign_in` | Runs a team: its people, its projects, its machines' logins | T (or C: every team) |
| **super-admin** ⚠ | Every permission | Runs the console | C |

**Why these six.** They follow the real steps of trust: seeing (viewer), deciding on what agents ask (approver), commanding agents and so holding a shell (operator), shaping a project (project manager), owning a team's people and machines (team admin), owning the console (super admin). The boundary between approver and operator is the ⚠ line: approving a launch the coordinator asked for, with its stated prompt, is a judgement; launching or typing is a shell. `files.view` starts at approver, not viewer, because a file browser shows more than a transcript (revision 1's Q7). Terminals and provider sign-in sit with team admins and super admins, on their pool only (revision 1's Q5). A project manager grants roles up to their own (revision 1's Q4) but cannot change where the project runs: that is `project.execution.manage`, a team admin's.

### Custom roles

A user with `console.roles.manage` composes a custom role: a slug, a name, a description and a set of permissions picked from the catalogue. Examples: **auditor** (at console scope: `project.view`, `message.read`, `console.usage.view`, `console.audit.view`, `machine.view`), **release-operator** (operator without `session.input`), **triage** (viewer plus `request.answer` and `project.pause`).

- A role's grantable scopes follow from its permissions: a role with any console permission is grantable only at console scope; with a team or machine permission, at console or team scope.
- Changing a custom role changes every grant of it at once, writes `access_role.changed` with the before and after sets, and rechecks open streams.
- Deleting a role in use is refused `409 role_in_use`, listing where it is granted.
- Predefined roles cannot be changed or deleted. A super admin who wants a variant copies one ("Duplicate") and edits the copy.

## Grants and how they combine

| Grant | Principal | Made by | Applies |
|---|---|---|---|
| **Console grant** | A user | `console.grants.manage` | The role's permissions everywhere they apply |
| **Team membership** | A user, with one team role | `team.members.manage` on the team | The role's team and machine permissions on the team and its pool; its project permissions on the team's projects, **capped by each assignment** (below) |
| **Project grant** | A user | `project.access.manage` on the project | The role's project permissions on the project |
| **Team assignment** | A team, on a project | `project.access.manage` on the project | A cap: the most the team's members may do on the project |

**A user's permissions on a project** are the union of:

1. their console grants' project permissions;
2. their direct project grants on it;
3. for each team they belong to that is assigned to the project: **their team role ∩ the assignment's role**.

A worked example. Team `mobile` is assigned to project `ios-app` as `operator`. Its team admin makes Bob an `approver` in the team. Bob on `ios-app`: approver ∩ operator = approver. The team admin on `ios-app`: team-admin ∩ operator = operator. Project `web` gives Bob a direct `viewer` grant: Bob sees `web` too. Permissions only add; there is no deny.

**Why the cap.** It keeps both decisions real: the project's managers decide how much a team gets on their project, and the team admin decides who in the team gets how much of it. Without the cap, a team admin could raise any member to team-admin and so to the team's full reach on every project the team touches.

**Owned projects.** A project created by a team admin is owned by that team: `projects.owner_team_id`, with a team assignment of `team-admin`, which a super admin may lower. A project created by a super admin has no owner team unless one is named.

**Pools.** `project.execution.manage` can set a project's `allowed_machines` only to machines in the owner team's pool (any machine for a super admin). A machine may be in several pools; the pool view says which teams share it, and that they share its OS user ([The central fact](#the-central-fact-a-launch-is-a-shell)).

**No escalation.** To grant role R at scope S, the grantor must hold the grant-managing permission for S (`console.grants.manage`, `team.members.manage` or `project.access.manage`) and every permission of R that applies at S. The check runs at grant time; a later loss of the grantor's rights does not revoke what they granted (the audit shows it). Nobody removes the last super admin, and the owner row is untouchable.

## Enforcement

- **One authorization point.** `internal/console/authz` answers `Can(user, permission, resource)`. Every browser route declares, when it registers, its permission (or `self`) and how to find its resource (the project from `{project}`, a lane's project, an approval's project, a machine). An undeclared route answers `403 forbidden` to everyone but super admins.
- **The route inventory test.** It walks the route table and fails on a route with no declaration, on a declaration whose permission is not in the catalogue, and on a ⚠ permission reachable from a daemon route or the socket. The catalogue test fails on a permission with no route. This is the pattern of the test that checks no agent-reachable route sets a session cookie.
- **Reads are filtered, not only guarded.** Lists (projects, sessions, messages, threads, inbox, approvals, requests, queue, schedules, usage, events, directory) filter by the caller's visible projects in the query. The event stream and the live feed drop every event whose subject does not resolve to a project the caller may see; an event with no project (a machine, the console, a join grant) goes to holders of the matching machine or console permission.
- **Resolution is cached per session,** rebuilt when a grant, membership, assignment, role or pool changes (an in-process generation counter, bumped inside the change's transaction).
- **Streams recheck.** Open streams and sockets, already bound to their session, recheck at the 30-second session check and end an attach whose permission is gone.
- **Observed sessions.** One that resolves to a project is visible with `project.view` there. One that resolves to none is visible to holders of `machine.view` on its machine (super admins, and team admins of a pool that holds it).
- **The UI hides what it cannot do.** `GET /v1/me` answers the caller's console and team permissions and a per-project permission list, and pages show no button whose permission is missing, rather than a button that fails.

## Agents act for projects, not people

- **Coordinators and role sessions act for the project.** Their authority is the project's settings (autonomy, limits, switches), which project managers set, within the machines and modes a team admin chose. They carry no user's permissions. Each launch records `started_by`: a user for a person's launch or start of the coordinator, the coordinator's lane for its own launches.
- **Approvals and requests go to the project's people.** A supervised launch notifies every user with `approval.answer` on the project; an `atc_ask` every user with `request.answer`. Any of them may answer; the answer records who. The brief's "owner" becomes "a person on the project".
- **Messages.** A message a person sends is stored with the user as sender. The recipient's wrapper names the person and says they may instruct agents in this project, so the agent treats it as an instruction, as it treats the owner's today. A session's message to `owner` reaches the inboxes of the project's users with `message.read`; one from a session with no project reaches super admins. Read state is per user.
- **The local socket.** A caller at an interactive terminal with no session above it is today the owner ([security.md, "Local socket"](../specs/security.md#local-socket)). That becomes the machine's **steward**: the user bound to the machine (`machines.steward_user_id`, by default the owner; with U8, the team admin of the OS user's team). The steward acts with the steward's permissions, toward stopping only for switches, as today. A machine with no steward refuses such a caller. This stays an identity for messages, not a boundary.
- **The daemon credential.** `atcd` is trusted to name the calling lane. Every agent of that OS user can reach the credential and the socket, so every project that runs as that OS user shares one trust domain; only U8's separate OS users split it.
- **Schedules run as their creator.** A run checks, at run time, that the creator still holds `schedule.manage` and the permission of the run's action (`session.launch` for a launch, `session.message` for a message). A creator who lost it, or was disabled, pauses the schedule with a notice to the project's managers.
- **Kill switches.** `project.pause` stops; `project.resume` lifts. The global hands-off needs `console.hands_off` both ways ([open question N4](#open-questions)).

## Security with agents on the console machine

The owner cannot dedicate a machine to the console: the console, its database and the owner's agents share a host. With several people, three things on that host must be out of every agent's reach: **the console's secrets and data** (the database is control of every machine), **its listener** (which trusts the identity header), and **other trust domains' files and logins**.

### What an agent on the console machine can reach today

| Path | Today | What it gives |
|---|---|---|
| The database and secrets file | Readable: same OS user | Every machine, every user's rights |
| The loopback listener with a forged `Tailscale-User-Login` | Reachable by any local process | Today only the owner's login, still needing the owner token; with users, any login still needs that user's token |
| The tailnet name of the console from the console machine | `tailscale serve` adds the **console machine's own** login | If the machine's node belongs to a person, the header says that person |
| `/proc/<pid>/environ`, ptrace of the console | Blocked for the same user by non-dumpability (0009 D) on Linux | |
| The docker socket, passwordless `sudo` | Root, on the owner's console machine (the docker group is used for tests) | Everything; voids any OS-user separation |

### Options

| Option | What it is | Protects | Costs |
|---|---|---|---|
| **I1. The console as `atc`** (0009 A, extended) | A system user `atc` (Linux) or `_atc` (macOS) runs `atc-tower`, owns `/var/lib/atc` (0700), the SQLite file or a local Postgres reached by Unix socket with peer authentication (no password at all), and the secrets file passed with systemd `LoadCredential=`. The console **listens on a Unix socket** in `/run/atc/` (0700, owned by `atc`) and checks each peer's user ID: only `root` (`tailscaled`) and `atc` pass. `tailscale serve` proxies to that socket, so no local process can send an identity header. Unit: `User=atc`, `NoNewPrivileges=yes`, `ProtectSystem=strict`, `ProtectHome=yes`, `PrivateTmp=yes`, `ProtectProc=invisible`, `ProcSubset=pid`, `CapabilityBoundingSet=`, `RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6`, `SystemCallFilter=@system-service`, `StateDirectory=atc`, `RuntimeDirectory=atc` | The console's secrets, data and listener, from every agent of every other OS user: a different user ID blocks `/proc/<pid>/environ`, `mem` and ptrace without `CAP_SYS_PTRACE` | Days. Root once (`atc-tower setup console --system`). The data directory moves. **Void while any agent's OS user can become root without a password** (docker group, passwordless `sudo`, `lxd`/`incus`): those must go first (rootless docker or podman per user, `sudo` with a password) |
| **I2. One agent OS user** (0009 B) | Every person's agents run as `agent`; the owner keeps their own user for personal work | I1 plus the owner's personal files, SSH keys and logins | One provider login per machine for `agent`; toolchains installed again for `agent`; sessions the owner starts by hand are not observed unless started as `agent`. People are not separated from each other |
| **I3. One OS user per trust domain (team)** | Each team that is not the owner's trust domain gets `atc-<team>` on the hosts of its pool, with its own home, checkouts, toolchains, Git credentials and provider login, and **its own `atcd`, enrolled as its own machine** (`alpha-mobile`). The console groups machines of one host by a `host_id` the manifest reports | I1 plus teams from each other: files, checkouts, Git tokens, provider logins, the daemon credential and socket | Per team and host: one provider login (or an API key), toolchains, disk for checkouts, one more `atcd` (about 30 MB of memory). Setup per host is scripted (U8). `atcd` itself does not change: it still runs as one user |
| **I4. One OS user per console user** | As I3, per person | Accountability per person at the OS level | One login per person per host: only sensible with per-person API keys or each person's own subscription. Many homes, many checkouts |
| **I5. A sandbox per session** | bubblewrap (PID and mount namespaces, a private `/proc` and `/tmp`) or a rootless podman container per launch, on top of any option above | Sessions of the same OS user from each other | Weeks. Discovery, the provider session bind and resume rely on the pane's PID being the CLI's ([terminal.md](../specs/terminal.md#launch-command)). Ubuntu 24.04 restricts unprivileged user namespaces without an AppArmor profile. Backlog X1 |

**Not chosen: a root `atcd` that launches as many users.** One daemon as root that switches to each session's OS user would remove the extra daemons of I3, but it turns `atcd` into a root service that parses console commands: one bug is root on every machine. Separate unprivileged `atcd`s keep today's code and blast radius.

**Hardening that applies to every option.**

- **`NoNewPrivileges=yes` on `atcd`'s unit.** It is inherited by tmux and every session, so no agent can gain privileges through `sudo` or a setuid binary, even where the OS user has `sudo`. It does not help against group membership: the docker socket is still root.
- **Tag server nodes in the tailnet** (`tag:atc-machine`). A tagged node carries no user login, so a request that an agent on a machine sends to the console's tailnet name arrives with no `Tailscale-User-Login` and is refused before sign-in.
- **`/proc` with `hidepid=invisible`** on the console machine hides other users' processes (optional; `ProtectProc=invisible` already hides the console's from the unit's view outward).
- **`kernel.yama.ptrace_scope=1` or more** (the Ubuntu default).

### macOS specifics

- **The console as `_atc`:** a LaunchDaemon in `/Library/LaunchDaemons` with `UserName=_atc` and a role account made with `sysadminctl` or `dscl`. On macOS 27, `ps eww` of another user's process showed no environment (checked for 0009). There is no systemd sandboxing; a `sandbox-exec` profile is deprecated. A console on macOS is mostly `local` mode, single-user, where I1 is optional.
- **`tailscale serve` to a Unix socket** is expected to work on Linux (spike SP1); whether the macOS clients (App Store and standalone) can proxy to one needs spike SP2. Fallback: TCP loopback, with the personal token as the only guard against a forged header on that host.
- **A per-team `atcd` on macOS** runs as a LaunchAgent of that user, which needs the user logged in (a GUI session), or as a LaunchDaemon with `UserName`, which has no unlocked login keychain. Claude Code keeps its login in the Keychain, so a LaunchDaemon user may not sign in: spike SP3 (0009 named it too).

### Provider logins and API keys

Claude Code and Codex keep their sign-in per OS user (`~/.claude`, the macOS Keychain, `~/.codex`). So every separate OS user needs its own login, and one host can carry different subscriptions per user. That is a cost for a homelab and an advantage for an organization.

| Option | Subscription logins (homelab) | API keys (enterprise) |
|---|---|---|
| Today, I1 | No new login | Keys in the owner's env file, shared by all |
| I2 | One more login per machine (the `agent` user); the same subscription may be signed in on several users only if the provider's terms allow it, which is the admin's to respect | One key per machine user; all usage lands on one key |
| I3 | One login per team per host, through the console's existing provider sign-in on the team's machine (`provider.sign_in`, a team admin). Each team brings its own subscription, or the owner signs their own in on a team they trust | **One key per team** in the team user's env file (`~/.config/atcd/env`, 0600), or through a gateway. Cost per team is the provider's bill per key |
| I4 | One login per person per host: impractical with subscriptions | One key per person: cost per person, the strongest accounting |

- **Cost accounting.** The console already attributes usage to projects and machines. With pools, usage per team is the sum over its projects; with I3, a team's usage also matches its key or subscription, because every lane of `alpha-mobile` runs on the team's login.
- **A gateway for organizations.** An LLM gateway (LiteLLM, or the cloud providers' model endpoints with IAM) gives each team or person a virtual key with a budget, while the real provider key never reaches a machine. The console needs no change: the team user's env file points the CLIs at the gateway.
- **The console holds no provider keys** in this proposal. Keeping keys in the console and handing them to launches would make the console a key vault and put keys in launch environments; backlog K1, if wanted.

### Recommended defaults

| | Homelab (the owner's setup) | Enterprise |
|---|---|---|
| Console | **I1**: `atc` system user, Unix-socket listener behind `tailscale serve`, secrets by `LoadCredential=`, SQLite or local Postgres by peer authentication | I1, on a host that runs no agents where possible |
| Agents | The owner's agents keep the owner's OS user (no new login, discovery unchanged). **Each further team that is not the owner's trust domain gets I3**: its own OS user, `atcd` and provider login on each host of its pool. Guests never run as the owner's user | I3 per team on shared hosts, or dedicated hosts per team; I4 where per-person accounting is required; I5 once built |
| Providers | Subscriptions: the owner's on the owner's user; each team signs its own in | API keys per team (or person) through a gateway with budgets |
| Root paths | **Remove the docker group and passwordless `sudo` from every agent OS user on the console machine**; rootless docker or podman per user for tests (they run Postgres in tmpfs fine). `NoNewPrivileges=yes` on `atcd` | The same, enforced by the host image |
| Tailnet | Tag server nodes `tag:atc-machine`; people's devices stay user-owned | The same, or OIDC (S1) |
| Identity | Tailscale login plus personal token | SSO/OIDC (S1) with groups mapped to teams |

**Setup for the homelab, in order** (U0 and U8 automate them):

1. On the console machine, as root: remove the agent users from `docker`, install rootless docker or podman for them, and require a password for `sudo`.
2. `sudo atc-tower setup console --system`: creates `atc`, moves the data directory to `/var/lib/atc`, writes the secrets file for `LoadCredential=`, installs the system unit with the hardening above, creates `/run/atc/tower.sock`, and repoints `tailscale serve` to it (`tailscale serve --bg --https=443 unix:/run/atc/tower.sock`; SP1 confirms the syntax and the peer check). Rotate the database password if it sat in a file the owner could read.
3. `atcd setup` adds `NoNewPrivileges=yes` to `atcd`'s unit.
4. Tag the machines' nodes in the tailnet policy.
5. Settings → Security shows each check green (below) before the first invite.
6. For each team with its own trust domain, on each host of its pool: `sudo atcd setup --os-user atc-<team> --join <join string>` (U8) creates the user, its `atcd` and its unit, and enrols it as `<host>-<team>`; the team admin then signs the team's providers in from the machine page.

**Settings → Security** (U0) shows the isolation checks the console can make about itself: it runs as a user that no enrolled `atcd` on its host runs as (by `host_id` and user ID in the manifest); it listens on a Unix socket; its secrets came from `LoadCredential=`; the tailnet node of each machine is tagged (from the identity `tailscale serve` passes on a machine's request, when there is one). A fleet console with a failing check refuses invites with the fixing step named, unless a super admin turns on `allow_users_without_isolation`, which states the risk ([open question N5](#open-questions)).

## Capabilities and needs

Unchanged from revision 1, with permission names in place of levels.

**Capabilities** are terms (`key` or `key=value`, `^[a-z][a-z0-9_.:-]{0,63}(=[a-z0-9_.+-]{1,64})?$`), either **detected** by `atcd` with fixed probes (`os=macos`, `arch=arm64`, `tool:xcode`, `xcode=16.2`, `tool:docker`, `gpu=nvidia`, `provider:claude`, `cores=16`, `memory_gib=64`), each a fixed argument vector with a timeout and the base environment, reported in the manifest under `capabilities` behind the feature name `capabilities` (an older `atcd` reports none and the console derives `os=`, `arch=` and `provider:` from fields it already has); or **declared** by `machine.configure`, always with the `label:` prefix (`label:signing`), so a label never passes for a fact. U8 adds the detected `host_id`, which groups the machines of one host.

**Needs** are capability terms, optionally negated (`!label:shared`), from four places whose union a launch carries: the project's (`project.settings.manage`), a project role's (`project.settings.manage`), the launch's (`atc_launch {needs}`, the launch dialog) and the work item's (tracker labels with the prefix `needs:` and a small alias table, or task-file front matter `needs: [os=macos]`).

**Placement** keeps only machines that meet the needs; ranking is unchanged. A **reserved** machine (`machine.configure`) takes a placed launch only when its needs name one of its capabilities other than `os=`, `arch=` and `provider:`. No capable allowed machine: `409 needs_unmet`, naming the terms, not queued. Capable but busy: today's `429 limit_reached` and queueing. An explicit machine that misses a need refuses coordinators, approvals, schedules and `atc`; a person with `session.launch` launching from the browser may override through a dialog, recorded as `launch.needs_overridden`. `atc_hosts` lists capabilities and reservation. Windows: a WSL2 spike first (backlog W1).

## Management pages

Each page shows only what the signed-in person may manage: a team admin sees their team's people, projects and pool; a super admin sees all. On a phone, every list is a single column of cards and every editor a full-screen sheet; the desk layout is a list with a detail pane.

### Users (Settings → People)

For `console.users.manage`, or a team admin (their team's members only).

```text
Desk                                              Phone
┌ People ─────────────────────── [Invite] ┐      ┌ People   [Invite] ┐
│ Search…   Team: All ▾   Status: Active ▾│      │ Search…           │
│ Name      Login             Teams   Seen│      │ ┌───────────────┐ │
│ Owner ★   owner@example.com  —      now │      │ │ Alice         │ │
│ Alice     alice@example.com  mobile 2h  │      │ │ mobile·approver│ │
│ Bob       bob@example.com    web    1d  │      │ │ seen 2h  ›    │ │
└─────────────────────────────────────────┘      │ └───────────────┘ │
 Detail: teams and team roles, direct grants,      └───────────────────┘
 console roles (super admin only), Disable,
 Revoke invite, last sign-in, recent actions
```

**Invite** sheet: login; team and team role (a team admin's choice is limited to their team and to roles within no-escalation); optional project grants; the link shown once with Copy. Pending invites are listed with their expiry and Revoke.

### Teams (Settings → Teams)

For `console.teams.manage`, or a team admin (their own team).

```text
┌ Teams ──────────────── [New team] ┐   Team "mobile"
│ mobile   4 people  3 projects      │   ├ Members: name, team role ▾, Remove, [Add / Invite]
│ web      2 people  1 project       │   ├ Projects: owned and assigned, with the assignment role
└────────────────────────────────────┘   ├ Pool: machines (super admin edits), each with its OS user,
                                         │   provider sign-in state, and "shared with: web" when shared
                                         └ [New project] (team.projects.create)
```

On a phone, the team page is three tabs: Members, Projects, Pool.

### Roles (Settings → Access roles)

Everyone may read; `console.roles.manage` edits custom roles.

```text
┌ Access roles ───────────── [New role] ┐   Role editor (custom) / viewer (predefined)
│ viewer            predefined   C T P   │   Name, description
│ approver          predefined   C T P   │   Permission picker, grouped as the catalogue:
│ operator ⚠        predefined   C T P   │     Project · Team · Machine · Console
│ project-manager ⚠ predefined   C T P   │     each with its one-line "allows" and ⚠ marks
│ team-admin ⚠      predefined   T       │   "Grantable at: console, team, project" (derived)
│ super-admin ⚠     predefined   C       │   "Granted 7 times" with where; Duplicate; Delete
│ auditor           custom       C       │
└────────────────────────────────────────┘
```

On a phone the picker is one long list with group headers and a sticky Save.

### Project access (Project → Settings → Access)

For `project.access.manage`; everyone with `project.view` sees the list.

```text
┌ Access ─────────────────────────────── [Add] ┐
│ Who            How            Role            │
│ team mobile    assignment     operator ▾      │
│ Alice          via mobile     approver        │   (team role ∩ assignment, read-only)
│ Bob            direct         viewer ▾   ✕    │
│ ⚠ Operator and above run commands as the OS   │
│   users of: alpha-mobile, beta-mobile         │
│ ⚠ beta-mobile also runs project "web"         │
└───────────────────────────────────────────────┘
```

**Add**: a user or a team, and a role limited by no-escalation. On a phone, rows become cards with the role as a chip that opens a picker sheet.

### Elsewhere

- **Top bar:** the person's name; tapping it shows their teams and roles and Sign out.
- **Machine page:** capabilities, labels, Reserved, Steward (C2); the pool's teams; Sign in provider for `provider.sign_in`.
- **Settings → Security** (U0): the isolation checks.
- **Events:** a Person filter (`console.audit.view`, or within visible projects).

## Data model

SQL in the Postgres form, as data-model.md writes it; each migration takes the next free number when built. None rewrites existing rows except the backfills named.

```sql
CREATE TABLE users (                                   -- U1
  id TEXT PRIMARY KEY,                                 -- ULID
  display_name TEXT NOT NULL DEFAULT '',
  is_owner BOOLEAN NOT NULL DEFAULT false,             -- the break-glass super admin
  token_digest TEXT,                                   -- personal token; NULL for the owner
  token_issued_at BIGINT,
  invited_by TEXT REFERENCES users (id),
  created_at BIGINT NOT NULL, updated_at BIGINT NOT NULL, disabled_at BIGINT, last_seen_at BIGINT
);
CREATE UNIQUE INDEX users_one_owner ON users (is_owner) WHERE is_owner;

CREATE TABLE user_identities (                         -- U1: the pluggable layer
  provider TEXT NOT NULL,                              -- 'tailscale', 'proxy-header'; later 'oidc:<issuer>'
  subject  TEXT NOT NULL,                              -- the login, lowercased and trimmed; later the OIDC sub
  user_id  TEXT NOT NULL REFERENCES users (id),
  login    TEXT NOT NULL,                              -- as first seen, for display
  created_at BIGINT NOT NULL,
  PRIMARY KEY (provider, subject)
);

CREATE TABLE access_roles (                            -- U3
  id TEXT PRIMARY KEY, slug TEXT NOT NULL UNIQUE, name TEXT NOT NULL, description TEXT NOT NULL DEFAULT '',
  builtin BOOLEAN NOT NULL DEFAULT false,              -- predefined: rows seeded by the migration, refused on change
  permissions TEXT[] NOT NULL,                         -- catalogue names; checked against the catalogue on write
  created_by TEXT REFERENCES users (id), created_at BIGINT NOT NULL, updated_at BIGINT NOT NULL
);

CREATE TABLE grants (                                  -- U3: console and project grants, team assignments
  id TEXT PRIMARY KEY,
  principal_kind TEXT NOT NULL CHECK (principal_kind IN ('user', 'team')),
  principal_id   TEXT NOT NULL,
  role_id        TEXT NOT NULL REFERENCES access_roles (id),
  scope_kind     TEXT NOT NULL CHECK (scope_kind IN ('console', 'project')),
  scope_id       TEXT NOT NULL DEFAULT '',             -- '' for console; a project ID
  granted_by TEXT NOT NULL REFERENCES users (id), created_at BIGINT NOT NULL,
  UNIQUE (principal_kind, principal_id, scope_kind, scope_id),
  CHECK (principal_kind = 'user' OR scope_kind = 'project')   -- teams are assigned to projects only
);

CREATE TABLE teams (                                   -- U5
  id TEXT PRIMARY KEY, slug TEXT NOT NULL UNIQUE, name TEXT NOT NULL,
  created_at BIGINT NOT NULL, archived_at BIGINT
);
CREATE TABLE team_members (                            -- U5: the team role lives here
  team_id TEXT NOT NULL REFERENCES teams (id), user_id TEXT NOT NULL REFERENCES users (id),
  role_id TEXT NOT NULL REFERENCES access_roles (id),
  added_by TEXT NOT NULL REFERENCES users (id), created_at BIGINT NOT NULL,
  PRIMARY KEY (team_id, user_id)
);
CREATE TABLE team_machines (                           -- U5: pools
  team_id TEXT NOT NULL REFERENCES teams (id), machine_id TEXT NOT NULL REFERENCES machines (id),
  PRIMARY KEY (team_id, machine_id)
);

CREATE TABLE user_invites (                            -- U4
  id TEXT PRIMARY KEY, secret_digest TEXT NOT NULL, login TEXT NOT NULL,
  team_id TEXT REFERENCES teams (id), team_role_id TEXT REFERENCES access_roles (id),
  grants JSONB NOT NULL DEFAULT '[]',
  created_by TEXT NOT NULL REFERENCES users (id),
  created_at BIGINT NOT NULL, expires_at BIGINT NOT NULL, used_at BIGINT, revoked_at BIGINT
);

CREATE TABLE message_reads (                           -- U7: read state per person
  user_id TEXT NOT NULL REFERENCES users (id), message_id TEXT NOT NULL REFERENCES messages (id),
  read_at BIGINT, marked BOOLEAN NOT NULL DEFAULT false, PRIMARY KEY (user_id, message_id)
);

-- owner_sessions gains user_id (U1), backfilled with the owner's row; login stays for the header check.
-- events.actor_kind widens to 'user' (U1): actor_id is the user's ID, data.actor_login a snapshot.
-- projects gains owner_team_id (U5), needs and needs_label_prefix (C3, C4).
-- machines gains steward_user_id (U7, backfilled with the owner), reserved (C2); the manifest gains host_id (U8).
-- machine_labels (C2), project_roles.needs (C3), launch needs on launch_spec, approvals and launch_queue (C3): as revision 1.
-- schedules gains created_by_user_id (U7), backfilled with the owner.
-- Notification devices and rules gain user_id (U9), backfilled with the owner.
```

Existing `owner` events stay as they are and read as the owner's user. No existing column changes meaning.

## API

Routes of the browser, under the rules of every route; each names its permission from the catalogue.

| Route | Permission | Does |
|---|---|---|
| `GET /v1/me` | self | The user, identities, teams with team roles, console permissions, and `{project_id: [permissions]}` for visible projects |
| `PATCH /v1/me`, `POST /v1/me/token` | self | Display name; rotate the personal token (shown once) |
| `GET /v1/users[?team=&status=]`, `GET /v1/users/{id}` | `console.users.manage`, or `team.members.manage` (members of the team, and a lookup by exact login to add) | List and read |
| `PATCH /v1/users/{id}`, `POST /v1/users/{id}/disable`, `/enable` | `console.users.manage` | Change, disable, enable. The owner refuses all but its display name |
| `POST /v1/invites`, `GET /v1/invites`, `POST /v1/invites/{id}/revoke` | `console.users.manage`, or `team.members.manage` for invites into the team | Make (secret shown once), list, revoke. `409 single_user` under `local`; `409 isolation_required` when U0's checks fail |
| `GET /invite`, `POST /v1/invites/redeem` | none (the invited identity) | Redeem: the token once and a session |
| `GET /v1/teams`, `GET /v1/teams/{team}` | `team.view` (filtered) | Teams, members, projects, pool |
| `POST /v1/teams`, `PATCH/DELETE /v1/teams/{team}` | `console.teams.manage` | Create, rename, archive |
| `PUT/DELETE /v1/teams/{team}/members/{user}` | `team.members.manage` | `{"role"}`: add or change a member's team role; remove |
| `PUT/DELETE /v1/teams/{team}/machines/{machine}` | `console.teams.manage` | The pool |
| `GET /v1/permissions` | self | The catalogue: name, scopes, allows, ⚠, routes |
| `GET /v1/access-roles`, `GET /v1/access-roles/{role}` | self | Roles, with where each is granted for those who may see it |
| `POST /v1/access-roles`, `PATCH/DELETE /v1/access-roles/{role}` | `console.roles.manage` | Custom roles; `409 role_in_use`, `409 builtin` |
| `GET /v1/grants?scope=console`, `PUT /v1/grants`, `DELETE /v1/grants/{id}` | `console.grants.manage` | Console grants |
| `GET /v1/projects/{project}/access` | `project.view` | Direct grants, team assignments, and each person's effective role, with the machines line |
| `PUT /v1/projects/{project}/access`, `DELETE /v1/projects/{project}/access/{grant}` | `project.access.manage` | `{"principal": {"kind", "id"}, "role"}`: grant or assign; `403 escalation` names the missing permissions |
| `POST /v1/projects` | `console.projects.create`, or `team.projects.create` with `team` | As today, plus `team`; `allowed_machines` must be in the team's pool |
| `GET /v1/security/isolation` | `console.settings.manage` | U0's checks |
| `PUT /v1/machines/{id}/steward`, `/reserved`, `/labels` | `machine.configure` | As revision 1 |
| `POST /v1/launches`, `atc_launch`, `atc launch` | as today | Accept `needs`; `409 needs_unmet` (C3) |

`POST /v1/session` takes a personal token as it takes the owner token: the digest must be that of the user the identity names; a mismatch is `401 bad_credential` after the same delay. The worker protocol gains `capabilities` (C1) and `host_id` (U8) in the manifest; nothing else changes for `atcd`.

## Audit

Every person's action is an event with `actor_kind` `user`, the user's ID and a login snapshot. New events: `user.invited`, `user.joined`, `user.changed`, `user.disabled`, `user.enabled`, `user.token_rotated`, `invite.revoked`, `team.created`, `team.changed`, `team.member_changed`, `team.pool_changed`, `access_role.created`, `access_role.changed`, `access_role.deleted`, `grant.changed` (who, what role, which scope, before and after), `machine.steward_changed`, `machine.labels_changed`, `machine.reserved_changed`, `launch.needs_overridden`, `security.isolation_override`. A launch, approval, answer, message and switch records its person. Users are never deleted, so every reference resolves.

## Migration from a single owner

1. **U1 installs.** At start, when `users` is empty, the console creates the owner's user and identity from `ATC_TOWER_OWNER_LOGIN` (under `local`, the OS user), backfills `owner_sessions.user_id`, and writes `user.joined` with actor `system`. U3 seeds the predefined roles and grants the owner `super-admin` at console scope. Existing sessions stay signed in.
2. **Nothing else changes.** One super admin can do everything, so every page and route behaves as today. People shows one person.
3. **The owner secures the console machine** (U0's steps), then invites someone.
4. **Projects start private to super admins.** No grant, team or pool is created by the migration; the owner creates teams and assigns deliberately.
5. **Downgrade.** An older release ignores the new tables and columns; the owner token still works. A system-unit console (U0) needs its user unit back to downgrade; U0's docs say how.

`local` installs never leave step 2.

## Security review

| Choice | Threat | Answer |
|---|---|---|
| Identity from the tailnet header | A local process forges the header | U0: the console listens only on a Unix socket that only `tailscaled` and `atc` may connect to; the personal token is also required |
| Requests from a machine to the console's tailnet name | An agent's request carries the machine node's user login | Tag server nodes: no login, refused |
| Personal token | Theft | Bound to the identity; digest only; never logged; self-rotation; replaced by invite |
| Invites | A leaked link | One-time, 24 hours, bound to the login, revocable, digest only |
| Break-glass owner | Admins lock each other out | The owner row is untouchable; the owner token is outside the database |
| Catalogue and inventory test | A forgotten route leaks or acts | Undeclared routes are super-admin-only; the test fails the build |
| Custom roles | An admin composes a role that grants more than meant | ⚠ marks, derived scopes, no escalation at grant time, audit of role changes |
| Team admins | A team admin raises a member beyond the project's intent | The assignment cap; no escalation |
| Pools | A team's project runs on another team's OS user | `allowed_machines` limited to the pool; the Access page names shared machines |
| Shared OS user | One project's agents read another's files or use the daemon credential | U8: an OS user and `atcd` per trust domain; otherwise stated in the UI |
| The console's data | An agent reads the database or secrets | U0: a different OS user, 0700 directories, `LoadCredential=`, peer-authenticated local Postgres |
| Root paths | An agent in the docker group or with passwordless `sudo` becomes root | Removed on the console machine; rootless containers; `NoNewPrivileges=yes` on `atcd` |
| Streams | A person keeps watching after losing access | Recheck every 30 seconds |
| Steward | An agent passes for the steward | Unchanged: an identity for messages; no socket route manages access |
| Schedules | A departed person's schedule runs on | Runs check the creator's permissions and pause |
| Provider logins | One team's work spends another's plan | I3: each team's OS user has its own login or key |
| Capabilities, labels, needs | As revision 1 | Probes fixed in `atcd`; labels by `machine.configure`; needs only narrow |
| Notifications | A push reveals another project | Per user, filtered by permission (U9) |

## Slices

Each slice is one pull request with its spec change, tests and task record. U1 to U3 change no behaviour for a single owner.

| Slice | Changes | Specs |
|---|---|---|
| **C1. Detected capabilities** | `atcd` probes, manifest `capabilities`, the machine page's chips, `atc_hosts` | worker-protocol.md, data-model.md |
| **C2. Declared labels and reserved machines** | `machine_labels`, `machines.reserved`, the machine page | data-model.md, console-api.md |
| **U0. Console isolation** | `atc-tower setup console --system` (Linux): the `atc` user, `/var/lib/atc`, `LoadCredential=`, the hardened unit, the Unix-socket listener with the peer check, `tailscale serve` to it; `NoNewPrivileges=yes` in `atcd`'s unit; Settings → Security and `GET /v1/security/isolation`; docs for tags, rootless containers and the root paths; macOS as docs after spikes SP2, SP3 | security.md ("Trust model", "Access to the console"), deployment.md, PRD.md (R23, R34) |
| **U1. Users, identities, actors** | `users`, `user_identities`, the identity and credential interfaces, the owner's row, `owner_sessions.user_id`, `actor_kind` `user`, `GET /v1/me` | data-model.md, security.md, console-api.md |
| **U2. Catalogue and authorization point** | `internal/console/authz`, the catalogue, every route's declaration, the inventory and catalogue tests, `GET /v1/permissions`. Everyone is still a super admin | security.md, console-api.md ("Rules of every route") |
| **U3. Roles and grants** | `access_roles` with the predefined rows, `grants` (console and project), the resolver and its cache, no escalation, custom roles, Settings → Access roles | security.md, data-model.md, console-api.md |
| **U4. Invites and users** | Invites, redemption, personal tokens, self-rotation, People page, disable, `409 single_user`, `409 isolation_required`; PRD users and non-goals revised | PRD.md, security.md, console-api.md, data-model.md |
| **U5. Teams and pools** | `teams`, `team_members`, `team_machines`, team assignments with the cap, team admins, team-owned projects, Teams page | data-model.md, console-api.md, coordinators.md |
| **U6. Project access and filtered reads** | The Access page and routes, filtered lists, event stream and live feed, stream rechecks, the UI hiding by permission | console-api.md, security.md, files.md, terminal.md |
| **U7. People act** | Launch, stop, message, approvals, requests and switches by permission; `started_by`; per-user inbox read state; the steward; schedules as their creator; the message wrapper naming the person | coordinators.md, messaging.md, owner-requests.md, schedules.md, security.md ("Local socket") |
| **U8. Agent OS users per team** | `atcd setup --os-user`, `host_id` in the manifest and the grouping of a host's machines (load and memory counted per host), steward per team machine, the docs for per-team provider sign-in and API keys | deployment.md, worker-protocol.md, security.md ("Trust model"), coordinators.md ("Automatic placement") |
| **U9. Per-user notifications** | Devices and rules per user, routing by permission | notifications.md |
| **C3. Needs and placement** | Project and role needs, `atc_launch {needs}`, the placement filter, `409 needs_unmet`, the queue, the override dialog, the brief | coordinators.md, roles.md, terminal.md, console-api.md |
| **C4. Work item needs** | Label prefix and aliases, task-file front matter, the Work page's chips | work.md, coordinators.md ("The brief") |

**Order.** C1 and C2 any time (they help a single owner now). Then U0 (it protects the owner today, whoever else joins), U1 to U4 (a second person can sign in with a role), U5 to U7 (teams and people acting), U8 before a second trust domain runs on a shared host, U9, then C3 and C4.

**Spikes before building:** SP1 `tailscale serve` to a Unix socket on Linux with the peer check (before U0); SP2 the same on macOS clients; SP3 a provider login for a macOS user with no GUI session.

**Backlog stubs:**

| Stub | What |
|---|---|
| **S1. SSO/OIDC** | The console as an OIDC relying party (authorization code with PKCE) as a second identity provider; groups claim mapped to teams and team roles; personal token optional when the IdP enforces MFA; linking an OIDC identity to an existing user |
| **O1. `jwt-header` identity provider** | Verify Google IAP, AWS ALB, Cloudflare Access and Entra assertions: JWKS, issuer, audience, expiry, login and groups claims |
| **O2. Tailscale app capabilities** | Spike: `tailscale serve --accept-app-caps` (v1.92 or later), map tailnet groups to teams |
| **O3. Fleet enrolment** | Reusable, scoped join grants; later cloud instance identity |
| **A1. Passkeys** | WebAuthn as the credential, beside or instead of personal tokens |
| **K1. Provider keys in the console** | Per-team API keys stored encrypted and passed to launches, if a gateway is not used |
| **X1. Sandbox per session** | bubblewrap or rootless podman per launch (I5); discovery and resume adapted |
| **M1. Per-machine grants** | Machine permissions on one machine rather than a pool |
| **P1. Priorities** | `projects.priority`, queue by priority, optional weighted fair share, waiting notices; no preemption |
| **W1. Windows spike** | `atcd` under WSL2 with `host:windows` interop detection; assess a native port |

## Open questions

Kept from revision 1 (numbers kept), then new ones. Each has a recommended answer.

| # | Question | Recommended |
|---|---|---|
| Q6 | Who sees observed sessions? | A session that resolves to a project: `project.view` there. One that resolves to none: `machine.view` on its machine (super admins, and team admins of a pool holding it) |
| Q8 | May a person override a missing need on an explicit machine? | Yes, with `session.launch`, from the browser, through a dialog and an event; coordinators, approvals, schedules and `atc` never |
| Q9 | Work item needs from a label prefix? | Yes: `needs:` by default, per project, with a small alias table for OS names |
| Q10 | Reserved machines by admin choice, not automatic scarcity rules? | Yes: an explicit flag is predictable |
| Q11 | Revise the PRD? | Yes, in U0 and U4: users, teams and access roles join the users table; "multiple human users, teams, or roles for people" leaves the non-goals; "running agents as separate Unix accounts" becomes supported per trust domain (U8); containers stay a non-goal until X1 |
| Q12 | Build order? | C1 and C2; U0; U1 to U4; U5 to U7; U8; U9; C3 and C4 ([Slices](#slices)) |
| N1 | A team member's rights on a project: team role capped by the assignment, or the team role as is? | Capped (intersection): both the project's and the team's decisions stay real |
| N2 | Machine pools: team admins choose a project's machines only from pools a super admin assigns? | Yes: a pool is a trust domain, and enrolling a machine stays a super admin's act |
| N3 | Who creates custom roles? | Super admins only, console-wide; team admins grant them. Team-local roles can come later if asked |
| N4 | The global hands-off switch: anyone who may pause a project, or `console.hands_off` only? | `console.hands_off` only (super admins): with teams, one person's global stop halts other teams' work. Everyone keeps their project's pause |
| N5 | Invites while U0's isolation checks fail? | Refused on a fleet console, with the fixing step named; a super admin may turn on `allow_users_without_isolation`, which states the risk and is audited |
| N6 | The homelab default? | I1 for the console; the owner's agents stay on the owner's user; each further team gets its own OS user, `atcd` and provider login (I3); guests never on the owner's user |
| N7 | The enterprise default? | I1 on an agent-free host where possible; I3 per team (I4 where per-person accounting is required); API keys per team through a gateway; the console holds no provider keys (K1 later) |
| N8 | Team admins get terminals and provider sign-in on their pool? | Yes: they already hold a shell there through `session.input`, and per-team logins need them |
| N9 | Viewer sees panes and messages but not files? | Yes: panes and messages are the work's progress; files show the whole checkout and start at approver |
| N10 | Tag server nodes in the tailnet? | Yes, documented in U0: a machine's own requests then carry no person's login |
| N11 | Root paths on the console machine: remove the docker group and passwordless `sudo` from agent users, and use rootless containers for tests? | Yes, before U0: while they stay, no OS-user separation holds (the reason 0009's option A was deferred) |
| N12 | Does the owner's own user keep running agents on the console machine? | Yes for the homelab (no new login, discovery unchanged), once U0 and N11 are done; the owner's trust domain is then the owner's alone |
