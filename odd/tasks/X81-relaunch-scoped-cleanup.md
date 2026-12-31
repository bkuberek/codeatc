# X81 Upkeep and forced removals act on a relaunched lane's live entry

Branch `fix/x81-relaunch-scoped-cleanup`. Specs: terminal.md ("Launch flow", "Worktrees", "Exit reports"), worker-protocol.md ("Desired state").

## Scope

A bug hunt of the daemon's terminal layer found two ways that cleanup reaches a lane's next launch. Both come from the same cause: `launches.json` holds one entry per lane, a relaunch replaces it, and cleanup and removal addressed the entry by lane only.

1. **A stale upkeep pass closed a relaunch's live entry.** The upkeep reads its entries, then reads the process table and lists the panes, which can take seconds. If the lane was relaunched in that time, the pass found no pane for the earlier, dead launch and ran `closeEntry` with its old copy. That marked the relaunch's live entry `closed` and could forget it. After that, nothing reported the relaunch's end: no `session.process_exited`, no worktree cleanup, and its dead pane was never closed.
2. **A forced worktree removal reached a relaunched, running lane.** The console keeps an owner's removal request in desired state until `atcd` answers it, and a relaunch did not drop it. `atcd` applied the request without looking at the lane, so `git worktree remove --force` could delete the directory that the relaunch, which reuses the worktree path, was running in.

The fix:

- `atcd`: closing, cleaning and forgetting an entry are scoped to the launch. They act only while the lane's entry still belongs to the launch they read, checked under the ledger's lock (`ledger.closeIf`, `ledger.forget(lane, launch)`). The worktree cleanup (`cleanWorktree`, `retainWorktree`) and its ledger writes (`kept`, `worktreeGone`, the `initializing` unlock) carry the launch ID too.
- `atcd`: a `worktree_removals` item is refused when the lane's entry is live, or belongs to a later generation than the item's. `atcd` removes nothing and answers `session.worktree_kept` with reason `in_use`, so the console's request is settled.
- Console: `pendingRemovals` drops a request whose lane is no longer the ended generation the owner asked about. A relaunch drops it, so it never reaches the new generation.

The hunt's findings 3 and 4 (an orphan worktree after a spawn failure, and retention left by a refused idle stop) belong to other tasks.

## Decisions

- **Launch-scoped helpers instead of a ledger keyed by launch.** Keying `launches.json` by launch would let a relaunch add an entry instead of replacing one. That changes the file format and every reader. The scoped helpers fix both findings with a local change, and they merge easily with the per-lane cleanup lock another branch adds to the same files.
- **A refused removal is answered `in_use`.** The console drops a request when a `session.worktree_kept` or `session.worktree_removed` arrives. Reporting the refusal as kept, with reason `in_use` (a session runs in the worktree), settles the request with an existing reason and no protocol change. The detail says the lane runs again.
- **The console drops the request on any change of the lane.** A request is dropped when the lane is not ended, its generation differs from the request's, or the lane is gone. The store's lane row is what a relaunch changes, whatever started it: the owner's route, a coordinator restart or a schedule.

## Tests

- `TestStaleUpkeepLeavesARelaunchedLanesLiveEntry` (`internal/daemon/terminal`, real tmux and Git) holds an upkeep pass in its process-table read, relaunches the lane, then lets the pass go on. On `main` the relaunch's entry is gone and its later exit is never reported. With the fix the entry stays live and the exit is reported.
- `TestForcedRemovalSparesARelaunchedLiveWorktree` (`internal/daemon/terminal`) applies a forced removal for generation 1 after the lane was relaunched into the same worktree. On `main` the running relaunch's worktree is removed. With the fix it stays, the removal is answered `in_use`, and the entry keeps its worktree record.
- `TestARelaunchDropsTheLanesPendingWorktreeRemoval` (`internal/console/terminal`): on `main` the removal is still in desired state next to the relaunch. With the fix it is dropped.
- `TestLedger` checks that `closeIf` and `forget` leave an entry of another launch alone.
- `TestTheInitializingLockIsLiftedOnlyForAnEndedLaneWithAWorktreeOnRecord`: its live-lane case now expects the new refusal (`in_use`, nothing touched, the lock kept) instead of Git refusing the locked worktree.
- `go test -race` of `internal/daemon/terminal` and `internal/console/terminal`, golangci-lint, and `make hygiene`.

## Not done

- A relaunch's `ledger.put` still replaces an earlier entry that holds a pending child cleanup (`CleanupPending`, `Scope`, `Children`). Only `PendingExit` is carried over, so those children are never cleaned. The hunt reported this as a variant of finding 1. Fixing it means either carrying them over or keying the ledger by launch.
- `atcd` checks the ledger, not the console's tmux server. A removal that arrives while a relaunch is between making its worktree and recording its live entry is not refused by this check. The console's drop on relaunch keeps such a removal out of the snapshots sent after the relaunch.
- The console records the refusal's `session.worktree_kept` on the lane's row (`worktree_state` `kept`) while the relaunch runs. The relaunch's own end reports the worktree's outcome again.
