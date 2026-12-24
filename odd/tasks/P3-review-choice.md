# P3 Review choice before coordinator merging

Branch `feat/settings-icons`. Specs: coordinators.md (review policy and brief), roles.md (The reviewer and merge_policy), data-model.md (Projects and Migrations), console-api.md (Projects and Project settings page).

## Scope

Let each project choose who approves work before the coordinator merges. A project may use its marked reviewer role, let the coordinator choose a reviewing worker's provider and model per review, or require the other provider. Every choice forbids self-review and retains approval verification and green CI where present.

## Decisions

Migration `0029_review_policy.sql` adds a checked, non-null `review_policy` column on both backends. Its database default is `other_provider` to preserve existing projects. Project creation explicitly defaults to `reviewer_role`; without a marked role, that policy falls back to `coordinator_chooses`. The API accepts all three choices, returns them to owner and agent clients, and records changes without writing on a no-op.

Reviewer-role policy respects the role's provider, model, lifecycle, and launch permissions. Standing reviewers are asked by message; an owner-started role remains owner-started. Coordinator choice uses a distinct reviewing worker, so it can choose a provider and model without overriding a role's bindings. Other-provider policy retains the previous requirement. These remain instructions in the coordinator brief; repository tools perform the merge.

Settings shows Review before merging directly under Merging only when the coordinator merges, with help for the selected choice. Hiding the field retains its saved value. The project summary describes the selected review policy. The CLI and MCP project data include the policy, and the CLI's text view prints it.

## Tests

- `node --test web/app/*.test.js`: 264 passed, including policy summary wording.
- `go test ./internal/store ./internal/console/coordinators ./cmd/atc ./internal/mcpserver`: passed on SQLite.
- Focused Postgres race tests cover migration of existing data, checked values and null refusal, explicit and default creation, API and agent-view round trips, no-op writes, brief selection and fallback, reviewer lifecycle, and CLI text. They pass against a disposable Postgres 16 database in tmpfs.
- Browser tests cover every saved choice, conditional visibility, placement below Merging, retention when hidden and saved, the project summary, Settings deep links, and desktop and phone screenshots. The icon and Work regressions also pass.
- `mise x golangci-lint@2.15.0 -- golangci-lint run`: zero issues. Hygiene runs after the commit before pushing.

## Not done

No repository merge automation or new provider access is introduced. The existing owner-merge behavior remains in place.

## Review fixes

V12b adds twelve complete golden briefs initialized with production's `setReviewPolicy`: each review policy, reviewer-role presence, and merge policy. Step 6 now respects a reviewer role's `coordinator_chooses` setting rather than always requiring its defaults. Spec wording distinguishes merge policy from reviewer selection and requires identity and selected-policy verification. Focused coordinator tests pass on SQLite; final validation is recorded in V12b.
