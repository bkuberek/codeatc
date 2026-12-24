---
status: queued
priority: 2
labels: [trackers]
depends_on: [E1]
---
# E2 Linear tracker

Specs: proposal 0003 ("Linear"), work.md.

## Scope

The `linear` tracker kind over Linear's GraphQL API with a read-only key. It reuses E1's reader interface, credential file and Settings.

## Steps

- [ ] Spec: the state types mapping, rate limits, the key file
- [ ] Reader with recorded fixtures; relations as blockers
- [ ] Brief fragment and issue/branch patterns
- [ ] A supervised coordinator cycle on a test team
