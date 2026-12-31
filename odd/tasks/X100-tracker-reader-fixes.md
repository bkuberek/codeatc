# X100 Tracker reader fixes

Branch `fix/x100-tracker-readers`. Specs: work.md ("Relay", "GitHub", "GitLab", "Linear", "Beads").

## Scope

Four tracker-reader bugs found by a bug hunt of the Work board:

- **Beads detail listed closed blockers.** `Item` put every `blocks` or `waits-for` dependency into `blocked_by`, while the snapshot kept only open ones, so the card and the sheet disagreed. `bd show` writes each dependency with its `status` and `close_reason`; the detail now maps them as the snapshot does and drops done and canceled blockers.
- **GitLab reported a guess as exact.** Without an `X-Total` header the `dropped` count is a guess, yet `dropped_lower_bound` stayed false. The issue pass now says when any part of the count was guessed, and the snapshot sets the flag. The relay's snapshot hash now includes `dropped_lower_bound`, so a change of the flag alone sends a frame.
- **GitHub detail could return another repository's issue.** The item is now checked against the requested ID (case ignored); a mismatch is `not_found`.
- **Linear paged through empty pages.** A page that promises another but adds no new issue now fails the read, and a pass is bounded to `500 / 25 + 1` pages instead of 500.

Left to other tasks: the rest of the hunt's findings.

## Decisions

- GitLab: the flag is set when `X-Total` is missing at the scan budget, or when the "another page exists" guess adds one. Exact totals stay exact.
- Linear fails closed on a no-progress page, as it already does for a repeated cursor.

## Tests

Each fix has a test that fails on `main` and passes now: `TestBeadsDetailListsOnlyOpenBlockers` (a stand-in `bd` answers `show` with recorded JSON, so it runs in CI, which has no `bd`), `TestDroppedWithoutTotalsIsLowerBound` with a control for an exact total, `TestDetailRejectsForeignRepositoryResponse` (asserts the `not_found` code), `TestEmptyPagesFailFast`, and `TestARelaySendsWhenOnlyTheLowerBoundFlagChanges` (relay: a read that flips only `dropped_lower_bound` sends a second frame; it gets none with the old hash). `go test -race ./internal/daemon/work/...` passes.

## Not done

Nothing known.
