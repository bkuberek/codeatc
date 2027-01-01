# G30-E3a Economy mode: escalation, not same-tier retries

Branch `feat/economy-e3a`, on slice E1 (which carries E0 and E2). Proposal [0011](../../docs/proposals/0011-economy.md), slice E3, first half ("Escalation, not retries", "Task cards a worker does not have to guess from"). Specs: coordinators.md (`atc_launch` in "Tools", "Work cycle", new "Escalation", "Task cards" and "Escalation settings", "The brief"), data-model.md (migration 0060, `session.launch_requested`), metrics.md ("Spend per task": `same_tier_retries`, `escalations`), console-api.md (session fields, launch routes, the Economy panel's Escalation group), worker-protocol.md (the directory).

## Scope

- **The launch.** `atc_launch {escalates, findings}` and `atc launch --escalates <lane> --findings-file <path>` name the failed attempt by lane ID or handle. Once the launch's tier is resolved, the console refuses a tier that is not above the failed lane's (`400 invalid`, "an escalation raises the tier; <handle> ran at standard"), an unknown lane (`404 not_found`), another project's lane or a coordinator (`400 invalid`), findings without escalates or over 3,072 bytes, and escalates on a role's launch.
- **The link.** Migration 0060 adds `sessions.escalated_from_lane_id` (a foreign key, `ON DELETE SET NULL`, with a partial index for that delete), set in the launch transaction and kept by a relaunch; `session.launch_requested` records `escalates`. An escalation takes the failed lane's `issue_ref` when it names none, and its findings go at the end of the opening prompt as the card's last section.
- **Show it.** The session JSON (`escalated_from_lane_id`, `escalated_from`), the session page (Escalated from, linked), the radar card ("escalated from <handle>"), `atc_sessions` (`escalated_from`) and `atc sessions` ("deep, escalated from <handle>" in the TIER column).
- **The ledger.** An attempt with `escalates` counts as an escalation; a later attempt at a tier the item already ran at, without `escalates`, as a same-tier retry. Each ledger session carries `escalated_from_lane_id`.
- **Settings.** `escalation` (`coordinator` default, `owner`, `off`) and `escalate_after_review_rounds` (default 2, 1 to 10), registered in `projects.economy` from `internal/store/economy_escalation.go` as E1 registers its keys; an Escalation group in the Economy section after Tiers, each with its default.
- **The brief.** Unless `escalation` is `off`: a Task cards section (the seven parts of the card, and "a light launch without Acceptance is not light") and an Escalation section (when an attempt fails, who picks the higher tier, `escalates` and `findings`, the console's refusal, a failed deep attempt to the owner, infrastructure relaunched at the same tier, same-tier retries counted). With `off` the brief is byte for byte the one before.

## Decisions

- **`off` leaves out the card's shape too.** The task asks that `off` render the brief exactly as before, so the Task cards section renders only with the escalation rule.
- **A lane with no tier ranks below light.** Lanes launched before E1 have no tier; any tier raises them, rather than refusing every escalation of an older attempt.
- **`tier_choice` fixed does not bind an escalation.** The proposal's `fixed` launches "every one without `escalates`" at the default tier, so an escalation may name a higher tier under it.
- **Escalation is for a worker's launch.** A role's launch has its own tier binding (roles.md, "Tiers"); `escalates` with a role other than `worker` is `400 invalid`.
- **The escalation inherits the failed lane's issue** when it names none, so the ledger finds it under the same item; one that names another issue keeps it.
- **The findings are appended by the console**, as a last section of the card that names the failed attempt and its tier, so a coordinator cannot lose them when it writes the card.
- **`escalates` takes a handle** as well as a lane ID, through `ResolveSession`, as other lane arguments do.

## Tests

- New: `TestAnEscalationRaisesTheTier` (coordinators: higher tier accepted and linked, the issue inherited, the findings in the prompt, `session.launch_requested` and the session JSON; the same, a lower and the default tier `400` with the message; an unknown lane `404`; another project's lane refused; findings rules; `tier_choice` fixed), `TestBriefEscalationGolden` (goldens `escalation_coordinator`, `escalation_owner`; `off` equal to `tiers_default.golden` byte for byte; the default renders the rule), `TestTheLedgerCountsSameTierRetriesAndEscalations`, `TestALaunchKeepsTheLaneItEscalates`, `TestEscalationSettings`, `TestLaunchEscalationFlagsAndTool` (flags, findings file, refusals before the call, the MCP schema), `TestSessionsShowAnEscalation`; node test of `escalationPatch`; browser `TestProjectEscalationSettings` and `TestRadarCardShowsTheEscalation` (desk and phone).
- `go test -race` on SQLite of `cmd/atc`, `internal/console/...`, `internal/store`, `internal/protocol`, `internal/integration`; `internal/store`, `internal/console`, `internal/console/{coordinators,messaging,metrics,terminal}` on Postgres 16 in tmpfs.
- Browser tests of the radar, Economy, Settings, tiers, ledger and digest; the stress gate (20 runs, `-race`, one CPU under load) for every new test.
- `golangci-lint run`, `node --test web/app/*.test.js`, `make hygiene`.

## Not done

- Review sizing (the reviewer's tier, CI first, fix-range reviews): slice E3b.
- The Work radar's item card ("2 attempts (light → standard) · 1 review"): with the Usage "Per task" tab, a later slice.
- The console does not detect a failed attempt itself; the coordinator does, by the brief's rule.

## Review fix

A review of the branch asked for these changes; each has a test that fails without the fix.

- **`escalates` with escalation off.** `escalates` lifted `tier_choice` `fixed` even when `escalation` was `off`, so a coordinator could get a deep launch for an unrelated item by naming any lane. The launch is now refused (`400 invalid`, "escalation is off for this project") when `escalates` is set and the setting is `off`, for a coordinator (in the tier check, before the launch queues) and for the owner (in the launch itself). Specs: coordinators.md, "Escalation".
- **The failed attempt must have ended, and be for the same item.** A live lane is refused ("stop it first"), and so is a lane whose `issue_ref` differs from the launch's when both name one. Without these, an escalation was a free tier raise under `fixed`, and could put two workers on one task. Specs: coordinators.md, "Escalation" (the list of refusals).
- **`ON DELETE SET NULL` and the foreign key are tested**, through retention's delete of the failed lane, on SQLite and Postgres (`TestRetentionClearsTheLinkToADeletedFailedLane`). It guards a regression, so it passes on the unfixed code.
- **The phone select** cut off its owner label; it reads "Ask me which higher tier". The browser test now checks that every option's label fits the select, at desk and phone size.
