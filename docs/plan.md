# Plan

This plan tracks the work that turns CodeATC into a product anyone can install, in local or fleet mode, from one codebase and one release. The phases come from [proposal 0001](./proposals/0001-portable-deployments.md#plan). Each phase is a release, and each ends when its "done when" holds.

The capabilities the phases start from (discovery, launching and attaching, messaging, coordinators, metrics, the web UI, schedules, folders, roles, owner requests, the Work view and the file browser) are built and specified in the [specs](./specs/README.md).

## Phases

| Phase | Status | Work | Done when |
|---|---|---|---|
| **A. Settings and access** | Done | Bootstrap settings in the environment and runtime settings in the database, with a Settings page and API; time zone, worker caps, the coordinator machine and the memory floor out of the code; the `local` access provider with the Host check; tracker and memory columns with `none` and `beads`; the split coordinator brief | The generic hygiene check passes over `cmd/` and `internal/`. A project with tracker `none` runs a supervised coordinator cycle |
| **B. Storage** | Done | The store on `database/sql` with a dialect; the SQLite backend and its migrations; Postgres migrations for the portable schema; the schema-equivalence test; the contract suite on both backends in CI; the lock file; nightly SQLite backups; `db copy` | The full suite passes on SQLite and on Postgres. A copy from Postgres to SQLite starts a console with the same sessions, projects, messages and usage |
| **C. Local mode and setup** | Done | `atc-tower setup local`, `atc-tower setup console`, `atcd setup`, `teardown`; service templates; [local.md](./deployments/local.md); a CI job that runs `setup local` on Linux with a fake agent CLI | CI runs `setup local`, a rerun, a restart and `teardown --purge` against a real systemd user manager. The local mode release checks below are part of v0.3.0's gate |
| **D. Publish** | Done | D1: the rename to CodeATC with its compatibility layer. D2: everything else the public repository needs (below) | The checklist in D2 is complete, the hygiene check passes over the whole tree with the private denylist, and v0.3.0 is released from the public repository |
| **E. More trackers** | Future | `github`, `linear`, `youtrack` and `jira` brief fragments, readers and issue patterns ([proposal 0003](./proposals/0003-trackers-and-work.md)) | A GitHub, a Linear, a YouTrack and a Jira project each run a supervised coordinator cycle |
| **F. More access** | Future | The `proxy-header` access provider and a fleet example behind an authenticating reverse proxy | A fleet without Tailscale passes the fleet release checks below |
| **G. Work board** | In progress | Owner blockers with answers on the board, swimlanes by lane, landed items hidden past 7 days, the head commit with a stale badge ([odd/tasks](../odd/tasks/), G1 to G4) | A ledger project and a task-files project run a week from the board alone |

### D1: rename (done)

The binaries are `atc-tower`, `atcd` and `atc`, the module is `github.com/bkuberek/codeatc`, and the environment variables, directories, tmux socket, MCP tool names, message header and service labels carry the new names. Every old name keeps working until v1.0.0 ([deployment.md, "Renamed from Lab Console"](./specs/deployment.md#renamed-from-lab-console)).

### D2: publish preparation (in progress)

- [x] License: Apache-2.0, with a NOTICE. The vendored xterm.js and uPlot keep their MIT license files.
- [x] The hygiene check reads a private denylist from outside the repository ([deployment.md, "Hygiene check"](./specs/deployment.md#hygiene-check)).
- [x] The hygiene check runs over the whole tree, in CI too, and passes with the private denylist.
- [x] Code copied from RopeShift: RopeShift is public, so its provenance headers stay as they are.
- [x] Fixtures audited for paths, titles, prompts and session IDs.
- [x] Tests use placeholder names: `console.example.ts.net`, `example/repo`, machines such as `alpha` and `beta`.
- [x] Specs describe roles ("the console machine", "a worker machine") rather than particular machines.
- [x] Worked examples: [local.md](./deployments/local.md) and [fleet-tailscale.md](./deployments/fleet-tailscale.md).
- [x] The PRD for any owner, and this plan.
- [x] README, CONTRIBUTING, SECURITY, issue templates, and the task record workflow ([odd/README.md](../odd/README.md)).
- [x] UI text names the access provider only in fleet mode.
- [x] The Homebrew formula ([packaging/homebrew](../packaging/homebrew/codeatc.rb)) and the install script ([scripts/install.sh](../scripts/install.sh)), in this repository and tested.
- [x] The tap: the release workflow commits `Formula/codeatc.rb` to the owner's `homebrew-tap` repository on each release ([versioning.md](./specs/versioning.md)).
- [ ] `codeatc.com/install.sh`, which the owner publishes.
- [x] The public repository, with a clean history, at v0.3.0.

## Release checks

v0.3.0 ships when every check below passes on real machines.

### Local mode

- [ ] On a fresh macOS and a fresh Linux machine with only tmux, Claude Code and Codex, `atc-tower setup local` reaches a signed-in browser in under five minutes, with no database server and no container.
- [ ] Only loopback listens: `lsof -iTCP -sTCP:LISTEN` (or `ss -ltn`) shows `127.0.0.1` or `::1` for the console and `atcd`.
- [ ] A request with another `Host`, a cross-origin `POST`, and a WebSocket upgrade from another origin are each refused.
- [ ] Nothing reachable from a session's shell creates an owner session: `atc`, the MCP tools, and `atcd`'s socket are each tried.
- [ ] A Claude Code session and a Codex session started by hand in tmux appear in the console, exchange messages, and each wakes from idle.
- [ ] Restarting the console or `atcd` kills no agent session, and a console restart loses no event.
- [ ] A second console on the same SQLite file refuses to start.
- [ ] A backup from `backups/` restores to a working console.
- [ ] `teardown --purge` leaves no service or file behind.

### Fleet mode

- [ ] Every Claude Code and Codex session on at least three enrolled machines, including sessions started by hand in tmux and in a plain terminal, appears within 10 seconds with the correct state.
- [ ] From a phone: launch Codex and Claude Code on two machines in worktrees, attach, type, detach, restart the console, and reattach to the same processes.
- [ ] A Claude Code session and a Codex session on different machines exchange messages; each wakes from idle within 30 seconds.
- [ ] The console's charts show tokens by session, project and machine for both providers, including for sessions started by hand, and its subscription windows match what each CLI reports.
- [ ] A coordinator on a test project takes two issues, runs workers on two machines, gets a review from the other provider on each pull request, and reports, with no owner relays.
- [ ] Pause, stop workers and hands-off each take effect within 5 seconds; no new launches occur afterwards.
- [ ] Restarting `atcd` or the console, or rebooting the console machine, kills no agent session.
- [ ] `make test`, `make lint` and `make hygiene` pass.

## Decisions

These are proposal 0001's open decisions and where they stand:

| ID | Question | Decision |
|---|---|---|
| P1 | License | Apache-2.0 |
| P2 | Fresh public history or a rewritten one | A new repository with a clean history |
| P3 | Task records in the public repository | Keep the workflow, with records written for a public reader and covered by the hygiene check ([odd/README.md](../odd/README.md)) |
| P4 | A config file beside environment variables | Not now: setup writes the env file, and runtime settings live in the database |
| P5 | Service label prefix | `com.codeatc` |
| P6 | When to ship `proxy-header` | Phase F, unless an early adopter needs a fleet without Tailscale |
| P7 | When to ship `db copy` | Phase B (shipped) |
| P8 | Where the public repository lives | `github.com/bkuberek/codeatc` |
| P9 | Binary names | `atc`, `atcd` and `atc-tower` |

## Risks

- **Undocumented formats change.** Claude Code and Codex release often, and CodeATC reads their session files. The fixtures run in CI, and `atcd` flags untested CLI versions ([README, "Agent support"](../README.md#agent-support)).
- **Claude wake-up depends on an undocumented line format.** The messaging socket is the main route; an `asyncRewake` hook and tmux typing remain as fallbacks ([messaging.md](./specs/messaging.md#claude-code)).
- **Subscription burn.** Limits are on by default, and the first autonomous runs of a project should use the `supervised` level.
- **Toolchain.** The module builds with Go 1.26 so that the `darwin/amd64` release binaries run on macOS 12. Go 1.26 stops receiving fixes when Go 1.28 ships; before then, either drop macOS 12 or build that one archive with Go 1.26 and the rest with a newer Go ([deployment.md, "Go version"](./specs/deployment.md#go-version)).
