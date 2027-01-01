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

Main ends at 0055. Its next number, 0056, belongs to another change, so this stack starts at 0057, in both dialect directories.

| Number | Migration | Slice |
| --- | --- | --- |
| 0057 | `0057_quiet_coordinator` | E2 |
| 0058 | `0058_tier_reason` | E1 |

The runner refuses a gap: until 0056 is on main, the store's tests on this branch need a local 0056.
