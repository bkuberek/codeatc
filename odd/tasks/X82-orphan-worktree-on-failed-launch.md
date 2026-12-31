# X82 A failed launch leaves no orphan worktree

Branch `fix/x82-orphan-worktree`. Spec: terminal.md ("Launch flow").

## Scope

A launch that failed after step 4 of the launch flow (the tmux session could not be created or its pane read, the brief could not be written, the arguments were refused, no random session ID) kept the worktree it had just added. No `launches.json` entry recorded it, so no end-of-session cleanup or sweep ever removed it, the console never learned its path, and every later launch on the branch failed `worktree_failed` with "already used by worktree".

Now `prepareWorktree` says whether the launch added the worktree, and whether it made the branch too. Every failure in `openAndReport` goes through `failSpawn`, which removes an added worktree with `git worktree remove` (no `--force`) and deletes a branch the launch made with `git branch -d`, then reports the failure as before.

## Decisions

- Undo the add instead of running the three cleanup checks. Nothing ran in the worktree and its commits are the branch's, so the removal loses nothing; the checks would keep a fresh worktree of an existing branch with local commits (`unpushed`) and leave it orphaned again.
- No ledger entry and no `session.worktree_*` event: the console never heard of the worktree. A removal that fails names the worktree, its checkout and the command that removes it in the `spawn_failed` detail.
- A worktree the launch found already there (a lane's relaunch into its kept worktree) is the lane's and stays. A retried launch that added it before an `atcd` restart still owns it (see "Review fix").
- A Codex launch whose directory lock wait ends because `atcd` stops records no outcome; it is retried after the restart and reuses its worktree, so it is left alone.
- Kept local to `launch.go`, `git.go` and `worktree.go`; nothing depends on the per-lane cleanup lock of X80.

## Tests

- `TestASpawnFailureAfterTheWorktreeLeavesNoOrphan` (the Q2 hunt's test): failed on `main` (worktree left, next launch on the branch `worktree_failed`), passes now.
- `TestASpawnFailureLeavesAReusedWorktreeAlone`: a relaunch into a kept worktree with uncommitted work fails at spawn and the work stays.
- `go test -race ./internal/daemon/terminal/` passes; `golangci-lint` 0 issues.
- Stress: the two new tests with `TestAnInterruptedWorktreeThatPassesTheChecksIsRemovedAndTheLaunchGoesOn` and `TestABranchHeldByAnEndedLaneNamesItsLaneAndWorktree`, 20 runs each, `-race`, two loaded CPUs: 80 of 80 passed.

## Review fix

The review (APPROVE) asked for four follow-ups; each has a test that fails without its fix.

1. A session that may still run keeps its worktree. When `Open` returns an error (tmux may have run `new-session` before a chained `set-option` failed), or the pane cannot be read and `Close` fails too, `failOpened` lists the sessions and removes the worktree only when none carries the launch's `@lab_launch` and none has the session's name without one. Otherwise the worktree and branch stay, and the `spawn_failed` detail says the worktree is kept and why. `TestASpawnFailureKeepsTheWorktreeOfASessionThatMayRun` puts a tmux wrapper in front of the real tmux that fails `list-panes` and `kill-session`, or fails after `new-session`; before the fix both removed the worktree. A third case (`kill-session` works) checks the worktree still goes when the session is closed.
2. A retried launch removes what it added. Right after `git worktree add`, the journal records `worktree_added:<launch_id>` (`new_branch` or `branch`). A retry that finds the worktree (step 4 of Creation) and the key counts it as added, with the branch as the key says. A launch that reaches a spawn failure on retry never started a session (`checkLane` picks up a session of the launch and reports it instead), and the key names only this launch ID, so nothing else's worktree qualifies. A crash between the add and the journal write leaves the old gap, which is a few instructions wide. `TestARetriedLaunchRemovesTheWorktreeItAddedBeforeARestart` holds the Codex directory lock so the launch waits after its add, restarts `atcd` with the journal carried over, and fails the retry at the brief. It waits on the journal key, which the code before the fix never writes, so there it times out; a one-off variant that waited on the checked-out worktree instead showed the worktree and branch left behind before the fix.
3. A branch `git branch -d` refuses is named. `dropAddedWorktree` returns the error, and the detail says "the branch <b> it made was kept (<err>)", with why it matters. It still never uses `-D`. `TestASpawnFailureNamesTheBranchGitKept` reproduces the refusal: the fetch fails, so the base is a local `main` ahead of the checkout's `HEAD`.
4. Branch asserts. `TestASpawnFailureAfterTheWorktreeLeavesNoOrphan` now checks `refs/heads/lab/q2-orphan` is gone, and `TestASpawnFailureKeepsABranchThatWasThere` checks a branch that existed with a local commit keeps the branch and the commit.

Spec: terminal.md, "Launch flow" (the journal key, the session check, the kept branch) and "Worktrees", Creation step 4.

Checks: `go test -race ./internal/daemon/terminal/` and `./internal/daemon/` pass; `golangci-lint` 0 issues; stress on the six worktree spawn-failure tests (the four new, the two changed or guarding), 20 runs each, `-race`, two loaded CPUs: 120 of 120 passed.

## Not done

Q2 findings 1, 2 and 4 are other tasks.

## Merge with main (X80)

X80's per-lane cleanup lock and keyed-lock type landed on `main` first. The merge keeps both: `failSpawn`, `failOpened`, `sessionMayRun` and `dropAddedWorktree` as above, and `main`'s `lockWorktreePath`, which compares paths by the real path of their directory, so `dropAddedWorktree` takes the same worktree path lock as a removal and an add. `failSpawn` does not take the lane's cleanup lock: that lock serializes the child cleanups of a ledger entry (a managed stop, the start watch's dead-pane report, a cleanup retry), and a failed launch has no entry, stops no scope, and runs before any start watch of its launch. A relaunch's worktree that an older entry records was found there, not added, so the failure leaves it alone.
