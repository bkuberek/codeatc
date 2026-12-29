# G30 Economy mode proposal

Branch `design/economy`. Proposal: [0011-economy.md](../../docs/proposals/0011-economy.md). Specs read: coordinators.md, roles.md, messaging.md, metrics.md, terminal.md ("Launch effort"), work.md ("The work item"), console-api.md ("Settings", "The radar").

## Scope

A design for the owner's approval, no code: how CodeATC spends the fewest credits per task done right on an install with limited subscription budgets. It covers where credits go today, tiers of provider, model and effort per project, avoiding rework, a quiet coordinator, a headroom guard, short contexts, Settings and UI, migration in slices E0 to E6, and three decisions for the owner, which the owner settled on 2026-12-28 as the proposal's Decision records. The specs change slice by slice.

## Decisions

- The goal is the lowest expected cost of a task including rework, so the proposal gives a break-even formula for a cheaper tier and makes the ledger of E0 the basis for tuning defaults.
- Cost is reported in two units: the API-equivalent estimate the console already computes, and the subscription windows' own points, because neither provider publishes how a plan weighs tokens.
- The numbers come from token counts in one worker machine's transcripts (no content read) and from the live sessions' context use; coordinator turns are estimated from their context size, and E0 measures them.
- Bound roles keep their provider, model and effort and refuse a tier that conflicts with the binding; `coordinator_chooses` roles resolve an explicit value, then the tier, then the role's own.
- No model version in code: the preset uses the Claude CLI's family aliases and, for Codex, the installed CLI's model list ranked by the price table, from a dated data file.

## Tests

None: the change is one proposal document. `make hygiene` passed.

## Not done

The specs and the code, which follow the owner's decisions in slices E0 to E6.
