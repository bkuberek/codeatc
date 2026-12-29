# X59 Session state from visible prompts

Branch `fix/x59-session-states`. Specs: `session-discovery.md` ("Visible prompt fallback") and `terminal.md` ("Pane view").

## Scope

Correct a lane that stays working after a provider stops emitting turn-completion records, and expose a permission dialog raised by background work while the lane otherwise appears working or idle. Both Claude Code and Codex use their verified tmux pane's visible screen as supplementary evidence.

## Decisions

Explicit provider completion remains the primary signal. A final assistant message alone does not finish a turn. A recognized empty idle composer and idle footer, without a busy indicator, must remain visible across consecutive successful captures for at least 30 seconds before a working lane becomes idle with reason `idle_by_screen`. New provider records, registry updates, conversation generations, and pane changes reset the debounce. Capture errors and unrecognized or busy screens break idle evidence. A restart begins a fresh debounce.

A recognized confirmation question with numbered choices immediately reports `waiting_for_input` with `awaiting_permission`, including when the main conversation has already ended. This existing reason preserves the guard that keeps queued slash commands from answering a permission prompt. The existing answer authorization and relay apply. A later composer makes an older menu conversation history rather than an active dialog.

Screen observations use the existing `process` source and discovery clock, with no schema change. Discovery retains derived evidence and times in memory; it does not persist or report screen contents. Headless sessions and sessions without their own verified pane retain provider-only derivation.

## Tests

The initial regression tests failed with Codex still working after the idle debounce and a Claude confirmation dialog still reported idle. The original incident's rollout was unavailable; its mid-turn message and missing completion sequence is a synthetic reproduction, not a claim to have recovered the original cause.

Recognition tests reuse the repository's captured Codex idle and folder-trust screens and Claude idle and busy screens. The background confirmation menu is synthetic. A fake provider in disposable real tmux panes exercises screen capture, the debounce, dialog appearance and dismissal, and a busy screen for both providers. No real provider CLI is started.

Validation uses Go 1.26 with `-race` under temporary homes:

- `go test -race ./internal/discovery/... ./internal/daemon/discover ./internal/integration ./internal/console/coordinators` covers the changed packages and callers, including existing coordinator answer checks.
- `go test -race ./internal/integration ./internal/console/coordinators` also runs against a disposable Postgres 16 cluster in tmpfs.
- `make stress` with the five new test names runs each 20 times under CPU load with `-race`.
- `node --test web/app/*.test.js`: 407 passed.
- `make lint`: no issues.
- `make hygiene`: no generic or private-denylist matches.

The five new tests passed all 100 stress runs. The whole discovery package encountered the unchanged `TestRealTmuxOneWorkerExitEndsOnlyItsLane` failure while waiting for a killed PID to disappear. A pristine `origin/main` archive reproduced the identical failure in 13 of 20 repetitions, establishing a pre-existing failure; that unrelated process-exit test is unchanged. The discovery subpackages and daemon adapter passed.

No UI code changed, so browser tests were not needed. Exact commands and backend results are retained in validation artifacts.

## Not done

No plain-terminal screen inference or new screen layouts. The original missed-completion event sequence is unknown; this change corrects the observable state through the agreed screen fallback. The pre-existing process-exit test failure remains outside this task.
