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
