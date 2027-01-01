# I15b Economy slices E4, E3a, E3b, E5 and E6

Branch `feat/i15b-economy`, on `feat/i15a-economy`. The second of three stacked branches that carry the I15 integration; [I15a](./I15a-economy.md) says why there are three and what each selects for the stress gate. Specs: [proposal 0011](../../docs/proposals/0011-economy.md), data-model.md, coordinators.md, messaging.md, notifications.md, roles.md, console-api.md, metrics.md.

## Scope

This branch brings the rest of the economy slices: E4 (the budget guard, [G30-E4](./G30-E4.md)), E3a (escalation, [G30-E3a](./G30-E3a-escalation.md)), E3b (review sizing, [G30-E3b](./G30-E3b-review-sizing.md)), E5 (short contexts, [G30-E5](./G30-E5.md)) and E6 (the Models and tiers panel and its presets, [G30-E6](./G30-E6-economy-preset.md)). It keeps the integration's resolutions of their conflicts with main and with E2 and E1. The tree is the integration's tree after main merged in, minus the workstreams slices and X86, whose merges were reverted.

Its changed tests fit the stress gate in 6 chunks per backend against `feat/i15a-economy`.

## Migrations

| Number | Migration | Slice |
| --- | --- | --- |
| 0059 | `0059_escalated_from` | E3a |

E4, E3b, E5 and E6 add no migration.
