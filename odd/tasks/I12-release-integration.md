# I12 Release integration

Branch `release/v0.12.0`. Specs: console-api.md ("Project settings page"), coordinators.md ("The brief"), roles.md ("The reviewer and merge_policy"), terminal.md (launch validation and slash commands).

## Scope

Merge the released main branch into the next release, keeping the project Settings improvements and the launch queue, launch effort, and radar review fixes. Restore the Codex lane discovery change in a separate revert commit for its follow-up review fixes.

## Decisions

General keeps the Goal field alongside the rebuilt Settings navigation, Repositories, Folders, and Notifications panels. Coordinator retains the rendered brief preview, custom opening prompt label, replacement warning, and accessible warning association.

The brief combines per-project reviewer selection with branch reviews at an exact commit. Every policy forbids self-review. A project landing without pull requests must authorize that workflow; its reviewer answers for `<branch>@<sha>`, and the coordinator checks the assigned reviewer and unchanged head. Only an authorized coordinator merge may fast-forward the default branch; a changed head or non-fast-forward needs another review. Golden briefs were regenerated and their diff read deliberately.

Migrations remain contiguous through 0029; no migration is added by the integration.

## Tests

- Node UI tests: all 269 passed.
- Coordinator brief tests and golden regeneration passed; regression assertions cover review selection and exact commit approval together.
- Lint: zero issues.
- Full race-enabled SQLite and Postgres Go suites and browser suite are run for this integration and again after the discovery follow-up. Postgres uses a disposable tmpfs-backed container.
- Browser screenshots capture General with Goal, Coordinator, and brief preview at desk and phone sizes.
- Hygiene is checked after committing, before pushing.

## Not done

The restored discovery change's macOS executable resolution and wrapper restrictions belong to X2. This task does not publish a release or open a pull request.
