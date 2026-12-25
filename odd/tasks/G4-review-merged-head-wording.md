# G4 Explain merged heads with absent branches

Branch `fix/v13-review`. Spec: [work.md](../../docs/specs/work.md#head-commit-and-stale-review).

## Scope

Give a ready or approved item a specific explanation when its branch is absent locally and its recorded head is already merged into the base branch.

## Decisions

After the existing comparison finds that the base advanced beyond the recorded head, compare the opposite ancestry direction for a missing local branch. A proven merged head gets wording that names both the merge and the absent branch. The extra comparison shares the existing per-read cache and 128-comparison budget. Tracker state, stale classification, and read-only Git behavior remain unchanged.

## Tests

The real-Git fixture fast-forwards the task into the base, advances the base again, deletes the task branch, and checks the explanation. The work package is tested with race detection.
