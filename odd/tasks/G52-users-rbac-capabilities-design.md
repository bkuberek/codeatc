# G52 Users, access and machine capabilities: design proposal

Branch `design/users-rbac`. Proposal: [0015](../../docs/proposals/0015-users-and-capabilities.md). Specs read: security.md, data-model.md, coordinators.md, roles.md, console-api.md, deployment.md, worker-protocol.md, the PRD; proposals 0011 and 0012 for form.

## Scope

A design proposal, no product code: several people on one console, signed in through the tailnet; admins and members with per-project access levels; teams; machine capabilities matched against the needs of projects, roles, launches and work items; project priorities; and a quick look at identity and networking outside Tailscale. Users and access, and capabilities, are worked out in depth with a migration path from a single owner. Teams, priorities and other environments are sketched and listed as backlog stubs.

## Decisions

Proposed, not yet decided; the proposal lists twelve questions for the owner, each with a recommended answer. The main recommendations:

- Launching an agent on a machine is a shell there as its OS user, so the machine is the real boundary: only admins choose a project's machines, permission modes, machine terminals and provider sign-in.
- Members prove their identity with a personal token from a one-time invite, on top of the provider's login, because agents on the console machine can forge the identity header to the loopback listener.
- Before a second user exists, members' work stays off a machine whose `atcd` shares the console's host and OS user, unless an admin turns on a setting that states the risk.
- Authorization is one module with a declared action per route and a test that fails on an undeclared route; reads and event streams are filtered by grant, and anything unresolved is admin-only.
- Capabilities are detected by fixed probes in `atcd` or declared by an admin with a `label:` prefix; needs only narrow placement within a project's allowed machines; reserved machines take only work that needs them; no preemption for priorities.
- A single-owner install does not change: the owner becomes the first, unremovable admin, and `local` access stays single-user.

## Tests

None: the change is a document. `make hygiene` checked it.

## Not done

Everything in the proposal's slices, pending the owner's decisions. The Tailscale app capabilities header (`--accept-app-caps`, Tailscale v1.92 or later) is documented by Tailscale but not yet tried here; backlog O2 is a spike for it.
