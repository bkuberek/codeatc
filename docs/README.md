# Documentation

This directory holds CodeATC's design documents. Read them in this order when you are new to the project.

| Document | What it is | Read it when |
|---|---|---|
| [PRD.md](./PRD.md) | The product requirements: the problem, the users, the two modes, goals, requirements and non-goals | You want to know what CodeATC is for and what it promises |
| [specs/](./specs/README.md) | The specifications, one per area. **They are the source of truth**: when the code and a spec disagree, one of them is fixed in the same change | You change or review any behavior |
| [deployments/](./deployments/) | Worked examples of installs, with placeholder names | You install CodeATC |
| [proposals/](./proposals/) | Design records: why a change was made and what was considered | You want the reasoning behind a design |
| [plan.md](./plan.md) | The phases of the work, what is done, the release checks and the open risks | You want to know what comes next |
| [trademark-search.md](./trademark-search.md) | What to check before relying on the name CodeATC | You plan to use the name commercially |

## Specs

[specs/README.md](./specs/README.md) lists every spec. Start with [architecture.md](./specs/architecture.md), then read the spec of the area you work on. [security.md](./specs/security.md) and [deployment.md](./specs/deployment.md) apply to every area.

## Deployments

- [local.md](./deployments/local.md): the console and one daemon on one machine, reached only from that machine's browser.
- [fleet-tailscale.md](./deployments/fleet-tailscale.md): one console and a daemon on each of several machines, reached over a Tailscale network.

The exact rules behind each command are in [deployment.md](./specs/deployment.md).

## Proposals

A proposal records a design decision when it was made: the problem, the options, and what was decided. Once accepted, its content moves into the specs, and the specs win from then on. A later spec may supersede a decision in a proposal without the proposal being edited, so read a proposal for its reasoning, not as a description of current behavior.

| Proposal | Subject |
|---|---|
| [0001](./proposals/0001-portable-deployments.md) | One product, two modes, published as CodeATC |
| [0002](./proposals/0002-schedules-handles-terminals.md) | Session handles, machine terminals and schedules |
| [0003](./proposals/0003-trackers-and-work.md) | Trackers and the Work view |
| [0004](./proposals/0004-project-folders-and-roles.md) | Project folders and roles |
| [0005](./proposals/0005-stats.md) | Statistics per machine and per project |
| [0006](./proposals/0006-file-browser.md) | The file browser |

## Outside this directory

- [README.md](../README.md): what CodeATC is, installing it, and the agent support policy.
- [CONTRIBUTING.md](../CONTRIBUTING.md): the toolchain, the test suite and the workflow.
- [SECURITY.md](../SECURITY.md): how to report a vulnerability.
- [odd/README.md](../odd/README.md): task records.
