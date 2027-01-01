# I15a Economy slices E2 and E1

Branch `feat/i15a-economy`, on main. The first of three stacked branches that carry the I15 integration: this one, `feat/i15b-economy` and `feat/i15c-workstreams`. The third holds the integration's full record, [I15-economy-workstreams-integration.md](./I15-economy-workstreams-integration.md). Specs: [proposal 0011](../../docs/proposals/0011-economy.md), data-model.md, coordinators.md, messaging.md, roles.md, console-api.md.

## Scope

This branch brings two economy slices onto main: E2 (the quiet coordinator: `projects.economy` and the digest, [G30-E2](./G30-E2.md)) and E1 (tiers, [G30-E1](./G30-E1.md)). It keeps the integration's resolutions of their conflicts with main. E4, E3a, E3b, E5 and E6 follow on `feat/i15b-economy`. W2, W3a, W3b, W4a and X86 follow on `feat/i15c-workstreams`.

The tree is the integration's tree after main merged in, minus the later slices: their merges were reverted in reverse order. Each reverted conflict kept main's side and removed only the slice's own lines.

## Why three branches

The CI stress gate plans the changed tests of a pull request against its base in at most eight chunks per backend ([deployment.md, "Pull-request stress gate"](../../docs/specs/deployment.md#pull-request-stress-gate)). The integration as one branch needs fifteen. Against its own base, each branch fits. `scripts/stress.sh -direct -b <base> -list`, then `stresscheck plan`, with the durations CI measured for these tests and main's:

| Branch | Base | Slices | Chunks per backend |
| --- | --- | --- | --- |
| `feat/i15a-economy` | main | E2, E1 | 7 |
| `feat/i15b-economy` | `feat/i15a-economy` | E4, E3a, E3b, E5, E6 | 6 |
| `feat/i15c-workstreams` | `feat/i15b-economy` | W2, W3a, W3b, W4a, X86 | 4 |

## Migrations

Main ends at 0056 (`0056_worker_cap_ceiling`, X166), so this stack starts at 0057, in both dialect directories.

| Number | Migration | Slice |
| --- | --- | --- |
| 0057 | `0057_quiet_coordinator` | E2 |
| 0058 | `0058_tier_reason` | E1 |

## Main since the split

Main gained X166 (the worker cap ceiling, migration 0056) after the split and merged in. Its conflicts keep both sides: data-model.md's projects table has E2's `economy` beside X166's relaxed `max_workers`, and `projects.js` and its tests keep E2's and E1's patches beside X166's worker cap checks. X166's `TestMigration0056DropsTheWorkerCapBoundAndKeepsTheRows` stops the schema at 0056 while the store reads columns that later migrations add, so it adds `columnsAfterStreams` after opening and drops them before it migrates, as the workstreams migration test does.

## Tests

Go 1.26.12 on macOS under a temporary HOME; Postgres 16 with its data directory in tmpfs.

- `go build ./...`, `go vet`, `node --test web/app/*.test.js` (576 tests) and `make hygiene` pass.
- `go test -race -count=1 -timeout 45m` on `internal/store/...`, `internal/console/...`, `internal/daemon/work/...`, `internal/integration` and `internal/protocol`, on Postgres: every package passes except `internal/console/terminal`, `internal/integration` and `internal/daemon/work/files`, which fail the same way on main on this machine (real tmux and process tests, and a path longer than macOS allows). On SQLite, run beside the Postgres suite, the same packages also hit timeouts and timing limits of this loaded machine; `TestMigration0056DropsTheWorkerCapBoundAndKeepsTheRows` and the workstreams migration test pass on both backends after the fix above.
- No test changed here waits on processes, tmux, a browser, timers or concurrency, so the stress gate does not apply to them.
