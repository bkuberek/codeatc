# G30-E3b Economy mode: reviews sized to the task's risk

Branch `feat/economy-e3b`, on slice E1 (which carries E0 and E2). Proposal [0011](../../docs/proposals/0011-economy.md), slice E3, "Reviews sized to risk" (the first three rules; escalation and "two rounds, then escalate" are E3a). Specs: coordinators.md ("Work cycle" step 6, new "Review sizing", "Tier settings", "The brief"), roles.md ("Tiers", "The brief"), console-api.md (the economy keys, the Economy panel's Reviews group).

## Scope

- **Setting.** `review_sizing` in `projects.economy` (default `false`), registered from `internal/store/economy_review.go` beside E1's keys; no migration. `atc_project` shows it under `tiers`, and `atc project` adds a `reviews` line while it is on.
- **The reviewer's tier.** With it on, a launch of the role marked `reviews` with `for_lane` that names no tier takes the `for_lane` session's tier (`light`, `standard` or `deep`): a `coordinator_chooses` role runs at it, a role bound to a tier runs at it in place of its own, and a role bound to its own model and effort keeps them. A launch that names a tier keeps it, and the bound role's refusal of a tier that differs is unchanged. The session records the reason `review sizing: the tier of <handle>` unless the launch gave one.
- **The coordinator's brief.** With it on, work cycle step 6 ends with: ask for a review only once CI is green; the reviewer's tier (by how the reviewer is chosen and bound); and a fix round's range, `old_head..new_head`, unless the fix touched files the first review did not see. `.ReviewSizing` joins the brief's data.
- **The reviewer's brief.** With it on, the reviewer role's brief adds the range rule: review the range it is given, a fix round's range against the earlier review's findings, not the whole branch again.
- **Settings.** A Reviews group after Tiers in the Economy section: "Size reviews to the task", "Default: off", with help. Its key joins the same `economy` patch.

## Decisions

- **Only the role marked `reviews` follows the work's tier.** The proposal sizes reviews; other on-demand roles launched `for_lane` keep their resolution. A reviewing worker (no reviewer role) has no `for_lane`, so the brief tells the coordinator to launch it at the tier of the work it reviews.
- **A standing reviewer gets no tier sentence.** It is asked by message and never launched for a review, so only CI first and the fix range apply.
- **An owner's start follows the same rule.** The resolution is the role's, not the actor's, so the owner's start of the reviewer with `for_lane` is sized too; a tier the owner names still wins.
- **The tier reason is recorded** so the ledger can tell a sized review from one whose tier the coordinator chose.

## Tests

- `go test -race ./internal/store/ ./internal/console/coordinators/ ./cmd/atc/` on SQLite and Postgres, with local placeholder migrations for the numbers this base lacks (not committed).
- `TestReviewSizingFollowsTheReviewedLanesTier`: off nothing changes; on, an unbound reviewer of a light lane runs at light, a bound reviewer keeps its model and its refusal message, a reviewer bound to deep runs at light; off again, deep.
- Brief goldens: `review_sizing_reviewer_chooses`, `review_sizing_reviewer_bound`, `review_sizing_worker` and `role_reviewer_sizing`; every existing golden (sizing off) is unchanged.
- `node --test web/app/*.test.js` (`reviewsPatch`); browser `TestProjectReviewSizingSetting` (desk and phone) with the other Economy settings tests.

## Not done

- Escalation and "two rounds, then escalate" (`escalate_after_review_rounds`): slice E3a.
- The Economy preset that turns `review_sizing` on: slice E6.
- The console does not check CI or compute the fix's range itself: the coordinator does, from the brief.

## Review fix

A review asked for changes (one MUST, five SHOULDs). The branch also merges `feat/economy-e3a`, which it lacked: the Economy section now shows Escalation, then Reviews, and the coordinator's brief data carries both `.Escalation` and `.ReviewSizing`.

- **A supervised sized review is approved (MUST).** `roleRequest` checked a tier-bound reviewer's model and effort against its own tier before sizing, so the approval, which holds the sized model and effort, was refused on approve (`400 role reviewer binds effort to "high"`). Sizing now runs first, so the bound role is checked against the work's tier. The approval also holds the work's tier, and a launch that names the `for_lane` session's own tier is sized as well, so approving it sizes it the same way. Test: `TestASupervisedSizedReviewIsApproved` (bound to deep, and coordinator chooses), which failed before with the 400.
- **A named model wins (SHOULD 2).** A launch that names a model and no tier is no longer sized; the rest comes from the role, as before the setting. An effort alone is still sized and wins field by field. Step 6 and the `atc_launch` tier description say so. Test: `TestAModelOnlyReviewIsNotSized` (coordinator and the owner's `atc launch --role`), which failed before with tier light and `tier_override: [model]`.
- **CI first, where the repository has it (SHOULD 3).** Step 6 and coordinators.md take the qualifier the merge text already has.
- **Rewritten history (SHOULD 4).** The fix-range rule names the whole range again when `old_head` is not an ancestor of `new_head` (rebase or force-push). The reviewer reviews every change in the fix's range and checks that it addresses the earlier findings; it reviews the whole branch again when `old_head` is not an ancestor or is missing from its checkout. Goldens regenerated; every golden with the setting off is unchanged.
- **The start dialog (SHOULD 5).** The Launch dialog of an on-demand role gains a Tier select. Its blank choice names what the launch runs at ("The work's tier: Light" when the reviewer is sized to the chosen session, else the role's own tier), with a hint that says so; Light, Standard and Deep override it and are sent as `tier` (the start route already took it; roles.md now lists it). The role editor's tier help says a sized reviewer runs at the work's tier while review sizing is on. Tests: `reviewTier` in `roles.test.js`, and the browser test `TestReviewStartDialogShowsTheSizedTier` at 1440×1000 and 390×844.
- **Tests and text (SHOULD 6).** `TestTheOwnersReviewStartIsSized` (owner start with `for_lane`, then with a tier), `TestReviewSizingUnderAFixedTierAndAnUntieredLane` (`tier_choice: fixed`, and a `for_lane` session at none of the launch tiers). The `atc_launch` tier description no longer says an absent tier is always the project's default.
- **Not in this round:** whether sizing may lower a role bound to a higher tier (a deep-bound reviewer of a light lane). It still takes the work's tier, as decided; the owner will decide.
