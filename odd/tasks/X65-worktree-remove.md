# X65 Retry ended worktree cleanup

Branch `fix/x65-worktree-remove`. Spec: terminal.md ("Worktrees").

## Scope

Retry ended lanes' worktree cleanup on each reap, even when no live panes remain. Preserve Git locks and all existing process, uncommitted-change and unpushed-commit checks.

## Decisions

A clean stopped worker's worktree can still have Git's "initializing" lock. Normal removal refuses a locked worktree. Earlier logs omitted the Git error and subsequent reaps never revisited closed entries; cleanup waited until restart or the daily sweep.

Log bounded, credential-redacted removal details alongside the kept reason. A launch whose branch belongs to an ended ledger entry identifies its lane and path and tells the caller to review and remove it, explicitly unlocking first if necessary. After the normal safety checks, only the exact initializing lock on a recorded ended lane under the current worktree root is unlocked before normal removal. Other lock reasons remain protected. Interrupted initialization discovered during launch is failed and recorded for cleanup.

## Tests

Real Git/tmux regressions recover an initializing lock and preserve a human lock. One test locks a disposable worktree, verifies remove_failed, unlocks it, and waits for cleanup on reap. Both Linux and macOS daemon vet passed. Package race tests failed existing macOS launch/binding checks and timed out; the loaded stress gate also failed waiting for launch_started before the new cleanup assertions. Hygiene passed with the private denylist. Full logs and remaining validation results are recorded in the delivery report.

## Not done

The original kept worktree is left for its owner to review and unlock. Linux runtime verification belongs to CI; this change was developed on macOS.

Coordinator change: the worktree sweep stays at atcd's start and daily, as before. Running it on every reap (every 15 s) would re-check every worktree kept on purpose and emit a session.worktree_kept event each time. The interrupted-initialization lock is left by an atcd restart, so the start sweep and the launch-time check recover it.
