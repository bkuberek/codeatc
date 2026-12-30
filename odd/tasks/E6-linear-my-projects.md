# E6 Linear scoped to my projects

Branch `feat/linear-my-projects`. Specs: work.md ("Linear", "Trackers"), coordinators.md, console-api.md, data-model.md.

## Scope

Add Linear's `mine` scope: projects led by or including the API-key viewer, across teams, and only their issues. Settings also accepts several explicit project UUIDs and an assigned-to-viewer restriction. The Work page groups issues by Linear project in columns, lists, and radar sectors. Existing team and single-project settings remain supported. The coordinator brief describes the selection and reuses `Name (UUID)` from a matching open Work snapshot, without a new read or cache; only when no snapshot exists does it ask the coordinator to resolve names with its own tools.

## Decisions

- Explicit project UUIDs intersect `mine` when combined; assignment narrows further. No option broadens the selection.
- Resolve viewer membership anew for every snapshot and detail, with per-read scope state. Leaving a project removes its issues and refuses details. Empty membership never falls back to team or workspace issues.
- Page projects 25 at a time, with a 100-project budget that fails closed; keep the existing shared 500-issue cap, open-first ordering, credential rules, rate limits, and bounded relation queries. Invalid, repeated, duplicate, or excessive project pages fail closed.
- Canonicalize effective project UUIDs to lowercase and reject mixed-case duplicates without mutating caller configuration.
- Add bounded project ID/name metadata to work items for grouping. Credentials and issue data are not stored in the console.
- Migration `0046_linear_scope.sql` permits a NULL Linear tracker reference; application validation still requires a team for legacy team scope. It follows the separately allocated migration 0045.

## Tests

- Recorded GraphQL fixtures cover viewer membership across teams, project pagination, empty membership after leaving, refused out-of-scope details and assignees, and explicit-project intersection.
- Protocol tests cover optional references, project limits, case-insensitive duplicate UUIDs, canonical UUID comparison, metadata bounds, and refusing Linear-only options for other tracker kinds.
- The real credential-bound client tests permit only the four compiled read queries; arbitrary queries and mutations remain refused.
- Migration tests preserve existing project settings and incoming foreign keys while enabling NULL Linear references.
- Browser tests cover desktop/phone Settings round trips and project grouping in columns, lists, and radar. No real Linear key is used.

### Commands and results

- Go 1.26.12, `go test -race` with a disposable HOME: complete protocol, Linear, daemon work, console work, and coordinators packages passed. The coordinator package was rerun after cached-name changes.
- SQLite's complete store package passed in an isolated comparison: 378.388 seconds versus 344.105 seconds on the base (9.96% overhead), both with an empty local prerequisite. Later runs with P7's exact machine-column prerequisite reached the unchanged 10-minute package limit under CPU contention. The coordinator accepted this limitation and will rerun the store package on Linux before the PR.
- The complete `cmd/atc-tower` package ran. `TestSetupLeavesAUnitItDidNotWrite` and `TestSetupRefusesTheNameOfALiveMachine` fail identically on the base on macOS: these fixtures assume systemd paths/state. They were not changed.
- `node --test web/app/*.test.js`: all 406 tests passed.
- Chrome stable with `-race -tags browser`: the new Linear tests passed at desktop and phone sizes; the existing Work, owner-blocker, GitHub, GitLab and Jira browser area passed as well.
- `make stress`: the primary selection passed 320 top-level runs, including 40 Chrome runs. A canonical supplemental plan passed another 240 runs, including 20 migration runs with P7's exact prerequisite, UUID-case coverage, and legacy reader coverage. Every selected test ran 20 times with `-race` and two CPU loaders; macOS uses the documented no-`taskset` fallback. No test deadline was increased.
- `make lint` with golangci-lint 2.15.0 and `make hygiene` passed.

## Not done

No tracker writes, OAuth support, background polling, or console API calls to Linear. Postgres tests were not run because the local Docker daemon was unavailable; CI must cover that backend. Migration 0045 must land before 0046. Local prerequisite stand-ins used for tests are not part of this change. The Linux store check remains with the coordinator as described above.

## Review corrections

Legacy team and singular-project configurations no longer emit project grouping fields or consult cached project names for briefs. Scoped project discovery excludes completed and canceled projects and reports a named project-limit error. Snapshot names are length-limited, quoted tracker data in briefs. Project radar sectors use seven projects and an overflow sector; empty selected lanes show the UUID without its internal prefix.

Regression coverage includes the legacy brief, escaped hostile names, the project-limit message, legacy snapshot fields, and the radar sector cap.

Review validation: JavaScript suite and Linear reader race tests passed. The coordinator package and Work/radar Chrome run hit the default ten-minute package timeout on this machine. Lint reported zero issues but exited with its timeout error. These gates need a successful rerun before merge; no timeout was increased.
