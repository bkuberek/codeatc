# E3 YouTrack tracker

Branch `feat/youtrack-tracker`. Specs: [work.md](../../docs/specs/work.md#youtrack)
and [proposal 0003](../../docs/proposals/0003-trackers-and-work.md#youtrack).

## Scope

Add the `youtrack` tracker reader, project Settings fields, coordinator brief, and
issue/branch validation. The reader lives in `internal/daemon/work/youtrack` and
joins the existing Work relay through the shared API snapshot adapter; API
reads require no local checkout. It uses E1's shared
credential loader, HTTPS client, validation registration, and migration 0031;
this task adds no migration.

## Decisions

- The reference is the project's uppercase short name. The configuration names
  the exact HTTPS instance URL and a machine-local token file. Credentials stay
  on the tracker machine and must match the instance and tracker kind. A permanent
  token must belong to a read-only account because its scope alone cannot enforce
  read-only access.
- Map the State bundle value, including its resolved flag, rather than infer
  completion from a translated label. Owner state overrides take precedence.
- Interpret dependency links by their direction and label. Unresolved linked
  issues outside the fetched page or project still block readiness. Resolved
  links and inverse links do not block.
- Read at most 500 issues with explicit fields and offset paging, advancing by
  the number actually returned. Reject repeated IDs rather than repeat a page.
  Keep descriptions out of snapshots. Detail requests validate the issue's
  project before and after the request.
- Poll once a minute and cache snapshot reads for that interval so refreshes do
  not bypass it. Respect the shared client's rate-limit retry time. Return only
  fixed public errors and preserve the relay's last good snapshot after failures.
- The coordinator claims and resolves through its own YouTrack tools. Workers
  report with `atc_progress`; branches use the lowercase issue key, such as
  `lab/prj-12`.

## Tests

- Focused Go tests cover the representative REST fixtures, State overrides,
  direction and resolution of dependencies, cross-project blockers, paging and
  the cap, bounded and redacted failures, token rotation and instance binding,
  snapshot throttling, validation, and the adapter.
- A golden brief test covers a supervised project. A test project exercises
  supervised launch, owner approval, the resulting issue/branch, progress
  milestones, and an idempotent launch retry. Launch and approval use console and
  daemon clients; progress milestones use the store contract.
- Before the shared adapter rebase, `go test -race -p 2 -timeout 20m ./...`
  under a temporary home: every package passes except the known local `TestInstallScriptShellcheck` failure, where the
  machine's shellcheck shim cannot resolve its tool. The detached runner records
  exit code 1. No tracker test fails.
- After the final shared adapter rebase, targeted race checks pass for API
  readers, protocol validation, the coordinator, and terminal launch validation,
  including a reader with no local checkout.
- `node --test web/app/*.test.js`: 288 tests pass on the final tree.
- The full browser suite passes with exit code 0 after the shared adapter rebase.
  Focused race checks and desktop/phone YouTrack browser checks pass again
  after taking the shared lint fix and combined Settings groups.
- `mise x golangci-lint@2.15.0 -- golangci-lint run`: passes on the final tree.
- Desktop and phone browser tests save, reload, and verify YouTrack Settings and
  capture screenshots at 1440 × 1000 and 390 × 844. They wait on conditions.

## Not done

No live YouTrack account was used. The checked-in REST fixture contains invented
issues in the documented response shape; HTTP tests use injected transports.
The supervised test exercises CodeATC's approval flow without starting a real
agent or writing to an external tracker.
