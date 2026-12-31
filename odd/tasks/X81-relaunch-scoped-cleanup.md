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
- The console records the refusal's `session.worktree_kept` on the lane's row (`worktree_state` `kept`) while the relaunch runs, because `store.WorktreeOutcome` is not scoped to a generation. The relaunch's own end reports the worktree's outcome again. Scoping it is not a small change: the worktree is shared by the lane's generations, and a later sweep reports an earlier generation's worktree as removed, which a scoped update would drop.
- The daily sweep and atcd's start sweep are not refused while a launch of the lane is in progress; only the owner's removals are. The sweep removes only a worktree that passes all three checks, and a relaunch that reuses it takes the path's lock first, so it either reuses it before the sweep or adds it again after.

## Review fix

A review (`artifacts/X81/review.md` in the workspace) asked for changes. Main (X80's per-lane cleanup lock) was merged first: `reportDeadAtStartLocked` now calls `finishCleanupLocked` and then `cleanWorktree(..., e.LaunchID)`.

- **The stale-upkeep test was flaky (MUST).** It killed the relaunch's process while the relaunch could still be in its start watch, which the spec reports as `session.launch_failed` `exited_at_start`, not as an exit report, and it checked with two bare `Reap()` calls. It now waits for the relaunch's start watch to end (`r.settled`) and then waits on the condition: `Reap` until a `session.process_exited` is reported.
- **A forced removal checked the lane before it took its locks (SHOULD).** A removal that waited on the removal lock could delete the worktree of a relaunch that started meanwhile and reused it, because that reuse takes no lock and the live entry is written only once the CLI started. Now:
  - `removeRequested` reads the entry and checks it under `worktreeMu` and the path's lock (`removeRequestedLocked`, then `removeWorktreeLocked`).
  - It also refuses while a launch of the lane is in progress: `h.launch` counts its lane in `launching` from start to end.
  - A launch that finds its worktree already there decides to reuse it under the path's lock. So a launch is either in progress when the removal checks, or waits for the removal and finds the worktree gone, and adds it again.
- **A stop closed whatever entry the lane had after its event (SHOULD).** `stopManaged` now records the launch it ended, read under the lane's cleanup lock, in `stopResult.launchID`, and `stop` closes the entry only while it is still that launch's.
- **Nits.** A live entry of the same generation is refused with a detail that says its process is not seen to end yet, not that the lane runs again. The unlock's guard is covered again through an owner's removal by a new case, a record that names another path. Its live-entry guard is no longer reached by an owner's removal, which the refusal answers first. The store outcome stays lane-scoped (see Not done).

Tests, each failing without its fix (checked by reverting the fix locally):

- `TestAForcedRemovalWaitingForItsLocksSparesARelaunch` holds a forced removal before its locks, relaunches the lane into the worktree, then lets the removal go on: the worktree stays and the removal is answered `in_use`.
- `TestAForcedRemovalDuringARelaunchsStartIsRefused` holds a relaunch just after it decided to reuse its worktree, before its entry is live, and applies a forced removal: it is refused. With the re-check alone, without the in-progress guard, it fails.
- `TestAStopLeavesARelaunchsLiveEntry` holds a stop after it reported the end and closed the tmux session, relaunches the lane, then lets the stop close: the relaunch's entry stays live and its own end is reported.
- `TestTheInitializingLockIsLiftedOnlyForAnEndedLaneWithAWorktreeOnRecord`, new case "a record of another path": it fails when the unlock's path guard is removed.

Spec: terminal.md, "Worktrees" (the check under the locks, the launch in progress, a reuse under the path's lock) and "Launch flow" (a stop's close).
