# X82 A failed launch leaves no orphan worktree

Branch `fix/x82-orphan-worktree`. Spec: terminal.md ("Launch flow").

## Scope

A launch that failed after step 4 of the launch flow (the tmux session could not be created or its pane read, the brief could not be written, the arguments were refused, no random session ID) kept the worktree it had just added. No `launches.json` entry recorded it, so no end-of-session cleanup or sweep ever removed it, the console never learned its path, and every later launch on the branch failed `worktree_failed` with "already used by worktree".

Now `prepareWorktree` says whether the launch added the worktree, and whether it made the branch too. Every failure in `openAndReport` goes through `failSpawn`, which removes an added worktree with `git worktree remove` (no `--force`) and deletes a branch the launch made with `git branch -d`, then reports the failure as before.

## Decisions

- Undo the add instead of running the three cleanup checks. Nothing ran in the worktree and its commits are the branch's, so the removal loses nothing; the checks would keep a fresh worktree of an existing branch with local commits (`unpushed`) and leave it orphaned again.
- No ledger entry and no `session.worktree_*` event: the console never heard of the worktree. A removal that fails names the worktree, its checkout and the command that removes it in the `spawn_failed` detail.
- A worktree the launch found already there (a retried launch, a lane's relaunch into its kept worktree) is the lane's and stays.
- A Codex launch whose directory lock wait ends because `atcd` stops records no outcome; it is retried after the restart and reuses its worktree, so it is left alone.
- Kept local to `launch.go`, `git.go` and `worktree.go`; nothing depends on the per-lane cleanup lock of X80.

## Tests

- `TestASpawnFailureAfterTheWorktreeLeavesNoOrphan` (the Q2 hunt's test): failed on `main` (worktree left, next launch on the branch `worktree_failed`), passes now.
- `TestASpawnFailureLeavesAReusedWorktreeAlone`: a relaunch into a kept worktree with uncommitted work fails at spawn and the work stays.
- `go test -race ./internal/daemon/terminal/` passes; `golangci-lint` 0 issues.
- Stress: the two new tests with `TestAnInterruptedWorktreeThatPassesTheChecksIsRemovedAndTheLaunchGoesOn` and `TestABranchHeldByAnEndedLaneNamesItsLaneAndWorktree`, 20 runs each, `-race`, two loaded CPUs: 80 of 80 passed.

## Not done

Q2 findings 1, 2 and 4 are other tasks.
