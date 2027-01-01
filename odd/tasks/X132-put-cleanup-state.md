# X132 Ledger put keeps cleanup state

Branch `fix/x132-put-cleanup-state`. Spec: terminal.md ("Stop", "A pending cleanup outlives a new entry").

## Scope

`atcd`'s launch ledger (`launches.json`) holds one entry per lane, and `put` replaced it whole, keeping only an exit report not yet journaled. A launch's child cleanup state (its scope, its retained children and the pending mark a failed stop leaves) was lost whenever an entry was written again:

- A launch picked up after an `atcd` restart (`reportRecovered`) rewrote its own entry without the scope, children or pending mark already recorded.
- A new launch of the lane (`h.launch`, `reportRecovered`) replaced the entry of an earlier launch whose stop had failed to end its children. The earlier launch's pending cleanup was gone: its orphaned children kept running, possibly in the worktree the new launch reuses, and nothing retried them.

`put` now keeps both. A rewrite of the same launch keeps its scope, merges its retained children (bounded as before) and keeps the pending mark; the manual copy the start watch made for this is gone. A new launch keeps the earlier launch's pending cleanup in `earlier_cleanups`, which upkeep retries as a `kill` on every pass. `recoverInterruptedWorktree`'s `put` only runs when the lane has no entry, so it has nothing to keep.

## Decisions

- An earlier launch's cleanup is kept as its own record (launch ID, generation, pane process, scope, children) rather than merged into the new launch's fields: ownership is per launch (the markers carry the generation, the scope is the launch's pane scope), so mixing them would let one launch's cleanup act on the other's processes.
- An earlier cleanup never keeps the new launch's own scope, so it can never stop the new launch's scope as a unit.
- Upkeep retries earlier cleanups whatever the new launch's state, because a relaunch can run for hours. The new launch's exit report and worktree cleanup also wait for them, as they wait for its own pending cleanup: the orphans may run in that worktree.
- An entry holding an earlier cleanup is never forgotten; a closed entry kept only for one is forgotten once it succeeds. An interrupted worktree of such a lane is left alone, as for the lane's own pending cleanup.
- Review fixes:
  - Upkeep skips the earlier cleanups of a lane being stopped. The stop holds the lane's cleanup lock for its whole run (up to `StopGrace` plus the kill waits), so the whole upkeep pass blocked behind it; the stop's `closeEntry` runs the earlier cleanups itself.
  - `finishCleanup` of a stale copy of a launch that a relaunch replaced returns once the carried earlier cleanups succeed. It used to run the same cleanup again from the stale copy, with that copy's scope, which skipped the "never the new launch's own scope" guard.
  - A lane whose earlier cleanup failed in a pass is not tried again in the same pass, so a stuck lane costs one `KillWait` per pass, not two.
  - `earlier_cleanups` keeps at most 8, oldest first; `put` drops the oldest beyond that and logs an error naming the lane and the launch.
  - A rewrite of the same launch merges its retained children with the old record first, so the bound drops the new reading's, not the reparented ones ancestry cannot find again.

## Tests

- `TestPutOfTheSameLaunchKeepsItsCleanupState` and `TestFinishCleanupRunsTheEarlierLaunchsPendingCleanup` fail on `main` (a copy without the new field's assertions: the rewritten entry lost its scope, children and mark; the earlier launch's child was never signaled).
- `TestPutOfANewLaunchKeepsTheEarlierPendingCleanup` (through a reopened `launches.json`, across a third launch, and `forget`), `TestUpkeepRetriesEarlierCleanupsOfALiveLaunch`, and a new case of `TestAnInterruptedWorktreeOfALaneThatHasNotEndedIsLeftAlone` need the new field, so they do not build on `main`.
- `TestUpkeepLeavesTheEarlierCleanupsOfALaneBeingStoppedToTheStop` and `TestFinishCleanupOfAStaleCopyOfAReplacedLaunchRunsItsCleanupOnce` fail without their fixes (the upkeep waited for the stop; the stale copy stopped the new launch's scope). `TestPutKeepsTheNewestEarlierCleanups` covers the bound and its log.
- `go test -race ./internal/daemon/terminal/`, the stress gate (20 runs under load) for the new tests, lint and `make hygiene`.

## Not done

A process that ends on its own, without a stop, still leaves its detached children running, as the spec's limits say.
