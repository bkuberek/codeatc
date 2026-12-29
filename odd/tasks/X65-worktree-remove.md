# X65 Recover interrupted worktrees and retry kept removals

Branch `fix/x65-worktree-remove`. Spec: terminal.md ("Worktrees", "Failure cases").

## Scope

A `git worktree add` that an `atcd` restart interrupts leaves a worktree that Git holds locked with the reason `initializing`. Cleanup could not remove it, because `git worktree remove` refuses a locked worktree, and a relaunch of the lane could run in a half-made worktree. This task makes `atcd` recover those worktrees, safely, and makes the failures it reports usable:

- Cleanup lifts the exact `initializing` lock of an ended lane's recorded worktree under the current worktree root, after the three safety checks pass, then removes the worktree as usual. Any other lock keeps the worktree, locked.
- A launch that finds its worktree locked as `initializing` never runs in it. It runs the same cleanup. A removed worktree lets the launch go on and add a new one; a kept one fails the launch with the worktree's path, the reason it was kept and the steps (inspect it, `git worktree unlock <path>`, remove it or commit and push).
- A launch whose branch is checked out at the worktree of an ended lane of this `atcd` names that lane and path, and says how to free the branch.
- Git runs with `LC_ALL=C` and without `LANGUAGE`.
- Failures to remove a worktree log a redacted, bounded detail.

The worktree sweep still runs at the start of `atcd` and daily, as before. Running it on every reap (every 15 seconds) would check each worktree kept on purpose again and emit a `session.worktree_kept` event each time. The start sweep and the launch-time check recover an interrupted worktree. Worktrees already kept are left to their owner to review and unlock.

## Decisions

- **Git decides what holds a branch.** The launch runs `git worktree add` and reads its refusal; it does not consult the ledger first. A ledger entry can be stale: the owner may have removed the worktree it records, which is what the kept report asks for. Only when Git names the path that holds the branch does `atcd` look for an ended lane with that worktree on record. The lane being launched is never that lane, and a live lane, a worktree `atcd` does not know or a failure of another kind keeps Git's own error.
- **A kept interrupted worktree is never reused or forced.** Cleanup keeps one with uncommitted work, commits on no remote, an incomplete checkout (which shows as changes) or a process working in it, and leaves its lock in place. Every relaunch fails the same way until the owner acts. A coordinator is not restarted after `worktree_failed`, so the owner restarts it after fixing the worktree.
- **A removed interrupted worktree lets the launch go on**, instead of failing with a request to retry: the path is free, and a new worktree is exactly what the launch wants.
- **The lane's ledger entry is updated, never replaced.** A retained worktree, a pending child cleanup, the children and an exit report not yet journaled stay. A lane whose earlier launch is live, whose child cleanup is pending or whose exit report is not journaled keeps its worktree untouched: the launch fails and asks to launch again once that is over.
- **The unlock has narrow conditions**: the lane has ended, the ledger records a worktree at that exact path, the path is below the current worktree root, the lock reason is exactly `initializing`, and the three checks passed. A removal that fails after the unlock locks the worktree again with the same reason.
- **One lock for each worktree path** serializes a removal and the `git worktree add` of a launch at that path, so a removal never finds an add half done and never unlocks the lock Git holds during an add. A lock held for one path does not delay the removal of another.
- **English Git messages.** Git translates the lock reason and its errors. The Git commands of the worktree, clone and checkout flows run with `LC_ALL=C` and without `LANGUAGE`, so the comparison with `initializing`, the reading of a clone's progress and the refusal that names a path do not depend on the owner's language.
- **Redact, then cut.** The detail of a kept worktree has credentials redacted before it is cut to 2 KiB, in the event and in the log, so a cut cannot split a credential into a form no pattern recognizes.

## Tests

Real Git and tmux, in disposable directories, wait on conditions:

- `TestInitializingWorktreeLockIsRecovered`, `TestAWorktreeLockedForAnotherReasonIsKept` (the lock and its reason stay), `TestAnInterruptedWorktreeThatPassesTheChecksIsRemovedAndTheLaunchGoesOn`.
- `TestAnInterruptedWorktreeThatCleanupKeepsFailsEveryLaunchAndStaysLocked`: uncommitted work, an incomplete checkout and an unpushed commit; two launches fail with the steps, the lock and the files stay.
- `TestAnInterruptedWorktreeKeepsWhatTheLedgerRecordsOfTheLane` and `TestAnInterruptedWorktreeOfALaneThatHasNotEndedIsLeftAlone`.
- `TestTheInitializingLockIsLiftedOnlyForAnEndedLaneWithAWorktreeOnRecord` and `TestTheInitializingLockOfAWorktreeOutsideTheRootIsNotLifted` (a path beside the root, a link out of it), with `TestTheWorktreeRootGate`.
- `TestAFailedRemoveAfterTheUnlockLocksTheWorktreeAgain` (a Git that refuses `worktree remove` and runs everything else) and `TestAKeptWorktreeReportsALockReasonWithoutACredential`, with `TestTheKeptDetailIsRedactedBeforeItIsCut`.
- `TestARelaunchStartsAfterTheOwnerRemovedTheKeptWorktree`, `TestALaunchOnTheBranchOfAWorktreeTheOwnerRemovedStarts`, `TestABranchHeldByAnEndedLaneNamesItsLaneAndWorktree`, `TestABranchHeldByAWorktreeAtcdDoesNotKnowKeepsGitsError`, `TestAnAddFailureNamesAnEndedLaneOfThisAtcdAndNoOther`.
- `TestGitCommandsRunWithEnglishMessages`, `TestGitEnvMakesGitSpeakEnglishAndNeverAsk` and `TestOneLockForEachWorktreePath`.

## Not done

The removal of an interrupted worktree is verified on macOS only; Linux runtime verification belongs to CI. Git's refusal text for a branch checked out elsewhere differs between versions (`checked out at` and `used by worktree at`); both are read, and a wording that matches neither keeps Git's own error. A worktree whose directory the owner deleted without `git worktree remove` stays registered; Git then refuses the branch until `git worktree prune`, and the launch reports Git's error.
