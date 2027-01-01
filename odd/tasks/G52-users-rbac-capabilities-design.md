# G52 Users, teams, permissions and machine capabilities: design proposal

Branch `design/users-rbac`. Proposal: [0015](../../docs/proposals/0015-users-and-capabilities.md). Specs read: security.md, data-model.md, coordinators.md, roles.md, console-api.md (route by route), files.md, terminal.md, messaging.md, owner-requests.md, schedules.md, work.md, notifications.md, deployment.md, worker-protocol.md, the PRD; proposal 0009 for isolation, 0011 and 0012 for form.

## Scope

A design proposal, no product code. Revision 1 drafted several people on one console, with admins, members and per-project access levels, machine capabilities matched against needs, and sketches of teams, priorities and other environments.

Revision 2 follows the owner's answers to revision 1's first questions. It adds super admins and team admins, with teams as core, a permission catalogue that maps every browser route to one named permission, predefined and custom access roles granted at console, team or project scope, and the Users, Teams, Roles and project Access pages with their API. Sign-in is the tailnet login plus a personal token from an invite, behind a pluggable identity layer. It also weighs how to run securely when agents share the console's machine, including provider subscription logins against API keys, and revises the slices and the backlog. Capabilities C1 to C4 are kept as drafted.

## Decisions

Proposed, not yet decided; the proposal ends with open questions, each with a recommended answer. The main recommendations of revision 2:

- The access levels become six predefined roles built from the catalogue: viewer, approver, operator, project manager, team admin and super admin. Custom roles are composed by super admins. The line between approver and operator is where a permission becomes a shell on a machine.
- A team member's permissions on a project are their team role capped by the team's assignment to the project, so both the project's managers and the team admin decide. No one grants a permission they lack.
- Machine pools: a super admin assigns machines to teams, and a team's projects run only on its pool, because a pool is a trust domain.
- On the console machine, the console runs as its own system user and listens on a Unix socket that only the tailnet daemon may connect to, so agents cannot reach its data or forge the identity header. Agents' OS users lose passwordless root paths (the docker group, passwordless `sudo`).
- Each team outside the owner's trust domain gets its own OS user and `atcd` on shared hosts, enrolled as its own machine, with its own provider login or API key. A root daemon that launches as many users was rejected: it would put a root service on every machine.
- For organizations: API keys per team through a gateway; the console holds no provider keys.

## Tests

None: the change is a document. `make hygiene` checked it.

## Not done

Everything in the proposal's slices, pending the owner's decisions and scheduling. Three spikes come first: `tailscale serve` to a Unix socket with a peer check on Linux, the same on macOS clients, and a provider login for a macOS user with no GUI session. The Tailscale app capabilities header remains untried (backlog O2).
