---
status: queued
priority: 2
labels: [work-board]
depends_on: [G2]
---
# G4 Head commit with a stale badge

Specs: work.md, worker-protocol.md.

## Scope

Show an item's head commit (a ledger's Head column, or the branch tip of its session) with a stale badge when a ready or approved head is no longer the branch tip or its base moved. `atcd` reads branch tips from the checkout, only while someone looks.

## Steps

- [ ] Spec: where the head comes from, the stale rule, the read's cost
- [ ] atcd reads tips and bases for the items' branches
- [ ] Card and sheet show the head and the badge
- [ ] Tests on a fixture repository
